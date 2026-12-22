package navigation

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/owenrumney/go-lsp/client"
	"github.com/owenrumney/go-lsp/lsp"

	"github.com/YegorMy/helios/internal/lspview"
)

type Request struct {
	Op     string `json:"op"`
	Path   string `json:"path"`
	Symbol string `json:"symbol,omitempty"`
	Line   int    `json:"line,omitempty"`
	Column int    `json:"column,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type Address struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Column    int    `json:"column"`
	Length    int    `json:"length,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	EndColumn int    `json:"end_column,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
}

type Hit struct {
	Address
	From *Address `json:"from,omitempty"`
	To   *Address `json:"to,omitempty"`
}

type Result struct {
	Op       string   `json:"op"`
	Status   string   `json:"status"`
	Message  string   `json:"message,omitempty"`
	Target   *Address `json:"target,omitempty"`
	Hits     []Hit    `json:"hits"`
	Total    int      `json:"total"`
	External int      `json:"external"`
	Next     *int     `json:"next,omitempty"`
}

func Run(ctx context.Context, c *client.Client, docs lspview.Documents, requests []Request) []Result {
	results := make([]Result, 0, len(requests))
	for _, req := range requests {
		results = append(results, run(ctx, c, &docs, req))
	}
	return results
}

func run(ctx context.Context, c *client.Client, docs *lspview.Documents, req Request) Result {
	r := Result{Op: req.Op, Status: "ok", Hits: []Hit{}}
	fail := func(status, message string) Result {
		r.Status, r.Message = status, message
		return r
	}
	if req.Path == "" || req.Offset < 0 || req.Limit < 0 {
		return fail("error", "path is required and offset and limit must be non-negative")
	}
	if reason, ok := docs.Snapshot.Skipped[req.Path]; ok {
		return fail("error", "file excluded from snapshot: "+reason)
	}
	if _, ok := docs.Snapshot.Files[req.Path]; !ok {
		return fail("error", "file is not in snapshot")
	}
	if req.Op != "symbols" && req.Op != "definition" && req.Op != "references" && req.Op != "incoming" && req.Op != "outgoing" {
		return fail("error", "unknown operation")
	}
	if req.Op == "symbols" {
		if req.Symbol != "" || req.Line != 0 || req.Column != 0 {
			return fail("error", "symbols takes a path, not a target")
		}
	} else if req.Op == "definition" {
		if req.Symbol != "" || req.Line < 1 || req.Column < 1 {
			return fail("error", "definition requires line and column")
		}
	} else if (req.Symbol == "" && (req.Line < 1 || req.Column < 1)) ||
		(req.Symbol != "" && (req.Line != 0 || req.Column != 0)) {
		return fail("error", "provide either symbol or line and column")
	}
	uri := docs.URI(req.Path)
	language := lspview.LanguageID(req.Path)
	supports := func(method string) bool { return c.Supports(method, uri, language) }
	symbols := func() ([]Hit, error) {
		if !supports("textDocument/documentSymbol") {
			return nil, errUnsupported("textDocument/documentSymbol")
		}
		var values []lsp.DocumentSymbol
		err := retry(ctx, func() error {
			var err error
			values, err = c.DocumentSymbol(ctx, uri)
			return err
		})
		var hits []Hit
		var visit func([]lsp.DocumentSymbol)
		visit = func(items []lsp.DocumentSymbol) {
			for _, item := range items {
				hits = append(hits, Hit{Address: address(req.Path, item.SelectionRange, item.Name)})
				visit(item.Children)
			}
		}
		visit(values)
		return hits, err
	}
	if req.Op == "symbols" {
		hits, err := symbols()
		if err != nil {
			return failed(r, err)
		}
		return finish(r, req, hits)
	}
	pos := lsp.Position{Line: req.Line - 1, Character: req.Column - 1}
	if req.Symbol != "" {
		hits, err := symbols()
		if err != nil {
			return failed(r, err)
		}
		var matches []Hit
		for _, hit := range hits {
			if hit.Symbol == req.Symbol {
				matches = append(matches, hit)
			}
		}
		matches = unique(matches)
		if len(matches) == 0 {
			return fail("error", "symbol not found in document symbols")
		}
		if matches, err = declaredMatches(ctx, c, docs, req.Path, matches); err != nil {
			return failed(r, err)
		}
		if len(matches) > 1 {
			r.Status, r.Message = "ambiguous", "multiple symbols; provide line and column"
			return finish(r, req, matches)
		}
		target := matches[0].Address
		r.Target = &target
		pos = lsp.Position{Line: target.Line - 1, Character: target.Column - 1}
	} else {
		target := Address{Path: req.Path, Line: req.Line, Column: req.Column}
		r.Target = &target
	}
	if req.Op == "definition" || req.Op == "references" {
		method := "textDocument/" + req.Op
		if !supports(method) {
			return failed(r, errUnsupported(method))
		}
		var decl *declaration
		var found []occurrence
		if req.Op == "references" {
			var err error
			if decl, err = definedInJavaScript(ctx, c, docs, req.Path, pos); err != nil {
				return failed(r, err)
			}
			if found, err = openOccurrences(ctx, c, docs, decl, false); err != nil {
				return failed(r, err)
			}
		}
		var locations []lsp.Location
		err := retry(ctx, func() error {
			var err error
			if req.Op == "definition" {
				locations, err = c.Definition(ctx, uri, pos)
			} else {
				locations, err = c.References(ctx, uri, pos, false)
			}
			return err
		})
		if err != nil {
			return failed(r, err)
		}
		var hits []Hit
		for _, loc := range locations {
			path, ok := docs.Path(loc.URI)
			if !ok {
				r.External++
				continue
			}
			hits = append(hits, Hit{Address: address(path, loc.Range, "")})
		}
		missed, err := confirm(ctx, c, docs, decl, found, hits)
		if err != nil {
			return failed(r, err)
		}
		for _, o := range missed {
			hits = append(hits, Hit{Address: address(o.path, o.span, "")})
		}
		return finish(r, req, hits)
	}
	caps := c.Capabilities()
	if (caps.CallHierarchyProvider == nil || !*caps.CallHierarchyProvider) && !supports("textDocument/prepareCallHierarchy") {
		return failed(r, errUnsupported("textDocument/prepareCallHierarchy"))
	}
	params := lsp.CallHierarchyPrepareParams{TextDocumentPositionParams: lsp.TextDocumentPositionParams{
		TextDocument: lsp.TextDocumentIdentifier{URI: uri}, Position: pos,
	}}
	var items []lsp.CallHierarchyItem
	err := retry(ctx, func() error {
		return c.Call(ctx, "textDocument/prepareCallHierarchy", &params, &items)
	})
	if err != nil {
		return failed(r, err)
	}
	var internal []lsp.CallHierarchyItem
	var options []Hit
	for _, item := range items {
		path, ok := docs.Path(item.URI)
		if !ok {
			r.External++
			continue
		}
		internal = append(internal, item)
		options = append(options, Hit{Address: address(path, item.SelectionRange, item.Name)})
	}
	if len(items) > 1 {
		r.Status, r.Message = "ambiguous", "multiple hierarchy targets; provide a more precise line and column"
		return finish(r, req, options)
	}
	if len(internal) == 0 {
		if r.External > 0 {
			return fail("error", "hierarchy target is outside the snapshot")
		}
		return fail("error", "no hierarchy target at position; provide the function name position")
	}
	item := internal[0]
	target := options[0].Address
	r.Target = &target
	var hits []Hit
	if req.Op == "incoming" {
		decl := javascriptDeclaration(docs, target.Path, item.SelectionRange)
		found, err := openOccurrences(ctx, c, docs, decl, true)
		if err != nil {
			return failed(r, err)
		}
		var calls []lsp.CallHierarchyIncomingCall
		err = retry(ctx, func() error {
			return c.Call(ctx, "callHierarchy/incomingCalls", &lsp.CallHierarchyIncomingCallsParams{Item: item}, &calls)
		})
		for _, call := range calls {
			path, ok := docs.Path(call.From.URI)
			if !ok {
				r.External += len(call.FromRanges)
				continue
			}
			from := address(path, call.From.SelectionRange, call.From.Name)
			for _, span := range call.FromRanges {
				hits = append(hits, Hit{Address: address(path, span, ""), From: &from, To: &target})
			}
		}
		if err != nil {
			return failed(r, err)
		}
		missed, err := callerHits(ctx, c, docs, decl, found, hits, target)
		if err != nil {
			return failed(r, err)
		}
		hits = append(hits, missed...)
	} else {
		var calls []lsp.CallHierarchyOutgoingCall
		err = retry(ctx, func() error {
			return c.Call(ctx, "callHierarchy/outgoingCalls", &lsp.CallHierarchyOutgoingCallsParams{Item: item}, &calls)
		})
		for _, call := range calls {
			path, ok := docs.Path(call.To.URI)
			if !ok {
				r.External += len(call.FromRanges)
				continue
			}
			to := address(path, call.To.SelectionRange, call.To.Name)
			for _, span := range call.FromRanges {
				hits = append(hits, Hit{Address: address(target.Path, span, ""), From: &target, To: &to})
			}
		}
	}
	if err != nil {
		return failed(r, err)
	}
	return finish(r, req, hits)
}

type unsupported string

func (e unsupported) Error() string      { return "server does not support " + string(e) }
func errUnsupported(method string) error { return unsupported(method) }

func failed(r Result, err error) Result {
	r.Status, r.Message = "error", err.Error()
	if _, ok := err.(unsupported); ok {
		r.Status = "unsupported"
	}
	return r
}

func retry(ctx context.Context, call func() error) error {
	var err error
	for i := 0; i < 4; i++ {
		if err = ctx.Err(); err != nil {
			return err
		}
		err = call()
		if err == nil || (!strings.HasPrefix(err.Error(), "jsonrpc error -32801: ") && !strings.HasPrefix(err.Error(), "jsonrpc error -32802: ")) {
			return err
		}
	}
	return err
}

func address(path string, span lsp.Range, symbol string) Address {
	a := Address{Path: path, Line: int(span.Start.Line) + 1, Column: int(span.Start.Character) + 1, Symbol: symbol}
	if span.Start.Line == span.End.Line {
		a.Length = int(span.End.Character) - int(span.Start.Character)
	} else {
		a.EndLine, a.EndColumn = int(span.End.Line)+1, int(span.End.Character)+1
	}
	return a
}

func key(a Address) string {
	return fmt.Sprintf("%s\x00%020d:%020d:%020d:%020d:%020d\x00%s", a.Path, a.Line, a.Column, a.Length, a.EndLine, a.EndColumn, a.Symbol)
}

func hitKey(h Hit) string {
	k := key(h.Address)
	if h.From != nil {
		k += "\x01" + key(*h.From)
	}
	if h.To != nil {
		k += "\x01" + key(*h.To)
	}
	return k
}

func unique(hits []Hit) []Hit {
	sort.Slice(hits, func(i, j int) bool { return hitKey(hits[i]) < hitKey(hits[j]) })
	out := make([]Hit, 0, len(hits))
	last := ""
	for i, hit := range hits {
		k := hitKey(hit)
		if i == 0 || k != last {
			out = append(out, hit)
		}
		last = k
	}
	return out
}

func finish(r Result, req Request, hits []Hit) Result {
	hits = unique(hits)
	r.Total = len(hits)
	start := min(req.Offset, len(hits))
	limit := req.Limit
	if limit == 0 {
		limit = 50
	}
	end := start + min(limit, len(hits)-start)
	r.Hits = hits[start:end]
	if end < len(hits) {
		r.Next = &end
	}
	return r
}
