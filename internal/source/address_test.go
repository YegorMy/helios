package source

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitFixture(t *testing.T, branch string) (base, repo, worktree, first string, run func(string, ...string) string) {
	t.Helper()
	base = t.TempDir()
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

	repo = filepath.Join(base, "repo:one")
	worktree = filepath.Join(base, "work:tree")
	run = func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	run(repo, "init", "-q")
	run(repo, "config", "user.name", "Test")
	run(repo, "config", "user.email", "test@example.invalid")
	run(repo, "commit", "--allow-empty", "-qm", "first")
	first = run(repo, "rev-parse", "HEAD")
	run(repo, "worktree", "add", "-q", "-b", branch, worktree, first)
	return
}

func TestH22SourceAddresses(t *testing.T) {
	base, repo, worktree, first, run := gitFixture(t, "h22-branch")
	ctx := context.Background()
	mainTree, mainSHA, err := ResolveWorktreeSource(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	tree, treeSHA, err := ResolveWorktreeSource(ctx, worktree)
	if err != nil {
		t.Fatal(err)
	}
	commit, commitSHA, err := ResolveCommitSource(ctx, repo, first)
	if err != nil {
		t.Fatal(err)
	}
	otherCommit, otherSHA, err := ResolveCommitSource(ctx, worktree, first)
	if err != nil {
		t.Fatal(err)
	}
	ref, refSHA, err := ResolveRefSource(ctx, repo, "refs/heads/h22-branch")
	if err != nil {
		t.Fatal(err)
	}
	if mainTree == tree || commit != otherCommit || mainSHA != first ||
		treeSHA != first || commitSHA != first || otherSHA != first || refSHA != first ||
		tree.Ref != ref.Ref || commit.String() != "commit:"+first {
		t.Fatalf("initial addresses or versions differ: main=%+v tree=%+v commit=%+v ref=%+v", mainTree, tree, commit, ref)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(worktree, link); err != nil {
		t.Fatal(err)
	}
	viaLink, linkSHA, err := ResolveWorktreeSource(ctx, link)
	if err != nil || viaLink != tree || linkSHA != first {
		t.Fatalf("symlink: address=%+v sha=%s err=%v", viaLink, linkSHA, err)
	}
	oldTree, oldRef := tree.String(), ref.String()
	t.Logf("initial: tree=%s ref=%s sha=%s", oldTree, oldRef, first)

	run(worktree, "commit", "--allow-empty", "-qm", "second")
	second := run(worktree, "rev-parse", "HEAD")
	movedTree, movedTreeSHA, err := ResolveWorktreeSource(ctx, worktree)
	if err != nil {
		t.Fatal(err)
	}
	movedRef, movedRefSHA, err := ResolveRefSource(ctx, repo, ref.Ref)
	if err != nil {
		t.Fatal(err)
	}
	if second == first || movedTree.String() != oldTree || movedRef.String() != oldRef ||
		movedTreeSHA != second || movedRefSHA != second {
		t.Fatalf("moved: tree=%+v ref=%+v treeSHA=%s refSHA=%s", movedTree, movedRef, movedTreeSHA, movedRefSHA)
	}
	t.Logf("after commit: tree=%s ref=%s sha=%s", movedTree, movedRef, second)

	run(worktree, "checkout", "-q", "--detach", second)
	detached, detachedSHA, err := ResolveWorktreeSource(ctx, worktree)
	if err != nil || detached == tree || detached.Root != tree.Root || detached.Ref != "" || detachedSHA != second {
		t.Fatalf("detached: address=%+v sha=%s err=%v", detached, detachedSHA, err)
	}
	t.Logf("detached: tree=%s sha=%s", detached, detachedSHA)
	run(repo, "worktree", "remove", worktree)
	for _, address := range []Address{tree, ref, commit, detached} {
		parsed, err := ParseAddress(address.String())
		if err != nil || parsed != address {
			t.Fatalf("round trip %s: %+v, %v", address, parsed, err)
		}
	}
	if _, _, err := ResolveRefSource(ctx, repo, "h22-branch"); err == nil {
		t.Fatal("accepted abbreviated ref")
	}
	if _, _, err := ResolveRefSource(ctx, repo, "refs/heads/missing"); err == nil {
		t.Fatal("accepted missing ref")
	}
	if _, _, err := ResolveCommitSource(ctx, repo, ""); err == nil {
		t.Fatal("accepted empty commit")
	}
	if _, _, err := ResolveCommitSource(ctx, repo, "HEAD"); err == nil {
		t.Fatal("accepted symbolic commit")
	}
	if _, err := ParseAddress(""); err == nil {
		t.Fatal("accepted reserved empty address")
	}
	t.Log("removed temporary worktree; old addresses restored without Git")
}
