package source

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWithCommitUsesSelectedTree(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q")
	run("config", "user.email", "test@example.invalid")
	run("config", "user.name", "Test")
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("web/app.go", "old")
	write("web/.secret", "secret")
	write("web/node_modules/pkg", "module")
	write("web/second file.go", "second blob")
	write(".private/ordinary.go", "private")
	if err := os.Symlink("app.go", filepath.Join(repo, "web/link")); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "first")
	selected := run("rev-parse", "HEAD")
	write("web/app.go", "checkout edit")
	write("web/other.go", "new")
	run("add", ".")
	run("commit", "-qm", "second")
	err := WithCommit(context.Background(), repo, selected, "web", func(root, prefix, sha string) error {
		if sha != selected || prefix != "web/" {
			t.Fatalf("sha=%s prefix=%q", sha, prefix)
		}
		b, err := os.ReadFile(filepath.Join(root, "app.go"))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != "old" {
			t.Fatalf("content %q", b)
		}
		if _, err := os.Stat(filepath.Join(root, ".secret")); !os.IsNotExist(err) {
			t.Fatal("secret materialized")
		}
		if _, err := os.Stat(filepath.Join(root, "node_modules")); !os.IsNotExist(err) {
			t.Fatal("node_modules materialized")
		}
		b, err = os.ReadFile(filepath.Join(root, "second file.go"))
		if err != nil || string(b) != "second blob" {
			t.Fatalf("second blob=%q err=%v", b, err)
		}
		if _, err := os.Lstat(filepath.Join(root, "link")); !os.IsNotExist(err) {
			t.Fatal("symlink materialized")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, sourceRoot := range []string{".private", "web/node_modules/pkg", "missing", "web/app.go", "web/link"} {
		called := false
		err := WithCommit(context.Background(), repo, selected, sourceRoot, func(string, string, string) error {
			called = true
			return nil
		})
		if err == nil || called {
			t.Fatalf("sourceRoot=%q err=%v callback=%v", sourceRoot, err, called)
		}
	}
}
