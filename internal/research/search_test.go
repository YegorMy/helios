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

func search(t *testing.T, q GraphQuery) GraphResult {
	t.Helper()
	return GraphResult{Hits: firstScreen(nil, graphCandidates(q, revision, fixture()), false)}
}

func TestSearchDefinitionsAndCalls(t *testing.T) {
	q := GraphQuery{Paths: []string{"pkg/price.go"}, Symbols: []string{"Price"}}
	r := search(t, q)
	if len(r.Hits) != 1 || r.Hits[0].Line != 3 || r.Hits[0].Symbol != "Price" {
		t.Fatal(r.Hits)
	}
	q.Relation, q.Direction = "calls", "incoming"
	r = search(t, q)
	want := Hit{Path: "pkg/total.go", Symbol: "Total", Line: 10, Revision: revision, Reasons: []Reason{
		{Source: "graph", Kind: "calls", From: &End{Path: "pkg/total.go", Symbol: "Total", Line: 10}, To: &End{Path: "pkg/price.go", Symbol: "Price", Line: 3}, CallLine: 14},
		{Source: "graph", Kind: "calls", From: &End{Path: "pkg/total.go", Symbol: "Total", Line: 10}, To: &End{Path: "pkg/price.go", Symbol: "Price", Line: 3}, CallLine: 16},
	}}
	if !reflect.DeepEqual(r.Hits, []Hit{want}) {
		t.Fatalf("incoming: %+v", r.Hits)
	}
	q = GraphQuery{Paths: []string{"pkg/total.go"}, Symbols: []string{"Total"}, Relation: "calls", Direction: "outgoing"}
	r = search(t, q)
	if len(r.Hits) != 2 || r.Hits[0].Symbol != "Price" || r.Hits[1].Symbol != "Other" || r.Hits[0].Reasons[0].CallLine != 14 {
		t.Fatalf("outgoing: %+v", r.Hits)
	}
	groups := graphCandidates(q, revision, fixture())
	excludeShownAddresses(groups, source.ShownLines{"pkg/price.go": {{Start: 3, End: 3}}})
	if hits := firstScreen(nil, groups, false); len(hits) != 1 || hits[0].Symbol != "Other" {
		t.Fatal(hits)
	}
	if hits := search(t, GraphQuery{Symbols: []string{"price"}}).Hits; len(hits) != 0 {
		t.Fatal(hits)
	}
}

func TestFileRelations(t *testing.T) {
	for _, kind := range []string{"imports", "imports_via_reexport"} {
		t.Run(kind, func(t *testing.T) {
			r := search(t, GraphQuery{Paths: []string{"pkg/price.go"}, Symbols: []string{"Price"}, Relation: kind, Direction: "incoming"})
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
	r := search(t, GraphQuery{Paths: []string{"pkg/price.go"}, Relation: "contains", Direction: "outgoing"})
	if len(r.Hits) != 1 || r.Hits[0].Symbol != "Price" || r.Hits[0].Reasons[0].From.Path != "pkg/price.go" {
		t.Fatal(r.Hits)
	}
	r = search(t, GraphQuery{Paths: []string{"pkg/price.go"}, Symbols: []string{"Price"}, Relation: "contains", Direction: "incoming"})
	if len(r.Hits) != 1 || r.Hits[0].Path != "pkg/price.go" || r.Hits[0].Line != 0 {
		t.Fatal(r.Hits)
	}
	r = search(t, GraphQuery{Paths: []string{"pkg/total.go"}})
	if len(r.Hits) != 2 || r.Hits[0].Reasons[0].Kind != "file" {
		t.Fatal(r.Hits)
	}
}

func TestCoverageAndValidation(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		q    GraphQuery
		want string
	}{
		{GraphQuery{}, "path or symbol is required"},
		{GraphQuery{Before: revision, Symbols: []string{"Run"}}, "before cannot be combined with paths, symbols, relation or direction"},
		{GraphQuery{Symbols: []string{"x"}, Ref: "refs/heads/topic", Revision: "HEAD"}, "ref and revision cannot be combined"},
		{GraphQuery{Symbols: []string{"x"}, Worktree: true, Ref: "refs/heads/topic"}, "worktree cannot be combined with ref or revision"},
		{GraphQuery{Symbols: []string{"x"}, Relation: "calls"}, "relation and direction must be provided together"},
		{GraphQuery{Symbols: []string{"x"}, Direction: "incoming"}, "relation and direction must be provided together"},
		{GraphQuery{Symbols: []string{"x"}, Relation: "nope", Direction: "incoming"}, `unknown relation "nope"`},
		{GraphQuery{Symbols: []string{"x"}, Relation: "calls", Direction: "sideways"}, `unknown direction "sideways"`},
	} {
		if _, err := Graph(ctx, tc.q, index.Store{Repo: t.TempDir()}); err == nil || err.Error() != tc.want {
			t.Fatalf("invalid query %+v: %v", tc.q, err)
		}
	}
	if _, err := Vector(ctx, VectorQuery{Question: " "}, index.Store{}); err == nil || err.Error() != "question is required" {
		t.Fatal(err)
	}
}

func TestFirstScreenLimitsAndOrder(t *testing.T) {
	g := &graph.Graph{}
	for i := 9; i >= 0; i-- {
		g.Nodes = append(g.Nodes, graph.Node{File: fmt.Sprintf("путь/%02d.go", i), Name: "Price", Type: "function", Line: i + 1})
	}
	q := GraphQuery{Symbols: []string{"Price"}}
	hits := firstScreen(nil, graphCandidates(q, revision, g), false)
	if len(hits) != 6 || hits[0].Path != "путь/00.go" || hits[5].Path != "путь/05.go" {
		t.Fatal(hits)
	}
	for i, j := 0, len(g.Nodes)-1; i < j; i, j = i+1, j-1 {
		g.Nodes[i], g.Nodes[j] = g.Nodes[j], g.Nodes[i]
	}
	if again := firstScreen(nil, graphCandidates(q, revision, g), false); !reflect.DeepEqual(hits, again) {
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
	q = GraphQuery{Symbols: []string{"Price"}, Relation: "calls", Direction: "incoming"}
	hits = firstScreen(nil, graphCandidates(q, revision, g), false)
	data, _ := json.Marshal(hits)
	if len(hits) != 1 || len(hits[0].Reasons) == 0 || len(hits[0].Reasons) >= 8 || utf8.RuneCount(data) > 3000 || len(data) <= 3000 {
		t.Fatalf("hits %d, reasons %+v, chars %d, bytes %d", len(hits), hits, utf8.RuneCount(data), len(data))
	}
}
