package source

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestH23ReconcileAddresses(t *testing.T) {
	base, repo, worktree, first, run := gitFixture(t, "h23-branch")
	ctx := context.Background()
	tree, _, err := ResolveWorktreeSource(ctx, worktree)
	if err != nil {
		t.Fatal(err)
	}
	ref, _, err := ResolveRefSource(ctx, repo, "refs/heads/h23-branch")
	if err != nil {
		t.Fatal(err)
	}
	commit, _, err := ResolveCommitSource(ctx, repo, first)
	if err != nil {
		t.Fatal(err)
	}
	parsedTree, err := ParseAddress(tree.String())
	if err != nil {
		t.Fatal(err)
	}
	parsedRef, err := ParseAddress(ref.String())
	if err != nil {
		t.Fatal(err)
	}
	parsedCommit, err := ParseAddress(commit.String())
	if err != nil {
		t.Fatal(err)
	}
	check := func(stage string, treeWant, refWant SourceState) {
		t.Helper()
		for _, item := range []struct {
			address Address
			want    SourceState
		}{{parsedTree, treeWant}, {parsedRef, refWant}, {parsedCommit, SourcePresent}} {
			got, err := ReconcileAddress(ctx, repo, item.address)
			if err != nil || got != item.want {
				t.Fatalf("%s: %s got %q, want %q, err=%v", stage, item.address, got, item.want, err)
			}
		}
		t.Logf("%s: tree=%s ref=%s commit=%s", stage, treeWant, refWant, SourcePresent)
	}
	check("initial", SourcePresent, SourcePresent)
	if err := os.WriteFile(filepath.Join(worktree, "file"), []byte("change"), 0600); err != nil {
		t.Fatal(err)
	}
	check("file changed", SourcePresent, SourcePresent)
	run(worktree, "add", "file")
	run(worktree, "commit", "-qm", "second")
	if second := run(worktree, "rev-parse", "HEAD"); second == first {
		t.Fatal("commit did not move HEAD")
	}
	check("commit moved", SourcePresent, SourcePresent)
	run(worktree, "checkout", "-q", "-b", "h23-other")
	check("branch switched", SourceContextChanged, SourcePresent)
	run(repo, "branch", "-D", "h23-branch")
	check("branch deleted", SourceContextChanged, SourceRefMissing)
	run(worktree, "checkout", "-q", "--detach")
	detached, _, err := ResolveWorktreeSource(ctx, worktree)
	if err != nil {
		t.Fatal(err)
	}
	parsedDetached, err := ParseAddress(detached.String())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ReconcileAddress(ctx, repo, parsedDetached); err != nil || got != SourcePresent {
		t.Fatalf("detached: got %q, err=%v", got, err)
	}
	check("detached", SourceContextChanged, SourceRefMissing)
	if err := os.RemoveAll(worktree); err != nil {
		t.Fatal(err)
	}
	check("directory removed without prune", SourceTreeMissing, SourceRefMissing)
	if _, err := ReconcileAddress(ctx, filepath.Join(base, "missing"), parsedRef); err == nil {
		t.Fatal("Git failure treated as missing ref")
	}
	if _, err := ReconcileAddress(ctx, filepath.Join(base, "missing"), parsedTree); err == nil {
		t.Fatal("Git failure treated as missing worktree")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ReconcileAddress(cancelled, repo, parsedRef); err == nil {
		t.Fatal("cancelled Git treated as missing ref")
	}
}
