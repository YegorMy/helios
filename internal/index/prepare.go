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

type embeddingSession struct {
	attempts int
	tokens   int
}

func (s Store) embeddingProfile() (semantic.Profile, EmbedFunc, *embeddingSession, error) {
	profile, err := s.SemanticProfile()
	if err != nil {
		return semantic.Profile{}, nil, nil, err
	}
	if profile == nil {
		return semantic.Profile{}, nil, nil, fmt.Errorf("semantic profile is required")
	}
	session := &embeddingSession{}
	switch profile.Contract.Embedder.Protocol {
	case "local-terms-v1":
		local, err := semantic.NewLocalTerms(profile.Contract.Embedder)
		if err != nil {
			return semantic.Profile{}, nil, nil, err
		}
		return *profile, local.Embed, session, nil
	case "voyage-embeddings-v1":
		client, err := semantic.VoyageForProfile(*profile)
		if err != nil {
			return semantic.Profile{}, nil, nil, err
		}
		embed := func(ctx context.Context, inputs []string) ([][]float32, error) {
			session.attempts++
			vectors, usage, err := client.Embed(ctx, inputs, "document")
			session.tokens += usage
			return vectors, err
		}
		return *profile, embed, session, nil
	default:
		return semantic.Profile{}, nil, nil, fmt.Errorf("unsupported embedder protocol")
	}
}

func (s Store) Prepare(ctx context.Context, module string) (build SemanticBuild, err error) {
	sha, err := s.ResolveBase(ctx)
	if err != nil {
		return SemanticBuild{}, err
	}
	if sha == "" {
		return SemanticBuild{}, fmt.Errorf("base_ref is required")
	}
	profile, embed, session, err := s.embeddingProfile()
	if err != nil {
		return SemanticBuild{}, err
	}
	defer func() {
		build.EmbeddingTokens = session.tokens
		if err != nil && session.attempts > 0 {
			err = fmt.Errorf("embedding_tokens=%d (only received usage is counted; manual retry may pay again for unsaved data): %w", session.tokens, err)
		}
	}()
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
	options := BaseSemanticOptions{Catalog: c, Profile: profile, Module: module, Embed: embed}
	view, err := c.View(ctx, profile.Contract, "")
	if errors.Is(err, sql.ErrNoRows) {
		base := s
		base.Repo = s.common
		return base.BuildSemanticBase(ctx, c, sha, module, profile, embed)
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
