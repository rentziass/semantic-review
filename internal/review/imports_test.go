package review_test

import (
	"context"
	"strings"
	"testing"

	"semantic-review/internal/review"
)

func TestSemanticImports(t *testing.T) {
	tests := []struct {
		name, before, after string
		changes             map[string]string
		residual            []string
	}{
		{
			name:    "single imports replaced alongside function changes",
			before:  "package sample\nimport \"fmt\"\nfunc Run() { fmt.Println(1) }\n",
			after:   "package sample\nimport \"log\"\nfunc Run() { log.Println(2) }\n",
			changes: map[string]string{"fmt": "deleted", "log": "added"},
		},
		{
			name:     "grouped imports and alias change with unrelated build tag",
			before:   "//go:build linux\n\npackage sample\nimport (\n \"fmt\"\n old \"net/http\"\n)\n",
			after:    "//go:build darwin\n\npackage sample\nimport (\n \"fmt\"\n newalias \"net/http\"\n _ \"embed\"\n)\n",
			changes:  map[string]string{"net/http": "changed", "embed": "added"},
			residual: []string{"-//go:build linux", "+//go:build darwin"},
		},
		{
			name:    "new grouped imports do not leave scaffolding",
			before:  "package sample\n",
			after:   "package sample\nimport (\n \"fmt\"\n . \"strings\"\n)\n",
			changes: map[string]string{"fmt": "added", "strings": "added"},
		},
		{
			name:     "unattached comments are not hidden by imports",
			before:   "package sample\n// unrelated before\n\nimport \"fmt\"\n",
			after:    "package sample\n// unrelated after\n\nimport logger \"log\"\n",
			changes:  map[string]string{"fmt": "deleted", "log": "added"},
			residual: []string{"-// unrelated before", "+// unrelated after"},
		},
		{
			name:     "duplicate import paths stay unaccounted",
			before:   "package sample\nimport (\n a \"fmt\"\n b \"fmt\"\n)\n",
			after:    "package sample\nimport (\n a \"fmt\"\n c \"fmt\"\n)\n",
			changes:  map[string]string{},
			residual: []string{"b \"fmt\"", "c \"fmt\""},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo, base, head := revisions(t, map[string]string{"sample.go": test.before}, map[string]string{"sample.go": test.after})
			result, err := review.Compare(context.Background(), repo, base, head)
			if err != nil {
				t.Fatal(err)
			}
			found := map[string]string{}
			residual := ""
			for _, entry := range result.Entries {
				if entry.Kind == "file" {
					residual += entry.Diff
					continue
				}
				if entry.Kind != "import" {
					continue
				}
				found[entry.Name] = entry.Change
				if entry.Import == nil || entry.Import.Path != entry.Name {
					t.Fatalf("import identity missing: %+v", entry)
				}
				if !strings.Contains(entry.Diff, entry.Name) {
					t.Errorf("import patch missing path: %+v", entry)
				}
				if entry.Name == "net/http" && (*entry.Import.BeforeAlias != "old" || *entry.Import.AfterAlias != "newalias") {
					t.Errorf("alias change missing: %+v", entry.Import)
				}
				if (entry.Before != nil && entry.Before.Path != "sample.go") || (entry.After != nil && entry.After.Path != "sample.go") {
					t.Errorf("file-local owner missing: %+v", entry)
				}
			}

			if len(found) != len(test.changes) {
				t.Fatalf("unexpected import entries: %v, want %v", found, test.changes)
			}
			for name, change := range test.changes {
				if found[name] != change {
					t.Errorf("%s: got %s want %s", name, found[name], change)
				}
				if strings.Contains(residual, `"`+name+`"`) {
					t.Errorf("import repeated in residual: %s", residual)
				}
			}
			for _, text := range test.residual {
				if !strings.Contains(residual, text) {
					t.Errorf("missing uncovered change %q: %s", text, residual)
				}
			}
			if len(test.residual) == 0 && residual != "" {
				t.Errorf("unexpected residual: %s", residual)
			}
			if result.Diff == "" {
				t.Error("ordinary diff missing")
			}
		})
	}
}

func TestImportsRemainFileLocal(t *testing.T) {
	before := map[string]string{"a.go": "package sample\nimport \"fmt\"\n", "b.go": "package sample\nimport \"fmt\"\n"}
	after := map[string]string{"a.go": "package sample\nimport first \"fmt\"\n", "b.go": "package sample\nimport second \"fmt\"\n"}
	repo, base, head := revisions(t, before, after)
	result, err := review.Compare(context.Background(), repo, base, head)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, entry := range result.Entries {
		if entry.Kind != "import" || entry.After == nil || entry.Import == nil {
			t.Fatalf("unexpected entry: %+v", entry)
		}
		found[entry.After.Path] = *entry.Import.AfterAlias
	}
	if len(found) != 2 || found["a.go"] != "first" || found["b.go"] != "second" {
		t.Fatalf("imports in different files were conflated: %v", found)
	}
}
