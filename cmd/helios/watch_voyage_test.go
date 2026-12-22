package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/watch"
)

func TestWatchVoyage(t *testing.T) {
	repo := watchFixture(t, `{"embedder":{"provider":"voyageai","model":"test","deployment_revision":"1","dimensions":2,"endpoint":"https://api.voyageai.com/v1/embeddings"},"reranker":{"provider":"voyageai","model":"r","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":30},"allow_voyage":true}`)
	t.Setenv("VOYAGEAI_API_KEY", "")
	keys := make(chan string, 16)
	old := http.DefaultTransport
	http.DefaultTransport = prepareTransport(func(r *http.Request) (*http.Response, error) {
		keys <- strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		body := `{"data":[{"index":0,"embedding":[1,2]}],"usage":{"total_tokens":17}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	next := func() string {
		t.Helper()
		select {
		case key := <-keys:
			return key
		case <-time.After(20 * time.Second):
			t.Fatal("no request")
			return ""
		}
	}
	if out := invoke(t, "first-key\n", "key"); out != "" {
		t.Fatalf("key output: %q", out)
	}
	invoke(t, "", "watch", "--folder", repo, "--base-ref", "refs/heads/base")
	stop := serveWatch(t)
	defer stop()
	if key := next(); key != "first-key" {
		t.Fatalf("first request key: %q", key)
	}
	listed(t, func(l watch.List) bool { return len(l.Folders) == 1 && l.Folders[0].State == "current" })
	invoke(t, "second-key\n", "key")
	if err := os.WriteFile(filepath.Join(repo, "a.md"), []byte("edited\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if key := next(); key != "second-key" {
		t.Fatalf("replaced key: %q", key)
	}
}
