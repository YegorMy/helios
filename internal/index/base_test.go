package index

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBaseGraphFromConfiguredRef(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	first, second := filepath.Join(base, "first"), filepath.Join(base, "second")
	if err := os.Mkdir(first, 0700); err != nil {
		t.Fatal(err)
	}
	run := func(repo string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return string(out)
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run(first, "init", "-q")
	run(first, "config", "user.email", "test@example.invalid")
	run(first, "config", "user.name", "Test")
	run(first, "checkout", "-qb", "base")
	if err := os.Mkdir(filepath.Join(first, "web"), 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(first, "web", "app.go"), "package baseA\n")
	write(filepath.Join(first, "web", "excluded.go"), "package excluded\n")
	run(first, "add", ".")
	run(first, "commit", "-qm", "A")
	run(first, "worktree", "add", "-q", "--detach", second, "HEAD")
	write(filepath.Join(second, "web", "app.go"), "package otherB\n")
	run(second, "add", ".")
	run(second, "commit", "-qm", "B")
	headB := run(second, "rev-parse", "HEAD")
	write(filepath.Join(second, "web", "app.go"), "package dirty\n")

	ctx := context.Background()
	config, err := ConfigPath(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	unconfigured, err := Open(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	if sha, err := unconfigured.ResolveBase(ctx); err != nil || sha != "" {
		t.Fatalf("unconfigured base: %q, %v", sha, err)
	}
	if result, err := unconfigured.UpdateBase(ctx, "", nil); err != nil || result.Target != "" || result.Graph.Updated {
		t.Fatalf("unconfigured update: result=%+v err=%v", result, err)
	}
	write(config, `{"source_root":"web","exclude":["web/excluded.go"],"base_ref":"refs/heads/base"}`)
	store, err := Open(ctx, second)
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(base, "indexed")
	cbm := filepath.Join(base, "cbm")
	script := fmt.Sprintf(`#!/bin/sh
case "$3" in
  index_repository)
    test ! -e "$5/excluded.go" || exit 1
    cat "$5/app.go" >> %q || exit 1
    printf '%%s\n' '{"project":"fixture"}'
    ;;
  query_graph)
    case "$*" in
      *"MATCH (f:File)"*) printf '%%s\n' '{"rows":[["app.go"]],"has_more":false}' ;;
      *) printf '%%s\n' '{"rows":[],"has_more":false}' ;;
    esac
    ;;
  *) exit 1 ;;
esac
`, log)
	if err := os.WriteFile(cbm, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	shaA, err := store.ResolveBase(ctx)
	if err != nil || shaA+"\n" != run(first, "rev-parse", "HEAD") {
		t.Fatalf("resolve A: %q, %v", shaA, err)
	}
	if result, err := store.UpdateBase(ctx, cbm, nil); err != nil || result.Target != shaA || result.Graph.Err != nil || !result.Graph.Updated {
		t.Fatalf("build A: %+v, %v", result, err)
	}
	write(filepath.Join(first, "web", "app.go"), "package baseC\n")
	run(first, "add", ".")
	run(first, "commit", "-qm", "C")
	if got := run(second, "rev-parse", "HEAD"); got != headB {
		t.Fatalf("B moved: %q != %q", got, headB)
	}
	shaC, err := store.ResolveBase(ctx)
	if err != nil || shaC == shaA || shaC+"\n" != run(first, "rev-parse", "HEAD") {
		t.Fatalf("resolve C: %q, %v", shaC, err)
	}
	if err := os.Rename(second, second+"-unavailable"); err != nil {
		t.Fatal(err)
	}
	if result, err := store.UpdateBase(ctx, cbm, nil); err != nil || result.Target != shaC || result.Graph.Err != nil || !result.Graph.Updated {
		t.Fatalf("build C without checkout: %+v, %v", result, err)
	}
	data, err := os.ReadFile(log)
	if err != nil || string(data) != "package baseA\npackage baseC\n" {
		t.Fatalf("CBM bytes: %q, %v", data, err)
	}
	// A cached graph need not be read or parsed to avoid rebuilding.
	write(store.path(shaC), "not JSON")
	if result, err := store.UpdateBase(ctx, cbm, nil); err != nil || result.Target != shaC || result.Graph.Err != nil || result.Graph.Updated {
		t.Fatalf("repeat C: %+v, %v", result, err)
	}
	data, err = os.ReadFile(log)
	if err != nil || string(data) != "package baseA\npackage baseC\n" {
		t.Fatalf("CBM repeated: %q, %v", data, err)
	}
	blocked := store
	blocked.Dir = log
	if result, err := blocked.UpdateBase(ctx, cbm, nil); err != nil || result.Graph.Err == nil || result.Graph.Updated {
		t.Fatalf("stat error hidden: %+v, %v", result, err)
	}
	write(config, `{"base_ref":"refs/heads/missing"}`)
	missing, err := Open(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if sha, err := missing.ResolveBase(ctx); err == nil || sha != "" {
		t.Fatalf("missing ref: %q, %v", sha, err)
	}
	write(config, `{"base_ref":"base"}`)
	invalid, err := Open(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if sha, err := invalid.ResolveBase(ctx); err == nil || sha != "" {
		t.Fatalf("short ref: %q, %v", sha, err)
	}
}
