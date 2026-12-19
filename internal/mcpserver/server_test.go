package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/YegorMy/helios/internal/research"
	"github.com/YegorMy/helios/internal/source"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestResearchCode(t *testing.T) {
	const before = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const target = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	ctx := context.Background()
	queries := make(chan research.Query, 4)
	server := New(func(ctx context.Context, query research.Query) (research.Result, error) {
		queries <- query
		switch {
		case query.Question == "fail":
			return research.Result{}, errors.New("search unavailable")
		case query.Question == "empty":
			return research.Result{Graph: research.Coverage{Status: "unavailable"}, Semantic: research.Coverage{Status: "unavailable"}}, nil
		case query.Before != "":
			return research.Result{
				BeforeGraph: &research.Coverage{Status: "exact", Revision: before},
				Graph:       research.Coverage{Status: "exact", Revision: target},
				Semantic:    research.Coverage{Status: "unavailable", Reason: "local"},
				Hits: []research.Hit{
					{Path: "pkg/total.go", Line: 14, EndLine: 15, Revision: before, Reasons: []research.Reason{{Source: "git", Kind: "modified"}}},
					{
						Path: "pkg/total.go", Line: 12, Symbol: "Total", Revision: target,
						Reasons: []research.Reason{{
							Source: "graph", Kind: "calls", CallLine: 14, Change: "added",
							From: &research.End{Path: "pkg/total.go", Symbol: "Total", Line: 12},
							To:   &research.End{Path: "pkg/price.go", Symbol: "Price", Line: 3},
						}},
					},
				},
			}, nil
		default:
			return research.Result{
				Graph:    research.Coverage{Status: "exact", Revision: "abc123"},
				Semantic: research.Coverage{Status: "unavailable", Reason: "local"},
				Hits: []research.Hit{{
					Path: "pkg/total.go", Line: 12, Symbol: "Total", Revision: "abc123", Worktree: query.Worktree,
					Reasons: []research.Reason{{
						Source: "graph", Kind: "calls", CallLine: 14,
						From: &research.End{Path: "pkg/total.go", Symbol: "Total", Line: 12},
						To:   &research.End{Path: "pkg/price.go", Symbol: "Price", Line: 3},
					}},
				}},
			}, nil
		}
	})
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { serverSession.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })

	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 1 || list.Tools[0].Name != "research_code" {
		t.Fatalf("tools: %+v", list.Tools)
	}
	const description = "Find code by question, paths or symbols. To follow a link, set relation (calls, imports, imports_via_reexport, contains) and direction (incoming or outgoing). Choose one target: revision for a Git expression (default: HEAD), ref for a full ref name at its current tip, or worktree=true for files on disk. For worktree hits, revision is the underlying HEAD; read the lines on disk. To compare a commit with the target, set before to its full commit SHA and omit paths, symbols, relation and direction. In comparisons, name a symbol in the question to prioritize matching calls or patch hints, even in local mode. A question also searches the target by meaning unless local is true. Check before_graph for the starting commit and graph for the target. Use before_shown and shown to exclude lines already seen in the starting commit and target respectively. Paths are relative to the Git root. Line ranges start at 1 and include both ends. Set local to true to disable all semantic search."
	if list.Tools[0].Description != description {
		t.Fatalf("description: %q", list.Tools[0].Description)
	}
	schemaJSON, err := json.Marshal(list.Tools[0].InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
		Required   []string       `json:"required"`
	}
	if err := json.Unmarshal(schemaJSON, &schema); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"question", "before", "before_shown", "revision", "ref", "worktree", "paths", "symbols", "relation", "direction", "local", "shown"} {
		if _, ok := schema.Properties[name]; !ok {
			t.Errorf("missing input property %q", name)
		}
	}
	if len(schema.Properties) != 12 || len(schema.Required) != 0 {
		t.Fatalf("input schema: %s", schemaJSON)
	}

	for _, query := range []research.Query{
		{Question: "Where is the price computed?", Worktree: true, Shown: source.ShownLines{"pkg/price.go": {{Start: 3, End: 5}}}},
		{Symbols: []string{"Price"}, Paths: []string{"pkg/price.go"}, Relation: "calls", Direction: "incoming", Local: true, Revision: "abc123"},
		{Before: before, Revision: target, Local: true, BeforeShown: source.ShownLines{"pkg/total.go": {{Start: 1, End: 2}}}, Shown: source.ShownLines{"pkg/total.go": {{Start: 3, End: 5}}}},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "research_code", Arguments: query})
		if err != nil {
			t.Fatal(err)
		}
		if result.IsError {
			t.Fatalf("unexpected tool error: %+v", result.Content)
		}
		if got := <-queries; !reflect.DeepEqual(got, query) {
			t.Fatalf("query: got %+v, want %+v", got, query)
		}
		got, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var actual, expected any
		if err := json.Unmarshal(got, &actual); err != nil {
			t.Fatal(err)
		}
		want := `{"graph":{"status":"exact","revision":"abc123"},"semantic":{"status":"unavailable","reason":"local"},"hits":[{"path":"pkg/total.go","line":12,"symbol":"Total","revision":"abc123","reasons":[{"source":"graph","kind":"calls","from":{"path":"pkg/total.go","symbol":"Total","line":12},"to":{"path":"pkg/price.go","symbol":"Price","line":3},"call_line":14}]}]}`
		if query.Worktree {
			want = strings.Replace(want, `"revision":"abc123","reasons"`, `"revision":"abc123","worktree":true,"reasons"`, 1)
		}
		if query.Before != "" {
			want = `{"before_graph":{"status":"exact","revision":"` + before + `"},"graph":{"status":"exact","revision":"` + target + `"},"semantic":{"status":"unavailable","reason":"local"},"hits":[{"path":"pkg/total.go","line":14,"end_line":15,"revision":"` + before + `","reasons":[{"source":"git","kind":"modified"}]},{"path":"pkg/total.go","line":12,"symbol":"Total","revision":"` + target + `","reasons":[{"source":"graph","kind":"calls","from":{"path":"pkg/total.go","symbol":"Total","line":12},"to":{"path":"pkg/price.go","symbol":"Price","line":3},"call_line":14,"change":"added"}]}]}`
		}
		if err := json.Unmarshal([]byte(want), &expected); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(actual, expected) {
			t.Fatalf("result: %s, want %s", got, want)
		}
		if len(result.Content) != 1 {
			t.Fatalf("SDK content: %+v", result.Content)
		}
	}

	empty, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "research_code", Arguments: research.Query{Question: "empty"}})
	if err != nil {
		t.Fatal(err)
	}
	<-queries
	raw, err := json.Marshal(empty.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Hits json.RawMessage `json:"hits"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if empty.IsError || string(decoded.Hits) != "[]" {
		t.Fatalf("empty result: %s", raw)
	}

	failure, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "research_code", Arguments: research.Query{Question: "fail"}})
	if err != nil {
		t.Fatal(err)
	}
	<-queries
	if !failure.IsError || len(failure.Content) != 1 {
		t.Fatalf("error result: %+v", failure)
	}
	text, ok := failure.Content[0].(*mcp.TextContent)
	if !ok || text.Text != "search unavailable" {
		t.Fatalf("error content: %+v", failure.Content)
	}
}
