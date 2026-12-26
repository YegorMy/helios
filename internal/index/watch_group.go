package index

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

// A discovered worktree is let go after this long without a publication.
const idleLimit = 24 * time.Hour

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

	own   map[string]bool      // roots the group was created with
	seen  map[string]revision  // HEAD of each worktree; nil turns discovery off
	found map[string]time.Time // discovered roots and their last change
}

type revision struct{ head, ref string }

type listedWorktree struct {
	source.WorktreeEntry
	err error // the folder could not be examined
}

type GroupError struct {
	Root      string
	Operation string
	Err       error
	// Discovered marks a failure of a discovered worktree rather than of the project.
	Discovered bool
}

type GroupResult struct {
	Publications []WatchPublication
	Removed      []string
	Checked      []string // roots checked or updated without error on this pass
	Maintenance  *MaintenancePlan
	Errors       []GroupError
	Remaining    int      // worktrees that were not discovered
	Discovered   []string // discovered roots watched after this pass
}

func NewWorktreeGroup(ctx context.Context, store Store, roots []string, c *catalog.Catalog, days int, module string, profile semantic.Profile, embed EmbedFunc) (*WorktreeGroup, error) {
	if store.common == "" || (c != nil && days <= 0) {
		return nil, fmt.Errorf("group requires an open project and positive cache days")
	}
	g := &WorktreeGroup{store: store, catalog: c, days: days, module: module, profile: profile, embed: embed, maintenance: true,
		own: make(map[string]bool), found: make(map[string]time.Time)}
	for _, root := range roots {
		if err := g.Add(ctx, root); err != nil {
			return nil, err
		}
	}
	for _, watch := range g.watches {
		g.own[watch.store.Repo] = true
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
	trees, err := g.worktrees(ctx)
	if err != nil {
		result.Errors = append(result.Errors, GroupError{Root: g.store.common, Operation: "worktrees", Err: err})
	} else {
		if !stop && g.seen != nil {
			g.take(ctx, now, trees, &result)
		}
		g.visit(ctx, now, stop, update, trees, &result)
	}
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
	g.count(&result)
	return result
}

// discover remembers the present worktrees; later passes take new and moved ones.
func (g *WorktreeGroup) discover(ctx context.Context) error {
	trees, err := g.worktrees(ctx)
	if err != nil {
		return fmt.Errorf("list worktrees: %w", err)
	}
	g.seen = make(map[string]revision)
	for _, tree := range trees {
		g.seen[tree.Root] = revision{tree.Head, tree.Ref}
	}
	return nil
}

// worktrees lists the project's worktrees except those whose folder is gone.
func (g *WorktreeGroup) worktrees(ctx context.Context) ([]listedWorktree, error) {
	entries, err := source.ListWorktrees(ctx, g.store.common)
	if err != nil {
		return nil, err
	}
	var trees []listedWorktree
	for _, entry := range entries {
		_, err := os.Stat(entry.Root)
		if !errors.Is(err, os.ErrNotExist) {
			trees = append(trees, listedWorktree{entry, err})
		}
	}
	return trees, nil
}

// take adds the unwatched worktrees that are new or whose HEAD or branch changed.
func (g *WorktreeGroup) take(ctx context.Context, now time.Time, trees []listedWorktree, result *GroupResult) {
	watched := make(map[string]bool)
	for _, watch := range g.watches {
		watched[watch.store.Repo] = true
	}
	seen := make(map[string]revision)
	for _, tree := range trees {
		if tree.Bare {
			continue
		}
		at := revision{tree.Head, tree.Ref}
		old, known := g.seen[tree.Root]
		if known {
			seen[tree.Root] = old
		}
		if !watched[tree.Root] {
			if known && old == at {
				continue
			}
			err := tree.err
			if err == nil {
				err = g.Add(ctx, tree.Root)
			}
			if err != nil {
				result.Errors = append(result.Errors, GroupError{Root: tree.Root, Operation: "discover", Err: err, Discovered: true})
				continue
			}
			if !g.own[tree.Root] {
				g.found[tree.Root] = now
			}
		}
		seen[tree.Root] = at
	}
	g.seen = seen
}

// visit drops missing worktrees and stops or steps the others.
func (g *WorktreeGroup) visit(ctx context.Context, now time.Time, stop, update bool, trees []listedWorktree, result *GroupResult) {
	present := make(map[string]error)
	for _, tree := range trees {
		present[tree.Root] = tree.err
	}
	remaining := g.watches[:0]
	for _, watch := range g.watches {
		root := watch.store.Repo
		changed, found := g.found[root]
		fail := func(operation string, err error) {
			result.Errors = append(result.Errors, GroupError{Root: root, Operation: operation, Err: err, Discovered: found})
		}
		statErr, listed := present[root]
		if !listed {
			result.Removed = append(result.Removed, root)
			delete(g.found, root)
			g.maintenance = true
			continue
		}
		if statErr != nil {
			fail("reconcile", statErr)
			remaining = append(remaining, watch)
			continue
		}
		if stop {
			if err := watch.Stop(ctx, now); err != nil {
				fail("stop", err)
				remaining = append(remaining, watch)
			} else {
				delete(g.found, root)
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
				fail("step", err)
			} else {
				result.Checked = append(result.Checked, root)
				if publication != nil {
					result.Publications = append(result.Publications, *publication)
				}
			}
			if found && publication != nil {
				g.found[root] = now
			} else if found && now.Sub(changed) >= idleLimit {
				if err := watch.Stop(ctx, now); err != nil {
					fail("stop", err)
				} else {
					delete(g.found, root)
					continue
				}
			}
		}
		remaining = append(remaining, watch)
	}
	g.watches = remaining
}

// count reports which of the watched worktrees were discovered.
func (g *WorktreeGroup) count(result *GroupResult) {
	for _, watch := range g.watches {
		if _, found := g.found[watch.store.Repo]; found {
			result.Discovered = append(result.Discovered, watch.store.Repo)
		}
	}
	result.Remaining = len(g.watches) - len(result.Discovered)
}
