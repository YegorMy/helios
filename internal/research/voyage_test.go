package research

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/index"
)

type voyageTransport func(*http.Request) (*http.Response, error)

func (f voyageTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSearchVoyage(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("VOYAGEAI_API_KEY", "test-key")
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s: %v", out, err)
		}
	}
	git("init", "-q")
	git("symbolic-ref", "HEAD", "refs/heads/base")
	for i := 0; i < 8; i++ {
		if err := os.WriteFile(filepath.Join(repo, fmt.Sprintf("doc%d.md", i)), []byte("orchard harvest\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
	ctx := context.Background()
	config, err := index.ConfigPath(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`{"base_ref":"refs/heads/base","semantic":{"embedder":{"provider":"voyageai","model":"test","deployment_revision":"1","dimensions":2,"endpoint":"https://api.voyageai.com/v1/embeddings"},"reranker":{"provider":"voyageai","model":"r","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":30},"allow_voyage":true},"storage":{"directory":%q}}`, filepath.Join(root, "data"))
	if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := index.Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	var stages []string
	mode := ""
	var cancel context.CancelFunc
	old := http.DefaultTransport
	http.DefaultTransport = voyageTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Input     []string `json:"input"`
			InputType string   `json:"input_type"`
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
			TopK      int      `json:"top_k"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		status, response := 200, ""
		switch r.URL.Path {
		case "/v1/embeddings":
			stages = append(stages, body.InputType)
			if body.InputType == "query" {
				if len(body.Input) != 1 || body.Input[0] != "quantum nebula" {
					t.Fatalf("query input: %v", body.Input)
				}
				if mode == "timeout" {
					return nil, context.DeadlineExceeded
				}
				response = `{"data":[{"index":0,"embedding":[1,0]}],"usage":{"total_tokens":11}}`
			} else if body.InputType == "document" {
				data := make([]map[string]any, len(body.Input))
				for i, input := range body.Input {
					vector := []float32{1, 0}
					if strings.Contains(input, "doc7.md") {
						vector = []float32{1, 1}
					}
					data[i] = map[string]any{"index": i, "embedding": vector}
				}
				b, _ := json.Marshal(map[string]any{"data": data, "usage": map[string]int{"total_tokens": 17}})
				response = string(b)
			} else {
				t.Fatalf("unexpected input type %q", body.InputType)
			}
		case "/v1/rerank":
			stages = append(stages, "rerank")
			if len(body.Documents) != 8 || body.TopK != 6 || !strings.HasSuffix(body.Query, "Query: quantum nebula") || !strings.Contains(body.Documents[7], "doc7.md") {
				t.Fatalf("rerank request: %+v", body)
			}
			if mode == "cancel" {
				cancel()
				return nil, context.Canceled
			}
			if mode == "fail" {
				status, response = 503, `{}`
			} else {
				response = `{"data":[{"index":7,"relevance_score":0},{"index":0,"relevance_score":0},{"index":1,"relevance_score":0},{"index":2,"relevance_score":0},{"index":3,"relevance_score":0},{"index":4,"relevance_score":0}],"usage":{"total_tokens":23}}`
			}
		default:
			t.Fatalf("unexpected URL %s", r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	q := Query{Question: "quantum nebula"}
	missing, err := Search(ctx, q, store)
	if err != nil || missing.Semantic.Status != "unavailable" || missing.Usage != nil || len(stages) != 0 {
		t.Fatalf("missing index: %+v, %v, %v", missing, err, stages)
	}
	build, err := store.Prepare(ctx, "")
	if err != nil || build.EmbeddingTokens != 17 {
		t.Fatalf("prepare: %+v, %v", build, err)
	}
	result, err := Search(ctx, q, store)
	if err != nil || result.Semantic.Status != "exact" || result.Usage == nil || *result.Usage != (Usage{11, 23}) || len(result.Hits) != 6 || result.Hits[0].Path != "doc7.md" {
		t.Fatalf("search: %+v, %v", result, err)
	}
	if strings.Join(stages, ",") != "document,query,rerank" {
		t.Fatalf("stages: %v", stages)
	}
	nav, err := Search(ctx, Query{Question: q.Question, Paths: []string{"doc0.md"}}, store)
	if err != nil || nav.Semantic.Reason != "explicit_navigation" || nav.Usage != nil || len(stages) != 3 {
		t.Fatalf("navigation: %+v, %v, %v", nav, err, stages)
	}
	mode = "fail"
	failed, err := Search(ctx, q, store)
	if err != nil || failed.Semantic.Status != "unavailable" || !strings.Contains(failed.Semantic.Reason, "rerank") || failed.Usage == nil || *failed.Usage != (Usage{11, 0}) || len(failed.Hits) != 0 {
		t.Fatalf("rerank failure: %+v, %v", failed, err)
	}
	mode = "timeout"
	timed, err := Search(ctx, q, store)
	if err != nil || timed.Semantic.Status != "unavailable" || !strings.Contains(timed.Semantic.Reason, "semantic query") || timed.Usage == nil || *timed.Usage != (Usage{}) {
		t.Fatalf("transport timeout: %+v, %v", timed, err)
	}
	mode = "cancel"
	cancelCtx, cancelFunc := context.WithCancel(ctx)
	cancel = cancelFunc
	defer cancel()
	_, err = Search(cancelCtx, q, store)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "embedding_tokens=11 rerank_tokens=0") {
		t.Fatalf("cancel: %v", err)
	}
}
