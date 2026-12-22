package index

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/source"
)

const WatchOwner = "watch"

func ClientOwner(id string) string { return "client:" + id }

type MaintenanceReason = source.SourceState

const (
	CacheExpired   MaintenanceReason = "cache_expired"
	UnknownAddress MaintenanceReason = "unknown_address"
)

type MaintenanceCounts struct {
	Snapshots   int   `json:"snapshots"`
	Occurrences int64 `json:"occurrences"`
}

type MaintenanceDecision struct {
	FamilyID            string              `json:"family_id"`
	Name                string              `json:"name"`
	Reasons             []MaintenanceReason `json:"reasons"`
	RemoveCache         bool                `json:"remove_cache"`
	RemoveOwners        []string            `json:"remove_owners"`
	RemainingCache      bool                `json:"remaining_cache"`
	RemainingOwners     []string            `json:"remaining_owners"`
	UnknownOwners       []string            `json:"unknown_owners"`
	Removed             bool                `json:"removed"`
	ReleasedOccurrences int64               `json:"released_occurrences"`
}

type MaintenancePlan struct {
	Views     []MaintenanceDecision `json:"views"`
	Remove    MaintenanceCounts     `json:"remove"`
	Remaining MaintenanceCounts     `json:"remaining"`
}

func (s Store) Cleanup(ctx context.Context, execute bool) (MaintenancePlan, error) {
	path, days, err := s.Storage()
	if err != nil {
		return MaintenancePlan{}, err
	}
	if path == "" {
		return MaintenancePlan{}, fmt.Errorf("storage is not configured")
	}
	c, err := catalog.Open(ctx, path)
	if err != nil {
		return MaintenancePlan{}, fmt.Errorf("open storage %q: %w", path, err)
	}
	defer c.Close()
	if execute {
		lock, err := lockCatalog(ctx, path)
		if err != nil {
			return MaintenancePlan{}, err
		}
		defer lock.Close()
	}
	plan, err := PlanMaintenance(ctx, s.Repo, c, time.Now().UTC().AddDate(0, 0, -days))
	if err != nil {
		return MaintenancePlan{}, err
	}
	if execute {
		if err := ApplyMaintenance(ctx, c, plan); err != nil {
			return MaintenancePlan{}, err
		}
	}
	return plan, nil
}

// PlanMaintenance describes changes without removing retention bases or data.
func PlanMaintenance(ctx context.Context, repo string, c *catalog.Catalog, boundary time.Time) (MaintenancePlan, error) {
	views, err := c.Maintenance(ctx, boundary)
	if err != nil {
		return MaintenancePlan{}, err
	}
	states := make(map[string]source.SourceState)
	var plan MaintenancePlan
	for _, view := range views {
		decision := MaintenanceDecision{
			FamilyID: view.FamilyID, Name: view.Name, RemainingCache: view.CacheAt != nil,
		}
		state, known, err := planSource(ctx, repo, states, view, &decision)
		if err != nil {
			return MaintenancePlan{}, err
		}
		for _, owner := range view.Owners {
			if known && state != source.SourcePresent && owner == WatchOwner {
				decision.RemoveOwners = append(decision.RemoveOwners, owner)
				continue
			}
			decision.RemainingOwners = append(decision.RemainingOwners, owner)
			if owner != WatchOwner && !strings.HasPrefix(owner, "client:") {
				decision.UnknownOwners = append(decision.UnknownOwners, owner)
			}
		}
		decision.Removed = known && !decision.RemainingCache && len(decision.RemainingOwners) == 0
		if decision.Removed {
			decision.ReleasedOccurrences = view.Occurrences
			plan.Remove.Snapshots++
			plan.Remove.Occurrences += view.Occurrences
		} else {
			plan.Remaining.Snapshots++
			plan.Remaining.Occurrences += view.Occurrences
		}
		plan.Views = append(plan.Views, decision)
	}
	return plan, nil
}

func planSource(ctx context.Context, repo string, states map[string]source.SourceState, view catalog.MaintenanceView, decision *MaintenanceDecision) (source.SourceState, bool, error) {
	if view.Name == "" {
		return "", false, nil
	}
	address, err := source.ParseAddress(view.Name)
	if err != nil {
		decision.Reasons = append(decision.Reasons, UnknownAddress)
		return "", false, nil
	}
	state, ok := states[view.Name]
	if !ok {
		state, err = source.ReconcileAddress(ctx, repo, address)
		if err != nil {
			return "", false, fmt.Errorf("reconcile %q: %w", view.Name, err)
		}
		states[view.Name] = state
	}
	if state != source.SourcePresent {
		decision.Reasons = append(decision.Reasons, state)
	}
	if view.CacheExpired {
		decision.Reasons = append(decision.Reasons, CacheExpired)
	}
	decision.RemoveCache = view.CacheAt != nil && (view.CacheExpired || state != source.SourcePresent)
	decision.RemainingCache = view.CacheAt != nil && !decision.RemoveCache
	return state, true, nil
}

// ApplyMaintenance removes the retention bases selected by a plan.
func ApplyMaintenance(ctx context.Context, c *catalog.Catalog, plan MaintenancePlan) error {
	for _, decision := range plan.Views {
		if decision.RemoveCache {
			if err := c.RemoveCache(ctx, decision.FamilyID, decision.Name); err != nil {
				return fmt.Errorf("remove cache for family %q view %q: %w", decision.FamilyID, decision.Name, err)
			}
		}
		for _, owner := range decision.RemoveOwners {
			if err := c.RemoveOwner(ctx, decision.FamilyID, decision.Name, owner); err != nil {
				return fmt.Errorf("remove owner %q for family %q view %q: %w", owner, decision.FamilyID, decision.Name, err)
			}
		}
	}
	return nil
}
