package source

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ReadWorktree reads changes relative to the current HEAD from the checkout.
func ReadWorktree(ctx context.Context, repo string, selection Selection, receive func(Change) error) error {
	root, err := worktreeInfo(repo, filepath.ToSlash(selection.SourceRoot))
	if err != nil {
		return err
	}
	if root == nil || !root.IsDir() {
		return fmt.Errorf("source root %q is not a directory", selection.SourceRoot)
	}
	args := []string{"--no-optional-locks", "--literal-pathspecs", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all"}
	if selection.SourceRoot != "." {
		args = append(args, "--", filepath.ToSlash(selection.SourceRoot))
	}
	out, err := git(ctx, repo, args...)
	if err != nil {
		return err
	}
	records := bytes.Split(out, []byte{0})
	var paths []string
	deleted := make(map[string]bool)
	untracked := make(map[string]bool)
	for i := 0; i < len(records)-1; i++ {
		record := records[i]
		if len(record) < 4 || record[2] != ' ' {
			return fmt.Errorf("invalid git status entry")
		}
		status, path := string(record[:2]), string(record[3:])
		if strings.ContainsAny(status, "RC") {
			i++
		}
		if !selection.includes(path) {
			continue
		}
		if _, exists := deleted[path]; !exists {
			paths = append(paths, path)
		}
		if status == "??" {
			untracked[path] = true
		}
		deleted[path] = !untracked[path] && strings.Contains(status, "D")
	}
	for _, path := range paths {
		change := Change{Path: path, Deleted: deleted[path]}
		if !change.Deleted {
			info, err := worktreeInfo(repo, path)
			if err != nil {
				return err
			}
			if info == nil || !info.Mode().IsRegular() || info.Size() > selection.MaxFileBytes {
				change.Deleted = true
			} else {
				change.Content, err = os.ReadFile(filepath.Join(repo, filepath.FromSlash(path)))
				if err != nil {
					return err
				}
				if excludedContent(change.Content) {
					change.Content = nil
					change.Deleted = true
				}
			}
		}
		if err := receive(change); err != nil {
			return err
		}
	}
	return nil
}

// A nil result means a path crosses a non-directory or a symbolic link.
func worktreeInfo(repo, path string) (os.FileInfo, error) {
	current := repo
	info, err := os.Lstat(current)
	if err != nil {
		return nil, err
	}
	if path == "." {
		return info, nil
	}
	for _, part := range strings.Split(path, "/") {
		if !info.IsDir() {
			return nil, nil
		}
		current = filepath.Join(current, part)
		info, err = os.Lstat(current)
		if err != nil {
			return nil, err
		}
	}
	return info, nil
}
