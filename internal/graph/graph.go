package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Graph struct {
	Nodes []Node
	Edges []Edge
}

type Node struct {
	File    string
	Name    string
	Type    string
	Line    int
	EndLine int
}

type Edge struct {
	From     int
	To       int
	Kind     string
	CallLine int
}

func (g *Graph) ExcludePaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	excluded := make(map[string]bool, len(paths))
	for _, path := range paths {
		excluded[path] = true
	}
	indices := make([]int, len(g.Nodes))
	nodes := g.Nodes[:0]
	for i, node := range g.Nodes {
		indices[i] = -1
		if !excluded[node.File] {
			indices[i] = len(nodes)
			nodes = append(nodes, node)
		}
	}
	edges := g.Edges[:0]
	for _, edge := range g.Edges {
		from, to := indices[edge.From], indices[edge.To]
		if from >= 0 && to >= 0 {
			edge.From, edge.To = from, to
			edges = append(edges, edge)
		}
	}
	g.Nodes, g.Edges = nodes, edges
}

var queries = []struct {
	name, query string
}{
	{"files", "MATCH (f:File) RETURN f.file_path"},
	{"defines", "MATCH (a)-[:DEFINES]->(b) RETURN a.file_path,b.name,b.start_line,b.label,b.end_line"},
	{"calls", "MATCH (a)-[r:CALLS]->(b) RETURN a.file_path,a.name,a.start_line,a.label,b.file_path,b.name,b.start_line,b.label,properties(r)"},
	{"imports", "MATCH (a)-[:IMPORTS]->(b) RETURN a.file_path,b.file_path"},
	{"reexports", "MATCH (a)-[:IMPORTS_VIA_REEXPORT]->(b) RETURN a.file_path,b.file_path"},
}

type row []json.RawMessage

// Extract indexes the prepared source directory with the local CBM CLI.
func Extract(ctx context.Context, executable, root, prefix string) (Graph, error) {
	if !filepath.IsAbs(root) {
		return Graph{}, fmt.Errorf("root must be absolute")
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return Graph{}, fmt.Errorf("resolve root: %w", err)
	}
	work, err := os.MkdirTemp("/tmp", "helios-cbm-")
	if err != nil {
		return Graph{}, err
	}
	defer os.RemoveAll(work)
	for _, dir := range []string{"cache", "run"} {
		if err := os.Mkdir(filepath.Join(work, dir), 0700); err != nil {
			return Graph{}, err
		}
	}
	env := []string{
		"HOME=" + work, "TMPDIR=" + work, "PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"LANG=en_US.UTF-8", "CBM_WORKERS=4", "CBM_ALLOWED_ROOT=" + root,
		"CBM_CACHE_DIR=" + filepath.Join(work, "cache"), "CBM_RUNTIME_DIR=" + filepath.Join(work, "run"),
	}
	run := func(out any, args ...string) error {
		cmd := exec.CommandContext(ctx, executable, append([]string{"cli", "--quiet"}, args...)...)
		cmd.Dir, cmd.Env = work, env
		data, err := cmd.Output()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if e, ok := err.(*exec.ExitError); ok && len(e.Stderr) > 0 {
				return fmt.Errorf("CBM %s failed: %s", args[0], strings.TrimSpace(string(e.Stderr)))
			}
			return fmt.Errorf("CBM %s failed: %w", args[0], err)
		}
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("CBM %s returned invalid JSON: %w", args[0], err)
		}
		return nil
	}
	var indexed struct {
		Project string `json:"project"`
	}
	if err := run(&indexed, "index_repository", "--repo-path", root); err != nil {
		return Graph{}, err
	}
	if indexed.Project == "" {
		return Graph{}, fmt.Errorf("CBM index_repository returned no project")
	}
	rows := make(map[string][]row)
	for _, q := range queries {
		cursor := ""
		for {
			args := []string{"query_graph", "--project", indexed.Project, "--format", "json", "--query", q.query, "--max-rows", "10000", "--max-output-tokens", "600000"}
			if cursor != "" {
				args = append(args, "--cursor", cursor)
			}
			var page struct {
				Rows             []row  `json:"rows"`
				HasMore          bool   `json:"has_more"`
				NextCursor       string `json:"next_cursor"`
				TruncationReason string `json:"truncation_reason"`
			}
			if err := run(&page, args...); err != nil {
				return Graph{}, err
			}
			width := map[string]int{"files": 1, "defines": 5, "calls": 9, "imports": 2, "reexports": 2}[q.name]
			for _, r := range page.Rows {
				if len(r) < width {
					return Graph{}, fmt.Errorf("CBM %s returned a short row", q.name)
				}
			}
			rows[q.name] = append(rows[q.name], page.Rows...)
			if !page.HasMore {
				break
			}
			if page.NextCursor == "" {
				return Graph{}, fmt.Errorf("CBM query_graph page has no cursor: %s", page.TruncationReason)
			}
			cursor = page.NextCursor
		}
	}
	if err := ctx.Err(); err != nil {
		return Graph{}, err
	}
	return normalize(rows, prefix)
}

func text(v json.RawMessage) string {
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	return strings.TrimSpace(string(v))
}

func line(v json.RawMessage) int {
	n, err := strconv.Atoi(text(v))
	if err != nil || n < 1 {
		return 0
	}
	return n
}

type definition struct {
	file, name, typ string
	line            int
}

func normalize(rows map[string][]row, prefix string) (Graph, error) {
	files := make(map[string]bool)
	for _, r := range rows["files"] {
		files[text(r[0])] = true
	}
	defs := make(map[definition]int)
	for _, r := range rows["defines"] {
		d := definition{text(r[0]), text(r[1]), strings.ToLower(text(r[3])), line(r[2])}
		if files[d.file] && d.typ != "module" && d.typ != "file" && d.typ != "folder" && d.typ != "project" {
			defs[d] = line(r[4])
		}
	}
	sortedFiles := make([]string, 0, len(files))
	for f := range files {
		sortedFiles = append(sortedFiles, f)
	}
	sort.Strings(sortedFiles)
	sortedDefs := make([]definition, 0, len(defs))
	for d := range defs {
		sortedDefs = append(sortedDefs, d)
	}
	sort.Slice(sortedDefs, func(i, j int) bool {
		a, b := sortedDefs[i], sortedDefs[j]
		if a.file != b.file {
			return a.file < b.file
		}
		if a.line != b.line {
			return a.line < b.line
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.typ < b.typ
	})
	g := Graph{Nodes: []Node{}, Edges: []Edge{}}
	fileIndex := make(map[string]int)
	for _, f := range sortedFiles {
		fileIndex[f] = len(g.Nodes)
		g.Nodes = append(g.Nodes, Node{File: prefix + f, Type: "file"})
	}
	defIndex := make(map[definition]int)
	edges := make(map[Edge]bool)
	for _, d := range sortedDefs {
		i := len(g.Nodes)
		defIndex[d] = i
		g.Nodes = append(g.Nodes, Node{File: prefix + d.file, Name: d.name, Type: d.typ, Line: d.line, EndLine: defs[d]})
		edges[Edge{From: fileIndex[d.file], To: i, Kind: "contains"}] = true
	}
	endpoint := func(r row) (int, bool) {
		f := text(r[0])
		i, ok := fileIndex[f]
		if !ok {
			return 0, false
		}
		d := definition{f, text(r[1]), strings.ToLower(text(r[3])), line(r[2])}
		if n, found := defIndex[d]; found {
			return n, true
		}
		return i, true
	}
	for _, r := range rows["calls"] {
		var encoded string
		if err := json.Unmarshal(r[8], &encoded); err != nil {
			return Graph{}, fmt.Errorf("CBM calls properties: %w", err)
		}
		var properties struct {
			Strategy string `json:"strategy"`
			Line     int    `json:"line"`
			Lines    []int  `json:"lines"`
		}
		if err := json.Unmarshal([]byte(encoded), &properties); err != nil {
			return Graph{}, fmt.Errorf("CBM calls properties: %w", err)
		}
		if properties.Strategy == "unique_name" || properties.Strategy == "suffix_match" {
			continue
		}
		from, ok := endpoint(r[:4])
		to, target := endpoint(r[4:8])
		if ok && target {
			lines := properties.Lines
			if len(lines) == 0 {
				callLine := properties.Line
				if callLine < 1 {
					callLine = 0
				}
				lines = []int{callLine}
			}
			for _, callLine := range lines {
				edges[Edge{From: from, To: to, Kind: "calls", CallLine: callLine}] = true
			}
		}
	}
	for _, pair := range []struct{ query, kind string }{{"imports", "imports"}, {"reexports", "imports_via_reexport"}} {
		for _, r := range rows[pair.query] {
			from, ok := fileIndex[text(r[0])]
			target := resolveModule(files, text(r[1]))
			if to, found := fileIndex[target]; ok && found && from != to {
				edges[Edge{From: from, To: to, Kind: pair.kind}] = true
			}
		}
	}
	for e := range edges {
		g.Edges = append(g.Edges, e)
	}
	sort.Slice(g.Edges, func(i, j int) bool {
		a, b := g.Edges[i], g.Edges[j]
		if a.From != b.From {
			return a.From < b.From
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.To != b.To {
			return a.To < b.To
		}
		return a.CallLine < b.CallLine
	})
	return g, nil
}

func resolveModule(files map[string]bool, name string) string {
	if files[name] {
		return name
	}
	for _, base := range []string{name, name + "/index"} {
		hit := ""
		count := 0
		for _, ext := range []string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs"} {
			if files[base+ext] {
				hit = base + ext
				count++
			}
		}
		if count == 1 {
			return hit
		}
	}
	return ""
}
