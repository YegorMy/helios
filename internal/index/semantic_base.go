package index

import (
	"context"
	"database/sql"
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
	EmbeddingTokens int
}

type EmbedFunc func(context.Context, []string) ([][]float32, error)

func (s Store) BuildSemanticBase(ctx context.Context, c *catalog.Catalog, revision, module string, profile semantic.Profile, embed EmbedFunc) (SemanticBuild, error) {
	input := semanticInput{ctx: ctx, module: module, profile: profile}
	base, err := s.CaptureBase(ctx, revision, profile.Contract, input.receive)
	if err = input.close(err); err != nil {
		return SemanticBuild{}, err
	}
	result, build, err := s.embedSemantic(ctx, c, base.View, input.fragments, profile, embed)
	if err != nil {
		return SemanticBuild{}, err
	}
	if err := c.SaveBase(ctx, base, result); err != nil {
		return SemanticBuild{}, err
	}
	return build, nil
}

func (s Store) AdvanceSemanticBase(ctx context.Context, c *catalog.Catalog, revision, module string, profile semantic.Profile, embed EmbedFunc) (SemanticBuild, error) {
	input := semanticInput{ctx: ctx, module: module, profile: profile}
	delta, err := s.CaptureDelta(ctx, c, profile.Contract, "", revision, input.receive)
	if err = input.close(err); err != nil {
		return SemanticBuild{}, err
	}
	result, build, err := s.embedSemantic(ctx, c, delta.View, input.fragments, profile, embed)
	if err != nil {
		return SemanticBuild{}, err
	}
	if err := c.AdvanceBase(ctx, delta.View, delta.Changes, result); err != nil {
		return SemanticBuild{}, err
	}
	return build, nil
}

func (s Store) UpdateSemanticWorktree(ctx context.Context, c *catalog.Catalog, owner, module string, profile semantic.Profile, embed EmbedFunc) (source.Address, SemanticBuild, error) {
	input := semanticInput{ctx: ctx, module: module, profile: profile}
	capture, err := s.CaptureWorktree(ctx, c, profile.Contract, input.receive)
	if err = input.close(err); err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	result, build, err := s.embedSemantic(ctx, c, capture.Delta.View, input.fragments, profile, embed)
	if err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	if err := publishNamed(ctx, s.Repo, c, capture.Address, owner, capture.Create, capture.Delta, result); err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	return capture.Address, build, nil
}

func (s Store) UpdateSemanticCommit(ctx context.Context, c *catalog.Catalog, commit, owner, module string, profile semantic.Profile, embed EmbedFunc) (source.Address, SemanticBuild, error) {
	address, sha, err := source.ResolveCommitSource(ctx, s.Repo, commit)
	if err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	return s.updateSemanticCommitSource(ctx, c, address, sha, owner, module, profile, embed)
}

func (s Store) UpdateSemanticRef(ctx context.Context, c *catalog.Catalog, ref, owner, module string, profile semantic.Profile, embed EmbedFunc) (source.Address, SemanticBuild, error) {
	address, sha, err := source.ResolveRefSource(ctx, s.Repo, ref)
	if err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	return s.updateSemanticCommitSource(ctx, c, address, sha, owner, module, profile, embed)
}

func (s Store) updateSemanticCommitSource(ctx context.Context, c *catalog.Catalog, address source.Address, sha, owner, module string, profile semantic.Profile, embed EmbedFunc) (source.Address, SemanticBuild, error) {
	name := address.String()
	_, err := c.View(ctx, profile.Contract, name)
	create := errors.Is(err, sql.ErrNoRows)
	if create {
		name = ""
	} else if err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	input := semanticInput{ctx: ctx, module: module, profile: profile}
	delta, err := s.CaptureDelta(ctx, c, profile.Contract, name, sha, input.receive)
	if err = input.close(err); err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	result, build, err := s.embedSemantic(ctx, c, delta.View, input.fragments, profile, embed)
	if err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	if err := publishNamed(ctx, s.Repo, c, address, owner, create, delta, result); err != nil {
		return source.Address{}, SemanticBuild{}, err
	}
	return address, build, nil
}

func publishNamed(ctx context.Context, repo string, c *catalog.Catalog, address source.Address, owner string, create bool, delta catalog.Delta, result semantic.Result) error {
	name := address.String()
	state, err := source.ReconcileAddress(ctx, repo, address)
	if err != nil {
		return fmt.Errorf("reconcile %s: %w", name, err)
	}
	if state != source.SourcePresent {
		return fmt.Errorf("source %s: %s", name, state)
	}
	if create {
		return c.SaveDelta(ctx, name, catalog.Retention{Owner: &owner}, delta, result)
	}
	if err := c.AdvanceDelta(ctx, name, delta.View, delta.Changes, result); err != nil {
		return err
	}
	return c.AddOwner(ctx, delta.FamilyID, name, owner)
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

func (s Store) embedSemantic(ctx context.Context, c *catalog.Catalog, view catalog.View, fragments []semantic.Fragment, profile semantic.Profile, embed EmbedFunc) (semantic.Result, SemanticBuild, error) {
	plan, err := semantic.Prepare(ctx, view.FamilyID, fragments, func(ctx context.Context, keys []semantic.Key) (map[semantic.Key]struct{}, error) {
		return c.Find(ctx, view.FamilyID, keys)
	}, profile.Contract.CharsPerToken)
	if err != nil {
		return semantic.Result{}, SemanticBuild{}, err
	}
	if s.Planned != nil {
		s.Planned(plan.EstimatedTokens())
	}
	result, err := plan.Execute(ctx, profile.MaxTokens, profile.BatchTokens, embed, func(ctx context.Context, vectors []semantic.Vector) error {
		return c.SaveVectors(ctx, view.Contract, vectors)
	})
	if err != nil {
		return semantic.Result{}, SemanticBuild{}, err
	}
	result.NewVectors = nil // already saved batch by batch
	return result, SemanticBuild{Version: view.Version, ContentDigest: view.ContentDigest, Found: plan.Found(), New: plan.Missing(), EstimatedTokens: plan.EstimatedTokens()}, nil
}
