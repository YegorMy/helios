package mcpserver

import (
	"context"

	"github.com/YegorMy/helios/internal/research"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func New(search func(context.Context, research.Query) (research.Result, error)) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "helios", Version: "0.1.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "research_code",
		Description: "Find code in the configured checkout by question, paths or symbols. Set relation (calls, imports, imports_via_reexport, contains) and direction (incoming or outgoing) to follow a link. Paths are relative to the Git root. Use shown to exclude already shown lines by Git-root-relative path and inclusive start and end line numbers, starting at 1. Choose at most one source: worktree=true for files on disk in the configured checkout, ref for a full ref name at its current tip, or revision for a Git expression (default: HEAD). For worktree hits, revision is the underlying HEAD; read the lines on disk. Set local to true to disable all semantic search.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, query research.Query) (*mcp.CallToolResult, research.Result, error) {
		result, err := search(ctx, query)
		if err != nil {
			return nil, research.Result{}, err
		}
		if result.Hits == nil {
			result.Hits = []research.Hit{}
		}
		return nil, result, nil
	})
	return server
}
