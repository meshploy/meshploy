package handler

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/server/middleware"
)

// ReauthRequiredTitle is the title of the 403 an action answers when the
// person must confirm it is them first (POST /api/v1/me/reauth). The console
// recognises it, asks, and tries again; the CLI says to run meshploy auth confirm.
const ReauthRequiredTitle = "Reauthentication required"

// requireReauth lets an action with impact (what, as the notification names
// it) through only for a person who signed in to the console, or confirmed it
// was them, within service.ReauthWindow, through the console session or the
// CLI token it came with. An agent cannot confirm: it is let through only when
// allowed on its page, and the organization is told. An assistant acting as a
// person, connected through MCP or Meshploy Cloud, cannot type their password,
// so it is refused.
func (h *Handler) requireReauth(ctx context.Context, what string) error {
	principal, _ := middleware.UserFromContext(ctx)
	if agent, err := h.isAgent(ctx, principal); err != nil {
		return err
	} else if agent {
		if !h.svc.Agents.MayConfirm(ctx, principal) {
			return huma.Error403Forbidden("this agent may not do this: an owner or admin allows it on the agent's page, under Actions that ask to confirm")
		}
		// Where the organization would not be told of it, it is not done.
		done, ok := ctx.Value(confirmedKey{}).(*confirmedAction)
		orgID, err := h.svc.Agents.AgentOrg(ctx, principal)
		if !ok || err != nil {
			return huma.Error403Forbidden("this route cannot tell the organization what an agent did, so an agent may not do this here")
		}
		*done = confirmedAction{orgID: orgID, agentID: principal, what: what}
		return nil
	}
	sid := middleware.SessionFromContext(ctx)
	if middleware.CredentialFromContext(ctx) == middleware.CredentialOAuth || h.svc.Auth.IsAppSession(ctx, sid) {
		return huma.Error403Forbidden("an assistant acting as you cannot do this: do it in the console, or connect the assistant as an agent")
	}
	if h.svc.Auth.Confirmed(ctx, sid, middleware.CLITokenFromContext(ctx)) {
		return nil
	}
	return &huma.ErrorModel{Status: http.StatusForbidden, Title: ReauthRequiredTitle,
		Detail: "confirm it's you: enter a code from your authenticator app, or your password if you do not use two-factor. " +
			"In the CLI, run meshploy auth confirm; update the CLI if it does not have it"}
}

// requireConfirmedPersonFor is requirePersonFor, then requireReauth: what
// hands lasting power is a person's, and one who confirmed it is them. what
// finishes the refusal; did is what they did, for requireReauth.
func (h *Handler) requireConfirmedPersonFor(ctx context.Context, gives bool, what, did string) error {
	if err := h.requirePersonFor(ctx, gives, what); err != nil || !gives {
		return err
	}
	return h.requireReauth(ctx, did)
}

type confirmedKey struct{}

// confirmedAction is what an agent was let through, for tellConfirmed to tell
// once it is done.
type confirmedAction struct {
	orgID, agentID uuid.UUID
	what           string
}

// tellConfirmed tells the organization what an agent did that asks to
// confirm, once the request has succeeded: one that fails tells no one.
func (h *Handler) tellConfirmed(ctx huma.Context, next func(huma.Context)) {
	done := &confirmedAction{}
	next(huma.WithValue(ctx, confirmedKey{}, done))
	if done.what != "" && ctx.Status() < http.StatusBadRequest {
		h.svc.Agents.TellConfirmed(ctx.Context(), done.orgID, done.agentID, done.what)
	}
}

// requireReauthInProduction asks to confirm only what is in production (a
// project of level 0): a level below is made to be thrown away, as a CI does
// with a review environment.
func (h *Handler) requireReauthInProduction(ctx context.Context, projectID uuid.UUID, what string) error {
	if p, err := h.svc.Projects.Get(ctx, projectID); err == nil && p.EnvLevel > 0 {
		return nil
	}
	return h.requireReauth(ctx, what)
}

// agentDeletesProjects says whether an agent's own key is acting where the
// operator lets one delete projects (AGENT_DELETES_PROJECTS), with no one
// there to confirm. An application connected as an agent does not count: what
// it is asked may come from a prompt.
func (h *Handler) agentDeletesProjects(ctx context.Context) bool {
	return h.cfg.AgentDeletesProjects && middleware.CredentialFromContext(ctx) == middleware.CredentialAgent
}

type ReauthInput struct {
	Body struct {
		Password string `json:"password,omitempty" doc:"Your password, without two-factor"`
		Code     string `json:"code,omitempty" doc:"A code from your authenticator app, with two-factor on"`
	}
}

func (h *Handler) registerReauthRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:   "reauth",
		Method:        http.MethodPost,
		Path:          "/api/v1/me/reauth",
		Summary:       "Confirm it's you, for the actions that ask again",
		Tags:          []string{"Auth"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *ReauthInput) (*struct{}, error) {
		userID, err := requireUser(ctx)
		if err != nil {
			return nil, err
		}
		if agent, err := h.isAgent(ctx, userID); err != nil {
			return nil, err
		} else if agent {
			return nil, huma.Error403Forbidden("an agent cannot confirm it's you: only a person can")
		}
		if err := h.svc.Auth.Reauth(ctx, userID, middleware.SessionFromContext(ctx), middleware.CLITokenFromContext(ctx), in.Body.Password, in.Body.Code); err != nil {
			return nil, tooManyOr(err, huma.Error422UnprocessableEntity)
		}
		return nil, nil
	})
}
