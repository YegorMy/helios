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
	if q.Before != "" && (len(q.Paths) > 0 || len(q.Symbols) > 0 || q.Relation != "" || q.Direction != "") {
		return Result{}, fmt.Errorf("before cannot be combined with paths, symbols, relation or direction")
	}
	if q.Before == "" && strings.TrimSpace(q.Question) == "" && len(q.Paths) == 0 && len(q.Symbols) == 0 {
		return Result{}, fmt.Errorf("question, path or symbol is required")
	}
	if q.Ref != "" && q.Revision != "" {
		return Result{}, fmt.Errorf("ref and revision cannot be combined")
	}
	if q.Worktree && (q.Ref != "" || q.Revision != "") {
		return Result{}, fmt.Errorf("worktree cannot be combined with ref or revision")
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

	var target searchTarget
	var err error
	if q.Worktree {
		var tree source.Worktree
		tree, err = source.ScanWorktree(ctx, store.Repo, store.Selection)
		target.tree = &tree
		target.address, target.sha = tree.Address, tree.Head
	} else if q.Ref != "" {
		target.address, target.sha, err = source.ResolveRefSource(ctx, store.Repo, q.Ref)
	} else {
		target.sha, err = source.ResolveCommit(ctx, store.Repo, q.Revision)
		target.address = source.Address{Kind: source.CommitAddress, Commit: target.sha}
	}
	if err != nil {
		return Result{}, err
	}
	g, coverage := readGraph(store, target.sha)
	result := Result{
		Graph: coverage,
		Hits:  []Hit{},
	}
	if q.Before != "" {
		_, beforeSHA, err := source.ResolveCommitSource(ctx, store.Repo, q.Before)
		if err != nil {
			return Result{}, err
		}
		changes, err := source.Compare(ctx, store.Repo, store.Selection, beforeSHA, target.sha, target.tree)
		if err != nil {
			return Result{}, err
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
		if q.Local {
			result.Semantic = Coverage{Status: "unavailable", Reason: "local"}
		} else if strings.TrimSpace(q.Question) == "" {
			result.Semantic = Coverage{Status: "unavailable", Reason: "no_question"}
		} else {
			result.Semantic, err = semanticCandidates(ctx, q, q.Question, store, target, right, g, &result.Usage)
			if err != nil {
				return Result{}, usageError(err, result.Usage)
			}
			excludeShownAddresses(right, q.Shown)
		}
		var words []questionWord
		if strings.TrimSpace(q.Question) != "" {
			words = questionWords(q.Question, before, g)
		}
		result.Hits = firstScreen(left, right, q.Worktree, words, false)
		return result, nil
	}
	groups := make(map[End]*candidate)
	semanticQuestion := q.Question
	var words []questionWord
	var mentionNames map[string]bool
	if target.tree != nil && len(target.tree.Paths) > 0 && len(q.Paths) == 0 && len(q.Symbols) == 0 && q.Relation == "" {
		mentionNames = questionNames(q.Question, g)
	}
	if g != nil {
		if target.tree != nil && len(target.tree.Paths) > 0 {
			g.ExcludePaths(target.tree.Paths)
			result.Graph.Status = "stale"
			result.Graph.Reason = "worktree_changes"
		}
		groups, semanticQuestion, words = graphCandidates(q, target.sha, g)
		if q.Relation != "" || len(q.Paths) > 0 || len(q.Symbols) > 0 {
			words = nil
		}
	}
	if len(mentionNames) > 0 {
		changes, err := source.Compare(ctx, store.Repo, store.Selection, target.sha, target.sha, target.tree)
		if err != nil {
			return Result{}, err
		}
		addMentionCandidates(groups, target.sha, changes, mentionNames)
	}
	result.Semantic, err = semanticCandidates(ctx, q, semanticQuestion, store, target, groups, g, &result.Usage)
	if err != nil {
		return Result{}, usageError(err, result.Usage)
	}
	excludeShownAddresses(groups, q.Shown)
	result.Hits = firstScreen(nil, groups, q.Worktree, words, phraseQuestion(q) && !q.Local)
	return result, nil
}

func usageError(err error, usage *Usage) error {
	if usage != nil {
		return fmt.Errorf("embedding_tokens=%d rerank_tokens=%d: %w", usage.EmbeddingTokens, usage.RerankTokens, err)
	}
	return err
}

func questionNames(question string, g *graph.Graph) map[string]bool {
	names := make(map[string]bool)
	text := strings.TrimSpace(question)
	parts := nameWords(text)
	if len(parts) == 1 && parts[0] == text {
		first, _ := utf8.DecodeRuneInString(text)
		if unicode.IsLetter(first) || first == '_' || first == '$' {
			names[strings.ToLower(text)] = true
		}
		return names
	}
	if g != nil {
		words := questionWords(question, g)
		for i := range words {
			words[i].short = ""
		}
		for _, node := range g.Nodes {
			if exactName(node.Name, words) {
				names[strings.ToLower(node.Name)] = true
			}
		}
	}
	return names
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

func graphCandidates(q Query, sha string, g *graph.Graph) (map[End]*candidate, string, []questionWord) {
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
			if exact[e.From] && !q.Local && !phraseQuestion(q) {
				names = append(names, g.Nodes[e.To].Name)
			}
			if exact[e.To] {
				addGraphEdge(groups, sha, g, e, e.From, 0)
				if !q.Local && !phraseQuestion(q) {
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
	return groups, semanticQuestion, words
}

func phraseQuestion(q Query) bool {
	return q.Before == "" && len(q.Paths) == 0 && len(q.Symbols) == 0 &&
		q.Relation == "" && q.Direction == "" && len(strings.Fields(q.Question)) >= 2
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

func questionWords(question string, graphs ...*graph.Graph) []questionWord {
	files := make(map[string]bool)
	for _, g := range graphs {
		if g != nil {
			for _, n := range g.Nodes {
				files[strings.ToLower(path.Base(n.File))] = true
			}
		}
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

func firstScreen(before, after map[End]*candidate, worktree bool, words []questionWord, semanticFirst bool) []Hit {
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
	directCall := func(r Reason) bool {
		return r.Kind == "calls" && r.To != nil && exactName(r.To.Symbol, words)
	}
	hasDirectCall := func(c sidedCandidate) bool {
		for _, r := range c.reasons {
			if directCall(r) {
				return true
			}
		}
		return false
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if semanticFirst && a.score != b.score {
			return a.score > b.score
		}
		if a.rank != b.rank {
			return a.rank > b.rank
		}
		if before == nil {
			if aDirect, bDirect := hasDirectCall(a), hasDirectCall(b); aDirect != bDirect {
				return aDirect
			}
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
	changedCall := func(r Reason) bool {
		return r.Kind == "calls" && r.Change != ""
	}
	for _, c := range candidates {
		sort.Slice(c.reasons, func(i, j int) bool {
			if before == nil {
				if a, b := directCall(c.reasons[i]), directCall(c.reasons[j]); a != b {
					return a
				}
			}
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
	mentions := 0
	add := func(i int, reason Reason) bool {
		pos := sort.SearchInts(indices, i)
		newHit := pos == len(indices) || indices[pos] != i
		mention := reason.Source == "patch" && reason.Kind == "mention"
		if newHit {
			if len(selected) == 6 || mention && mentions == 2 {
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
		if newHit && mention {
			mentions++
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
	if before == nil {
		reserve(func(c sidedCandidate, r Reason) bool {
			return c.rank == 3 && (r.Kind == "definition" || r.Kind == "file")
		})
		_ = reserve(func(_ sidedCandidate, r Reason) bool { return directCall(r) }) ||
			reserve(func(_ sidedCandidate, r Reason) bool { return r.Kind == "calls" })
		reserve(func(_ sidedCandidate, r Reason) bool { return r.Kind == "similarity" })
		reserve(func(_ sidedCandidate, r Reason) bool { return r.Source == "patch" && r.Kind == "mention" })
	} else {
		matchesCall := func(r Reason) bool {
			return r.From != nil && exactName(r.From.Symbol, words) ||
				r.To != nil && exactName(r.To.Symbol, words)
		}
		var calls [2]bool
		for i, side := range []bool{true, false} {
			calls[i] = reserve(func(c sidedCandidate, r Reason) bool {
				return c.before == side && changedCall(r) && matchesCall(r)
			}) || reserve(func(c sidedCandidate, r Reason) bool {
				return c.before == side && changedCall(r)
			})
		}
		for i, side := range []bool{true, false} {
			if !calls[i] {
				_ = reserve(func(c sidedCandidate, r Reason) bool {
					return c.before == side && r.Kind == "calls" && matchesCall(r)
				}) || reserve(func(c sidedCandidate, r Reason) bool {
					return c.before == side && r.Kind == "calls"
				})
			}
		}
		reserve(func(c sidedCandidate, r Reason) bool {
			return !c.before && r.Source == "patch" && r.Kind == "name" && exactName(c.hit.Symbol, words)
		})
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
		reserve(func(_ sidedCandidate, r Reason) bool { return r.Kind == "similarity" })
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
