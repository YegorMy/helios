package source

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Worktree struct {
	Address     Address
	Head        string
	Paths       []string
	selection   Selection
	deleted     map[string]bool
	statusPaths map[string]bool
}

// ScanWorktree selects paths relative to HEAD without reading file contents.
func ScanWorktree(ctx context.Context, repo string, selection Selection) (Worktree, error) {
	address, head, err := ResolveWorktreeSource(ctx, repo)
	if err != nil {
		return Worktree{}, err
	}
	root, err := worktreeInfo(address.Root, filepath.ToSlash(selection.SourceRoot))
	if err != nil {
		return Worktree{}, err
	}
	if root == nil || !root.IsDir() {
		return Worktree{}, fmt.Errorf("source root %q is not a directory", selection.SourceRoot)
	}
	args := []string{"--no-optional-locks", "--literal-pathspecs", "status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all"}
	if selection.SourceRoot != "." {
		args = append(args, "--", filepath.ToSlash(selection.SourceRoot))
	}
	out, err := git(ctx, address.Root, args...)
	if err != nil {
		return Worktree{}, err
	}
	records := bytes.Split(out, []byte{0})
	tree := Worktree{Address: address, Head: head, selection: selection, deleted: make(map[string]bool), statusPaths: make(map[string]bool)}
	for i := 0; i < len(records)-1; i++ {
		record := records[i]
		if len(record) < 4 || record[2] != ' ' {
			return Worktree{}, fmt.Errorf("invalid git status entry")
		}
		status, path := string(record[:2]), string(record[3:])
		tree.statusPaths[path] = true
		if !selection.includes(path) {
			continue
		}
		if _, exists := tree.deleted[path]; !exists {
			tree.Paths = append(tree.Paths, path)
		}
		tree.deleted[path] = status == "D "
	}
	return tree, nil
}

// Read streams the selected paths using their current contents.
func (w Worktree) Read(receive func(Change) error) error {
	for _, path := range w.Paths {
		change := Change{Path: path, Deleted: w.deleted[path]}
		if !change.Deleted {
			content, reason, err := w.readPath(path)
			if err != nil {
				return err
			}
			change.Content = content
			change.Deleted = reason != ""
		}
		if err := receive(change); err != nil {
			return err
		}
	}
	return nil
}

func (w Worktree) readPath(path string) ([]byte, string, error) {
	info, err := worktreeInfo(w.Address.Root, path)
	if err != nil && !os.IsNotExist(err) {
		return nil, "", err
	}
	if info == nil || !info.Mode().IsRegular() {
		return nil, "deleted", nil
	}
	if info.Size() > w.selection.MaxFileBytes {
		return nil, "size", nil
	}
	content, err := os.ReadFile(filepath.Join(w.Address.Root, filepath.FromSlash(path)))
	if err != nil {
		return nil, "", err
	}
	if excludedContent(content) {
		return nil, "content", nil
	}
	return content, "", nil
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
