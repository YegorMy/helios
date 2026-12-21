package source

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const DefaultMaxFileBytes int64 = 262144

type Selection struct {
	SourceRoot   string
	Exclude      []string
	MaxFileBytes int64
	ancestors    []string
}

// WithAncestorFiles extends a snapshot with named files, not sibling trees.
func (s Selection) WithAncestorFiles(names ...string) Selection {
	s.ancestors = nil
	for dir := s.SourceRoot; dir != "."; {
		dir = filepath.Dir(dir)
		for _, name := range names {
			path := filepath.ToSlash(filepath.Join(dir, name))
			if !s.excludes(path) && !excluded(path) {
				s.ancestors = append(s.ancestors, path)
			}
		}
	}
	return s
}

func (s Selection) pathspec(args []string) []string {
	if s.SourceRoot == "." {
		return args
	}
	return append(append(args, "--", filepath.ToSlash(s.SourceRoot)), s.ancestors...)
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

// ReadCommit calls receive with repository-relative paths and unmodified file bytes.
func ReadCommit(ctx context.Context, repo, revision string, selection Selection, receive func(path string, content []byte) error) (string, error) {
	sha, err := ResolveCommit(ctx, repo, revision)
	if err != nil {
		return "", err
	}
	ids, paths, err := listCommit(ctx, repo, sha, selection)
	if err != nil {
		return "", err
	}
	if len(ids) > 0 {
		if err := readBatch(ctx, repo, ids, paths, receive, nil); err != nil {
			return "", err
		}
	}
	return sha, nil
}

func listCommit(ctx context.Context, repo, sha string, selection Selection) ([]string, []string, error) {
	return listSnapshotTree(ctx, repo, sha, selection, nil, nil, false)
}

func listSnapshotTree(ctx context.Context, repo, sha string, selection Selection, omit map[string]bool, skipped map[string]string, allowMissingRoot bool) ([]string, []string, error) {
	rel := selection.SourceRoot
	prefix := ""
	args := []string{"-C", repo, "--literal-pathspecs", "ls-tree", "-r", "-l", "-z", "--full-tree", sha}
	if rel != "." {
		prefix = filepath.ToSlash(rel) + "/"
		args = selection.pathspec(args)
	}
	var ids []string
	var paths []string
	foundDir := rel == "."
	cmd := exec.CommandContext(ctx, "git", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("git ls-tree: %w", err)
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
		fields, p, err := parseTreeEntry(entry)
		if err != nil {
			treeErr = err
			break
		}
		if rel != "." && strings.HasPrefix(p, prefix) {
			foundDir = true
		}
		if rel != "." && !strings.HasPrefix(p, prefix) && !slices.Contains(selection.ancestors, p) {
			continue
		}
		if omit[p] {
			continue
		}
		if skipped != nil && (fields[0] == "100644" || fields[0] == "100755") && !selection.includes(p) {
			skipped[p] = "path"
			continue
		}
		selected, err := selectedTreeEntry(fields, p, selection)
		if err != nil {
			treeErr = err
			break
		}
		if !selected {
			if skipped != nil && (fields[0] == "100644" || fields[0] == "100755") && selection.includes(p) {
				skipped[p] = "size"
			}
			continue
		}
		ids = append(ids, fields[2])
		paths = append(paths, p)
	}
	if treeErr != nil {
		_ = cmd.Process.Kill()
	}
	if err := cmd.Wait(); treeErr != nil {
		return nil, nil, treeErr
	} else if err != nil {
		return nil, nil, fmt.Errorf("git ls-tree: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if !foundDir && !allowMissingRoot {
		return nil, nil, fmt.Errorf("source root %q is not a directory in revision %s", rel, sha)
	}
	return ids, paths, nil
}

func parseTreeEntry(entry []byte) ([]string, string, error) {
	meta, name, ok := bytes.Cut(entry, []byte{'\t'})
	if !ok {
		return nil, "", fmt.Errorf("invalid git tree entry")
	}
	fields := strings.Fields(string(meta))
	if len(fields) != 4 {
		return nil, "", fmt.Errorf("invalid git tree entry")
	}
	return fields, string(name), nil
}

func selectedTreeEntry(fields []string, path string, selection Selection) (bool, error) {
	if fields[0] != "100644" && fields[0] != "100755" || !selection.includes(path) {
		return false, nil
	}
	size, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil {
		return false, fmt.Errorf("invalid git tree size: %w", err)
	}
	return size <= selection.MaxFileBytes, nil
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

func readBatch(ctx context.Context, repo string, ids, paths []string, receive func(path string, content []byte) error, skip func(path string) error) error {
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
		if excludedContent(content) {
			if skip != nil {
				if err := skip(p); err != nil {
					readErr = err
					break
				}
			}
			continue
		}
		if err := receive(p, content); err != nil {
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

func excludedContent(content []byte) bool {
	return bytes.IndexByte(content[:min(len(content), 8192)], 0) >= 0 || privateDocument(content)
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

func (s Selection) includes(path string) bool {
	if s.excludes(path) {
		return false
	}
	if s.SourceRoot != "." {
		prefix := filepath.ToSlash(s.SourceRoot) + "/"
		if !strings.HasPrefix(path, prefix) {
			return slices.Contains(s.ancestors, path)
		}
		path = strings.TrimPrefix(path, prefix)
	}
	return !excluded(path)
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
