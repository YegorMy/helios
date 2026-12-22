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

type BaseSemanticResult struct {
	Updated bool
	Build   SemanticBuild
	Err     error
}

type BaseResult struct {
	Target   string
	Semantic BaseSemanticResult
}

func (s Store) UpdateBase(ctx context.Context, options *BaseSemanticOptions) (BaseResult, error) {
	sha, err := s.ResolveBase(ctx)
	if err != nil || sha == "" {
		return BaseResult{}, err
	}
	result := BaseResult{Target: sha}
	if options == nil {
		return result, nil
	}
	if options.Catalog == nil || options.Embed == nil {
		result.Semantic.Err = fmt.Errorf("semantic catalog and embed function are required")
		return result, nil
	}
	result.Semantic = s.syncBase(ctx, sha, *options)
	return result, nil
}

// syncBase builds the missing semantic base or advances it to sha.
func (s Store) syncBase(ctx context.Context, sha string, options BaseSemanticOptions) BaseSemanticResult {
	view, err := options.Catalog.View(ctx, options.Profile.Contract, "")
	if errors.Is(err, sql.ErrNoRows) {
		base := s
		base.Repo = s.common
		build, err := base.BuildSemanticBase(ctx, options.Catalog, sha, options.Module, options.Profile, options.Embed)
		return BaseSemanticResult{Updated: err == nil, Build: build, Err: err}
	}
	if err != nil {
		return BaseSemanticResult{Err: err}
	}
	return s.updateSemanticBase(ctx, sha, options, view)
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
