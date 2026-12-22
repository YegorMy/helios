package research

import (
	"github.com/YegorMy/helios/internal/lspclient"
	"github.com/YegorMy/helios/internal/lspview"
	"github.com/YegorMy/helios/internal/navigation"
	"github.com/YegorMy/helios/internal/source"
)

type VectorQuery struct {
	Question string            `json:"question"`
	Revision string            `json:"revision,omitempty"`
	Ref      string            `json:"ref,omitempty"`
	Worktree bool              `json:"worktree,omitempty"`
	Shown    source.ShownLines `json:"shown,omitempty"`
}

type LSPQuery struct {
	Revision string               `json:"revision,omitempty"`
	Ref      string               `json:"ref,omitempty"`
	Worktree bool                 `json:"worktree,omitempty"`
	Requests []navigation.Request `json:"requests"`
}

type LSPResult struct {
	Revision string              `json:"revision"`
	Worktree bool                `json:"worktree"`
	Server   string              `json:"server"`
	Snapshot lspview.Summary     `json:"snapshot"`
	State    lspclient.State     `json:"state"`
	Results  []navigation.Result `json:"results"`
}

type VectorResult struct {
	Semantic Coverage `json:"semantic"`
	Usage    *Usage   `json:"usage,omitempty"`
	Hits     []Hit    `json:"hits"`
}

type Usage struct {
	EmbeddingTokens int `json:"embedding_tokens"`
	RerankTokens    int `json:"rerank_tokens"`
}

type Coverage struct {
	Status        string       `json:"status"`
	Revision      string       `json:"revision,omitempty"`
	Reason        string       `json:"reason,omitempty"`
	IndexedDigest string       `json:"indexed_digest,omitempty"`
	CurrentDigest string       `json:"current_digest,omitempty"`
	NotSearched   *NotSearched `json:"not_searched,omitempty"`
}

// NotSearched counts changed files left out of the search; Paths holds the first 20.
type NotSearched struct {
	Files int      `json:"files"`
	Paths []string `json:"paths"`
}

type Hit struct {
	Path     string   `json:"path"`
	Line     int      `json:"line,omitempty"`
	EndLine  int      `json:"end_line,omitempty"`
	Symbol   string   `json:"symbol,omitempty"`
	Revision string   `json:"revision"`
	Worktree bool     `json:"worktree,omitempty"`
	Reasons  []Reason `json:"reasons"`
}

type Reason struct {
	Source string `json:"source"`
	Kind   string `json:"kind"`
}
