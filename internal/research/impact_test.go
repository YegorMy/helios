package research

import (
	"reflect"
	"testing"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/source"
)

func TestEdgeChanges(t *testing.T) {
	before := graph.Graph{
		Nodes: []graph.Node{
			{File: "app.js", Name: "format", Type: "function", Line: 2},
			{File: "app.js", Name: "run", Type: "function", Line: 5, EndLine: 12},
			{File: "client.js", Name: "render", Type: "function", Line: 3},
			{File: "lib.js", Name: "format", Type: "function", Line: 2},
		},
		Edges: []graph.Edge{
			{From: 1, To: 0, Kind: "calls", CallLine: 7},
			{From: 1, To: 0, Kind: "calls", CallLine: 11},
			{From: 2, To: 0, Kind: "calls", CallLine: 4},
			{From: 2, To: 1, Kind: "calls", CallLine: 5},
			{From: 2, To: 1, Kind: "calls", CallLine: 6},
		},
	}
	after := graph.Graph{
		Nodes: []graph.Node{
			{File: "client.js", Name: "render", Type: "function", Line: 3},
			{File: "lib.js", Name: "format", Type: "function", Line: 2},
			{File: "app.js", Name: "run", Type: "function", Line: 6, EndLine: 11},
			{File: "app.js", Name: "format", Type: "function", Line: 2},
		},
		Edges: []graph.Edge{
			{From: 0, To: 1, Kind: "calls", CallLine: 4},
			{From: 2, To: 3, Kind: "calls", CallLine: 10},
			{From: 0, To: 2, Kind: "calls", CallLine: 5},
			{From: 0, To: 2, Kind: "calls", CallLine: 6},
		},
	}
	changes := []source.FileDiff{
		{Path: "app.js", Kind: "modified", Hunks: []source.Hunk{
			{Before: source.DiffSide{Start: 2}, After: source.DiffSide{Start: 3, Lines: []string{"inserted"}}},
			{Before: source.DiffSide{Start: 7, Lines: []string{"first", "second"}}, After: source.DiffSide{Start: 7}},
		}},
		{Path: "client.js", Kind: "modified", Hunks: []source.Hunk{
			{Before: source.DiffSide{Start: 1, Lines: []string{"old import"}}, After: source.DiffSide{Start: 1, Lines: []string{"new import"}}},
			{Before: source.DiffSide{Start: 5, Lines: []string{"run(old)"}}, After: source.DiffSide{Start: 5, Lines: []string{"run(new)"}}},
		}},
	}
	left, right := edgeChanges(&before, &after, changes)
	wantLeft := []Reason{
		{Source: "graph", Kind: "calls", From: &End{Path: "app.js", Symbol: "run", Line: 5}, To: &End{Path: "app.js", Symbol: "format", Line: 2}, CallLine: 7, Change: "removed"},
		{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "app.js", Symbol: "format", Line: 2}, CallLine: 4, Change: "removed"},
		{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "app.js", Symbol: "run", Line: 5}, CallLine: 5, Change: "touched"},
	}
	if want := wantLeft; !reflect.DeepEqual(left, want) {
		t.Errorf("before = %#v, want %#v", left, want)
	}
	wantRight := []Reason{
		{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "lib.js", Symbol: "format", Line: 2}, CallLine: 4, Change: "added"},
		{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "app.js", Symbol: "run", Line: 6}, CallLine: 5, Change: "touched"},
	}
	if want := wantRight; !reflect.DeepEqual(right, want) {
		t.Errorf("after = %#v, want %#v", right, want)
	}
	changed := source.ShownLines{
		"app.js":    {{Start: 7, End: 8}},
		"client.js": {{Start: 1, End: 1}, {Start: 5, End: 5}},
	}
	wantCallers := []Reason{
		{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "app.js", Symbol: "run", Line: 5}, CallLine: 6},
	}
	if got := affectedCallers(&before, changed); !reflect.DeepEqual(got, wantCallers) {
		t.Errorf("affected callers = %#v, want %#v", got, wantCallers)
	}
}
