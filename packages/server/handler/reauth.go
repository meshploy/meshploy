package handler

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/meshploy/packages/server/middleware"
)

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
