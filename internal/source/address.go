package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type AddressKind string

const (
	CommitAddress   AddressKind = "commit"
	RefAddress      AddressKind = "ref"
	WorktreeAddress AddressKind = "worktree"
)

// Address identifies a source within one Git repository family.
// An empty Ref on a worktree means detached HEAD.
type Address struct {
	Kind   AddressKind
	Commit string
	Ref    string
	Root   string
}

func (a Address) String() string {
	switch a.Kind {
	case CommitAddress:
		return "commit:" + a.Commit
	case RefAddress:
		return "ref:" + a.Ref
	case WorktreeAddress:
		data, _ := json.Marshal([2]string{a.Root, a.Ref})
		return "worktree:" + string(data)
	default:
		return ""
	}
}

var fullSHA = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// ParseAddress reads a source address without accessing its repository.
func ParseAddress(s string) (Address, error) {
	var a Address
	switch {
	case strings.HasPrefix(s, "commit:"):
		a = Address{Kind: CommitAddress, Commit: strings.TrimPrefix(s, "commit:")}
		if !fullSHA.MatchString(a.Commit) {
			return Address{}, fmt.Errorf("invalid commit address")
		}
	case strings.HasPrefix(s, "ref:"):
		a = Address{Kind: RefAddress, Ref: strings.TrimPrefix(s, "ref:")}
		if !strings.HasPrefix(a.Ref, "refs/") || len(a.Ref) == len("refs/") {
			return Address{}, fmt.Errorf("invalid ref address")
		}
	case strings.HasPrefix(s, "worktree:"):
		var fields []string
		if err := json.Unmarshal([]byte(strings.TrimPrefix(s, "worktree:")), &fields); err != nil || len(fields) != 2 {
			return Address{}, fmt.Errorf("invalid worktree address")
		}
		a = Address{Kind: WorktreeAddress, Root: fields[0], Ref: fields[1]}
		if !filepath.IsAbs(a.Root) || filepath.Clean(a.Root) != a.Root ||
			(a.Ref != "" && (!strings.HasPrefix(a.Ref, "refs/") || len(a.Ref) == len("refs/"))) {
			return Address{}, fmt.Errorf("invalid worktree address")
		}
	default:
		return Address{}, fmt.Errorf("unknown source address")
	}
	if a.String() != s {
		return Address{}, fmt.Errorf("noncanonical source address")
	}
	return a, nil
}

// ResolveCommitSource verifies a full SHA and returns its immutable address.
func ResolveCommitSource(ctx context.Context, repo, commit string) (Address, string, error) {
	if !fullSHA.MatchString(commit) {
		return Address{}, "", fmt.Errorf("commit must be a full Git SHA")
	}
	sha, err := ResolveCommit(ctx, repo, commit)
	if err != nil {
		return Address{}, "", err
	}
	return Address{Kind: CommitAddress, Commit: sha}, sha, nil
}

// ResolveRefSource resolves a full ref name to its current commit.
func ResolveRefSource(ctx context.Context, repo, ref string) (Address, string, error) {
	if !strings.HasPrefix(ref, "refs/") {
		return Address{}, "", fmt.Errorf("ref must be a full ref name")
	}
	if _, err := git(ctx, repo, "check-ref-format", ref); err != nil {
		return Address{}, "", err
	}
	sha, err := ResolveCommit(ctx, repo, ref)
	if err != nil {
		return Address{}, "", err
	}
	return Address{Kind: RefAddress, Ref: ref}, sha, nil
}

// ResolveWorktreeSource resolves the checkout and HEAD without capturing its files.
func ResolveWorktreeSource(ctx context.Context, repo string) (Address, string, error) {
	out, err := git(ctx, repo, "rev-parse", "--path-format=absolute", "--show-toplevel")
	if err != nil {
		return Address{}, "", err
	}
	root, err := filepath.EvalSymlinks(strings.TrimSuffix(string(out), "\n"))
	if err != nil {
		return Address{}, "", err
	}
	out, err = git(ctx, repo, "symbolic-ref", "-q", "HEAD")
	ref := strings.TrimSuffix(string(out), "\n")
	if err != nil {
		var exitErr *exec.ExitError
		if ctx.Err() != nil || !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			return Address{}, "", err
		}
		ref = ""
	}
	sha, err := ResolveCommit(ctx, repo, "HEAD")
	if err != nil {
		return Address{}, "", err
	}
	return Address{Kind: WorktreeAddress, Root: root, Ref: ref}, sha, nil
}
