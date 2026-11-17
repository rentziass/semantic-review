package review_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"semantic-review/internal/review"
)

func TestCompare(t *testing.T) {
	tests := []struct {
		name    string
		before  map[string]string
		after   map[string]string
		symbols map[string]string
		files   []string
		patches map[string][]string
		absent  map[string][]string
	}{
		{
			name: "declarations and outside changes",
			before: map[string]string{
				"sample.go": "package sample\n\nconst Limit = 1\nvar Count = 1\ntype Item struct { Value int }\ntype Reader interface { Read() }\ntype Alias = int\nfunc Keep() {}\nfunc Remove() {}\nfunc (i *Item) Read() { println(1) }\n",
				"notes.txt": "old\n",
			},
			after: map[string]string{
				"sample.go": "package renamed\n\nconst Limit = 2\nvar Count = 2\ntype Item struct { Value string }\ntype Reader interface { Read() error }\ntype Alias = string\nfunc Keep() {}\nfunc Add() {}\nfunc (i *Item) Read() { println(2) }\n",
				"notes.txt": "new\n",
			},
			symbols: map[string]string{
				"constant:Limit": "changed", "variable:Count": "changed",
				"struct:Item": "changed", "interface:Reader": "changed",
				"type:Alias": "changed", "function:Remove": "deleted",
				"function:Add": "added", "method:Item.Read": "changed",
			},
			files:   []string{"sample.go", "notes.txt"},
			patches: map[string][]string{"function:Remove": {"-func Remove() {}"}, "function:Add": {"+func Add() {}"}},
			absent:  map[string][]string{"constant:Limit": {"var Count", "type Item", "func Add"}, "function:Remove": {"func Add", "type Alias"}, "function:Add": {"func Remove", "type Alias"}, "file:sample.go": {"func ", "const Limit"}},
		},
		{
			name:    "rename and move remain deletion and addition",
			before:  map[string]string{"old.go": "package sample\nfunc Old() {}\n"},
			after:   map[string]string{"new.go": "package sample\nfunc New() {}\n"},
			symbols: map[string]string{"function:Old": "deleted", "function:New": "added"},
			files:   []string{"old.go", "new.go"},
		},
		{
			name:    "comments grouped declarations and generic receivers",
			before:  map[string]string{"sample.go": "package sample\n// Before\nfunc Doc() {}\nconst (\n A = 1\n B = 2\n)\nvar X, Y = 1, 2\ntype Box[T any] struct{}\nfunc (b *Box[T]) Get() int { return 1 }\n"},
			after:   map[string]string{"sample.go": "package sample\n// After\nfunc Doc() {}\nconst (\n A = 1\n B = 3\n)\nvar X, Y = 2, 3\ntype Box[T any] struct{}\nfunc (b *Box[T]) Get() int { return 2 }\n"},
			symbols: map[string]string{"function:Doc": "changed", "constant:B": "changed", "variable:X": "changed", "variable:Y": "changed", "method:Box.Get": "changed"},
		},
		{
			name:    "invalid Go and binary are never hidden",
			before:  map[string]string{"broken.go": "package sample\nfunc Broken() {}\n", "asset.bin": "\x00old"},
			after:   map[string]string{"broken.go": "package sample\nfunc Broken( {\n", "asset.bin": "\x00new"},
			symbols: map[string]string{},
			files:   []string{"broken.go", "asset.bin"},
		},
		{
			name:    "duplicate names are ambiguous",
			before:  map[string]string{"sample.go": "package sample\nfunc init() { println(1) }\nfunc init() { println(2) }\n"},
			after:   map[string]string{"sample.go": "package sample\nfunc init() { println(3) }\nfunc init() { println(2) }\n"},
			symbols: map[string]string{},
			files:   []string{"sample.go"},
		},
		{
			name:    "context does not mark adjacent unchanged symbols",
			before:  map[string]string{"sample.go": "package sample\nfunc A() { println(1) }\nfunc B() { println(1) }\n"},
			after:   map[string]string{"sample.go": "package sample\nfunc A() { println(2) }\nfunc B() { println(1) }\n"},
			symbols: map[string]string{"function:A": "changed"},
		},
		{
			name:    "literal paths and separated hunks",
			before:  map[string]string{"odd [name]\n.go": "package sample\nfunc A() { println(1) }\n\n\n\n\n\n\n\n\nfunc B() { println(1) }\n"},
			after:   map[string]string{"odd [name]\n.go": "package sample\nfunc A() { println(2) }\n\n\n\n\n\n\n\n\nfunc B() { println(2) }\n"},
			symbols: map[string]string{"function:A": "changed", "function:B": "changed"},
		},
		{
			name:    "line directives retain physical source ranges",
			before:  map[string]string{"sample.go": "package sample\n//line generated.go:100\nfunc Run() { println(1) }\n"},
			after:   map[string]string{"sample.go": "package sample\n//line generated.go:100\nfunc Run() { println(2) }\n"},
			symbols: map[string]string{"function:Run": "changed"},
		},
		{
			name:   "new declarations and separators belong to symbol hunks",
			before: map[string]string{"scheduler.go": "package sample\n\nfunc Run() { println(1) }\n"},
			after:  map[string]string{"scheduler.go": "package sample\n\nconst (\n Limit = 2\n)\n\ntype Config struct{}\n\nfunc Run() { println(2) }\n\nfunc Helper() {}\n"},
			symbols: map[string]string{
				"constant:Limit": "added", "struct:Config": "added",
				"function:Run": "changed", "function:Helper": "added",
			},
			files: []string{"scheduler.go"},
			absent: map[string][]string{
				"struct:Config":     {"const (", "func Run", "func Helper"},
				"function:Helper":   {"const (", "type Config", "func Run"},
				"file:scheduler.go": {"type Config", "func Run", "func Helper", "Limit = 2"},
			},
		},
		{
			name:    "imports and adjacent functions get separate patches",
			before:  map[string]string{"sample.go": "package sample\n\nimport \"fmt\"\n\nfunc Run() { fmt.Println(1) }\n"},
			after:   map[string]string{"sample.go": "package sample\n\nimport \"log\"\n\nfunc Run() { log.Println(2) }\n"},
			symbols: map[string]string{"function:Run": "changed", "import:fmt": "deleted", "import:log": "added"},
			patches: map[string][]string{"import:fmt": {"-\"fmt\""}, "import:log": {"+\"log\""}},
			absent:  map[string][]string{"function:Run": {"import "}, "import:fmt": {"func Run"}, "import:log": {"func Run"}},
		},
		{
			name:    "import-only changes have semantic entries",
			before:  map[string]string{"sample.go": "package sample\n\nimport \"fmt\"\n\nfunc Keep() {}\n"},
			after:   map[string]string{"sample.go": "package sample\n\nimport \"log\"\n\nfunc Keep() {}\n"},
			symbols: map[string]string{"import:fmt": "deleted", "import:log": "added"},
		},
		{
			name:    "formatting on nonblank outside lines remains visible",
			before:  map[string]string{"sample.go": "package sample\nimport \"fmt\"\nfunc Run() { fmt.Println(1) }\n"},
			after:   map[string]string{"sample.go": "package sample\n import \"fmt\"\nfunc Run() { fmt.Println(2) }\n"},
			symbols: map[string]string{"function:Run": "changed"},
			files:   []string{"sample.go"},
			patches: map[string][]string{"file:sample.go": {"-import \"fmt\"", "+ import \"fmt\""}},
		},
		{
			name:    "separate non-symbol hunks retain a file entry",
			before:  map[string]string{"sample.go": "//go:build linux\n\npackage sample\n\nfunc Keep() {\n println(1)\n println(2)\n println(3)\n println(4)\n println(5)\n println(6)\n println(7)\n println(8)\n println(9)\n}\n\nfunc Run() { println(1) }\n"},
			after:   map[string]string{"sample.go": "//go:build darwin\n\npackage sample\n\nfunc Keep() {\n println(1)\n println(2)\n println(3)\n println(4)\n println(5)\n println(6)\n println(7)\n println(8)\n println(9)\n}\n\nfunc Run() { println(2) }\n"},
			symbols: map[string]string{"function:Run": "changed"},
			files:   []string{"sample.go"},
			patches: map[string][]string{"file:sample.go": {"-//go:build linux", "+//go:build darwin"}},
		},
		{
			name:    "adjacent added methods have isolated patches",
			before:  map[string]string{"sample.go": "package sample\n\ntype Fault struct { err error }\n"},
			after:   map[string]string{"sample.go": "package sample\n\ntype Fault struct { err error }\nfunc (f *Fault) Error() string { return f.err.Error() }\nfunc (f *Fault) Unwrap() error { return f.err }\nfunc (f *Fault) ShouldReport() bool { return false }\n"},
			symbols: map[string]string{"method:Fault.Error": "added", "method:Fault.Unwrap": "added", "method:Fault.ShouldReport": "added"},
			absent: map[string][]string{
				"method:Fault.Error":        {"Unwrap", "ShouldReport", "type Fault"},
				"method:Fault.Unwrap":       {"Error()", "ShouldReport", "type Fault"},
				"method:Fault.ShouldReport": {"Error()", "Unwrap", "type Fault"},
			},
		},
		{
			name:    "replacement spanning declaration boundaries is split",
			before:  map[string]string{"sample.go": "package sample\n// old A\nfunc A() {\n println(\"old a\")\n}\n// old B\nfunc B() {\n println(\"old b\")\n}\n"},
			after:   map[string]string{"sample.go": "package sample\n// new A\nfunc A() { println(\"new a\") }\n// new B\nfunc B() { println(\"new b\") }\n"},
			symbols: map[string]string{"function:A": "changed", "function:B": "changed"},
			patches: map[string][]string{"function:A": {"- println(\"old a\")", "+func A() { println(\"new a\") }"}, "function:B": {"- println(\"old b\")", "+func B() { println(\"new b\") }"}},
			absent:  map[string][]string{"function:A": {"old B", "func B", "old b", "new b"}, "function:B": {"old A", "func A", "old a", "new a"}},
		},
		{
			name:    "same-line symbols are isolated by their byte spans",
			before:  map[string]string{"sample.go": "package sample\nfunc A() { println(1) }; func B() { println(1) }\n"},
			after:   map[string]string{"sample.go": "package sample\nfunc A() { println(2) }; func B() { println(2) }\n"},
			symbols: map[string]string{"function:A": "changed", "function:B": "changed"},
			absent:  map[string][]string{"function:A": {"func B"}, "function:B": {"func A"}},
		},
		{
			name:    "non-symbol edits sharing a line with a symbol are retained",
			before:  map[string]string{"sample.go": "package sample\nimport \"fmt\"; func Run() { fmt.Println(1) }\n"},
			after:   map[string]string{"sample.go": "package sample\nimport \"log\"; func Run() { log.Println(2) }\n"},
			symbols: map[string]string{"function:Run": "changed", "import:fmt": "deleted", "import:log": "added"},
			absent:  map[string][]string{"function:Run": {"import "}, "import:fmt": {"func Run"}, "import:log": {"func Run"}},
		},
		{
			name:    "ambiguous symbols beside a matched declaration stay in the residual",
			before:  map[string]string{"sample.go": "package sample\nfunc init() { println(1) }\nfunc init() { println(2) }\nfunc Run() { println(1) }\n"},
			after:   map[string]string{"sample.go": "package sample\nfunc init() { println(3) }\nfunc init() { println(2) }\nfunc Run() { println(2) }\n"},
			symbols: map[string]string{"function:Run": "changed"},
			files:   []string{"sample.go"},
			patches: map[string][]string{"file:sample.go": {"-func init() { println(1) }", "+func init() { println(3) }"}},
			absent:  map[string][]string{"function:Run": {"func init"}, "file:sample.go": {"func Run"}},
		},
		{
			name:    "residual preserves a missing final newline",
			before:  map[string]string{"sample.go": "package sample\nfunc Run() { println(1) }\n\n// detached before"},
			after:   map[string]string{"sample.go": "package sample\nfunc Run() { println(2) }\n\n// detached after"},
			symbols: map[string]string{"function:Run": "changed"},
			files:   []string{"sample.go"},
			patches: map[string][]string{"file:sample.go": {"-// detached before", "+// detached after", "\\ No newline at end of file"}},
			absent:  map[string][]string{"file:sample.go": {"func Run"}, "function:Run": {"detached"}},
		},
		{
			name:    "residual ranges follow edits across a symbol boundary",
			before:  map[string]string{"sample.go": "package sample\nfunc Run() { println(1) }\n// detached before\n"},
			after:   map[string]string{"sample.go": "package sample\nfunc Run() {\n println(2)\n}\n// detached after\n"},
			symbols: map[string]string{"function:Run": "changed"},
			files:   []string{"sample.go"},
			patches: map[string][]string{"file:sample.go": {"@@ -3,1 +5,1 @@"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, base, head := revisions(t, tt.before, tt.after)
			result, err := review.Compare(context.Background(), repo, base, head)
			if err != nil {
				t.Fatal(err)
			}
			if result.SchemaVersion != 1 || result.Base != base || result.Head != head || result.Diff == "" {
				t.Fatalf("invalid revision envelope: %+v", result)
			}
			found := make(map[string]string)
			outside := make(map[string]bool)
			for _, entry := range result.Entries {
				if entry.Diff == "" {
					t.Fatalf("entry has no associated diff: %+v", entry)
				}
				for _, text := range tt.patches[entry.Kind+":"+entry.Name] {
					if !strings.Contains(entry.Diff, text) {
						t.Errorf("%s diff lost %q", entry.Name, text)
					}
				}
				for _, text := range tt.absent[entry.Kind+":"+entry.Name] {
					if strings.Contains(entry.Diff, text) {
						t.Errorf("%s diff contains unrelated %q:\n%s", entry.Name, text, entry.Diff)
					}
				}
				if entry.Kind == "file" {
					path := entry.After
					if path == nil {
						path = entry.Before
					}
					outside[path.Path] = true
					continue
				}
				found[entry.Kind+":"+entry.Name] = entry.Change
				for _, location := range []*review.Location{entry.Before, entry.After} {
					if location != nil && (location.StartLine < 1 || location.EndLine < location.StartLine ||
						location.NameLine < location.StartLine || location.NameLine > location.EndLine || location.NameColumn < 1) {
						t.Fatalf("invalid symbol range: %+v", location)
					}
				}
				if tt.name == "literal paths and separated hunks" && entry.Name == "A" && strings.Contains(entry.Diff, "func B") {
					t.Error("associated diff included an unrelated, separate hunk")
				}
			}

			if len(found) != len(tt.symbols) {
				t.Fatalf("symbols = %v, want %v", found, tt.symbols)
			}
			for name, change := range tt.symbols {
				if found[name] != change {
					t.Errorf("%s = %q, want %q", name, found[name], change)
				}
			}
			if len(outside) != len(tt.files) {
				t.Fatalf("outside files = %v, want %v", outside, tt.files)
			}
			for _, path := range tt.files {
				if !outside[path] {
					t.Errorf("missing outside changes for %s", path)
				}
			}
		})
	}
}

func TestSymbolPatchPreservesEdits(t *testing.T) {
	tests := []struct {
		name   string
		before string
		after  string
	}{
		{
			name:   "separated edits",
			before: "func Run() {\n println(\"old first\")\n" + strings.Repeat(" println(\"keep\")\n", 12) + " println(\"old last\")\n}",
			after:  "func Run() {\n println(\"new first\")\n" + strings.Repeat(" println(\"keep\")\n", 12) + " println(\"new last\")\n}",
		},
		{
			name:   "repeated lines and replacement",
			before: "func Run() {\n println(\"a\")\n println(\"b\")\n println(\"a\")\n println(\"b\")\n}",
			after:  "func Run() {\n println(\"b\")\n println(\"a\")\n println(\"c\")\n}",
		},
		{
			name:   "large rewrite retains every line",
			before: "func Run() {\n" + strings.Repeat(" println(\"old\")\n", 1200) + "}",
			after:  "func Run() {\n" + strings.Repeat(" println(\"new\")\n", 1200) + "}",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := "package sample\n\n" + tt.before + "\n\nfunc Keep() {}\n"
			after := "package sample\n\n" + tt.after + "\n\nfunc Keep() {}\n"
			repo, base, head := revisions(t, map[string]string{"sample.go": before}, map[string]string{"sample.go": after})
			result, err := review.Compare(context.Background(), repo, base, head)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Entries) != 1 || result.Entries[0].Name != "Run" {
				t.Fatalf("unexpected entries: %+v", result.Entries)
			}
			patch := result.Entries[0].Diff
			if tt.name == "separated edits" && strings.Count(patch, "@@ -") != 2 {
				t.Fatalf("separated edits should have two compact hunks:\n%s", patch)
			}
			git(t, repo, "checkout", "--detach", "-q", base)
			cmd := exec.Command("git", "-C", repo, "apply", "-")
			cmd.Stdin = strings.NewReader(patch)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("applying generated function patch: %v\n%s\n%s", err, output, patch)
			}
			actual, err := os.ReadFile(filepath.Join(repo, "sample.go"))
			if err != nil {
				t.Fatal(err)
			}
			if string(actual) != after {
				t.Fatal("generated function patch did not reconstruct the expected source")
			}
		})
	}
}

func TestPackageGroupingUsesRevisions(t *testing.T) {
	before := map[string]string{
		"one/a.go":        "package cache\nfunc One() { println(1) }\n",
		"two/a.go":        "package cache\nfunc Two() { println(1) }\n",
		"gone/old.go":     "package retired\nfunc Old() {}\n",
		"renamed/file.go": "package before\nfunc Deleted() {}\n",
		"broken/file.go":  "package damaged\nfunc Broken() {}\n",
		"notes.txt":       "before\n",
	}
	after := map[string]string{
		"one/a.go":        "package cache\nfunc One() { println(2) }\n",
		"two/a.go":        "package cache\nfunc Two() { println(2) }\n",
		"renamed/file.go": "package after\nfunc Added() {}\n",
		"broken/file.go":  "package damaged\nfunc Broken( {\n",
		"notes.txt":       "after\n",
	}
	repo, base, head := revisions(t, before, after)
	result, err := review.Compare(context.Background(), repo, base, head)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range result.Entries {
		location := entry.After
		if location == nil {
			location = entry.Before
		}
		expected := map[string]string{
			"one/a.go": "cache", "two/a.go": "cache", "gone/old.go": "retired",
			"renamed/file.go": "after", "broken/file.go": "damaged",
		}[location.Path]
		if location.Path == "renamed/file.go" && entry.Change == "deleted" {
			expected = "before"
		}
		if expected == "" {
			if entry.Package != nil {
				t.Errorf("non-Go entry has a package: %+v", entry)
			}
			continue
		}
		if entry.Package == nil || entry.Package.Name != expected || entry.Package.Directory != filepath.Dir(location.Path) {
			t.Errorf("entry has incorrect revision package: %+v", entry)
		}
	}
}

func TestFileMetadataRemainsVisible(t *testing.T) {
	repo, base, head := revisions(t, map[string]string{"sample.go": "package sample\nfunc A() {}\n"}, map[string]string{"sample.go": "package sample\nfunc B() {}\n"})
	git(t, repo, "update-index", "--chmod=+x", "sample.go")
	git(t, repo, "commit", "-qm", "executable")
	next := git(t, repo, "rev-parse", "HEAD")
	result, err := review.Compare(context.Background(), repo, head, next)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 1 || result.Entries[0].Kind != "file" || !strings.Contains(result.Entries[0].Diff, "new mode 100755") {
		t.Fatalf("mode-only changes lost: %+v", result)
	}
	mixed, err := review.Compare(context.Background(), repo, base, next)
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	for _, entry := range mixed.Entries {
		if entry.Kind != "file" {
			continue
		}
		files++
		if !strings.Contains(entry.Diff, "new mode 100755") || strings.Contains(entry.Diff, "func ") {
			t.Errorf("metadata entry lost mode change or repeats a symbol:\n%s", entry.Diff)
		}
	}
	if files != 1 {
		t.Fatalf("expected one metadata entry alongside symbols, got %d", files)
	}
}

func TestCompareRejectsInvalidRevisions(t *testing.T) {
	repo, base, head := revisions(t, map[string]string{"a.go": "package a\n"}, map[string]string{"a.go": "package b\n"})
	for _, ref := range []string{"missing-revision", "--help", "HEAD:a.go"} {
		_, err := review.Compare(context.Background(), repo, ref, head)
		if err == nil || !strings.Contains(err.Error(), "revision") {
			t.Fatalf("invalid base %q: %v", ref, err)
		}
	}
	result, err := review.Compare(context.Background(), repo, base, base)
	if err != nil || len(result.Entries) != 0 || result.Diff != "" {
		t.Fatalf("equal revisions: %+v, %v", result, err)
	}
}

func revisions(t *testing.T, before, after map[string]string) (string, string, string) {
	t.Helper()
	repo := t.TempDir()
	git(t, repo, "init", "-q")
	git(t, repo, "config", "user.name", "Test")
	git(t, repo, "config", "user.email", "test@example.invalid")
	write := func(files map[string]string) {
		for path, contents := range files {
			full := filepath.Join(repo, path)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(contents), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(before)
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "before")
	base := git(t, repo, "rev-parse", "HEAD")
	for path := range before {
		if err := os.Remove(filepath.Join(repo, path)); err != nil {
			t.Fatal(err)
		}
	}
	write(after)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "after")
	return repo, base, git(t, repo, "rev-parse", "HEAD")
}

func git(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}
