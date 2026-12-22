package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

type Added struct {
	Folder   string `json:"folder"`
	Settings string `json:"settings"`
}

type Removed struct {
	Folder string `json:"folder"`
}

// Add connects the worktree containing dir and creates missing project settings.
func Add(ctx context.Context, dir, baseRef string) (Added, error) {
	r, registryFile, err := loadRegistry()
	if err != nil {
		return Added{}, err
	}
	address, _, err := source.ResolveWorktreeSource(ctx, dir)
	if err != nil {
		return Added{}, fmt.Errorf("folder %q: %w", dir, err)
	}
	root := address.Root
	settings, err := index.ConfigPath(ctx, root)
	if err != nil {
		return Added{}, err
	}
	created := false
	_, err = os.Stat(settings)
	switch {
	case err == nil:
		if baseRef != "" {
			return Added{}, fmt.Errorf("--base-ref is for new projects; settings already exist: %s", settings)
		}
	case os.IsNotExist(err):
		if err := createSettings(ctx, settings, registryFile, r.Project, root, baseRef); err != nil {
			return Added{}, err
		}
		created = true
	default:
		return Added{}, err
	}
	err = changeRegistry(ctx, func(r *registry) (bool, error) {
		if slices.Contains(r.Folders, root) {
			return false, nil
		}
		r.Folders = append(r.Folders, root)
		return true, nil
	})
	if err != nil {
		if created {
			err = errors.Join(err, os.Remove(settings))
		}
		return Added{}, err
	}
	return Added{Folder: root, Settings: settings}, nil
}

func createSettings(ctx context.Context, path, registryFile string, t *template, root, baseRef string) error {
	if err := checkTemplate(t); err != nil {
		return fmt.Errorf("project template in %s: %w", registryFile, err)
	}
	if baseRef == "" {
		var err error
		if baseRef, err = originHead(ctx, root); err != nil {
			return fmt.Errorf("default branch of origin is unknown, pass --base-ref refs/...: %w", err)
		}
	}
	if _, _, err := source.ResolveRefSource(ctx, root, baseRef); err != nil {
		return fmt.Errorf("base ref %q does not resolve locally, pass --base-ref refs/...: %w", baseRef, err)
	}
	return writeJSON(path, struct {
		BaseRef  string          `json:"base_ref"`
		Semantic json.RawMessage `json:"semantic"`
		Storage  json.RawMessage `json:"storage"`
	}{baseRef, t.Semantic, t.Storage})
}

func checkTemplate(t *template) error {
	if t == nil {
		return fmt.Errorf("\"project\" is required for a new project")
	}
	if _, err := semantic.ParseProfile(t.Semantic); err != nil {
		return fmt.Errorf("semantic: %w", err)
	}
	var storage struct {
		Directory string `json:"directory"`
	}
	if err := json.Unmarshal(t.Storage, &storage); err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	if !filepath.IsAbs(storage.Directory) {
		return fmt.Errorf("storage directory must be absolute")
	}
	return nil
}

// originHead asks origin for its default branch; it does not fetch.
func originHead(ctx context.Context, root string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", root, "ls-remote", "--symref", "origin", "HEAD").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git ls-remote: %s: %w", strings.TrimSpace(string(exit.Stderr)), err)
		}
		return "", fmt.Errorf("git ls-remote: %w", err)
	}
	for line := range strings.Lines(string(out)) {
		if rest, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			branch, _, _ := strings.Cut(rest, "\t")
			return "refs/remotes/origin/" + branch, nil
		}
	}
	return "", fmt.Errorf("origin does not name a HEAD branch")
}

// Remove disconnects a folder. The folder may no longer exist.
func Remove(ctx context.Context, dir string) (Removed, error) {
	root, err := filepath.Abs(dir)
	if err != nil {
		return Removed{}, err
	}
	worktree := root
	if address, _, err := source.ResolveWorktreeSource(ctx, root); err == nil {
		worktree = address.Root
	}
	err = changeRegistry(ctx, func(r *registry) (bool, error) {
		if !slices.Contains(r.Folders, root) {
			root = worktree
		}
		i := slices.Index(r.Folders, root)
		if i < 0 {
			return false, fmt.Errorf("folder is not connected: %s", root)
		}
		r.Folders = slices.Delete(r.Folders, i, i+1)
		return true, nil
	})
	if err != nil {
		return Removed{}, err
	}
	return Removed{Folder: root}, nil
}
