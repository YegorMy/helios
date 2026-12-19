package research

import (
	"reflect"
	"testing"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/source"
)

func TestUnmatchedEdges(t *testing.T) {
	before := graph.Graph{
		Nodes: []graph.Node{
			{File: "app.js", Name: "format", Type: "function", Line: 2},
			{File: "app.js", Name: "run", Type: "function", Line: 5},
			{File: "client.js", Name: "render", Type: "function", Line: 3},
			{File: "lib.js", Name: "format", Type: "function", Line: 2},
		},
		Edges: []graph.Edge{
			{From: 1, To: 0, Kind: "calls", CallLine: 7},
			{From: 1, To: 0, Kind: "calls", CallLine: 11},
			{From: 2, To: 0, Kind: "calls", CallLine: 4},
		},
	}
	after := graph.Graph{
		Nodes: []graph.Node{
			{File: "client.js", Name: "render", Type: "function", Line: 3},
			{File: "lib.js", Name: "format", Type: "function", Line: 2},
			{File: "app.js", Name: "run", Type: "function", Line: 6},
			{File: "app.js", Name: "format", Type: "function", Line: 2},
		},
		Edges: []graph.Edge{
			{From: 0, To: 1, Kind: "calls", CallLine: 4},
			{From: 2, To: 3, Kind: "calls", CallLine: 10},
		},
	}
	changes := []source.FileDiff{
		{Path: "app.js", Kind: "modified", Hunks: []source.Hunk{
			{Before: source.DiffSide{Start: 2}, After: source.DiffSide{Start: 3, Lines: []string{"inserted"}}},
			{Before: source.DiffSide{Start: 7, Lines: []string{"first", "second"}}, After: source.DiffSide{Start: 7}},
		}},
		{Path: "client.js", Kind: "modified", Hunks: []source.Hunk{
			{Before: source.DiffSide{Start: 1, Lines: []string{"old import"}}, After: source.DiffSide{Start: 1, Lines: []string{"new import"}}},
		}},
	}
	left, right := unmatchedEdges(&before, &after, changes)
	if want := []graph.Edge{before.Edges[0], before.Edges[2]}; !reflect.DeepEqual(left, want) {
		t.Errorf("before = %#v, want %#v", left, want)
	}
	if want := []graph.Edge{after.Edges[0]}; !reflect.DeepEqual(right, want) {
		t.Errorf("after = %#v, want %#v", right, want)
	}
}
