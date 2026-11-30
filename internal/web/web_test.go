package web_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"semantic-review/internal/review"
	"semantic-review/internal/web"
)

func TestReviewDocument(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v: %s", err, output)
		}
	}
	write := func(path, source string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, path), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	git("config", "user.email", "test@example.invalid")
	git("config", "user.name", "Test")
	write("sample.go", "package sample\nfunc Run() int { return 1 }\n")
	write("notes.txt", "before\n")
	git("add", ".")
	git("commit", "-qm", "before")
	write("sample.go", "package renamed\nfunc Run() int { return 2 }\n")
	write("notes.txt", "<script>alert('repository content')</script>\n")
	git("add", ".")
	git("commit", "-qm", "after")
	// Unsaved checkout changes must not leak into the review snapshot.
	write("sample.go", "working tree only\n")
	result, err := review.Compare(context.Background(), repo, "HEAD~1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := web.NewHandler(result)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", "http://127.0.0.1:1234/api/review", nil)
	response := httptest.NewRecorder()
	handler(response, request)
	if response.Code != 200 {
		t.Fatalf("status = %d: %s", response.Code, response.Body)
	}
	var document review.Result
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Entries) != 3 || !strings.Contains(document.Diff, "+func Run() int { return 2 }") ||
		!strings.Contains(document.Diff, "<script>") || strings.Contains(document.Diff, "working tree only") {
		t.Fatalf("incomplete revision review: %+v", document)
	}
	if document.Base == "HEAD~1" || document.Head == "HEAD" {
		t.Fatal("document must identify resolved revisions")
	}
	for _, entry := range document.Entries {
		if entry.Kind == "function" && (entry.Package == nil || entry.Package.Name != "renamed") {
			t.Fatalf("lost package identity: %+v", entry)
		}
	}
}

func TestLocalReadOnlyBoundary(t *testing.T) {
	handler, err := web.NewHandler(review.Result{Entries: []review.Entry{}})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, method, url, origin, site string
		status                          int
	}{
		{name: "local page", method: "GET", url: "http://localhost:1234/", status: 200},
		{name: "local asset", method: "GET", url: "http://127.0.0.1:1234/app.js", status: 200},
		{name: "unknown path", method: "GET", url: "http://localhost:1234/repository", status: 404},
		{name: "no writes", method: "POST", url: "http://localhost:1234/api/review", status: 405},
		{name: "rebound host", method: "GET", url: "http://evil.example/api/review", status: 403},
		{name: "foreign origin", method: "GET", url: "http://localhost:1234/api/review", origin: "https://evil.example", status: 403},
		{name: "foreign port", method: "GET", url: "http://localhost:1234/api/review", origin: "http://localhost:9999", status: 403},
		{name: "cross-site request", method: "GET", url: "http://localhost:1234/api/review", site: "cross-site", status: 403},
		{name: "open page from another app", method: "GET", url: "http://localhost:1234/", site: "cross-site", status: 200},
		{name: "same origin", method: "GET", url: "http://localhost:1234/api/review", origin: "http://localhost:1234", site: "same-origin", status: 200},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.url, nil)
			request.Header.Set("Origin", test.origin)
			request.Header.Set("Sec-Fetch-Site", test.site)
			response := httptest.NewRecorder()
			handler(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d", response.Code, test.status)
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("repository responses must not be cached")
			}
		})
	}
}
