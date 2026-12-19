package index

import (
	"context"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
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
	matches, err := semantic.Nearest(query, limit, func(visit func(semantic.Occurrence, []float32) error) error {
		return c.Walk(ctx, capture.Previous.FamilyID, name, func(occurrence semantic.Occurrence, vector []float32) error {
			if _, ok := hidden[occurrence.Path]; ok {
				return nil
			}
			return visit(occurrence, vector)
		})
	})
	if err != nil {
		return WorktreeState{}, nil, err
	}
	return state, matches, nil
}
