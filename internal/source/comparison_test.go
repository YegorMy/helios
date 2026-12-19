package source

import (
	"context"
	"reflect"
	"testing"
)

func TestCompare(t *testing.T) {
	repo, run, write := gitRepo(t)
	write("web/source.js", "first\n--count;\nmiddle\nlast\n")
	write("web/removed\nfile", "removed")
	write("web/unchanged.go", "unchanged")
	run("add", ".")
	run("commit", "-qm", "first")
	before := run("rev-parse", "HEAD")
	write("web/source.js", "first\ncommitted\nmiddle\nlast\n")
	run("rm", "-q", "web/removed\nfile")
	run("add", ".")
	run("commit", "-qm", "second")
	after := run("rev-parse", "HEAD")
	write("web/source.js", "first\n++count;\nmiddle\nlast\nwork")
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
	deleted := FileDiff{
		Path: "web/removed\nfile", Kind: "deleted",
		Hunks: []Hunk{{Before: DiffSide{Start: 1, Lines: []string{"removed"}}, After: DiffSide{Start: 0}}},
	}
	tests := []struct {
		name string
		tree *Worktree
		want []FileDiff
	}{
		{"commits", nil, []FileDiff{
			deleted,
			{Path: "web/source.js", Kind: "modified", Hunks: []Hunk{{
				Before: DiffSide{Start: 2, Lines: []string{"--count;"}},
				After:  DiffSide{Start: 2, Lines: []string{"committed"}},
			}}},
		}},
		{"worktree", &tree, []FileDiff{
			{Path: "web/empty", Kind: "added"},
			deleted,
			{Path: "web/source.js", Kind: "modified", Hunks: []Hunk{
				{Before: DiffSide{Start: 2, Lines: []string{"--count;"}}, After: DiffSide{Start: 2, Lines: []string{"++count;"}}},
				{Before: DiffSide{Start: 4}, After: DiffSide{Start: 5, Lines: []string{"work"}}},
			}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Compare(ctx, repo, selection, before, after, tt.tree)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Compare() = %#v, want %#v", got, tt.want)
			}
		})
	}
}
