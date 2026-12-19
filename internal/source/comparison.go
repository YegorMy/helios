package source

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
)

func prepareComparison(ctx context.Context, repo string, selection Selection, before, after string, worktree *Worktree, dir string) ([]string, error) {
	beforeDir := filepath.Join(dir, "before")
	afterDir := filepath.Join(dir, "after")
	if err := os.Mkdir(beforeDir, 0700); err != nil {
		return nil, err
	}
	if err := os.Mkdir(afterDir, 0700); err != nil {
		return nil, err
	}
	var paths []string
	numbers := make(map[string]int)
	receive := func(change Change) error {
		numbers[change.Path] = len(paths)
		paths = append(paths, change.Path)
		if change.Deleted {
			return nil
		}
		return os.WriteFile(filepath.Join(afterDir, strconv.Itoa(numbers[change.Path])), change.Content, 0600)
	}
	var err error
	if worktree == nil {
		_, err = ReadDelta(ctx, repo, before, after, selection, receive)
	} else {
		err = worktree.ReadChanges(ctx, before, nil, receive)
	}
	if err != nil {
		return nil, err
	}
	err = readCommitPaths(ctx, repo, before, selection, paths, func(change Change) error {
		if change.Deleted {
			return nil
		}
		return os.WriteFile(filepath.Join(beforeDir, strconv.Itoa(numbers[change.Path])), change.Content, 0600)
	})
	if err != nil {
		return nil, err
	}
	return paths, nil
}
