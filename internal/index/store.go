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

	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

type Store struct {
	source.Selection
	Repo, Dir string
	LSP       json.RawMessage
	// Planned, if set, receives the estimate before new inputs are embedded.
	Planned  func(estimatedTokens int)
	common   string
	baseRef  *string
	semantic json.RawMessage
	storage  json.RawMessage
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
		LSP          json.RawMessage `json:"lsp"`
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
	return Store{Repo: repo, Selection: selection, Dir: filepath.Join(cache, "helios"), common: common, baseRef: config.BaseRef, semantic: config.Semantic, storage: config.Storage, LSP: config.LSP}, nil
}

func (s Store) LSPDir() string {
	return filepath.Join(s.Dir, "lsp", projectID(s.common))
}

func (s Store) ResolveBase(ctx context.Context) (string, error) {
	if s.baseRef == nil {
		return "", nil
	}
	_, sha, err := source.ResolveRefSource(ctx, s.common, *s.baseRef)
	return sha, err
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

// CommonDir returns the Git directory shared by the worktrees of repo's project.
func CommonDir(ctx context.Context, repo string) (string, error) {
	return commonDir(ctx, repo)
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
