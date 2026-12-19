package source

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Change replaces a path with Content, or removes it when Deleted is true.
type Change struct {
	Path    string
	Content []byte
	Deleted bool
}

// ReadDelta reads changed paths using the same selection as the previous commit.
func ReadDelta(ctx context.Context, repo, previous, revision string, selection Selection, receive func(Change) error) (string, error) {
	return readDelta(ctx, repo, previous, revision, selection, nil, receive)
}

func readDelta(ctx context.Context, repo, previous, revision string, selection Selection, omit map[string]bool, receive func(Change) error) (string, error) {
	if !fullSHA.MatchString(previous) {
		return "", fmt.Errorf("previous commit must be a full Git SHA")
	}
	sha, err := ResolveCommit(ctx, repo, revision)
	if err != nil {
		return "", err
	}
	if selection.SourceRoot != "." {
		kind, err := git(ctx, repo, "cat-file", "-t", sha+":"+filepath.ToSlash(selection.SourceRoot))
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", fmt.Errorf("source root %q: %w", selection.SourceRoot, err)
		}
		if strings.TrimSpace(string(kind)) != "tree" {
			return "", fmt.Errorf("source root %q is not a directory in revision %s", selection.SourceRoot, sha)
		}
	}
	args := []string{"--literal-pathspecs", "diff-tree", "--no-commit-id", "-r", "--raw", "--no-abbrev", "--no-renames", "-z", previous, sha}
	if selection.SourceRoot != "." {
		args = append(args, "--", filepath.ToSlash(selection.SourceRoot))
	}
	out, err := git(ctx, repo, args...)
	if err != nil {
		return "", err
	}
	var ids, paths, removed []string
	records := bytes.Split(out, []byte{0})
	for i := 0; i+1 < len(records); i += 2 {
		fields := strings.Fields(string(records[i]))
		if len(fields) != 5 {
			return "", fmt.Errorf("invalid git diff-tree entry")
		}
		path := string(records[i+1])
		if !selection.includes(path) || omit[path] {
			continue
		}
		if (fields[0] == ":100644" || fields[0] == ":100755") &&
			(fields[1] == "100644" || fields[1] == "100755") && fields[2] == fields[3] {
			continue
		}
		if fields[1] != "100644" && fields[1] != "100755" {
			removed = append(removed, path)
			continue
		}
		ids = append(ids, fields[3])
		paths = append(paths, path)
	}
	remove := func(path string) error { return receive(Change{Path: path, Deleted: true}) }
	for _, path := range removed {
		if err := remove(path); err != nil {
			return "", err
		}
	}
	if len(ids) == 0 {
		return sha, nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "cat-file", "--batch-check=%(objectsize)")
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	sizes, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git cat-file --batch-check: %w", err)
	}
	lines := strings.Fields(string(sizes))
	if len(lines) != len(ids) {
		return "", fmt.Errorf("invalid cat-file size response")
	}
	var selectedIDs, selectedPaths []string
	for i, line := range lines {
		size, err := strconv.ParseInt(line, 10, 64)
		if err != nil {
			return "", fmt.Errorf("invalid git object size: %w", err)
		}
		if size > selection.MaxFileBytes {
			if err := remove(paths[i]); err != nil {
				return "", err
			}
			continue
		}
		selectedIDs = append(selectedIDs, ids[i])
		selectedPaths = append(selectedPaths, paths[i])
	}
	if len(selectedIDs) > 0 {
		err = readBatch(ctx, repo, selectedIDs, selectedPaths, func(path string, content []byte) error {
			return receive(Change{Path: path, Content: content})
		}, remove)
		if err != nil {
			return "", err
		}
	}
	return sha, nil
}
