package index

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/graph"
)

func TestStoreLinkedWorktrees(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	first := filepath.Join(base, "first")
	second := filepath.Join(base, "second")
	if err := os.Mkdir(first, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(repo string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	run(first, "init", "-q")
	run(first, "config", "user.email", "test@example.invalid")
	run(first, "config", "user.name", "Test")
	if err := os.Mkdir(filepath.Join(first, "web"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first, "web", "app.go"), []byte("package web\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run(first, "add", ".")
	run(first, "commit", "-qm", "first")
	selected := run(first, "rev-parse", "HEAD")
	run(first, "worktree", "add", "-q", "--detach", second, selected)
	if err := os.WriteFile(filepath.Join(second, "web", "app.go"), []byte("package changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run(second, "add", ".")
	run(second, "commit", "-qm", "second")
	head := run(second, "rev-parse", "HEAD")
	if head == selected {
		t.Fatal("worktrees have the same HEAD")
	}

	cbm := filepath.Join(base, "cbm")
	script := `#!/bin/sh
case "$3" in
  index_repository)
    test "$(cat "$5/app.go")" = "package web" || exit 1
    printf '%s\n' '{"project":"fixture"}'
    ;;
  query_graph)
    case "$*" in
      *DEFINES*) printf '%s\n' '{"rows":[["app.go","Run","3","Function"]],"has_more":false}' ;;
      *"MATCH (f:File)"*) printf '%s\n' '{"rows":[["app.go"]],"has_more":false}' ;;
      *) printf '%s\n' '{"rows":[],"has_more":false}' ;;
    esac
    ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(cbm, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cwd1 := t.TempDir()
	cwd2 := t.TempDir()
	t.Chdir(cwd1)
	config, err := ConfigPath(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	otherConfig, err := ConfigPath(ctx, second)
	if err != nil || otherConfig != config {
		t.Fatalf("config path=%q want=%q err=%v", otherConfig, config, err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(base, "data")
	if err := os.WriteFile(config, []byte(`{"source_root":"web"}`), 0600); err != nil {
		t.Fatal(err)
	}
	unconfigured, err := Open(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if path, days, err := unconfigured.Storage(); err != nil || path != "" || days != 0 {
		t.Fatalf("missing storage: path=%q days=%d err=%v", path, days, err)
	}
	if err := os.WriteFile(config, []byte(fmt.Sprintf(`{"source_root":"web/.","exclude":["web/z","web/gen/.","web/z"],"max_file_bytes":262144,"storage":{"directory":%q}}`, dataDir)), 0600); err != nil {
		t.Fatal(err)
	}
	builder, err := Open(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if profile, err := builder.SemanticProfile(); err != nil || profile != nil {
		t.Fatalf("missing profile: %#v, %v", profile, err)
	}
	path, days, err := builder.Storage()
	wantPath := filepath.Join(dataDir, strings.TrimSuffix(filepath.Base(config), ".json")+".sqlite")
	if err != nil || path != wantPath || days != 7 {
		t.Fatalf("default storage: path=%q days=%d err=%v", path, days, err)
	}
	sha, err := builder.Build(ctx, "", cbm)
	if err != nil || sha != selected {
		t.Fatalf("Build: sha=%q err=%v", sha, err)
	}
	if err := os.WriteFile(config, []byte(fmt.Sprintf(`{"source_root":"web","exclude":["web/gen","web/z"],"semantic":{"embedder":{"provider":"local","dimensions":64}},"storage":{"directory":%q,"cache_days":12}}`, dataDir)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd2)
	reader, err := Open(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := reader.SemanticProfile()
	if err != nil || profile == nil || profile.Contract.Embedder.Dimensions != 64 {
		t.Fatalf("profile: %#v, %v", profile, err)
	}
	if path, days, err := reader.Storage(); err != nil || path != wantPath || days != 12 {
		t.Fatalf("linked storage: path=%q days=%d err=%v", path, days, err)
	}
	if path, days, err := builder.Storage(); err != nil || path != wantPath || days != 7 {
		t.Fatalf("storage was reread: path=%q days=%d err=%v", path, days, err)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("storage directory created or inaccessible: %v", err)
	}
	sha, got, err := reader.Read(ctx, selected)
	want := &graph.Graph{
		Nodes: []graph.Node{
			{File: "web/app.go", Type: "file"},
			{File: "web/app.go", Name: "Run", Type: "function", Line: 3},
		},
		Edges: []graph.Edge{{From: 0, To: 1, Kind: "contains"}},
	}
	if err != nil || sha != selected || !reflect.DeepEqual(got, want) {
		t.Fatalf("Read selected: sha=%q graph=%+v err=%v", sha, got, err)
	}
	if err := os.WriteFile(config, []byte(fmt.Sprintf(`{"source_root":"web","exclude":["web/gen","web/z"],"semantic":{"embedder":{"provider":"local","dimensions":0}},"storage":{"directory":%q}}`, dataDir)), 0600); err != nil {
		t.Fatal(err)
	}
	invalid, err := Open(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invalid.SemanticProfile(); err == nil {
		t.Fatal("invalid semantic profile accepted")
	}
	if path, days, err := invalid.Storage(); err != nil || path != wantPath || days != 7 {
		t.Fatalf("storage with invalid profile: path=%q days=%d err=%v", path, days, err)
	}
	if _, err := reader.SemanticProfile(); err != nil {
		t.Fatalf("profile was reread: %v", err)
	}
	sha, got, err = invalid.Read(ctx, selected)
	if err != nil || sha != selected || !reflect.DeepEqual(got, want) {
		t.Fatalf("Read with invalid profile: sha=%q graph=%+v err=%v", sha, got, err)
	}
	for _, storage := range []string{
		`{"directory":"relative"}`,
		`{"directory":` + fmt.Sprintf("%q", dataDir) + `,"cache_day":7}`,
		`{"directory":` + fmt.Sprintf("%q", dataDir) + `,"cache_days":0}`,
		`{"directory":` + fmt.Sprintf("%q", dataDir) + `,"cache_days":-1}`,
		`{"directory":` + fmt.Sprintf("%q", dataDir) + `,"cache_days":1.5}`,
		`{"directory":` + fmt.Sprintf("%q", dataDir) + `,"cache_days":null}`,
		`null`,
	} {
		settings := fmt.Sprintf(`{"source_root":"web","exclude":["web/gen","web/z"],"storage":%s}`, storage)
		if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
			t.Fatal(err)
		}
		broken, err := Open(ctx, second)
		if err != nil {
			t.Fatalf("open with storage %s: %v", storage, err)
		}
		if _, _, err := broken.Storage(); err == nil {
			t.Fatalf("invalid storage accepted: %s", storage)
		}
		sha, got, err := broken.Read(ctx, selected)
		if err != nil || sha != selected || !reflect.DeepEqual(got, want) {
			t.Fatalf("Read with storage %s: sha=%q graph=%+v err=%v", storage, sha, got, err)
		}
	}
	for _, settings := range []string{
		`{"source_root":"web","exclude":["web/gen"]}`,
		`{"source_root":"web","exclude":["web/gen","web/z"],"max_file_bytes":262143}`,
	} {
		if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
			t.Fatal(err)
		}
		different, err := Open(ctx, second)
		if err != nil {
			t.Fatal(err)
		}
		sha, got, err := different.Read(ctx, selected)
		if err != nil || sha != selected || got != nil {
			t.Fatalf("different selection %s: sha=%q graph=%+v err=%v", settings, sha, got, err)
		}
	}
	sha, got, err = reader.Read(ctx, "")
	if err != nil || sha != head || got != nil {
		t.Fatalf("Read HEAD: sha=%q graph=%+v err=%v", sha, got, err)
	}
	if err := os.WriteFile(config, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	sha, got, err = reader.Read(ctx, selected)
	if err != nil || sha != selected || !reflect.DeepEqual(got, want) {
		t.Fatalf("open project settings changed: sha=%q graph=%+v err=%v", sha, got, err)
	}
	otherRoot, err := Open(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	sha, got, err = otherRoot.Read(ctx, selected)
	if err != nil || sha != selected || got != nil {
		t.Fatalf("Read different root: sha=%q graph=%+v err=%v", sha, got, err)
	}
}

func TestSelectionSettingsErrors(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := filepath.Join(base, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	ctx := context.Background()
	path, err := ConfigPath(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, settings := range []string{
		`{"max_file_bytes":0}`, `{"max_file_bytes":-1}`, `{"max_file_bytes":1.5}`,
		`{"max_file_bytes":null}`, `{"max_file_bytes":"42"}`,
		`{"source_root":"web/app","exclude":["web"]}`,
		`{"exclude":["../outside"]}`, `{"exclude":[""]}`,
	} {
		if err := os.WriteFile(path, []byte(settings), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(ctx, repo); err == nil {
			t.Errorf("invalid settings accepted: %s", settings)
		}
	}
}

func TestProjectSettingsErrors(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := filepath.Join(base, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	ctx := context.Background()
	path, err := ConfigPath(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	store, err := Open(ctx, repo)
	if err != nil || store.SourceRoot != "." {
		t.Fatalf("missing settings: %+v, %v", store, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"source_root":""}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, repo); err == nil {
		t.Fatal("empty source root accepted")
	}
	for _, settings := range []string{`{"sourceroot":"web"}`, `{} {}`, `{} true`} {
		if err := os.WriteFile(path, []byte(settings), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(ctx, repo); err == nil {
			t.Fatalf("invalid settings accepted: %s", settings)
		}
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfigPath(ctx, repo); err != nil {
		t.Fatalf("config path with invalid JSON: %v", err)
	}
	if _, err := Open(ctx, repo); err == nil {
		t.Fatal("invalid settings accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, repo); err == nil {
		t.Fatal("unreadable settings accepted")
	}
}
