package index

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
)

type Observation struct {
	store   Store
	cbm     string
	catalog *catalog.Catalog
	options *BaseSemanticOptions
	limit   error
	group   *WorktreeGroup
	session *embeddingSession
}

type ObservationResult struct {
	Base            BaseResult
	BaseErr         error
	Group           GroupResult
	EmbeddingTokens int
}

type ObservationStopResult struct {
	Group    GroupResult
	CloseErr error
}

func OpenObservation(ctx context.Context, store Store, cbm, module string, roots []string) (*Observation, error) {
	profile, embed, session, profileErr := store.embeddingProfile()
	path, days, storageErr := store.Storage()
	var c *catalog.Catalog
	if storageErr == nil {
		if path == "" {
			storageErr = fmt.Errorf("storage is required")
		} else {
			c, storageErr = catalog.Open(ctx, path)
			if storageErr != nil {
				storageErr = fmt.Errorf("open storage %q: %w", path, storageErr)
			}
		}
	}
	group, err := NewWorktreeGroup(ctx, store, roots, c, days, module, profile, embed)
	if err != nil {
		if c != nil {
			err = errors.Join(err, c.Close())
		}
		return nil, err
	}
	o := &Observation{store: store, cbm: cbm, catalog: c, group: group, session: session, limit: errors.Join(profileErr, storageErr)}
	group.session = session
	group.block = o.block
	if o.limit == nil {
		o.options = &BaseSemanticOptions{Catalog: c, Profile: profile, Module: module, Embed: embed}
	}
	return o, nil
}

func (o *Observation) Step(ctx context.Context, now time.Time) ObservationResult {
	var attempts, tokens int
	if o.session != nil {
		attempts, tokens = o.session.attempts, o.session.tokens
	}
	options := o.options
	if o.limit != nil {
		options = nil
	}
	base, err := o.store.UpdateBase(ctx, o.cbm, options)
	if o.session != nil && o.session.attempts > attempts && (err != nil || base.Semantic.Err != nil) {
		o.block(errors.Join(err, base.Semantic.Err))
	}
	if err == nil && base.Target == "" {
		err = fmt.Errorf("base_ref is required")
	}
	if o.limit != nil {
		base.Semantic.Err = o.limit
	}
	update := err == nil && base.Semantic.Err == nil
	group := o.group.run(ctx, now, false, update)
	result := ObservationResult{Base: base, BaseErr: err, Group: group}
	if o.session != nil {
		result.EmbeddingTokens = o.session.tokens - tokens
	}
	return result
}

func (o *Observation) block(err error) error {
	o.limit = fmt.Errorf("paid embedding updates stopped; manually restart watch to resume; unsaved data may be charged again: %w", err)
	return o.limit
}

func (o *Observation) Stop(ctx context.Context, now time.Time) ObservationStopResult {
	result := ObservationStopResult{Group: o.group.Stop(ctx, now)}
	if o.catalog != nil {
		result.CloseErr = o.catalog.Close()
	}
	return result
}
