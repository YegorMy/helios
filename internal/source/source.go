package source

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const DefaultMaxFileBytes int64 = 262144

type Selection struct {
	SourceRoot   string
	Exclude      []string
	MaxFileBytes int64
}

func Select(sourceRoot string, exclude []string, maxFileBytes int64) (Selection, error) {
	root, err := SelectRoot(sourceRoot)
	if err != nil {
		return Selection{}, err
	}
	if maxFileBytes <= 0 {
		return Selection{}, fmt.Errorf("max_file_bytes must be positive")
	}
	var paths []string
	for _, path := range exclude {
		if path == "" {
			return Selection{}, fmt.Errorf("exclude path is empty")
		}
		rel := filepath.Clean(path)
		if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return Selection{}, fmt.Errorf("exclude path must stay inside repository")
		}
		rel = filepath.ToSlash(rel)
		if rel == "." || root == rel || strings.HasPrefix(filepath.ToSlash(root), rel+"/") {
			return Selection{}, fmt.Errorf("exclude path %q excludes source root", path)
		}
		paths = append(paths, rel)
	}
	sort.Strings(paths)
	paths = compact(paths)
	return Selection{SourceRoot: root, Exclude: paths, MaxFileBytes: maxFileBytes}, nil
}

func compact(paths []string) []string {
	var result []string
	for _, path := range paths {
		if len(result) == 0 || result[len(result)-1] != path {
			result = append(result, path)
		}
	}
	return result
}

// SelectRoot validates and normalizes a repository-relative source root.
func SelectRoot(sourceRoot string) (string, error) {
	if sourceRoot == "" {
		return "", fmt.Errorf("source root is empty")
	}
	rel := filepath.Clean(sourceRoot)
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("source root must stay inside repository")
	}
	if rel != "." && excluded(filepath.ToSlash(rel)) {
		return "", fmt.Errorf("source root %q is excluded", sourceRoot)
	}
	return rel, nil
}

// WithCommit materializes regular files from revision/sourceRoot for the duration of use.
func WithCommit(ctx context.Context, repo, revision string, selection Selection, use func(root, prefix, sha string) error) error {
	rel := selection.SourceRoot
	sha, err := ResolveCommit(ctx, repo, revision)
	if err != nil {
		return err
	}
	args := []string{"-C", repo, "--literal-pathspecs", "ls-tree", "-r", "-l", "-z", "--full-tree", sha}
	if rel != "." {
		args = append(args, "--", filepath.ToSlash(rel))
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
	foundDir := rel == "."
	cmd := exec.CommandContext(ctx, "git", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("git ls-tree: %w", err)
	}
	reader := bufio.NewReader(stdout)
	var treeErr error
	for {
		entry, err := reader.ReadBytes(0)
		if err == io.EOF && len(entry) == 0 {
			break
		}
		if err != nil {
			treeErr = err
			break
		}
		entry = entry[:len(entry)-1]
		meta, name, ok := bytes.Cut(entry, []byte{'\t'})
		if !ok {
			treeErr = fmt.Errorf("invalid git tree entry")
			break
		}
		fields := strings.Fields(string(meta))
		p := string(name)
		if rel != "." && strings.HasPrefix(p, prefix) {
			foundDir = true
		}
		if len(fields) != 4 || (fields[0] != "100644" && fields[0] != "100755") {
			continue
		}
		size, err := strconv.ParseInt(fields[3], 10, 64)
		if err != nil {
			treeErr = fmt.Errorf("invalid git tree size: %w", err)
			break
		}
		if size > selection.MaxFileBytes || selection.excludes(p) {
			continue
		}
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
	if treeErr != nil {
		_ = cmd.Process.Kill()
	}
	if err := cmd.Wait(); treeErr != nil {
		return treeErr
	} else if err != nil {
		return fmt.Errorf("git ls-tree: %w", err)
	}
	if !foundDir {
		return fmt.Errorf("source root %q is not a directory in revision %s", rel, sha)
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
		content := make([]byte, size)
		if _, err := io.ReadFull(reader, content); err != nil {
			readErr = err
			break
		}
		if _, err := reader.ReadByte(); err != nil {
			readErr = err
			break
		}
		if bytes.IndexByte(content[:min(len(content), 8192)], 0) >= 0 || privateDocument(content) {
			continue
		}
		dest := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			readErr = err
			break
		}
		if err := os.WriteFile(dest, content, 0600); err != nil {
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

var privacyMarker = regexp.MustCompile(`^(?:[A-Za-z0-9_]+[ \t]+(?:SESSION[ \t]+TOKEN|PRIVATE[ \t]+DELIVERY)|#[ \t]*[A-Za-z0-9_]+[ \t]+(?:SESSION[ \t]+TOKEN|PRIVATE[ \t]+DELIVERY)|<!--[ \t]*[A-Za-z0-9_]+[ \t]+(?:SESSION[ \t]+TOKEN|PRIVATE[ \t]+DELIVERY)[ \t]*-->)$`)

func privateDocument(content []byte) bool {
	content = bytes.TrimPrefix(content, []byte("\xef\xbb\xbf"))
	for _, line := range bytes.Split(content, []byte{'\n'}) {
		if privacyMarker.Match(bytes.TrimSpace(line)) {
			return true
		}
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(content, &doc) != nil {
		return false
	}
	nonempty := func(raw json.RawMessage) bool {
		var value string
		return json.Unmarshal(raw, &value) == nil && value != ""
	}
	if nonempty(doc["session_token"]) && (nonempty(doc["project_path"]) || nonempty(doc["agent_id"]) && nonempty(doc["role"])) {
		return true
	}
	var session map[string]json.RawMessage
	_, task := doc["task"]
	_, checkout := doc["checkout"]
	return task && checkout && json.Unmarshal(doc["session"], &session) == nil && nonempty(session["token"])
}

func (s Selection) excludes(path string) bool {
	for _, excluded := range s.Exclude {
		if path == excluded || strings.HasPrefix(path, excluded+"/") {
			return true
		}
	}
	return false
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
