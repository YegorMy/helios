package index

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
)

func TestWorktreeGroup(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "base")
	a := commit("A")
	tree := filepath.Join(root, "tree")
	git := func(dir string, args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git(repo, "worktree", "add", "-q", "-b", "other", tree)
	if err := os.WriteFile(filepath.Join(tree, "a.md"), []byte("other tree"), 0600); err != nil {
		t.Fatal(err)
	}
	git(tree, "add", "a.md")
	git(tree, "commit", "-qm", "other")
	write("a.md", "first tree")

	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, profile, inputs, embed := semanticFixture(t, repo)
	store, err := Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed); err != nil {
		t.Fatal(err)
	}
	failure := errors.New("embedding failed")
	var embedErr error
	group, err := NewWorktreeGroup(ctx, store, []string{repo, tree, tree}, db, 7, "", profile, func(ctx context.Context, batch []string) ([][]float32, error) {
		if embedErr != nil {
			return nil, embedErr
		}
		return embed(ctx, batch)
	})
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	start := group.Step(ctx, t0)
	if len(start.Errors) != 0 || len(start.Publications) != 2 || start.Remaining != 2 || start.Maintenance == nil {
		t.Fatalf("start: %+v", start)
	}
	first, other := start.Publications[0], start.Publications[1]
	walkSemantic(t, ctx, db, profile, first.Address.String(), "a.md", []string{"first tree"})
	walkSemantic(t, ctx, db, profile, other.Address.String(), "a.md", []string{"other tree"})
	idle := group.Step(ctx, t0.Add(time.Second))
	if len(idle.Errors) != 0 || len(idle.Publications) != 0 || idle.Maintenance != nil {
		t.Fatalf("idle: %+v", idle)
	}

	git(repo, "worktree", "remove", tree)
	git(repo, "show-ref", "--verify", "--quiet", "refs/heads/other")
	git(repo, "switch", "-q", "-c", "next")
	write("a.md", "new branch")
	embedErr = failure
	failed := group.Step(ctx, t0.Add(2*time.Second))
	if len(failed.Errors) != 1 || failed.Errors[0].Root != first.Address.Root || failed.Errors[0].Operation != "step" ||
		!errors.Is(failed.Errors[0].Err, failure) || !reflect.DeepEqual(failed.Removed, []string{other.Address.Root}) ||
		failed.Remaining != 1 || failed.Maintenance == nil || failed.Maintenance.Remove.Snapshots != 2 {
		t.Fatalf("failed step: %+v", failed)
	}
	views, err := db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 1 || views[0].Name != "" {
		t.Fatalf("after removal: views=%+v err=%v", views, err)
	}
	embedErr = nil
	next := group.Step(ctx, t0.Add(3*time.Second))
	if len(next.Errors) != 0 || len(next.Publications) != 1 || next.Publications[0].Address == first.Address || next.Maintenance != nil {
		t.Fatalf("retry: %+v", next)
	}
	last := next.Publications[0]
	walkSemantic(t, ctx, db, profile, last.Address.String(), "a.md", []string{"new branch"})
	*inputs = nil
	write("a.md", "not published")
	stopAt := t0.Add(4 * time.Second)
	stopped := group.Stop(ctx, stopAt)
	if len(stopped.Errors) != 0 || stopped.Remaining != 0 || len(stopped.Publications) != 0 || stopped.Maintenance != nil || len(*inputs) != 0 {
		t.Fatalf("stop: %+v inputs=%q", stopped, *inputs)
	}
	views, err = db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 2 || views[0].Name != "" || views[1].Name != last.Address.String() ||
		len(views[1].Owners) != 0 || views[1].CacheAt == nil || !views[1].CacheAt.Equal(stopAt) {
		t.Fatalf("after stop: views=%+v err=%v", views, err)
	}
	walkSemantic(t, ctx, db, profile, last.Address.String(), "a.md", []string{"new branch"})
	t.Logf("start=2 idle=0 failed=%v removed=%q maintenance removed=%d retry=1 stop cache=%s", failure, failed.Removed, failed.Maintenance.Remove.Snapshots, stopAt.Format(time.RFC3339))

	git(repo, "worktree", "add", "-q", tree, "other")
	if err := os.WriteFile(filepath.Join(tree, "a.md"), []byte("reselected"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := group.Add(ctx, tree); err != nil {
		t.Fatal(err)
	}
	reselected := group.Step(ctx, t0.Add(5*time.Second))
	if len(reselected.Errors) != 0 || len(reselected.Publications) != 1 || reselected.Remaining != 1 {
		t.Fatalf("reselected: %+v", reselected)
	}
	walkSemantic(t, ctx, db, profile, reselected.Publications[0].Address.String(), "a.md", []string{"reselected"})
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}
	final := group.Stop(ctx, t0.Add(6*time.Second))
	if len(final.Errors) != 0 || !reflect.DeepEqual(final.Removed, []string{other.Address.Root}) || final.Remaining != 0 || final.Maintenance == nil {
		t.Fatalf("stop with missing tree: %+v", final)
	}
	views, err = db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 2 || views[0].Name != "" || views[1].Name != last.Address.String() || len(views[1].Owners) != 0 {
		t.Fatalf("after missing tree stop: views=%+v err=%v", views, err)
	}
}
