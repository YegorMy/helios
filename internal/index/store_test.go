package index

import (
	"context"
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
	first := filepath.Join(base, "first")
	second := filepath.Join(base, "second")
	data := filepath.Join(base, "data")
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
	builder := Store{Repo: first, SourceRoot: "web/.", Dir: data}
	sha, err := builder.Build(ctx, "", cbm)
	if err != nil || sha != selected {
		t.Fatalf("Build: sha=%q err=%v", sha, err)
	}
	rootPath, err := (Store{Repo: first, SourceRoot: ".", Dir: data}).path(ctx, selected)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd2)
	reader := Store{Repo: second, SourceRoot: "web", Dir: data}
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
	sha, got, err = reader.Read(ctx, "")
	if err != nil || sha != head || got != nil {
		t.Fatalf("Read HEAD: sha=%q graph=%+v err=%v", sha, got, err)
	}
	otherRootPath, err := (Store{Repo: second, SourceRoot: ".", Dir: data}).path(ctx, selected)
	if err != nil || otherRootPath != rootPath {
		t.Fatalf("root path=%q want=%q err=%v", otherRootPath, rootPath, err)
	}
	sha, got, err = (Store{Repo: second, SourceRoot: ".", Dir: data}).Read(ctx, selected)
	if err != nil || sha != selected || got != nil {
		t.Fatalf("Read different root: sha=%q graph=%+v err=%v", sha, got, err)
	}
}
