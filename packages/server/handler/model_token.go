package handler

import (
	"context"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
)

// Hugging Face tokens for models. A project's token takes the right to change
// the whole project, its levels included, since all of them use it; one for
// every project takes an admin, as a registry does. No answer carries a token.
func (h *Handler) registerModelTokenRoutes(api huma.API) {
	secured := []map[string][]string{{"bearer": {}}}
	const base = "/api/v1/orgs/{orgId}/projects/{projectId}/model-tokens"
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Tags: []string{"Models"}, Security: secured}
	}
	huma.Register(api, op("list-model-tokens", "GET", base, "List the Hugging Face tokens a project's models may use, without the tokens themselves"), h.ListModelTokens)
	add := op("add-model-token", "POST", base, "Save a Hugging Face token for a project, or for every project of the organization")
	add.DefaultStatus = 201
	huma.Register(api, add, h.AddModelToken)
	huma.Register(api, op("replace-model-token", "PUT", base+"/{tokenId}", "Replace a saved token, for every model that uses it"), h.ReplaceModelToken)
	huma.Register(api, op("delete-model-token", "DELETE", base+"/{tokenId}", "Delete a saved token no model uses"), h.DeleteModelToken)
}

// tokenID reads the id of a saved token, nil for none.
func tokenID(s string) (*uuid.UUID, error) {
	if s == "" {
		return nil, nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid token id")
	}
	return &id, nil
}

type modelTokenDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Account      string `json:"account" doc:"The Hugging Face account it belongs to"`
	EveryProject bool   `json:"every_project" doc:"Every project of the organization may use it"`
	CreatedAt    string `json:"created_at"`
}

func savedTokenDTO(t *db.ModelCredential) modelTokenDTO {
	return modelTokenDTO{ID: t.ID.String(), Name: t.Name, Account: t.Account, EveryProject: t.ProjectID == nil, CreatedAt: t.CreatedAt.Format(time.RFC3339)}
}

type ListModelTokensOutput struct {
	Body struct {
		Tokens []modelTokenDTO `json:"tokens"`
	}
}

func (h *Handler) ListModelTokens(ctx context.Context, input *ModelListInput) (*ListModelTokensOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionCreate)
	if err != nil {
		return nil, err
	}
	tokens, err := h.svc.Models.Tokens(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := &ListModelTokensOutput{}
	out.Body.Tokens = make([]modelTokenDTO, len(tokens))
	for i := range tokens {
		out.Body.Tokens[i] = savedTokenDTO(&tokens[i])
	}
	return out, nil
}

type ModelTokenOutput struct {
	Body modelTokenDTO
}

type AddModelTokenInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      struct {
		Name         string `json:"name" minLength:"1" maxLength:"100" doc:"What to call it"`
		Token        string `json:"token" minLength:"1" maxLength:"500" doc:"A Hugging Face token that may read repositories"`
		EveryProject bool   `json:"every_project,omitempty" doc:"Let every project of the organization use it. Takes an admin"`
	}
}

func (h *Handler) AddModelToken(ctx context.Context, input *AddModelTokenInput) (*ModelTokenOutput, error) {
	projectID, err := h.modelTokenProject(ctx, input.OrgID, input.ProjectID, input.Body.EveryProject)
	if err != nil {
		return nil, err
	}
	t, err := h.svc.Models.AddToken(ctx, projectID, input.Body.Name, input.Body.Token, input.Body.EveryProject)
	if err != nil {
		return nil, err
	}
	return &ModelTokenOutput{Body: savedTokenDTO(t)}, nil
}

type ModelTokenIDInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	TokenID   string `path:"tokenId"`
}

type ReplaceModelTokenInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	TokenID   string `path:"tokenId"`
	Body      struct {
		Token string `json:"token" minLength:"1" maxLength:"500"`
	}
}

func (h *Handler) ReplaceModelToken(ctx context.Context, input *ReplaceModelTokenInput) (*ModelTokenOutput, error) {
	projectID, id, err := h.modelToken(ctx, input.OrgID, input.ProjectID, input.TokenID)
	if err != nil {
		return nil, err
	}
	t, err := h.svc.Models.ReplaceToken(ctx, projectID, id, input.Body.Token)
	if err != nil {
		return nil, err
	}
	return &ModelTokenOutput{Body: savedTokenDTO(t)}, nil
}

func (h *Handler) DeleteModelToken(ctx context.Context, input *ModelTokenIDInput) (*ModelMessageOutput, error) {
	projectID, id, err := h.modelToken(ctx, input.OrgID, input.ProjectID, input.TokenID)
	if err != nil {
		return nil, err
	}
	if err := h.svc.Models.DeleteToken(ctx, projectID, id); err != nil {
		return nil, err
	}
	return modelMessage("token deleted"), nil
}

// modelToken checks the right to change a saved token.
func (h *Handler) modelToken(ctx context.Context, org, project, token string) (projectID, id uuid.UUID, err error) {
	if projectID, err = h.modelTokenProject(ctx, org, project, false); err != nil {
		return
	}
	if id, err = parseUUID(token); err != nil {
		return projectID, id, huma.Error400BadRequest("invalid token id")
	}
	t, err := h.svc.Models.Token(ctx, projectID, id)
	if err == nil && t.ProjectID == nil {
		_, err = h.modelTokenProject(ctx, org, project, true)
	}
	return projectID, id, err
}

// modelTokenProject checks the right to keep a token for a project, or for
// every project.
func (h *Handler) modelTokenProject(ctx context.Context, org, project string, everyProject bool) (uuid.UUID, error) {
	userID, orgID, projectID, _, err := h.checkAccess(ctx, org, project, db.ResourceProject, db.ActionUpdate, "")
	if err != nil {
		return projectID, err
	}
	// Asked of a level, the right is the project's: every level uses the token.
	root, err := h.svc.Projects.RootProject(ctx, projectID)
	if err != nil {
		return projectID, err
	}
	if root.ID != projectID {
		if _, _, _, _, err := h.checkAccess(ctx, org, root.ID.String(), db.ResourceProject, db.ActionUpdate, ""); err != nil {
			return projectID, err
		}
	}
	if everyProject {
		if err := h.enforceAdminRole(ctx, orgID, userID); err != nil {
			return projectID, err
		}
	}
	return projectID, nil
}
