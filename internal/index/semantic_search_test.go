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
	"github.com/YegorMy/helios/internal/source"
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

func TestSearchRevision(t *testing.T) {
	root, repo, write, commit := captureFixture(t)
	write("a.md", "old unrelated")
	write("z.md", "base unrelated")
	a := commit("A")
	ctx := context.Background()
	db, err := catalog.Create(ctx, filepath.Join(root, "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, profile, _, embed := semanticFixture(t, repo)
	local, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		t.Fatal(err)
	}
	query, err := local.Query(ctx, "quasar")
	if err != nil {
		t.Fatal(err)
	}
	worktree, _, err := source.ResolveWorktreeSource(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	addressA, shaA, err := source.ResolveCommitSource(ctx, repo, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.SearchSemanticRevision(ctx, db, profile.Contract, addressA, shaA, query, 1); err == nil {
		t.Fatal("search without index succeeded")
	}
	if _, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed); err != nil {
		t.Fatal(err)
	}
	write("a.md", "quasar quasar quasar quasar quasar")
	write("z.md", "quasar distant")
	b := commit("B")
	commitAddress, _, err := store.UpdateSemanticCommit(ctx, db, b, "commit-owner", "", profile, embed)
	if err != nil {
		t.Fatal(err)
	}
	refAddress, _, err := store.UpdateSemanticRef(ctx, db, worktree.Ref, "ref-owner", "", profile, embed)
	if err != nil {
		t.Fatal(err)
	}
	resolvedCommit, shaB, err := source.ResolveCommitSource(ctx, repo, b)
	if err != nil || resolvedCommit != commitAddress {
		t.Fatalf("commit address=%+v sha=%s err=%v", resolvedCommit, shaB, err)
	}
	resolvedRef, refB, err := source.ResolveRefSource(ctx, repo, worktree.Ref)
	if err != nil || resolvedRef != refAddress || refB != b {
		t.Fatalf("ref address=%+v sha=%s err=%v", resolvedRef, refB, err)
	}
	if err := os.Remove(filepath.Join(repo, "a.md")); err != nil {
		t.Fatal(err)
	}
	c := commit("C")
	write("a.md", "quasar quasar quasar quasar quasar quasar")
	write("z.md", "worktree unrelated")
	resolvedRef, shaC, err := source.ResolveRefSource(ctx, repo, worktree.Ref)
	if err != nil || resolvedRef != refAddress || shaC != c {
		t.Fatalf("ref address=%+v sha=%s err=%v", resolvedRef, shaC, err)
	}
	check := func(label string, address source.Address, target, wantCoverage, wantVersion, wantPath, wantText string) {
		t.Helper()
		coverage, indexed, matches, err := store.SearchSemanticRevision(ctx, db, profile.Contract, address, target, query, 1)
		if err != nil || coverage != wantCoverage || indexed != wantVersion || len(matches) != 1 ||
			matches[0].Occurrence.Path != wantPath || matches[0].Occurrence.Text != wantText {
			t.Fatalf("%s target=%s coverage=%s indexed=%s matches=%+v err=%v", label, target, coverage, indexed, matches, err)
		}
		t.Logf("%s target=%s indexed=%s coverage=%s match=%s %q score=%f", label, target, indexed, coverage, matches[0].Occurrence.Path, matches[0].Occurrence.Text, matches[0].Score)
	}
	check("pinned B", resolvedCommit, shaB, CoverageExact, b, "a.md", "quasar quasar quasar quasar quasar")
	check("resolved ref B", refAddress, refB, CoverageExact, b, "a.md", "quasar quasar quasar quasar quasar")
	check("ref C before advance", resolvedRef, shaC, CoverageStale, b, "z.md", "quasar distant")
	changedPolicy := store
	changedPolicy.MaxFileBytes--
	if _, _, _, err := changedPolicy.SearchSemanticRevision(ctx, db, profile.Contract, resolvedCommit, shaB, query, 1); err == nil {
		t.Fatal("exact search with changed selection succeeded")
	}
	snapshot := func(address source.Address) (string, []semantic.Match) {
		t.Helper()
		view, err := db.View(ctx, profile.Contract, address.String())
		if err != nil {
			t.Fatal(err)
		}
		matches, err := searchSemanticView(ctx, db, view.FamilyID, address.String(), nil, query, 10)
		if err != nil {
			t.Fatal(err)
		}
		return view.Version, matches
	}
	commitVersion, commitMatches := snapshot(commitAddress)
	refVersion, refMatches := snapshot(refAddress)
	if _, err := store.AdvanceSemanticBase(ctx, db, c, "", profile, embed); err != nil {
		t.Fatal(err)
	}
	for _, saved := range []struct {
		address source.Address
		version string
		matches []semantic.Match
	}{
		{commitAddress, commitVersion, commitMatches},
		{refAddress, refVersion, refMatches},
	} {
		version, matches := snapshot(saved.address)
		if saved.version != b || version != saved.version || !reflect.DeepEqual(matches, saved.matches) {
			t.Fatalf("%s before=%s %+v after=%s %+v", saved.address.String(), saved.version, saved.matches, version, matches)
		}
	}
	check("ref C after advance", resolvedRef, shaC, CoverageExact, c, "z.md", "quasar distant")
	check("pinned B after advance", resolvedCommit, shaB, CoverageExact, b, "a.md", "quasar quasar quasar quasar quasar")
	check("resolved ref B after advance", refAddress, refB, CoverageExact, b, "a.md", "quasar quasar quasar quasar quasar")
	t.Logf("A=%s B=%s C=%s", a, b, c)
}
