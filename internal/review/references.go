package review

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
)

// ReferenceLocation identifies a saved-file identifier. Columns are one-based
// UTF-8 byte offsets, the end is exclusive, and SHA256 identifies the file bytes.
type ReferenceLocation struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Column    int    `json:"column"`
	EndLine   int    `json:"end_line"`
	EndColumn int    `json:"end_column"`
	SHA256    string `json:"sha256"`
}

// References distinguishes a successful (possibly empty) set from unresolved
// declarations and failed analysis. Locations exclude the declaration itself.
type References struct {
	Status      string              `json:"status"`
	Reason      string              `json:"reason,omitempty"`
	Declaration *ReferenceLocation  `json:"declaration,omitempty"`
	Locations   []ReferenceLocation `json:"locations"`
}

// ReferenceAnalysis describes the scope and completeness of optional analysis.
type ReferenceAnalysis struct {
	Source string `json:"source"`
	Scope  string `json:"scope"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// EnrichReferences resolves review symbols by package, kind and name in the saved
// working tree, independently of revision coordinates. Failures are recorded in
// the document, leaving the revision review usable.
func EnrichReferences(ctx context.Context, result *Result) {
	result.ReferenceAnalysis = &ReferenceAnalysis{
		Source: "working_tree",
		Scope:  "repository ./...; active Go build configuration, including tests; explicit uses only",
		Status: "ok",
	}
	for i := range result.Entries {
		result.Entries[i].References = &References{
			Status: "unavailable",
			Reason: "no unique declaration of this package, kind and name in the active working-tree packages",
		}
		if result.Entries[i].Kind == "file" || result.Entries[i].Kind == "import" {
			result.Entries[i].References.Reason = "file and import entries have no reference analysis"
		}
	}
	if err := enrichReferences(ctx, result); err != nil {
		result.ReferenceAnalysis.Status = "error"
		result.ReferenceAnalysis.Reason = err.Error()
		for i := range result.Entries {
			result.Entries[i].References = &References{Status: "error", Reason: "working-tree analysis failed; see reference_analysis.reason"}
		}
	}
}

func enrichReferences(ctx context.Context, result *Result) error {
	wanted := make(map[string]bool)
	for _, entry := range result.Entries {
		if entry.Package != nil && entry.Kind != "file" && entry.Kind != "import" {
			wanted[referenceSymbolKey(entry.Package.Name, entry.Package.Directory, entry.Kind, entry.Name)] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}
	root, err := filepath.EvalSymlinks(result.Repository)
	if err != nil {
		return fmt.Errorf("resolving working tree: %w", err)
	}
	snapshot, err := referenceSnapshot(ctx, root)
	if err != nil {
		return fmt.Errorf("snapshotting working tree: %w", err)
	}
	positions := token.NewFileSet()
	config := &packages.Config{
		Context:    ctx,
		Dir:        root,
		Mode:       packages.LoadSyntax,
		Tests:      true,
		Fset:       positions,
		Overlay:    snapshot,
		BuildFlags: []string{"-mod=readonly"},
		Env:        append(os.Environ(), "GOTOOLCHAIN=local", "GOPACKAGESDRIVER=off"),
		ParseFile: func(fset *token.FileSet, filename string, source []byte) (*ast.File, error) {
			if inRepository(root, filename) {
				saved, ok := snapshot[filepath.Clean(filename)]
				if !ok {
					return nil, fmt.Errorf("source appeared during analysis: %s", filename)
				}
				source = saved
			}
			return parser.ParseFile(fset, filename, source, parser.ParseComments)
		},
	}
	loaded, err := packages.Load(config, "./...")
	if err != nil {
		return fmt.Errorf("loading working-tree packages: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("analyzing references: %w", err)
	}
	var diagnostics []string
	packages.Visit(loaded, nil, func(pkg *packages.Package) {
		for _, err := range pkg.Errors {
			diagnostics = append(diagnostics, err.Error())
		}
	})
	if len(diagnostics) > 0 {
		sort.Strings(diagnostics)
		return fmt.Errorf("loading working-tree packages: %s", strings.Join(slices.Compact(diagnostics), "\n"))
	}
	if len(loaded) == 0 {
		return fmt.Errorf("loading working-tree packages: no packages found under repository ./...")
	}
	candidates := make(map[string]map[string]ReferenceLocation)
	uses := make(map[string]map[string]ReferenceLocation)
	parsed := make(map[string]parsedFile)
	hashes := make(map[string]string, len(snapshot))
	for path, source := range snapshot {
		hashes[path] = fmt.Sprintf("%x", sha256.Sum256(source))
	}
	for _, pkg := range loaded {
		compiled := make(map[string]bool)
		for _, path := range pkg.CompiledGoFiles {
			compiled[path] = true
		}
		for _, path := range pkg.GoFiles {
			if _, inside := snapshot[path]; inside && !compiled[path] {
				return fmt.Errorf("analyzing %s: transformed compiler inputs (such as cgo) are unsupported", path)
			}
		}
		objects := make(map[string]types.Object)
		for identifier, object := range pkg.TypesInfo.Defs {
			if object == nil {
				continue
			}
			position := positions.PositionFor(identifier.Pos(), false)
			objects[fmt.Sprintf("%s:%d:%d", position.Filename, position.Line, position.Column)] = object
		}
		for _, file := range pkg.Syntax {
			path := positions.PositionFor(file.Pos(), false).Filename
			source, ok := snapshot[path]
			if !ok {
				continue
			}
			current, ok := parsed[path]
			if !ok {
				relative, err := filepath.Rel(root, path)
				if err != nil {
					return fmt.Errorf("locating working-tree source: %w", err)
				}
				current, err = declarations(source, filepath.ToSlash(relative))
				if err != nil {
					return fmt.Errorf("reading current declarations: %w", err)
				}
				parsed[path] = current
			}
			for _, symbol := range current.symbols {
				key := referenceSymbolKey(current.packageName, filepath.ToSlash(filepath.Dir(symbol.location.Path)), symbol.kind, symbol.name)
				if !wanted[key] {
					continue
				}
				object := objects[fmt.Sprintf("%s:%d:%d", path, symbol.location.NameLine, symbol.location.NameColumn)]
				if object == nil {
					continue
				}
				if candidates[key] == nil {
					candidates[key] = make(map[string]ReferenceLocation)
				}
				candidates[key][referenceObjectKey(positions, object)] = referenceLocation(root, positions, hashes, object.Pos(), object.Name())
			}
		}
	}
	targets := make(map[string]bool)
	for _, matches := range candidates {
		for key := range matches {
			targets[key] = true
		}
	}
	for _, pkg := range loaded {
		for identifier, object := range pkg.TypesInfo.Uses {
			key := referenceObjectKey(positions, object)
			if !targets[key] {
				continue
			}
			position := positions.PositionFor(identifier.Pos(), false)
			if _, ok := snapshot[position.Filename]; !ok {
				continue
			}
			if uses[key] == nil {
				uses[key] = make(map[string]ReferenceLocation)
			}
			location := referenceLocation(root, positions, hashes, identifier.Pos(), identifier.Name)
			uses[key][fmt.Sprintf("%s:%d:%d", location.Path, location.Line, location.Column)] = location
		}
	}
	current, err := referenceSnapshot(ctx, root)
	if err != nil {
		return fmt.Errorf("checking working tree after analysis: %w", err)
	}
	if !maps.EqualFunc(snapshot, current, bytes.Equal) {
		return fmt.Errorf("working-tree Go sources or module configuration changed during analysis; rerun references")
	}
	for i := range result.Entries {
		entry := &result.Entries[i]
		if entry.Package == nil || entry.Kind == "file" || entry.Kind == "import" {
			continue
		}
		matches := candidates[referenceSymbolKey(entry.Package.Name, entry.Package.Directory, entry.Kind, entry.Name)]
		if len(matches) > 1 {
			entry.References = &References{Status: "ambiguous", Reason: "multiple current declarations match this package, kind and name"}
			continue
		}
		for key, declaration := range matches {
			locations := make([]ReferenceLocation, 0, len(uses[key]))
			for _, location := range uses[key] {
				locations = append(locations, location)
			}
			sort.Slice(locations, func(i, j int) bool {
				if locations[i].Path != locations[j].Path {
					return locations[i].Path < locations[j].Path
				}
				if locations[i].Line != locations[j].Line {
					return locations[i].Line < locations[j].Line
				}
				return locations[i].Column < locations[j].Column
			})
			entry.References = &References{Status: "ok", Declaration: &declaration, Locations: locations}
		}
	}
	return nil
}

func referenceSymbolKey(pkg, directory, kind, name string) string {
	return strings.Join([]string{pkg, directory, kind, name}, "\x00")
}

func referenceObjectKey(positions *token.FileSet, object types.Object) string {
	if function, ok := object.(*types.Func); ok {
		object = function.Origin()
	}
	position := positions.PositionFor(object.Pos(), false)
	return fmt.Sprintf("%s:%d", position.Filename, position.Offset)
}

func referenceLocation(root string, positions *token.FileSet, hashes map[string]string, pos token.Pos, name string) ReferenceLocation {
	position := positions.PositionFor(pos, false)
	path := strings.TrimPrefix(position.Filename, root+string(filepath.Separator))
	return ReferenceLocation{
		Path:      filepath.ToSlash(path),
		Line:      position.Line,
		Column:    position.Column,
		EndLine:   position.Line,
		EndColumn: position.Column + len(name),
		SHA256:    hashes[position.Filename],
	}
}

func referenceSnapshot(ctx context.Context, root string) (map[string][]byte, error) {
	files := make(map[string][]byte)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("walking %s: %w", path, err)
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("snapshotting sources: %w", err)
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "vendor" || name == "testdata" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(name) != ".go" && name != "go.mod" && name != "go.sum" && name != "go.work" && name != "go.work.sum" {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("reading %s: %w", path, err)
		}
		files[path] = source
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("reading working-tree snapshot: %w", err)
	}
	return files, nil
}

func inRepository(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
