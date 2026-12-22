package index

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

type WorktreeGroup struct {
	store       Store
	catalog     *catalog.Catalog
	days        int
	module      string
	profile     semantic.Profile
	embed       EmbedFunc
	watches     []*WorktreeWatch
	maintenance bool
	session     *embeddingSession
	block       func(error) error
}

type GroupError struct {
	Root      string
	Operation string
	Err       error
}

type GroupResult struct {
	Publications []WatchPublication
	Removed      []string
	Checked      []string // roots checked or updated without error on this pass
	Maintenance  *MaintenancePlan
	Errors       []GroupError
	Remaining    int
}

func NewWorktreeGroup(ctx context.Context, store Store, roots []string, c *catalog.Catalog, days int, module string, profile semantic.Profile, embed EmbedFunc) (*WorktreeGroup, error) {
	if store.common == "" || (c != nil && days <= 0) {
		return nil, fmt.Errorf("group requires an open project and positive cache days")
	}
	g := &WorktreeGroup{store: store, catalog: c, days: days, module: module, profile: profile, embed: embed, maintenance: true}
	for _, root := range roots {
		if err := g.Add(ctx, root); err != nil {
			return nil, err
		}
	}
	return g, nil
}

func (g *WorktreeGroup) Add(ctx context.Context, root string) error {
	common, err := commonDir(ctx, root)
	if err != nil {
		return fmt.Errorf("worktree %q: %w", root, err)
	}
	if common != g.store.common {
		return fmt.Errorf("worktree %q belongs to another project", root)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	for _, watch := range g.watches {
		if watch.store.Repo == root {
			return nil
		}
	}
	store := g.store
	store.Repo = root
	g.watches = append(g.watches, NewWorktreeWatch(store, g.catalog, g.module, g.profile, g.embed))
	return nil
}

func (g *WorktreeGroup) Step(ctx context.Context, now time.Time) GroupResult {
	return g.run(ctx, now, false, true)
}

func (g *WorktreeGroup) Stop(ctx context.Context, now time.Time) GroupResult {
	return g.run(ctx, now, true, false)
}

func (g *WorktreeGroup) run(ctx context.Context, now time.Time, stop, update bool) GroupResult {
	var result GroupResult
	remaining := g.watches[:0]
	for _, watch := range g.watches {
		root := watch.store.Repo
		state, err := source.ReconcileAddress(ctx, g.store.common, source.Address{Kind: source.WorktreeAddress, Root: root})
		if err != nil {
			result.Errors = append(result.Errors, GroupError{Root: root, Operation: "reconcile", Err: err})
			remaining = append(remaining, watch)
			continue
		}
		if state == source.SourceTreeMissing {
			result.Removed = append(result.Removed, root)
			g.maintenance = true
			continue
		}
		if stop {
			if err := watch.Stop(ctx, now); err != nil {
				result.Errors = append(result.Errors, GroupError{Root: root, Operation: "stop", Err: err})
				remaining = append(remaining, watch)
			}
			continue
		}
		if update {
			attempts := 0
			if g.session != nil {
				attempts = g.session.attempts
			}
			publication, err := watch.Step(ctx, now)
			if err != nil {
				if g.session != nil && g.session.attempts > attempts {
					err = g.block(err)
					update = false
				}
				result.Errors = append(result.Errors, GroupError{Root: root, Operation: "step", Err: err})
			} else {
				result.Checked = append(result.Checked, root)
				if publication != nil {
					result.Publications = append(result.Publications, *publication)
				}
			}
		}
		remaining = append(remaining, watch)
	}
	g.watches = remaining
	if g.maintenance && g.catalog != nil {
		plan, err := PlanMaintenance(ctx, g.store.common, g.catalog, now.UTC().AddDate(0, 0, -g.days))
		if err == nil {
			result.Maintenance = &plan
			err = ApplyMaintenance(ctx, g.catalog, plan)
		}
		if err != nil {
			result.Errors = append(result.Errors, GroupError{Root: g.store.common, Operation: "maintenance", Err: err})
		} else {
			g.maintenance = false
		}
	}
	result.Remaining = len(g.watches)
	return result
}
