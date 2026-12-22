package index

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/filelock"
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
		if _, err := semantic.VoyageForProfile(*profile); err != nil {
			return semantic.Profile{}, nil, nil, err
		}
		embed := func(ctx context.Context, inputs []string) ([][]float32, error) {
			// A replaced key applies from the next request of a running service.
			client, err := semantic.VoyageForProfile(*profile)
			if err != nil {
				return nil, err
			}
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
	if s.baseRef == nil {
		return SemanticBuild{}, fmt.Errorf("base_ref is required")
	}
	profile, embed, session, err := s.embeddingProfile()
	if err != nil {
		return SemanticBuild{}, err
	}
	defer func() {
		build.EmbeddingTokens = session.tokens
		if err != nil && session.attempts > 0 {
			err = fmt.Errorf("embedding_tokens=%d (only received usage is counted; saved batches are kept, a retry may pay again only for the last one): %w", session.tokens, err)
		}
	}()
	path, _, err := s.Storage()
	if err != nil {
		return SemanticBuild{}, err
	}
	if path == "" {
		return SemanticBuild{}, fmt.Errorf("storage is required")
	}
	lock, err := lockCatalog(ctx, path)
	if err != nil {
		return SemanticBuild{}, err
	}
	defer lock.Close()
	// Resolved under the lock: another writer may have just saved this commit.
	sha, err := s.ResolveBase(ctx)
	if err != nil {
		return SemanticBuild{}, err
	}
	c, err := openCatalog(ctx, path)
	if err != nil {
		return SemanticBuild{}, err
	}
	defer c.Close()
	result := s.syncBase(ctx, sha, BaseSemanticOptions{Catalog: c, Profile: profile, Module: module, Embed: embed})
	if result.Err == nil && !result.Updated {
		result.Build.Version = sha
	}
	return result.Build, result.Err
}

// lockCatalog waits to become the only writer of the catalog; closing the file releases it.
func lockCatalog(ctx context.Context, path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	lock, err := filelock.Lock(ctx, path+".lock")
	if err != nil {
		return nil, fmt.Errorf("lock storage %q: %w", path, err)
	}
	return lock, nil
}

// openCatalog creates the storage directory and opens or creates the catalog.
func openCatalog(ctx context.Context, path string) (*catalog.Catalog, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	_, err := os.Stat(path)
	if os.IsNotExist(err) {
		return catalog.Create(ctx, path)
	}
	if err != nil {
		return nil, err
	}
	return catalog.Open(ctx, path)
}
