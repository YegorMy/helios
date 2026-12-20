package semantic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const (
	VoyageEmbeddingsEndpoint = "https://api.voyageai.com/v1/embeddings"
	VoyageRerankEndpoint     = "https://api.voyageai.com/v1/rerank"
)

type VoyageClient struct {
	embedder      EmbedderOptions
	rerankerModel string
	key           string
	http          *http.Client
}

func NewVoyageClient(embedder EmbedderOptions, rerankerModel, key string, transport http.RoundTripper) *VoyageClient {
	return &VoyageClient{
		embedder: embedder, rerankerModel: rerankerModel, key: key,
		http: &http.Client{
			Transport: transport, Timeout: 60 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

type voyageUsage struct {
	TotalTokens int `json:"total_tokens"`
}

func (c *VoyageClient) post(ctx context.Context, stage, endpoint string, input, output any) error {
	body, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("voyage %s: encode request", stage)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("voyage %s: create request", stage)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.key)
	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return fmt.Errorf("voyage %s: %w", stage, context.Canceled)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("voyage %s: %w", stage, context.DeadlineExceeded)
		}
		return fmt.Errorf("voyage %s: request failed", stage)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("voyage %s: HTTP status %d", stage, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(output); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("voyage %s: %w", stage, ctx.Err())
		}
		return fmt.Errorf("voyage %s: invalid response", stage)
	}
	return nil
}

func (c *VoyageClient) Embed(ctx context.Context, inputs []string, inputType string) ([][]float32, int, error) {
	request := struct {
		Model           string   `json:"model"`
		Input           []string `json:"input"`
		InputType       string   `json:"input_type"`
		OutputDimension int      `json:"output_dimension"`
		Truncation      bool     `json:"truncation"`
	}{c.embedder.Model, inputs, inputType, c.embedder.Dimensions, false}
	var response struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage voyageUsage `json:"usage"`
	}
	if err := c.post(ctx, "embeddings", VoyageEmbeddingsEndpoint, request, &response); err != nil {
		return nil, response.Usage.TotalTokens, err
	}
	vectors := make([][]float32, len(inputs))
	if len(response.Data) != len(inputs) {
		return nil, response.Usage.TotalTokens, fmt.Errorf("voyage embeddings: invalid response data")
	}
	for _, item := range response.Data {
		if item.Index < 0 || item.Index >= len(vectors) || vectors[item.Index] != nil || len(item.Embedding) != c.embedder.Dimensions {
			return nil, response.Usage.TotalTokens, fmt.Errorf("voyage embeddings: invalid response data")
		}
		vectors[item.Index] = item.Embedding
	}
	return vectors, response.Usage.TotalTokens, nil
}

func (c *VoyageClient) Rerank(ctx context.Context, question string, candidates []Match) ([]Match, int, error) {
	documents := make([]string, len(candidates))
	for i, candidate := range candidates {
		o := candidate.Occurrence
		documents[i] = fmt.Sprintf("[%s] %s  %s  (%s)\n%s", o.Language, o.Path, o.Scope, o.Kind, o.Text)
	}
	topK := len(documents)
	if topK > 6 {
		topK = 6
	}
	request := struct {
		Model      string   `json:"model"`
		Query      string   `json:"query"`
		Documents  []string `json:"documents"`
		TopK       int      `json:"top_k"`
		Truncation bool     `json:"truncation"`
	}{c.rerankerModel, "You are searching a software codebase. Rank by how directly the code implements or defines what the user asks for; prefer definitions and primary implementations over tests, mocks, and incidental references. Query: " + question, documents, topK, false}
	var response struct {
		Data []struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
		} `json:"data"`
		Usage voyageUsage `json:"usage"`
	}
	if err := c.post(ctx, "rerank", VoyageRerankEndpoint, request, &response); err != nil {
		return nil, response.Usage.TotalTokens, err
	}
	if len(response.Data) != topK {
		return nil, response.Usage.TotalTokens, fmt.Errorf("voyage rerank: invalid response data")
	}
	matches := make([]Match, 0, topK)
	seen := make(map[int]bool, topK)
	for _, item := range response.Data {
		if item.Index < 0 || item.Index >= len(candidates) || seen[item.Index] {
			return nil, response.Usage.TotalTokens, fmt.Errorf("voyage rerank: invalid response data")
		}
		seen[item.Index] = true
		matches = append(matches, candidates[item.Index])
	}
	return matches, response.Usage.TotalTokens, nil
}
