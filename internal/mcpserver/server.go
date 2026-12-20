package mcpserver

import (
	"context"

	"github.com/YegorMy/helios/internal/research"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func New(vector func(context.Context, research.VectorQuery) (research.VectorResult, error), graph func(context.Context, research.GraphQuery) (research.GraphResult, error)) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "helios", Version: "0.1.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "vector_search",
		Description: "Find code by behavior when you don't know the name. Pass question, e.g. {\"question\":\"Where is the total price calculated?\"}. Returns similar code ranges, not callers. VoyageAI embeds the question and reranks candidates; network charges may apply. Read the matching code. Use graph_search only if you need links. Default HEAD; choose revision, full ref or worktree=true. shown skips seen lines (1-based, inclusive).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, query research.VectorQuery) (*mcp.CallToolResult, research.VectorResult, error) {
		result, err := vector(ctx, query)
		if err != nil {
			return nil, research.VectorResult{}, err
		}
		if result.Hits == nil {
			result.Hits = []research.Hit{}
		}
		return nil, result, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "graph_search",
		Description: `Find definitions by symbol or path, or follow one edge without models. Use both to distinguish namesakes. Who calls shop.Price? {"symbol":"Price","path":"shop/price.go","relation":"calls","direction":"incoming"}. What does Total call? {"symbol":"Total","relation":"calls","direction":"outgoing"}. Also imports, imports_via_reexport, contains. Default HEAD; choose revision, full ref or worktree=true. To compare instead, pass before (full SHA) without navigation. shown/before_shown skip seen lines (1-based, inclusive).`,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, query research.GraphQuery) (*mcp.CallToolResult, research.GraphResult, error) {
		result, err := graph(ctx, query)
		if err != nil {
			return nil, research.GraphResult{}, err
		}
		if result.Hits == nil {
			result.Hits = []research.Hit{}
		}
		return nil, result, nil
	})
	return server
}
