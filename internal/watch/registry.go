// Package watch keeps the folder registry and runs the background watch service.
package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/YegorMy/helios/internal/filelock"
)

const defaultInterval = "1m"

type registry struct {
	Interval string    `json:"interval,omitempty"`
	Project  *template `json:"project,omitempty"`
	// Prices maps an embedder model to US dollars per million tokens.
	Prices  map[string]float64 `json:"usd_per_million_tokens,omitempty"`
	Folders []string           `json:"folders"`
}

// template holds the settings of a new project.
type template struct {
	Semantic json.RawMessage `json:"semantic"`
	Storage  json.RawMessage `json:"storage"`
}

func (r registry) interval() (time.Duration, error) {
	text := r.Interval
	if text == "" {
		text = defaultInterval
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("interval: %w", err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("interval must be positive")
	}
	return d, nil
}

// cost reports false when the model has no price.
func (r registry) cost(model string, tokens int) (float64, bool) {
	price, ok := r.Prices[model]
	return float64(tokens) * price / 1e6, ok && model != ""
}

func registryPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("config directory: %w", err)
	}
	return filepath.Join(dir, "helios", "watch.json"), nil
}

// loadRegistry returns an empty registry when the file does not exist.
func loadRegistry() (registry, string, error) {
	var r registry
	path, err := registryPath()
	if err != nil {
		return r, "", err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return r, path, nil
	}
	if err != nil {
		return r, path, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&r); err == nil {
		if err = decoder.Decode(&struct{}{}); err == io.EOF {
			_, err = r.interval()
		} else if err == nil {
			err = fmt.Errorf("multiple JSON values")
		}
	}
	if err != nil {
		return registry{}, path, fmt.Errorf("parse %s: %w", path, err)
	}
	return r, path, nil
}

// changeRegistry rereads the registry and saves a change under a lock shared by all processes.
func changeRegistry(ctx context.Context, change func(*registry) (bool, error)) error {
	path, err := registryPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	lock, err := filelock.Lock(ctx, path+".lock")
	if err != nil {
		return fmt.Errorf("lock %s: %w", path, err)
	}
	defer lock.Close()
	r, _, err := loadRegistry()
	if err != nil {
		return err
	}
	changed, err := change(&r)
	if err != nil || !changed {
		return err
	}
	return writeJSON(path, r)
}

// writeJSON replaces path through a temporary file in the same directory.
func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(append(data, '\n'))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
