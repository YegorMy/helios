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
	"testing"
	"time"
)

type observationTransport func(*http.Request) (*http.Response, error)

func (f observationTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestObservationVoyage(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("VOYAGEAI_API_KEY", "fixture-key")
	write("a.md", "first\n")
	a := commit("A")
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git("branch", "base", a)
	tree := filepath.Join(root, "tree")
	git("worktree", "add", "-q", "-b", "other", tree)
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
	requests := 0
	failAt := 0
	old := http.DefaultTransport
	http.DefaultTransport = observationTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			InputType string `json:"input_type"`
		}
		if r.URL.String() != "https://api.voyageai.com/v1/embeddings" || json.NewDecoder(r.Body).Decode(&body) != nil || body.InputType != "document" {
			t.Fatal("unexpected request")
		}
		requests++
		status, response := 200, `{"data":[{"index":0,"embedding":[1,2]}],"usage":{"total_tokens":17}}`
		if requests == failAt {
			status, response = 503, `{}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	store, err := Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Prepare(ctx, ""); err != nil {
		t.Fatal(err)
	}
	write("a.md", "first\nbase change\n")
	b := commit("B")
	git("branch", "-f", "base", b)
	write("a.md", "first\nbase change\nwork one\nwork two\n")
	if err := os.WriteFile(filepath.Join(tree, "a.md"), []byte("other change\n"), 0600); err != nil {
		t.Fatal(err)
	}
	observation, err := OpenObservation(ctx, store, "", []string{repo, tree})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := now
	observation.now = func() time.Time { return clock }
	failAt = 4
	step := observation.Step(ctx, now)
	if step.BaseErr != nil || !step.Base.Semantic.Updated ||
		step.EmbeddingTokens != 34 || requests != 4 || len(step.Group.Errors) != 1 ||
		!strings.Contains(step.Group.Errors[0].Err.Error(), "paused until") || !strings.Contains(step.Group.Errors[0].Err.Error(), "503") {
		t.Fatalf("failed step: %+v requests=%d", step, requests)
	}
	write("a.md", "next base\n")
	c := commit("C")
	git("branch", "-f", "base", c)
	clock = now.Add(time.Minute - time.Second)
	next := observation.Step(ctx, clock)
	if requests != 4 || next.EmbeddingTokens != 0 || next.Base.Target != c || len(next.Group.Checked) != 0 ||
		next.Base.Semantic.Err == nil || !strings.Contains(next.Base.Semantic.Err.Error(), now.Add(time.Minute).Format(time.RFC3339)) {
		t.Fatalf("paused step: %+v requests=%d", next, requests)
	}
	clock, failAt = now.Add(time.Minute), 5
	again := observation.Step(ctx, clock)
	if requests != 5 || again.Base.Semantic.Err == nil || !strings.Contains(again.Base.Semantic.Err.Error(), clock.Add(2*time.Minute).Format(time.RFC3339)) {
		t.Fatalf("second failure: %+v requests=%d", again, requests)
	}
	clock = clock.Add(2 * time.Minute)
	resumed := observation.Step(ctx, clock)
	if resumed.Base.Semantic.Err != nil || !resumed.Base.Semantic.Updated || len(resumed.Group.Errors) != 0 ||
		len(resumed.Group.Checked) != 2 || resumed.EmbeddingTokens == 0 || observation.delay != 0 {
		t.Fatalf("resumed step: %+v requests=%d", resumed, requests)
	}
	if stop := observation.Stop(ctx, now); stop.CloseErr != nil || len(stop.Group.Errors) != 0 {
		t.Fatalf("stop: %+v", stop)
	}
}
