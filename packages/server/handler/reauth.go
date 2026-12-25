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

// requireReauth lets an action with impact through only for a person who signed
// in to the console, or confirmed it was them, within service.ReauthWindow,
// through the console session or the CLI token it came with. An agent cannot
// confirm, and an assistant acting as a person, connected through MCP or
// Meshploy Cloud, cannot type their password, so both are refused.
func (h *Handler) requireReauth(ctx context.Context) error {
	principal, _ := middleware.UserFromContext(ctx)
	if agent, err := h.isAgent(ctx, principal); err != nil {
		return err
	} else if agent {
		return huma.Error403Forbidden("an agent cannot do this: it asks a person to confirm it's them")
	}
	sid := middleware.SessionFromContext(ctx)
	if middleware.CredentialFromContext(ctx) == middleware.CredentialOAuth || h.svc.Auth.IsAppSession(ctx, sid) {
		return huma.Error403Forbidden("an assistant acting as you cannot do this: do it in the console")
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
// finishes the refusal.
func (h *Handler) requireConfirmedPersonFor(ctx context.Context, gives bool, what string) error {
	if err := h.requirePersonFor(ctx, gives, what); err != nil || !gives {
		return err
	}
	return h.requireReauth(ctx)
}

// requireReauthInProduction asks to confirm only what is in production (a
// project of level 0): a level below is made to be thrown away, as a CI does
// with a review environment.
func (h *Handler) requireReauthInProduction(ctx context.Context, projectID uuid.UUID) error {
	if p, err := h.svc.Projects.Get(ctx, projectID); err == nil && p.EnvLevel > 0 {
		return nil
	}
	return h.requireReauth(ctx)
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
