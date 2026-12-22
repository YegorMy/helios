package mcpserver

import (
	"context"

	"github.com/YegorMy/helios/internal/research"
	"github.com/YegorMy/helios/internal/version"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func New(vector func(context.Context, research.VectorQuery) (research.VectorResult, error), lsp func(context.Context, research.LSPQuery) (research.LSPResult, error)) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "helios", Version: version.Version}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "vector_search",
		Description: "Find code by behavior when you don't know the name. Pass question, e.g. {\"question\":\"Where is the total price calculated?\"}. Returns similar code ranges, not callers. VoyageAI embeds the question and reranks candidates; network charges may apply. Read the matching code. Files listed in semantic.not_searched.paths differ from the index and were not searched: read them directly. Use lsp_search with its path for navigation. Default HEAD; choose revision, full ref or worktree=true. shown skips seen lines (1-based, inclusive).",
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
		Name:        "lsp_search",
		Description: `Navigate a trusted project with a local language server, without models. One server per batch. Default HEAD; choose revision, full ref or worktree=true. Paths are relative to the Git root. Example: {"requests":[{"op":"symbols","path":"price.go"},{"op":"incoming","path":"price.go","symbol":"Price"}]}. Use symbols for declarations, definition at a use site, references for uses excluding the declaration, incoming for callers and outgoing for callees. For the last three, pass an exact symbol from that file or a position. Positions use 1-based line and column (UTF-16). Use limit per request and next as offset. Check skipped files, server state and each result's status. Empty results do not prove no uses.`,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, query research.LSPQuery) (*mcp.CallToolResult, research.LSPResult, error) {
		result, err := lsp(ctx, query)
		if err != nil {
			return nil, research.LSPResult{}, err
		}
		return nil, result, nil
	})
	return server
}
