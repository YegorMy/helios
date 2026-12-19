package index

import (
	"context"
	"database/sql"
	"errors"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

func (s Store) SearchSemanticWorktree(ctx context.Context, c *catalog.Catalog, contract semantic.Contract, query []float32, limit int) (WorktreeState, []semantic.Match, error) {
	capture, err := s.CaptureWorktree(ctx, c, contract, func(string, []byte) error { return nil })
	if err != nil {
		return WorktreeState{}, nil, err
	}
	state := semanticWorktreeState(capture)
	name := capture.Address.String()
	if capture.Create {
		name = ""
	}
	hidden := make(map[string]struct{}, len(capture.Delta.Changes))
	for _, change := range capture.Delta.Changes {
		hidden[change.Path] = struct{}{}
	}
	matches, err := searchSemanticView(ctx, c, capture.Previous.FamilyID, name, hidden, query, limit)
	if err != nil {
		return WorktreeState{}, nil, err
	}
	return state, matches, nil
}

func (s Store) SearchSemanticRevision(ctx context.Context, c *catalog.Catalog, contract semantic.Contract, address source.Address, sha string, query []float32, limit int) (string, string, []semantic.Match, error) {
	selection, policy, err := s.captureSelection()
	if err != nil {
		return "", "", nil, err
	}
	var ref catalog.View
	var hasRef bool
	if address.Kind == source.RefAddress {
		ref, err = c.View(ctx, contract, address.String())
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", "", nil, err
		}
		hasRef = err == nil
		if hasRef && ref.Version == sha {
			return searchSemanticRevisionView(ctx, s.Repo, c, ref, address.String(), sha, CoverageExact, selection, policy, query, limit)
		}
	}
	name := (source.Address{Kind: source.CommitAddress, Commit: sha}).String()
	view, err := c.View(ctx, contract, name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", nil, err
	}
	if err == nil && view.Version == sha {
		return searchSemanticRevisionView(ctx, s.Repo, c, view, name, sha, CoverageExact, selection, policy, query, limit)
	}
	base, err := c.View(ctx, contract, "")
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", nil, err
	}
	if err == nil && base.Version == sha {
		return searchSemanticRevisionView(ctx, s.Repo, c, base, "", sha, CoverageExact, selection, policy, query, limit)
	}
	if hasRef {
		return searchSemanticRevisionView(ctx, s.Repo, c, ref, address.String(), sha, CoverageStale, selection, policy, query, limit)
	}
	if err != nil {
		return "", "", nil, err
	}
	return searchSemanticRevisionView(ctx, s.Repo, c, base, "", sha, CoverageBaseOnly, selection, policy, query, limit)
}

func searchSemanticRevisionView(ctx context.Context, repo string, c *catalog.Catalog, view catalog.View, name, sha, coverage string, selection source.Selection, policy string, query []float32, limit int) (string, string, []semantic.Match, error) {
	if err := checkSelectionPolicy(policy, view); err != nil {
		return "", "", nil, err
	}
	hidden := make(map[string]struct{})
	if view.Version != sha {
		_, err := source.ReadDelta(ctx, repo, view.Version, sha, selection, func(change source.Change) error {
			hidden[change.Path] = struct{}{}
			return nil
		})
		if err != nil {
			return "", "", nil, err
		}
	}
	matches, err := searchSemanticView(ctx, c, view.FamilyID, name, hidden, query, limit)
	if err != nil {
		return "", "", nil, err
	}
	return coverage, view.Version, matches, nil
}

func searchSemanticView(ctx context.Context, c *catalog.Catalog, familyID, name string, hidden map[string]struct{}, query []float32, limit int) ([]semantic.Match, error) {
	return semantic.Nearest(query, limit, func(visit func(semantic.Occurrence, []float32) error) error {
		return c.Walk(ctx, familyID, name, func(occurrence semantic.Occurrence, vector []float32) error {
			if _, ok := hidden[occurrence.Path]; ok {
				return nil
			}
			return visit(occurrence, vector)
		})
	})
}
