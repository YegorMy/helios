package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

const watchPause = 3 * time.Second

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
		return w.publish(ctx, now)
	}
	state, err := w.store.ReadSemanticWorktreeState(ctx, w.catalog, w.profile.Contract)
	if err != nil {
		return nil, err
	}
	if state.Address != w.address {
		w.pending = nil
		return w.publish(ctx, now)
	}
	if state.Coverage == CoverageExact {
		w.pending = nil
		return nil, nil
	}
	if w.pending == nil || w.pending.version != state.CurrentVersion || w.pending.digest != state.CurrentDigest {
		w.pending = &watchPending{version: state.CurrentVersion, digest: state.CurrentDigest, since: now}
		return nil, nil
	}
	if now.Sub(w.pending.since) < watchPause {
		return nil, nil
	}
	return w.publish(ctx, now)
}

func (w *WorktreeWatch) publish(ctx context.Context, now time.Time) (*WatchPublication, error) {
	address, build, err := w.store.UpdateSemanticWorktree(ctx, w.catalog, WatchOwner, w.module, w.profile, w.embed)
	if err != nil {
		return nil, err
	}
	if w.observed && w.address != address {
		if err := w.release(ctx, now); err != nil {
			return nil, err
		}
	}
	w.observed = true
	w.address = address
	w.pending = nil
	return &WatchPublication{Address: address, Build: build}, nil
}

func (w *WorktreeWatch) Stop(ctx context.Context, now time.Time) error {
	if !w.observed {
		return nil
	}
	if err := w.release(ctx, now); err != nil {
		return err
	}
	w.observed = false
	w.pending = nil
	return nil
}

func (w *WorktreeWatch) release(ctx context.Context, now time.Time) error {
	name := w.address.String()
	family := w.profile.Contract.ID()
	state, err := source.ReconcileAddress(ctx, w.store.Repo, w.address)
	if err != nil {
		return fmt.Errorf("reconcile %q: %w", name, err)
	}
	if state == source.SourcePresent {
		if err := w.catalog.KeepCache(ctx, family, name, now); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return fmt.Errorf("keep cache for %q: %w", name, err)
		}
	} else if err := w.catalog.RemoveCache(ctx, family, name); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("remove cache for %q: %w", name, err)
	}
	if err := w.catalog.RemoveOwner(ctx, family, name, WatchOwner); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("remove watch owner for %q: %w", name, err)
	}
	return nil
}
