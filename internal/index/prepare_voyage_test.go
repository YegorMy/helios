package index

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConcurrentPrepareVoyage(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("VOYAGEAI_API_KEY", "fixture-key")
	write("a.md", "first\nsecond\n")
	a := commit("A")
	if out, err := exec.Command("git", "-C", repo, "branch", "base", a).CombinedOutput(); err != nil {
		t.Fatalf("git branch: %s: %v", out, err)
	}
	ctx := context.Background()
	config, err := ConfigPath(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`{"base_ref":"refs/heads/base","semantic":{"embedder":{"provider":"voyageai","model":"test","deployment_revision":"1","dimensions":2,"endpoint":"https://api.voyageai.com/v1/embeddings"},"reranker":{"provider":"voyageai","model":"r","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":30},"allow_voyage":true,"text_chunk_lines":1,"batch_tokens":1},"storage":{"directory":%q}}`, filepath.Join(root, "data"))
	if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	sent := make(map[string]int)
	requests := 0
	second := make(chan struct{})
	old := http.DefaultTransport
	http.DefaultTransport = observationTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		mu.Lock()
		for _, input := range body.Input {
			sent[input]++
		}
		requests++
		n := requests
		if n == 2 {
			close(second)
		}
		mu.Unlock()
		if n == 1 {
			// Hold the first batch unsaved so that an unlocked writer would send it too.
			select {
			case <-second:
			case <-time.After(time.Second):
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"index":0,"embedding":[1,2]}],"usage":{"total_tokens":17}}`)), Header: make(http.Header)}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	store, err := Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	// The catalog exists, so the writers can only collide on the missing inputs.
	path, _, err := store.Storage()
	if err != nil {
		t.Fatal(err)
	}
	c, err := openCatalog(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := store.Prepare(ctx, "")
			errs <- err
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	if len(sent) != 2 {
		t.Fatalf("inputs: %v", sent)
	}
	for input, count := range sent {
		if count != 1 {
			t.Errorf("input %q sent %d times", input, count)
		}
	}
}
