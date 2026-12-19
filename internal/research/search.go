package research

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/source"
)

func Search(ctx context.Context, q Query, store index.Store) (Result, error) {
	if strings.TrimSpace(q.Question) == "" && len(q.Paths) == 0 && len(q.Symbols) == 0 {
		return Result{}, fmt.Errorf("question, path or symbol is required")
	}
	if (q.Relation == "") != (q.Direction == "") {
		return Result{}, fmt.Errorf("relation and direction must be provided together")
	}
	if q.Relation != "" {
		switch q.Relation {
		case "calls", "contains", "imports", "imports_via_reexport":
		default:
			return Result{}, fmt.Errorf("unknown relation %q", q.Relation)
		}
		if q.Direction != "incoming" && q.Direction != "outgoing" {
			return Result{}, fmt.Errorf("unknown direction %q", q.Direction)
		}
	}

	sha, err := source.ResolveCommit(ctx, store.Repo, q.Revision)
	if err != nil {
		return Result{}, err
	}
	g, graphErr := store.ReadGraph(sha)
	result := Result{
		Graph: Coverage{Status: "exact", Revision: sha},
		Hits:  []Hit{},
	}
	groups := make(map[End]*candidate)
	semanticQuestion := q.Question
	if graphErr != nil {
		result.Graph.Status = "unavailable"
		result.Graph.Reason = graphErr.Error()
	} else if g == nil {
		result.Graph.Status = "unavailable"
		result.Graph.Reason = "not_indexed"
	} else {
		groups, semanticQuestion = graphCandidates(q, sha, g)
	}
	result.Semantic, err = semanticCandidates(ctx, q, semanticQuestion, store, sha, groups, g)
	if err != nil {
		return Result{}, err
	}
	result.Hits = firstScreen(groups)
	return result, nil
}

func graphCandidates(q Query, sha string, g *graph.Graph) (map[End]*candidate, string) {
	words := questionWords(q.Question, g)
	anchors := make(map[int]int)
	exact := make(map[int]bool)
	for i, n := range g.Nodes {
		if rank := match(n, q, words); rank > 0 {
			anchors[i] = rank
			if q.Relation == "" && len(q.Paths) == 0 && len(q.Symbols) == 0 && exactName(n.Name, words) {
				exact[i] = true
			}
		}
	}
	groups := make(map[End]*candidate)
	var names []string
	if len(exact) > 0 {
		for _, e := range g.Edges {
			if e.Kind != "calls" {
				continue
			}
			if exact[e.From] && !q.Local {
				names = append(names, g.Nodes[e.To].Name)
			}
			if exact[e.To] {
				addGraphEdge(groups, sha, g, e, e.From, 0)
				if !q.Local {
					names = append(names, g.Nodes[e.From].Name)
				}
			}
		}
	}
	semanticQuestion := expandQuestion(q.Question, words, names)
	if q.Relation == "" {
		for i, rank := range anchors {
			n := g.Nodes[i]
			kind := "definition"
			if n.Type == "file" {
				kind = "file"
			}
			addGraphCandidate(groups, sha, n, rank, Reason{Source: "graph", Kind: kind})
		}
	} else {
		if q.Relation == "imports" || q.Relation == "imports_via_reexport" {
			files := make(map[string]int)
			for i, n := range g.Nodes {
				if n.Type == "file" {
					files[n.File] = i
				}
			}
			fileAnchors := make(map[int]int)
			for i, rank := range anchors {
				if f, ok := files[g.Nodes[i].File]; ok && rank > fileAnchors[f] {
					fileAnchors[f] = rank
				}
			}
			anchors = fileAnchors
		}
		for _, e := range g.Edges {
			if e.Kind != q.Relation {
				continue
			}
			anchor, neighbor := e.From, e.To
			if q.Direction == "incoming" {
				anchor, neighbor = e.To, e.From
			}
			if rank := anchors[anchor]; rank > 0 {
				addGraphEdge(groups, sha, g, e, neighbor, rank)
			}
		}
	}
	return groups, semanticQuestion
}

func addGraphCandidate(groups map[End]*candidate, sha string, node graph.Node, rank int, reason Reason) {
	end := address(node)
	c := groups[end]
	if c == nil {
		c = &candidate{hit: Hit{Path: end.Path, Line: end.Line, Symbol: end.Symbol, Revision: sha}}
		groups[end] = c
	}
	if rank > c.rank {
		c.rank = rank
	}
	c.reasons = append(c.reasons, reason)
}

func addGraphEdge(groups map[End]*candidate, sha string, g *graph.Graph, e graph.Edge, neighbor, rank int) {
	from, to := address(g.Nodes[e.From]), address(g.Nodes[e.To])
	addGraphCandidate(groups, sha, g.Nodes[neighbor], rank, Reason{Source: "graph", Kind: e.Kind, From: &from, To: &to, CallLine: e.CallLine})
}

func expandQuestion(question string, words []questionWord, names []string) string {
	sort.Strings(names)
	seen := make(map[string]bool)
	for _, name := range names {
		key := strings.ToLower(name)
		if name == "" || seen[key] || exactName(name, words) {
			continue
		}
		seen[key] = true
		question += " " + name
		if len(seen) == 6 {
			break
		}
	}
	return question
}

func address(n graph.Node) End {
	return End{Path: n.File, Symbol: n.Name, Line: n.Line}
}

func match(n graph.Node, q Query, words []questionWord) int {
	if len(q.Paths) > 0 && !has(q.Paths, n.File) || len(q.Symbols) > 0 && !has(q.Symbols, n.Name) {
		return 0
	}
	if len(q.Paths) > 0 || len(q.Symbols) > 0 {
		return 1
	}
	name, path := strings.ToLower(n.Name), strings.ToLower(n.File)
	if exactName(n.Name, words) {
		return 3
	}
	rank := 0
	for _, word := range words {
		if word.full == path && path != "" {
			return 3
		}
		if utf8.RuneCountInString(word.full) >= 2 {
			if name != "" && strings.Contains(name, word.full) {
				rank = 2
			} else if name == "" && strings.Contains(path, word.full) && rank < 1 {
				rank = 1
			}
		}
	}
	return rank
}

func exactName(name string, words []questionWord) bool {
	name = strings.ToLower(name)
	if name == "" {
		return false
	}
	for _, word := range words {
		if word.full == name || word.short == name {
			return true
		}
	}
	return false
}

type questionWord struct {
	full  string
	short string
}

func questionWords(question string, g *graph.Graph) []questionWord {
	files := make(map[string]bool)
	for _, n := range g.Nodes {
		files[strings.ToLower(path.Base(n.File))] = true
	}
	parts := strings.FieldsFunc(strings.ToLower(question), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '/' && r != '.'
	})
	words := make([]questionWord, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimRight(part, ".")
		word := questionWord{full: part}
		if !strings.Contains(part, "/") && !files[part] {
			if dot := strings.LastIndex(part, "."); dot >= 0 {
				word.short = part[dot+1:]
			}
		}
		words = append(words, word)
	}
	return words
}

func has(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

type candidate struct {
	hit     Hit
	rank    int
	score   float64
	reasons []Reason
}

func firstScreen(groups map[End]*candidate) []Hit {
	candidates := make([]*candidate, 0, len(groups))
	for _, c := range groups {
		candidates = append(candidates, c)
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.rank != b.rank {
			return a.rank > b.rank
		}
		if a.score != b.score {
			return a.score > b.score
		}
		if a.hit.Path != b.hit.Path {
			return a.hit.Path < b.hit.Path
		}
		if a.hit.Line != b.hit.Line {
			return a.hit.Line < b.hit.Line
		}
		return a.hit.Symbol < b.hit.Symbol
	})
	for _, c := range candidates {
		sort.Slice(c.reasons, func(i, j int) bool {
			return reasonKey(c.reasons[i]) < reasonKey(c.reasons[j])
		})
	}

	selected := make([]Hit, len(candidates))
	count := 0
	hits := func() []Hit {
		result := []Hit{}
		for _, hit := range selected {
			if len(hit.Reasons) > 0 {
				result = append(result, hit)
			}
		}
		return result
	}
	add := func(i int, reason Reason) bool {
		hit := &selected[i]
		for _, existing := range hit.Reasons {
			if reasonKey(existing) == reasonKey(reason) {
				return true
			}
		}
		newHit := len(hit.Reasons) == 0
		if newHit {
			if count == 6 {
				return false
			}
			*hit = candidates[i].hit
		}
		hit.Reasons = append(hit.Reasons, reason)
		data, _ := json.Marshal(hits())
		if utf8.RuneCount(data) > 3000 {
			hit.Reasons = hit.Reasons[:len(hit.Reasons)-1]
			return false
		}
		if newHit {
			count++
		}
		return true
	}

	for _, kind := range []string{"exact", "calls", "similarity"} {
		found := false
		for pass := 0; pass < 2 && !found; pass++ {
			for i, c := range candidates {
				if (len(selected[i].Reasons) > 0) != (pass == 0) {
					continue
				}
				for _, reason := range c.reasons {
					match := kind == "exact" && c.rank == 3 && reason.Source == "graph" && (reason.Kind == "definition" || reason.Kind == "file") ||
						kind == "calls" && reason.Source == "graph" && reason.Kind == "calls" ||
						kind == "similarity" && reason.Source == "semantic" && reason.Kind == "similarity"
					if match && add(i, reason) {
						found = true
						break
					}
				}
				if found {
					break
				}
			}
		}
	}
	for i, c := range candidates {
		if len(selected[i].Reasons) == 0 {
			for _, reason := range c.reasons {
				if add(i, reason) {
					break
				}
			}
		}
	}
	for pass := 0; pass < 2; pass++ {
		for i, c := range candidates {
			if len(selected[i].Reasons) == 0 {
				continue
			}
			for _, reason := range c.reasons {
				sameKind := false
				for _, existing := range selected[i].Reasons {
					if existing.Source == reason.Source && existing.Kind == reason.Kind {
						sameKind = true
						break
					}
				}
				if (pass == 0) != sameKind {
					add(i, reason)
				}
			}
		}
	}
	for i := range selected {
		sort.Slice(selected[i].Reasons, func(a, b int) bool {
			return reasonKey(selected[i].Reasons[a]) < reasonKey(selected[i].Reasons[b])
		})
	}
	return hits()
}

func reasonKey(reason Reason) string {
	data, _ := json.Marshal(reason)
	return string(data)
}
