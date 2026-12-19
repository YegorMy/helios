package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

type Store struct {
	source.Selection
	Repo, Dir string
	common    string
	baseRef   *string
	semantic  json.RawMessage
	storage   json.RawMessage
}

func ConfigPath(ctx context.Context, repo string) (string, error) {
	common, err := commonDir(ctx, repo)
	if err != nil {
		return "", err
	}
	return configPath(common)
}

func configPath(common string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("config directory: %w", err)
	}
	return filepath.Join(dir, "helios", "projects", projectID(common)+".json"), nil
}

func projectID(common string) string {
	id := sha256.Sum256([]byte(common))
	return hex.EncodeToString(id[:])
}

func Open(ctx context.Context, repo string) (Store, error) {
	common, err := commonDir(ctx, repo)
	if err != nil {
		return Store{}, err
	}
	path, err := configPath(common)
	if err != nil {
		return Store{}, err
	}
	var config struct {
		SourceRoot   *string         `json:"source_root"`
		BaseRef      *string         `json:"base_ref"`
		Exclude      []string        `json:"exclude"`
		MaxFileBytes json.RawMessage `json:"max_file_bytes"`
		Semantic     json.RawMessage `json:"semantic"`
		Storage      json.RawMessage `json:"storage"`
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return Store{}, fmt.Errorf("read project settings: %w", err)
	}
	if err == nil {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&config); err != nil {
			return Store{}, fmt.Errorf("parse project settings: %w", err)
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			if err == nil {
				err = fmt.Errorf("multiple JSON values")
			}
			return Store{}, fmt.Errorf("parse project settings: %w", err)
		}
	}
	root := "."
	if config.SourceRoot != nil {
		root = *config.SourceRoot
	}
	maxFileBytes := source.DefaultMaxFileBytes
	if config.MaxFileBytes != nil {
		if string(config.MaxFileBytes) == "null" {
			return Store{}, fmt.Errorf("max_file_bytes must be a positive integer")
		}
		if err := json.Unmarshal(config.MaxFileBytes, &maxFileBytes); err != nil {
			return Store{}, fmt.Errorf("parse max_file_bytes: %w", err)
		}
	}
	selection, err := source.Select(root, config.Exclude, maxFileBytes)
	if err != nil {
		return Store{}, err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return Store{}, fmt.Errorf("cache directory: %w", err)
	}
	return Store{Repo: repo, Selection: selection, Dir: filepath.Join(cache, "helios"), common: common, baseRef: config.BaseRef, semantic: config.Semantic, storage: config.Storage}, nil
}

func (s Store) ResolveBase(ctx context.Context) (string, error) {
	if s.baseRef == nil {
		return "", nil
	}
	_, sha, err := source.ResolveRefSource(ctx, s.common, *s.baseRef)
	return sha, err
}

func (s Store) BuildBase(ctx context.Context, sha, cbm string) (bool, error) {
	_, sha, err := source.ResolveCommitSource(ctx, s.common, sha)
	if err != nil {
		return false, err
	}
	return s.buildBase(ctx, sha, cbm)
}

func (s Store) buildBase(ctx context.Context, sha, cbm string) (bool, error) {
	_, err := os.Stat(s.path(sha))
	if err == nil {
		return false, nil
	}
	if !os.IsNotExist(err) {
		return false, err
	}
	base := s
	base.Repo = s.common
	_, err = base.Build(ctx, sha, cbm)
	return err == nil, err
}

func (s Store) SemanticProfile() (*semantic.Profile, error) {
	if s.semantic == nil {
		return nil, nil
	}
	profile, err := semantic.ParseProfile(s.semantic)
	if err != nil {
		return nil, fmt.Errorf("semantic profile: %w", err)
	}
	return &profile, nil
}

func (s Store) Storage() (string, int, error) {
	if s.storage == nil {
		return "", 0, nil
	}
	var config struct {
		Directory string          `json:"directory"`
		CacheDays json.RawMessage `json:"cache_days"`
	}
	decoder := json.NewDecoder(bytes.NewReader(s.storage))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return "", 0, fmt.Errorf("parse storage: %w", err)
	}
	if !filepath.IsAbs(config.Directory) {
		return "", 0, fmt.Errorf("storage directory must be absolute")
	}
	days := 7
	if config.CacheDays != nil {
		if string(config.CacheDays) == "null" {
			return "", 0, fmt.Errorf("storage cache_days must be a positive integer")
		}
		if err := json.Unmarshal(config.CacheDays, &days); err != nil {
			return "", 0, fmt.Errorf("parse storage cache_days: %w", err)
		}
	}
	if days <= 0 {
		return "", 0, fmt.Errorf("storage cache_days must be a positive integer")
	}
	return filepath.Join(config.Directory, projectID(s.common)+".sqlite"), days, nil
}

func commonDir(ctx context.Context, repo string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "--path-format=absolute", "--git-common-dir", "--show-prefix")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git common directory: %w", err)
	}
	common, prefix, _ := strings.Cut(string(out), "\n")
	if strings.TrimSuffix(prefix, "\n") != "" {
		return "", fmt.Errorf("--repo must be the checkout root")
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return "", err
	}
	return common, nil
}

func (s Store) Build(ctx context.Context, revision, cbm string) (string, error) {
	var snapshot graph.Graph
	var sha string
	err := source.WithCommit(ctx, s.Repo, revision, s.Selection, func(root, prefix, resolved string) error {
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
	path := s.path(sha)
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
	path := s.path(sha)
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

func (s Store) path(sha string) string {
	data, _ := json.Marshal(struct {
		Common    string
		SHA       string
		Selection source.Selection
	}{s.common, sha, s.Selection})
	key := sha256.Sum256(data)
	return filepath.Join(s.Dir, hex.EncodeToString(key[:])+".json")
}
