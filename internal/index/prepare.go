package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
)

func (s Store) Prepare(ctx context.Context, module string) (SemanticBuild, error) {
	sha, err := s.ResolveBase(ctx)
	if err != nil {
		return SemanticBuild{}, err
	}
	if sha == "" {
		return SemanticBuild{}, fmt.Errorf("base_ref is required")
	}
	profile, err := s.SemanticProfile()
	if err != nil {
		return SemanticBuild{}, err
	}
	if profile == nil {
		return SemanticBuild{}, fmt.Errorf("semantic profile is required")
	}
	local, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		return SemanticBuild{}, err
	}
	path, _, err := s.Storage()
	if err != nil {
		return SemanticBuild{}, err
	}
	if path == "" {
		return SemanticBuild{}, fmt.Errorf("storage is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return SemanticBuild{}, err
	}
	var c *catalog.Catalog
	_, err = os.Stat(path)
	if os.IsNotExist(err) {
		c, err = catalog.Create(ctx, path)
	} else if err == nil {
		c, err = catalog.Open(ctx, path)
	}
	if err != nil {
		return SemanticBuild{}, err
	}
	defer c.Close()
	options := BaseSemanticOptions{Catalog: c, Profile: *profile, Module: module, Embed: local.Embed}
	view, err := c.View(ctx, profile.Contract, "")
	if errors.Is(err, sql.ErrNoRows) {
		base := s
		base.Repo = s.common
		return base.BuildSemanticBase(ctx, c, sha, module, *profile, local.Embed)
	}
	if err != nil {
		return SemanticBuild{}, err
	}
	result := s.updateSemanticBase(ctx, sha, options, view)
	if result.Err == nil && !result.Updated {
		result.Build.Version = sha
	}
	return result.Build, result.Err
}
