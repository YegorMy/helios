package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
)

func TestObservation(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	ctx := context.Background()
	write("a.md", "first line\nold second\n")
	a := commit("A")
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	git("branch", "base", a)
	config, err := ConfigPath(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`{"base_ref":"refs/heads/base","semantic":{"embedder":{"provider":"local","dimensions":16},"text_chunk_lines":1},"storage":{"directory":%q}}`, filepath.Join(root, "data"))
	if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	path, _, err := store.Storage()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := catalog.Create(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	cbm := filepath.Join(root, "cbm")
	script := `#!/bin/sh
case "$3" in
  index_repository) printf '%s\n' '{"project":"fixture"}' ;;
  query_graph)
    case "$*" in
      *"MATCH (f:File)"*) printf '%s\n' '{"rows":[["a.md"]],"has_more":false}' ;;
      *) printf '%s\n' '{"rows":[],"has_more":false}' ;;
    esac ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(cbm, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	observation, err := OpenObservation(ctx, store, cbm, "", []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	first := observation.Step(ctx, now)
	if first.BaseErr != nil || first.Base.Target != a || !first.Base.Graph.Updated || first.Base.Graph.Err != nil ||
		first.Base.Semantic.Err == nil || !strings.Contains(first.Base.Semantic.Err.Error(), "not prepared") ||
		len(first.Group.Publications) != 0 || len(first.Group.Errors) != 0 || first.Group.Maintenance == nil {
		t.Fatalf("unprepared: %+v", first)
	}
	if sha, graph, err := store.Read(ctx, a); err != nil || sha != a || graph == nil || len(graph.Nodes) == 0 {
		t.Fatalf("graph A: sha=%s graph=%+v err=%v", sha, graph, err)
	}
	profile, err := store.SemanticProfile()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := observation.catalog.View(ctx, profile.Contract, ""); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unexpected base: %v", err)
	}
	if _, err := store.Prepare(ctx, ""); err != nil {
		t.Fatal(err)
	}
	retry := observation.Step(ctx, now)
	if retry.BaseErr != nil || retry.Base.Graph.Err != nil || retry.Base.Graph.Updated || retry.Base.Semantic.Err != nil ||
		retry.Base.Semantic.Updated || len(retry.Group.Publications) != 1 || len(retry.Group.Errors) != 0 || retry.Group.Maintenance != nil {
		t.Fatalf("retry after prepare: %+v", retry)
	}
	if stop := observation.Stop(ctx, now); stop.CloseErr != nil || len(stop.Group.Errors) != 0 {
		t.Fatalf("stop prepared: %+v", stop)
	}
	write("a.md", "first line\nnew second\n")
	b := commit("B")
	git("branch", "-f", "base", b)
	write("a.md", "first line\nworking edit\n")
	observation, err = OpenObservation(ctx, store, filepath.Join(root, "missing-cbm"), "", []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	next := observation.Step(ctx, now.Add(time.Second))
	if next.BaseErr != nil || next.Base.Target != b || next.Base.Graph.Err == nil || next.Base.Graph.Updated ||
		next.Base.Semantic.Err != nil || !next.Base.Semantic.Updated || next.Base.Semantic.Build.Version != b ||
		len(next.Group.Errors) != 0 || len(next.Group.Publications) != 1 || next.Group.Maintenance == nil {
		t.Fatalf("advance: %+v", next)
	}
	name := next.Group.Publications[0].Address.String()
	walkSemantic(t, ctx, observation.catalog, *profile, "", "a.md", []string{"first line", "new second"})
	walkSemantic(t, ctx, observation.catalog, *profile, name, "a.md", []string{"first line", "working edit"})
	idle := observation.Step(ctx, now.Add(2*time.Second))
	if idle.BaseErr != nil || idle.Base.Graph.Err == nil || idle.Base.Semantic.Err != nil ||
		idle.Base.Semantic.Updated || len(idle.Group.Publications) != 0 || idle.Group.Maintenance != nil || len(idle.Group.Errors) != 0 {
		t.Fatalf("idle: %+v", idle)
	}
	stoppedAt := now.Add(3 * time.Second)
	stop := observation.Stop(ctx, stoppedAt)
	if stop.CloseErr != nil || len(stop.Group.Errors) != 0 || stop.Group.Remaining != 0 {
		t.Fatalf("stop: %+v", stop)
	}
	db, err = catalog.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	views, err := db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 2 || views[1].Name != name || len(views[1].Owners) != 0 || views[1].CacheAt == nil || !views[1].CacheAt.Equal(stoppedAt) {
		t.Fatalf("stopped views=%+v err=%v", views, err)
	}
	walkSemantic(t, ctx, db, *profile, name, "a.md", []string{"first line", "working edit"})
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	missingStore := store
	missingStore.storage = []byte(fmt.Sprintf(`{"directory":%q}`, filepath.Join(root, "missing")))
	unavailable, err := OpenObservation(ctx, missingStore, cbm, "", []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	limited := unavailable.Step(ctx, now)
	if limited.BaseErr != nil || limited.Base.Semantic.Err == nil || !strings.Contains(limited.Base.Semantic.Err.Error(), "open storage") || len(limited.Group.Publications) != 0 {
		t.Fatalf("missing storage: %+v", limited)
	}
	unavailable.Stop(ctx, now)
	noProfile := store
	noProfile.semantic = nil
	graphOnly, err := OpenObservation(ctx, noProfile, cbm, "", []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	limited = graphOnly.Step(ctx, now)
	if limited.BaseErr != nil || limited.Base.Semantic.Err == nil || !strings.Contains(limited.Base.Semantic.Err.Error(), "profile") ||
		len(limited.Group.Publications) != 0 || limited.Group.Maintenance == nil || len(limited.Group.Errors) != 0 {
		t.Fatalf("missing profile: %+v", limited)
	}
	graphOnly.Stop(ctx, now)
	noRef := store
	noRef.baseRef = nil
	unconfigured, err := OpenObservation(ctx, noRef, cbm, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	noBase := unconfigured.Step(ctx, now)
	if noBase.BaseErr == nil || !strings.Contains(noBase.BaseErr.Error(), "base_ref") || noBase.Base.Target != "" || noBase.Group.Remaining != 0 {
		t.Fatalf("missing base_ref: %+v", noBase)
	}
	unconfigured.Stop(ctx, now)
	other := t.TempDir()
	if _, err := OpenObservation(ctx, store, cbm, "", []string{other}); err == nil {
		t.Fatal("accepted a non-worktree root")
	}
}
