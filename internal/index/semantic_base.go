package index

import (
	"context"
	"errors"
	"fmt"
	"path"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
)

type SemanticBuild struct {
	Version         string
	Found           int
	New             int
	EstimatedTokens int
}

func (s Store) BuildSemanticBase(ctx context.Context, c *catalog.Catalog, revision, module string, profile semantic.Profile, embed func(context.Context, []string) ([][]float32, error)) (SemanticBuild, error) {
	var base catalog.Base
	return prepareSemanticBase(ctx, c, module, profile, embed, func(receive func(string, []byte) error) (string, string, func(semantic.Result) error, error) {
		var err error
		base, err = s.CaptureBase(ctx, revision, profile.Contract, receive)
		return base.FamilyID, base.Version, func(result semantic.Result) error {
			return c.SaveBase(ctx, base, result)
		}, err
	})
}

func (s Store) AdvanceSemanticBase(ctx context.Context, c *catalog.Catalog, revision, module string, profile semantic.Profile, embed func(context.Context, []string) ([][]float32, error)) (SemanticBuild, error) {
	var delta catalog.Delta
	return prepareSemanticBase(ctx, c, module, profile, embed, func(receive func(string, []byte) error) (string, string, func(semantic.Result) error, error) {
		var err error
		delta, err = s.CaptureDelta(ctx, c, profile.Contract, "", revision, receive)
		return delta.FamilyID, delta.Version, func(result semantic.Result) error {
			return c.AdvanceBase(ctx, delta.View, delta.Changes, result)
		}, err
	})
}

func prepareSemanticBase(ctx context.Context, c *catalog.Catalog, module string, profile semantic.Profile, embed func(context.Context, []string) ([][]float32, error), capture func(func(string, []byte) error) (string, string, func(semantic.Result) error, error)) (SemanticBuild, error) {
	var fragments []semantic.Fragment
	var chunker *semantic.CodeChunker
	family, version, publish, captureErr := capture(func(name string, content []byte) error {
		switch path.Ext(name) {
		case ".md", ".yml", ".yaml":
			fragments = append(fragments, semantic.TextChunks(name, string(content), profile.Contract.TextChunkLines)...)
		default:
			if chunker == nil {
				if module == "" {
					return fmt.Errorf("code chunker module path is required")
				}
				var err error
				chunker, err = semantic.StartCodeChunks(ctx, module, profile.Contract.Code)
				if err != nil {
					return err
				}
			}
			chunks, err := chunker.Chunk(name, string(content))
			if err != nil {
				return err
			}
			fragments = append(fragments, chunks...)
		}
		return nil
	})
	if chunker != nil {
		captureErr = errors.Join(captureErr, chunker.Close())
	}
	if captureErr != nil {
		return SemanticBuild{}, captureErr
	}
	plan, err := semantic.Prepare(ctx, family, fragments, func(ctx context.Context, keys []semantic.Key) (map[semantic.Key]struct{}, error) {
		return c.Find(ctx, family, keys)
	}, profile.Contract.CharsPerToken)
	if err != nil {
		return SemanticBuild{}, err
	}
	if plan.Missing() > 0 && profile.Contract.Embedder.Protocol != "local-terms-v1" && !profile.AllowEmbedding {
		return SemanticBuild{}, fmt.Errorf("embedding is not allowed by profile")
	}
	result, err := plan.Execute(ctx, profile.MaxTokens, profile.BatchTokens, embed)
	if err != nil {
		return SemanticBuild{}, err
	}
	if err := publish(result); err != nil {
		return SemanticBuild{}, err
	}
	return SemanticBuild{Version: version, Found: plan.Found(), New: plan.Missing(), EstimatedTokens: plan.EstimatedTokens()}, nil
}
