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

func TestReadDelta(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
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
	write("web/unchanged", "unchanged")
	write("web/old\nname", "rename")
	write("web/private", "ordinary")
	write("web/binary", "ordinary")
	write("web/large", "ordinary")
	write("web/link", "ordinary")
	write("web/excluded/file", "old")
	write("outside", "old")
	run("add", ".")
	run("commit", "-qm", "first")
	old := run("rev-parse", "HEAD")
	run("mv", "web/old\nname", "web/new\nname")
	write("web/private", "# DEMO PRIVATE DELIVERY\n")
	write("web/binary", "binary\x00data")
	write("web/large", strings.Repeat("x", 65))
	write("web/empty", "")
	write("web/excluded/file", "new")
	write("outside", "new")
	if err := os.Remove(filepath.Join(repo, "web/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("unchanged", filepath.Join(repo, "web/link")); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "second")
	head := run("rev-parse", "HEAD")
	selection, err := Select("web", []string{"web/excluded"}, 64)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	files := map[string][]byte{}
	_, err = ReadCommit(ctx, repo, old, selection, func(path string, content []byte) error {
		files[path] = content
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	changes := map[string]Change{}
	sha, err := ReadDelta(ctx, repo, old, "HEAD", selection, func(change Change) error {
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
	if err != nil || sha != head {
		t.Fatalf("sha=%q err=%v", sha, err)
	}
	want := map[string][]byte{}
	_, err = ReadCommit(ctx, repo, head, selection, func(path string, content []byte) error {
		want[path] = content
		return nil
	})
	if err != nil || !reflect.DeepEqual(files, want) {
		t.Fatalf("delta=%v full=%v err=%v", files, want, err)
	}
	for _, path := range []string{"web/old\nname", "web/private", "web/binary", "web/large", "web/link"} {
		if !changes[path].Deleted {
			t.Errorf("missing deletion for %q", path)
		}
		if _, exists := files[path]; exists {
			t.Errorf("old content remains at %q", path)
		}
	}
	for _, path := range []string{"web/unchanged", "web/excluded/file", "outside"} {
		if _, exists := changes[path]; exists {
			t.Errorf("unexpected change for %q", path)
		}
	}
	if empty, ok := changes["web/empty"]; !ok || empty.Deleted || len(empty.Content) != 0 {
		t.Errorf("empty file change = %+v", empty)
	}
	stop := errors.New("stop")
	calls := 0
	_, err = ReadDelta(ctx, repo, old, head, selection, func(Change) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("receiver err=%v calls=%d", err, calls)
	}
	missing, err := Select("web/unchanged", nil, 64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDelta(ctx, repo, old, head, missing, func(Change) error {
		t.Fatal("unexpected change")
		return nil
	}); err == nil {
		t.Fatal("expected error for non-directory root")
	}
}
