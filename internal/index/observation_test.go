package index

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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
	settings := fmt.Sprintf(`{"base_ref":"refs/heads/base","semantic":{"embedder":{"provider":"local","dimensions":16},"text_chunk_lines":1,"max_tokens":1},"storage":{"directory":%q},"lsp":{"timeout_ms":"invalid"}}`, filepath.Join(root, "data"))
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
	planned := 0
	store.Planned = func(tokens int) { planned += tokens }
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	observation, err := OpenObservation(ctx, store, "", []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Prepare(ctx, ""); err == nil || !strings.Contains(err.Error(), "exceed limit") {
		t.Fatalf("manual prepare over the limit: %v", err)
	}
	first := observation.Step(ctx, now)
	if first.BaseErr != nil || first.Base.Target != a || first.Base.Semantic.Err != nil ||
		!first.Base.Semantic.Updated || first.Base.Semantic.Build.Version != a || planned <= 1 ||
		len(first.Group.Publications) != 1 || !reflect.DeepEqual(first.Group.Checked, []string{first.Group.Publications[0].Address.Root}) ||
		len(first.Group.Errors) != 0 || first.Group.Maintenance == nil {
		t.Fatalf("first: %+v planned=%d", first, planned)
	}
	profile, err := store.SemanticProfile()
	if err != nil {
		t.Fatal(err)
	}
	if stop := observation.Stop(ctx, now); stop.CloseErr != nil || len(stop.Group.Errors) != 0 {
		t.Fatalf("stop first: %+v", stop)
	}
	write("a.md", "first line\nnew second\n")
	b := commit("B")
	git("branch", "-f", "base", b)
	write("a.md", "first line\nworking edit\n")
	observation, err = OpenObservation(ctx, store, "", []string{repo})
	if err != nil {
		t.Fatal(err)
	}
	next := observation.Step(ctx, now.Add(time.Second))
	if next.BaseErr != nil || next.Base.Target != b ||
		next.Base.Semantic.Err != nil || !next.Base.Semantic.Updated || next.Base.Semantic.Build.Version != b ||
		len(next.Group.Errors) != 0 || len(next.Group.Publications) != 1 || next.Group.Maintenance == nil {
		t.Fatalf("advance: %+v", next)
	}
	name := next.Group.Publications[0].Address.String()
	walkSemantic(t, ctx, observation.catalog, *profile, "", "a.md", []string{"first line", "new second"})
	walkSemantic(t, ctx, observation.catalog, *profile, name, "a.md", []string{"first line", "working edit"})
	idle := observation.Step(ctx, now.Add(2*time.Second))
	if idle.BaseErr != nil || idle.Base.Semantic.Err != nil ||
		idle.Base.Semantic.Updated || len(idle.Group.Publications) != 0 || idle.Group.Maintenance != nil || len(idle.Group.Errors) != 0 {
		t.Fatalf("idle: %+v", idle)
	}
	stoppedAt := now.Add(3 * time.Second)
	stop := observation.Stop(ctx, stoppedAt)
	if stop.CloseErr != nil || len(stop.Group.Errors) != 0 || stop.Group.Remaining != 0 {
		t.Fatalf("stop: %+v", stop)
	}
	db, err := catalog.Open(ctx, path)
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

	noStorage, noProfile, badProfile := store, store, store
	noStorage.storage = nil
	noProfile.semantic = nil
	badProfile.semantic = []byte(`{"embedder":{"provider":"local","dimensions":0}}`)
	for want, broken := range map[string]Store{"storage is required": noStorage, "semantic profile is required": noProfile, "semantic profile:": badProfile} {
		if _, err := OpenObservation(ctx, broken, "", []string{repo}); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", want, err)
		}
	}
	noRef := store
	noRef.baseRef = nil
	unconfigured, err := OpenObservation(ctx, noRef, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	noBase := unconfigured.Step(ctx, now)
	if noBase.BaseErr == nil || !strings.Contains(noBase.BaseErr.Error(), "base_ref") || noBase.Base.Target != "" || noBase.Group.Remaining != 0 {
		t.Fatalf("missing base_ref: %+v", noBase)
	}
	unconfigured.Stop(ctx, now)
	other := t.TempDir()
	if _, err := OpenObservation(ctx, store, "", []string{other}); err == nil {
		t.Fatal("accepted a non-worktree root")
	}
}
