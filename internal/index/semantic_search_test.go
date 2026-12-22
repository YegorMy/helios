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
	store, profile, _, embed := semanticFixture(t, repo)
	base, err := store.BuildSemanticBase(ctx, db, head, "", profile, embed)
	if err != nil {
		t.Fatal(err)
	}
	local, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		t.Fatal(err)
	}
	request := SemanticSearchRequest{Query: func(ctx context.Context) ([]float32, error) {
		return local.Query(ctx, "quasar")
	}, Limit: 1}
	tree, err := source.ScanWorktree(ctx, repo, store.Selection)
	if err != nil {
		t.Fatal(err)
	}
	baseState, basePaths, matches, err := store.SearchSemanticWorktree(ctx, db, profile.Contract, tree, request)
	if err != nil || baseState.Coverage != CoverageExact || len(basePaths) != 0 || baseState.IndexedVersion != head ||
		baseState.CurrentVersion != head || baseState.IndexedDigest != base.ContentDigest ||
		baseState.CurrentDigest != base.ContentDigest || len(matches) != 1 ||
		matches[0].Occurrence.Path != "a.md" || matches[0].Occurrence.Text != "quasar distant" {
		t.Fatalf("unchanged base state=%+v paths=%q matches=%+v err=%v", baseState, basePaths, matches, err)
	}
	t.Logf("unchanged base: %s %q score=%f", matches[0].Occurrence.Path, matches[0].Occurrence.Text, matches[0].Score)

	write("a.md", "quasar quasar distant")
	write("z.md", "quasar quasar quasar quasar quasar")
	tree, err = source.ScanWorktree(ctx, repo, store.Selection)
	if err != nil {
		t.Fatal(err)
	}
	changed, changedPaths, changedMatches, err := store.SearchSemanticWorktree(ctx, db, profile.Contract, tree, request)
	if err != nil || changed.Coverage != CoverageBaseOnly || !reflect.DeepEqual(changedPaths, []string{"a.md", "z.md"}) {
		t.Fatalf("changed state=%+v paths=%q matches=%+v err=%v", changed, changedPaths, changedMatches, err)
	}
	for _, match := range changedMatches {
		if match.Occurrence.Path == "a.md" || match.Occurrence.Path == "z.md" {
			t.Fatalf("changed file searched: %+v", match)
		}
	}
	address, updated, err := store.UpdateSemanticWorktree(ctx, db, "owner", "", profile, embed)
	if err != nil {
		t.Fatal(err)
	}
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
	tree, err = source.ScanWorktree(ctx, repo, store.Selection)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tree.Paths, []string{"a.md", "z.md"}) {
		t.Fatalf("selected paths=%q", tree.Paths)
	}
	capture, err := store.captureWorktree(ctx, db, profile.Contract, tree, func(string, []byte) error { return nil })
	if err != nil || len(capture.Delta.Changes) != 0 {
		t.Fatalf("exact changes=%v err=%v", capture.Delta.Changes, err)
	}
	exact, exactPaths, matches, err := store.SearchSemanticWorktree(ctx, db, profile.Contract, tree, request)
	if err != nil || exact.Address != address || exact.Coverage != CoverageExact ||
		exact.IndexedVersion != head || exact.CurrentVersion != head ||
		exact.IndexedDigest != updated.ContentDigest || exact.CurrentDigest != updated.ContentDigest ||
		len(exactPaths) != 0 ||
		len(matches) != 1 || matches[0].Occurrence.Path != "z.md" ||
		matches[0].Occurrence.Text != "quasar quasar quasar quasar quasar" {
		t.Fatalf("exact state=%+v matches=%+v err=%v", exact, matches, err)
	}
	t.Logf("exact: %s %q score=%f", matches[0].Occurrence.Path, matches[0].Occurrence.Text, matches[0].Score)

	request.Shown = source.ShownLines{"z.md": {{Start: 1, End: 1}}}
	filtered, _, matches, err := store.SearchSemanticWorktree(ctx, db, profile.Contract, tree, request)
	if err != nil || filtered != exact || len(matches) != 1 ||
		matches[0].Occurrence.Path != "a.md" || matches[0].Occurrence.StartLine != 1 ||
		matches[0].Occurrence.EndLine != 1 || matches[0].Occurrence.Text != "quasar quasar distant" {
		t.Fatalf("filtered state=%+v matches=%+v err=%v", filtered, matches, err)
	}
	t.Logf("filtered: %s:%d-%d %q score=%f", matches[0].Occurrence.Path, matches[0].Occurrence.StartLine, matches[0].Occurrence.EndLine, matches[0].Occurrence.Text, matches[0].Score)

	request.Shown = nil
	if err := os.Remove(filepath.Join(repo, "z.md")); err != nil {
		t.Fatal(err)
	}
	tree, err = source.ScanWorktree(ctx, repo, store.Selection)
	if err != nil {
		t.Fatal(err)
	}
	deleted, deletedPaths, matches, err := store.SearchSemanticWorktree(ctx, db, profile.Contract, tree, request)
	if err != nil || deleted.Address != address || deleted.Coverage != CoverageExact ||
		deleted.IndexedVersion != head || deleted.CurrentVersion != head ||
		deleted.IndexedDigest != updated.ContentDigest || deleted.CurrentDigest == deleted.IndexedDigest ||
		len(deletedPaths) != 0 ||
		len(matches) != 1 || matches[0].Occurrence.Path != "a.md" ||
		matches[0].Occurrence.Text != "quasar quasar distant" {
		t.Fatalf("deleted state=%+v matches=%+v err=%v", deleted, matches, err)
	}
	t.Logf("deleted: %s %q score=%f", matches[0].Occurrence.Path, matches[0].Occurrence.Text, matches[0].Score)

	write("a.md", "quasar changed")
	tree, err = source.ScanWorktree(ctx, repo, store.Selection)
	if err != nil {
		t.Fatal(err)
	}
	stale, stalePaths, matches, err := store.SearchSemanticWorktree(ctx, db, profile.Contract, tree, request)
	if err != nil || stale.Address != address || stale.Coverage != CoverageStale ||
		!reflect.DeepEqual(stalePaths, []string{"a.md"}) || len(matches) != 0 {
		t.Fatalf("stale state=%+v paths=%q matches=%+v err=%v", stale, stalePaths, matches, err)
	}
	t.Logf("stale: paths=%q matches=%d", stalePaths, len(matches))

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
	profile.Contract.TextChunkLines = 2
	local, err := semantic.NewLocalTerms(profile.Contract.Embedder)
	if err != nil {
		t.Fatal(err)
	}
	queryCalls := 0
	request := SemanticSearchRequest{Query: func(ctx context.Context) ([]float32, error) {
		queryCalls++
		return local.Query(ctx, "quasar")
	}, Limit: 1}
	worktree, _, err := source.ResolveWorktreeSource(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	addressA, shaA, err := source.ResolveCommitSource(ctx, repo, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := store.SearchSemanticRevision(ctx, db, profile.Contract, addressA, shaA, request); err == nil {
		t.Fatal("search without index succeeded")
	}
	if queryCalls != 0 {
		t.Fatalf("search without index called query %d times", queryCalls)
	}
	if _, err := store.BuildSemanticBase(ctx, db, a, "", profile, embed); err != nil {
		t.Fatal(err)
	}
	write("a.md", "quasar quasar quasar quasar quasar\nquasar\nquasar quasar distant\nother")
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
	check := func(label string, address source.Address, target, wantCoverage, wantVersion string, wantPaths []string, wantPath, wantText string) {
		t.Helper()
		coverage, indexed, paths, matches, err := store.SearchSemanticRevision(ctx, db, profile.Contract, address, target, request)
		if err != nil || coverage != wantCoverage || indexed != wantVersion || !reflect.DeepEqual(paths, wantPaths) || len(matches) != 1 ||
			matches[0].Occurrence.Path != wantPath || matches[0].Occurrence.Text != wantText {
			t.Fatalf("%s target=%s coverage=%s indexed=%s paths=%q matches=%+v err=%v", label, target, coverage, indexed, paths, matches, err)
		}
		t.Logf("%s target=%s indexed=%s coverage=%s match=%s:%d-%d %q score=%f", label, target, indexed, coverage, matches[0].Occurrence.Path, matches[0].Occurrence.StartLine, matches[0].Occurrence.EndLine, matches[0].Occurrence.Text, matches[0].Score)
	}
	best := "quasar quasar quasar quasar quasar\nquasar"
	check("pinned B", resolvedCommit, shaB, CoverageExact, b, nil, "a.md", best)
	if queryCalls != 1 {
		t.Fatalf("pinned search called query %d times", queryCalls)
	}
	check("resolved ref B", refAddress, refB, CoverageExact, b, nil, "a.md", best)
	request.Shown = source.ShownLines{"a.md": {{Start: 2, End: 2}}}
	coverage, indexed, _, matches, err := store.SearchSemanticRevision(ctx, db, profile.Contract, resolvedCommit, shaB, request)
	if err != nil || coverage != CoverageExact || indexed != b || len(matches) != 1 ||
		matches[0].Occurrence.Path != "a.md" || matches[0].Occurrence.StartLine != 3 ||
		matches[0].Occurrence.EndLine != 4 || matches[0].Occurrence.Text != "quasar quasar distant\nother" {
		t.Fatalf("filtered B coverage=%s indexed=%s matches=%+v err=%v", coverage, indexed, matches, err)
	}
	t.Logf("filtered B: %s:%d-%d %q score=%f", matches[0].Occurrence.Path, matches[0].Occurrence.StartLine, matches[0].Occurrence.EndLine, matches[0].Occurrence.Text, matches[0].Score)
	request.Shown = nil
	check("ref C before advance", resolvedRef, shaC, CoverageExact, b, nil, "z.md", "quasar distant")
	changedPolicy := store
	changedPolicy.MaxFileBytes--
	beforePolicy := queryCalls
	if _, _, _, _, err := changedPolicy.SearchSemanticRevision(ctx, db, profile.Contract, resolvedCommit, shaB, request); err == nil {
		t.Fatal("exact search with changed selection succeeded")
	}
	if queryCalls != beforePolicy {
		t.Fatalf("search with changed selection called query %d times", queryCalls-beforePolicy)
	}
	if _, err := store.AdvanceSemanticBase(ctx, db, c, "", profile, embed); err != nil {
		t.Fatal(err)
	}
	check("ref C after advance", resolvedRef, shaC, CoverageExact, c, nil, "z.md", "quasar distant")
	check("pinned B after advance", resolvedCommit, shaB, CoverageExact, b, nil, "a.md", best)
	check("resolved ref B after advance", refAddress, refB, CoverageExact, b, nil, "a.md", best)
	if out, err := exec.Command("git", "-C", repo, "commit", "--allow-empty", "-qm", "D").CombinedOutput(); err != nil {
		t.Fatalf("empty commit: %s: %v", out, err)
	}
	dOut, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	shaD := strings.TrimSpace(string(dOut))
	resolvedD, _, err := source.ResolveCommitSource(ctx, repo, shaD)
	if err != nil {
		t.Fatal(err)
	}
	check("empty commit D", resolvedD, shaD, CoverageExact, c, nil, "z.md", "quasar distant")
	e := commit("E")
	resolvedRef, shaE, err := source.ResolveRefSource(ctx, repo, worktree.Ref)
	if err != nil || resolvedRef != refAddress || shaE != e {
		t.Fatalf("ref address=%+v sha=%s err=%v", resolvedRef, shaE, err)
	}
	coverage, indexed, paths, matches, err := store.SearchSemanticRevision(ctx, db, profile.Contract, resolvedRef, shaE, request)
	if err != nil || coverage != CoverageStale || indexed != b || !reflect.DeepEqual(paths, []string{"a.md", "z.md"}) || len(matches) != 0 {
		t.Fatalf("branch E coverage=%s indexed=%s paths=%q matches=%+v err=%v", coverage, indexed, paths, matches, err)
	}
	t.Logf("A=%s B=%s C=%s E=%s", a, b, c, e)
}
