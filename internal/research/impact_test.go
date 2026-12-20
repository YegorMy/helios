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
	hits := firstScreen(left, right, false, nil, false)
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
	sameHits := firstScreen(sameLeft, sameRight, true, nil, false)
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
		got := firstScreen(a, b, false, nil, false)
		if len(got) != 6 || got[5].Path != "z" {
			t.Fatalf("missing git side: %+v", got)
		}
	})

	t.Run("question reserves call reason on both sides", func(t *testing.T) {
		a, b := impactCandidates(changes, &before, &after, "before-sha", "after-sha")
		for _, groups := range []map[End]*candidate{a, b} {
			for i, r := range groups[render].reasons {
				if r.To != nil && r.To.Symbol == "run" {
					to := *r.To
					to.Symbol = "historyGoalFor"
					groups[render].reasons[i].To = &to
				}
			}
		}
		for i := 0; i < 40; i++ {
			r := wantLeft[0]
			r.CallLine = 100 + i
			a[render].reasons = append(a[render].reasons, r)
		}
		baseline := firstScreen(a, b, false, nil, false)
		if other := firstScreen(a, b, false, questionWords("unknown", &before, &after), false); !reflect.DeepEqual(baseline, other) {
			t.Fatalf("unmatched question changed selection: %+v", other)
		}
		for _, hit := range baseline {
			for _, r := range hit.Reasons {
				if hit.Revision == "before-sha" && hit.Symbol == "render" && r.To != nil && r.To.Symbol == "historyGoalFor" && r.Change == "touched" {
					t.Fatalf("test does not create reason pressure: %+v", baseline)
				}
			}
		}
		words := questionWords("Что изменилось для pkg.historyGoalFor?", &before, &after)
		got := firstScreen(a, b, false, words, false)
		data, _ := json.Marshal(got)
		found := map[string]bool{}
		for _, hit := range got {
			for _, r := range hit.Reasons {
				if hit.Path == render.Path && hit.Symbol == render.Symbol && r.Kind == "calls" &&
					r.To != nil && r.To.Symbol == "historyGoalFor" && r.Change == "touched" {
					found[hit.Revision] = true
				}
			}
		}
		if !found["before-sha"] || !found["after-sha"] || len(got) > 6 || utf8.RuneCount(data) > 3000 {
			t.Fatalf("missing named calls: %+v, chars=%d", got, utf8.RuneCount(data))
		}
	})

	t.Run("question reserves patch name without target graph", func(t *testing.T) {
		old := before
		old.Nodes = append(append([]graph.Node(nil), before.Nodes...),
			graph.Node{File: "history.js", Name: "historyGoalFor", Type: "function", Line: 1},
			graph.Node{File: "other.js", Name: "historyGoalForExtra", Type: "function", Line: 1})
		diffs := append([]source.FileDiff(nil), changes...)
		diffs = append(diffs, source.FileDiff{Path: "new.js", Kind: "modified", Hunks: []source.Hunk{{
			After: source.DiffSide{Start: 1, Lines: []string{"historyGoalForExtra(); historyGoalFor()"}},
		}}})
		a, b := impactCandidates(diffs, &old, nil, "before-sha", "after-sha")
		for i := 0; i < 10; i++ {
			addCandidate(a, "before-sha", End{Path: fmt.Sprintf("caller%02d.js", i), Symbol: "caller", Line: 1},
				0, 4, Reason{Source: "graph", Kind: "calls", From: &End{Symbol: "caller"}, To: &End{Symbol: "format"}, CallLine: 2})
		}
		baseline := firstScreen(a, b, false, nil, false)
		for _, hit := range baseline {
			if hit.Symbol == "historyGoalFor" || hit.Symbol == "historyGoalForExtra" {
				t.Fatalf("test does not create address pressure: %+v", baseline)
			}
		}
		got := firstScreen(a, b, false, questionWords("Что изменилось для historyGoalFor?", &old, nil), false)
		data, _ := json.Marshal(got)
		found := false
		for _, hit := range got {
			for _, r := range hit.Reasons {
				found = found || hit.Revision == "after-sha" && hit.Symbol == "historyGoalFor" && r.Source == "patch" && r.Kind == "name"
				if hit.Symbol == "historyGoalForExtra" && r.Source == "patch" && r.Kind == "name" {
					t.Fatalf("reserved a substring: %+v", got)
				}
			}
		}
		if !found || len(got) > 6 || utf8.RuneCount(data) > 3000 {
			t.Fatalf("missing patch name: %+v, chars=%d", got, utf8.RuneCount(data))
		}
	})

	t.Run("changed calls precede named unchanged calls", func(t *testing.T) {
		a, b := make(map[End]*candidate), make(map[End]*candidate)
		for i := 0; i < 7; i++ {
			from := End{Path: fmt.Sprintf("caller%02d.js", i), Symbol: "caller", Line: 1}
			to := End{Symbol: "other"}
			change := "removed"
			if i == 6 {
				from.Symbol = "wanted"
				change = ""
			}
			addCandidate(a, "before-sha", from, 0, 4, Reason{Source: "graph", Kind: "calls", From: &from, To: &to, Change: change})
		}
		got := firstScreen(a, b, false, questionWords("wanted", nil), false)
		for _, hit := range got {
			if hit.Symbol == "wanted" {
				t.Fatalf("unchanged call displaced changed call: %+v", got)
			}
		}
		delete(a, End{Path: "caller00.js", Symbol: "caller", Line: 1})
		for i := 1; i < 6; i++ {
			delete(a, End{Path: fmt.Sprintf("caller%02d.js", i), Symbol: "caller", Line: 1})
		}
		for i := 0; i < 7; i++ {
			from := End{Path: fmt.Sprintf("other%02d.js", i), Symbol: "other", Line: 1}
			addCandidate(a, "before-sha", from, 0, 4, Reason{Source: "graph", Kind: "calls", From: &from, To: &End{Symbol: "target"}})
		}
		got = firstScreen(a, b, false, questionWords("wanted", nil), false)
		found := false
		for _, hit := range got {
			found = found || hit.Symbol == "wanted"
		}
		if !found {
			t.Fatalf("caller name not reserved: %+v", got)
		}
	})

	t.Run("question words use both graphs", func(t *testing.T) {
		a := &graph.Graph{Nodes: []graph.Node{{File: "one/first.go"}}}
		b := &graph.Graph{Nodes: []graph.Node{{File: "two/second.go"}}}
		words := questionWords("first.go second.go pkg.run", nil, a, b)
		if exactName("go", words) || !exactName("run", words) || exactName("runner", words) {
			t.Fatalf("unexpected words: %+v", words)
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
