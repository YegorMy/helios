package index

import (
	"context"
	"errors"
	"fmt"
	"path"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

type SemanticBuild struct {
	Version         string
	ContentDigest   string
	Found           int
	New             int
	EstimatedTokens int
}

func (s Store) BuildSemanticBase(ctx context.Context, c *catalog.Catalog, revision, module string, profile semantic.Profile, embed func(context.Context, []string) ([][]float32, error)) (SemanticBuild, error) {
	input := semanticInput{ctx: ctx, module: module, profile: profile}
	base, err := s.CaptureBase(ctx, revision, profile.Contract, input.receive)
	if err = input.close(err); err != nil {
		return SemanticBuild{}, err
	}
	result, build, err := embedSemantic(ctx, c, base.View, input.fragments, profile, embed)
	if err != nil {
		return SemanticBuild{}, err
	}
	if err := c.SaveBase(ctx, base, result); err != nil {
		return SemanticBuild{}, err
	}
	return build, nil
}

func (s Store) AdvanceSemanticBase(ctx context.Context, c *catalog.Catalog, revision, module string, profile semantic.Profile, embed func(context.Context, []string) ([][]float32, error)) (SemanticBuild, error) {
	input := semanticInput{ctx: ctx, module: module, profile: profile}
	delta, err := s.CaptureDelta(ctx, c, profile.Contract, "", revision, input.receive)
	if err = input.close(err); err != nil {
		return SemanticBuild{}, err
	}
	result, build, err := embedSemantic(ctx, c, delta.View, input.fragments, profile, embed)
	if err != nil {
		return SemanticBuild{}, err
	}
	if err := c.AdvanceBase(ctx, delta.View, delta.Changes, result); err != nil {
		return SemanticBuild{}, err
	}
	return build, nil
}

func (s Store) UpdateSemanticWorktree(ctx context.Context, c *catalog.Catalog, owner, module string, profile semantic.Profile, embed func(context.Context, []string) ([][]float32, error)) (source.Address, SemanticBuild, error) {
	input := semanticInput{ctx: ctx, module: module, profile: profile}
	address, delta, create, err := s.CaptureWorktree(ctx, c, profile.Contract, input.receive)
	if err = input.close(err); err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	result, build, err := embedSemantic(ctx, c, delta.View, input.fragments, profile, embed)
	if err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	if create {
		err = c.SaveDelta(ctx, address.String(), catalog.Retention{Owner: &owner}, delta, result)
	} else {
		err = c.AdvanceDelta(ctx, address.String(), delta.View, delta.Changes, result)
		if err == nil {
			err = c.AddOwner(ctx, delta.FamilyID, address.String(), owner)
		}
	}
	if err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	return address, build, nil
}

type semanticInput struct {
	ctx       context.Context
	module    string
	profile   semantic.Profile
	fragments []semantic.Fragment
	chunker   *semantic.CodeChunker
}

func (in *semanticInput) receive(name string, content []byte) error {
	switch path.Ext(name) {
	case ".md", ".yml", ".yaml":
		in.fragments = append(in.fragments, semantic.TextChunks(name, string(content), in.profile.Contract.TextChunkLines)...)
	default:
		if in.chunker == nil {
			if in.module == "" {
				return fmt.Errorf("code chunker module path is required")
			}
			var err error
			in.chunker, err = semantic.StartCodeChunks(in.ctx, in.module, in.profile.Contract.Code)
			if err != nil {
				return err
			}
		}
		chunks, err := in.chunker.Chunk(name, string(content))
		if err != nil {
			return err
		}
		in.fragments = append(in.fragments, chunks...)
	}
	return nil
}

func (in *semanticInput) close(err error) error {
	if in.chunker != nil {
		return errors.Join(err, in.chunker.Close())
	}
	return err
}

func embedSemantic(ctx context.Context, c *catalog.Catalog, view catalog.View, fragments []semantic.Fragment, profile semantic.Profile, embed func(context.Context, []string) ([][]float32, error)) (semantic.Result, SemanticBuild, error) {
	plan, err := semantic.Prepare(ctx, view.FamilyID, fragments, func(ctx context.Context, keys []semantic.Key) (map[semantic.Key]struct{}, error) {
		return c.Find(ctx, view.FamilyID, keys)
	}, profile.Contract.CharsPerToken)
	if err != nil {
		return semantic.Result{}, SemanticBuild{}, err
	}
	if plan.Missing() > 0 && profile.Contract.Embedder.Protocol != "local-terms-v1" && !profile.AllowEmbedding {
		return semantic.Result{}, SemanticBuild{}, fmt.Errorf("embedding is not allowed by profile")
	}
	result, err := plan.Execute(ctx, profile.MaxTokens, profile.BatchTokens, embed)
	if err != nil {
		return semantic.Result{}, SemanticBuild{}, err
	}
	return result, SemanticBuild{Version: view.Version, ContentDigest: view.ContentDigest, Found: plan.Found(), New: plan.Missing(), EstimatedTokens: plan.EstimatedTokens()}, nil
}
