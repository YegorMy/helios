package index

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

func TestH25MaintenancePlan(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo, tree := filepath.Join(root, "repo"), filepath.Join(root, "tree")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git("init", "-q")
	git("config", "user.name", "Test")
	git("config", "user.email", "test@example.invalid")
	git("commit", "-q", "--allow-empty", "-m", "initial")
	git("worktree", "add", "-q", "-b", "fixture", tree)
	ctx := context.Background()
	address, version, err := source.ResolveWorktreeSource(ctx, tree)
	if err != nil {
		t.Fatal(err)
	}
	name := address.String()
	c, err := catalog.Create(ctx, filepath.Join(root, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	boundary := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fresh := boundary.Add(time.Hour)
	client := ClientOwner("a:opaque")
	contracts := []semantic.Contract{
		{Embedder: semantic.EmbedderOptions{Protocol: "fixture", Model: "one", Dimensions: 2}},
		{Embedder: semantic.EmbedderOptions{Protocol: "fixture", Model: "two", Dimensions: 2}},
	}
	var key semantic.Key
	key[0] = 1
	for i, contract := range contracts {
		base := catalog.Base{View: catalog.View{Contract: contract, Version: version}, Files: []catalog.File{{Path: "base", Digest: "base"}}}
		result := semantic.Result{
			NewVectors:  []semantic.Vector{{Key: key, Values: []float32{1, 2}}},
			Occurrences: []semantic.Occurrence{{Path: "base", Key: key}},
		}
		if err := c.SaveBase(ctx, base, result); err != nil {
			t.Fatal(err)
		}
		retention := catalog.Retention{CacheAt: &fresh}
		if i == 1 {
			retention.Owner = &client
		}
		delta := catalog.Delta{View: catalog.View{Contract: contract, Version: version}, Changes: []catalog.Change{{Path: "delta", Digest: "delta"}}}
		if err := c.SaveDelta(ctx, name, retention, delta, semantic.Result{Occurrences: []semantic.Occurrence{{Path: "delta", Key: key}}}); err != nil {
			t.Fatal(err)
		}
	}
	git("worktree", "remove", tree)
	before, err := c.Maintenance(ctx, boundary)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := PlanMaintenance(ctx, repo, c, boundary)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Remove != (MaintenanceCounts{Snapshots: 1, Occurrences: 1}) || plan.Remaining != (MaintenanceCounts{Snapshots: 3, Occurrences: 3}) {
		t.Fatalf("counts: %+v", plan)
	}
	if len(plan.Views) != 4 {
		t.Fatalf("views: %+v", plan.Views)
	}
	for _, decision := range plan.Views {
		if decision.Name == "" {
			if decision.Removed || decision.RemoveCache || len(decision.RemoveOwners) != 0 {
				t.Fatalf("base: %+v", decision)
			}
			continue
		}
		if decision.Name != name || !reflect.DeepEqual(decision.Reasons, []MaintenanceReason{source.SourceTreeMissing}) || !decision.RemoveCache || decision.RemainingCache {
			t.Fatalf("delta: %+v", decision)
		}
		switch decision.FamilyID {
		case contracts[0].ID():
			if !decision.Removed || decision.ReleasedOccurrences != 1 || len(decision.RemainingOwners) != 0 {
				t.Fatalf("cache-only: %+v", decision)
			}
		case contracts[1].ID():
			if decision.Removed || decision.ReleasedOccurrences != 0 || !reflect.DeepEqual(decision.RemainingOwners, []string{client}) {
				t.Fatalf("client: %+v", decision)
			}
		default:
			t.Fatalf("unexpected family: %+v", decision)
		}
	}
	after, err := c.Maintenance(ctx, boundary)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("catalog changed: before=%+v after=%+v err=%v", before, after, err)
	}
	if _, err := PlanMaintenance(ctx, filepath.Join(root, "missing"), c, boundary); err == nil || !strings.Contains(err.Error(), "reconcile") {
		t.Fatalf("Git error not propagated: %v", err)
	}

	unknown := "unrecognized"
	watch := WatchOwner
	old := boundary.Add(-time.Hour)
	for _, entry := range []struct {
		name  string
		owner string
	}{
		{unknown, watch},
		{"other-unrecognized", "other"},
	} {
		delta := catalog.Delta{View: catalog.View{Contract: contracts[0]}, Changes: []catalog.Change{{Path: "extra", Digest: "extra"}}}
		if err := c.SaveDelta(ctx, entry.name, catalog.Retention{Owner: &entry.owner, CacheAt: &old}, delta, semantic.Result{Occurrences: []semantic.Occurrence{{Path: "extra", Key: key}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.AddOwner(ctx, contracts[1].ID(), name, WatchOwner); err != nil {
		t.Fatal(err)
	}
	if err := c.AddOwner(ctx, contracts[1].ID(), name, "unrecognized-owner"); err != nil {
		t.Fatal(err)
	}
	plan, err = PlanMaintenance(ctx, repo, c, boundary)
	if err != nil {
		t.Fatal(err)
	}
	for _, decision := range plan.Views {
		if decision.Name == unknown || decision.Name == "other-unrecognized" {
			if !reflect.DeepEqual(decision.Reasons, []MaintenanceReason{UnknownAddress}) || decision.RemoveCache || len(decision.RemoveOwners) != 0 || decision.Removed || !decision.RemainingCache {
				t.Fatalf("unknown address: %+v", decision)
			}
			if decision.Name == "other-unrecognized" && !reflect.DeepEqual(decision.UnknownOwners, []string{"other"}) {
				t.Fatalf("unknown address owner: %+v", decision)
			}
		}
		if decision.FamilyID == contracts[1].ID() && decision.Name == name {
			if !reflect.DeepEqual(decision.RemoveOwners, []string{WatchOwner}) || !reflect.DeepEqual(decision.UnknownOwners, []string{"unrecognized-owner"}) || decision.Removed {
				t.Fatalf("owners: %+v", decision)
			}
		}
	}
	if plan.Remove != (MaintenanceCounts{Snapshots: 1, Occurrences: 1}) || plan.Remaining != (MaintenanceCounts{Snapshots: 5, Occurrences: 5}) {
		t.Fatalf("second plan counts: %+v", plan)
	}
	if err := ApplyMaintenance(ctx, c, plan); err != nil {
		t.Fatal(err)
	}
	remaining, err := c.Maintenance(ctx, boundary)
	if err != nil {
		t.Fatal(err)
	}
	type viewKey struct{ family, name string }
	type retention struct {
		owners []string
		cache  *time.Time
	}
	expected := map[viewKey]retention{
		{contracts[0].ID(), ""}:                   {},
		{contracts[1].ID(), ""}:                   {},
		{contracts[0].ID(), unknown}:              {owners: []string{watch}, cache: &old},
		{contracts[0].ID(), "other-unrecognized"}: {owners: []string{"other"}, cache: &old},
		{contracts[1].ID(), name}:                 {owners: []string{client, "unrecognized-owner"}},
	}
	var actual MaintenanceCounts
	for _, view := range remaining {
		key := viewKey{view.FamilyID, view.Name}
		want, ok := expected[key]
		if !ok || !reflect.DeepEqual(view.Owners, want.owners) || !reflect.DeepEqual(view.CacheAt, want.cache) || view.Occurrences != 1 {
			t.Fatalf("unexpected remaining view: %+v", view)
		}
		delete(expected, key)
		actual.Snapshots++
		actual.Occurrences += view.Occurrences
	}
	if len(expected) != 0 || actual != plan.Remaining {
		t.Fatalf("remaining: counts=%+v missing=%+v, planned=%+v", actual, expected, plan.Remaining)
	}
}
