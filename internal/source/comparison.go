package source

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type DiffSide struct {
	Start int
	Lines []string
}

type Hunk struct {
	Before DiffSide
	After  DiffSide
}

type FileDiff struct {
	Path  string
	Kind  string
	Hunks []Hunk
}

func Compare(ctx context.Context, repo string, selection Selection, before, after string, worktree *Worktree) ([]FileDiff, error) {
	dir, err := os.MkdirTemp("", "helios-compare-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	paths, err := prepareComparison(ctx, repo, selection, before, after, worktree, dir)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-index", "--no-ext-diff", "--no-textconv", "--no-color", "--no-prefix", "--no-renames", "--text", "--inter-hunk-context=0", "-U0", "--", "before", "after")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return nil, fmt.Errorf("git diff: %w", err)
		}
	}

	var result []FileDiff
	var file *FileDiff
	var hunk *Hunk
	for _, line := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			fields := strings.Fields(line)
			name := fields[2]
			_, number, _ := strings.Cut(name, "/")
			index, err := strconv.Atoi(number)
			if err != nil || index < 0 || index >= len(paths) {
				return nil, fmt.Errorf("invalid git diff file")
			}
			result = append(result, FileDiff{Path: paths[index], Kind: "modified"})
			file = &result[len(result)-1]
			hunk = nil
		case hunk == nil && strings.HasPrefix(line, "new file mode "):
			file.Kind = "added"
		case hunk == nil && strings.HasPrefix(line, "deleted file mode "):
			file.Kind = "deleted"
		case strings.HasPrefix(line, "@@ "):
			fields := strings.Fields(line)
			if len(fields) < 4 {
				return nil, fmt.Errorf("invalid git diff hunk")
			}
			start := func(s string) (int, error) {
				number, _, _ := strings.Cut(s[1:], ",")
				return strconv.Atoi(number)
			}
			beforeStart, err := start(fields[1])
			if err != nil {
				return nil, fmt.Errorf("invalid git diff hunk")
			}
			afterStart, err := start(fields[2])
			if err != nil {
				return nil, fmt.Errorf("invalid git diff hunk")
			}
			file.Hunks = append(file.Hunks, Hunk{Before: DiffSide{Start: beforeStart}, After: DiffSide{Start: afterStart}})
			hunk = &file.Hunks[len(file.Hunks)-1]
		case hunk != nil && strings.HasPrefix(line, "-"):
			hunk.Before.Lines = append(hunk.Before.Lines, line[1:])
		case hunk != nil && strings.HasPrefix(line, "+"):
			hunk.After.Lines = append(hunk.After.Lines, line[1:])
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result, nil
}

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
