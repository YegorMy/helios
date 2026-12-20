package research

import (
	"encoding/json"
	"fmt"
	"testing"
	"unicode/utf8"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/source"
)

func TestImpactCandidates(t *testing.T) {
	before := &graph.Graph{
		Nodes: []graph.Node{
			{File: "target.go", Name: "Target", Type: "function", Line: 1, EndLine: 3},
			{File: "caller.go", Name: "Caller", Type: "function", Line: 1, EndLine: 5},
		},
		Edges: []graph.Edge{{From: 1, To: 0, Kind: "calls", CallLine: 3}},
	}
	after := &graph.Graph{
		Nodes: before.Nodes,
		Edges: []graph.Edge{{From: 1, To: 0, Kind: "calls", CallLine: 4}},
	}
	changes := []source.FileDiff{
		{Path: "caller.go", Kind: "modified", Hunks: []source.Hunk{{
			Before: source.DiffSide{Start: 3, Lines: []string{"Target()"}},
			After:  source.DiffSide{Start: 3, Lines: []string{"other()", "Target()"}},
		}}},
	}
	left, right := impactCandidates(changes, before, after, "before-sha", "after-sha")
	hits := firstScreen(left, right, true)
	data, _ := json.Marshal(hits)
	sides := map[string]bool{}
	for _, hit := range hits {
		if hit.Worktree != (hit.Revision == "after-sha") {
			t.Fatalf("wrong side: %+v", hit)
		}
		for _, r := range hit.Reasons {
			if r.Source == "git" {
				sides[hit.Revision] = true
			}
			if r.Kind == "calls" && (r.From.Symbol != "Caller" || r.To.Symbol != "Target") {
				t.Fatalf("wrong edge: %+v", r)
			}
		}
	}
	if !sides["before-sha"] || !sides["after-sha"] || len(hits) > 6 || utf8.RuneCount(data) > 3000 {
		t.Fatalf("comparison: %+v", hits)
	}

	left, right = impactCandidates(changes, before, nil, "before-sha", "after-sha")
	c := right[End{Path: "target.go", Symbol: "Target", Line: 1}]
	if c == nil || len(c.reasons) != 1 || c.reasons[0].Source != "patch" || c.reasons[0].Kind != "name" || c.reasons[0].From.Line != 4 {
		t.Fatalf("patch name: %+v", c)
	}
	if len(left) == 0 {
		t.Fatal("missing old side")
	}
	excludeShown(right, source.ShownLines{"caller.go": {{Start: 3, End: 4}}})
	if right[End{Path: "caller.go", Line: 3}] != nil {
		t.Fatal("shown git range returned")
	}
}

func TestImpactSideBudget(t *testing.T) {
	a, b := make(map[End]*candidate), make(map[End]*candidate)
	for i := 0; i < 7; i++ {
		addCandidate(a, revision, End{Path: fmt.Sprintf("a%d", i)}, 0, 2, Reason{Source: "git", Kind: "deleted"})
	}
	addCandidate(b, revision, End{Path: "z"}, 0, 2, Reason{Source: "git", Kind: "added"})
	got := firstScreen(a, b, true)
	if len(got) != 6 || got[5].Path != "z" || !got[5].Worktree {
		t.Fatalf("missing git side: %+v", got)
	}
	a, b = make(map[End]*candidate), make(map[End]*candidate)
	addCandidate(a, revision, End{Path: "same", Line: 1}, 1, 2, Reason{Source: "git", Kind: "modified"})
	addCandidate(b, revision, End{Path: "same", Line: 1}, 1, 2, Reason{Source: "git", Kind: "modified"})
	got = firstScreen(a, b, true)
	if len(got) != 2 || got[0].Worktree || !got[1].Worktree {
		t.Fatalf("same SHA sides: %+v", got)
	}
}

func TestImpactChangedEdges(t *testing.T) {
	before := &graph.Graph{
		Nodes: []graph.Node{
			{File: "target.go", Name: "Old", Type: "function", Line: 1},
			{File: "target.go", Name: "New", Type: "function", Line: 5},
			{File: "caller.go", Name: "Caller", Type: "function", Line: 1, EndLine: 8},
		},
		Edges: []graph.Edge{
			{From: 2, To: 0, Kind: "calls", CallLine: 3},
			{From: 2, To: 0, Kind: "calls", CallLine: 6},
		},
	}
	after := &graph.Graph{
		Nodes: before.Nodes,
		Edges: []graph.Edge{
			{From: 2, To: 1, Kind: "calls", CallLine: 3},
			{From: 2, To: 0, Kind: "calls", CallLine: 6},
		},
	}
	changes := []source.FileDiff{{Path: "caller.go", Kind: "modified", Hunks: []source.Hunk{{
		Before: source.DiffSide{Start: 3, Lines: []string{"Old()"}},
		After:  source.DiffSide{Start: 3, Lines: []string{"New()"}},
	}}}}
	left, right := impactCandidates(changes, before, after, "before-sha", "after-sha")
	hits := firstScreen(left, right, false)
	found := map[string]bool{}
	for _, hit := range hits {
		for _, reason := range hit.Reasons {
			if hit.Symbol == "Caller" && reason.Kind == "calls" && reason.CallLine == 3 {
				if hit.Revision == "before-sha" && reason.Change == "removed" && reason.To.Symbol == "Old" {
					found["before"] = true
				}
				if hit.Revision == "after-sha" && reason.Change == "added" && reason.To.Symbol == "New" {
					found["after"] = true
				}
			}
		}
	}
	if !found["before"] || !found["after"] {
		t.Fatalf("changed calls: %+v", hits)
	}
}
