// Package review groups revision diffs by Go declarations without hiding other changes.
package review

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Location is a repository-relative path and an inclusive, one-based line range.
// File entries use zero line numbers when no source range is available.
type Location struct {
	Path       string `json:"path"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	NameLine   int    `json:"name_line,omitempty"`
	NameColumn int    `json:"name_column,omitempty"`
}

// Package identifies a Go package without conflating names in different directories.
type Package struct {
	Name      string `json:"name"`
	Directory string `json:"directory"`
}

// Import describes the path and explicit aliases of a file-local Go import.
// An empty alias means the default import name; absent revision sides are nil.
type Import struct {
	Path        string  `json:"path"`
	BeforeAlias *string `json:"before_alias,omitempty"`
	AfterAlias  *string `json:"after_alias,omitempty"`
}

// Entry is a changed declaration or a file-level fallback.
type Entry struct {
	Kind       string      `json:"kind"`
	Name       string      `json:"name"`
	Change     string      `json:"change"`
	Before     *Location   `json:"before,omitempty"`
	After      *Location   `json:"after,omitempty"`
	Diff       string      `json:"diff"`
	Reason     string      `json:"reason,omitempty"`
	Package    *Package    `json:"package,omitempty"`
	References *References `json:"references,omitempty"`
	Import     *Import     `json:"import,omitempty"`
}

// Result is the versioned, editor-independent review document.
type Result struct {
	SchemaVersion     int                `json:"schema_version"`
	Repository        string             `json:"repository"`
	Base              string             `json:"base"`
	Head              string             `json:"head"`
	Entries           []Entry            `json:"entries"`
	Diff              string             `json:"diff"`
	ReferenceAnalysis *ReferenceAnalysis `json:"reference_analysis,omitempty"`
}

type repository struct {
	ctx  context.Context
	path string
}

type blob struct {
	mode string
	data []byte
}

// Compare reads two committed revisions without changing the index or checkout.
func Compare(ctx context.Context, path, base, head string) (Result, error) {
	repo := repository{ctx: ctx, path: path}
	root, err := repo.git("rev-parse", "--show-toplevel")
	if err != nil {
		return Result{}, fmt.Errorf("finding repository: %w", err)
	}
	repo.path = strings.TrimSuffix(string(root), "\n")
	base, err = repo.resolve(base)
	if err != nil {
		return Result{}, fmt.Errorf("resolving base revision: %w", err)
	}
	head, err = repo.resolve(head)
	if err != nil {
		return Result{}, fmt.Errorf("resolving head revision: %w", err)
	}
	result := Result{
		SchemaVersion: 1,
		Repository:    repo.path,
		Base:          base,
		Head:          head,
		Entries:       []Entry{},
	}
	patch, err := repo.diff(base, head)
	if err != nil {
		return Result{}, fmt.Errorf("reading ordinary diff: %w", err)
	}
	result.Diff = string(patch)
	paths, err := repo.git("diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=none", "--name-only", "-z", base, head, "--")
	if err != nil {
		return Result{}, fmt.Errorf("listing changed files: %w", err)
	}
	for _, path := range bytes.Split(paths, []byte{0}) {
		if len(path) == 0 {
			continue
		}
		if !utf8.Valid(path) {
			return Result{}, fmt.Errorf("encoding changed path: non-UTF-8 Git filenames are unsupported")
		}
		entries, err := repo.compareFile(base, head, string(path))
		if err != nil {
			return Result{}, fmt.Errorf("comparing %q: %w", path, err)
		}
		result.Entries = append(result.Entries, entries...)
	}
	return result, nil
}

func (r repository) git(args ...string) ([]byte, error) {
	cmd := exec.CommandContext(r.ctx, "git", append([]string{"--literal-pathspecs", "-C", r.path}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return output, nil
}

func (r repository) resolve(ref string) (string, error) {
	output, err := r.git("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("verifying revision %q: %w", ref, err)
	}
	return strings.TrimSpace(string(output)), nil
}

func (r repository) diff(base, head string, paths ...string) ([]byte, error) {
	args := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=none", "--binary", "--unified=3", "--src-prefix=a/", "--dst-prefix=b/", base, head, "--"}
	return r.git(append(args, paths...)...)
}

func (r repository) read(ref, path string) (blob, error) {
	tree, err := r.git("ls-tree", "-z", ref, "--", path)
	if err != nil {
		return blob{}, fmt.Errorf("reading tree entry: %w", err)
	}
	if len(tree) == 0 {
		return blob{}, nil
	}
	fields := strings.Fields(strings.SplitN(string(tree), "\t", 2)[0])
	if len(fields) != 3 {
		return blob{}, fmt.Errorf("reading tree entry: unexpected Git output")
	}
	result := blob{mode: fields[0]}
	if fields[1] != "blob" {
		return result, nil
	}
	result.data, err = r.git("cat-file", "blob", fields[2])
	if err != nil {
		return blob{}, fmt.Errorf("reading blob: %w", err)
	}
	return result, nil
}

func (r repository) compareFile(base, head, path string) ([]Entry, error) {
	before, err := r.read(base, path)
	if err != nil {
		return nil, fmt.Errorf("reading base file: %w", err)
	}
	after, err := r.read(head, path)
	if err != nil {
		return nil, fmt.Errorf("reading head file: %w", err)
	}
	patch, err := r.diff(base, head, path)
	if err != nil {
		return nil, fmt.Errorf("reading file diff: %w", err)
	}
	fallback := Entry{Kind: "file", Name: path, Change: "changed", Diff: string(patch)}
	if before.mode != "" {
		fallback.Before = &Location{Path: path}
	}
	if after.mode != "" {
		fallback.After = &Location{Path: path}
	}
	if before.mode == "" {
		fallback.Change = "added"
	}
	if after.mode == "" {
		fallback.Change = "deleted"
	}
	if filepath.Ext(path) != ".go" || !regular(before.mode) || !regular(after.mode) {
		fallback.Reason = "unsupported file type"
		return []Entry{fallback}, nil
	}
	oldFile, oldErr := declarations(before.data, path)
	newFile, newErr := declarations(after.data, path)
	packageFor := func(name string) *Package {
		if name == "" {
			return nil
		}
		return &Package{Name: name, Directory: filepath.ToSlash(filepath.Dir(path))}
	}
	oldPackage, newPackage := packageFor(oldFile.packageName), packageFor(newFile.packageName)
	fallback.Package = newPackage
	if fallback.Package == nil {
		fallback.Package = oldPackage
	}
	if oldErr != nil {
		fallback.Reason = "base Go parse error: " + oldErr.Error()
		return []Entry{fallback}, nil
	}
	if newErr != nil {
		fallback.Reason = "head Go parse error: " + newErr.Error()
		return []Entry{fallback}, nil
	}
	entries := changes(oldFile.symbols, newFile.symbols)
	entries = append(entries, changes(oldFile.imports, newFile.imports)...)
	for i := range entries {
		entries[i].Package = newPackage
		if entries[i].Change == "deleted" {
			entries[i].Package = oldPackage
		}
	}
	header, hunks, err := splitPatch(string(patch))
	if err != nil {
		return nil, fmt.Errorf("parsing file diff: %w", err)
	}
	oldOutside := outsideLines(before.data, append(oldFile.symbols, oldFile.imports...), oldFile.importGroups, entries, true)
	newOutside := outsideLines(after.data, append(newFile.symbols, newFile.imports...), newFile.importGroups, entries, false)
	residual := residualPatch(header, hunks, oldOutside, newOutside)
	metadata := before.mode != after.mode && before.mode != "" && after.mode != ""
	if residual != "" || metadata || len(hunks) == 0 {
		fallback.Diff = residual
		if fallback.Diff == "" {
			fallback.Diff = header
		}
		fallback.Reason = "changes outside matched declarations or file metadata"
		entries = append(entries, fallback)
	}
	return entries, nil
}

func regular(mode string) bool {
	return mode == "" || mode == "100644" || mode == "100755"
}

func changes(before, after []symbol) []Entry {
	old := symbolIndex(before)
	next := symbolIndex(after)
	keys := make(map[string]bool)
	for key := range old {
		keys[key] = true
	}
	for key := range next {
		keys[key] = true
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Strings(ordered)
	entries := []Entry{}
	for _, key := range ordered {
		b, a := old[key], next[key]
		if len(b) > 1 || len(a) > 1 {
			continue
		}
		if len(b) == 1 && len(a) == 1 && b[0].source == a[0].source {
			continue
		}
		entry := Entry{Change: "changed"}
		if len(b) == 1 {
			entry.Kind, entry.Name = b[0].kind, b[0].name
			location := b[0].location
			entry.Before = &location
		}
		if len(a) == 1 {
			entry.Kind, entry.Name = a[0].kind, a[0].name
			location := a[0].location
			entry.After = &location
		}
		if entry.Kind == "import" {
			entry.Import = &Import{Path: entry.Name}
			if len(b) == 1 {
				alias := b[0].alias
				entry.Import.BeforeAlias = &alias
			}
			if len(a) == 1 {
				alias := a[0].alias
				entry.Import.AfterAlias = &alias
			}
		}
		if len(b) == 0 {
			entry.Change = "added"
		}
		if len(a) == 0 {
			entry.Change = "deleted"
		}
		var oldSymbol, newSymbol symbol
		if len(b) == 1 {
			oldSymbol = b[0]
		}
		if len(a) == 1 {
			newSymbol = a[0]
		}
		path := oldSymbol.location.Path
		if path == "" {
			path = newSymbol.location.Path
		}
		header := fmt.Sprintf("--- %s\n+++ %s\n", strconv.Quote("a/"+path), strconv.Quote("b/"+path))
		entry.Diff = symbolPatch(header, oldSymbol, newSymbol)
		entries = append(entries, entry)
	}
	return entries
}

func symbolIndex(symbols []symbol) map[string][]symbol {
	result := make(map[string][]symbol)
	for _, symbol := range symbols {
		key := symbol.kind + ":" + symbol.name
		result[key] = append(result[key], symbol)
	}
	return result
}

type patchHunk struct {
	lines []patchLine
}

func splitPatch(patch string) (string, []patchHunk, error) {
	var header strings.Builder
	hunks := []patchHunk{}
	oldLine, newLine := 0, 0
	for _, line := range strings.SplitAfter(patch, "\n") {
		if strings.HasPrefix(line, "@@ ") {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				return "", nil, fmt.Errorf("invalid hunk header %q", line)
			}
			var err error
			oldLine, err = rangeStart(fields[1])
			if err != nil {
				return "", nil, fmt.Errorf("reading old range: %w", err)
			}
			newLine, err = rangeStart(fields[2])
			if err != nil {
				return "", nil, fmt.Errorf("reading new range: %w", err)
			}
			hunks = append(hunks, patchHunk{})
			continue
		}
		if len(hunks) == 0 {
			header.WriteString(line)
			continue
		}
		hunk := &hunks[len(hunks)-1]
		if strings.HasPrefix(line, "\\ No newline") && len(hunk.lines) > 0 {
			hunk.lines[len(hunk.lines)-1].noNewline = true
			continue
		}
		if len(line) > 0 && (line[0] == '-' || line[0] == '+' || line[0] == ' ') {
			hunk.lines = append(hunk.lines, patchLine{
				kind: line[0], text: strings.TrimSuffix(line[1:], "\n"),
				oldLine: oldLine, newLine: newLine,
			})
		}
		if strings.HasPrefix(line, "-") {
			oldLine++
			continue
		}
		if strings.HasPrefix(line, "+") {
			newLine++
			continue
		}
		if strings.HasPrefix(line, " ") {
			oldLine++
			newLine++
		}
	}
	return header.String(), hunks, nil
}

func rangeStart(field string) (int, error) {
	start := strings.SplitN(field[1:], ",", 2)[0]
	line, err := strconv.Atoi(start)
	if err != nil {
		return 0, fmt.Errorf("parsing line %q: %w", start, err)
	}
	return line, nil
}
