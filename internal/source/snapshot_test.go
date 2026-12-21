package source

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAncestorFilesOnlyInExtendedSelection(t *testing.T) {
	repo, run, write := gitRepo(t)
	write("web/src/main.ts", "source")
	write("web/tsconfig.json", "base")
	write("web/package.json", "excluded")
	write("web/other.ts", "sibling")
	write("package.json", "root")
	run("add", ".")
	run("commit", "-qm", "base")
	sha := run("rev-parse", "HEAD")
	ctx := context.Background()
	sel, err := Select("web/src", []string{"web/package.json"}, 64)
	if err != nil {
		t.Fatal(err)
	}
	extended := sel.WithAncestorFiles("tsconfig.json", "package.json")
	check := func(s Selection, tree *Worktree, want map[string][]byte) {
		t.Helper()
		got, err := ReadSnapshot(ctx, repo, sha, s, tree)
		if err != nil || !reflect.DeepEqual(got.Files, want) {
			t.Fatalf("files=%q err=%v", got.Files, err)
		}
	}
	want := map[string][]byte{"web/src/main.ts": []byte("source")}
	check(sel, nil, want)
	want["package.json"] = []byte("root")
	want["web/tsconfig.json"] = []byte("base")
	write("web/tsconfig.json", "edited")
	write("tsconfig.json", "new")
	run("rm", "-q", "package.json")
	check(extended, nil, want)
	tree, err := ScanWorktree(ctx, repo, extended)
	if err != nil {
		t.Fatal(err)
	}
	delete(want, "package.json")
	want["web/tsconfig.json"] = []byte("edited")
	want["tsconfig.json"] = []byte("new")
	check(extended, &tree, want)
}

func TestReadSnapshotFinalState(t *testing.T) {
	repo, run, write := gitRepo(t)
	write("src/keep", "base")
	write("src/removed", "base")
	write("src/returned", "base")
	write("src/large", strings.Repeat("x", 65))
	write("src/small", "small")
	write("src/private", "# DEMO SESSION TOKEN\n")
	write("src/public", "public")
	write("src/.hidden", "hidden")
	write("src/excluded/deleted", "excluded")
	write("src/excluded/changed", "excluded")
	write("outside", "outside")
	run("add", ".")
	run("commit", "-qm", "base")
	sha := run("rev-parse", "HEAD")
	selection, err := Select("src", []string{"src/excluded"}, 64)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	base, err := ReadSnapshot(ctx, repo, sha, selection, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantSkipped := map[string]string{
		"src/.hidden": "path", "src/excluded/deleted": "path", "src/excluded/changed": "path",
		"src/large": "size", "src/private": "content",
	}
	if !reflect.DeepEqual(base.Skipped, wantSkipped) {
		t.Fatalf("base skipped=%v", base.Skipped)
	}
	run("rm", "-q", "src/removed", "src/returned", "src/excluded/deleted")
	write("src/returned", "returned")
	write("src/large", "now small")
	write("src/small", strings.Repeat("x", 65))
	write("src/private", "now public")
	write("src/public", "binary\x00")
	write("src/excluded/changed", "changed")
	write("src/excluded/new", "new")
	write("src/.new", "hidden")
	write("src/new", "new")
	write("src/new-private", "# DEMO PRIVATE DELIVERY\n")
	if err := os.Remove(filepath.Join(repo, "src/keep")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("returned", filepath.Join(repo, "src/keep")); err != nil {
		t.Fatal(err)
	}
	tree, err := ScanWorktree(ctx, repo, selection)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadSnapshot(ctx, repo, sha, selection, &tree)
	if err != nil {
		t.Fatal(err)
	}
	wantFiles := map[string][]byte{
		"src/returned": []byte("returned"), "src/large": []byte("now small"),
		"src/private": []byte("now public"), "src/new": []byte("new"),
	}
	wantSkipped = map[string]string{
		"src/.hidden": "path", "src/.new": "path", "src/excluded/changed": "path",
		"src/excluded/new": "path", "src/small": "size", "src/public": "content", "src/new-private": "content",
	}
	if !reflect.DeepEqual(got.Files, wantFiles) || !reflect.DeepEqual(got.Skipped, wantSkipped) {
		t.Fatalf("files=%v skipped=%v", got.Files, got.Skipped)
	}
}

func TestReadSnapshotNewSourceRoot(t *testing.T) {
	repo, run, write := gitRepo(t)
	write("other", "base")
	run("add", ".")
	run("commit", "-qm", "base")
	sha := run("rev-parse", "HEAD")
	write("new/file", "new")
	selection, err := Select("new", nil, 64)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := ScanWorktree(context.Background(), repo, selection)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadSnapshot(context.Background(), repo, sha, selection, &tree)
	if err != nil || string(got.Files["new/file"]) != "new" {
		t.Fatalf("snapshot=%v err=%v", got, err)
	}
}
