package research

import (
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
	return edgeGroup{kind: edge.Kind, from: from, to: to}
}

func edgeChanges(before, after *graph.Graph, changes []source.FileDiff) ([]Reason, []Reason) {
	left, right := unmatchedEdges(before, after, changes)
	leftGroups, rightGroups := make(map[edgeGroup]bool), make(map[edgeGroup]bool)
	for _, edge := range left {
		leftGroups[groupEdge(before, edge)] = true
	}
	for _, edge := range right {
		rightGroups[groupEdge(after, edge)] = true
	}
	var oldReasons, newReasons []Reason
	for _, edge := range left {
		reason := graphEdgeReason(before, edge)
		reason.Change = "removed"
		if rightGroups[groupEdge(before, edge)] {
			reason.Change = "touched"
		}
		oldReasons = append(oldReasons, reason)
	}
	for _, edge := range right {
		reason := graphEdgeReason(after, edge)
		reason.Change = "added"
		if leftGroups[groupEdge(after, edge)] {
			reason.Change = "touched"
		}
		newReasons = append(newReasons, reason)
	}
	return oldReasons, newReasons
}

func unmatchedEdges(before, after *graph.Graph, changes []source.FileDiff) ([]graph.Edge, []graph.Edge) {
	hunks := make(map[string][]source.Hunk, len(changes))
	for _, change := range changes {
		hunks[change.Path] = change.Hunks
	}
	translate := func(file string, line int) (int, bool) {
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
				return 0, false
			}
			shift += len(hunk.After.Lines) - count
		}
		return line + shift, true
	}

	afterNodes := make(map[graph.Node]int, len(after.Nodes))
	for i, node := range after.Nodes {
		afterNodes[node] = i
	}
	nodes := make([]int, len(before.Nodes))
	for i, node := range before.Nodes {
		nodes[i] = -1
		line, ok := translate(node.File, node.Line)
		if !ok {
			continue
		}
		node.Line = line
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
		line, ok := translate(before.Nodes[edge.From].File, edge.CallLine)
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
