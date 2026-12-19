package research

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

func semanticCandidates(ctx context.Context, q Query, question string, store index.Store, sha string, groups map[End]*candidate, g *graph.Graph) (Coverage, error) {
	unavailable := func(reason string) (Coverage, error) {
		if err := ctx.Err(); err != nil {
			return Coverage{}, err
		}
		return Coverage{Status: "unavailable", Reason: reason}, nil
	}
	if q.Local {
		return unavailable("local")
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
	embedder, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		return unavailable(err.Error())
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
	vector, err := embedder.Query(ctx, question)
	if err != nil {
		return unavailable(fmt.Sprintf("semantic query: %v", err))
	}
	address := source.Address{Kind: source.CommitAddress, Commit: sha}
	status, version, matches, err := store.SearchSemanticRevision(ctx, db, profile.Contract, address, sha, index.SemanticSearchRequest{Query: vector, Limit: 6, Shown: q.Shown})
	if errors.Is(err, sql.ErrNoRows) {
		return unavailable("semantic_index_not_found")
	}
	if err != nil {
		return unavailable(fmt.Sprintf("read semantic index: %v", err))
	}
	addSemanticMatches(groups, sha, matches, g)
	if err := ctx.Err(); err != nil {
		return Coverage{}, err
	}
	return Coverage{Status: status, Revision: version}, nil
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
			c.hit.EndLine = o.EndLine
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
	for _, edge := range g.Edges {
		if edge.Kind == "calls" && anchors[edge.To] {
			addGraphEdge(groups, sha, g, edge, edge.From, 0)
		}
	}
}
