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
	stopped bool
}

type ObservationResult struct {
	Base    BaseResult
	BaseErr error
	Group   GroupResult
}

type ObservationStopResult struct {
	Group    GroupResult
	CloseErr error
}

func OpenObservation(ctx context.Context, store Store, cbm, module string, roots []string) (*Observation, error) {
	profile, embed, profileErr := store.localProfile()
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
	o := &Observation{store: store, cbm: cbm, catalog: c, group: group, limit: errors.Join(profileErr, storageErr)}
	if o.limit == nil {
		o.options = &BaseSemanticOptions{Catalog: c, Profile: profile, Module: module, Embed: embed}
	}
	return o, nil
}

func (o *Observation) Step(ctx context.Context, now time.Time) ObservationResult {
	if o.stopped {
		return ObservationResult{BaseErr: fmt.Errorf("observation is stopped")}
	}
	base, err := o.store.UpdateBase(ctx, o.cbm, o.options)
	if err == nil && base.Target == "" {
		err = fmt.Errorf("base_ref is required")
	}
	if o.limit != nil {
		base.Semantic.Err = o.limit
	}
	update := err == nil && base.Semantic.Err == nil && o.options != nil
	return ObservationResult{Base: base, BaseErr: err, Group: o.group.run(ctx, now, false, update)}
}

func (o *Observation) Stop(ctx context.Context, now time.Time) ObservationStopResult {
	if o.stopped {
		return ObservationStopResult{}
	}
	result := ObservationStopResult{Group: o.group.Stop(ctx, now)}
	if o.catalog != nil {
		result.CloseErr = o.catalog.Close()
	}
	o.stopped = true
	return result
}
