package research

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

type searchTarget struct {
	address source.Address
	sha     string
	tree    *source.Worktree
}

func semanticCandidates(ctx context.Context, q VectorQuery, store index.Store, target searchTarget, hits *[]Hit, usage **Usage) (Coverage, error) {
	unavailable := func(reason string) (Coverage, error) {
		if err := ctx.Err(); err != nil {
			return Coverage{}, err
		}
		return Coverage{Status: "unavailable", Reason: reason}, nil
	}
	profile, err := store.SemanticProfile()
	if err != nil {
		return unavailable(err.Error())
	}
	if profile == nil {
		return unavailable("not_configured")
	}
	var client *semantic.VoyageClient
	if profile.Contract.Embedder.Protocol == "voyage-embeddings-v1" || profile.Reranker != nil {
		client, err = semantic.VoyageForProfile(*profile)
		if err != nil {
			return unavailable(err.Error())
		}
	}
	dbPath, _, err := store.Storage()
	if err != nil {
		return unavailable(err.Error())
	}
	if dbPath == "" {
		return unavailable("storage_not_configured")
	}
	db, err := catalog.Open(ctx, dbPath)
	if err != nil {
		return unavailable(fmt.Sprintf("open semantic catalog: %v", err))
	}
	defer db.Close()
	var queryErr error
	request := index.SemanticSearchRequest{Limit: 6, Shown: q.Shown}
	if profile.Reranker != nil {
		request.Limit = profile.Reranker.CandidateLimit
	}
	if profile.Contract.Embedder.Protocol == "voyage-embeddings-v1" {
		request.Query = func(ctx context.Context) ([]float32, error) {
			*usage = &Usage{}
			vectors, tokens, err := client.Embed(ctx, []string{q.Question}, "query")
			(*usage).EmbeddingTokens += tokens
			queryErr = err
			if err != nil {
				return nil, err
			}
			return vectors[0], nil
		}
	} else {
		embedder, err := semantic.NewLocalTerms(profile.Contract.Embedder)
		if err != nil {
			return unavailable(err.Error())
		}
		request.Query = func(ctx context.Context) ([]float32, error) {
			var vector []float32
			vector, queryErr = embedder.Query(ctx, q.Question)
			return vector, queryErr
		}
		request.Filter = embedder.MatchWords(q.Question)
	}
	var coverage Coverage
	var matches []semantic.Match
	var notSearched []string
	if target.tree != nil {
		var state index.WorktreeState
		state, notSearched, matches, err = store.SearchSemanticWorktree(ctx, db, profile.Contract, *target.tree, request)
		coverage = Coverage{Status: state.Coverage, Revision: state.IndexedVersion, IndexedDigest: state.IndexedDigest, CurrentDigest: state.CurrentDigest}
	} else {
		coverage.Status, coverage.Revision, notSearched, matches, err = store.SearchSemanticRevision(ctx, db, profile.Contract, target.address, target.sha, request)
	}
	coverage.NotSearched = newNotSearched(notSearched)
	if queryErr != nil {
		return unavailable(err.Error())
	}
	if errors.Is(err, sql.ErrNoRows) {
		return unavailable("semantic_index_not_found")
	}
	if err != nil {
		return unavailable(fmt.Sprintf("read semantic index: %v", err))
	}
	if profile.Reranker != nil && len(matches) > 0 {
		if *usage == nil {
			*usage = &Usage{}
		}
		var tokens int
		matches, tokens, err = client.Rerank(ctx, q.Question, matches)
		(*usage).RerankTokens += tokens
		if err != nil {
			return unavailable(err.Error())
		}
	}
	for _, match := range matches {
		o := match.Occurrence
		hit := Hit{Path: o.Path, Line: o.StartLine, EndLine: o.EndLine, Revision: target.sha, Worktree: target.tree != nil, Reasons: []Reason{{Source: "semantic", Kind: "similarity"}}}
		*hits = append(*hits, hit)
		data, _ := json.Marshal(*hits)
		if utf8.RuneCount(data) > 3000 {
			*hits = (*hits)[:len(*hits)-1]
			continue
		}
		if len(*hits) == 6 {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return Coverage{}, err
	}
	return coverage, nil
}

// newNotSearched keeps the full count and the first 20 paths of changed files left out of the search.
func newNotSearched(paths []string) *NotSearched {
	if len(paths) == 0 {
		return nil
	}
	if len(paths) > 20 {
		return &NotSearched{Files: len(paths), Paths: paths[:20]}
	}
	return &NotSearched{Files: len(paths), Paths: paths}
}
