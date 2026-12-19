package source

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
)

func TestPrepareComparison(t *testing.T) {
	repo, run, write := gitRepo(t)
	write("web/source.go", "old")
	write("web/removed\nfile", "removed")
	write("web/unchanged.go", "unchanged")
	run("add", ".")
	run("commit", "-qm", "first")
	before := run("rev-parse", "HEAD")
	write("web/source.go", "committed")
	run("rm", "-q", "web/removed\nfile")
	run("add", ".")
	run("commit", "-qm", "second")
	after := run("rev-parse", "HEAD")
	write("web/source.go", "working")
	write("web/empty", "")
	write("web/private", "# DEMO PRIVATE DELIVERY\n")
	write("outside", "outside")
	selection, err := Select("web", nil, 64)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tree, err := ScanWorktree(ctx, repo, selection)
	if err != nil {
		t.Fatal(err)
	}
	check := func(tree *Worktree, wantBefore, wantAfter map[string]string) {
		t.Helper()
		dir := t.TempDir()
		paths, err := prepareComparison(ctx, repo, selection, before, after, tree, dir)
		if err != nil {
			t.Fatal(err)
		}
		seen := make(map[string]bool)
		for _, path := range paths {
			if seen[path] {
				t.Fatalf("duplicate path %q", path)
			}
			seen[path] = true
		}
		for _, path := range []string{"web/source.go", "web/removed\nfile"} {
			if !seen[path] {
				t.Errorf("missing path %q", path)
			}
		}
		for _, path := range []string{"web/unchanged.go", "outside"} {
			if seen[path] {
				t.Errorf("unexpected path %q", path)
			}
		}
		for _, side := range []struct {
			name string
			want map[string]string
		}{{"before", wantBefore}, {"after", wantAfter}} {
			entries, err := os.ReadDir(filepath.Join(dir, side.name))
			if err != nil {
				t.Fatal(err)
			}
			got := make(map[string]string)
			for _, entry := range entries {
				i, err := strconv.Atoi(entry.Name())
				if err != nil || i < 0 || i >= len(paths) || entry.Name() != strconv.Itoa(i) {
					t.Fatalf("unexpected %s entry %q", side.name, entry.Name())
				}
				content, err := os.ReadFile(filepath.Join(dir, side.name, entry.Name()))
				if err != nil {
					t.Fatal(err)
				}
				got[paths[i]] = string(content)
			}
			if !reflect.DeepEqual(got, side.want) {
				t.Errorf("%s = %#v, want %#v", side.name, got, side.want)
			}
		}
	}
	old := map[string]string{"web/source.go": "old", "web/removed\nfile": "removed"}
	check(nil, old, map[string]string{"web/source.go": "committed"})
	check(&tree, old, map[string]string{"web/source.go": "working", "web/empty": ""})
}
