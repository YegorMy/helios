package source

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
		for _, record := range strings.Split(string(out), "\x00\x00") {
			fields := strings.Split(record, "\x00")
			if fields[0] != "worktree "+address.Root {
				continue
			}
			if _, err := os.Stat(address.Root); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return SourceTreeMissing, nil
				}
				return "", err
			}
			for _, field := range fields[1:] {
				if address.Ref == "" && field == "detached" ||
					address.Ref != "" && field == "branch "+address.Ref {
					return SourcePresent, nil
				}
			}
			return SourceContextChanged, nil
		}
		return SourceTreeMissing, nil
	default:
		return "", fmt.Errorf("unknown source address kind %q", address.Kind)
	}
}
