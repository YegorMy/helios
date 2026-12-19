package index

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
)

func TestWorktreeWatch(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "base")
	a := commit("A")
	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, profile, inputs, embed := semanticFixture(t, repo)
	var duringEmbed func()
	var embedErr error
	watch := NewWorktreeWatch(store, db, "", profile, func(ctx context.Context, batch []string) ([][]float32, error) {
		if embedErr != nil {
			return nil, embedErr
		}
		if duringEmbed != nil {
			duringEmbed()
		}
		return embed(ctx, batch)
	})
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if result, err := watch.Step(ctx, t0); err == nil || result != nil || len(*inputs) != 0 {
		t.Fatalf("without base: result=%+v inputs=%q err=%v", result, *inputs, err)
	}
	base, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed)
	if err != nil {
		t.Fatal(err)
	}
	write("a.md", "before start")
	first, err := watch.Step(ctx, t0)
	startInputs := []string{"# a.md\n# Lines 1-1\n\nbase", "# a.md\n# Lines 1-1\n\nbefore start"}
	if err != nil || first == nil || first.Build.Version != a || first.Build.New != 1 || !reflect.DeepEqual(*inputs, startInputs) {
		t.Fatalf("start=%+v inputs=%q err=%v", first, *inputs, err)
	}
	walkSemantic(t, ctx, db, profile, first.Address.String(), "a.md", []string{"before start"})
	views, err := db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 2 || views[1].Name != first.Address.String() || !reflect.DeepEqual(views[1].Owners, []string{WatchOwner}) {
		t.Fatalf("views=%+v err=%v", views, err)
	}
	*inputs = nil
	stepIdle := func(seconds int) {
		t.Helper()
		result, err := watch.Step(ctx, t0.Add(time.Duration(seconds)*time.Second))
		if err != nil || result != nil {
			t.Fatalf("t+%d: result=%+v err=%v", seconds, result, err)
		}
	}
	write("a.md", "intermediate")
	stepIdle(1)
	write("a.md", "final")
	stepIdle(3)
	stepIdle(4)
	walkSemantic(t, ctx, db, profile, first.Address.String(), "a.md", []string{"before start"})
	last, err := watch.Step(ctx, t0.Add(6*time.Second))
	want := []string{"# a.md\n# Lines 1-1\n\nfinal"}
	if err != nil || last == nil || last.Address != first.Address || last.Build.Version != a || last.Build.New != 1 || !reflect.DeepEqual(*inputs, want) {
		t.Fatalf("t+6: result=%+v inputs=%q err=%v", last, *inputs, err)
	}
	walkSemantic(t, ctx, db, profile, first.Address.String(), "a.md", []string{"final"})
	stepIdle(7)
	t.Logf("A=%s base=%s start=%s final=%s t+1,t+3,t+4=no publication t+6=published t+7=no publication inputs=%q",
		a, base.ContentDigest, first.Build.ContentDigest, last.Build.ContentDigest, *inputs)

	write("a.md", "cancelled")
	stepIdle(8)
	write("a.md", "final")
	stepIdle(9)
	stepIdle(12)
	write("a.md", "new branch")
	stepIdle(13)
	if out, err := exec.Command("git", "-C", repo, "switch", "-q", "-c", "watch-next").CombinedOutput(); err != nil {
		t.Fatalf("git switch: %s: %v", out, err)
	}
	failure := errors.New("embedding failed")
	embedErr = failure
	failed, err := watch.Step(ctx, t0.Add(14*time.Second))
	if failed != nil || !errors.Is(err, failure) {
		t.Fatalf("switch failed=%+v err=%v", failed, err)
	}
	views, err = db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 2 || !reflect.DeepEqual(views[1].Owners, []string{WatchOwner}) {
		t.Fatalf("after failed switch: views=%+v err=%v", views, err)
	}
	embedErr = nil
	switched, err := watch.Step(ctx, t0.Add(14*time.Second))
	if err != nil || switched == nil || switched.Address == first.Address || switched.Build.Version != a {
		t.Fatalf("new address=%+v err=%v", switched, err)
	}
	walkSemantic(t, ctx, db, profile, switched.Address.String(), "a.md", []string{"new branch"})

	write("a.md", "captured")
	stepIdle(15)
	duringEmbed = func() { write("a.md", "edited during embedding") }
	inFlight, err := watch.Step(ctx, t0.Add(18*time.Second))
	duringEmbed = nil
	if err != nil || inFlight == nil || inFlight.Address != switched.Address {
		t.Fatalf("in flight=%+v err=%v", inFlight, err)
	}
	stepIdle(19)
	embedErr = failure
	failed, err = watch.Step(ctx, t0.Add(22*time.Second))
	if failed != nil || !errors.Is(err, failure) {
		t.Fatalf("failed=%+v err=%v", failed, err)
	}
	embedErr = nil
	recovered, err := watch.Step(ctx, t0.Add(23*time.Second))
	if err != nil || recovered == nil || recovered.Address != switched.Address {
		t.Fatalf("recovered=%+v err=%v", recovered, err)
	}
	walkSemantic(t, ctx, db, profile, switched.Address.String(), "a.md", []string{"edited during embedding"})
	stepIdle(24)

	other := NewWorktreeWatch(store, db, "", profile, embed)
	*inputs = nil
	attached, err := other.Step(ctx, t0.Add(25*time.Second))
	if err != nil || attached == nil || attached.Address != switched.Address || attached.Build.New != 0 || len(*inputs) != 0 {
		t.Fatalf("attach=%+v inputs=%q err=%v", attached, *inputs, err)
	}
}

func TestWorktreeWatchHandoffAndStop(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "base")
	a := commit("A")
	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, profile, inputs, embed := semanticFixture(t, repo)
	if _, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed); err != nil {
		t.Fatal(err)
	}
	watch := NewWorktreeWatch(store, db, "", profile, embed)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 123, time.UTC)
	if err := watch.Stop(ctx, t0); err != nil {
		t.Fatal(err)
	}
	write("a.md", "changed")
	first, err := watch.Step(ctx, t0)
	if err != nil || first == nil || first.Build.New != 1 {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	*inputs = nil
	if out, err := exec.Command("git", "-C", repo, "switch", "-q", "-c", "next").CombinedOutput(); err != nil {
		t.Fatalf("git switch: %s: %v", out, err)
	}
	next, err := watch.Step(ctx, t0.Add(time.Second))
	if err != nil || next == nil || next.Address == first.Address || next.Build.New != 0 || len(*inputs) != 0 {
		t.Fatalf("next=%+v inputs=%q err=%v", next, *inputs, err)
	}
	client := ClientOwner("handoff")
	if err := db.AddOwner(ctx, profile.Contract.ID(), next.Address.String(), client); err != nil {
		t.Fatal(err)
	}
	write("a.md", "pending")
	if publication, err := watch.Step(ctx, t0.Add(2*time.Second)); err != nil || publication != nil {
		t.Fatalf("pending=%+v err=%v", publication, err)
	}
	stopAt := t0.Add(3 * time.Second)
	if err := watch.Stop(ctx, stopAt); err != nil {
		t.Fatal(err)
	}
	views, err := db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 2 || views[0].Name != "" || views[1].Name != next.Address.String() ||
		!reflect.DeepEqual(views[1].Owners, []string{client}) || views[1].CacheAt == nil || !views[1].CacheAt.Equal(stopAt) || len(*inputs) != 0 {
		t.Fatalf("after stop: views=%+v inputs=%q err=%v", views, *inputs, err)
	}
	walkSemantic(t, ctx, db, profile, next.Address.String(), "a.md", []string{"changed"})
	t.Logf("old=%s new=%s cache=%s inputs after first publication=%q", first.Address.String(), next.Address.String(), stopAt.Format(time.RFC3339Nano), *inputs)

	write("a.md", "changed")
	if _, err := watch.Step(ctx, stopAt); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "switch", "-q", "-c", "after-stop").CombinedOutput(); err != nil {
		t.Fatalf("git switch: %s: %v", out, err)
	}
	if err := watch.Stop(ctx, stopAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	views, err = db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 2 || views[1].Name != next.Address.String() ||
		!reflect.DeepEqual(views[1].Owners, []string{client}) || views[1].CacheAt != nil || len(*inputs) != 0 {
		t.Fatalf("stop after switch: views=%+v inputs=%q err=%v", views, *inputs, err)
	}

	cleaned, err := watch.Step(ctx, stopAt.Add(2*time.Second))
	if err != nil || cleaned == nil {
		t.Fatalf("publish before cleanup: publication=%+v err=%v", cleaned, err)
	}
	*inputs = nil
	if out, err := exec.Command("git", "-C", repo, "switch", "-q", "next").CombinedOutput(); err != nil {
		t.Fatalf("git switch: %s: %v", out, err)
	}
	plan, err := PlanMaintenance(ctx, repo, db, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyMaintenance(ctx, db, plan); err != nil {
		t.Fatal(err)
	}
	views, err = db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 2 || views[0].Name != "" || views[1].Name != next.Address.String() {
		t.Fatalf("after cleanup: removed=%s views=%+v err=%v", cleaned.Address.String(), views, err)
	}
	if out, err := exec.Command("git", "-C", repo, "switch", "-q", "after-stop").CombinedOutput(); err != nil {
		t.Fatalf("git switch back: %s: %v", out, err)
	}
	err = watch.Stop(ctx, stopAt.Add(3*time.Second))
	if err != nil || len(*inputs) != 0 {
		t.Fatalf("stop after cleanup: err=%v inputs=%q", err, *inputs)
	}
	views, err = db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 2 || views[0].Name != "" || views[1].Name != next.Address.String() ||
		!reflect.DeepEqual(views[1].Owners, []string{client}) || views[1].CacheAt != nil {
		t.Fatalf("after stop following cleanup: views=%+v err=%v", views, err)
	}
	t.Logf("stop after cleanup: success; views=base and %s (owner=%s, no cache); inputs=%q", next.Address.String(), client, *inputs)
}
