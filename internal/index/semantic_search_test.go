package index

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
)

func TestSearchWorktree(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "quasar distant")
	write("z.md", "old unrelated")
	head := commit("base")

	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, profile, inputs, embed := semanticFixture(t, repo)
	base, err := store.BuildSemanticBase(ctx, db, head, "", profile, embed)
	if err != nil {
		t.Fatal(err)
	}
	local, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		t.Fatal(err)
	}
	query, err := local.Query(ctx, "quasar")
	if err != nil {
		t.Fatal(err)
	}
	baseInputs := append([]string(nil), (*inputs)...)
	baseState, matches, err := store.SearchSemanticWorktree(ctx, db, profile.Contract, query, 1)
	if err != nil || baseState.Coverage != CoverageBaseOnly || baseState.IndexedVersion != head ||
		baseState.CurrentVersion != head || baseState.IndexedDigest != base.ContentDigest ||
		baseState.CurrentDigest != base.ContentDigest || len(matches) != 1 ||
		matches[0].Occurrence.Path != "a.md" || matches[0].Occurrence.Text != "quasar distant" ||
		!reflect.DeepEqual(*inputs, baseInputs) {
		t.Fatalf("base_only state=%+v matches=%+v inputs=%q err=%v", baseState, matches, *inputs, err)
	}
	t.Logf("base_only: %s %q score=%f", matches[0].Occurrence.Path, matches[0].Occurrence.Text, matches[0].Score)

	write("a.md", "quasar quasar distant")
	write("z.md", "quasar quasar quasar quasar quasar")
	*inputs = nil
	address, updated, err := store.UpdateSemanticWorktree(ctx, db, "owner", "", profile, embed)
	if err != nil {
		t.Fatal(err)
	}
	publishedInputs := append([]string(nil), (*inputs)...)
	before, err := db.View(ctx, profile.Contract, address.String())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before.WorktreePaths, []string{"a.md", "z.md"}) {
		t.Fatalf("published paths=%q", before.WorktreePaths)
	}
	maintenance, err := db.Maintenance(ctx, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	exact, matches, err := store.SearchSemanticWorktree(ctx, db, profile.Contract, query, 1)
	if err != nil || exact.Address != address || exact.Coverage != CoverageExact ||
		exact.IndexedVersion != head || exact.CurrentVersion != head ||
		exact.IndexedDigest != updated.ContentDigest || exact.CurrentDigest != updated.ContentDigest ||
		len(matches) != 1 || matches[0].Occurrence.Path != "z.md" ||
		matches[0].Occurrence.Text != "quasar quasar quasar quasar quasar" ||
		!reflect.DeepEqual(*inputs, publishedInputs) {
		t.Fatalf("exact state=%+v matches=%+v inputs=%q err=%v", exact, matches, *inputs, err)
	}
	t.Logf("exact: %s %q score=%f", matches[0].Occurrence.Path, matches[0].Occurrence.Text, matches[0].Score)

	if err := os.Remove(filepath.Join(repo, "z.md")); err != nil {
		t.Fatal(err)
	}
	stale, matches, err := store.SearchSemanticWorktree(ctx, db, profile.Contract, query, 1)
	if err != nil || stale.Address != address || stale.Coverage != CoverageStale ||
		stale.IndexedVersion != head || stale.CurrentVersion != head ||
		stale.IndexedDigest != updated.ContentDigest || stale.CurrentDigest == stale.IndexedDigest ||
		len(matches) != 1 || matches[0].Occurrence.Path != "a.md" ||
		matches[0].Occurrence.Text != "quasar quasar distant" ||
		!reflect.DeepEqual(*inputs, publishedInputs) {
		t.Fatalf("stale state=%+v matches=%+v inputs=%q err=%v", stale, matches, *inputs, err)
	}
	t.Logf("stale: %s %q score=%f", matches[0].Occurrence.Path, matches[0].Occurrence.Text, matches[0].Score)

	after, err := db.View(ctx, profile.Contract, address.String())
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("view after search=%+v before=%+v err=%v", after, before, err)
	}
	afterMaintenance, err := db.Maintenance(ctx, time.Time{})
	if err != nil || !reflect.DeepEqual(afterMaintenance, maintenance) {
		t.Fatalf("maintenance after=%+v before=%+v err=%v", afterMaintenance, maintenance, err)
	}
	var stored []string
	err = db.Walk(ctx, before.FamilyID, address.String(), func(o semantic.Occurrence, _ []float32) error {
		stored = append(stored, o.Path+": "+o.Text)
		return nil
	})
	want := []string{"a.md: quasar quasar distant", "z.md: quasar quasar quasar quasar quasar"}
	if err != nil || !reflect.DeepEqual(stored, want) {
		t.Fatalf("stored=%q want=%q err=%v", stored, want, err)
	}
	t.Logf("catalog after deletion: %q", stored)
}
