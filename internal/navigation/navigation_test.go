package navigation

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/lspview"
	"github.com/YegorMy/helios/internal/source"
	"github.com/owenrumney/go-lsp/client"
)

func testClient(t *testing.T, reply func(string, json.RawMessage) any) *client.Client {
	t.Helper()
	a, b := net.Pipe()
	go func() {
		defer b.Close()
		reader := bufio.NewReader(b)
		for {
			length := 0
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if line == "\r\n" {
					break
				}
				if strings.HasPrefix(strings.ToLower(line), "content-length:") {
					length, _ = strconv.Atoi(strings.TrimSpace(strings.SplitN(line, ":", 2)[1]))
				}
			}
			data := make([]byte, length)
			if _, err := io.ReadFull(reader, data); err != nil {
				return
			}
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if json.Unmarshal(data, &msg) != nil || len(msg.ID) == 0 {
				continue
			}
			var result any
			switch msg.Method {
			case "initialize":
				result = map[string]any{"capabilities": map[string]any{"documentSymbolProvider": true, "definitionProvider": true, "referencesProvider": true, "callHierarchyProvider": true}}
			case "shutdown":
				result = nil
			default:
				result = reply(msg.Method, msg.Params)
			}
			body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
			if _, err := fmt.Fprintf(b, "Content-Length: %d\r\n\r\n%s", len(body), body); err != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, err := client.Dial(ctx, client.Config{Transport: func(context.Context) (io.ReadWriteCloser, error) { return a, nil }, ShutdownTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestNavigationLocationsAndHierarchy(t *testing.T) {
	docs := lspview.Documents{Root: t.TempDir(), Snapshot: source.Snapshot{
		Files:   map[string][]byte{"caller.go": []byte("😀 calls"), "callee.go": []byte("function")},
		Skipped: map[string]string{"large.go": "size"},
	}}
	caller, callee := string(docs.URI("caller.go")), string(docs.URI("callee.go"))
	span := func(start, end int) map[string]any {
		return map[string]any{"start": map[string]int{"line": 0, "character": start}, "end": map[string]int{"line": 0, "character": end}}
	}
	item := func(uri, name string) map[string]any {
		return map[string]any{"name": name, "kind": 12, "uri": uri, "range": span(0, 8), "selectionRange": span(0, 3), "data": map[string]int{"token": 42}}
	}
	c := testClient(t, func(method string, raw json.RawMessage) any {
		switch method {
		case "textDocument/documentSymbol":
			return []any{map[string]any{"name": "outer", "kind": 12, "range": span(0, 8), "selectionRange": span(0, 3), "children": []any{map[string]any{"name": "inner", "kind": 12, "range": span(4, 8), "selectionRange": span(5, 8)}}}}
		case "textDocument/references":
			if !strings.Contains(string(raw), `"includeDeclaration":false`) {
				t.Errorf("references params: %s", raw)
			}
			return []any{map[string]any{"uri": caller, "range": span(3, 4)}, map[string]any{"uri": caller, "range": span(6, 7)}, map[string]any{"uri": caller, "range": span(3, 4)}, map[string]any{"uri": "file:///outside.go", "range": span(0, 1)}}
		case "textDocument/definition":
			return map[string]any{"uri": callee, "range": span(0, 3)}
		case "textDocument/prepareCallHierarchy":
			return []any{item(caller, "caller")}
		case "callHierarchy/outgoingCalls":
			if !strings.Contains(string(raw), `"token":42`) {
				t.Errorf("lost hierarchy data: %s", raw)
			}
			return []any{map[string]any{"to": item(callee, "callee"), "fromRanges": []any{span(3, 4), span(6, 7)}}}
		case "callHierarchy/incomingCalls":
			return []any{map[string]any{"from": item(callee, "callee"), "fromRanges": []any{span(4, 5)}}}
		}
		t.Errorf("unexpected method %s", method)
		return nil
	})
	got := Run(context.Background(), c, docs, []Request{
		{Op: "symbols", Path: "caller.go"},
		{Op: "references", Path: "caller.go", Symbol: "inner", Limit: 1},
		{Op: "outgoing", Path: "caller.go", Line: 1, Column: 1},
		{Op: "incoming", Path: "caller.go", Line: 1, Column: 1},
		{Op: "definition", Path: "caller.go", Line: 1, Column: 4},
		{Op: "symbols", Path: "large.go"},
	})
	if len(got[0].Hits) != 2 || got[0].Hits[1].Column != 6 {
		t.Fatalf("nested symbols: %+v", got[0])
	}
	r := got[1]
	if r.Status != "ok" || r.Total != 2 || r.External != 1 || r.Next == nil || *r.Next != 1 || r.Hits[0].Column != 4 || r.Hits[0].Length != 1 || r.Target.Column != 6 {
		t.Fatalf("references: %+v", r)
	}
	r = got[2]
	if len(r.Hits) != 2 || r.Hits[1].Column != 7 || r.Hits[0].Path != "caller.go" || r.Hits[0].From.Path != "caller.go" || r.Hits[0].To.Path != "callee.go" {
		t.Fatalf("outgoing: %+v", r)
	}
	r = got[3]
	if len(r.Hits) != 1 || r.Hits[0].Path != "callee.go" || r.Hits[0].From.Path != "callee.go" || r.Hits[0].To.Path != "caller.go" {
		t.Fatalf("incoming: %+v", r)
	}
	if got[4].Status != "ok" || len(got[4].Hits) != 1 || got[4].Hits[0].Path != "callee.go" || got[5].Status != "error" || !strings.Contains(got[5].Message, "size") {
		t.Fatalf("definition/skip: %+v", got[4:])
	}
}

func TestHierarchyPrepareEmptyExternalAndNoCalls(t *testing.T) {
	for _, op := range []string{"incoming", "outgoing"} {
		for _, tc := range []struct {
			name, uri, status, message string
			external                   int
			calls                      bool
		}{
			{name: "empty", status: "error", message: "no hierarchy target at position; provide the function name position"},
			{name: "external", uri: "file:///outside.go", status: "error", message: "hierarchy target is outside the snapshot", external: 1},
			{name: "no calls", uri: "internal", status: "ok", calls: true},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				docs := lspview.Documents{Root: t.TempDir(), Snapshot: source.Snapshot{Files: map[string][]byte{"a.go": []byte("a")}}}
				uri := tc.uri
				if uri == "internal" {
					uri = string(docs.URI("a.go"))
				}
				methods := make(chan string, 3)
				c := testClient(t, func(method string, _ json.RawMessage) any {
					methods <- method
					if method == "textDocument/prepareCallHierarchy" {
						if uri == "" {
							return []any{}
						}
						span := map[string]any{"start": map[string]int{"line": 0, "character": 0}, "end": map[string]int{"line": 0, "character": 1}}
						return []any{map[string]any{"name": "a", "kind": 12, "uri": uri, "range": span, "selectionRange": span}}
					}
					return []any{}
				})
				r := Run(context.Background(), c, docs, []Request{{Op: op, Path: "a.go", Line: 1, Column: 1}})[0]
				if r.Status != tc.status || r.Message != tc.message || r.External != tc.external || r.Total != 0 || r.Hits == nil || len(r.Hits) != 0 {
					t.Fatalf("result: %+v", r)
				}
				if method := <-methods; method != "textDocument/prepareCallHierarchy" {
					t.Fatalf("first method: %s", method)
				}
				if tc.calls {
					select {
					case method := <-methods:
						if method != "callHierarchy/"+op+"Calls" {
							t.Fatalf("call method: %s", method)
						}
					default:
						t.Fatal("missing call hierarchy request")
					}
				}
				select {
				case method := <-methods:
					t.Fatalf("unexpected method: %s", method)
				default:
				}
			})
		}
	}
}

func TestRetryAndPagination(t *testing.T) {
	n := 0
	err := retry(context.Background(), func() error {
		n++
		return errors.New("jsonrpc error -32801: modified")
	})
	if err == nil || n != 4 {
		t.Fatalf("retry count %d, error %v", n, err)
	}
	n = 0
	_ = retry(context.Background(), func() error {
		n++
		return errors.New("jsonrpc error -32603: mentions -32801: modified")
	})
	if n != 1 {
		t.Fatalf("unrelated error retried %d times", n)
	}
	hits := []Hit{{Address: Address{Path: "a", Line: 1, Column: 5}}, {Address: Address{Path: "a", Line: 1, Column: 2}}, {Address: Address{Path: "a", Line: 1, Column: 5}}}
	r := finish(Result{Hits: []Hit{}}, Request{Limit: 1, Offset: 1}, hits)
	if r.Total != 2 || len(r.Hits) != 1 || r.Hits[0].Column != 5 || r.Next != nil {
		t.Fatalf("pagination: %+v", r)
	}
}

func TestAmbiguityAndMultiline(t *testing.T) {
	docs := lspview.Documents{Root: t.TempDir(), Snapshot: source.Snapshot{Files: map[string][]byte{"a.go": []byte("a")}}}
	uri := string(docs.URI("a.go"))
	c := testClient(t, func(method string, raw json.RawMessage) any {
		start := map[string]int{"line": 0, "character": 1}
		end := map[string]int{"line": 2, "character": 4}
		span := map[string]any{"start": start, "end": end}
		switch method {
		case "textDocument/documentSymbol":
			return []any{
				map[string]any{"name": "same", "kind": 12, "range": span, "selectionRange": span},
				map[string]any{"name": "same", "kind": 12, "range": span, "selectionRange": map[string]any{"start": end, "end": end}},
			}
		case "textDocument/prepareCallHierarchy":
			return []any{
				map[string]any{"name": "a", "kind": 12, "uri": uri, "range": span, "selectionRange": span},
				map[string]any{"name": "outside", "kind": 12, "uri": "file:///outside.go", "range": span, "selectionRange": span},
			}
		}
		t.Errorf("unexpected method %s", method)
		return nil
	})
	results := Run(context.Background(), c, docs, []Request{
		{Op: "references", Path: "a.go", Symbol: "same"},
		{Op: "incoming", Path: "a.go", Line: 1, Column: 2},
	})
	if r := results[0]; r.Status != "ambiguous" || r.Total != 2 || r.Hits[0].EndLine != 3 || r.Hits[0].EndColumn != 5 {
		t.Fatalf("symbol ambiguity: %+v", r)
	}
	if r := results[1]; r.Status != "ambiguous" || r.Total != 1 || r.External != 1 {
		t.Fatalf("hierarchy ambiguity: %+v", r)
	}
}

func TestJavaScriptSupplement(t *testing.T) {
	docs := lspview.Documents{Root: t.TempDir(), Snapshot: source.Snapshot{Files: map[string][]byte{
		"lib.js": []byte("load"), "use.js": []byte("load()\n'😀', load?.()"),
		"lib.go": []byte("load"), "use.go": []byte("load()"),
	}}}
	span := func(line, start int) map[string]any {
		return map[string]any{"start": map[string]int{"line": line, "character": start}, "end": map[string]int{"line": line, "character": start + 4}}
	}
	item := func(file string) map[string]any {
		return map[string]any{"name": "load", "kind": 12, "uri": string(docs.URI(file)), "range": span(0, 0), "selectionRange": span(0, 0)}
	}
	var methods []string
	target := "lib.js"
	c := testClient(t, func(method string, raw json.RawMessage) any {
		methods = append(methods, method)
		switch method {
		case "textDocument/prepareCallHierarchy":
			return []any{item(target)}
		case "callHierarchy/incomingCalls":
			return []any{map[string]any{"from": item("use.js"), "fromRanges": []any{span(0, 0)}}}
		case "textDocument/definition":
			if !strings.Contains(string(raw), `"position":{"line":1,"character":6}`) {
				t.Errorf("definition params: %s", raw)
			}
			return map[string]any{"uri": string(docs.URI("lib.js")), "range": span(0, 0)}
		case "textDocument/documentSymbol":
			return []any{}
		}
		t.Errorf("unexpected method %s", method)
		return nil
	})
	r := Run(context.Background(), c, docs, []Request{{Op: "incoming", Path: "lib.js", Line: 1, Column: 1}})[0]
	if r.Status != "ok" || r.Total != 2 || r.Hits[1].Line != 2 || r.Hits[1].Column != 7 || r.Hits[1].From.Symbol != "use.js" {
		t.Fatalf("supplement: %+v", r)
	}
	if got := strings.Join(methods, " "); strings.Count(got, "textDocument/definition") != 1 {
		t.Fatalf("methods: %s", got)
	}
	methods, target = nil, "lib.go"
	Run(context.Background(), c, docs, []Request{{Op: "incoming", Path: "lib.go", Line: 1, Column: 1}})
	if got := strings.Join(methods, " "); got != "textDocument/prepareCallHierarchy callHierarchy/incomingCalls" {
		t.Fatalf("go methods: %s", got)
	}
}
