package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/semantic"
)

type prepareTransport func(*http.Request) (*http.Response, error)

func (f prepareTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPrepareVoyage(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("VOYAGEAI_API_KEY", "test-key")
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("symbolic-ref", "HEAD", "refs/heads/base")
	commit := func(text string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "a.md"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "a.md")
		git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "update")
		return git("rev-parse", "HEAD")
	}
	firstSHA := commit("first\n")
	ctx := context.Background()
	invoke := func(args ...string) (string, error) {
		t.Helper()
		var out bytes.Buffer
		err := run(ctx, args, strings.NewReader(""), &out)
		return out.String(), err
	}
	config, err := invoke("config-path", "--repo", repo)
	if err != nil {
		t.Fatal(err)
	}
	config = strings.TrimSpace(config)
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`{"base_ref":"refs/heads/base","semantic":{"embedder":{"provider":"voyageai","model":"test","deployment_revision":"1","dimensions":2,"endpoint":"https://api.voyageai.com/v1/embeddings"},"reranker":{"provider":"voyageai","model":"r1","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":30},"allow_voyage":false,"text_chunk_lines":1,"batch_tokens":1},"storage":{"directory":%q}}`, filepath.Join(root, "data"))
	writeConfig := func(text string) {
		t.Helper()
		if err := os.WriteFile(config, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var sent [][]string
	failAt := 0
	old := http.DefaultTransport
	http.DefaultTransport = prepareTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://api.voyageai.com/v1/embeddings" || r.Method != http.MethodPost {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL)
		}
		var body struct {
			Input     []string `json:"input"`
			InputType string   `json:"input_type"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.InputType != "document" {
			t.Fatalf("request: %+v, %v", body, err)
		}
		sent = append(sent, body.Input)
		status, response := 200, `{"data":[{"index":0,"embedding":[1,2]}],"usage":{"total_tokens":17}}`
		if len(sent) == failAt {
			status, response = 503, `{}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	writeConfig(settings)
	out, err := invoke("prepare", "--repo", repo)
	if err == nil || !strings.Contains(err.Error(), "allow_voyage") || out != "" || len(sent) != 0 {
		t.Fatalf("consent: out=%q err=%v requests=%d", out, err, len(sent))
	}
	settings = strings.Replace(settings, `"allow_voyage":false`, `"allow_voyage":true`, 1)
	writeConfig(settings)
	out, err = invoke("prepare", "--repo", repo)
	var result struct {
		Revision        string `json:"revision"`
		New             int    `json:"new"`
		EmbeddingTokens int    `json:"embedding_tokens"`
	}
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.Revision != firstSHA || result.New != 1 || result.EmbeddingTokens != 17 {
		t.Fatalf("first: out=%q err=%v", out, err)
	}
	settings = strings.Replace(settings, `"model":"r1"`, `"model":"r2"`, 1)
	writeConfig(settings)
	out, err = invoke("prepare", "--repo", repo)
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.Revision != firstSHA || result.EmbeddingTokens != 0 || len(sent) != 1 {
		t.Fatalf("reuse: out=%q err=%v requests=%d", out, err, len(sent))
	}
	commit("first\nsecond\nthird\n")
	failAt = 3
	out, err = invoke("prepare", "--repo", repo)
	if err == nil || !strings.Contains(err.Error(), "embedding_tokens=17") || !strings.Contains(err.Error(), "503") ||
		!strings.Contains(err.Error(), "only received usage") || !strings.Contains(err.Error(), "saved batches are kept") || out != "" ||
		!reflect.DeepEqual(sent, [][]string{{"# a.md\n# Lines 1-1\n\nfirst"}, {"# a.md\n# Lines 2-2\n\nsecond"}, {"# a.md\n# Lines 3-3\n\nthird"}}) {
		t.Fatalf("delta: out=%q err=%v sent=%v", out, err, sent)
	}
	store, err := index.Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := store.SemanticProfile()
	if err != nil {
		t.Fatal(err)
	}
	dbPath, _, err := store.Storage()
	if err != nil {
		t.Fatal(err)
	}
	db, err := catalog.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	view, err := db.View(ctx, profile.Contract, "")
	if err != nil || view.Version != firstSHA {
		t.Fatalf("view=%+v err=%v", view, err)
	}
	failAt = 0
	out, err = invoke("prepare", "--repo", repo)
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.EmbeddingTokens != 17 || result.New != 1 || len(sent) != 4 ||
		!reflect.DeepEqual(sent[3], sent[2]) {
		t.Fatalf("retry: out=%q err=%v sent=%v", out, err, sent)
	}
	var texts []string
	err = db.Walk(ctx, view.FamilyID, "", func(o semantic.Occurrence, _ []float32) error {
		texts = append(texts, o.Text)
		return nil
	})
	if err != nil || strings.Join(texts, "|") != "first|second|third" {
		t.Fatalf("index after retry: %q %v", texts, err)
	}
	localSettings := strings.Replace(settings, `"provider":"voyageai","model":"test","deployment_revision":"1","dimensions":2,"endpoint":"https://api.voyageai.com/v1/embeddings"`, `"provider":"local","dimensions":2`, 1)
	localSettings = strings.Replace(localSettings, `"allow_voyage":true`, `"allow_voyage":false`, 1)
	writeConfig(localSettings)
	out, err = invoke("prepare", "--repo", repo)
	if err != nil || json.Unmarshal([]byte(out), &result) != nil || result.EmbeddingTokens != 0 || len(sent) != 4 {
		t.Fatalf("local: out=%q err=%v requests=%d", out, err, len(sent))
	}
	localProfile, err := semantic.ParseProfile([]byte(`{"embedder":{"provider":"local","dimensions":2},"reranker":{"provider":"voyageai","model":"r","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":30}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := semantic.VoyageForProfile(localProfile); err == nil || !strings.Contains(err.Error(), "allow_voyage") {
		t.Fatalf("reranker consent: %v", err)
	}
}
