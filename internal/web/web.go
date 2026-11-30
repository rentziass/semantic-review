// Package web serves an immutable review document on the loopback interface.
package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"semantic-review/internal/review"
)

//go:embed index.html app.css app.js
var assets embed.FS

// NewHandler exposes only the review snapshot and bundled assets, never the checkout.
func NewHandler(result review.Result) (http.HandlerFunc, error) {
	document, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("encoding review document: %w", err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			http.Error(w, "Only localhost requests are allowed.", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			parsed, err := url.Parse(origin)
			if err != nil || parsed.Scheme != "http" || parsed.Host != r.Host {
				http.Error(w, "Cross-origin requests are not allowed.", http.StatusForbidden)
				return
			}
		}
		if r.URL.Path == "/api/review" && r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "Cross-site requests are not allowed.", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "This review is read-only.", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/api/review" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			if r.Method == http.MethodGet {
				_, _ = w.Write(document)
			}
			return
		}
		files := map[string]string{"/": "index.html", "/app.css": "app.css", "/app.js": "app.js"}
		name, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		data, err := assets.ReadFile(name)
		if err != nil {
			http.Error(w, "Unable to read bundled asset.", http.StatusInternalServerError)
			return
		}
		contentTypes := map[string]string{"index.html": "text/html", "app.css": "text/css", "app.js": "text/javascript"}
		w.Header().Set("Content-Type", contentTypes[name]+"; charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = w.Write(data)
		}
	}, nil
}

// Serve runs a loopback-only server until ctx is cancelled and prints its URL.
func Serve(ctx context.Context, result review.Result, port int, output io.Writer) error {
	handler, err := NewHandler(result)
	if err != nil {
		return fmt.Errorf("preparing web review: %w", err)
	}
	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("listening on localhost: %w", err)
	}
	defer listener.Close()
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       time.Minute,
	}
	if _, err := fmt.Fprintf(output, "Semantic review: http://%s\nRead-only revision snapshot. Press Ctrl+C to stop.\n", listener.Addr()); err != nil {
		return fmt.Errorf("printing review URL: %w", err)
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := server.Shutdown(shutdown); err != nil {
				// Shutdown has timed out; release remaining connections.
				_ = server.Close()
			}
		case <-done:
		}
	}()
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serving web review: %w", err)
	}
	return nil
}
