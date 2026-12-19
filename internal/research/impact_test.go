package research

import (
	"reflect"
	"testing"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/source"
)

func TestImpactCandidates(t *testing.T) {
	before := graph.Graph{
		Nodes: []graph.Node{
			{File: "app.js", Name: "format", Type: "function", Line: 2},
			{File: "app.js", Name: "run", Type: "function", Line: 5, EndLine: 12},
			{File: "client.js", Name: "render", Type: "function", Line: 3},
			{File: "lib.js", Name: "format", Type: "function", Line: 2},
			{File: "module.js", Type: "file"},
			{File: "dep.js", Type: "file"},
		},
		Edges: []graph.Edge{
			{From: 1, To: 0, Kind: "calls", CallLine: 7},
			{From: 1, To: 0, Kind: "calls", CallLine: 11},
			{From: 2, To: 0, Kind: "calls", CallLine: 4},
			{From: 2, To: 1, Kind: "calls", CallLine: 5},
			{From: 2, To: 1, Kind: "calls", CallLine: 6},
			{From: 4, To: 3, Kind: "contains"},
			{From: 4, To: 5, Kind: "imports"},
			{From: 4, To: 5, Kind: "imports_via_reexport"},
		},
	}
	after := graph.Graph{
		Nodes: []graph.Node{
			{File: "client.js", Name: "render", Type: "function", Line: 3},
			{File: "lib.js", Name: "format", Type: "function", Line: 2},
			{File: "app.js", Name: "run", Type: "function", Line: 6, EndLine: 11},
			{File: "app.js", Name: "format", Type: "function", Line: 2},
			{File: "module.js", Type: "file"},
			{File: "dep.js", Type: "file"},
		},
		Edges: []graph.Edge{
			{From: 0, To: 1, Kind: "calls", CallLine: 4},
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
		{Path: "lib.js", Kind: "modified", Hunks: []source.Hunk{
			{Before: source.DiffSide{Start: 2, Lines: []string{"old format"}}, After: source.DiffSide{Start: 2, Lines: []string{"new format"}}},
		}},
		{Path: "empty-added.js", Kind: "added"},
		{Path: "empty-deleted.js", Kind: "deleted"},
	}
	left, right := impactCandidates(changes, &before, &after, "before-sha", "after-sha")
	render := End{Path: "client.js", Symbol: "render", Line: 3}
	wantLeft := []Reason{
		{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "app.js", Symbol: "format", Line: 2}, CallLine: 4, Change: "removed"},
		{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "app.js", Symbol: "run", Line: 5}, CallLine: 5, Change: "touched"},
		{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "app.js", Symbol: "run", Line: 5}, CallLine: 6},
	}
	checkReasons := func(groups map[End]*candidate, end End, want []Reason) {
		t.Helper()
		if c := groups[end]; c == nil {
			t.Errorf("missing candidate %#v", end)
		} else if !reflect.DeepEqual(c.reasons, want) {
			t.Errorf("reasons for %#v = %#v, want %#v", end, c.reasons, want)
		}
	}
	checkReasons(left, render, wantLeft)
	wantRight := []Reason{
		{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "lib.js", Symbol: "format", Line: 2}, CallLine: 4, Change: "added"},
		{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "app.js", Symbol: "run", Line: 6}, CallLine: 5, Change: "touched"},
	}
	checkReasons(right, render, wantRight)
	checkReasons(left, End{Path: "app.js", Symbol: "run", Line: 5}, []Reason{
		{Source: "graph", Kind: "calls", From: &End{Path: "app.js", Symbol: "run", Line: 5}, To: &End{Path: "app.js", Symbol: "format", Line: 2}, CallLine: 7, Change: "removed"},
	})
	checkReasons(left, End{Path: "lib.js", Symbol: "format", Line: 2}, []Reason{
		{Source: "graph", Kind: "contains", From: &End{Path: "module.js"}, To: &End{Path: "lib.js", Symbol: "format", Line: 2}, Change: "removed"},
	})
	checkReasons(left, End{Path: "module.js"}, []Reason{
		{Source: "graph", Kind: "imports", From: &End{Path: "module.js"}, To: &End{Path: "dep.js"}, Change: "removed"},
		{Source: "graph", Kind: "imports_via_reexport", From: &End{Path: "module.js"}, To: &End{Path: "dep.js"}, Change: "removed"},
	})
	checkHit := func(groups map[End]*candidate, end End, want Hit, reason Reason) {
		t.Helper()
		if c := groups[end]; c == nil {
			t.Errorf("missing candidate %#v", end)
		} else {
			if !reflect.DeepEqual(c.hit, want) {
				t.Errorf("hit = %#v, want %#v", c.hit, want)
			}
			checkReasons(groups, end, []Reason{reason})
		}
	}
	checkHit(left, End{Path: "app.js", Line: 7}, Hit{Path: "app.js", Line: 7, EndLine: 8, Revision: "before-sha"}, Reason{Source: "git", Kind: "modified"})
	checkHit(right, End{Path: "app.js", Line: 3}, Hit{Path: "app.js", Line: 3, EndLine: 3, Revision: "after-sha"}, Reason{Source: "git", Kind: "modified"})
	checkHit(left, End{Path: "empty-deleted.js"}, Hit{Path: "empty-deleted.js", Revision: "before-sha"}, Reason{Source: "git", Kind: "deleted"})
	checkHit(right, End{Path: "empty-added.js"}, Hit{Path: "empty-added.js", Revision: "after-sha"}, Reason{Source: "git", Kind: "added"})
	if left[End{Path: "empty-added.js"}] != nil || right[End{Path: "empty-deleted.js"}] != nil || right[End{Path: "app.js", Line: 7}] != nil {
		t.Error("candidate on an empty side")
	}

	left, right = impactCandidates(changes, &before, nil, "before-sha", "after-sha")
	checkReasons(left, render, wantLeft[2:])
	checkHit(right, End{Path: "app.js", Line: 3}, Hit{Path: "app.js", Line: 3, EndLine: 3, Revision: "after-sha"}, Reason{Source: "git", Kind: "modified"})
	for _, c := range right {
		for _, reason := range c.reasons {
			if reason.Source != "git" {
				t.Errorf("unexpected reason without graph B: %#v", reason)
			}
		}
	}
	left, right = impactCandidates(changes, nil, nil, "before-sha", "after-sha")
	checkHit(left, End{Path: "app.js", Line: 7}, Hit{Path: "app.js", Line: 7, EndLine: 8, Revision: "before-sha"}, Reason{Source: "git", Kind: "modified"})
	checkHit(right, End{Path: "app.js", Line: 3}, Hit{Path: "app.js", Line: 3, EndLine: 3, Revision: "after-sha"}, Reason{Source: "git", Kind: "modified"})
	if left[render] != nil || right[render] != nil {
		t.Error("graph candidate without graphs")
	}
}
