package source

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestH23ReconcileAddresses(t *testing.T) {
	base := t.TempDir()
	for _, name := range []string{"home", "config", "cache", "data", "repo:one"} {
		if err := os.Mkdir(filepath.Join(base, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(base, "data"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	repo := filepath.Join(base, "repo:one")
	worktree := filepath.Join(base, "work:tree")
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	run(repo, "init", "-q")
	run(repo, "config", "user.name", "Test")
	run(repo, "config", "user.email", "test@example.invalid")
	run(repo, "commit", "--allow-empty", "-qm", "first")
	first := run(repo, "rev-parse", "HEAD")
	run(repo, "worktree", "add", "-q", "-b", "h23-branch", worktree, first)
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
	if parsed, err := ParseAddress("worktree: " + strings.TrimPrefix(tree.String(), "worktree:")); err != nil || parsed != tree {
		t.Fatalf("worktree JSON with whitespace: %+v, %v", parsed, err)
	}
	check := func(stage string, treeWant, refWant SourceState) {
		t.Helper()
		for _, item := range []struct {
			address Address
			want    SourceState
		}{{tree, treeWant}, {ref, refWant}, {commit, SourcePresent}} {
			parsed, err := ParseAddress(item.address.String())
			if err != nil {
				t.Fatal(err)
			}
			got, err := ReconcileAddress(ctx, repo, parsed)
			if err != nil || got != item.want {
				t.Fatalf("%s: %s got %q, want %q, err=%v", stage, parsed, got, item.want, err)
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
