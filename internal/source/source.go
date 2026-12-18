package source

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// WithCommit materializes regular files from revision/sourceRoot for the duration of use.
func WithCommit(ctx context.Context, repo, revision, sourceRoot string, use func(root, prefix, sha string) error) error {
	if sourceRoot == "" {
		return fmt.Errorf("source root is empty")
	}
	rel := filepath.Clean(sourceRoot)
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("source root must stay inside repository")
	}
	sha, err := ResolveCommit(ctx, repo, revision)
	if err != nil {
		return err
	}
	args := []string{"ls-tree", "-r", "-z", "--full-tree", sha}
	if rel != "." {
		if excluded(filepath.ToSlash(rel)) {
			return fmt.Errorf("source root %q is excluded", sourceRoot)
		}
		all, err := git(ctx, repo, "ls-tree", "-r", "-z", "--full-tree", sha)
		if err != nil {
			return err
		}
		prefix := filepath.ToSlash(rel) + "/"
		foundDir := false
		for _, entry := range bytes.Split(all, []byte{0}) {
			meta, name, ok := bytes.Cut(entry, []byte{'\t'})
			if !ok {
				continue
			}
			fields := strings.Fields(string(meta))
			if len(fields) != 3 || !strings.HasPrefix(string(name), prefix) {
				continue
			}
			foundDir = true
			break
		}
		if !foundDir {
			return fmt.Errorf("source root %q is not a directory in revision %s", sourceRoot, sha)
		}
		args = append(args, "--", filepath.ToSlash(rel))
	}
	tree, err := git(ctx, repo, args...)
	if err != nil {
		return err
	}
	base, err := os.MkdirTemp("", "helios-source-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(base)
	base, err = filepath.Abs(base)
	if err != nil {
		return err
	}
	root := base
	prefix := ""
	if rel != "." {
		root = filepath.Join(base, rel)
		prefix = filepath.ToSlash(rel) + "/"
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	var ids []string
	var paths []string
	for _, entry := range bytes.Split(tree, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		meta, name, ok := bytes.Cut(entry, []byte{'\t'})
		if !ok {
			return fmt.Errorf("invalid git tree entry")
		}
		fields := strings.Fields(string(meta))
		if len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") {
			continue
		}
		p := string(name)
		if rel != "." {
			want := prefix
			if !strings.HasPrefix(p, want) {
				continue
			}
			p = strings.TrimPrefix(p, want)
		}
		if excluded(p) {
			continue
		}
		ids = append(ids, fields[2])
		paths = append(paths, p)
	}
	if len(ids) > 0 {
		if err := readBatch(ctx, repo, ids, paths, root); err != nil {
			return err
		}
	}
	return use(root, prefix, sha)
}

// ResolveCommit resolves a revision in the selected checkout.
func ResolveCommit(ctx context.Context, repo, revision string) (string, error) {
	if revision == "" {
		revision = "HEAD"
	}
	out, err := git(ctx, repo, "rev-parse", "--verify", revision+"^{commit}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func readBatch(ctx context.Context, repo string, ids, paths []string, root string) error {
	var input strings.Builder
	for _, id := range ids {
		input.WriteString(id)
		input.WriteByte('\n')
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "cat-file", "--batch")
	cmd.Stdin = strings.NewReader(input.String())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git cat-file: %w", err)
	}
	reader := bufio.NewReader(stdout)
	var readErr error
	for _, p := range paths {
		header, err := reader.ReadString('\n')
		if err != nil {
			readErr = err
			break
		}
		parts := strings.Fields(header)
		if len(parts) != 3 {
			readErr = fmt.Errorf("invalid cat-file response")
			break
		}
		var size int64
		if _, err := fmt.Sscan(parts[2], &size); err != nil {
			readErr = err
			break
		}
		dest := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			readErr = err
			break
		}
		f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			readErr = err
			break
		}
		_, copyErr := io.CopyN(f, reader, size)
		closeErr := f.Close()
		if copyErr != nil {
			readErr = copyErr
			break
		}
		if closeErr != nil {
			readErr = closeErr
			break
		}
		if _, err := reader.ReadByte(); err != nil {
			readErr = err
			break
		}
	}
	if readErr != nil {
		_ = cmd.Process.Kill()
	}
	if err := cmd.Wait(); readErr != nil {
		return readErr
	} else if err != nil {
		return fmt.Errorf("git cat-file: %w", err)
	}
	return nil
}

func excluded(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == "node_modules" || strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

func git(ctx context.Context, repo string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}
