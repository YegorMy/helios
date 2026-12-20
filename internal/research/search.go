package research

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/index"
	"github.com/YegorMy/helios/internal/source"
)

func resolveTarget(ctx context.Context, store index.Store, revision, ref string, worktree bool) (searchTarget, error) {
	var target searchTarget
	if ref != "" && revision != "" {
		return target, fmt.Errorf("ref and revision cannot be combined")
	}
	if worktree && (ref != "" || revision != "") {
		return target, fmt.Errorf("worktree cannot be combined with ref or revision")
	}
	var err error
	if worktree {
		var tree source.Worktree
		tree, err = source.ScanWorktree(ctx, store.Repo, store.Selection)
		target.tree = &tree
		target.address, target.sha = tree.Address, tree.Head
	} else if ref != "" {
		target.address, target.sha, err = source.ResolveRefSource(ctx, store.Repo, ref)
	} else {
		target.sha, err = source.ResolveCommit(ctx, store.Repo, revision)
		target.address = source.Address{Kind: source.CommitAddress, Commit: target.sha}
	}
	return target, err
}

func Vector(ctx context.Context, q VectorQuery, store index.Store) (VectorResult, error) {
	if strings.TrimSpace(q.Question) == "" {
		return VectorResult{}, fmt.Errorf("question is required")
	}
	target, err := resolveTarget(ctx, store, q.Revision, q.Ref, q.Worktree)
	if err != nil {
		return VectorResult{}, err
	}
	result := VectorResult{Hits: []Hit{}}
	result.Semantic, err = semanticCandidates(ctx, q, store, target, &result.Hits, &result.Usage)
	if err != nil {
		return VectorResult{}, usageError(err, result.Usage)
	}
	return result, nil
}

func Graph(ctx context.Context, q GraphQuery, store index.Store) (GraphResult, error) {
	if q.Before != "" && (len(q.Paths) > 0 || len(q.Symbols) > 0 || q.Relation != "" || q.Direction != "") {
		return GraphResult{}, fmt.Errorf("before cannot be combined with paths, symbols, relation or direction")
	}
	if q.Before == "" && len(q.Paths) == 0 && len(q.Symbols) == 0 {
		return GraphResult{}, fmt.Errorf("path or symbol is required")
	}
	if (q.Relation == "") != (q.Direction == "") {
		return GraphResult{}, fmt.Errorf("relation and direction must be provided together")
	}
	if q.Relation != "" {
		switch q.Relation {
		case "calls", "contains", "imports", "imports_via_reexport":
		default:
			return GraphResult{}, fmt.Errorf("unknown relation %q", q.Relation)
		}
		if q.Direction != "incoming" && q.Direction != "outgoing" {
			return GraphResult{}, fmt.Errorf("unknown direction %q", q.Direction)
		}
	}

	target, err := resolveTarget(ctx, store, q.Revision, q.Ref, q.Worktree)
	if err != nil {
		return GraphResult{}, err
	}
	g, coverage := readGraph(store, target.sha)
	result := GraphResult{
		Graph: coverage,
		Hits:  []Hit{},
	}
	if q.Before != "" {
		_, beforeSHA, err := source.ResolveCommitSource(ctx, store.Repo, q.Before)
		if err != nil {
			return GraphResult{}, err
		}
		changes, err := source.Compare(ctx, store.Repo, store.Selection, beforeSHA, target.sha, target.tree)
		if err != nil {
			return GraphResult{}, err
		}
		before, beforeCoverage := g, coverage
		if beforeSHA != target.sha {
			before, beforeCoverage = readGraph(store, beforeSHA)
		}
		result.BeforeGraph = &beforeCoverage
		if g != nil && target.tree != nil && len(target.tree.Paths) > 0 {
			result.Graph.Status = "stale"
			result.Graph.Reason = "worktree_changes"
			g = nil
		}
		left, right := impactCandidates(changes, before, g, beforeSHA, target.sha)
		excludeShown(left, q.BeforeShown)
		excludeShown(right, q.Shown)
		result.Hits = firstScreen(left, right, q.Worktree)
		return result, nil
	}
	groups := make(map[End]*candidate)
	if g != nil {
		if target.tree != nil && len(target.tree.Paths) > 0 {
			g.ExcludePaths(target.tree.Paths)
			result.Graph.Status = "stale"
			result.Graph.Reason = "worktree_changes"
		}
		groups = graphCandidates(q, target.sha, g)
	}
	excludeShownAddresses(groups, q.Shown)
	result.Hits = firstScreen(nil, groups, q.Worktree)
	return result, nil
}

func usageError(err error, usage *Usage) error {
	if usage != nil {
		return fmt.Errorf("embedding_tokens=%d rerank_tokens=%d: %w", usage.EmbeddingTokens, usage.RerankTokens, err)
	}
	return err
}

func readGraph(store index.Store, sha string) (*graph.Graph, Coverage) {
	g, err := store.ReadGraph(sha)
	coverage := Coverage{Status: "exact", Revision: sha}
	if err != nil {
		coverage.Status, coverage.Reason = "unavailable", err.Error()
	} else if g == nil {
		coverage.Status, coverage.Reason = "unavailable", "not_indexed"
	}
	return g, coverage
}

func excludeShown(groups map[End]*candidate, shown source.ShownLines) {
	for end, c := range groups {
		if end.Line == 0 {
			continue
		}
		reasons := c.reasons[:0]
		for _, reason := range c.reasons {
			last := end.Line
			if reason.Source == "git" {
				last = c.hit.EndLine
			}
			if !shown.Intersects(end.Path, source.LineRange{Start: end.Line, End: last}) {
				reasons = append(reasons, reason)
			}
		}
		c.reasons = reasons
		if len(reasons) == 0 {
			delete(groups, end)
		}
	}
}

func excludeShownAddresses(groups map[End]*candidate, shown source.ShownLines) {
	for end := range groups {
		if end.Line > 0 && shown.Intersects(end.Path, source.LineRange{Start: end.Line, End: end.Line}) {
			delete(groups, end)
		}
	}
}

func graphCandidates(q GraphQuery, sha string, g *graph.Graph) map[End]*candidate {
	anchors := make(map[int]int)
	for i, n := range g.Nodes {
		if (len(q.Paths) == 0 || has(q.Paths, n.File)) && (len(q.Symbols) == 0 || has(q.Symbols, n.Name)) {
			anchors[i] = 1
		}
	}
	groups := make(map[End]*candidate)
	if q.Relation == "" {
		for i, rank := range anchors {
			n := g.Nodes[i]
			kind := "definition"
			if n.Type == "file" {
				kind = "file"
			}
			addCandidate(groups, sha, address(n), 0, rank, Reason{Source: "graph", Kind: kind})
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
	return groups
}

func addCandidate(groups map[End]*candidate, sha string, end End, endLine, rank int, reason Reason) {
	c := groups[end]
	if c == nil {
		c = &candidate{hit: Hit{Path: end.Path, Line: end.Line, EndLine: endLine, Symbol: end.Symbol, Revision: sha}}
		groups[end] = c
	}
	if rank > c.rank {
		c.rank = rank
	}
	c.reasons = append(c.reasons, reason)
}

func addGraphEdge(groups map[End]*candidate, sha string, g *graph.Graph, e graph.Edge, neighbor, rank int) {
	addCandidate(groups, sha, address(g.Nodes[neighbor]), 0, rank, graphEdgeReason(g, e))
}

func graphEdgeReason(g *graph.Graph, e graph.Edge) Reason {
	from, to := address(g.Nodes[e.From]), address(g.Nodes[e.To])
	return Reason{Source: "graph", Kind: e.Kind, From: &from, To: &to, CallLine: e.CallLine}
}

func address(n graph.Node) End {
	return End{Path: n.File, Symbol: n.Name, Line: n.Line}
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
	reasons []Reason
}

func firstScreen(before, after map[End]*candidate, worktree bool) []Hit {
	type sidedCandidate struct {
		*candidate
		before bool
	}
	candidates := make([]sidedCandidate, 0, len(before)+len(after))
	for _, c := range before {
		candidates = append(candidates, sidedCandidate{candidate: c, before: true})
	}
	for _, c := range after {
		c.hit.Worktree = worktree
		candidates = append(candidates, sidedCandidate{candidate: c})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.rank != b.rank {
			return a.rank > b.rank
		}
		if a.hit.Path != b.hit.Path {
			return a.hit.Path < b.hit.Path
		}
		if a.hit.Line != b.hit.Line {
			return a.hit.Line < b.hit.Line
		}
		return a.hit.Symbol < b.hit.Symbol
	})
	changedCall := func(r Reason) bool {
		return r.Kind == "calls" && r.Change != ""
	}
	for _, c := range candidates {
		sort.Slice(c.reasons, func(i, j int) bool {
			a := changedCall(c.reasons[i])
			b := changedCall(c.reasons[j])
			if a != b {
				return a
			}
			return reasonKey(c.reasons[i]) < reasonKey(c.reasons[j])
		})
	}

	selected := []Hit{}
	indices := []int{}
	add := func(i int, reason Reason) bool {
		pos := sort.SearchInts(indices, i)
		newHit := pos == len(indices) || indices[pos] != i
		if newHit {
			if len(selected) == 6 {
				return false
			}
			indices = append(indices, 0)
			copy(indices[pos+1:], indices[pos:])
			indices[pos] = i
			selected = append(selected, Hit{})
			copy(selected[pos+1:], selected[pos:])
			selected[pos] = candidates[i].hit
		} else {
			for _, existing := range selected[pos].Reasons {
				if reasonKey(existing) == reasonKey(reason) {
					return true
				}
			}
		}
		selected[pos].Reasons = append(selected[pos].Reasons, reason)
		data, _ := json.Marshal(selected)
		if utf8.RuneCount(data) > 3000 {
			if newHit {
				indices = append(indices[:pos], indices[pos+1:]...)
				selected = append(selected[:pos], selected[pos+1:]...)
			} else {
				selected[pos].Reasons = selected[pos].Reasons[:len(selected[pos].Reasons)-1]
			}
			return false
		}
		return true
	}

	reserve := func(match func(sidedCandidate, Reason) bool) bool {
		for i, c := range candidates {
			for _, reason := range c.reasons {
				if match(c, reason) && add(i, reason) {
					return true
				}
			}
		}
		return false
	}
	if before != nil {
		var calls [2]bool
		for i, side := range []bool{true, false} {
			calls[i] = reserve(func(c sidedCandidate, r Reason) bool {
				return c.before == side && changedCall(r)
			})
		}
		for i, side := range []bool{true, false} {
			if !calls[i] {
				reserve(func(c sidedCandidate, r Reason) bool {
					return c.before == side && r.Kind == "calls"
				})
			}
		}
		onlyGit := true
		for _, c := range candidates {
			for _, r := range c.reasons {
				if r.Source != "git" {
					onlyGit = false
				}
			}
		}
		if onlyGit {
			for _, side := range []bool{true, false} {
				reserve(func(c sidedCandidate, r Reason) bool { return c.before == side && r.Source == "git" })
			}
		} else {
			reserve(func(_ sidedCandidate, r Reason) bool { return r.Source == "git" })
		}
	}
	for i, c := range candidates {
		if len(selected) == 6 {
			break
		}
		pos := sort.SearchInts(indices, i)
		if pos < len(indices) && indices[pos] == i {
			continue
		}
		for _, reason := range c.reasons {
			if add(i, reason) {
				break
			}
		}
	}
	for pos, i := range indices {
		for _, reason := range candidates[i].reasons {
			sameKind := false
			for _, existing := range selected[pos].Reasons {
				if existing.Source == reason.Source && existing.Kind == reason.Kind {
					sameKind = true
					break
				}
			}
			if !sameKind {
				add(i, reason)
			}
		}
	}
	for _, changed := range []bool{true, false} {
		for _, i := range indices {
			for _, reason := range candidates[i].reasons {
				if changedCall(reason) == changed {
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
	return selected
}

func reasonKey(reason Reason) string {
	data, _ := json.Marshal(reason)
	return string(data)
}
