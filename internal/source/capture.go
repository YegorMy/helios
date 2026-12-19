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
	if len(remaining) == 0 {
		return nil
	}
	args := []string{"--literal-pathspecs", "ls-tree", "-l", "-z", "--full-tree", w.Head, "--"}
	args = append(args, remaining...)
	out, err := git(ctx, w.Address.Root, args...)
	if err != nil {
		return err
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
			return err
		}
		if !pending[path] {
			continue
		}
		selected, err := selectedTreeEntry(fields, path, w.selection)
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
	for _, path := range remaining {
		if pending[path] {
			if err := remove(path); err != nil {
				return err
			}
		}
	}
	if len(ids) > 0 {
		err = readBatch(ctx, w.Address.Root, ids, paths, func(path string, content []byte) error {
			return receive(Change{Path: path, Content: content})
		}, remove)
		if err != nil {
			return err
		}
	}
	return nil
}
