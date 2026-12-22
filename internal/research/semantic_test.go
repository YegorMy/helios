package research

import (
	"fmt"
	"testing"
)

func TestNewNotSearchedKeepsFirstTwentyPaths(t *testing.T) {
	if newNotSearched(nil) != nil {
		t.Fatal("empty list produced coverage")
	}
	var paths []string
	for i := range 23 {
		paths = append(paths, fmt.Sprintf("f%02d.md", i))
	}
	got := newNotSearched(paths)
	if got.Files != 23 || len(got.Paths) != 20 || got.Paths[0] != "f00.md" || got.Paths[19] != "f19.md" {
		t.Fatalf("not searched=%+v", got)
	}
}
