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

// WorktreeEntry is one record of git worktree list. An empty Ref is a detached or bare HEAD.
type WorktreeEntry struct {
	Root string
	Head string
	Ref  string
	Bare bool
}

// ListWorktrees returns every record of the repository, including ones without a folder.
func ListWorktrees(ctx context.Context, repo string) ([]WorktreeEntry, error) {
	out, err := git(ctx, repo, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var entries []WorktreeEntry
	for _, record := range strings.Split(string(out), "\x00\x00") {
		var entry WorktreeEntry
		for _, field := range strings.Split(record, "\x00") {
			key, value, _ := strings.Cut(field, " ")
			switch key {
			case "worktree":
				entry.Root = value
			case "HEAD":
				entry.Head = value
			case "branch":
				entry.Ref = value
			case "bare":
				entry.Bare = true
			}
		}
		if entry.Root != "" {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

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
		entries, err := ListWorktrees(ctx, repo)
		if err != nil {
			return "", err
		}
		for _, entry := range entries {
			if entry.Root != address.Root {
				continue
			}
			if _, err := os.Stat(address.Root); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return SourceTreeMissing, nil
				}
				return "", err
			}
			if !entry.Bare && entry.Ref == address.Ref {
				return SourcePresent, nil
			}
			return SourceContextChanged, nil
		}
		return SourceTreeMissing, nil
	default:
		return "", fmt.Errorf("unknown source address kind %q", address.Kind)
	}
}
