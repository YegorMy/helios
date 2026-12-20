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
		Description: "Find code by behavior with question. For known names use symbols or repo-relative paths (arrays). Callers: {\"symbols\":[\"Foo\"],\"relation\":\"calls\",\"direction\":\"incoming\"}; outgoing for callees. Other relation values: imports, imports_via_reexport, contains. Choose revision (default HEAD), full ref or worktree=true (read disk). Compare: before=full SHA, optional question, no navigation. shown/before_shown skip seen lines (1-based, inclusive). local=true disables semantics.",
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
