package research

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

const revision = "0123456789abcdef0123456789abcdef01234567"

func fixture() *graph.Graph {
	return &graph.Graph{
		Nodes: []graph.Node{
			{File: "pkg/price.go", Type: "file"},
			{File: "other/price.go", Type: "file"},
			{File: "pkg/total.go", Type: "file"},
			{File: "pkg/price.go", Name: "Price", Type: "function", Line: 3},
			{File: "other/price.go", Name: "Price", Type: "function", Line: 7},
			{File: "pkg/total.go", Name: "Total", Type: "function", Line: 10},
			{File: "pkg/price.go", Name: "PriceExtra", Type: "function", Line: 20},
			{File: "pkg/price.go", Name: "Other", Type: "function", Line: 30},
		},
		Edges: []graph.Edge{
			{From: 0, To: 3, Kind: "contains"},
			{From: 1, To: 4, Kind: "contains"},
			{From: 2, To: 5, Kind: "contains"},
			{From: 5, To: 3, Kind: "calls", CallLine: 14},
			{From: 5, To: 3, Kind: "calls", CallLine: 16},
			{From: 5, To: 3, Kind: "calls", CallLine: 14},
			{From: 5, To: 7, Kind: "calls", CallLine: 18},
			{From: 2, To: 0, Kind: "imports"},
			{From: 2, To: 0, Kind: "imports_via_reexport"},
		},
	}
}

func search(t *testing.T, q Query) Result {
	t.Helper()
	return Result{Hits: firstScreen(nil, graphHits(q, revision, fixture()), false, nil, false)}
}

func graphHits(q Query, sha string, g *graph.Graph) map[End]*candidate {
	groups, _, _ := graphCandidates(q, sha, g)
	return groups
}

func TestSemanticQuestion(t *testing.T) {
	g := fixture()
	_, question, _ := graphCandidates(Query{Question: "Price"}, revision, g)
	if question != "Price Total" {
		t.Fatalf("Price question=%q", question)
	}
	if _, got, _ := graphCandidates(Query{Question: "Total"}, revision, g); got != "Total Other Price" {
		t.Fatalf("Total question=%q", got)
	}
	if _, got, _ := graphCandidates(Query{Question: "pkg/price.go"}, revision, g); got != "pkg/price.go" {
		t.Fatalf("path question=%q", got)
	}
	if _, got, _ := graphCandidates(Query{Question: "Price", Local: true}, revision, g); got != "Price" {
		t.Fatalf("local question=%q", got)
	}
	ctx := context.Background()
	local, err := semantic.NewLocalTerms(semantic.EmbedderOptions{Protocol: "local-terms-v1", Dimensions: 4096})
	if err != nil {
		t.Fatal(err)
	}
	vector, err := local.Query(ctx, question)
	if err != nil {
		t.Fatal(err)
	}
	vectors, err := local.Embed(ctx, []string{"Total"})
	if err != nil {
		t.Fatal(err)
	}
	matches, err := semantic.Nearest(vector, 1, func(visit func(semantic.Occurrence, []float32) error) error {
		return visit(semantic.Occurrence{Path: "notes.md", Text: "Total"}, vectors[0])
	})
	if err != nil || len(matches) != 1 || matches[0].Occurrence.Text != "Total" {
		t.Fatalf("matches=%+v err=%v", matches, err)
	}

	t.Logf("Price -> %q; nearest: %s", question, matches[0].Occurrence.Text)
}

func TestPhraseSearch(t *testing.T) {
	question := "notification dispatch of run notifications: send failure, record result, retry/backoff, next notification"
	g := &graph.Graph{Nodes: []graph.Node{
		{File: "run.go", Name: "Run", Type: "function", Line: 1},
		{File: "run2.go", Name: "Run", Type: "function", Line: 2},
		{File: "caller.go", Name: "Caller", Type: "function", Line: 3},
	}, Edges: []graph.Edge{{From: 2, To: 0, Kind: "calls", CallLine: 4}}}
	groups, text, words := graphCandidates(Query{Question: question}, revision, g)
	if text != question {
		t.Fatalf("semantic question %q", text)
	}
	var matches []semantic.Match
	for i, score := range []float64{0.9, 0.8, 0.8, 0.6, 0.5} {
		matches = append(matches, semantic.Match{Occurrence: semantic.Occurrence{
			Path: fmt.Sprintf("similar%d.go", i), StartLine: 1, EndLine: 2,
		}, Score: score})
	}
	addSemanticMatches(groups, revision, matches, g)
	hits := firstScreen(nil, groups, false, words, true)
	data, _ := json.Marshal(hits)
	want := []string{"similar0.go", "similar1.go", "similar2.go", "similar3.go", "run.go", "caller.go"}
	if len(hits) != len(want) || utf8.RuneCount(data) > 3000 {
		t.Fatalf("hits=%+v chars=%d", hits, utf8.RuneCount(data))
	}
	for i, hit := range hits {
		if hit.Path != want[i] {
			t.Fatalf("hits=%+v", hits)
		}
		kind := "similarity"
		if i == 4 {
			kind = "definition"
		}
		if i == 5 {
			kind = "calls"
		}
		if len(hit.Reasons) != 1 || hit.Reasons[0].Kind != kind {
			t.Fatalf("reasons=%+v", hit.Reasons)
		}
	}
	if hits[5].Reasons[0].To.Symbol != "Run" || hits[5].Reasons[0].CallLine != 4 {
		t.Fatalf("call=%+v", hits[5])
	}
	excludeShownAddresses(groups, source.ShownLines{"similar0.go": {{Start: 1, End: 1}}})
	for _, hit := range firstScreen(nil, groups, false, words, true) {
		if hit.Path == "similar0.go" {
			t.Fatalf("shown hit=%+v", hit)
		}
	}
	graphOnly, _, words := graphCandidates(Query{Question: question}, revision, g)
	if got, old := firstScreen(nil, graphOnly, false, words, true), firstScreen(nil, graphOnly, false, words, false); !reflect.DeepEqual(got, old) || len(got) == 0 {
		t.Fatalf("graph-only got=%+v old=%+v", got, old)
	}
	addCandidate(graphOnly, revision, End{Path: "patch.go", Line: 1}, 0, 0, Reason{Source: "patch", Kind: "mention"})
	addSemanticMatches(graphOnly, revision, matches, g)
	found := false
	for _, hit := range firstScreen(nil, graphOnly, true, words, true) {
		for _, reason := range hit.Reasons {
			found = found || reason.Source == "patch" && reason.Kind == "mention"
		}
	}
	if !found {
		t.Fatal("patch mention not reserved")
	}

	for _, tc := range []struct {
		q    Query
		want bool
	}{
		{Query{Question: "run"}, false}, {Query{Question: " Cart.Total? "}, false},
		{Query{Question: "run\t?"}, true}, {Query{Question: "Кто вызывает Cart.Total?"}, true},
		{Query{Question: "run now", Paths: []string{"a"}}, false},
		{Query{Question: "run now", Symbols: []string{"Run"}}, false},
		{Query{Question: "run now", Relation: "calls", Direction: "incoming"}, false},
		{Query{Question: "run now", Before: revision}, false},
	} {
		if got := phraseQuestion(tc.q); got != tc.want {
			t.Errorf("phraseQuestion(%+v)=%v", tc.q, got)
		}
	}
}

func TestPhraseCartCallers(t *testing.T) {
	g := fixture()
	g.Nodes = append(g.Nodes, graph.Node{File: "checkout.go", Name: "Checkout", Type: "function", Line: 1})
	g.Edges = append(g.Edges, graph.Edge{From: len(g.Nodes) - 1, To: 5, Kind: "calls", CallLine: 2})
	groups, text, words := graphCandidates(Query{Question: "Кто вызывает Cart.Total?"}, revision, g)
	if text != "Кто вызывает Cart.Total?" {
		t.Fatal(text)
	}
	var matches []semantic.Match
	for i := 0; i < 6; i++ {
		matches = append(matches, semantic.Match{Occurrence: semantic.Occurrence{Path: fmt.Sprintf("similar%d.go", i), StartLine: 1}, Score: 1 - float64(i)/10})
	}
	addSemanticMatches(groups, revision, matches, g)
	hits := firstScreen(nil, groups, false, words, true)
	definition, call := false, false
	for _, hit := range hits {
		for _, reason := range hit.Reasons {
			definition = definition || hit.Symbol == "Total" && reason.Kind == "definition"
			call = call || reason.Kind == "calls" && reason.To.Symbol == "Total"
		}
	}
	if !definition || !call {
		t.Fatalf("hits=%+v", hits)
	}
}

func TestSemanticCallers(t *testing.T) {
	g := fixture()
	groups, _, _ := graphCandidates(Query{Question: "расчёт стоимости"}, revision, g)
	addSemanticMatches(groups, revision, []semantic.Match{{
		Occurrence: semantic.Occurrence{Path: "pkg/price.go", StartLine: 2, EndLine: 3, Scope: "Other"},
		Score:      0.9,
	}}, g)
	want := []Hit{
		{Path: "pkg/price.go", Line: 2, EndLine: 3, Revision: revision, Reasons: []Reason{{Source: "semantic", Kind: "similarity"}}},
		{Path: "pkg/total.go", Symbol: "Total", Line: 10, Revision: revision, Reasons: []Reason{
			{Source: "graph", Kind: "calls", From: &End{Path: "pkg/total.go", Symbol: "Total", Line: 10}, To: &End{Path: "pkg/price.go", Symbol: "Price", Line: 3}, CallLine: 14},
			{Source: "graph", Kind: "calls", From: &End{Path: "pkg/total.go", Symbol: "Total", Line: 10}, To: &End{Path: "pkg/price.go", Symbol: "Price", Line: 3}, CallLine: 16},
		}},
	}
	if hits := firstScreen(nil, groups, false, nil, false); !reflect.DeepEqual(hits, want) {
		t.Fatalf("got %+v, want %+v", hits, want)
	}

	g = &graph.Graph{
		Nodes: []graph.Node{
			{File: "target.go", Name: "Target", Type: "function", Line: 1},
			{File: "other.go", Name: "Other", Type: "function", Line: 2},
			{File: "a.go", Name: "Indirect", Type: "function", Line: 3},
			{File: "z.go", Name: "Direct", Type: "function", Line: 4},
			{File: "y.go", Name: "DirectToo", Type: "function", Line: 5},
		},
		Edges: []graph.Edge{
			{From: 2, To: 1, Kind: "calls", CallLine: 10},
			{From: 3, To: 1, Kind: "calls", CallLine: 11},
			{From: 3, To: 0, Kind: "calls", CallLine: 12},
			{From: 4, To: 0, Kind: "calls", CallLine: 13},
		},
	}
	groups, expanded, words := graphCandidates(Query{Question: "Target"}, revision, g)
	if expanded != "Target Direct DirectToo" {
		t.Fatalf("expanded question=%q", expanded)
	}
	matches := []semantic.Match{{
		Occurrence: semantic.Occurrence{Path: "other.go", StartLine: 2, EndLine: 2},
		Score:      1,
	}}
	for i := 0; i < 6; i++ {
		matches = append(matches, semantic.Match{
			Occurrence: semantic.Occurrence{Path: fmt.Sprintf("similar%d.go", i), StartLine: 1, EndLine: 2},
			Score:      0.9 - float64(i)/10,
		})
	}
	addSemanticMatches(groups, revision, matches, g)
	hits := firstScreen(nil, groups, false, words, false)
	data, _ := json.Marshal(hits)
	wantEnds := []End{
		{Path: "target.go", Symbol: "Target", Line: 1},
		{Path: "y.go", Symbol: "DirectToo", Line: 5},
		{Path: "z.go", Symbol: "Direct", Line: 4},
		{Path: "other.go", Line: 2},
		{Path: "similar0.go", Line: 1},
		{Path: "similar1.go", Line: 1},
	}
	var ends []End
	for _, hit := range hits {
		ends = append(ends, End{Path: hit.Path, Symbol: hit.Symbol, Line: hit.Line})
	}
	if !reflect.DeepEqual(ends, wantEnds) || utf8.RuneCount(data) > 3000 ||
		len(hits[2].Reasons) != 2 || hits[2].Reasons[1].To.Symbol != "Target" ||
		hits[2].Reasons[1].CallLine != 12 || hits[3].Reasons[0].Kind != "similarity" {
		t.Fatalf("mixed hits=%+v, chars=%d", hits, utf8.RuneCount(data))
	}
	excludeShownAddresses(groups, map[string][]source.LineRange{"z.go": {{Start: 4, End: 4}}})
	for _, hit := range firstScreen(nil, groups, false, words, false) {
		if hit.Path == "z.go" {
			t.Fatalf("shown address returned: %+v", hit)
		}
	}
}

func TestSearchDefinitionsAndCalls(t *testing.T) {
	for _, tc := range []struct {
		question string
		graph    *graph.Graph
		want     map[string]bool
	}{
		{"Worker", nil, map[string]bool{"worker": true}},
		{"Where is Worker used?", nil, map[string]bool{}},
		{"Where is Price used?", fixture(), map[string]bool{"price": true}},
		{"price.go", fixture(), map[string]bool{}},
		{"worker.go", &graph.Graph{Nodes: []graph.Node{{Name: "Go"}}}, map[string]bool{}},
		{"123", nil, map[string]bool{}},
	} {
		if got := questionNames(tc.question, tc.graph); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("questionNames(%q)=%v, want %v", tc.question, got, tc.want)
		}
	}
	for _, question := range []string{"Найди, где определена Price.", "Where is pkg.Price defined?"} {
		t.Run(question, func(t *testing.T) {
			r := search(t, Query{Question: question})
			found := false
			for _, hit := range r.Hits {
				if hit.Symbol == "Price" && hit.Path == "pkg/price.go" {
					found = true
				}
			}
			if !found {
				t.Fatalf("Price definition not found: %+v", r.Hits)
			}
		})
	}
	r := search(t, Query{Question: "Кто вызывает Cart.Total?"})
	if len(r.Hits) == 0 || r.Hits[0].Symbol != "Total" {
		t.Fatalf("Total support not found: %+v", r.Hits)
	}
	r = search(t, Query{Question: "pkg/price.go"})
	if len(r.Hits) != 4 {
		t.Fatalf("expected addresses in the requested file: %+v", r.Hits)
	}
	for _, hit := range r.Hits {
		if hit.Path != "pkg/price.go" {
			t.Fatalf("unexpected file in path search: %+v", r.Hits)
		}
	}
	g := &graph.Graph{Nodes: []graph.Node{
		{File: "price.go", Type: "file"},
		{File: "other.go", Type: "file"},
		{File: "pkg/price.go", Type: "file"},
		{File: "other/priceextra.go", Type: "file"},
		{File: "symbols.go", Name: "PriceExtraLong", Type: "function", Line: 1},
		{File: "symbols.go", Name: "pkg.PriceExtraLong", Type: "function", Line: 2},
		{File: "cmd/tool/main.go", Type: "file"},
		{File: "symbols.go", Name: "Go", Type: "function", Line: 3},
		{File: "symbols.go", Name: "historyGoalFor", Type: "function", Line: 4},
		{File: "symbols.go", Name: "goRead", Type: "function", Line: 5},
		{File: "symbols.go", Name: "parseGo", Type: "function", Line: 6},
		{File: "symbols.go", Name: "main.goHelper", Type: "function", Line: 7},
	}}
	for _, tc := range []struct {
		question string
		want     []End
	}{
		{"price.go.", []End{{Path: "price.go"}, {Path: "pkg/price.go"}}},
		{"missing/price.go", nil},
		{"price.g", []End{{Path: "pkg/price.go"}, {Path: "price.go"}}},
		{"pkg.PriceExtra", []End{{Path: "symbols.go", Symbol: "pkg.PriceExtraLong", Line: 2}}},
		{"MAIN.GO.", []End{{Path: "symbols.go", Symbol: "main.goHelper", Line: 7}, {Path: "cmd/tool/main.go"}}},
	} {
		t.Run(tc.question, func(t *testing.T) {
			hits := firstScreen(nil, graphHits(Query{Question: tc.question}, revision, g), false, nil, false)
			var got []End
			for _, hit := range hits {
				got = append(got, End{Path: hit.Path, Symbol: hit.Symbol, Line: hit.Line})
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	want := Hit{
		Path: "pkg/total.go", Symbol: "Total", Line: 10, Revision: revision,
		Reasons: []Reason{
			{Source: "graph", Kind: "calls", From: &End{Path: "pkg/total.go", Symbol: "Total", Line: 10}, To: &End{Path: "pkg/price.go", Symbol: "Price", Line: 3}, CallLine: 14},
			{Source: "graph", Kind: "calls", From: &End{Path: "pkg/total.go", Symbol: "Total", Line: 10}, To: &End{Path: "pkg/price.go", Symbol: "Price", Line: 3}, CallLine: 16},
		},
	}
	r = search(t, Query{Question: "Где определена Price?", Local: true})
	wantLocal := []Hit{
		{Path: "other/price.go", Symbol: "Price", Line: 7, Revision: revision, Reasons: []Reason{{Source: "graph", Kind: "definition"}}},
		{Path: "pkg/price.go", Symbol: "Price", Line: 3, Revision: revision, Reasons: []Reason{{Source: "graph", Kind: "definition"}}},
		{Path: "pkg/price.go", Symbol: "PriceExtra", Line: 20, Revision: revision, Reasons: []Reason{{Source: "graph", Kind: "definition"}}},
		{Path: "other/price.go", Revision: revision, Reasons: []Reason{{Source: "graph", Kind: "file"}}},
		{Path: "pkg/price.go", Revision: revision, Reasons: []Reason{{Source: "graph", Kind: "file"}}},
		want,
	}
	if !reflect.DeepEqual(r.Hits, wantLocal) {
		t.Fatalf("local got %+v, want %+v", r.Hits, wantLocal)
	}
	q := Query{Paths: []string{"pkg/price.go"}, Symbols: []string{"Price"}}
	r = search(t, q)
	if len(r.Hits) != 1 || r.Hits[0].Line != 3 || r.Hits[0].Symbol != "Price" {
		t.Fatal(r.Hits)
	}
	q.Relation, q.Direction = "calls", "incoming"
	r = search(t, q)
	if !reflect.DeepEqual(r.Hits, []Hit{want}) {
		t.Fatalf("got %+v", r.Hits)
	}
	q = Query{Paths: []string{"pkg/total.go"}, Symbols: []string{"Total"}, Relation: "calls", Direction: "outgoing"}
	r = search(t, q)
	if len(r.Hits) != 2 || r.Hits[0].Symbol != "Price" || r.Hits[1].Symbol != "Other" {
		t.Fatal(r.Hits)
	}
}

func TestFileRelations(t *testing.T) {
	for _, kind := range []string{"imports", "imports_via_reexport"} {
		t.Run(kind, func(t *testing.T) {
			r := search(t, Query{Paths: []string{"pkg/price.go"}, Symbols: []string{"Price"}, Relation: kind, Direction: "incoming"})
			want := Hit{Path: "pkg/total.go", Revision: revision, Reasons: []Reason{{
				Source: "graph", Kind: kind, From: &End{Path: "pkg/total.go"}, To: &End{Path: "pkg/price.go"},
			}}}
			if !reflect.DeepEqual(r.Hits, []Hit{want}) {
				t.Fatal(r.Hits)
			}
			data, err := json.Marshal(r.Hits)
			if err != nil || strings.Contains(string(data), `"line"`) {
				t.Fatalf("file address has a line: %s, %v", data, err)
			}
		})
	}
	r := search(t, Query{Paths: []string{"pkg/price.go"}, Relation: "contains", Direction: "outgoing"})
	if len(r.Hits) != 1 || r.Hits[0].Symbol != "Price" || r.Hits[0].Reasons[0].From.Path != "pkg/price.go" {
		t.Fatal(r.Hits)
	}
	r = search(t, Query{Paths: []string{"pkg/price.go"}, Symbols: []string{"Price"}, Relation: "contains", Direction: "incoming"})
	if len(r.Hits) != 1 || r.Hits[0].Path != "pkg/price.go" || r.Hits[0].Line != 0 {
		t.Fatal(r.Hits)
	}
	r = search(t, Query{Paths: []string{"pkg/total.go"}})
	if len(r.Hits) != 2 || r.Hits[0].Reasons[0].Kind != "file" {
		t.Fatal(r.Hits)
	}
}

func TestCoverageAndValidation(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		q    Query
		want string
	}{
		{Query{}, "question, path or symbol is required"},
		{Query{Before: revision, Symbols: []string{"Run"}, Relation: "calls", Direction: "incoming"}, "before cannot be combined with paths, symbols, relation or direction"},
		{Query{Question: "x", Ref: "refs/heads/topic", Revision: "HEAD"}, "ref and revision cannot be combined"},
		{Query{Question: "x", Worktree: true, Ref: "refs/heads/topic"}, "worktree cannot be combined with ref or revision"},
		{Query{Question: "x", Relation: "calls"}, "relation and direction must be provided together"},
		{Query{Question: "x", Direction: "incoming"}, "relation and direction must be provided together"},
		{Query{Question: "x", Relation: "nope", Direction: "incoming"}, `unknown relation "nope"`},
		{Query{Question: "x", Relation: "calls", Direction: "sideways"}, `unknown direction "sideways"`},
	} {
		if _, err := Search(ctx, tc.q, index.Store{Repo: t.TempDir()}); err == nil || err.Error() != tc.want {
			t.Fatalf("invalid query %+v: %v", tc.q, err)
		}
	}
}

func TestFirstScreenLimitsAndOrder(t *testing.T) {
	mentions := make(map[End]*candidate)
	for i := 0; i < 8; i++ {
		addCandidate(mentions, revision, End{Path: fmt.Sprintf("mention%d.go", i), Line: 1}, 0, 3, Reason{Source: "patch", Kind: "mention"})
	}
	addCandidate(mentions, revision, End{Path: "definition.go", Symbol: "Price", Line: 1}, 0, 3, Reason{Source: "graph", Kind: "definition"})
	addCandidate(mentions, revision, End{Path: "call.go", Symbol: "Caller", Line: 1}, 0, 0, Reason{Source: "graph", Kind: "calls", To: &End{Symbol: "Price"}})
	addCandidate(mentions, revision, End{Path: "similar.go", Line: 1}, 0, 0, Reason{Source: "semantic", Kind: "similarity"})
	selected := firstScreen(nil, mentions, true, questionWords("Price"), false)
	counts := make(map[string]int)
	for _, hit := range selected {
		for _, reason := range hit.Reasons {
			counts[reason.Kind]++
		}
	}
	if counts["mention"] != 2 || counts["definition"] != 1 || counts["calls"] != 1 || counts["similarity"] != 1 {
		t.Fatalf("reserved hits: %+v", selected)
	}
	g := &graph.Graph{}
	for i := 9; i >= 0; i-- {
		g.Nodes = append(g.Nodes, graph.Node{File: fmt.Sprintf("путь/%02d.go", i), Name: "Price", Type: "function", Line: i + 1})
	}
	hits := firstScreen(nil, graphHits(Query{Symbols: []string{"Price"}}, revision, g), false, nil, false)
	if len(hits) != 6 || hits[0].Path != "путь/00.go" || hits[5].Path != "путь/05.go" {
		t.Fatalf("%+v", hits)
	}
	for i, j := 0, len(g.Nodes)-1; i < j; i, j = i+1, j-1 {
		g.Nodes[i], g.Nodes[j] = g.Nodes[j], g.Nodes[i]
	}
	again := firstScreen(nil, graphHits(Query{Symbols: []string{"Price"}}, revision, g), false, nil, false)
	if !reflect.DeepEqual(hits, again) {
		t.Fatalf("order changed: %+v", again)
	}

	long := strings.Repeat("я", 700)
	g = &graph.Graph{Nodes: []graph.Node{
		{File: "anchor.go", Name: "Price", Type: "function", Line: 1},
		{File: long, Name: "Total", Type: "function", Line: 2},
	}}
	for i := 0; i < 8; i++ {
		g.Edges = append(g.Edges, graph.Edge{From: 1, To: 0, Kind: "calls", CallLine: i + 3})
	}
	hits = firstScreen(nil, graphHits(Query{Symbols: []string{"Price"}, Relation: "calls", Direction: "incoming"}, revision, g), false, nil, false)
	data, _ := json.Marshal(hits)
	if len(hits) != 1 || len(hits[0].Reasons) == 0 || len(hits[0].Reasons) >= 8 || utf8.RuneCount(data) > 3000 || len(data) <= 3000 {
		t.Fatalf("hits %d, reasons %+v, chars %d, bytes %d", len(hits), hits, utf8.RuneCount(data), len(data))
	}

	g = fixture()
	g.Nodes = append(g.Nodes, graph.Node{File: "third/price.go", Name: "Price", Type: "function", Line: 5})
	for i := 0; i < 100; i++ {
		g.Edges = append(g.Edges, graph.Edge{From: 5, To: 3, Kind: "calls", CallLine: i + 20})
	}
	groups, _, words := graphCandidates(Query{Question: "Price"}, revision, g)
	addSemanticMatches(groups, revision, []semantic.Match{{
		Occurrence: semantic.Occurrence{Path: "notes.md", StartLine: 4, EndLine: 6},
		Score:      0.9,
	}}, g)
	hits = firstScreen(nil, groups, false, words, false)
	data, _ = json.Marshal(hits)
	want := []End{
		{Path: "other/price.go", Symbol: "Price", Line: 7},
		{Path: "pkg/price.go", Symbol: "Price", Line: 3},
		{Path: "third/price.go", Symbol: "Price", Line: 5},
		{Path: "pkg/price.go", Symbol: "PriceExtra", Line: 20},
		{Path: "pkg/total.go", Symbol: "Total", Line: 10},
		{Path: "notes.md", Line: 4},
	}
	var got []End
	for _, hit := range hits {
		got = append(got, End{Path: hit.Path, Symbol: hit.Symbol, Line: hit.Line})
		if len(hit.Reasons) == 0 {
			t.Fatalf("address without reason: %+v", hit)
		}
	}
	if !reflect.DeepEqual(got, want) || hits[5].Reasons[0].Kind != "similarity" ||
		hits[4].Reasons[0].Kind != "calls" || utf8.RuneCount(data) > 3000 || len(hits[4].Reasons) >= 102 {
		t.Fatalf("hits %+v, chars %d", hits, utf8.RuneCount(data))
	}
	t.Logf("mixed hits: %+v; chars: %d", got, utf8.RuneCount(data))
}
