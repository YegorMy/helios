package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
)

type BaseSemanticOptions struct {
	Catalog *catalog.Catalog
	Profile semantic.Profile
	Module  string
	Embed   EmbedFunc
}

type BaseGraphResult struct {
	Updated bool
	Err     error
}

type BaseSemanticResult struct {
	Updated bool
	Build   SemanticBuild
	Err     error
}

type BaseResult struct {
	Target   string
	Graph    BaseGraphResult
	Semantic BaseSemanticResult
}

func (s Store) UpdateBase(ctx context.Context, cbm string, options *BaseSemanticOptions) (BaseResult, error) {
	sha, err := s.ResolveBase(ctx)
	if err != nil || sha == "" {
		return BaseResult{}, err
	}
	result := BaseResult{Target: sha}
	result.Graph.Updated, result.Graph.Err = s.buildBase(ctx, sha, cbm)
	if options == nil {
		return result, nil
	}
	if options.Catalog == nil || options.Embed == nil {
		result.Semantic.Err = fmt.Errorf("semantic catalog and embed function are required")
		return result, nil
	}
	view, err := options.Catalog.View(ctx, options.Profile.Contract, "")
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			err = fmt.Errorf("semantic base is not prepared for this profile: %w", err)
		}
		result.Semantic.Err = err
		return result, nil
	}
	result.Semantic = s.updateSemanticBase(ctx, sha, *options, view)
	return result, nil
}

func (s Store) updateSemanticBase(ctx context.Context, sha string, options BaseSemanticOptions, view catalog.View) BaseSemanticResult {
	var result BaseSemanticResult
	if view.Version == sha {
		_, policy, err := s.captureSelection()
		if err == nil {
			err = checkSelectionPolicy(policy, view)
		}
		result.Err = err
		return result
	}
	base := s
	base.Repo = s.common
	result.Build, result.Err = base.AdvanceSemanticBase(ctx, options.Catalog, sha, options.Module, options.Profile, options.Embed)
	result.Updated = result.Err == nil
	return result
}
