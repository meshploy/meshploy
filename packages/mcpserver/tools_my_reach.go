package mcpserver

import (
	"context"

	"github.com/mark3labs/mcp-go/mcp"
	mcpsdk "github.com/mark3labs/mcp-go/server"
)

// What the user may connect to from their own machines on the mesh.
func (s *srv) registerMyReachTools(ms *mcpsdk.MCPServer) {
	ms.AddTool(
		mcp.NewTool("list_my_reach",
			mcp.WithDescription("What the user may connect to from their own machines on the mesh: databases (engine, database name and user, the address and port to connect to; never the password) "+
				"and other services listening on a port of their own, each with why they may. Web apps are not listed: they open at their routes. "+
				"An owner or admin reaches everything; a member reaches a database once it is switched on for their machines."),
		),
		s.handleListMyReach,
	)
}

func (s *srv) handleListMyReach(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	r, err := s.c.MyReach(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(r)
}
