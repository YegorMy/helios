package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

func TestCleanup(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-qm", "initial")
	ctx := context.Background()
	invoke := func(execute bool) (string, error) {
		t.Helper()
		args := []string{"cleanup", "--repo", repo}
		if execute {
			args = append(args, "--execute")
		}
		var out bytes.Buffer
		err := run(ctx, args, strings.NewReader(""), &out)
		return out.String(), err
	}
	if out, err := invoke(false); err == nil || !strings.Contains(err.Error(), "storage is not configured") || out != "" {
		t.Fatalf("missing settings: output=%q err=%v", out, err)
	}
	config, err := index.ConfigPath(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(root, "storage")
	if err := os.Mkdir(dataDir, 0700); err != nil {
		t.Fatal(err)
	}
	setDays := func(days int) {
		t.Helper()
		settings := fmt.Sprintf(`{"storage":{"directory":%q,"cache_days":%d}}`, dataDir, days)
		if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
			t.Fatal(err)
		}
	}
	setDays(7)
	store, err := index.Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	path, _, err := store.Storage()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := invoke(false); err == nil || !strings.Contains(err.Error(), "open storage") || out != "" {
		t.Fatalf("missing file: output=%q err=%v", out, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("missing storage created: %v", err)
	}
	address, version, err := source.ResolveCommitSource(ctx, repo, git("rev-parse", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := catalog.Create(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	contract := semantic.Contract{Embedder: semantic.EmbedderOptions{Protocol: "fixture", Model: "one", Dimensions: 2}}
	var key semantic.Key
	key[0] = 1
	base := catalog.Base{View: catalog.View{Contract: contract, Version: version}, Files: []catalog.File{{Path: "base", Digest: "base"}}}
	result := semantic.Result{NewVectors: []semantic.Vector{{Key: key, Values: []float32{1, 2}}}, Occurrences: []semantic.Occurrence{{Path: "base", Key: key}}}
	if err := c.SaveBase(ctx, base, result); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().AddDate(0, 0, -3)
	delta := catalog.Delta{View: catalog.View{Contract: contract, Version: version}, Changes: []catalog.Change{{Path: "delta", Digest: "delta"}}}
	if err := c.SaveDelta(ctx, address.String(), catalog.Retention{CacheAt: &old}, delta, semantic.Result{Occurrences: []semantic.Occurrence{{Path: "delta", Key: key}}}); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	type response struct {
		Executed bool                  `json:"executed"`
		Plan     index.MaintenancePlan `json:"plan"`
	}
	read := func(execute bool) response {
		t.Helper()
		out, err := invoke(execute)
		if err != nil {
			t.Fatal(err)
		}
		var result response
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("JSON %q: %v", out, err)
		}
		t.Logf("cleanup JSON: %s", strings.TrimSpace(out))
		return result
	}
	fresh := read(false)
	if fresh.Executed || fresh.Plan.Remove != (index.MaintenanceCounts{}) || fresh.Plan.Remaining != (index.MaintenanceCounts{Snapshots: 2, Occurrences: 2}) {
		t.Fatalf("seven days: %+v", fresh)
	}
	setDays(2)
	preview := read(false)
	if preview.Executed || preview.Plan.Remove != (index.MaintenanceCounts{Snapshots: 1, Occurrences: 1}) || preview.Plan.Remaining != (index.MaintenanceCounts{Snapshots: 1, Occurrences: 1}) {
		t.Fatalf("preview: %+v", preview)
	}
	if len(preview.Plan.Views) != 2 {
		t.Fatalf("views: %+v", preview.Plan.Views)
	}
	var found bool
	for _, view := range preview.Plan.Views {
		if view.Name == address.String() {
			found = view.FamilyID == contract.ID() && view.Removed && view.RemoveCache && view.ReleasedOccurrences == 1 && reflect.DeepEqual(view.Reasons, []index.MaintenanceReason{index.CacheExpired})
		}
	}
	if !found {
		t.Fatalf("missing expired view: %+v", preview.Plan.Views)
	}
	applied := read(true)
	if !applied.Executed || !reflect.DeepEqual(applied.Plan, preview.Plan) {
		t.Fatalf("applied plan differs: preview=%+v applied=%+v", preview, applied)
	}
	remaining := read(false)
	if remaining.Executed || remaining.Plan.Remove != (index.MaintenanceCounts{}) || remaining.Plan.Remaining != preview.Plan.Remaining || len(remaining.Plan.Views) != 1 || remaining.Plan.Views[0].Name != "" {
		t.Fatalf("remaining: %+v", remaining)
	}
}
