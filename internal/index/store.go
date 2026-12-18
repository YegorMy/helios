package index

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/source"
)

type Store struct {
	Repo, SourceRoot, Dir string
}

func (s Store) Build(ctx context.Context, revision, cbm string) (string, error) {
	var snapshot graph.Graph
	var sha string
	err := source.WithCommit(ctx, s.Repo, revision, s.SourceRoot, func(root, prefix, resolved string) error {
		g, err := graph.Extract(ctx, cbm, root, prefix)
		if err != nil {
			return err
		}
		snapshot, sha = g, resolved
		return nil
	})
	if err != nil {
		return "", err
	}
	path, err := s.path(ctx, sha)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return "", err
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return "", err
	}
	return sha, nil
}

func (s Store) Read(ctx context.Context, revision string) (string, *graph.Graph, error) {
	sha, err := source.ResolveCommit(ctx, s.Repo, revision)
	if err != nil {
		return "", nil, err
	}
	path, err := s.path(ctx, sha)
	if err != nil {
		return "", nil, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return sha, nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	var g graph.Graph
	if err := json.Unmarshal(data, &g); err != nil {
		return "", nil, fmt.Errorf("read graph snapshot: %w", err)
	}
	return sha, &g, nil
}

func (s Store) path(ctx context.Context, sha string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", s.Repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git common directory: %w", err)
	}
	common := strings.TrimSpace(string(out))
	common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(filepath.Clean(s.SourceRoot))
	if err != nil {
		return "", err
	}
	key := sha256.Sum256([]byte(common + "\x00" + root + "\x00" + sha))
	return filepath.Join(s.Dir, hex.EncodeToString(key[:])+".json"), nil
}
