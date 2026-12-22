package handler

import (
	"context"
	"errors"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
)

// --- DTOs ---

type AgentTokenDTO struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	CreatedBy   string     `json:"created_by" doc:"The person who made it"`
}

type AgentDTO struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Role       db.MemberRole   `json:"role"`
	MayConfirm bool            `json:"may_confirm" doc:"Whether it may do the actions that ask a person to confirm it's them"`
	CreatedAt  time.Time       `json:"created_at"`
	Tokens     []AgentTokenDTO `json:"tokens"`
}

func tokenDTO(t db.AgentToken) AgentTokenDTO {
	return AgentTokenDTO{
		ID:          t.ID.String(),
		Name:        t.Name,
		TokenPrefix: t.TokenPrefix,
		LastUsedAt:  t.LastUsedAt,
		ExpiresAt:   t.ExpiresAt,
		RevokedAt:   t.RevokedAt,
		CreatedAt:   t.CreatedAt,
		CreatedBy:   t.CreatedBy.String(),
	}
}

func agentDTO(a service.AgentView) AgentDTO {
	toks := make([]AgentTokenDTO, len(a.Tokens))
	for i, t := range a.Tokens {
		toks[i] = tokenDTO(t)
	}
	return AgentDTO{
		ID:         a.ID.String(),
		Name:       a.Name,
		Role:       a.Role,
		MayConfirm: a.MayConfirm,
		CreatedAt:  a.CreatedAt,
		Tokens:     toks,
	}
}

// --- Inputs / Outputs ---

type ListAgentsInput struct {
	OrgID string `path:"orgId"`
}

type ListAgentsOutput struct {
	Body []AgentDTO
}

type CreateAgentInput struct {
	OrgID string `path:"orgId"`
	Body  struct {
		Name      string        `json:"name"      minLength:"1" maxLength:"100"`
		Role      db.MemberRole `json:"role"      enum:"admin,member"`
		TokenName string        `json:"token_name,omitempty"`
		ExpiresAt *time.Time    `json:"expires_at,omitempty"`
	}
}

// CreateAgentOutput returns the created agent and the plaintext token, which is
// shown exactly once and never retrievable again.
type CreateAgentOutput struct {
	Body struct {
		Agent AgentDTO `json:"agent"`
		Token string   `json:"token"`
	}
}

type AgentTokenPathInput struct {
	OrgID   string `path:"orgId"`
	AgentID string `path:"agentId"`
	Body    struct {
		Name      string     `json:"name,omitempty"`
		ExpiresAt *time.Time `json:"expires_at,omitempty"`
	}
}

type AddTokenOutput struct {
	Body struct {
		Token    string        `json:"token"`
		Metadata AgentTokenDTO `json:"metadata"`
	}
}

type RevokeTokenInput struct {
	OrgID   string `path:"orgId"`
	AgentID string `path:"agentId"`
	TokenID string `path:"tokenId"`
}

type UpdateAgentInput struct {
	OrgID   string `path:"orgId"`
	AgentID string `path:"agentId"`
	Body    struct {
		MayConfirm bool `json:"may_confirm" doc:"Let it do the actions that ask a person to confirm it's them"`
	}
}

type DeleteAgentInput struct {
	OrgID   string `path:"orgId"`
	AgentID string `path:"agentId"`
}

// --- Route registration ---

func (h *Handler) registerAgentRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-agents",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/agents",
		Summary:     "List agent principals in an org",
		Tags:        []string{"Agents"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListAgents)

	huma.Register(api, huma.Operation{
		OperationID:   "create-agent",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/agents",
		Summary:       "Create an agent principal and mint its first token",
		Tags:          []string{"Agents"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 201,
	}, h.CreateAgent)

	huma.Register(api, huma.Operation{
		OperationID:   "create-agent-token",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/agents/{agentId}/tokens",
		Summary:       "Mint an additional token for an agent (rotation)",
		Tags:          []string{"Agents"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 201,
	}, h.CreateAgentToken)

	huma.Register(api, huma.Operation{
		OperationID: "revoke-agent-token",
		Method:      "DELETE",
		Path:        "/api/v1/orgs/{orgId}/agents/{agentId}/tokens/{tokenId}",
		Summary:     "Revoke an agent token",
		Tags:        []string{"Agents"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.RevokeAgentToken)

	huma.Register(api, huma.Operation{
		OperationID:   "update-agent",
		Method:        "PATCH",
		Path:          "/api/v1/orgs/{orgId}/agents/{agentId}",
		Summary:       "Allow or forbid an agent the actions that ask a person to confirm it's them",
		Tags:          []string{"Agents"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 204,
	}, h.UpdateAgent)

	huma.Register(api, huma.Operation{
		OperationID: "delete-agent",
		Method:      "DELETE",
		Path:        "/api/v1/orgs/{orgId}/agents/{agentId}",
		Summary:     "Delete an agent principal and all its tokens/grants",
		Tags:        []string{"Agents"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.DeleteAgent)
}

// --- Handlers ---

func (h *Handler) ListAgents(ctx context.Context, input *ListAgentsInput) (*ListAgentsOutput, error) {
	_, orgID, _, err := h.checkOrgAdminAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	agents, err := h.svc.Agents.ListAgents(ctx, orgID)
	if err != nil {
		return nil, err
	}
	dtos := make([]AgentDTO, len(agents))
	for i, a := range agents {
		dtos[i] = agentDTO(a)
	}
	return &ListAgentsOutput{Body: dtos}, nil
}

// UpdateAgent allows or forbids an agent what asks a person to confirm. Allowing
// it asks to confirm too: it hands those actions to whoever holds the agent's keys.
func (h *Handler) UpdateAgent(ctx context.Context, input *UpdateAgentInput) (*struct{}, error) {
	_, orgID, agentID, err := h.checkOrgAdminAccess(ctx, input.OrgID, input.AgentID)
	if err != nil {
		return nil, err
	}
	if err := h.requireConfirmedPersonFor(ctx, input.Body.MayConfirm, "allow an agent what asks to confirm", "allowed an agent what asks to confirm"); err != nil {
		return nil, err
	}
	return nil, mapAgentErr(h.svc.Agents.SetMayConfirm(ctx, orgID, agentID, input.Body.MayConfirm))
}

func (h *Handler) CreateAgent(ctx context.Context, input *CreateAgentInput) (*CreateAgentOutput, error) {
	callerID, orgID, _, err := h.checkOrgAdminAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	if err := h.requireConfirmedPersonFor(ctx, input.Body.Role == db.RoleAdmin, "make an agent admin", "created an admin agent"); err != nil {
		return nil, err
	}
	agent, token, err := h.svc.Agents.CreateAgent(
		ctx, orgID, input.Body.Name, input.Body.Role, input.Body.TokenName, input.Body.ExpiresAt, callerID,
	)
	if err != nil {
		return nil, mapAgentErr(err)
	}
	out := &CreateAgentOutput{}
	out.Body.Agent = agentDTO(*agent)
	out.Body.Token = token
	return out, nil
}

// requireConfirmedForKey asks a person to confirm before a credential of the
// agent is handed out, a key or an OAuth connection, when it gives power: an
// admin agent's opens the whole organization, and that of one that may confirm
// does what asks a person to.
func (h *Handler) requireConfirmedForKey(ctx context.Context, orgID, agentID uuid.UUID) error {
	role, err := h.svc.Orgs.MemberRole(ctx, orgID, agentID)
	if err != nil {
		return notFound(err)
	}
	gives := role == db.RoleAdmin || h.svc.Agents.MayConfirm(ctx, agentID)
	return h.requireConfirmedPersonFor(ctx, gives, "give a key to an admin agent, or one allowed what asks to confirm", "gave a key to an agent that is admin or may do what asks to confirm")
}

func (h *Handler) CreateAgentToken(ctx context.Context, input *AgentTokenPathInput) (*AddTokenOutput, error) {
	callerID, orgID, agentID, err := h.checkOrgAdminAccess(ctx, input.OrgID, input.AgentID)
	if err != nil {
		return nil, err
	}
	if err := h.requireConfirmedForKey(ctx, orgID, agentID); err != nil {
		return nil, err
	}
	token, meta, err := h.svc.Agents.AddToken(ctx, orgID, agentID, input.Body.Name, input.Body.ExpiresAt, callerID)
	if err != nil {
		return nil, mapAgentErr(err)
	}
	out := &AddTokenOutput{}
	out.Body.Token = token
	out.Body.Metadata = tokenDTO(*meta)
	return out, nil
}

func (h *Handler) RevokeAgentToken(ctx context.Context, input *RevokeTokenInput) (*struct{}, error) {
	_, orgID, agentID, err := h.checkOrgAdminAccess(ctx, input.OrgID, input.AgentID)
	if err != nil {
		return nil, err
	}
	tokenID, err := parseUUID(input.TokenID)
	if err != nil {
		return nil, err
	}
	return nil, mapAgentErr(h.svc.Agents.RevokeToken(ctx, orgID, agentID, tokenID))
}

func (h *Handler) DeleteAgent(ctx context.Context, input *DeleteAgentInput) (*struct{}, error) {
	_, orgID, agentID, err := h.checkOrgAdminAccess(ctx, input.OrgID, input.AgentID)
	if err != nil {
		return nil, err
	}
	return nil, mapAgentErr(h.svc.Agents.DeleteAgent(ctx, orgID, agentID))
}

// mapAgentErr translates service errors to HTTP problem responses.
func mapAgentErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, service.ErrAgentOwnerRole):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, service.ErrNameTaken):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, service.ErrAgentNotFound), errors.Is(err, service.ErrTokenNotFound):
		return huma.Error404NotFound(err.Error())
	default:
		return err
	}
}
