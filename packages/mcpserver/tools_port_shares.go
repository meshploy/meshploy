package mcpserver

import (
	"context"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	mcpsdk "github.com/mark3labs/mcp-go/server"
	"github.com/meshploy/packages/client"
)

// Port shares: a port of a machine of the caller's own at an address, for
// named people on the mesh or, where allowed, for anyone. Not share_app, which
// shares a service's app with people by email.
func (s *srv) registerPortShareTools(ms *mcpsdk.MCPServer) {
	ms.AddTool(
		mcp.NewTool("share_port",
			mcp.WithDescription("Share a port of one of the user's own machines (one they joined to the mesh with a token they made) at a derived address: "+
				"<port>-<their name>.internal.<domain> on the mesh, for them and the members named, or with public true <name>-<their name>.<domain> on the internet, "+
				"where the organisation lets members do so. It stops by itself after a day unless for or until_stopped says otherwise. "+
				"For something running on a laptop, such as localhost:3000, shared with a colleague."),
			mcp.WithString("node", mcp.Required(), mcp.Description("The machine, by ID or name: one the user owns (list_resources type=nodes)")),
			mcp.WithNumber("port", mcp.Required(), mcp.Description("The port on that machine, 1 to 65535")),
			mcp.WithString("with", mcp.Description("Emails of members it is shared with, comma-separated (private shares)")),
			mcp.WithBoolean("public", mcp.Description("Serve it on the internet rather than on the mesh")),
			mcp.WithString("name", mcp.Description("A public share's address starts with this; the port when empty")),
			mcp.WithString("for", mcp.Description("How long it lasts, as 30m, 8h or 7d; a day when empty")),
			mcp.WithBoolean("until_stopped", mcp.Description("Keep it until stopped, with no end")),
		),
		s.handleSharePort,
	)
	ms.AddTool(
		mcp.NewTool("list_port_shares",
			mcp.WithDescription("The user's port shares: address, machine, port, who can open it, and when it ends. all true lists everyone's, for an owner or admin."),
			mcp.WithBoolean("all", mcp.Description("Everyone's shares (owners and admins)")),
			mcp.WithBoolean("with_me", mcp.Description("The shares other people made with the user, instead of the user's own")),
		),
		s.handleListPortShares,
	)
	ms.AddTool(
		mcp.NewTool("extend_port_share",
			mcp.WithDescription("Give a port share a new end, counted from now, or none with until_stopped."),
			mcp.WithString("share_id", mcp.Required(), mcp.Description("The share's ID (list_port_shares)")),
			mcp.WithString("for", mcp.Description("How long from now, as 30m, 8h or 7d; a day when empty")),
			mcp.WithBoolean("until_stopped", mcp.Description("Keep it until stopped")),
		),
		s.handleExtendPortShare,
	)
	ms.AddTool(
		mcp.NewTool("stop_port_share",
			mcp.WithDescription("Stop a port share: its address stops answering and what it granted goes."),
			mcp.WithString("share_id", mcp.Required(), mcp.Description("The share's ID (list_port_shares)")),
		),
		s.handleStopPortShare,
	)
}

func (s *srv) handleSharePort(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var with []string
	for _, e := range strings.Split(mcp.ParseString(req, "with", ""), ",") {
		if e = strings.TrimSpace(e); e != "" {
			with = append(with, e)
		}
	}
	sh, err := s.c.CreatePortShare(s.orgID, client.PortShareBody{
		Node: mcp.ParseString(req, "node", ""), Port: int(mcp.ParseFloat64(req, "port", 0)), With: with,
		Public: mcp.ParseBoolean(req, "public", false), Name: mcp.ParseString(req, "name", ""),
		For: mcp.ParseString(req, "for", ""), UntilStopped: mcp.ParseBoolean(req, "until_stopped", false)})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(sh)
}

func (s *srv) handleListPortShares(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	var shares []client.PortShare
	var err error
	if mcp.ParseBoolean(req, "with_me", false) {
		shares, err = s.c.ListPortSharesWithMe(s.orgID)
	} else {
		shares, err = s.c.ListPortShares(s.orgID, mcp.ParseBoolean(req, "all", false))
	}
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(shares)
}

func (s *srv) handleExtendPortShare(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	sh, err := s.c.ExtendPortShare(s.orgID, mcp.ParseString(req, "share_id", ""), mcp.ParseString(req, "for", ""),
		mcp.ParseBoolean(req, "until_stopped", false))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(sh)
}

func (s *srv) handleStopPortShare(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if err := s.c.StopPortShare(s.orgID, mcp.ParseString(req, "share_id", "")); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText("Stopped."), nil
}
