package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

func semanticFixture(t *testing.T, repo string) (Store, semantic.Profile, *[]string, EmbedFunc) {
	t.Helper()
	selection, err := source.Select(".", nil, source.DefaultMaxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	store := Store{
		Repo: repo, Selection: selection,
		semantic: json.RawMessage(`{"embedder":{"provider":"local","dimensions":16},"text_chunk_lines":1}`),
	}
	profile, err := store.SemanticProfile()
	if err != nil || profile == nil {
		t.Fatalf("profile=%+v err=%v", profile, err)
	}
	local, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		t.Fatal(err)
	}
	var inputs []string
	embed := func(ctx context.Context, batch []string) ([][]float32, error) {
		inputs = append(inputs, batch...)
		return local.Embed(ctx, batch)
	}
	return store, *profile, &inputs, embed
}

func TestSemanticBaseCommitSequence(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "first line\nold second")
	write("b.yaml", "stable")
	a := commit("A")
	write("a.md", "first line\nnew second")
	b := commit("B")

	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, profile, recorded, embed := semanticFixture(t, repo)
	if _, err := store.AdvanceSemanticBase(ctx, db, a, "", profile, embed); err == nil || len(*recorded) != 0 {
		t.Fatalf("advance without base: inputs=%q err=%v", *recorded, err)
	}
	first, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed)
	wantA := []string{
		"# a.md\n# Lines 1-1\n\nfirst line",
		"# a.md\n# Lines 2-2\n\nold second",
		"# b.yaml\n# Lines 1-1\n\nstable",
	}
	if err != nil || first.Version != a || first.Found != 0 || first.New != 3 || !reflect.DeepEqual(*recorded, wantA) {
		t.Fatalf("A=%+v inputs=%q err=%v", first, *recorded, err)
	}
	*recorded = nil
	different := store
	different.MaxFileBytes--
	if _, err := different.AdvanceSemanticBase(ctx, db, b, "", profile, embed); err == nil || len(*recorded) != 0 {
		t.Fatalf("advance with changed selection: inputs=%q err=%v", *recorded, err)
	}
	second, err := store.AdvanceSemanticBase(ctx, db, b, "", profile, embed)
	wantB := []string{"# a.md\n# Lines 2-2\n\nnew second"}
	if err != nil || second.Version != b || second.Found != 1 || second.New != 1 || second.EstimatedTokens != 8 || !reflect.DeepEqual(*recorded, wantB) {
		t.Fatalf("B=%+v inputs=%q err=%v", second, *recorded, err)
	}
	view, err := db.View(ctx, profile.Contract, "")
	if err != nil || view.Version != b {
		t.Fatalf("view=%+v err=%v", view, err)
	}
	type occurrence struct {
		path       string
		start, end int
		text       string
	}
	var got []occurrence
	err = db.Walk(ctx, view.FamilyID, "", func(o semantic.Occurrence, vector []float32) error {
		if len(vector) != 16 {
			t.Errorf("vector for %s:%d has %d dimensions", o.Path, o.StartLine, len(vector))
		}
		got = append(got, occurrence{o.Path, o.StartLine, o.EndLine, o.Text})
		return nil
	})
	want := []occurrence{{"a.md", 1, 1, "first line"}, {"a.md", 2, 2, "new second"}, {"b.yaml", 1, 1, "stable"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("walk=%+v err=%v", got, err)
	}
	*recorded = nil
	unchanged, err := store.AdvanceSemanticBase(ctx, db, b, "", profile, embed)
	if err != nil || unchanged.Version != b || unchanged.Found != 0 || unchanged.New != 0 || unchanged.EstimatedTokens != 0 || len(*recorded) != 0 {
		t.Fatalf("unchanged=%+v inputs=%q err=%v", unchanged, *recorded, err)
	}
}

func TestSemanticWorktreeCommitSequence(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "first line\nold second")
	a := commit("A")
	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, profile, inputs, embed := semanticFixture(t, repo)
	base, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed)
	wantA := []string{"# a.md\n# Lines 1-1\n\nfirst line", "# a.md\n# Lines 2-2\n\nold second"}
	if err != nil || base.Version != a || base.Found != 0 || base.New != 2 || !reflect.DeepEqual(*inputs, wantA) {
		t.Fatalf("base A=%+v inputs=%q err=%v", base, *inputs, err)
	}
	*inputs = nil
	write("a.md", "first line\nnew second")
	address, work, err := store.UpdateSemanticWorktree(ctx, db, "owner-1", "", profile, embed)
	wantInput := []string{"# a.md\n# Lines 2-2\n\nnew second"}
	if err != nil || work.Version != a || work.ContentDigest == base.ContentDigest || work.Found != 1 || work.New != 1 || !reflect.DeepEqual(*inputs, wantInput) {
		t.Fatalf("worktree=%+v inputs=%q err=%v", work, *inputs, err)
	}
	old := []string{"first line", "old second"}
	updated := []string{"first line", "new second"}
	walkSemantic(t, ctx, db, profile, "", "a.md", old)
	walkSemantic(t, ctx, db, profile, address.String(), "a.md", updated)
	view, err := db.View(ctx, profile.Contract, address.String())
	if err != nil || view.Version != a || view.ContentDigest != work.ContentDigest || !reflect.DeepEqual(view.WorktreePaths, []string{"a.md"}) {
		t.Fatalf("dirty view=%+v err=%v", view, err)
	}

	b := commit("B")
	*inputs = nil
	nextAddress, clean, err := store.UpdateSemanticWorktree(ctx, db, "owner-2", "", profile, embed)
	if err != nil || nextAddress != address || clean.Version != b || clean.ContentDigest != work.ContentDigest || clean.Found != 0 || clean.New != 0 || len(*inputs) != 0 {
		t.Fatalf("clean address=%+v build=%+v inputs=%q err=%v", nextAddress, clean, *inputs, err)
	}
	view, err = db.View(ctx, profile.Contract, address.String())
	if err != nil || view.Version != b || view.ContentDigest != clean.ContentDigest || len(view.WorktreePaths) != 0 {
		t.Fatalf("clean view=%+v err=%v", view, err)
	}
	maintained, err := db.Maintenance(ctx, time.Time{})
	if err != nil || len(maintained) != 2 || maintained[1].Name != address.String() || !reflect.DeepEqual(maintained[1].Owners, []string{"owner-1", "owner-2"}) || maintained[1].CacheAt != nil {
		t.Fatalf("maintenance=%+v err=%v", maintained, err)
	}
	walkSemantic(t, ctx, db, profile, address.String(), "a.md", updated)
	walkSemantic(t, ctx, db, profile, "", "a.md", old)

	*inputs = nil
	advanced, err := store.AdvanceSemanticBase(ctx, db, b, "", profile, embed)
	if err != nil || advanced.Version != b || advanced.ContentDigest != clean.ContentDigest || advanced.Found != 2 || advanced.New != 0 || len(*inputs) != 0 {
		t.Fatalf("base B=%+v inputs=%q err=%v", advanced, *inputs, err)
	}
	view, err = db.View(ctx, profile.Contract, "")
	if err != nil || view.Version != b || view.ContentDigest != clean.ContentDigest {
		t.Fatalf("base view=%+v err=%v", view, err)
	}
	walkSemantic(t, ctx, db, profile, "", "a.md", updated)
	walkSemantic(t, ctx, db, profile, address.String(), "a.md", updated)
}

func TestSemanticWorktreeEditDuringEmbedding(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "first line\nold second")
	a := commit("A")
	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, profile, inputs, embed := semanticFixture(t, repo)
	if _, err := store.ReadSemanticWorktreeState(ctx, db, profile.Contract); err == nil {
		t.Fatal("state without base succeeded")
	}
	base, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed)
	wantBase := []string{"# a.md\n# Lines 1-1\n\nfirst line", "# a.md\n# Lines 2-2\n\nold second"}
	if err != nil || base.Version != a || !reflect.DeepEqual(*inputs, wantBase) {
		t.Fatalf("base=%+v inputs=%q err=%v", base, *inputs, err)
	}
	*inputs = nil
	write("a.md", "new first\nold second")
	state, err := store.ReadSemanticWorktreeState(ctx, db, profile.Contract)
	if err != nil || state.Coverage != "base_only" || state.IndexedVersion != a || state.CurrentVersion != a ||
		state.IndexedDigest != base.ContentDigest || state.CurrentDigest == base.ContentDigest || len(*inputs) != 0 {
		t.Fatalf("base-only state=%+v inputs=%q err=%v", state, *inputs, err)
	}
	duringEmbed := func(ctx context.Context, batch []string) ([][]float32, error) {
		write("a.md", "new first\nnew second")
		return embed(ctx, batch)
	}
	address, first, err := store.UpdateSemanticWorktree(ctx, db, "owner", "", profile, duringEmbed)
	firstInput := []string{"# a.md\n# Lines 1-1\n\nnew first"}
	if err != nil || address != state.Address || first.Version != a || first.ContentDigest != state.CurrentDigest ||
		first.Found != 1 || first.New != 1 || !reflect.DeepEqual(*inputs, firstInput) {
		t.Fatalf("first=%+v address=%+v inputs=%q err=%v", first, address, *inputs, err)
	}
	stale, err := store.ReadSemanticWorktreeState(ctx, db, profile.Contract)
	if err != nil || stale.Address != address || stale.Coverage != "stale" || stale.IndexedVersion != a || stale.CurrentVersion != a ||
		stale.IndexedDigest != first.ContentDigest || stale.CurrentDigest == stale.IndexedDigest || len(*inputs) != len(firstInput) {
		t.Fatalf("stale=%+v inputs=%q err=%v", stale, *inputs, err)
	}
	walkSemantic(t, ctx, db, profile, address.String(), "a.md", []string{"new first", "old second"})
	*inputs = nil
	nextAddress, next, err := store.UpdateSemanticWorktree(ctx, db, "owner", "", profile, embed)
	secondInput := []string{"# a.md\n# Lines 2-2\n\nnew second"}
	if err != nil || nextAddress != address || next.Version != a || next.ContentDigest != stale.CurrentDigest ||
		next.Found != 1 || next.New != 1 || !reflect.DeepEqual(*inputs, secondInput) {
		t.Fatalf("next=%+v address=%+v inputs=%q err=%v", next, nextAddress, *inputs, err)
	}
	exact, err := store.ReadSemanticWorktreeState(ctx, db, profile.Contract)
	if err != nil || exact.Address != address || exact.Coverage != "exact" || exact.IndexedVersion != a ||
		exact.CurrentVersion != a || exact.IndexedDigest != stale.CurrentDigest || exact.CurrentDigest != stale.CurrentDigest {
		t.Fatalf("exact=%+v inputs=%q err=%v", exact, *inputs, err)
	}
	walkSemantic(t, ctx, db, profile, address.String(), "a.md", []string{"new first", "new second"})
	b := commit("B")
	versionStale, err := store.ReadSemanticWorktreeState(ctx, db, profile.Contract)
	if err != nil || versionStale.Address != address || versionStale.Coverage != "stale" ||
		versionStale.IndexedVersion != a || versionStale.CurrentVersion != b || versionStale.IndexedDigest != versionStale.CurrentDigest {
		t.Fatalf("version stale=%+v err=%v", versionStale, err)
	}
	t.Logf("A=%s B=%s base=%s first=%s current=%s", a, b, base.ContentDigest, first.ContentDigest, stale.CurrentDigest)
}

func TestSemanticWorktreeSwitchDuringEmbedding(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "text A")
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
	baseInputs := append([]string(nil), (*inputs)...)
	address, _, err := source.ResolveWorktreeSource(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	*inputs = nil
	write("a.md", "text B")
	duringEmbed := func(ctx context.Context, batch []string) ([][]float32, error) {
		out, err := exec.Command("git", "-C", repo, "switch", "-c", "new-branch").CombinedOutput()
		if err != nil {
			t.Fatalf("git switch: %s: %v", out, err)
		}
		return embed(ctx, batch)
	}
	_, _, updateErr := store.UpdateSemanticWorktree(ctx, db, WatchOwner, "", profile, duringEmbed)
	wantInput := []string{"# a.md\n# Lines 1-1\n\ntext B"}
	if updateErr == nil || !strings.Contains(updateErr.Error(), address.String()) ||
		!strings.Contains(updateErr.Error(), string(source.SourceContextChanged)) || !reflect.DeepEqual(*inputs, wantInput) {
		t.Fatalf("address=%s inputs=%q err=%v", address, *inputs, updateErr)
	}
	if _, err := db.View(ctx, profile.Contract, address.String()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("old view: %v", err)
	}
	views, err := db.Maintenance(ctx, time.Time{})
	if err != nil || len(views) != 1 || views[0].Name != "" {
		t.Fatalf("maintenance=%+v err=%v", views, err)
	}
	walkSemantic(t, ctx, db, profile, "", "a.md", []string{"text A"})
	t.Logf("A=%s address=%s base inputs=%q update inputs=%q error=%v", a, address, baseInputs, *inputs, updateErr)
}

func walkSemantic(t *testing.T, ctx context.Context, db *catalog.Catalog, profile semantic.Profile, name, path string, want []string) {
	t.Helper()
	var got []string
	err := db.Walk(ctx, profile.Contract.ID(), name, func(o semantic.Occurrence, vector []float32) error {
		if o.Path != path || o.StartLine != len(got)+1 || o.EndLine != o.StartLine || len(vector) != 16 {
			t.Errorf("occurrence=%+v vector dimensions=%d", o, len(vector))
		}
		got = append(got, o.Text)
		return nil
	})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("walk %q=%q want=%q err=%v", name, got, want, err)
	}
}

func TestSemanticCommitRefSequence(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "text A")
	a := commit("A")
	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, profile, inputs, embed := semanticFixture(t, repo)
	worktree, _, err := source.ResolveWorktreeSource(ctx, repo)
	if err != nil || worktree.Ref == "" {
		t.Fatalf("worktree=%+v err=%v", worktree, err)
	}
	if _, _, err := store.UpdateSemanticCommit(ctx, db, a, "owner", "", profile, embed); err == nil || len(*inputs) != 0 {
		t.Fatalf("missing base: inputs=%q err=%v", *inputs, err)
	}
	base, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed)
	if err != nil || base.Version != a || base.New != 1 || !reflect.DeepEqual(*inputs, []string{"# a.md\n# Lines 1-1\n\ntext A"}) {
		t.Fatalf("base=%+v inputs=%q err=%v", base, *inputs, err)
	}
	write("a.md", "text B")
	b := commit("B")
	*inputs = nil
	different := store
	different.MaxFileBytes--
	if _, _, err := different.UpdateSemanticCommit(ctx, db, b, "owner", "", profile, embed); err == nil || len(*inputs) != 0 {
		t.Fatalf("changed selection: inputs=%q err=%v", *inputs, err)
	}
	commitAddress, commitBuild, err := store.UpdateSemanticCommit(ctx, db, b, "commit-owner", "", profile, embed)
	if err != nil || commitAddress.Kind != source.CommitAddress || commitAddress.Commit != b || commitBuild.Version != b || commitBuild.Found != 0 || commitBuild.New != 1 || !reflect.DeepEqual(*inputs, []string{"# a.md\n# Lines 1-1\n\ntext B"}) {
		t.Fatalf("commit=%+v build=%+v inputs=%q err=%v", commitAddress, commitBuild, *inputs, err)
	}
	*inputs = nil
	refAddress, refBuild, err := store.UpdateSemanticRef(ctx, db, worktree.Ref, "ref-owner", "", profile, embed)
	if err != nil || refAddress.Kind != source.RefAddress || refAddress.Ref != worktree.Ref || refAddress == commitAddress || refBuild.Version != b || refBuild.Found != 1 || refBuild.New != 0 || len(*inputs) != 0 {
		t.Fatalf("ref=%+v build=%+v inputs=%q err=%v", refAddress, refBuild, *inputs, err)
	}
	write("a.md", "text C")
	c := commit("C")
	write("a.md", "uncommitted text")
	*inputs = nil
	nextAddress, next, err := store.UpdateSemanticRef(ctx, db, worktree.Ref, "ref-owner-2", "", profile, embed)
	if err != nil || nextAddress != refAddress || next.Version != c || next.Found != 0 || next.New != 1 || !reflect.DeepEqual(*inputs, []string{"# a.md\n# Lines 1-1\n\ntext C"}) {
		t.Fatalf("next=%+v build=%+v inputs=%q err=%v", nextAddress, next, *inputs, err)
	}
	for name, version := range map[string]string{"": a, commitAddress.String(): b, refAddress.String(): c} {
		view, err := db.View(ctx, profile.Contract, name)
		if err != nil || view.Version != version || len(view.WorktreePaths) != 0 {
			t.Fatalf("view %q=%+v err=%v", name, view, err)
		}
	}
	walkSemantic(t, ctx, db, profile, "", "a.md", []string{"text A"})
	walkSemantic(t, ctx, db, profile, commitAddress.String(), "a.md", []string{"text B"})
	walkSemantic(t, ctx, db, profile, refAddress.String(), "a.md", []string{"text C"})
	maintained, err := db.Maintenance(ctx, time.Time{})
	if err != nil || len(maintained) != 3 {
		t.Fatalf("maintenance=%+v err=%v", maintained, err)
	}
	for _, view := range maintained {
		if view.Name == refAddress.String() && !reflect.DeepEqual(view.Owners, []string{"ref-owner", "ref-owner-2"}) {
			t.Fatalf("ref owners=%q", view.Owners)
		}
	}
	t.Logf("A=%s B=%s C=%s commit=%s ref=%s", a, b, c, commitAddress.String(), refAddress.String())
}
