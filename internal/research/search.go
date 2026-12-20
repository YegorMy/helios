package research

import (
	"context"
	"fmt"
	"strings"

	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/source"
)

func resolveTarget(ctx context.Context, store index.Store, revision, ref string, worktree bool) (searchTarget, error) {
	var target searchTarget
	if ref != "" && revision != "" {
		return target, fmt.Errorf("ref and revision cannot be combined")
	}
	if worktree && (ref != "" || revision != "") {
		return target, fmt.Errorf("worktree cannot be combined with ref or revision")
	}
	var err error
	if worktree {
		var tree source.Worktree
		tree, err = source.ScanWorktree(ctx, store.Repo, store.Selection)
		target.tree = &tree
		target.address, target.sha = tree.Address, tree.Head
	} else if ref != "" {
		target.address, target.sha, err = source.ResolveRefSource(ctx, store.Repo, ref)
	} else {
		target.sha, err = source.ResolveCommit(ctx, store.Repo, revision)
		target.address = source.Address{Kind: source.CommitAddress, Commit: target.sha}
	}
	return target, err
}

func Vector(ctx context.Context, q VectorQuery, store index.Store) (VectorResult, error) {
	if strings.TrimSpace(q.Question) == "" {
		return VectorResult{}, fmt.Errorf("question is required")
	}
	target, err := resolveTarget(ctx, store, q.Revision, q.Ref, q.Worktree)
	if err != nil {
		return VectorResult{}, err
	}
	result := VectorResult{Hits: []Hit{}}
	result.Semantic, err = semanticCandidates(ctx, q, store, target, &result.Hits, &result.Usage)
	if err != nil {
		return VectorResult{}, usageError(err, result.Usage)
	}
	return result, nil
}

func usageError(err error, usage *Usage) error {
	if usage != nil {
		return fmt.Errorf("embedding_tokens=%d rerank_tokens=%d: %w", usage.EmbeddingTokens, usage.RerankTokens, err)
	}
	return err
}
