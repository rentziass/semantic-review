package review

import (
	"bytes"
	"fmt"
	"strings"
)

type patchLine struct {
	kind      byte
	text      string
	oldLine   int
	newLine   int
	noNewline bool
}

func symbolPatch(header string, before, after symbol) string {
	lines := lineChanges(sourceLines(before.source), sourceLines(after.source))
	oldLine, newLine := max(before.location.StartLine, 1), max(after.location.StartLine, 1)
	for i := range lines {
		lines[i].oldLine, lines[i].newLine = oldLine, newLine
		if lines[i].kind != '+' {
			oldLine++
		}
		if lines[i].kind != '-' {
			newLine++
		}
	}
	var patch strings.Builder
	patch.WriteString(header)
	start, end := -1, 0
	for i, line := range lines {
		if line.kind == ' ' {
			continue
		}
		left, right := max(0, i-3), min(len(lines), i+4)
		if start >= 0 && left > end {
			writeHunk(&patch, lines[start:end])
			start = -1
		}
		if start < 0 {
			start = left
		}
		end = right
	}
	if start >= 0 {
		writeHunk(&patch, lines[start:end])
	}
	return patch.String()
}

func sourceLines(source string) []string {
	if source == "" {
		return nil
	}
	return strings.Split(source, "\n")
}

func lineChanges(before, after []string) []patchLine {
	var lines []patchLine
	for len(before) > 0 && len(after) > 0 && before[0] == after[0] {
		lines = append(lines, patchLine{kind: ' ', text: before[0]})
		before, after = before[1:], after[1:]
	}
	suffix := 0
	for suffix < len(before) && suffix < len(after) && before[len(before)-1-suffix] == after[len(after)-1-suffix] {
		suffix++
	}
	oldMiddle, newMiddle := before[:len(before)-suffix], after[:len(after)-suffix]
	// Bound quadratic work; large rewrites replace the edited middle without losing source.
	const maxDiffCells = 1 << 20
	width := len(newMiddle) + 1
	if len(oldMiddle)+1 > maxDiffCells/width {
		for _, text := range oldMiddle {
			lines = append(lines, patchLine{kind: '-', text: text})
		}
		for _, text := range newMiddle {
			lines = append(lines, patchLine{kind: '+', text: text})
		}
		for _, text := range before[len(before)-suffix:] {
			lines = append(lines, patchLine{kind: ' ', text: text})
		}
		return lines
	}
	lengths := make([]uint32, (len(oldMiddle)+1)*width)
	for i := len(oldMiddle) - 1; i >= 0; i-- {
		for j := len(newMiddle) - 1; j >= 0; j-- {
			if oldMiddle[i] == newMiddle[j] {
				lengths[i*width+j] = lengths[(i+1)*width+j+1] + 1
				continue
			}
			lengths[i*width+j] = max(lengths[(i+1)*width+j], lengths[i*width+j+1])
		}
	}
	i, j := 0, 0
	for i < len(oldMiddle) || j < len(newMiddle) {
		if i < len(oldMiddle) && j < len(newMiddle) && oldMiddle[i] == newMiddle[j] {
			lines = append(lines, patchLine{kind: ' ', text: oldMiddle[i]})
			i++
			j++
			continue
		}
		if i < len(oldMiddle) && (j == len(newMiddle) || lengths[(i+1)*width+j] >= lengths[i*width+j+1]) {
			lines = append(lines, patchLine{kind: '-', text: oldMiddle[i]})
			i++
			continue
		}
		lines = append(lines, patchLine{kind: '+', text: newMiddle[j]})
		j++
	}
	for _, text := range before[len(before)-suffix:] {
		lines = append(lines, patchLine{kind: ' ', text: text})
	}
	return lines
}

func writeHunk(patch *strings.Builder, lines []patchLine) {
	oldCount, newCount := 0, 0
	oldStart, newStart := lines[0].oldLine, lines[0].newLine
	for _, line := range lines {
		if line.kind != '+' {
			if oldCount == 0 {
				oldStart = line.oldLine
			}
			oldCount++
		}
		if line.kind != '-' {
			if newCount == 0 {
				newStart = line.newLine
			}
			newCount++
		}
	}
	if oldCount == 0 {
		oldStart--
	}
	if newCount == 0 {
		newStart--
	}
	fmt.Fprintf(patch, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
	for _, line := range lines {
		patch.WriteByte(line.kind)
		patch.WriteString(line.text)
		patch.WriteByte('\n')
		if line.noNewline {
			patch.WriteString("\\ No newline at end of file\n")
		}
	}
}

func outsideLines(source []byte, symbols []symbol, groups []importGroup, entries []Entry, before bool) []string {
	matched := make(map[string]bool)
	for _, entry := range entries {
		location := entry.After
		if before {
			location = entry.Before
		}
		if location != nil {
			matched[entry.Kind+":"+entry.Name] = true
		}
	}
	outside := append([]byte(nil), source...)
	mask := func(start, end int) {
		for i := start; i < end; i++ {
			if outside[i] != '\n' {
				outside[i] = 0
			}
		}
	}
	for _, symbol := range symbols {
		if !matched[symbol.kind+":"+symbol.name] {
			continue
		}
		mask(symbol.start, symbol.end)
	}
	for _, group := range groups {
		for _, name := range group.names {
			if matched["import:"+name] {
				for _, span := range group.spans {
					mask(span.start, span.end)
				}
				break
			}
		}
	}
	// Parsed Go contains no NUL bytes; erasing the masks preserves physical line numbers.
	return strings.Split(string(bytes.ReplaceAll(outside, []byte{0}, nil)), "\n")
}

func residualPatch(header string, hunks []patchHunk, before, after []string) string {
	var patch strings.Builder
	for _, hunk := range hunks {
		var removed, added []patchLine
		for _, line := range hunk.lines {
			if line.kind == ' ' {
				writeResidual(&patch, removed, added)
				removed, added = nil, nil
				continue
			}
			if line.kind == '-' {
				line.text = before[line.oldLine-1]
				if strings.TrimSpace(line.text) != "" {
					removed = append(removed, line)
				}
				continue
			}
			line.text = after[line.newLine-1]
			if strings.TrimSpace(line.text) != "" {
				added = append(added, line)
			}
		}
		writeResidual(&patch, removed, added)
	}
	if patch.Len() == 0 {
		return ""
	}
	return header + patch.String()
}

func writeResidual(patch *strings.Builder, removed, added []patchLine) {
	before, after := make([]string, len(removed)), make([]string, len(added))
	for i, line := range removed {
		before[i] = line.text
	}
	for i, line := range added {
		after[i] = line.text
	}
	var run []patchLine
	oldIndex, newIndex, lastOld, lastNew := 0, 0, -1, -1
	flush := func() {
		if len(run) > 0 {
			writeHunk(patch, run)
			run = nil
		}
		lastOld, lastNew = -1, -1
	}
	for _, edit := range lineChanges(before, after) {
		if edit.kind == ' ' {
			flush()
			oldIndex++
			newIndex++
			continue
		}
		if edit.kind == '-' {
			line := removed[oldIndex]
			if lastOld >= 0 && line.oldLine != lastOld+1 {
				flush()
			}
			lastOld = line.oldLine
			run = append(run, line)
			oldIndex++
			continue
		}
		line := added[newIndex]
		if lastNew >= 0 && line.newLine != lastNew+1 {
			flush()
		}
		lastNew = line.newLine
		run = append(run, line)
		newIndex++
	}
	flush()
}
