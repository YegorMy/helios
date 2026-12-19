package research

import (
	"github.com/YegorMy/helios/internal/graph"
	"github.com/YegorMy/helios/internal/source"
)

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
	afterEdges := make(map[graph.Edge]int, len(after.Edges))
	for i, edge := range after.Edges {
		afterEdges[edge] = i
	}
	matched := make([]bool, len(after.Edges))
	var left, right []graph.Edge
	for _, edge := range before.Edges {
		line, ok := translate(before.Nodes[edge.From].File, edge.CallLine)
		if ok && nodes[edge.From] >= 0 && nodes[edge.To] >= 0 {
			mapped := graph.Edge{From: nodes[edge.From], To: nodes[edge.To], Kind: edge.Kind, CallLine: line}
			if index, found := afterEdges[mapped]; found {
				matched[index] = true
				continue
			}
		}
		left = append(left, edge)
	}
	for i, edge := range after.Edges {
		if !matched[i] {
			right = append(right, edge)
		}
	}
	return left, right
}
