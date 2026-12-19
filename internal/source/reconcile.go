package source

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type SourceState string

const (
	SourcePresent        SourceState = "present"
	SourceRefMissing     SourceState = "ref_missing"
	SourceTreeMissing    SourceState = "worktree_missing"
	SourceContextChanged SourceState = "context_changed"
)

// ReconcileAddress checks source identity, not the freshness of its contents.
// Commit lifetime is independent of Git refs and worktrees.
func ReconcileAddress(ctx context.Context, repo string, address Address) (SourceState, error) {
	switch address.Kind {
	case CommitAddress:
		return SourcePresent, nil
	case RefAddress:
		_, err := git(ctx, repo, "show-ref", "--verify", "--quiet", address.Ref)
		if err == nil {
			return SourcePresent, nil
		}
		var exitErr *exec.ExitError
		if ctx.Err() == nil && errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return SourceRefMissing, nil
		}
		return "", err
	case WorktreeAddress:
		out, err := git(ctx, repo, "worktree", "list", "--porcelain", "-z")
		if err != nil {
			return "", err
		}
		found := false
		for _, field := range strings.Split(string(out), "\x00") {
			if field == "worktree "+address.Root {
				found = true
				break
			}
		}
		if !found {
			return SourceTreeMissing, nil
		}
		if _, err := os.Stat(address.Root); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return SourceTreeMissing, nil
			}
			return "", err
		}
		current, _, err := ResolveWorktreeSource(ctx, address.Root)
		if err != nil {
			return "", err
		}
		projectDir, err := sourceCommonDir(ctx, repo)
		if err != nil {
			return "", err
		}
		treeDir, err := sourceCommonDir(ctx, address.Root)
		if err != nil {
			return "", err
		}
		if current.Root != address.Root || projectDir != treeDir {
			return SourceTreeMissing, nil
		}
		if current.Ref != address.Ref {
			return SourceContextChanged, nil
		}
		return SourcePresent, nil
	default:
		return "", fmt.Errorf("unknown source address kind %q", address.Kind)
	}
}

func sourceCommonDir(ctx context.Context, repo string) (string, error) {
	out, err := git(ctx, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(strings.TrimSuffix(string(out), "\n"))
}
