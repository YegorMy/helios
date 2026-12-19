package index

import (
	"context"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

type WorktreeWatch struct {
	store   Store
	catalog *catalog.Catalog
	module  string
	profile semantic.Profile
	embed   EmbedFunc

	observed bool
	address  source.Address
	pending  *watchPending
}

type watchPending struct {
	address source.Address
	version string
	digest  string
	since   time.Time
}

type WatchPublication struct {
	Address source.Address
	Build   SemanticBuild
}

func NewWorktreeWatch(store Store, c *catalog.Catalog, module string, profile semantic.Profile, embed EmbedFunc) *WorktreeWatch {
	return &WorktreeWatch{store: store, catalog: c, module: module, profile: profile, embed: embed}
}

func (w *WorktreeWatch) Step(ctx context.Context, now time.Time) (*WatchPublication, error) {
	if !w.observed {
		return w.publish(ctx)
	}
	state, err := w.store.ReadSemanticWorktreeState(ctx, w.catalog, w.profile.Contract)
	if err != nil {
		return nil, err
	}
	if state.Address != w.address {
		w.pending = nil
		return w.publish(ctx)
	}
	if state.Coverage == CoverageExact {
		w.pending = nil
		return nil, nil
	}
	if w.pending == nil || w.pending.address != state.Address || w.pending.version != state.CurrentVersion || w.pending.digest != state.CurrentDigest {
		w.pending = &watchPending{address: state.Address, version: state.CurrentVersion, digest: state.CurrentDigest, since: now}
		return nil, nil
	}
	if now.Sub(w.pending.since) < 3*time.Second {
		return nil, nil
	}
	return w.publish(ctx)
}

func (w *WorktreeWatch) publish(ctx context.Context) (*WatchPublication, error) {
	address, build, err := w.store.UpdateSemanticWorktree(ctx, w.catalog, WatchOwner, w.module, w.profile, w.embed)
	if err != nil {
		return nil, err
	}
	w.observed = true
	w.address = address
	w.pending = nil
	return &WatchPublication{Address: address, Build: build}, nil
}
