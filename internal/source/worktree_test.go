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
		"web/a":         []byte("working"),
		"web/b\nnew":    []byte("rename"),
		"web/c":         []byte("cached"),
		"web/empty":     []byte(""),
		"web/new ":      []byte("new"),
		"web/unchanged": []byte("unchanged"),
	}
	if !reflect.DeepEqual(files, want) {
		t.Fatalf("working files=%v want=%v", files, want)
	}
	for _, path := range []string{"web/b\nold", "web/cached-ignored", "web/private", "web/binary", "web/large", "web/link"} {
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
}
