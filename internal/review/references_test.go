package review_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"semantic-review/internal/review"
)

func TestWorkingTreeReferences(t *testing.T) {
	before := map[string]string{
		"go.mod": "module example.test/references\n\ngo 1.23\n",
		"api.go": "package sample\nfunc Run() int { return 1 }\nfunc Gone() {}\nfunc init() { println(1) }\ntype Box[T any] struct { Value T }\nfunc (b *Box[T]) Get() T { return b.Value }\nconst Limit = 1\nvar Value = 1\n",
	}
	after := map[string]string{
		"go.mod":          before["go.mod"],
		"api.go":          "package sample\nfunc Run() int { return 2 }\nfunc Idle() {}\nfunc init() { println(2) }\ntype Box[T any] struct { Value T; Extra int }\nfunc (b *Box[T]) Get() T { v := b.Value; return v }\nconst Limit = 2\nvar Value = 2\n",
		"use.go":          "package sample\nfunc Call() int {\n b := Box[int]{Value: Limit}\n _ = b.Get()\n return Run() + Value\n}\nfunc Shadow() { Run := func() {}; Run() }\n",
		"consumer/use.go": "package consumer\nimport sample \"example.test/references\"\n//line imaginary.go:500\nvar π = 1; var Result = sample.Run()\n",
		"api_test.go":     "package sample_test\nimport sample \"example.test/references\"\nimport \"testing\"\nfunc TestRun(t *testing.T) { _ = sample.Run() }\n",
		"excluded.go":     "//go:build reference_test_excluded\n\npackage sample\nfunc Excluded() { println(2) }\n",
	}
	repo, base, head := revisions(t, before, after)
	result, err := review.Compare(context.Background(), repo, base, head)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range result.Entries {
		if entry.References != nil {
			t.Fatal("default comparison unexpectedly analyzed references")
		}
	}
	// Review revisions stay fixed while declarations move and new callers appear on disk.
	current := "\n\n" + after["api.go"]
	if err := os.Remove(filepath.Join(repo, "api.go")); err != nil {
		t.Fatal(err)
	}
	writeReferenceFile(t, repo, "moved.go", current)
	writeReferenceFile(t, repo, "current.go", "package sample\nfunc Current() int { return Run() }\nfunc init() {}\n")
	writeReferenceFile(t, repo, "other/use.go", "package sample\nfunc Run() {}\nfunc Call() { Run() }\n")
	review.EnrichReferences(context.Background(), &result)
	if result.ReferenceAnalysis == nil || result.ReferenceAnalysis.Status != "ok" {
		t.Fatalf("analysis failed: %+v", result.ReferenceAnalysis)
	}
	expected := map[string]int{"Run": 4, "Idle": 0, "Box": 2, "Box.Get": 1, "Limit": 1, "Value": 1}
	for _, entry := range result.Entries {
		references := entry.References
		if references == nil {
			t.Fatalf("%s has no reference outcome", entry.Name)
		}
		if entry.Kind == "import" {
			if references.Status != "unavailable" || references.Locations != nil {
				t.Errorf("import should not be analyzed as a package-level declaration: %+v", references)
			}
			continue
		}
		if entry.Name == "Gone" || entry.Name == "Excluded" {
			if references.Status != "unavailable" || references.Locations != nil {
				t.Errorf("missing declaration reported as successful: %+v", references)
			}
			continue
		}
		if entry.Name == "init" {
			if references.Status != "ambiguous" || references.Declaration != nil {
				t.Errorf("ambiguous init resolved: %+v", references)
			}
			continue
		}
		count, check := expected[entry.Name]
		if !check {
			continue
		}
		if references.Status != "ok" || references.Locations == nil || len(references.Locations) != count {
			t.Errorf("%s: expected %d uses, got %+v", entry.Name, count, references)
			continue
		}
		if references.Declaration.Path != "moved.go" || references.Declaration.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(current))) {
			t.Errorf("%s reused a revision location or hash: %+v", entry.Name, references.Declaration)
		}
		for _, location := range references.Locations {
			data, err := os.ReadFile(filepath.Join(repo, location.Path))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(string(data), "\n")
			name := entry.Name
			if name == "Box.Get" {
				name = "Get"
			}
			if location.Line != location.EndLine || lines[location.Line-1][location.Column-1:location.EndColumn-1] != name {
				t.Errorf("%s: invalid physical byte range %+v", entry.Name, location)
			}
			if location.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Errorf("%s: reference hash does not identify source", entry.Name)
			}
		}
	}
	// Even a deleted review symbol can exist in the currently checked-out older version.
	git(t, repo, "checkout", "-q", base, "--", "api.go")
	if err := os.Remove(filepath.Join(repo, "moved.go")); err != nil {
		t.Fatal(err)
	}
	review.EnrichReferences(context.Background(), &result)
	for _, entry := range result.Entries {
		if entry.Name == "Gone" && (entry.References.Status != "ok" || len(entry.References.Locations) != 0) {
			t.Errorf("deleted review symbol ignored in current tree: %+v", entry.References)
		}
	}
}

func TestReferenceFailuresAreNotZeroUses(t *testing.T) {
	for _, test := range []struct {
		name string
		edit string
	}{
		{name: "type error", edit: "package sample\nfunc Run() int { return missing }\n"},
		{name: "parse error", edit: "package sample\nfunc Run("},
		{name: "cgo", edit: "package sample\nimport \"C\"\nfunc Run() int { return 2 }\n"},
		{name: "missing module"},
		{name: "canceled"},
	} {
		t.Run(test.name, func(t *testing.T) {
			mod := "module example.test/references\n\ngo 1.23\n"
			repo, base, head := revisions(t,
				map[string]string{"go.mod": mod, "api.go": "package sample\nfunc Run() int { return 1 }\n"},
				map[string]string{"go.mod": mod, "api.go": "package sample\nfunc Run() int { return 2 }\n"})
			result, err := review.Compare(context.Background(), repo, base, head)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if test.edit != "" {
				writeReferenceFile(t, repo, "api.go", test.edit)
			}
			if test.name == "canceled" {
				cancel()
			}
			if test.name == "missing module" {
				if err := os.Remove(filepath.Join(repo, "go.mod")); err != nil {
					t.Fatal(err)
				}
			}
			review.EnrichReferences(ctx, &result)
			if result.ReferenceAnalysis.Status != "error" || result.ReferenceAnalysis.Reason == "" {
				t.Fatalf("failed analysis looks successful: %+v", result.ReferenceAnalysis)
			}
			for _, entry := range result.Entries {
				if entry.References.Status != "error" || entry.References.Locations != nil || entry.References.Declaration != nil {
					t.Errorf("failed entry looks successful: %+v", entry.References)
				}
			}
		})
	}
}

func writeReferenceFile(t *testing.T, repo, path, source string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, path)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, path), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
}
