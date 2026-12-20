package semantic

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type EmbedderOptions struct {
	Protocol           string `json:"protocol"`
	Dimensions         int    `json:"dimensions"`
	Model              string `json:"model"`
	DeploymentRevision string `json:"deployment_revision"`
	Endpoint           string `json:"endpoint"`
}

type Contract struct {
	Embedder       EmbedderOptions  `json:"embedder"`
	TokenAlgorithm string           `json:"token_algorithm"`
	CharsPerToken  int              `json:"chars_per_token"`
	TextAlgorithm  string           `json:"text_algorithm"`
	TextChunkLines int              `json:"text_chunk_lines"`
	CodeAlgorithm  string           `json:"code_algorithm"`
	Code           CodeChunkOptions `json:"code"`
}

type Profile struct {
	Contract    Contract
	Reranker    *RerankerOptions
	MaxTokens   int
	BatchTokens int
	AllowVoyage bool
}

type RerankerOptions struct {
	Provider       string `json:"provider"`
	Model          string `json:"model"`
	Endpoint       string `json:"endpoint"`
	CandidateLimit int    `json:"candidate_limit"`
}

func VoyageForProfile(profile Profile) (*VoyageClient, error) {
	if !profile.AllowVoyage {
		return nil, fmt.Errorf("Voyage requires allow_voyage")
	}
	key := os.Getenv("VOYAGEAI_API_KEY")
	if key == "" {
		return nil, fmt.Errorf("Voyage requires VOYAGEAI_API_KEY")
	}
	model := ""
	if profile.Reranker != nil {
		model = profile.Reranker.Model
	}
	return NewVoyageClient(profile.Contract.Embedder, model, key, nil), nil
}

func (c Contract) ID() string {
	data, _ := json.Marshal(c)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func ParseProfile(data []byte) (Profile, error) {
	settings := struct {
		Embedder *struct {
			Provider           string          `json:"provider"`
			Dimensions         int             `json:"dimensions"`
			Model              json.RawMessage `json:"model"`
			DeploymentRevision json.RawMessage `json:"deployment_revision"`
			Endpoint           json.RawMessage `json:"endpoint"`
		} `json:"embedder"`
		Reranker       *RerankerOptions `json:"reranker"`
		CharsPerToken  int              `json:"chars_per_token"`
		TextChunkLines int              `json:"text_chunk_lines"`
		Code           CodeChunkOptions `json:"code"`
		MaxTokens      int              `json:"max_tokens"`
		BatchTokens    int              `json:"batch_tokens"`
		AllowVoyage    bool             `json:"allow_voyage"`
	}{
		CharsPerToken: 4, TextChunkLines: 50,
		Code:      CodeChunkOptions{MaxChunkSize: 1500, OverlapLines: 10, ContextMode: "full", SiblingDetail: "signatures"},
		MaxTokens: 500000, BatchTokens: 25000,
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&settings); err != nil {
		return Profile{}, fmt.Errorf("parse profile: %w", err)
	}
	if settings.Embedder == nil {
		return Profile{}, fmt.Errorf("embedder is required")
	}
	e := settings.Embedder
	if e.Dimensions <= 0 {
		return Profile{}, fmt.Errorf("dimensions must be positive")
	}
	embedder := EmbedderOptions{Dimensions: e.Dimensions}
	switch e.Provider {
	case "local":
		if e.Model != nil || e.DeploymentRevision != nil || e.Endpoint != nil {
			return Profile{}, fmt.Errorf("local embedder does not accept model, deployment_revision or endpoint")
		}
		embedder.Protocol = "local-terms-v1"
	case "voyageai":
		var model, revision, endpoint string
		if json.Unmarshal(e.Model, &model) != nil || json.Unmarshal(e.DeploymentRevision, &revision) != nil ||
			json.Unmarshal(e.Endpoint, &endpoint) != nil ||
			strings.TrimSpace(model) == "" || strings.TrimSpace(revision) == "" {
			return Profile{}, fmt.Errorf("voyageai requires model, deployment_revision and endpoint")
		}
		if endpoint != VoyageEmbeddingsEndpoint {
			return Profile{}, fmt.Errorf("invalid voyageai embeddings endpoint")
		}
		embedder.Protocol, embedder.Model = "voyage-embeddings-v1", model
		embedder.DeploymentRevision, embedder.Endpoint = revision, endpoint
	default:
		return Profile{}, fmt.Errorf("unknown embedder provider %q", e.Provider)
	}
	if settings.Reranker == nil {
		if e.Provider == "voyageai" {
			return Profile{}, fmt.Errorf("voyageai embedder requires reranker")
		}
	} else {
		r := settings.Reranker
		if r.Provider != "voyageai" || strings.TrimSpace(r.Model) == "" ||
			r.Endpoint != VoyageRerankEndpoint || r.CandidateLimit < 1 || r.CandidateLimit > 1000 {
			return Profile{}, fmt.Errorf("invalid reranker configuration")
		}
	}
	code := settings.Code
	if settings.CharsPerToken <= 0 || settings.TextChunkLines <= 0 ||
		settings.MaxTokens <= 0 || settings.BatchTokens <= 0 ||
		code.MaxChunkSize <= 0 || code.OverlapLines < 0 {
		return Profile{}, fmt.Errorf("sizes and limits must be positive and overlapLines nonnegative")
	}
	if code.ContextMode != "none" && code.ContextMode != "minimal" && code.ContextMode != "full" {
		return Profile{}, fmt.Errorf("invalid contextMode %q", code.ContextMode)
	}
	if code.SiblingDetail != "none" && code.SiblingDetail != "names" && code.SiblingDetail != "signatures" {
		return Profile{}, fmt.Errorf("invalid siblingDetail %q", code.SiblingDetail)
	}
	return Profile{
		Contract: Contract{
			Embedder: embedder, TokenAlgorithm: "utf16-v1", CharsPerToken: settings.CharsPerToken,
			TextAlgorithm: "text-line-groups-v1", TextChunkLines: settings.TextChunkLines,
			CodeAlgorithm: "code-chunk-0.1.14", Code: code,
		},
		Reranker: settings.Reranker, MaxTokens: settings.MaxTokens, BatchTokens: settings.BatchTokens, AllowVoyage: settings.AllowVoyage,
	}, nil
}
