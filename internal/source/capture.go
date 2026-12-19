package source

import (
	"bytes"
	"context"
	"fmt"
)

// ReadChanges advances a capture using the previous SHA and worktree paths.
func (w Worktree) ReadChanges(ctx context.Context, previous string, previousPaths []string, receive func(Change) error) error {
	if !fullSHA.MatchString(previous) || !fullSHA.MatchString(w.Head) {
		return fmt.Errorf("commits must be full Git SHAs")
	}
	seen := make(map[string]bool)
	err := w.Read(func(change Change) error {
		seen[change.Path] = true
		return receive(change)
	})
	if err != nil {
		return err
	}
	if previous != w.Head {
		_, err := readDelta(ctx, w.Address.Root, previous, w.Head, w.selection, seen, func(change Change) error {
			seen[change.Path] = true
			return receive(change)
		})
		if err != nil {
			return err
		}
	}
	var remaining []string
	for _, path := range previousPaths {
		if !seen[path] {
			seen[path] = true
			remaining = append(remaining, path)
		}
	}
	return readCommitPaths(ctx, w.Address.Root, w.Head, w.selection, remaining, receive)
}

func readCommitPaths(ctx context.Context, repo, sha string, selection Selection, requested []string, receive func(Change) error) error {
	if len(requested) == 0 {
		return nil
	}
	args := []string{"--literal-pathspecs", "ls-tree", "-l", "-z", "--full-tree", sha, "--"}
	args = append(args, requested...)
	out, err := git(ctx, repo, args...)
	if err != nil {
		return err
	}
	pending := make(map[string]bool, len(requested))
	for _, path := range requested {
		pending[path] = true
	}
	var ids, paths []string
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		fields, path, err := parseTreeEntry(entry)
		if err != nil {
			return err
		}
		if !pending[path] {
			continue
		}
		selected, err := selectedTreeEntry(fields, path, selection)
		if err != nil {
			return err
		}
		if selected {
			ids = append(ids, fields[2])
			paths = append(paths, path)
			delete(pending, path)
		}
	}
	remove := func(path string) error { return receive(Change{Path: path, Deleted: true}) }
	for _, path := range requested {
		if pending[path] {
			if err := remove(path); err != nil {
				return err
			}
		}
	}
	if len(ids) > 0 {
		err = readBatch(ctx, repo, ids, paths, func(path string, content []byte) error {
			return receive(Change{Path: path, Content: content})
		}, remove)
		if err != nil {
			return err
		}
	}
	return nil
}
