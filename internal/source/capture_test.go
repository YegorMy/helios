package source

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReadWorktreeChanges(t *testing.T) {
	repo, run, write := gitRepo(t)
	write("a", "base a")
	write("b", "base b")
	write("c", "base c")
	write("untouched", "base")
	run("add", ".")
	run("commit", "-qm", "base")
	head := run("rev-parse", "HEAD")
	selection, err := Select(".", nil, 64)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"a": "base a", "b": "base b", "c": "base c", "untouched": "base"}
	changes := map[string]Change{}
	receive := func(change Change) error {
		if _, exists := changes[change.Path]; exists {
			t.Fatalf("duplicate change for %q", change.Path)
		}
		changes[change.Path] = change
		if change.Deleted {
			delete(files, change.Path)
		} else {
			files[change.Path] = string(change.Content)
		}
		return nil
	}
	capture := func(previous string, paths []string) []string {
		t.Helper()
		changes = map[string]Change{}
		tree, err := ScanWorktree(context.Background(), repo, selection)
		if err != nil {
			t.Fatal(err)
		}
		if err := tree.ReadChanges(context.Background(), previous, paths, receive); err != nil {
			t.Fatal(err)
		}
		return tree.Paths
	}
	write("a", "edited a")
	if err := os.Remove(filepath.Join(repo, "b")); err != nil {
		t.Fatal(err)
	}
	write("x", "new x")
	paths := capture(head, nil)
	if !reflect.DeepEqual(files, map[string]string{"a": "edited a", "c": "base c", "untouched": "base", "x": "new x"}) || len(paths) != 3 || !changes["b"].Deleted {
		t.Fatalf("first capture files=%v paths=%v changes=%v", files, paths, changes)
	}
	write("a", "base a")
	write("b", "base b")
	write(".gitignore", "x\n")
	paths = capture(head, paths)
	if !reflect.DeepEqual(files, map[string]string{"a": "base a", "b": "base b", "c": "base c", "untouched": "base"}) ||
		len(paths) != 0 || len(changes) != 3 || !changes["x"].Deleted {
		t.Fatalf("return to HEAD files=%v paths=%v changes=%v", files, paths, changes)
	}
	if _, err := os.Stat(filepath.Join(repo, "x")); err != nil {
		t.Fatalf("ignored file must remain on disk: %v", err)
	}
	write("a", "committed a")
	write("c", "committed c")
	run("add", "a", "c")
	run("commit", "-qm", "next")
	write("a", "latest a")
	paths = capture(head, paths)
	if !reflect.DeepEqual(files, map[string]string{"a": "latest a", "b": "base b", "c": "committed c", "untouched": "base"}) ||
		!reflect.DeepEqual(paths, []string{"a"}) || len(changes) != 2 ||
		string(changes["a"].Content) != "latest a" || string(changes["c"].Content) != "committed c" {
		t.Fatalf("new HEAD files=%v paths=%v changes=%v", files, paths, changes)
	}
}
