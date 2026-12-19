package research

import (
	"strings"
	"unicode"

	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/source"
)

type edgeGroup struct {
	kind     string
	from, to graph.Node
}

func groupEdge(g *graph.Graph, edge graph.Edge) edgeGroup {
	from, to := g.Nodes[edge.From], g.Nodes[edge.To]
	from.Line, to.Line = 0, 0
	from.EndLine, to.EndLine = 0, 0
	return edgeGroup{kind: edge.Kind, from: from, to: to}
}

func impactCandidates(changes []source.FileDiff, before, after *graph.Graph, beforeSHA, afterSHA string) (map[End]*candidate, map[End]*candidate) {
	left, right := make(map[End]*candidate), make(map[End]*candidate)
	leftLines, rightLines := make(source.ShownLines), make(source.ShownLines)
	addRange := func(groups map[End]*candidate, shown source.ShownLines, sha, path, kind string, side source.DiffSide) {
		if len(side.Lines) == 0 {
			return
		}
		endLine := side.Start + len(side.Lines) - 1
		addCandidate(groups, sha, End{Path: path, Line: side.Start}, endLine, 2, Reason{Source: "git", Kind: kind})
		shown[path] = append(shown[path], source.LineRange{Start: side.Start, End: endLine})
	}
	for _, change := range changes {
		if len(change.Hunks) == 0 {
			switch change.Kind {
			case "added":
				addCandidate(right, afterSHA, End{Path: change.Path}, 0, 2, Reason{Source: "git", Kind: change.Kind})
			case "deleted":
				addCandidate(left, beforeSHA, End{Path: change.Path}, 0, 2, Reason{Source: "git", Kind: change.Kind})
			}
		}
		for _, hunk := range change.Hunks {
			addRange(left, leftLines, beforeSHA, change.Path, change.Kind, hunk.Before)
			addRange(right, rightLines, afterSHA, change.Path, change.Kind, hunk.After)
		}
	}
	var leftChanges, rightChanges map[graph.Edge]string
	if before != nil && after != nil {
		leftChanges, rightChanges = edgeChanges(before, after, changes)
	}
	if before != nil {
		addImpactEdges(left, beforeSHA, before, leftLines, leftChanges)
	}
	if after != nil {
		addImpactEdges(right, afterSHA, after, rightLines, rightChanges)
	} else if before != nil {
		addNameCandidates(right, afterSHA, changes, before.Nodes)
	}
	return left, right
}

func addNameCandidates(groups map[End]*candidate, sha string, changes []source.FileDiff, nodes []graph.Node) {
	changed := make(map[string]bool, len(changes))
	for _, change := range changes {
		changed[change.Path] = true
	}
	names := make(map[string]End)
	for _, node := range nodes {
		if node.Name == "" || node.Line <= 0 || changed[node.File] {
			continue
		}
		end := address(node)
		if existing, ok := names[node.Name]; ok && existing != end {
			names[node.Name] = End{}
		} else if !ok {
			names[node.Name] = end
		}
	}
	for _, change := range changes {
		for _, hunk := range change.Hunks {
			for i, line := range hunk.After.Lines {
				words := nameWords(line)
				for _, word := range words {
					if end, ok := names[word]; ok && end.Line > 0 {
						from := End{Path: change.Path, Line: hunk.After.Start + i}
						addCandidate(groups, sha, end, 0, 3, Reason{Source: "patch", Kind: "name", From: &from})
						delete(names, word)
					}
				}
			}
		}
	}
}

func nameWords(line string) []string {
	return strings.FieldsFunc(line, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '$'
	})
}

func addMentionCandidates(groups map[End]*candidate, sha string, changes []source.FileDiff, names map[string]bool) {
	for _, change := range changes {
		for _, hunk := range change.Hunks {
			for i, line := range hunk.After.Lines {
				for _, word := range nameWords(line) {
					if names[strings.ToLower(word)] {
						addCandidate(groups, sha, End{Path: change.Path, Line: hunk.After.Start + i}, 0, 3,
							Reason{Source: "patch", Kind: "mention"})
						break
					}
				}
			}
		}
	}
}

func addImpactEdges(groups map[End]*candidate, sha string, g *graph.Graph, changed source.ShownLines, changes map[graph.Edge]string) {
	affected := make(map[int]bool)
	for i, node := range g.Nodes {
		if node.Line == 0 {
			continue
		}
		end := node.EndLine
		if end == 0 {
			end = node.Line
		}
		if changed.Intersects(node.File, source.LineRange{Start: node.Line, End: end}) {
			affected[i] = true
		}
	}
	for _, edge := range g.Edges {
		change := changes[edge]
		rank := 1
		if change == "" {
			if edge.Kind != "calls" || !affected[edge.To] || edge.CallLine == 0 ||
				changed.Intersects(g.Nodes[edge.From].File, source.LineRange{Start: edge.CallLine, End: edge.CallLine}) {
				continue
			}
			rank = 4
		} else if edge.Kind == "calls" {
			rank = 5
		}
		node := edge.From
		if edge.Kind == "contains" {
			node = edge.To
		}
		reason := graphEdgeReason(g, edge)
		reason.Change = change
		addCandidate(groups, sha, address(g.Nodes[node]), 0, rank, reason)
	}
}

func edgeChanges(before, after *graph.Graph, changes []source.FileDiff) (map[graph.Edge]string, map[graph.Edge]string) {
	left, right := unmatchedEdges(before, after, changes)
	leftGroups, rightGroups := make(map[edgeGroup]bool), make(map[edgeGroup]bool)
	for _, edge := range left {
		leftGroups[groupEdge(before, edge)] = true
	}
	for _, edge := range right {
		rightGroups[groupEdge(after, edge)] = true
	}
	oldChanges, newChanges := make(map[graph.Edge]string), make(map[graph.Edge]string)
	for _, edge := range left {
		change := "removed"
		if rightGroups[groupEdge(before, edge)] {
			change = "touched"
		}
		oldChanges[edge] = change
	}
	for _, edge := range right {
		change := "added"
		if leftGroups[groupEdge(after, edge)] {
			change = "touched"
		}
		newChanges[edge] = change
	}
	return oldChanges, newChanges
}

func unmatchedEdges(before, after *graph.Graph, changes []source.FileDiff) ([]graph.Edge, []graph.Edge) {
	hunks := make(map[string][]source.Hunk, len(changes))
	for _, change := range changes {
		hunks[change.Path] = change.Hunks
	}
	translate := func(file string, line int, node bool) (int, bool) {
		if line == 0 {
			return 0, true
		}
		shift := 0
		for _, hunk := range hunks[file] {
			start, count := hunk.Before.Start, len(hunk.Before.Lines)
			if line < start || (count == 0 && line == start) {
				break
			}
			if count > 0 && line < start+count {
				if node && count == len(hunk.After.Lines) {
					return line + shift, true
				}
				return 0, false
			}
			shift += len(hunk.After.Lines) - count
		}
		return line + shift, true
	}

	afterNodes := make(map[graph.Node]int, len(after.Nodes))
	for i, node := range after.Nodes {
		node.EndLine = 0
		afterNodes[node] = i
	}
	nodes := make([]int, len(before.Nodes))
	for i, node := range before.Nodes {
		nodes[i] = -1
		line, ok := translate(node.File, node.Line, true)
		if !ok {
			continue
		}
		node.Line = line
		node.EndLine = 0
		if index, found := afterNodes[node]; found {
			nodes[i] = index
		}
	}
	afterEdges := make(map[graph.Edge]struct{}, len(after.Edges))
	for _, edge := range after.Edges {
		afterEdges[edge] = struct{}{}
	}
	var left, right []graph.Edge
	for _, edge := range before.Edges {
		line, ok := translate(before.Nodes[edge.From].File, edge.CallLine, false)
		if ok && nodes[edge.From] >= 0 && nodes[edge.To] >= 0 {
			mapped := graph.Edge{From: nodes[edge.From], To: nodes[edge.To], Kind: edge.Kind, CallLine: line}
			if _, found := afterEdges[mapped]; found {
				delete(afterEdges, mapped)
				continue
			}
		}
		left = append(left, edge)
	}
	for _, edge := range after.Edges {
		if _, found := afterEdges[edge]; found {
			right = append(right, edge)
		}
	}
	return left, right
}
