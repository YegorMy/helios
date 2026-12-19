package source

import (
	"bytes"
	"context"
	"fmt"
)

// ReadWorktreeChanges advances a capture using the previous SHA and worktree paths.
// On success it returns the paths reported by the current ReadWorktree.
func ReadWorktreeChanges(ctx context.Context, repo, previous, head string, previousPaths []string, selection Selection, receive func(Change) error) ([]string, error) {
	if !fullSHA.MatchString(previous) || !fullSHA.MatchString(head) {
		return nil, fmt.Errorf("commits must be full Git SHAs")
	}
	seen := make(map[string]bool)
	var currentPaths []string
	err := ReadWorktree(ctx, repo, selection, func(change Change) error {
		seen[change.Path] = true
		currentPaths = append(currentPaths, change.Path)
		return receive(change)
	})
	if err != nil {
		return nil, err
	}
	if previous != head {
		_, err := readDelta(ctx, repo, previous, head, selection, seen, func(change Change) error {
			seen[change.Path] = true
			return receive(change)
		})
		if err != nil {
			return nil, err
		}
	}
	var remaining []string
	for _, path := range previousPaths {
		if !seen[path] {
			seen[path] = true
			remaining = append(remaining, path)
		}
	}
	if len(remaining) == 0 {
		return currentPaths, nil
	}
	args := []string{"--literal-pathspecs", "ls-tree", "-l", "-z", "--full-tree", head, "--"}
	args = append(args, remaining...)
	out, err := git(ctx, repo, args...)
	if err != nil {
		return nil, err
	}
	pending := make(map[string]bool, len(remaining))
	for _, path := range remaining {
		pending[path] = true
	}
	var ids, paths []string
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		fields, path, err := parseTreeEntry(entry)
		if err != nil {
			return nil, err
		}
		if !pending[path] {
			continue
		}
		selected, err := selectedTreeEntry(fields, path, selection)
		if err != nil {
			return nil, err
		}
		if selected {
			ids = append(ids, fields[2])
			paths = append(paths, path)
			delete(pending, path)
		}
	}
	remove := func(path string) error { return receive(Change{Path: path, Deleted: true}) }
	for _, path := range remaining {
		if pending[path] {
			if err := remove(path); err != nil {
				return nil, err
			}
		}
	}
	if len(ids) > 0 {
		err = readBatch(ctx, repo, ids, paths, func(path string, content []byte) error {
			return receive(Change{Path: path, Content: content})
		}, remove)
		if err != nil {
			return nil, err
		}
	}
	return currentPaths, nil
}
