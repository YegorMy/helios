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
	shaOut, err := git(ctx, repo, "rev-parse", "--verify", revision+"^{commit}")
	if err != nil {
		return err
	}
	sha := strings.TrimSpace(string(shaOut))
	args := []string{"ls-tree", "-r", "-z", "--full-tree", sha}
	if rel != "." {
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
		var input strings.Builder
		for _, id := range ids {
			input.WriteString(id)
			input.WriteByte('\n')
		}
		cmd := exec.CommandContext(ctx, "git", "-C", repo, "cat-file", "--batch")
		cmd.Stdin = strings.NewReader(input.String())
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("git cat-file: %w", err)
		}
		reader := bufio.NewReader(bytes.NewReader(out))
		for i, p := range paths {
			header, err := reader.ReadString('\n')
			if err != nil {
				return err
			}
			parts := strings.Fields(header)
			if len(parts) != 3 {
				return fmt.Errorf("invalid cat-file response")
			}
			size := 0
			if _, err := fmt.Sscanf(parts[2], "%d", &size); err != nil {
				return err
			}
			dest := filepath.Join(root, filepath.FromSlash(p))
			if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
				return err
			}
			f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
			if err != nil {
				return err
			}
			_, copyErr := io.CopyN(f, reader, int64(size))
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			if _, err := reader.ReadByte(); err != nil {
				return err
			}
			if parts[0] != ids[i] {
				return fmt.Errorf("unexpected blob response")
			}
		}
	}
	return use(root, prefix, sha)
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
