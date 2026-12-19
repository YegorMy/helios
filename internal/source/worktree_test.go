package source

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadWorktree(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	write := func(path, content string) {
		t.Helper()
		path = filepath.Join(repo, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q")
	run("config", "user.email", "test@example.invalid")
	run("config", "user.name", "Test")
	write(".gitignore", "web/ignored\nweb/cached-ignored\n")
	write("web/a", "first")
	write("web/b\nold", "rename")
	write("web/c", "cached")
	write("web/cached-ignored", "tracked ignored")
	write("web/private", "ordinary")
	write("web/binary", "ordinary")
	write("web/large", "ordinary")
	write("web/link", "ordinary")
	write("web/missing", "ordinary")
	write("web/folder/file", "old")
	write("web/target/file", "target")
	write("web/unchanged", "unchanged")
	write("web/excluded/file", "old")
	write("outside", "old")
	run("add", ".")
	run("add", "-f", "web/cached-ignored")
	run("commit", "-qm", "first")
	write("web/a", "staged")
	run("add", "web/a")
	write("web/a", "working")
	run("mv", "web/b\nold", "web/b\nnew")
	run("rm", "--cached", "-q", "web/c", "web/cached-ignored")
	write("web/new ", "new")
	write("web/empty", "")
	write("web/ignored", "ignored")
	write("web/private", "# DEMO PRIVATE DELIVERY\n")
	write("web/binary", "binary\x00data")
	write("web/large", strings.Repeat("x", 65))
	write("web/excluded/file", "new")
	write("outside", "new")
	if err := os.Remove(filepath.Join(repo, "web/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("unchanged", filepath.Join(repo, "web/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "web/missing")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "web/folder/file")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repo, "web/folder")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(repo, "web/folder")); err != nil {
		t.Fatal(err)
	}
	selection, err := Select("web", []string{"web/excluded"}, 64)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	files := map[string][]byte{}
	_, err = ReadCommit(ctx, repo, "HEAD", selection, func(path string, content []byte) error {
		files[path] = content
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	changes := map[string]Change{}
	err = ReadWorktree(ctx, repo, selection, func(change Change) error {
		if _, exists := changes[change.Path]; exists {
			t.Fatalf("duplicate change for %q", change.Path)
		}
		changes[change.Path] = change
		if change.Deleted {
			delete(files, change.Path)
		} else {
			files[change.Path] = change.Content
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{
		"web/a":           []byte("working"),
		"web/b\nnew":      []byte("rename"),
		"web/c":           []byte("cached"),
		"web/empty":       []byte(""),
		"web/new ":        []byte("new"),
		"web/target/file": []byte("target"),
		"web/unchanged":   []byte("unchanged"),
	}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("working files=%v want=%v", files, want)
	}
	for _, path := range []string{"web/b\nold", "web/cached-ignored", "web/private", "web/binary", "web/large", "web/link", "web/missing", "web/folder/file"} {
		if change, ok := changes[path]; !ok || !change.Deleted {
			t.Errorf("missing deletion for %q: %+v", path, change)
		}
	}
	for _, path := range []string{"web/unchanged", "web/ignored", "web/excluded/file", "outside"} {
		if _, exists := changes[path]; exists {
			t.Errorf("unexpected change for %q", path)
		}
	}
	stop := errors.New("stop")
	calls := 0
	err = ReadWorktree(ctx, repo, selection, func(Change) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("receiver err=%v calls=%d", err, calls)
	}
	linkRoot, err := Select("web/link", nil, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := ReadWorktree(ctx, repo, linkRoot, func(Change) error {
		t.Fatal("unexpected change")
		return nil
	}); err == nil {
		t.Fatal("expected error for symlink root")
	}
	missingRoot, err := Select("missing", nil, 64)
	if err != nil {
		t.Fatal(err)
	}
	if err := ReadWorktree(ctx, repo, missingRoot, func(Change) error {
		t.Fatal("unexpected change")
		return nil
	}); err == nil {
		t.Fatal("expected error for missing root")
	}
}

func TestReadWorktreeModifyDeleteConflict(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q")
	run("config", "user.email", "test@example.invalid")
	run("config", "user.name", "Test")
	write("p.go", "base p")
	write("q.go", "base q")
	run("add", ".")
	run("commit", "-qm", "base")
	run("checkout", "-qb", "first")
	write("p.go", "changed p")
	run("rm", "-q", "q.go")
	run("add", "p.go")
	run("commit", "-qm", "first")
	run("checkout", "-qb", "second", "HEAD^")
	run("rm", "-q", "p.go")
	write("q.go", "changed q")
	run("add", "q.go")
	run("commit", "-qm", "second")
	cmd := exec.Command("git", "-C", repo, "merge", "first")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("expected merge conflict: %s", out)
	} else if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		t.Fatalf("git merge: %s: %v", out, err)
	}
	selection, err := Select(".", nil, 64)
	if err != nil {
		t.Fatal(err)
	}
	changes := map[string]Change{}
	err = ReadWorktree(context.Background(), repo, selection, func(change Change) error {
		if _, exists := changes[change.Path]; exists {
			t.Fatalf("duplicate change for %q", change.Path)
		}
		changes[change.Path] = change
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Change{
		"p.go": {Path: "p.go", Content: []byte("changed p")},
		"q.go": {Path: "q.go", Content: []byte("changed q")},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Fatalf("changes=%v want=%v", changes, want)
	}
}
