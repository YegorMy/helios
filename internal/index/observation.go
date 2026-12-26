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
	catalog *catalog.Catalog
	path    string
	options *BaseSemanticOptions
	group   *WorktreeGroup
	session *embeddingSession

	// Paid updates pause after a failed paid pass; nothing of this is persisted.
	now     func() time.Time
	delay   time.Duration
	retryAt time.Time
	failure error
}

const (
	firstRetryDelay = time.Minute
	maxRetryDelay   = 10 * time.Minute
)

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

func OpenObservation(ctx context.Context, store Store, module string, roots []string) (*Observation, error) {
	profile, embed, session, err := store.embeddingProfile()
	if err != nil {
		return nil, err
	}
	profile.MaxTokens = 0 // observation has no token ceiling
	path, days, err := store.Storage()
	if err != nil {
		return nil, err
	}
	if path == "" {
		return nil, fmt.Errorf("storage is required")
	}
	lock, err := lockCatalog(ctx, path)
	if err != nil {
		return nil, err
	}
	// Another process must not see a catalog that is still being created.
	c, err := openCatalog(ctx, path)
	lock.Close()
	if err != nil {
		return nil, fmt.Errorf("open storage %q: %w", path, err)
	}
	group, err := NewWorktreeGroup(ctx, store, roots, c, days, module, profile, embed)
	if err != nil {
		return nil, errors.Join(err, c.Close())
	}
	// Before the first base update, so worktrees created during it count as new.
	if err := group.discover(ctx); err != nil {
		return nil, errors.Join(err, c.Close())
	}
	o := &Observation{store: store, catalog: c, path: path, group: group, session: session, now: time.Now,
		options: &BaseSemanticOptions{Catalog: c, Profile: profile, Module: module, Embed: embed}}
	group.session = session
	group.block = o.block
	return o, nil
}

func (o *Observation) Step(ctx context.Context, now time.Time) ObservationResult {
	lock, err := lockCatalog(ctx, o.path)
	if err != nil {
		result := ObservationResult{BaseErr: err}
		o.group.count(&result.Group)
		return result
	}
	defer lock.Close()
	attempts, tokens := o.session.attempts, o.session.tokens
	options := o.options
	if o.now().Before(o.retryAt) {
		options = nil
	} else {
		o.failure = nil
	}
	base, err := o.store.UpdateBase(ctx, options)
	if o.session.attempts > attempts && (err != nil || base.Semantic.Err != nil) {
		o.block(errors.Join(err, base.Semantic.Err))
	}
	if err == nil && base.Target == "" {
		err = fmt.Errorf("base_ref is required")
	}
	if o.failure != nil {
		base.Semantic.Err = o.paused()
	}
	update := err == nil && base.Semantic.Err == nil
	group := o.group.run(ctx, now, false, update)
	if o.failure == nil && o.session.attempts > attempts {
		o.delay = 0
	}
	return ObservationResult{Base: base, BaseErr: err, Group: group, EmbeddingTokens: o.session.tokens - tokens}
}

func (o *Observation) block(err error) error {
	o.delay = min(max(2*o.delay, firstRetryDelay), maxRetryDelay)
	o.retryAt = o.now().Add(o.delay)
	o.failure = err
	return o.paused()
}

func (o *Observation) paused() error {
	return fmt.Errorf("paid embedding updates paused until %s; saved batches are kept, only the last one may be charged again: %w", o.retryAt.Format(time.RFC3339), o.failure)
}

func (o *Observation) Stop(ctx context.Context, now time.Time) ObservationStopResult {
	result := ObservationStopResult{Group: o.group.Stop(ctx, now)}
	result.CloseErr = o.catalog.Close()
	return result
}
