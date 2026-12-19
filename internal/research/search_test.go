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
	return Result{Hits: firstScreen(graphCandidates(q, revision, fixture()))}
}

func TestSearchDefinitionsAndCalls(t *testing.T) {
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
			result := Result{Hits: firstScreen(graphCandidates(Query{Question: tc.question}, revision, g))}
			var got []End
			for _, hit := range result.Hits {
				got = append(got, End{Path: hit.Path, Symbol: hit.Symbol, Line: hit.Line})
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	r = search(t, Query{Question: "Где определена Price?", Local: true})
	if len(r.Hits) < 3 || r.Hits[0].Symbol != "Price" || r.Hits[1].Symbol != "Price" || r.Hits[2].Symbol != "PriceExtra" {
		t.Fatalf("exact names should precede partial matches: %+v", r.Hits)
	}
	for _, hit := range r.Hits {
		kind := "definition"
		if hit.Symbol == "" {
			kind = "file"
		}
		if hit.Reasons[0].Source != "graph" || hit.Reasons[0].Kind != kind {
			t.Fatal(hit)
		}
	}
	q := Query{Paths: []string{"pkg/price.go"}, Symbols: []string{"Price"}}
	r = search(t, q)
	if len(r.Hits) != 1 || r.Hits[0].Line != 3 || r.Hits[0].Symbol != "Price" {
		t.Fatal(r.Hits)
	}
	q.Relation, q.Direction = "calls", "incoming"
	r = search(t, q)
	want := Hit{
		Path: "pkg/total.go", Symbol: "Total", Line: 10, Revision: revision,
		Reasons: []Reason{
			{Source: "graph", Kind: "calls", From: &End{Path: "pkg/total.go", Symbol: "Total", Line: 10}, To: &End{Path: "pkg/price.go", Symbol: "Price", Line: 3}, CallLine: 14},
			{Source: "graph", Kind: "calls", From: &End{Path: "pkg/total.go", Symbol: "Total", Line: 10}, To: &End{Path: "pkg/price.go", Symbol: "Price", Line: 3}, CallLine: 16},
		},
	}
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
	g := &graph.Graph{}
	for i := 9; i >= 0; i-- {
		g.Nodes = append(g.Nodes, graph.Node{File: fmt.Sprintf("путь/%02d.go", i), Name: "Price", Type: "function", Line: i + 1})
	}
	hits := firstScreen(graphCandidates(Query{Symbols: []string{"Price"}}, revision, g))
	if len(hits) != 6 || hits[0].Path != "путь/00.go" || hits[5].Path != "путь/05.go" {
		t.Fatalf("%+v", hits)
	}
	for i, j := 0, len(g.Nodes)-1; i < j; i, j = i+1, j-1 {
		g.Nodes[i], g.Nodes[j] = g.Nodes[j], g.Nodes[i]
	}
	again := firstScreen(graphCandidates(Query{Symbols: []string{"Price"}}, revision, g))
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
	hits = firstScreen(graphCandidates(Query{Symbols: []string{"Price"}, Relation: "calls", Direction: "incoming"}, revision, g))
	data, _ := json.Marshal(hits)
	if len(hits) != 1 || len(hits[0].Reasons) == 0 || len(hits[0].Reasons) >= 8 || utf8.RuneCount(data) > 3000 || len(data) <= 3000 {
		t.Fatalf("hits %d, reasons %+v, chars %d, bytes %d", len(hits), hits, utf8.RuneCount(data), len(data))
	}
}
