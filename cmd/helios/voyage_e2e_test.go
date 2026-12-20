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
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/mcpserver"
	"github.com/YegorMy/helios/internal/research"
	"github.com/YegorMy/helios/internal/source"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestVoyageCLIAndMCP(t *testing.T) {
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
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q")
	git("symbolic-ref", "HEAD", "refs/heads/base")
	for _, name := range []string{"visible.md", "shown.md", "changed.md", "deleted.md", "excluded.md"} {
		write(name, name+" original")
	}
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
	head := git("rev-parse", "HEAD")
	ctx := context.Background()
	config, err := index.ConfigPath(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`{"base_ref":"refs/heads/base","exclude":["excluded.md"],"semantic":{"embedder":{"provider":"voyageai","model":"test","deployment_revision":"1","dimensions":2,"endpoint":"https://api.voyageai.com/v1/embeddings"},"reranker":{"provider":"voyageai","model":"r","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":30},"allow_voyage":true},"storage":{"directory":%q}}`, filepath.Join(root, "data"))
	if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}

	type request struct {
		URL       string
		Input     []string `json:"input"`
		InputType string   `json:"input_type"`
		Query     string   `json:"query"`
		Documents []string `json:"documents"`
		TopK      int      `json:"top_k"`
	}
	var mu sync.Mutex
	var requests []request
	old := http.DefaultTransport
	http.DefaultTransport = prepareTransport(func(r *http.Request) (*http.Response, error) {
		var body request
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		body.URL = r.URL.String()
		mu.Lock()
		requests = append(requests, body)
		mu.Unlock()
		var response []byte
		switch {
		case r.Method == http.MethodPost && body.URL == "https://api.voyageai.com/v1/embeddings" && (body.InputType == "document" || body.InputType == "query"):
			data := make([]map[string]any, len(body.Input))
			for i := range body.Input {
				data[i] = map[string]any{"index": i, "embedding": []float32{1, 1}}
			}
			tokens := 17
			if body.InputType == "query" {
				tokens = 11
			}
			response, _ = json.Marshal(map[string]any{"data": data, "usage": map[string]int{"total_tokens": tokens}})
		case r.Method == http.MethodPost && body.URL == "https://api.voyageai.com/v1/rerank":
			response = []byte(`{"data":[{"index":0,"relevance_score":0.8}],"usage":{"total_tokens":23}}`)
		default:
			return nil, fmt.Errorf("unexpected request %s %s", r.Method, body.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(response)), Header: make(http.Header)}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	snapshot := func() []request {
		mu.Lock()
		defer mu.Unlock()
		return append([]request(nil), requests...)
	}
	var prepared bytes.Buffer
	if err := run(ctx, []string{"prepare", "--repo", repo}, strings.NewReader(""), &prepared); err != nil {
		t.Fatal(err)
	}
	var inputs []string
	for _, r := range snapshot() {
		if r.InputType != "document" {
			t.Fatalf("unexpected prepare request: %+v", r)
		}
		inputs = append(inputs, r.Input...)
	}
	sort.Strings(inputs)
	wantInputs := []string{
		"# changed.md\n# Lines 1-1\n\nchanged.md original",
		"# deleted.md\n# Lines 1-1\n\ndeleted.md original",
		"# shown.md\n# Lines 1-1\n\nshown.md original",
		"# visible.md\n# Lines 1-1\n\nvisible.md original",
	}
	if !reflect.DeepEqual(inputs, wantInputs) {
		t.Fatalf("document inputs: %q", inputs)
	}
	write("changed.md", "changed after preparation\n")
	if err := os.Remove(filepath.Join(repo, "deleted.md")); err != nil {
		t.Fatal(err)
	}
	store, err := index.Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	server := mcpserver.New(func(ctx context.Context, q research.VectorQuery) (research.VectorResult, error) {
		return research.Vector(ctx, q, store)
	}, func(ctx context.Context, q research.GraphQuery) (research.GraphResult, error) {
		return research.Graph(ctx, q, store)
	})
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { serverSession.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	startGraph := len(snapshot())
	var graphOut bytes.Buffer
	if err := run(ctx, []string{"graph", "--repo", repo}, strings.NewReader(`{"symbols":["Price"]}`), &graphOut); err != nil {
		t.Fatal(err)
	}
	graphResult, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "graph_search", Arguments: research.GraphQuery{Symbols: []string{"Price"}}})
	if err != nil || graphResult.IsError || len(snapshot()) != startGraph {
		t.Fatalf("graph made provider requests: result=%+v err=%v requests=%+v", graphResult, err, snapshot()[startGraph:])
	}
	q := research.VectorQuery{Question: "quantum nebula", Worktree: true, Shown: source.ShownLines{"shown.md": {{Start: 1, End: 1}}}}
	queryJSON, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	var cliOut bytes.Buffer
	start := len(snapshot())
	if err := run(ctx, []string{"vector", "--repo", repo}, bytes.NewReader(queryJSON), &cliOut); err != nil {
		t.Fatal(err)
	}
	var cli research.VectorResult
	if err := json.Unmarshal(cliOut.Bytes(), &cli); err != nil {
		t.Fatal(err)
	}
	cliRequests := snapshot()[start:]
	start = len(snapshot())
	mcpResult, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "vector_search", Arguments: q})
	if err != nil || mcpResult.IsError {
		t.Fatalf("MCP: result=%+v err=%v", mcpResult, err)
	}
	raw, err := json.Marshal(mcpResult.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var mcpOutput research.VectorResult
	if err := json.Unmarshal(raw, &mcpOutput); err != nil {
		t.Fatal(err)
	}
	mcpRequests := snapshot()[start:]
	for _, rs := range [][]request{cliRequests, mcpRequests} {
		if len(rs) != 2 || rs[0].InputType != "query" || !reflect.DeepEqual(rs[0].Input, []string{q.Question}) ||
			rs[1].URL != "https://api.voyageai.com/v1/rerank" || rs[1].TopK != 1 ||
			len(rs[1].Documents) != 1 || !strings.Contains(rs[1].Documents[0], "visible.md") ||
			!strings.HasSuffix(rs[1].Documents[0], "\nvisible.md original") {
			t.Fatalf("search requests: %+v", rs)
		}
	}
	semanticHits := func(result research.VectorResult) []research.Hit {
		var hits []research.Hit
		for _, hit := range result.Hits {
			for _, reason := range hit.Reasons {
				if reason.Source == "semantic" && reason.Kind == "similarity" {
					hits = append(hits, hit)
				}
			}
		}
		return hits
	}
	hits := semanticHits(cli)
	if len(hits) != 1 || hits[0].Path != "visible.md" || hits[0].Line != 1 || hits[0].EndLine != 1 || hits[0].Revision != head || !hits[0].Worktree {
		t.Fatalf("CLI semantic hits: %+v", hits)
	}
	if cli.Semantic.Status != "base_only" || cli.Semantic.Revision != head || cli.Semantic.IndexedDigest == "" || cli.Semantic.CurrentDigest == "" || cli.Semantic.IndexedDigest == cli.Semantic.CurrentDigest ||
		cli.Usage == nil || *cli.Usage != (research.Usage{EmbeddingTokens: 11, RerankTokens: 23}) {
		t.Fatalf("CLI coverage/usage: %+v %+v", cli.Semantic, cli.Usage)
	}
	if !reflect.DeepEqual(cli.Semantic, mcpOutput.Semantic) || !reflect.DeepEqual(cli.Usage, mcpOutput.Usage) || !reflect.DeepEqual(hits, semanticHits(mcpOutput)) {
		t.Fatalf("CLI=%+v MCP=%+v", cli, mcpOutput)
	}
	q.Shown["visible.md"] = []source.LineRange{{Start: 1, End: 1}}
	start = len(snapshot())
	empty, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "vector_search", Arguments: q})
	if err != nil || empty.IsError {
		t.Fatalf("empty MCP: result=%+v err=%v", empty, err)
	}
	raw, err = json.Marshal(empty.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var emptyResult research.VectorResult
	if err := json.Unmarshal(raw, &emptyResult); err != nil {
		t.Fatal(err)
	}
	rs := snapshot()[start:]
	if len(rs) != 1 || rs[0].InputType != "query" || !reflect.DeepEqual(rs[0].Input, []string{q.Question}) ||
		len(semanticHits(emptyResult)) != 0 || emptyResult.Usage == nil || *emptyResult.Usage != (research.Usage{EmbeddingTokens: 11}) {
		t.Fatalf("all shown: result=%+v requests=%+v", emptyResult, rs)
	}
	t.Logf("rerank documents: %q; CLI and MCP: %+v usage=%+v hit=%+v; all shown: query only", cliRequests[1].Documents, cli.Semantic, *cli.Usage, hits[0])
}
