package index

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/YegorMy/helios/internal/catalog"
)

func TestUpdateBaseSemantic(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	write("a.md", "first line\nold second")
	a := commit("A")
	run := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	run("branch", "base", a)
	checkout := filepath.Join(root, "checkout")
	run("worktree", "add", "-q", "--detach", checkout, a)
	ctx := context.Background()
	config, err := ConfigPath(ctx, checkout)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`{"base_ref":"refs/heads/base"}`), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, checkout)
	if err != nil {
		t.Fatal(err)
	}
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, profile, inputs, embed := semanticFixture(t, repo)
	first, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed)
	wantA := []string{"# a.md\n# Lines 1-1\n\nfirst line", "# a.md\n# Lines 2-2\n\nold second"}
	if err != nil || first.Version != a || !reflect.DeepEqual(*inputs, wantA) {
		t.Fatalf("initial base=%+v inputs=%q err=%v", first, *inputs, err)
	}
	write("a.md", "first line\nnew second")
	b := commit("B")
	run("branch", "-f", "base", b)
	if err := os.Rename(checkout, checkout+"-unavailable"); err != nil {
		t.Fatal(err)
	}
	*inputs = nil
	options := &BaseSemanticOptions{Catalog: db, Profile: profile, Embed: embed}
	result, err := store.UpdateBase(ctx, options)
	wantB := []string{"# a.md\n# Lines 2-2\n\nnew second"}
	if err != nil || result.Target != b ||
		result.Semantic.Err != nil || !result.Semantic.Updated || result.Semantic.Build.Version != b ||
		result.Semantic.Build.Found != 1 || result.Semantic.Build.New != 1 ||
		!reflect.DeepEqual(*inputs, wantB) {
		t.Fatalf("first pass=%+v inputs=%q err=%v", result, *inputs, err)
	}
	view, err := db.View(ctx, profile.Contract, "")
	if err != nil || view.Version != b {
		t.Fatalf("base view=%+v err=%v", view, err)
	}
	walkSemantic(t, ctx, db, profile, "", "a.md", []string{"first line", "new second"})
	*inputs = nil
	next, err := store.UpdateBase(ctx, options)
	if err != nil || next.Target != b ||
		next.Semantic.Err != nil || next.Semantic.Updated || next.Semantic.Build != (SemanticBuild{}) || len(*inputs) != 0 {
		t.Fatalf("second pass=%+v inputs=%q err=%v", next, *inputs, err)
	}
	viewAfter, err := db.View(ctx, profile.Contract, "")
	if err != nil || !reflect.DeepEqual(viewAfter, view) {
		t.Fatalf("base after second pass=%+v err=%v", viewAfter, err)
	}
	t.Logf("initial inputs=%q first pass inputs=%q second pass inputs=%q", wantA, wantB, *inputs)
}
