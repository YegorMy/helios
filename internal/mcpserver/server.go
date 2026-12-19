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
		Description: "Find code by question, paths or symbols. To follow a link, set relation (calls, imports, imports_via_reexport, contains) and direction (incoming or outgoing). Choose one target: revision for a Git expression (default: HEAD), ref for a full ref name at its current tip, or worktree=true for files on disk. For worktree hits, revision is the underlying HEAD; read the lines on disk. To compare a commit with the target, set before to its full commit SHA and omit paths, symbols, relation and direction. In comparisons, name a symbol in the question to prioritize matching calls or patch hints, even in local mode. A question also searches the target by meaning unless local is true. Check before_graph for the starting commit and graph for the target. Use before_shown and shown to exclude lines already seen in the starting commit and target respectively. Paths are relative to the Git root. Line ranges start at 1 and include both ends. Set local to true to disable all semantic search.",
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
