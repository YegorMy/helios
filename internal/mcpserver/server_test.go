package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/YegorMy/helios/internal/research"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSearchTools(t *testing.T) {
	ctx := context.Background()
	var vector research.VectorQuery
	var graph research.GraphQuery
	server := New(func(_ context.Context, q research.VectorQuery) (research.VectorResult, error) {
		vector = q
		return research.VectorResult{Semantic: research.Coverage{Status: "exact", Revision: "abc"}}, nil
	}, func(_ context.Context, q research.GraphQuery) (research.GraphResult, error) {
		graph = q
		return research.GraphResult{Graph: research.Coverage{Status: "exact", Revision: "abc"}}, nil
	})
	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { serverSession.Close() })
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	list, err := session.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 2 {
		t.Fatalf("tools: %+v %v", list, err)
	}
	schemas := map[string]struct {
		properties []string
		required   []string
		output     []string
	}{
		"vector_search": {[]string{"question", "revision", "ref", "worktree", "shown"}, []string{"question"}, []string{"semantic", "usage", "hits"}},
		"graph_search":  {[]string{"before", "before_shown", "revision", "ref", "worktree", "path", "symbol", "relation", "direction", "shown"}, nil, []string{"before_graph", "graph", "hits"}},
	}
	for _, tool := range list.Tools {
		want, ok := schemas[tool.Name]
		if !ok {
			t.Fatalf("unexpected tool %s", tool.Name)
		}
		for _, check := range []struct {
			schema     any
			properties []string
		}{{tool.InputSchema, want.properties}, {tool.OutputSchema, want.output}} {
			raw, err := json.Marshal(check.schema)
			if err != nil {
				t.Fatal(err)
			}
			var schema struct {
				Properties map[string]any `json:"properties"`
				Required   []string       `json:"required"`
			}
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			if len(schema.Properties) != len(check.properties) {
				t.Fatalf("%s schema: %s", tool.Name, raw)
			}
			for _, p := range check.properties {
				if _, ok := schema.Properties[p]; !ok {
					t.Errorf("%s missing %s: %s", tool.Name, p, raw)
				}
			}
			if reflect.DeepEqual(check.properties, want.properties) && !reflect.DeepEqual(schema.Required, want.required) {
				t.Errorf("%s required: %s", tool.Name, raw)
			}
		}
		delete(schemas, tool.Name)
	}
	vq := research.VectorQuery{Question: "price calculation", Worktree: true}
	gq := research.GraphQuery{Symbol: "Price", Path: "price.go", Relation: "calls", Direction: "incoming", Revision: "abc"}
	for _, tc := range []struct {
		name  string
		query any
	}{
		{"vector_search", vq},
		{"graph_search", map[string]string{
			"symbol": "Price", "path": "price.go", "relation": "calls", "direction": "incoming", "revision": "abc",
		}},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.query})
		if err != nil || result.IsError {
			t.Fatalf("%s: %+v %v", tc.name, result, err)
		}
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var output struct {
			Hits json.RawMessage `json:"hits"`
		}
		if err := json.Unmarshal(raw, &output); err != nil || string(output.Hits) != "[]" {
			t.Fatalf("%s: %s %v", tc.name, raw, err)
		}
	}
	if !reflect.DeepEqual(vector, vq) || !reflect.DeepEqual(graph, gq) {
		t.Fatalf("queries: %+v %+v", vector, graph)
	}
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"vector_search", map[string]any{}},
		{"vector_search", map[string]any{"question": "price", "symbol": "Price"}},
		{"graph_search", map[string]any{"symbol": "Price", "question": "price"}},
		{"graph_search", map[string]any{"symbols": []string{"Price"}, "paths": []string{"price.go"}}},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if err == nil && !result.IsError {
			t.Errorf("%s accepted %+v", tc.name, tc.args)
		}
	}
}
