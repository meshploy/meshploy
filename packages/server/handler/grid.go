package handler

import (
	"context"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/server/middleware"
)

// GridRule is who may do one kind of action with a lasting impact, on top of
// the role or right it needs, which the handler checks. An action that asks to
// confirm it's them is a person's alone: no agent and no application does it.
type GridRule struct {
	Label   string   `json:"label"`
	Holds   []string `json:"holds" doc:"The actions it covers"`
	Needs   string   `json:"needs" enum:"update,delete,admin,owner,server_owner" doc:"The right on a project, or the role, it takes"`
	Agent   bool     `json:"agent" doc:"Whether an agent may, where nothing is to confirm"`
	App     bool     `json:"app" doc:"Whether an application connected through OAuth may, where nothing is to confirm"`
	Confirm string   `json:"confirm" enum:"never,in_production,always" doc:"When a person confirms it's them"`
}

const (
	confirmNever        = "never"
	confirmInProduction = "in_production"
	confirmAlways       = "always"
)

// The grid: every rule an action goes through with allow, and what the console
// shows (GET /access-grid). Whether an agent or an application may, and when a
// person confirms, is changed here; Needs is only shown, and is changed in the
// check of each handler too.
var (
	eraseData = GridRule{Label: "Erase or overwrite data", Needs: "delete", Agent: true, App: true, Confirm: confirmInProduction, Holds: []string{
		"Delete a database, a volume or a project", "Wipe a database, or restore a backup over it",
		"Destroy a stack that holds a database, or with its volumes", "Remove a workload no service owns, with its data (admin)"}}
	writeDatabase = GridRule{Label: "Write to a database", Needs: "update", Agent: true, Confirm: confirmInProduction, Holds: []string{
		"Run a query that may write, from the Explorer"}}
	changeDatabasePassword = GridRule{Label: "Change a database's password, or a model's key", Needs: "update", Agent: true, App: true, Confirm: confirmInProduction, Holds: []string{
		"Give a database a new password, and restart it and what connects to it", "Give a model that runs as an API a new key, and restart it and what calls it"}}
	cutBackups = GridRule{Label: "Cut back backups", Needs: "update", Agent: true, App: true, Confirm: confirmInProduction, Holds: []string{
		"Delete or pause the backups of a database or a volume, or keep them for fewer days"}}
	openServiceTerminal = GridRule{Label: "Open a terminal in a service", Needs: "update", Agent: true, Confirm: confirmInProduction, Holds: []string{
		"A shell in one of its containers"}}
	changeMachines = GridRule{Label: "Add or remove a machine", Needs: "admin", Agent: true, Confirm: confirmNever, Holds: []string{
		"Make a token a machine joins with", "Allow someone's phone", "Remove a machine"}}
	joinNetwork = GridRule{Label: "Join a computer to the network only", Needs: "admin", Agent: true, App: true, Confirm: confirmNever, Holds: []string{
		"Make a token that puts a machine on the network, and not in the cluster, as the desktop app does"}}
	openNodeTerminal = GridRule{Label: "Open a terminal on a machine", Needs: "admin", Confirm: confirmAlways, Holds: []string{
		"A root shell on it"}}
	giveAccess = GridRule{Label: "Give access", Needs: "admin", Confirm: confirmNever, Holds: []string{
		"Invite or add a member", "Grant a member a right", "Make a member agent, or give it a key or a connection", "Open the network: a rule, someone's reach, a machine's owner", "Let previews use production's databases"}}
	removeMember = GridRule{Label: "Remove a member", Needs: "admin", Confirm: confirmAlways, Holds: []string{
		"Remove a member; an admin is removed by the owner alone"}}
	givePower = GridRule{Label: "Make an admin, or give an agent access", Needs: "admin", Confirm: confirmAlways, Holds: []string{
		"Make, add or invite an admin", "Make an admin agent, or give it a key or a connection", "Grant an agent a right"}}
	cutSystemBackups = GridRule{Label: "Cut back the system's backups", Needs: "admin", Confirm: confirmAlways, Holds: []string{
		"Delete or pause them, or keep them for fewer days", "Remove a storage integration, where backups go"}}
	deleteWorkspace = GridRule{Label: "Delete the workspace", Needs: "owner", Confirm: confirmAlways, Holds: []string{
		"Delete it and everything in it"}}
	changeServer = GridRule{Label: "Change the whole server", Needs: "server_owner", Confirm: confirmAlways, Holds: []string{
		"Restore the system database", "Switch the mesh policy on or off", "Migrate from Dokploy", "Upgrade the cluster's k3s, or let it take patches at night"}}

	grid = []GridRule{eraseData, writeDatabase, changeDatabasePassword, cutBackups, openServiceTerminal, changeMachines, joinNetwork, openNodeTerminal,
		giveAccess, removeMember, givePower, cutSystemBackups, deleteWorkspace, changeServer}
)

// ReauthRequiredTitle is the title of the 403 an action answers when the
// person must confirm it is them first (POST /api/v1/me/reauth). The console
// recognises it, asks, and tries again; the CLI says to run meshploy auth confirm.
const ReauthRequiredTitle = "Reauthentication required"

// allow lets the caller through what rule says, in projectID when the rule
// tells production apart (uuid.Nil otherwise). A person confirms by having
// signed in to the console, or confirmed, within service.ReauthWindow, through
// the console session or the CLI token it came with. An application acting as
// a person, through OAuth or Meshploy Cloud, cannot type their password.
func (h *Handler) allow(ctx context.Context, rule GridRule, projectID uuid.UUID) error {
	confirm, where := rule.Confirm == confirmAlways, ""
	if rule.Confirm == confirmInProduction && !h.belowProduction(ctx, projectID) {
		confirm, where = true, " in production"
	}
	what := strings.ToLower(rule.Label[:1]) + rule.Label[1:] + where
	sid := middleware.SessionFromContext(ctx)
	if (confirm || !rule.App) && (middleware.CredentialFromContext(ctx) == middleware.CredentialOAuth || h.svc.Auth.IsAppSession(ctx, sid)) {
		return huma.Error403Forbidden("an application may not " + what + ": a person does it in the console or the CLI")
	}
	if confirm || !rule.Agent {
		principal, _ := middleware.UserFromContext(ctx)
		if agent, err := h.isAgent(ctx, principal); err != nil {
			return err
		} else if agent {
			return huma.Error403Forbidden("an agent may not " + what + ": only a person can")
		}
	}
	if !confirm || h.svc.Auth.Confirmed(ctx, sid, middleware.CLITokenFromContext(ctx)) {
		return nil
	}
	return &huma.ErrorModel{Status: http.StatusForbidden, Title: ReauthRequiredTitle,
		Detail: "confirm it's you: enter a code from your authenticator app, or your password if you do not use two-factor. " +
			"In the CLI, run meshploy auth confirm; update the CLI if it does not have it"}
}

// belowProduction says whether a project is a level below production, made to
// be thrown away, as a CI does with a review environment. One that cannot be
// read counts as production.
func (h *Handler) belowProduction(ctx context.Context, projectID uuid.UUID) bool {
	p, err := h.svc.Projects.Get(ctx, projectID)
	return err == nil && p.EnvLevel > 0
}

type GridOutput struct {
	Body []GridRule
}

func (h *Handler) registerGridRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-access-grid",
		Method:      http.MethodGet,
		Path:        "/api/v1/access-grid",
		Summary:     "Who may do the actions with a lasting impact: people, agents and applications",
		Tags:        []string{"Permissions"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, _ *struct{}) (*GridOutput, error) {
		if _, err := requireUser(ctx); err != nil {
			return nil, err
		}
		return &GridOutput{Body: grid}, nil
	})
}
