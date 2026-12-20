package research

import "github.com/YegorMy/helios/internal/source"

type VectorQuery struct {
	Question string            `json:"question"`
	Revision string            `json:"revision,omitempty"`
	Ref      string            `json:"ref,omitempty"`
	Worktree bool              `json:"worktree,omitempty"`
	Shown    source.ShownLines `json:"shown,omitempty"`
}

type GraphQuery struct {
	Before      string            `json:"before,omitempty"`
	BeforeShown source.ShownLines `json:"before_shown,omitempty"`
	Revision    string            `json:"revision,omitempty"`
	Ref         string            `json:"ref,omitempty"`
	Worktree    bool              `json:"worktree,omitempty"`
	Path        string            `json:"path,omitempty" jsonschema:"Repo-relative file containing the definition."`
	Symbol      string            `json:"symbol,omitempty" jsonschema:"Exact declaration name without a package prefix (e.g. Price, not shop.Price)."`
	Relation    string            `json:"relation,omitempty"`
	Direction   string            `json:"direction,omitempty"`
	Shown       source.ShownLines `json:"shown,omitempty"`
}

type GraphResult struct {
	BeforeGraph *Coverage `json:"before_graph,omitempty"`
	Graph       Coverage  `json:"graph"`
	Hits        []Hit     `json:"hits"`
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
	Status        string `json:"status"`
	Revision      string `json:"revision,omitempty"`
	Reason        string `json:"reason,omitempty"`
	IndexedDigest string `json:"indexed_digest,omitempty"`
	CurrentDigest string `json:"current_digest,omitempty"`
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
	Source   string `json:"source"`
	Kind     string `json:"kind"`
	From     *End   `json:"from,omitempty"`
	To       *End   `json:"to,omitempty"`
	CallLine int    `json:"call_line,omitempty"`
	Change   string `json:"change,omitempty"`
}

type End struct {
	Path   string `json:"path"`
	Symbol string `json:"symbol,omitempty"`
	Line   int    `json:"line,omitempty"`
}
