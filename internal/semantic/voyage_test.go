package semantic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type voyageTransport func(*http.Request) (*http.Response, error)

func (f voyageTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestVoyage(t *testing.T) {
	step := 0
	transport := voyageTransport(func(r *http.Request) (*http.Response, error) {
		step++
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("step %d: unexpected request headers or method", step)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		var response string
		status := 200
		switch step {
		case 1:
			want := map[string]any{"model": "embed-model", "input": []any{"first input", "second input"}, "input_type": "document", "output_dimension": float64(2), "truncation": false}
			if r.URL.String() != VoyageEmbeddingsEndpoint || !reflect.DeepEqual(body, want) {
				t.Fatalf("document request: %v", body)
			}
			response = `{"data":[{"index":1,"embedding":[3,4]},{"index":0,"embedding":[1,2]}],"usage":{"total_tokens":11}}`
		case 2:
			want := map[string]any{"model": "embed-model", "input": []any{"original question"}, "input_type": "query", "output_dimension": float64(2), "truncation": false}
			if r.URL.String() != VoyageEmbeddingsEndpoint || !reflect.DeepEqual(body, want) {
				t.Fatalf("query request: %v", body)
			}
			response = `{"data":[{"index":0,"embedding":[5,6]}],"usage":{"total_tokens":3}}`
		case 3, 4:
			documents := make([]any, 7)
			for i := range documents {
				documents[i] = fmt.Sprintf("[Go] file%d.go  scope  (function)\ntext%d", i, i)
			}
			want := map[string]any{"model": "rerank-model", "query": "You are searching a software codebase. Rank by how directly the code implements or defines what the user asks for; prefer definitions and primary implementations over tests, mocks, and incidental references. Query: original question", "documents": documents, "top_k": float64(6), "truncation": false}
			if r.URL.String() != VoyageRerankEndpoint || !reflect.DeepEqual(body, want) {
				t.Fatalf("rerank request: %v", body)
			}
			response = `{"data":[{"index":6,"relevance_score":0},{"index":0,"relevance_score":0},{"index":1,"relevance_score":0},{"index":2,"relevance_score":0},{"index":3,"relevance_score":0},{"index":4,"relevance_score":0}],"usage":{"total_tokens":17}}`
			if step == 4 {
				status = 429
				response = `secret body`
			}
		default:
			t.Fatalf("unexpected request %d", step)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	client := NewVoyageClient(EmbedderOptions{Model: "embed-model", Dimensions: 2, Endpoint: "https://untrusted.invalid"}, "rerank-model", "test-key", transport)
	ctx := context.Background()
	vectors, documentTokens, err := client.Embed(ctx, []string{"first input", "second input"}, "document")
	if err != nil || documentTokens != 11 || !reflect.DeepEqual(vectors, [][]float32{{1, 2}, {3, 4}}) {
		t.Fatalf("documents: %v %d %v", vectors, documentTokens, err)
	}
	vectors, queryTokens, err := client.Embed(ctx, []string{"original question"}, "query")
	if err != nil || queryTokens != 3 || !reflect.DeepEqual(vectors, [][]float32{{5, 6}}) {
		t.Fatalf("query: %v %d %v", vectors, queryTokens, err)
	}
	candidates := make([]Match, 7)
	for i := range candidates {
		candidates[i] = Match{Occurrence: Occurrence{Language: "Go", Path: fmt.Sprintf("file%d.go", i), Scope: "scope", Kind: "function", Text: fmt.Sprintf("text%d", i)}, Score: float64(7 - i)}
	}
	matches, rerankTokens, err := client.Rerank(ctx, "original question", candidates)
	if err != nil || rerankTokens != 17 || !reflect.DeepEqual(matches, []Match{candidates[6], candidates[0], candidates[1], candidates[2], candidates[3], candidates[4]}) {
		t.Fatalf("rerank: %v %d %v", matches, rerankTokens, err)
	}
	_, _, err = client.Rerank(ctx, "original question", candidates)
	if err == nil || !strings.Contains(err.Error(), "rerank") || !strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "secret body") || queryTokens != 3 {
		t.Fatalf("rerank failure: %v; query usage %d", err, queryTokens)
	}
}
