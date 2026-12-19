package research

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	return Result{Hits: firstScreen(graphHits(q, revision, fixture()))}
}

func graphHits(q Query, sha string, g *graph.Graph) map[End]*candidate {
	groups, _ := graphCandidates(q, sha, g)
	return groups
}

func TestSemanticQuestion(t *testing.T) {
	g := fixture()
	g.Edges = append(g.Edges, graph.Edge{From: 0, To: 3, Kind: "calls"})
	for _, tc := range []struct {
		q    Query
		want string
	}{
		{Query{Question: "Price"}, "Price Total"},
		{Query{Question: "pkg.Price"}, "pkg.Price Total"},
		{Query{Question: "Total"}, "Total Other Price"},
		{Query{Question: "Price Total"}, "Price Total Other"},
		{Query{Question: "pkg/price.go"}, "pkg/price.go"},
		{Query{Question: "price.go"}, "price.go"},
		{Query{Question: "PriceExtr"}, "PriceExtr"},
		{Query{Question: "Price", Local: true}, "Price"},
		{Query{Question: "Price", Paths: []string{"pkg/price.go"}}, "Price"},
		{Query{Question: "Price", Symbols: []string{"Price"}}, "Price"},
		{Query{Question: "Price", Relation: "calls", Direction: "incoming"}, "Price"},
	} {
		t.Run(fmt.Sprintf("%+v", tc.q), func(t *testing.T) {
			_, got := graphCandidates(tc.q, revision, g)
			if got != tc.want {
				t.Fatalf("question=%q, want %q", got, tc.want)
			}
		})
	}
	many := fixture()
	for _, name := range []string{"Zulu", "Echo", "Delta", "Charlie", "Bravo", "Alpha", "Foxtrot", "alpha"} {
		many.Nodes = append(many.Nodes, graph.Node{Name: name, Type: "function"})
		many.Edges = append(many.Edges, graph.Edge{From: 3, To: len(many.Nodes) - 1, Kind: "calls"})
	}
	if _, got := graphCandidates(Query{Question: "Price"}, revision, many); got != "Price Alpha Bravo Charlie Delta Echo Foxtrot" {
		t.Fatalf("limited question=%q", got)
	}

	ctx := context.Background()
	local, err := semantic.NewLocalTerms(semantic.EmbedderOptions{Protocol: "local-terms-v1", Dimensions: 4096})
	if err != nil {
		t.Fatal(err)
	}
	_, question := graphCandidates(Query{Question: "Price"}, revision, g)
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

	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %s: %v", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("symbolic-ref", "HEAD", "refs/heads/base")
	if err := os.WriteFile(filepath.Join(repo, "notes.md"), []byte("Total\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "notes.md")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "fixture")
	sha := git("rev-parse", "HEAD")
	config, err := index.ConfigPath(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(config), 0700); err != nil {
		t.Fatal(err)
	}
	settings := fmt.Sprintf(`{"base_ref":"refs/heads/base","semantic":{"embedder":{"provider":"local","dimensions":4096}},"storage":{"directory":%q}}`, filepath.Join(root, "data"))
	if err := os.WriteFile(config, []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := index.Open(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Prepare(ctx, ""); err != nil {
		t.Fatal(err)
	}
	query := Query{Question: "Price"}
	without, err := Search(ctx, query, store)
	if err != nil || without.Graph.Reason != "not_indexed" || len(without.Hits) != 0 {
		t.Fatalf("without graph=%+v err=%v", without, err)
	}
	common, err := filepath.EvalSymlinks(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	keyData, err := json.Marshal(struct {
		Common    string
		SHA       string
		Selection source.Selection
	}{common, sha, store.Selection})
	if err != nil {
		t.Fatal(err)
	}
	key := sha256.Sum256(keyData)
	data, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.Dir, fmt.Sprintf("%x.json", key)), data, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := Search(ctx, query, store)
	if err != nil || result.Graph.Status != "exact" || result.Semantic.Status != "exact" {
		t.Fatalf("search=%+v err=%v", result, err)
	}
	found := false
	for _, hit := range result.Hits {
		if hit.Path == "notes.md" && reflect.DeepEqual(hit.Reasons, []Reason{{Source: "semantic", Kind: "similarity"}}) {
			found = true
		}
	}
	if !found {
		t.Fatalf("Total semantic hit missing: %+v", result.Hits)
	}
	t.Logf("Price -> %q; semantic hit: notes.md, similarity", question)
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
			hits := firstScreen(graphHits(Query{Question: tc.question}, revision, g))
			var got []End
			for _, hit := range hits {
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
	hits := firstScreen(graphHits(Query{Symbols: []string{"Price"}}, revision, g))
	if len(hits) != 6 || hits[0].Path != "путь/00.go" || hits[5].Path != "путь/05.go" {
		t.Fatalf("%+v", hits)
	}
	for i, j := 0, len(g.Nodes)-1; i < j; i, j = i+1, j-1 {
		g.Nodes[i], g.Nodes[j] = g.Nodes[j], g.Nodes[i]
	}
	again := firstScreen(graphHits(Query{Symbols: []string{"Price"}}, revision, g))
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
	hits = firstScreen(graphHits(Query{Symbols: []string{"Price"}, Relation: "calls", Direction: "incoming"}, revision, g))
	data, _ := json.Marshal(hits)
	if len(hits) != 1 || len(hits[0].Reasons) == 0 || len(hits[0].Reasons) >= 8 || utf8.RuneCount(data) > 3000 || len(data) <= 3000 {
		t.Fatalf("hits %d, reasons %+v, chars %d, bytes %d", len(hits), hits, utf8.RuneCount(data), len(data))
	}
}
