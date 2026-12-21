package source

import (
	"context"
	"fmt"
	"os"
	"slices"
)

type Snapshot struct {
	Files   map[string][]byte
	Skipped map[string]string
}

// ReadSnapshot reads the selected final state of a commit and optional worktree.
func ReadSnapshot(ctx context.Context, repo, sha string, selection Selection, tree *Worktree) (Snapshot, error) {
	result := Snapshot{Files: make(map[string][]byte), Skipped: make(map[string]string)}
	var omit map[string]bool
	if tree != nil {
		if sha != tree.Head || selection.SourceRoot != tree.selection.SourceRoot ||
			!slices.Equal(selection.ancestors, tree.selection.ancestors) ||
			selection.MaxFileBytes != tree.selection.MaxFileBytes || !slices.Equal(selection.Exclude, tree.selection.Exclude) {
			return Snapshot{}, fmt.Errorf("worktree does not match commit and selection")
		}
		omit = tree.statusPaths
	}
	ids, paths, err := listSnapshotTree(ctx, repo, sha, selection, omit, result.Skipped, tree != nil)
	if err != nil {
		return Snapshot{}, err
	}
	if len(ids) > 0 {
		err = readBatch(ctx, repo, ids, paths, func(path string, content []byte) error {
			result.Files[path] = content
			return nil
		}, func(path string) error {
			result.Skipped[path] = "content"
			return nil
		})
		if err != nil {
			return Snapshot{}, err
		}
	}
	if tree != nil {
		for path := range tree.statusPaths {
			if err := ctx.Err(); err != nil {
				return Snapshot{}, err
			}
			if !selection.includes(path) {
				info, err := worktreeInfo(tree.Address.Root, path)
				if err != nil && !os.IsNotExist(err) {
					return Snapshot{}, err
				}
				if info != nil && info.Mode().IsRegular() {
					result.Skipped[path] = "path"
				}
				continue
			}
			content, reason, err := tree.readPath(path)
			if err != nil {
				return Snapshot{}, err
			}
			switch reason {
			case "":
				result.Files[path] = content
			case "size", "content":
				result.Skipped[path] = reason
			}
		}
	}
	return result, nil
}
