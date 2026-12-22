package navigation

import (
	"context"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/owenrumney/go-lsp/client"
	"github.com/owenrumney/go-lsp/lsp"

	"github.com/YegorMy/helios/internal/lspview"
)

// TypeScript does not link a declaration to all its users in JavaScript without
// a project config or across require, so Helios checks each textual occurrence.

type declaration struct {
	path, name string
	start      lsp.Position
}

type occurrence struct {
	path string
	span lsp.Range
}

var (
	identifierRun = regexp.MustCompile(`[\p{L}\p{N}_$]+`)
	identifier    = regexp.MustCompile(`^[\p{L}_$][\p{L}\p{N}_$]*$`)
	callSuffix    = regexp.MustCompile(`^\s*(\?\.)?\(`)
	jsdocRef      = regexp.MustCompile(`(\{@link(code|plain)?|@see)\s+[\w$.#]*$`)
)

func isJavaScript(file string) bool {
	return strings.HasPrefix(lspview.LanguageID(file), "javascript")
}

// javascriptDeclaration returns nil unless span names an identifier in JavaScript.
func javascriptDeclaration(docs *lspview.Documents, file string, span lsp.Range) *declaration {
	if !isJavaScript(file) || span.Start.Line != span.End.Line {
		return nil
	}
	line := strings.Split(string(docs.Snapshot.Files[file]), "\n")[span.Start.Line]
	name := string(utf16.Decode(utf16.Encode([]rune(line))[span.Start.Character:span.End.Character]))
	if !identifier.MatchString(name) {
		return nil
	}
	return &declaration{path: file, name: name, start: span.Start}
}

// definedInJavaScript asks where the target at pos is declared.
func definedInJavaScript(ctx context.Context, c *client.Client, docs *lspview.Documents, file string, pos lsp.Position) (*declaration, error) {
	if lspview.Server(file) != "typescript" || !hasJavaScript(docs) {
		return nil, nil
	}
	locations, err := definition(ctx, c, docs.URI(file), pos)
	if err != nil {
		return nil, err
	}
	for _, loc := range locations {
		if target, ok := docs.Path(loc.URI); ok {
			if decl := javascriptDeclaration(docs, target, loc.Range); decl != nil {
				return decl, nil
			}
		}
	}
	return nil, nil
}

func hasJavaScript(docs *lspview.Documents) bool {
	for file := range docs.Snapshot.Files {
		if isJavaScript(file) {
			return true
		}
	}
	return false
}

func definition(ctx context.Context, c *client.Client, uri lsp.DocumentURI, pos lsp.Position) ([]lsp.Location, error) {
	var locations []lsp.Location
	err := retry(ctx, func() error {
		var err error
		locations, err = c.Definition(ctx, uri, pos)
		return err
	})
	return locations, err
}

// declaredMatches drops same-named JavaScript symbols that only forward to
// another match, such as the load property of module.exports = { load }.
func declaredMatches(ctx context.Context, c *client.Client, docs *lspview.Documents, file string, matches []Hit) ([]Hit, error) {
	if len(matches) < 2 || !isJavaScript(file) {
		return matches, nil
	}
	start := func(h Hit) lsp.Position { return lsp.Position{Line: h.Line - 1, Character: h.Column - 1} }
	var kept []Hit
	for i, match := range matches {
		locations, err := definition(ctx, c, docs.URI(file), start(match))
		if err != nil {
			return nil, err
		}
		pointsAt := func(h Hit) bool {
			return slices.ContainsFunc(locations, func(loc lsp.Location) bool {
				target, ok := docs.Path(loc.URI)
				return ok && target == file && loc.Range.Start == start(h)
			})
		}
		others := slices.Concat(matches[:i], matches[i+1:])
		if pointsAt(match) || !slices.ContainsFunc(others, pointsAt) {
			kept = append(kept, match)
		}
	}
	return kept, nil
}

// openOccurrences finds the name outside the declaring file and opens every file
// that contains it. With callsOnly, found keeps calls and skips JSDoc links.
func openOccurrences(ctx context.Context, c *client.Client, docs *lspview.Documents, decl *declaration, callsOnly bool) ([]occurrence, error) {
	if decl == nil {
		return nil, nil
	}
	var files []string
	for file := range docs.Snapshot.Files {
		if file != decl.path && lspview.Server(file) == "typescript" {
			files = append(files, file)
		}
	}
	sort.Strings(files)
	var found []occurrence
	for _, file := range files {
		text := string(docs.Snapshot.Files[file])
		opened := false
		line, lineStart, scanned := 0, 0, 0
		for _, m := range identifierRun.FindAllStringIndex(text, -1) {
			if text[m[0]:m[1]] != decl.name {
				continue
			}
			opened = true
			lineBefore := text[strings.LastIndexByte(text[:m[0]], '\n')+1 : m[0]]
			if callsOnly && (!callSuffix.MatchString(text[m[1]:]) || jsdocRef.MatchString(lineBefore)) {
				continue
			}
			if last := strings.LastIndexByte(text[scanned:m[0]], '\n'); last >= 0 {
				line += strings.Count(text[scanned:m[0]], "\n")
				lineStart = scanned + last + 1
			}
			scanned = m[0]
			start := utf16Len(text[lineStart:m[0]])
			found = append(found, occurrence{path: file, span: lsp.Range{
				Start: lsp.Position{Line: line, Character: start},
				End:   lsp.Position{Line: line, Character: start + utf16Len(decl.name)},
			}})
		}
		if opened {
			if err := docs.Open(ctx, c, file); err != nil {
				return nil, err
			}
		}
	}
	return found, nil
}

func utf16Len(s string) int { return len(utf16.Encode([]rune(s))) }

// confirm keeps occurrences missing from hits that are defined by the declaration,
// directly or through one step in its file, such as an export property.
func confirm(ctx context.Context, c *client.Client, docs *lspview.Documents, decl *declaration, found []occurrence, hits []Hit) ([]occurrence, error) {
	var confirmed []occurrence
	forwards := make(map[lsp.Position]bool)
	declares := func(loc lsp.Location) bool {
		target, ok := docs.Path(loc.URI)
		return ok && target == decl.path && loc.Range.Start == decl.start
	}
	for _, o := range found {
		a := address(o.path, o.span, "")
		if slices.ContainsFunc(hits, func(h Hit) bool { return h.Path == a.Path && h.Line == a.Line && h.Column == a.Column }) {
			continue
		}
		locations, err := definition(ctx, c, docs.URI(o.path), o.span.Start)
		if err != nil {
			return nil, err
		}
		ok := slices.ContainsFunc(locations, declares)
		for _, loc := range locations {
			// An empty range is a module, not a declaration; a second step from it finds the first function.
			if target, inside := docs.Path(loc.URI); ok || !inside || target != decl.path || loc.Range.Start == loc.Range.End {
				continue
			}
			pos := loc.Range.Start
			forwarded, known := forwards[pos]
			if !known {
				if err := docs.Open(ctx, c, decl.path); err != nil {
					return nil, err
				}
				next, err := definition(ctx, c, docs.URI(decl.path), pos)
				if err != nil {
					return nil, err
				}
				forwarded = slices.ContainsFunc(next, declares)
				forwards[pos] = forwarded
			}
			ok = forwarded
		}
		if ok {
			confirmed = append(confirmed, o)
		}
	}
	return confirmed, nil
}

// callerHits turns confirmed call sites into incoming hits with their callers.
func callerHits(ctx context.Context, c *client.Client, docs *lspview.Documents, decl *declaration, found []occurrence, hits []Hit, target Address) ([]Hit, error) {
	confirmed, err := confirm(ctx, c, docs, decl, found, hits)
	if err != nil {
		return nil, err
	}
	symbols := make(map[string][]lsp.DocumentSymbol)
	var out []Hit
	for _, o := range confirmed {
		values, ok := symbols[o.path]
		if !ok {
			err := retry(ctx, func() error {
				var err error
				values, err = c.DocumentSymbol(ctx, docs.URI(o.path))
				return err
			})
			if err != nil {
				return nil, err
			}
			symbols[o.path] = values
		}
		from, err := caller(ctx, c, docs, o, values)
		if err != nil {
			return nil, err
		}
		out = append(out, Hit{Address: address(o.path, o.span, ""), From: &from, To: &target})
	}
	return out, nil
}

// caller is the innermost enclosing symbol the server accepts as a hierarchy item.
func caller(ctx context.Context, c *client.Client, docs *lspview.Documents, o occurrence, symbols []lsp.DocumentSymbol) (Address, error) {
	var enclosing []lsp.DocumentSymbol
	var visit func([]lsp.DocumentSymbol)
	visit = func(items []lsp.DocumentSymbol) {
		for _, item := range items {
			if !before(o.span.Start, item.Range.Start) && before(o.span.Start, item.Range.End) {
				enclosing = append(enclosing, item)
			}
			visit(item.Children)
		}
	}
	visit(symbols)
	uri := docs.URI(o.path)
	for _, symbol := range slices.Backward(enclosing) {
		params := lsp.CallHierarchyPrepareParams{TextDocumentPositionParams: lsp.TextDocumentPositionParams{
			TextDocument: lsp.TextDocumentIdentifier{URI: uri}, Position: symbol.SelectionRange.Start,
		}}
		var items []lsp.CallHierarchyItem
		err := retry(ctx, func() error {
			return c.Call(ctx, "textDocument/prepareCallHierarchy", &params, &items)
		})
		if err != nil {
			return Address{}, err
		}
		for _, item := range items {
			if file, ok := docs.Path(item.URI); ok && file == o.path && item.SelectionRange.Start == symbol.SelectionRange.Start {
				return address(file, item.SelectionRange, item.Name), nil
			}
		}
	}
	return Address{Path: o.path, Line: 1, Column: 1, Symbol: path.Base(o.path)}, nil
}

func before(a, b lsp.Position) bool {
	return a.Line < b.Line || (a.Line == b.Line && a.Character < b.Character)
}
