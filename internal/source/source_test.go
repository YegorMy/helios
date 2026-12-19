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

func TestWithCommitUsesSelectedTree(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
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
	write("web/gen/skip.go", "excluded")
	write("web/schema-old.ts", "excluded")
	write("web/generator.go", strings.Repeat("x", 8200))
	write("web/oversize.go", strings.Repeat("x", 8201))
	write("web/binary.dat", strings.Repeat("b", 100)+"\x00"+strings.Repeat("b", 8099))
	write("web/c-after.go", "after binary")
	write("web/late-nul.go", strings.Repeat("a", 8192)+"\x00")
	write("web/private-copy.go", "\xef\xbb\xbf  <!-- DEMO SESSION TOKEN -->\r\nplaceholder\r\n")
	literal := "\xef\xbb\xbfpackage demo\r\nvar marker = \"<!-- DEMO SESSION TOKEN -->\"\r\n"
	write("web/private-next.go", literal)
	write(".private/ordinary.go", "private")
	write("filtered/.hidden", "hidden")
	if err := os.Symlink("app.go", filepath.Join(repo, "web/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(repo, "links"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../web/app.go", filepath.Join(repo, "links/link")); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-qm", "first")
	selected := run("rev-parse", "HEAD")
	write("web/app.go", "checkout edit")
	write("web/other.go", "new")
	write("missing/new.go", "new directory")
	run("add", ".")
	run("commit", "-qm", "second")
	selection, err := Select("web", []string{"web/gen", "web/schema-old.ts"}, 8200)
	if err != nil {
		t.Fatal(err)
	}
	files := make(map[string][]byte)
	sha, err := ReadCommit(context.Background(), repo, selected, selection, func(path string, content []byte) error {
		files[path] = content
		return nil
	})
	if err != nil || sha != selected {
		t.Fatalf("ReadCommit sha=%q err=%v", sha, err)
	}
	err = WithCommit(context.Background(), repo, selected, selection, func(root, prefix, sha string) error {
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
		for _, name := range []string{"gen", "schema-old.ts", "oversize.go", "binary.dat", "private-copy.go"} {
			if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
				t.Fatalf("%s materialized: %v", name, err)
			}
		}
		for name, want := range map[string]string{"generator.go": strings.Repeat("x", 8200), "c-after.go": "after binary", "late-nul.go": strings.Repeat("a", 8192) + "\x00", "private-next.go": literal} {
			got, err := os.ReadFile(filepath.Join(root, name))
			if err != nil || string(got) != want {
				t.Fatalf("%s content mismatch: len=%d err=%v", name, len(got), err)
			}
		}
		graphFiles := make(map[string][]byte)
		err = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			graphFiles[prefix+filepath.ToSlash(rel)] = content
			return nil
		})
		if err != nil || !reflect.DeepEqual(files, graphFiles) {
			t.Fatalf("direct and graph files differ: direct=%d graph=%d err=%v", len(files), len(graphFiles), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop reading")
	calls := 0
	_, err = ReadCommit(context.Background(), repo, selected, selection, func(string, []byte) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("receiver err=%v calls=%d", err, calls)
	}
	_, _, err = listCommit(context.Background(), repo, "not-a-tree", selection)
	if err == nil || !strings.Contains(err.Error(), "not-a-tree") {
		t.Fatalf("ls-tree error missing stderr: %v", err)
	}
	for _, sourceRoot := range []string{"filtered", "links"} {
		selection, err := Select(sourceRoot, nil, DefaultMaxFileBytes)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		sha, err := ReadCommit(context.Background(), repo, selected, selection, func(string, []byte) error {
			count++
			return nil
		})
		if err != nil || sha != selected || count != 0 {
			t.Fatalf("sourceRoot=%q sha=%q count=%d err=%v", sourceRoot, sha, count, err)
		}
		err = WithCommit(context.Background(), repo, selected, selection, func(root, prefix, sha string) error {
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 0 || prefix != sourceRoot+"/" || sha != selected {
				t.Fatalf("root=%q entries=%v prefix=%q sha=%q err=%v", sourceRoot, entries, prefix, sha, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, sourceRoot := range []string{"missing", "web/app.go", "web/link"} {
		called := false
		selection, err := Select(sourceRoot, nil, DefaultMaxFileBytes)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ReadCommit(context.Background(), repo, selected, selection, func(string, []byte) error {
			t.Fatal("unexpected file")
			return nil
		}); err == nil {
			t.Fatalf("sourceRoot=%q: expected error", sourceRoot)
		}
		err = WithCommit(context.Background(), repo, selected, selection, func(string, string, string) error {
			called = true
			return nil
		})
		if err == nil || called {
			t.Fatalf("sourceRoot=%q err=%v callback=%v", sourceRoot, err, called)
		}
	}
}

func TestPrivateDocument(t *testing.T) {
	tests := []struct {
		name    string
		content string
		private bool
	}{
		{"late marker", strings.Repeat("x", 8192) + "\n  # DEMO PRIVATE DELIVERY\r\n", true},
		{"html marker with BOM", "\xef\xbb\xbf  <!-- DEMO SESSION TOKEN -->\r\n", true},
		{"string literal", "var marker = \"<!-- DEMO SESSION TOKEN -->\"\n", false},
		{"session project", "\xef\xbb\xbf{\n  \"session_token\": \"placeholder\", \"project_path\": \"sample\"\n}", true},
		{"session agent", `{"session_token":"placeholder","agent_id":"demo","role":"worker"}`, true},
		{"task delivery", `{"task":{},"checkout":{},"session":{"token":"placeholder"}}`, true},
		{"ordinary json", `{"session":{"token":"placeholder"}}`, false},
		{"empty session token", `{"session_token":"","project_path":"sample"}`, false},
		{"embedded json", `var x = {"session_token":"placeholder","project_path":"sample"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := privateDocument([]byte(tt.content)); got != tt.private {
				t.Errorf("privateDocument() = %v, want %v", got, tt.private)
			}
		})
	}
}

func TestSelectPolicy(t *testing.T) {
	selection, err := Select("web/.", []string{"web/z", "web/a/.", "web/z"}, 42)
	if err != nil || selection.SourceRoot != "web" || strings.Join(selection.Exclude, ",") != "web/a,web/z" || selection.MaxFileBytes != 42 {
		t.Fatalf("selection=%+v err=%v", selection, err)
	}
	for _, exclude := range [][]string{{""}, {"../outside"}, {"/absolute"}, {"."}, {"web"}, {"web/.."}} {
		if _, err := Select("web/app", exclude, 1); err == nil {
			t.Errorf("accepted exclude %q", exclude)
		}
	}
	if _, err := Select("web", nil, 0); err == nil {
		t.Error("accepted zero limit")
	}
}

func TestSelectRoot(t *testing.T) {
	for input, want := range map[string]string{".": ".", "web": "web", "web/.": "web"} {
		got, err := SelectRoot(input)
		if err != nil || got != want {
			t.Errorf("SelectRoot(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"", "..", "../web", "/web", ".private", "web/node_modules/pkg"} {
		if got, err := SelectRoot(input); err == nil {
			t.Errorf("SelectRoot(%q) = %q, want error", input, got)
		}
	}
}

func TestWithCommitEmptyRoot(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.invalid"},
		{"config", "user.name", "Test"},
		{"commit", "--allow-empty", "-qm", "empty"},
	} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
	}
	called := false
	selection, err := Select(".", nil, DefaultMaxFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := ReadCommit(context.Background(), repo, "", selection, func(string, []byte) error {
		t.Fatal("unexpected file")
		return nil
	})
	if err != nil || resolved == "" {
		t.Fatalf("ReadCommit sha=%q err=%v", resolved, err)
	}
	err = WithCommit(context.Background(), repo, "", selection, func(root, prefix, sha string) error {
		called = true
		entries, err := os.ReadDir(root)
		if err != nil || len(entries) != 0 || prefix != "" || sha != resolved {
			t.Fatalf("entries=%v prefix=%q sha=%q err=%v", entries, prefix, sha, err)
		}
		return nil
	})
	if err != nil || !called {
		t.Fatalf("err=%v callback=%v", err, called)
	}
}
