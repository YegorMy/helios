package research

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"unicode/utf8"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

func TestImpactCandidates(t *testing.T) {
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
	_, semanticRight := impactCandidates(changes, &before, &after, "before-sha", "after-sha")
	addSemanticMatches(semanticRight, "after-sha", []semantic.Match{
		{Occurrence: semantic.Occurrence{Path: "lib.js", StartLine: 2, EndLine: 2}},
		{Occurrence: semantic.Occurrence{Path: "app.js", StartLine: 6, EndLine: 6}},
	}, &after)
	wantSemanticRight := append(append([]Reason(nil), wantRight...),
		Reason{Source: "graph", Kind: "calls", From: &End{Path: "client.js", Symbol: "render", Line: 3}, To: &End{Path: "app.js", Symbol: "run", Line: 6}, CallLine: 6})
	checkReasons(semanticRight, render, wantSemanticRight)
	checkReasons(left, End{Path: "app.js", Symbol: "run", Line: 5}, []Reason{
		{Source: "graph", Kind: "calls", From: &End{Path: "app.js", Symbol: "run", Line: 5}, To: &End{Path: "app.js", Symbol: "format", Line: 2}, CallLine: 7, Change: "removed"},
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
	if right[End{Path: "app.js", Symbol: "run", Line: 6}] != nil {
		t.Error("shifted call 11 -> 10 produced a candidate")
	}
	addSemanticMatches(right, "after-sha", []semantic.Match{{
		Occurrence: semantic.Occurrence{Path: "notes.md", StartLine: 1, EndLine: 2},
		Score:      0.9,
	}}, nil)
	allowedLeft := append([]Reason(nil), wantLeft...)
	for line := 10; line <= 19; line++ {
		reason := wantLeft[2]
		reason.CallLine = line
		left[render].reasons = append(left[render].reasons, reason)
		allowedLeft = append(allowedLeft, reason)
	}
	hits := firstScreen(left, right, false)
	data, _ := json.Marshal(hits)
	var renders []Hit
	var git, similarity, reservedLeft bool
	for _, hit := range hits {
		if len(hit.Reasons) == 0 {
			t.Fatalf("address without reason: %+v", hit)
		}
		if hit.Path == render.Path && hit.Symbol == render.Symbol && hit.Line == render.Line {
			renders = append(renders, hit)
		}
		for _, reason := range hit.Reasons {
			git = git || reason.Source == "git"
			similarity = similarity || reason.Kind == "similarity"
			reservedLeft = reservedLeft || hit.Path == "app.js" && hit.Symbol == "run" && hit.Line == 5 &&
				hit.Revision == "before-sha" && reason.Kind == "calls" && reason.Change == "removed"
		}
	}
	if len(hits) > 6 || utf8.RuneCount(data) > 3000 || !git || !similarity || !reservedLeft || len(renders) != 2 {
		t.Fatalf("hits=%+v chars=%d git=%v similarity=%v reservedLeft=%v renders=%+v", hits, utf8.RuneCount(data), git, similarity, reservedLeft, renders)
	}
	for i, want := range []struct {
		sha     string
		reasons []Reason
	}{{"before-sha", wantLeft}, {"after-sha", wantRight}} {
		found := [2]bool{}
		for _, reason := range renders[i].Reasons {
			allowed := allowedLeft
			if i == 1 {
				allowed = wantRight
			}
			belongs := false
			for _, original := range allowed {
				if reflect.DeepEqual(reason, original) {
					belongs = true
				}
			}
			if !belongs {
				t.Errorf("reason from wrong side: %+v", reason)
			}
			for j, expected := range want.reasons[:2] {
				if reflect.DeepEqual(reason, expected) {
					found[j] = true
				}
			}
		}
		if renders[i].Revision != want.sha || renders[i].Worktree || !found[0] || !found[1] {
			t.Errorf("render %d = %+v", i, renders[i])
		}
	}
	t.Logf("comparison: %d hits, %d JSON characters; render A then B", len(hits), utf8.RuneCount(data))

	sameLeft, sameRight := impactCandidates(changes[1:2], nil, nil, revision, revision)
	sameHits := firstScreen(sameLeft, sameRight, true)
	var replacement []Hit
	for _, hit := range sameHits {
		if hit.Path == "client.js" && hit.Line == 5 {
			replacement = append(replacement, hit)
		}
	}
	if len(replacement) != 2 || replacement[0].Worktree || !replacement[1].Worktree ||
		replacement[0].Revision != revision || replacement[1].Revision != revision {
		t.Fatalf("same SHA replacement: %+v", sameHits)
	}
	sameData, _ := json.Marshal(sameHits)
	t.Logf("same SHA: %d hits, %d JSON characters; replacement appears twice, Worktree only on B", len(sameHits), utf8.RuneCount(sameData))

	t.Run("git sides share budget", func(t *testing.T) {
		a, b := make(map[End]*candidate), make(map[End]*candidate)
		for i := 0; i < 7; i++ {
			addCandidate(a, revision, End{Path: fmt.Sprintf("a%d", i)}, 0, 2, Reason{Source: "git", Kind: "deleted"})
		}
		addCandidate(b, revision, End{Path: "z"}, 0, 2, Reason{Source: "git", Kind: "added"})
		got := firstScreen(a, b, false)
		if len(got) != 6 || got[5].Path != "z" {
			t.Fatalf("missing git side: %+v", got)
		}
	})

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
