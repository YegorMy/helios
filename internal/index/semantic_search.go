package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

type SemanticSearchRequest struct {
	Query  func(context.Context) ([]float32, error)
	Limit  int
	Shown  source.ShownLines
	Filter func(semantic.Occurrence) bool
}

// The returned paths are changed files left out of the search; deletions are not listed.
func (s Store) SearchSemanticWorktree(ctx context.Context, c *catalog.Catalog, contract semantic.Contract, tree source.Worktree, request SemanticSearchRequest) (WorktreeState, []string, []semantic.Match, error) {
	capture, err := s.captureWorktree(ctx, c, contract, tree, func(string, []byte) error { return nil })
	if err != nil {
		return WorktreeState{}, nil, nil, err
	}
	state := semanticWorktreeState(capture)
	name := capture.Address.String()
	if capture.Create {
		name = ""
	}
	hidden := make(map[string]struct{}, len(capture.Delta.Changes))
	var notSearched []string
	for _, change := range capture.Delta.Changes {
		hidden[change.Path] = struct{}{}
		if !change.Deleted {
			notSearched = append(notSearched, change.Path)
		}
	}
	sort.Strings(notSearched)
	matches, err := searchSemanticView(ctx, c, capture.Previous.FamilyID, name, hidden, request)
	if err != nil {
		return WorktreeState{}, nil, nil, err
	}
	if len(notSearched) == 0 {
		state.Coverage = CoverageExact
	}
	return state, notSearched, matches, nil
}

func (s Store) SearchSemanticRevision(ctx context.Context, c *catalog.Catalog, contract semantic.Contract, address source.Address, sha string, request SemanticSearchRequest) (string, string, []string, []semantic.Match, error) {
	selection, policy, err := s.captureSelection()
	if err != nil {
		return "", "", nil, nil, err
	}
	view, name, coverage, err := selectSemanticRevisionView(ctx, c, contract, address, sha)
	if err != nil {
		return "", "", nil, nil, err
	}
	if err := checkSelectionPolicy(policy, view); err != nil {
		return "", "", nil, nil, err
	}
	hidden := make(map[string]struct{})
	var notSearched []string
	if view.Version != sha {
		_, err := source.ReadDelta(ctx, s.Repo, view.Version, sha, selection, func(change source.Change) error {
			hidden[change.Path] = struct{}{}
			if !change.Deleted {
				notSearched = append(notSearched, change.Path)
			}
			return nil
		})
		if err != nil {
			return "", "", nil, nil, err
		}
	}
	sort.Strings(notSearched)
	matches, err := searchSemanticView(ctx, c, view.FamilyID, name, hidden, request)
	if err != nil {
		return "", "", nil, nil, err
	}
	if len(notSearched) == 0 {
		coverage = CoverageExact
	}
	return coverage, view.Version, notSearched, matches, nil
}

func selectSemanticRevisionView(ctx context.Context, c *catalog.Catalog, contract semantic.Contract, address source.Address, sha string) (catalog.View, string, string, error) {
	var ref catalog.View
	var hasRef bool
	var err error
	if address.Kind == source.RefAddress {
		ref, err = c.View(ctx, contract, address.String())
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return catalog.View{}, "", "", err
		}
		hasRef = err == nil
		if hasRef && ref.Version == sha {
			return ref, address.String(), CoverageExact, nil
		}
	}
	name := (source.Address{Kind: source.CommitAddress, Commit: sha}).String()
	view, err := c.View(ctx, contract, name)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return catalog.View{}, "", "", err
	}
	if err == nil {
		return view, name, CoverageExact, nil
	}
	base, err := c.View(ctx, contract, "")
	if err != nil {
		return catalog.View{}, "", "", err
	}
	if base.Version == sha {
		return base, "", CoverageExact, nil
	}
	if hasRef {
		return ref, address.String(), CoverageStale, nil
	}
	return base, "", CoverageBaseOnly, nil
}

func searchSemanticView(ctx context.Context, c *catalog.Catalog, familyID, name string, hidden map[string]struct{}, request SemanticSearchRequest) ([]semantic.Match, error) {
	query, err := request.Query(ctx)
	if err != nil {
		return nil, fmt.Errorf("semantic query: %w", err)
	}
	return semantic.Nearest(query, request.Limit, func(visit func(semantic.Occurrence, []float32) error) error {
		return c.Walk(ctx, familyID, name, func(occurrence semantic.Occurrence, vector []float32) error {
			if _, ok := hidden[occurrence.Path]; ok {
				return nil
			}
			if request.Shown.Intersects(occurrence.Path, source.LineRange{Start: occurrence.StartLine, End: occurrence.EndLine}) {
				return nil
			}
			if request.Filter != nil && !request.Filter(occurrence) {
				return nil
			}
			return visit(occurrence, vector)
		})
	})
}
