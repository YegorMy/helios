package semantic

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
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
	Contract       Contract
	MaxTokens      int
	BatchTokens    int
	AllowEmbedding bool
}

type profileCodeSettings struct {
	MaxChunkSize  *int    `json:"maxChunkSize"`
	OverlapLines  *int    `json:"overlapLines"`
	ContextMode   *string `json:"contextMode"`
	SiblingDetail *string `json:"siblingDetail"`
	FilterImports *bool   `json:"filterImports"`
}

func (c Contract) ID() string {
	data, _ := json.Marshal(c)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func ParseProfile(data []byte) (Profile, error) {
	four, fifty, maxTokens, batchTokens := 4, 50, 500000, 25000
	maxChunk, overlap := 1500, 10
	contextMode, siblingDetail := "full", "signatures"
	filterImports, allowEmbedding := false, false
	settings := struct {
		Embedder *struct {
			Provider           string          `json:"provider"`
			Dimensions         int             `json:"dimensions"`
			Model              json.RawMessage `json:"model"`
			DeploymentRevision json.RawMessage `json:"deployment_revision"`
			Endpoint           json.RawMessage `json:"endpoint"`
		} `json:"embedder"`
		CharsPerToken  *int                 `json:"chars_per_token"`
		TextChunkLines *int                 `json:"text_chunk_lines"`
		Code           *profileCodeSettings `json:"code"`
		MaxTokens      *int                 `json:"max_tokens"`
		BatchTokens    *int                 `json:"batch_tokens"`
		AllowEmbedding *bool                `json:"allow_embedding"`
	}{
		CharsPerToken: &four, TextChunkLines: &fifty,
		MaxTokens: &maxTokens, BatchTokens: &batchTokens, AllowEmbedding: &allowEmbedding,
	}
	settings.Code = &profileCodeSettings{&maxChunk, &overlap, &contextMode, &siblingDetail, &filterImports}

	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return Profile{}, fmt.Errorf("profile must be an object")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&settings); err != nil {
		return Profile{}, fmt.Errorf("parse profile: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return Profile{}, fmt.Errorf("profile must contain one JSON value")
	}
	if settings.Embedder == nil || settings.Code == nil ||
		settings.CharsPerToken == nil || settings.TextChunkLines == nil ||
		settings.MaxTokens == nil || settings.BatchTokens == nil || settings.AllowEmbedding == nil ||
		settings.Code.MaxChunkSize == nil || settings.Code.OverlapLines == nil ||
		settings.Code.ContextMode == nil || settings.Code.SiblingDetail == nil || settings.Code.FilterImports == nil {
		return Profile{}, fmt.Errorf("profile fields must not be null and embedder is required")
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
		u, err := url.Parse(endpoint)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Path == "" || u.Path == "/" {
			return Profile{}, fmt.Errorf("endpoint must be a final HTTPS embedding address")
		}
		embedder.Protocol, embedder.Model = "voyage-embeddings-v1", model
		embedder.DeploymentRevision, embedder.Endpoint = revision, endpoint
	default:
		return Profile{}, fmt.Errorf("unknown embedder provider %q", e.Provider)
	}
	code := settings.Code
	if *settings.CharsPerToken <= 0 || *settings.TextChunkLines <= 0 ||
		*settings.MaxTokens <= 0 || *settings.BatchTokens <= 0 ||
		*code.MaxChunkSize <= 0 || *code.OverlapLines < 0 {
		return Profile{}, fmt.Errorf("sizes and limits must be positive and overlapLines nonnegative")
	}
	if *code.ContextMode != "none" && *code.ContextMode != "minimal" && *code.ContextMode != "full" {
		return Profile{}, fmt.Errorf("invalid contextMode %q", *code.ContextMode)
	}
	if *code.SiblingDetail != "none" && *code.SiblingDetail != "names" && *code.SiblingDetail != "signatures" {
		return Profile{}, fmt.Errorf("invalid siblingDetail %q", *code.SiblingDetail)
	}
	return Profile{
		Contract: Contract{
			Embedder: embedder, TokenAlgorithm: "utf16-v1", CharsPerToken: *settings.CharsPerToken,
			TextAlgorithm: "text-line-groups-v1", TextChunkLines: *settings.TextChunkLines,
			CodeAlgorithm: "code-chunk-0.1.14",
			Code: CodeChunkOptions{MaxChunkSize: *code.MaxChunkSize, OverlapLines: *code.OverlapLines,
				ContextMode: *code.ContextMode, SiblingDetail: *code.SiblingDetail, FilterImports: *code.FilterImports},
		},
		MaxTokens: *settings.MaxTokens, BatchTokens: *settings.BatchTokens, AllowEmbedding: *settings.AllowEmbedding,
	}, nil
}
