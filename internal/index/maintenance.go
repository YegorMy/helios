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

type MaintenanceReason string

const (
	CacheExpired    MaintenanceReason = "cache_expired"
	RefMissing      MaintenanceReason = "ref_missing"
	WorktreeMissing MaintenanceReason = "worktree_missing"
	ContextChanged  MaintenanceReason = "context_changed"
	UnknownAddress  MaintenanceReason = "unknown_address"
)

type MaintenanceCounts struct {
	Snapshots   int
	Occurrences int64
}

type MaintenanceDecision struct {
	FamilyID            string
	Name                string
	Reasons             []MaintenanceReason
	RemoveCache         bool
	RemoveOwners        []string
	RemainingCache      bool
	RemainingOwners     []string
	UnknownOwners       []string
	Removed             bool
	ReleasedOccurrences int64
}

type MaintenancePlan struct {
	Views     []MaintenanceDecision
	Remove    MaintenanceCounts
	Remaining MaintenanceCounts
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
		var state source.SourceState
		known := false
		if view.Name != "" {
			address, err := source.ParseAddress(view.Name)
			if err != nil {
				decision.Reasons = append(decision.Reasons, UnknownAddress)
			} else {
				known = true
				if address.Kind == source.CommitAddress {
					state = source.SourcePresent
				} else if cached, ok := states[view.Name]; ok {
					state = cached
				} else {
					state, err = source.ReconcileAddress(ctx, repo, address)
					if err != nil {
						return MaintenancePlan{}, fmt.Errorf("reconcile %q: %w", view.Name, err)
					}
					states[view.Name] = state
				}
				if state != source.SourcePresent {
					decision.Reasons = append(decision.Reasons, MaintenanceReason(state))
				}
				if view.CacheExpired {
					decision.Reasons = append(decision.Reasons, CacheExpired)
				}
				decision.RemoveCache = view.CacheAt != nil && (view.CacheExpired || state != source.SourcePresent)
				decision.RemainingCache = view.CacheAt != nil && !decision.RemoveCache
			}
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
		decision.Removed = view.Name != "" && known && !decision.RemainingCache && len(decision.RemainingOwners) == 0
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
