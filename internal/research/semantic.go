package research

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

type searchTarget struct {
	address source.Address
	sha     string
	tree    *source.Worktree
}

func semanticCandidates(ctx context.Context, q Query, question string, store index.Store, target searchTarget, groups map[End]*candidate, g *graph.Graph, usage **Usage) (Coverage, error) {
	unavailable := func(reason string) (Coverage, error) {
		if err := ctx.Err(); err != nil {
			return Coverage{}, err
		}
		return Coverage{Status: "unavailable", Reason: reason}, nil
	}
	if q.Local {
		return unavailable("local")
	}
	if strings.TrimSpace(q.Question) == "" {
		return unavailable("no_question")
	}
	profile, err := store.SemanticProfile()
	if err != nil {
		return unavailable(err.Error())
	}
	if profile == nil {
		return unavailable("not_configured")
	}
	if q.Relation != "" || len(q.Paths) != 0 || len(q.Symbols) != 0 {
		return unavailable("explicit_navigation")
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
			vector, queryErr = embedder.Query(ctx, question)
			return vector, queryErr
		}
		request.Filter = embedder.MatchWords(question)
	}
	var coverage Coverage
	var matches []semantic.Match
	if target.tree != nil {
		var state index.WorktreeState
		state, matches, err = store.SearchSemanticWorktree(ctx, db, profile.Contract, *target.tree, request)
		coverage = Coverage{Status: state.Coverage, Revision: state.IndexedVersion, IndexedDigest: state.IndexedDigest, CurrentDigest: state.CurrentDigest}
	} else {
		coverage.Status, coverage.Revision, matches, err = store.SearchSemanticRevision(ctx, db, profile.Contract, target.address, target.sha, request)
	}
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
		for i := range matches {
			matches[i].Score = float64(len(matches) - i)
		}
	}
	addSemanticMatches(groups, target.sha, matches, g)
	if err := ctx.Err(); err != nil {
		return Coverage{}, err
	}
	return coverage, nil
}

func addSemanticMatches(groups map[End]*candidate, sha string, matches []semantic.Match, g *graph.Graph) {
	for _, match := range matches {
		o := match.Occurrence
		end := End{Path: o.Path, Line: o.StartLine}
		c := groups[end]
		if c == nil {
			c = &candidate{hit: Hit{Path: o.Path, Line: o.StartLine, Revision: sha}}
			groups[end] = c
		}
		if match.Score > c.score {
			c.score = match.Score
			gitRange := false
			for _, reason := range c.reasons {
				if reason.Source == "git" {
					gitRange = true
					break
				}
			}
			if !gitRange {
				c.hit.EndLine = o.EndLine
			}
		}
		c.reasons = append(c.reasons, Reason{Source: "semantic", Kind: "similarity"})
	}
	if g == nil || len(matches) == 0 {
		return
	}
	anchors := make(map[int]bool)
	for i, node := range g.Nodes {
		for _, match := range matches {
			o := match.Occurrence
			if node.File == o.Path && (node.Type == "file" || node.Line >= o.StartLine && node.Line <= o.EndLine) {
				anchors[i] = true
				break
			}
		}
	}
edges:
	for _, edge := range g.Edges {
		if edge.Kind == "calls" && anchors[edge.To] {
			reason := graphEdgeReason(g, edge)
			if c := groups[*reason.From]; c != nil {
				for _, existing := range c.reasons {
					if existing.Source == "graph" && existing.Kind == "calls" &&
						*existing.From == *reason.From && *existing.To == *reason.To && existing.CallLine == reason.CallLine {
						continue edges
					}
				}
			}
			addCandidate(groups, sha, *reason.From, 0, 0, reason)
		}
	}
}
