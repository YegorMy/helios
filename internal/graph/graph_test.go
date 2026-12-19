package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var fixtures = map[string]string{
	"files":     `[["src/a.ts"],["src/lib/index.ts"],["src/lib/x.ts"],["src/lonely.ts"],["src/b.ts"],["src/amb.ts"],["src/amb.js"]]`,
	"defines":   `[["src/a.ts","src/a.ts","1","Module","10"],["src/a.ts","temporary-project","0","Project","0"],["src/a.ts","run","2","Function","4"],["src/lib/x.ts","helper","1","Function","1"],["src/lib/x.ts","useIt","2","Function","5"],["src/lonely.ts","v","1","Variable","1"],["src/lib/x.ts","helper",1,"Function",1]]`,
	"calls":     `[["src/lib/x.ts","useIt","2","Function","src/lib/x.ts","helper","1","Function","{\"strategy\":\"same_module\",\"line\":7,\"lines\":[2,5,2],\"args\":[{\"i\":0,\"e\":\"x\"}]}"],["src/lib/x.ts","useIt","2","Function","src/lib/x.ts","helper","1","Function","{\"line\":2,\"strategy\":\"unique_name\"}"],["src/a.ts","run","2","Function","src/lib/x.ts","helper","1","Function","{\"line\":3,\"strategy\":\"import_map_suffix\"}"],["src/a.ts","src/a.ts","1","Module","src/lib/x.ts","useIt","2","Function","{}"],["src/a.ts","run","2","Function","external.ts","f","1","Function","{\"line\":4}"],["src/a.ts","run","2","Function","src/lib/x.ts","useIt","2","Function","{\"line\":4,\"strategy\":\"unique_name\"}"],["src/lib/x.ts","helper","1","Function","src/a.ts","run","2","Function","{\"line\":1,\"strategy\":\"suffix_match\"}"]]`,
	"imports":   `[["src/a.ts","src/lib"],["src/lib/index.ts","src/lib/x"],["src/a.ts","react"],["src/b.ts","src/b.ts"],["src/a.ts","src/amb"]]`,
	"reexports": `[["src/a.ts","src/lib/x.ts"]]`,
}

func fixtureRows(t *testing.T) map[string][]row {
	t.Helper()
	rows := make(map[string][]row)
	for k, v := range fixtures {
		var r []row
		if err := json.Unmarshal([]byte(v), &r); err != nil {
			t.Fatal(err)
		}
		rows[k] = r
	}
	return rows
}

func nodeIndex(t *testing.T, g Graph, file, name string) int {
	t.Helper()
	for i, n := range g.Nodes {
		if n.File == file && n.Name == name {
			return i
		}
	}
	t.Fatalf("node %s %s missing", file, name)
	return 0
}

func hasEdge(g Graph, e Edge) bool {
	for _, got := range g.Edges {
		if got == e {
			return true
		}
	}
	return false
}

func TestExcludePaths(t *testing.T) {
	rows := fixtureRows(t)
	var incoming row
	if err := json.Unmarshal([]byte(`["src/b.ts","src/a.ts"]`), &incoming); err != nil {
		t.Fatal(err)
	}
	rows["imports"] = append(rows["imports"], incoming)
	g, err := normalize(rows, "web/")
	if err != nil {
		t.Fatal(err)
	}
	g.ExcludePaths([]string{"web/src/a.ts"})

	rows["files"] = slices.DeleteFunc(rows["files"], func(r row) bool {
		return text(r[0]) == "src/a.ts"
	})
	want, err := normalize(rows, "web/")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, want) {
		t.Fatalf("got %+v, want %+v", g, want)
	}
}

func TestNormalize(t *testing.T) {
	rows := fixtureRows(t)
	g, err := normalize(rows, "web/")
	if err != nil {
		t.Fatal(err)
	}
	a := nodeIndex(t, g, "web/src/a.ts", "")
	x := nodeIndex(t, g, "web/src/lib/x.ts", "")
	index := nodeIndex(t, g, "web/src/lib/index.ts", "")
	nodeIndex(t, g, "web/src/b.ts", "")
	helper := nodeIndex(t, g, "web/src/lib/x.ts", "helper")
	use := nodeIndex(t, g, "web/src/lib/x.ts", "useIt")
	run := nodeIndex(t, g, "web/src/a.ts", "run")
	if g.Nodes[helper] != (Node{File: "web/src/lib/x.ts", Name: "helper", Type: "function", Line: 1, EndLine: 1}) {
		t.Fatal(g.Nodes[helper])
	}
	for _, e := range []Edge{
		{From: x, To: helper, Kind: "contains"},
		{From: use, To: helper, Kind: "calls", CallLine: 2},
		{From: use, To: helper, Kind: "calls", CallLine: 5},
		{From: run, To: helper, Kind: "calls", CallLine: 3},
		{From: a, To: use, Kind: "calls"},
		{From: a, To: index, Kind: "imports"},
		{From: index, To: x, Kind: "imports"},
		{From: a, To: x, Kind: "imports_via_reexport"},
	} {
		if !hasEdge(g, e) {
			t.Errorf("missing edge %+v", e)
		}
	}
	counts := map[string]int{}
	for _, e := range g.Edges {
		counts[e.Kind]++
	}
	if !reflect.DeepEqual(counts, map[string]int{"contains": 4, "calls": 4, "imports": 2, "imports_via_reexport": 1}) {
		t.Fatalf("unexpected edges: %+v", g.Edges)
	}
	for k := range rows {
		for i, j := 0, len(rows[k])-1; i < j; i, j = i+1, j-1 {
			rows[k][i], rows[k][j] = rows[k][j], rows[k][i]
		}
	}
	other, err := normalize(rows, "web/")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, other) {
		t.Fatalf("order changed graph: %+v", other)
	}
}

type invocation struct {
	Args []string
	Env  []string
	Dir  string
}

func fakeCBM(t *testing.T, mode string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	bin := filepath.Join(dir, "cbm")
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nFAKE_CBM=1 FAKE_LOG=%q FAKE_MODE=%q exec %q -test.run=^TestCBMHelper$ -- \"$@\"\n", log, mode, testBin)
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func TestCBMHelper(t *testing.T) {
	if os.Getenv("FAKE_CBM") != "1" {
		return
	}
	args := os.Args
	for args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	dir, _ := os.Getwd()
	f, err := os.OpenFile(os.Getenv("FAKE_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(2)
	}
	_ = json.NewEncoder(f).Encode(invocation{args, os.Environ(), dir})
	_ = f.Close()
	mode := os.Getenv("FAKE_MODE")
	if mode == "hang" {
		time.Sleep(time.Minute)
	}
	if args[2] == "index_repository" {
		fmt.Print(`{"project":"p"}`)
		os.Exit(0)
	}
	if mode == "fail" {
		fmt.Fprint(os.Stderr, "boom")
		os.Exit(1)
	}
	if mode == "hang-query" {
		time.Sleep(time.Minute)
	}
	if mode == "no-cursor" {
		fmt.Print(`{"rows":[],"has_more":true,"truncation_reason":"limit"}`)
		os.Exit(0)
	}
	query := ""
	cursor := false
	for i, arg := range args {
		if arg == "--query" {
			query = args[i+1]
		}
		if arg == "--cursor" {
			cursor = true
		}
	}
	if mode == "fail-later" && cursor {
		fmt.Fprint(os.Stderr, "later page failed")
		os.Exit(1)
	}
	kind := "files"
	for _, candidate := range []struct{ needle, kind string }{
		{"IMPORTS_VIA_REEXPORT", "reexports"}, {"IMPORTS", "imports"}, {"CALLS", "calls"}, {"DEFINES", "defines"},
	} {
		if strings.Contains(query, candidate.needle) {
			kind = candidate.kind
			break
		}
	}
	var rows []row
	_ = json.Unmarshal([]byte(fixtures[kind]), &rows)
	if kind == "calls" && mode == "invalid-properties" {
		rows[0][8] = json.RawMessage(`"{invalid"`)
	}
	if !cursor {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"rows": rows[:1], "has_more": true, "next_cursor": "next"})
	} else {
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"rows": rows[1:], "has_more": false})
	}
	os.Exit(0)
}

func TestExtractPagesAndIsolation(t *testing.T) {
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	bin, log := fakeCBM(t, "")
	g, err := Extract(context.Background(), bin, root, "web/")
	if err != nil {
		t.Fatal(err)
	}
	want, err := normalize(fixtureRows(t), "web/")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, want) {
		t.Fatalf("got %+v, want %+v", g, want)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var calls []invocation
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var c invocation
		if err := json.Unmarshal([]byte(l), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	if len(calls) != 11 {
		t.Fatalf("got %d commands, want 11", len(calls))
	}
	env := map[string]string{}
	for _, item := range calls[0].Env {
		k, v, _ := strings.Cut(item, "=")
		env[k] = v
	}
	work := env["HOME"]
	parent, err := filepath.EvalSymlinks(filepath.Dir(work))
	if err != nil || filepath.Join(parent, filepath.Base(work)) != calls[0].Dir {
		t.Fatalf("working directory %q, HOME %q, error %v", calls[0].Dir, work, err)
	}
	for k, v := range map[string]string{"HOME": work, "TMPDIR": work, "CBM_ALLOWED_ROOT": root, "CBM_CACHE_DIR": filepath.Join(work, "cache"), "CBM_RUNTIME_DIR": filepath.Join(work, "run")} {
		if env[k] != v {
			t.Errorf("%s = %q, want %q", k, env[k], v)
		}
	}
	if _, ok := env["USER"]; ok {
		t.Error("inherited USER")
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Errorf("work directory still exists: %v", err)
	}
	for i, c := range calls[1:] {
		if c.Args[2] != "query_graph" || (i%2 == 1) != strings.Contains(strings.Join(c.Args, " "), "--cursor next") {
			t.Errorf("wrong page %d: %v", i, c.Args)
		}
		if strings.Contains(strings.Join(c.Args, " "), "CALLS") && !slices.Contains(c.Args, "MATCH (a)-[r:CALLS]->(b) RETURN a.file_path,a.name,a.start_line,a.label,b.file_path,b.name,b.start_line,b.label,properties(r)") {
			t.Errorf("wrong calls query: %v", c.Args)
		}
	}
}

func TestExtractErrors(t *testing.T) {
	root := t.TempDir()
	for _, mode := range []string{"fail", "fail-later", "no-cursor", "invalid-properties"} {
		t.Run(mode, func(t *testing.T) {
			bin, _ := fakeCBM(t, mode)
			g, err := Extract(context.Background(), bin, root, "")
			if err == nil || g.Nodes != nil || g.Edges != nil {
				t.Fatalf("got graph %+v, error %v", g, err)
			}
			if mode == "invalid-properties" && !strings.Contains(err.Error(), "CBM calls properties: invalid character") {
				t.Fatalf("missing parse cause: %v", err)
			}
		})
	}
	for _, mode := range []string{"hang", "hang-query"} {
		t.Run(mode, func(t *testing.T) {
			bin, _ := fakeCBM(t, mode)
			ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			defer cancel()
			g, err := Extract(ctx, bin, root, "")
			if !errors.Is(err, context.DeadlineExceeded) || g.Nodes != nil || g.Edges != nil {
				t.Fatalf("got graph %+v, error %v", g, err)
			}
		})
	}
}

func TestRealCBM(t *testing.T) {
	bin := os.Getenv("HELIOS_TEST_CBM")
	if bin == "" {
		t.Skip("HELIOS_TEST_CBM not set")
	}
	root := t.TempDir()
	source := "package example\n\nfunc Price() int { return 10 }\n\nfunc Total() int { return Price() }\n"
	if err := os.WriteFile(filepath.Join(root, "price.go"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	g, err := Extract(ctx, bin, root, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("nodes: %+v", g.Nodes)
	for _, e := range g.Edges {
		if e.Kind == "calls" {
			t.Logf("call: %+v -> %+v, line %d", g.Nodes[e.From], g.Nodes[e.To], e.CallLine)
		}
	}
	price := nodeIndex(t, g, "price.go", "Price")
	total := nodeIndex(t, g, "price.go", "Total")
	if !hasEdge(g, Edge{From: total, To: price, Kind: "calls", CallLine: 5}) {
		t.Fatalf("missing Total -> Price at line 5: %+v", g.Edges)
	}
}
