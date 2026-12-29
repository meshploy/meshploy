package handler

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"github.com/meshploy/packages/server/middleware"
	svc "github.com/meshploy/packages/server/service"
	"gorm.io/gorm"
)

// --- Input / Output types ---

type ListOrgsOutput struct {
	Body []db.Organization
}

type OrgPathInput struct {
	OrgID string `path:"orgId"`
}

type GetOrgOutput struct {
	Body *db.Organization
}

type CreateOrgInput struct {
	Body struct {
		Name string `json:"name" minLength:"1" maxLength:"100"`
		Slug string `json:"slug" minLength:"1" maxLength:"50" pattern:"^[a-z0-9-]+$"`
	}
}

type CreateOrgOutput struct {
	Body *db.Organization
}

type UpdateOrgInput struct {
	OrgID string `path:"orgId"`
	Body  struct {
		Name string `json:"name" minLength:"1" maxLength:"100"`
	}
}

type SetNetworkIsolationInput struct {
	OrgID string `path:"orgId"`
	Body  struct {
		Enabled bool `json:"enabled"`
	}
}

type UpdateOrgOutput struct {
	Body *db.Organization
}

type MemberDTO struct {
	ID        string        `json:"id"`
	UserID    string        `json:"user_id"`
	Role      db.MemberRole `json:"role"`
	UserName  string        `json:"user_name"`
	UserEmail string        `json:"user_email"`
	// TOTPEnabled is told to owners and admins alone, and not of someone who
	// belongs to another organization too.
	TOTPEnabled *bool `json:"totp_enabled,omitempty" doc:"Whether two-factor sign-in is on. Given to owners and admins only, and absent for someone who also belongs to another organization"`
}

type ResetMemberTOTPInput struct {
	OrgID  string `path:"orgId"`
	UserID string `path:"userId"`
	Body   struct {
		Password string `json:"password" minLength:"1" maxLength:"128" doc:"The caller's own password"`
		Code     string `json:"code" minLength:"6" maxLength:"6" doc:"The caller's own current TOTP code; a recovery code is refused"`
	}
}

type ListMembersOutput struct {
	Body []MemberDTO
}

type AddMemberInput struct {
	OrgID string `path:"orgId"`
	Body  struct {
		Email string        `json:"email" format:"email"`
		Role  db.MemberRole `json:"role" enum:"admin,member"`
	}
}

type AddMemberOutput struct {
	Body *MemberDTO
}

type UpdateMemberInput struct {
	OrgID  string `path:"orgId"`
	UserID string `path:"userId"`
	Body   struct {
		Role db.MemberRole `json:"role" enum:"admin,member"`
	}
}

type RemoveMemberInput struct {
	OrgID  string             `path:"orgId"`
	UserID string             `path:"userId"`
	Body   *svc.MemberLeaving `required:"false"`
}

type CreateInvitationInput struct {
	OrgID string `path:"orgId"`
	Body  struct {
		Email string        `json:"email" format:"email"`
		Role  db.MemberRole `json:"role" enum:"admin,member"`
	}
}

type InvitationDTO struct {
	ID        string        `json:"id"`
	OrgID     string        `json:"org_id"`
	Email     string        `json:"email"`
	Role      db.MemberRole `json:"role"`
	ExpiresAt string        `json:"expires_at"`
	Token     string        `json:"token,omitempty" doc:"The invitation link's token. Absent for an invitation that was emailed, whose link only its recipient gets, and for an agent or an application"`
	Emailed   bool          `json:"emailed" doc:"Whether the link was emailed to the invited address"`
}

type SendInvitationInput struct {
	OrgID        string `path:"orgId"`
	InvitationID string `path:"invitationId"`
}

type CreateInvitationOutput struct {
	Body *InvitationDTO
}

type ListInvitationsOutput struct {
	Body []InvitationDTO
}

type InvitationTokenInput struct {
	Token string `path:"token"`
}

type InvitationInfoOutput struct {
	Body struct {
		Email   string `json:"email"`
		OrgName string `json:"org_name"`
		Role    string `json:"role"`
		// AccountExists says the address already has an account, which signs
		// in and joins rather than creating another.
		AccountExists bool `json:"account_exists"`
	}
}

type AcceptInvitationInput struct {
	Token string `path:"token"`
	Body  struct {
		Username string `json:"username" minLength:"3" maxLength:"50"`
		Password string `json:"password" minLength:"8"`
	}
}

type AcceptInvitationOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

// --- Route registration ---

func (h *Handler) registerOrgRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-orgs",
		Method:      "GET",
		Path:        "/api/v1/orgs",
		Summary:     "List organizations for the authenticated user",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListOrgs)

	huma.Register(api, huma.Operation{
		OperationID: "create-org",
		Method:      "POST",
		Path:        "/api/v1/orgs",
		Summary:     "Create an organization",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.CreateOrg)

	huma.Register(api, huma.Operation{
		OperationID: "get-org",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}",
		Summary:     "Get an organization",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetOrg)

	huma.Register(api, huma.Operation{
		OperationID: "update-org",
		Method:      "PATCH",
		Path:        "/api/v1/orgs/{orgId}",
		Summary:     "Update an organization",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.UpdateOrg)

	huma.Register(api, huma.Operation{
		OperationID: "set-network-isolation",
		Method:      "PUT",
		Path:        "/api/v1/orgs/{orgId}/network-isolation",
		Summary:     "Switch network isolation between the organization's projects (owner or admin)",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.SetNetworkIsolation)

	huma.Register(api, huma.Operation{
		OperationID: "get-org-sandbox",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/sandbox",
		Summary:     "The organization's sandboxed projects and levels, and the nodes that can run them",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetOrgSandbox)

	huma.Register(api, huma.Operation{
		OperationID: "set-org-sandbox",
		Method:      "PUT",
		Path:        "/api/v1/orgs/{orgId}/sandbox",
		Summary:     "Set whether the organization's new projects start sandboxed (owner or admin)",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.SetOrgSandbox)

	huma.Register(api, huma.Operation{
		OperationID: "delete-org",
		Method:      "DELETE",
		Path:        "/api/v1/orgs/{orgId}",
		Summary:     "Delete an organization (owner only)",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.DeleteOrg)

	huma.Register(api, huma.Operation{
		OperationID: "list-org-members",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/members",
		Summary:     "List organization members",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListMembers)

	huma.Register(api, huma.Operation{
		OperationID: "add-org-member",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/members",
		Summary:     "Add a member to an organization",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.AddMember)

	huma.Register(api, huma.Operation{
		OperationID: "update-org-member",
		Method:      "PATCH",
		Path:        "/api/v1/orgs/{orgId}/members/{userId}",
		Summary:     "Update a member's role",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.UpdateMember)

	huma.Register(api, huma.Operation{
		OperationID: "remove-org-member",
		Method:      "DELETE",
		Path:        "/api/v1/orgs/{orgId}/members/{userId}",
		Summary:     "Remove a member from an organization",
		Description: "Removes someone, or leaves when it is the caller. Another admin: the owner only; never the owner, nor an agent, which is deleted instead. " +
			"remove_nodes names by id their machines that leave the mesh with them, and revoke_agent_tokens the agent tokens they created that are revoked: 422 for one not theirs, and nothing is done. " +
			"Their phones always leave; the rest of their machines become the organisation's. Their OAuth connections here are revoked and, with no organisation left, so are their console sessions and CLI tokens. " +
			"The answer lists what goes with them: a machine is off the mesh within a minute, or once Headscale answers. Asks the caller to confirm it is them.",
		Tags:     []string{"Organizations"},
		Security: []map[string][]string{{"bearer": {}}},
	}, h.RemoveMember)

	huma.Register(api, huma.Operation{
		OperationID:   "reset-member-totp",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/members/{userId}/reset-totp",
		Summary:       "Turn off the 2FA of a member who lost it (the owner for anyone else, an admin for a plain member; asks for the caller's password and TOTP code)",
		Tags:          []string{"Organizations"},
		DefaultStatus: 204,
		Security:      []map[string][]string{{"bearer": {}}},
	}, h.ResetMemberTOTP)

	huma.Register(api, huma.Operation{
		OperationID:   "send-invitation",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/invitations/{invitationId}/send",
		Summary:       "Email a pending invitation to the invited address again",
		Tags:          []string{"Organizations"},
		DefaultStatus: 204,
		Security:      []map[string][]string{{"bearer": {}}},
	}, h.SendInvitation)

	huma.Register(api, huma.Operation{
		OperationID: "create-invitation",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/invitations",
		Summary:     "Create an invite link for a new member",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.CreateInvitation)

	huma.Register(api, huma.Operation{
		OperationID: "list-invitations",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/invitations",
		Summary:     "List pending invitations",
		Tags:        []string{"Organizations"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListInvitations)

	huma.Register(api, huma.Operation{
		OperationID: "get-invitation",
		Method:      "GET",
		Path:        "/api/v1/invitations/{token}",
		Summary:     "Get invitation info by token (public)",
		Tags:        []string{"Organizations"},
	}, h.GetInvitation)

	huma.Register(api, huma.Operation{
		OperationID: "accept-invitation",
		Method:      "POST",
		Path:        "/api/v1/invitations/{token}/accept",
		Summary:     "Accept an invitation and create an account (public)",
		Tags:        []string{"Organizations"},
	}, h.AcceptInvitation)

	huma.Register(api, huma.Operation{
		OperationID:   "join-invitation",
		Method:        "POST",
		Path:          "/api/v1/invitations/{token}/join",
		Summary:       "Accept an invitation with the account you are signed in as (its address must be the invited one)",
		Tags:          []string{"Organizations"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 204,
	}, h.JoinInvitation)
}

func (h *Handler) JoinInvitation(ctx context.Context, input *InvitationTokenInput) (*struct{}, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	switch err := h.svc.Orgs.JoinInvitation(ctx, input.Token, userID); {
	case errors.Is(err, svc.ErrInvitationNotYours), errors.Is(err, svc.ErrLimitReached):
		return nil, huma.Error403Forbidden(err.Error())
	case err != nil:
		return nil, huma.Error404NotFound("invitation not found or expired")
	}
	return nil, nil
}

// --- Helpers ---

func requireUser(ctx context.Context) (uuid.UUID, error) {
	id, ok := middleware.UserFromContext(ctx)
	if !ok {
		return uuid.Nil, huma.Error401Unauthorized("authentication required")
	}
	return id, nil
}

func parseUUID(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, huma.Error400BadRequest("invalid id: " + s)
	}
	return id, nil
}

func notFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return huma.Error404NotFound("resource not found")
	}
	return err
}

// --- Handlers ---

func (h *Handler) ListOrgs(ctx context.Context, _ *struct{}) (*ListOrgsOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	orgs, err := h.svc.Orgs.ListForUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &ListOrgsOutput{Body: orgs}, nil
}

func (h *Handler) CreateOrg(ctx context.Context, input *CreateOrgInput) (*CreateOrgOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	org, err := h.svc.Orgs.Create(ctx, userID, svc.CreateOrgInput{
		Name: input.Body.Name,
		Slug: input.Body.Slug,
	})
	if errors.Is(err, svc.ErrSingleOrganization) {
		return nil, huma.Error409Conflict(err.Error())
	}
	if err != nil {
		return nil, huma.Error409Conflict("slug already taken")
	}
	return &CreateOrgOutput{Body: org}, nil
}

func (h *Handler) GetOrg(ctx context.Context, input *OrgPathInput) (*GetOrgOutput, error) {
	_, orgID, _, err := h.checkOrgMemberAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	org, err := h.svc.Orgs.Get(ctx, orgID)
	if err != nil {
		return nil, notFound(err)
	}
	return &GetOrgOutput{Body: org}, nil
}

func (h *Handler) UpdateOrg(ctx context.Context, input *UpdateOrgInput) (*UpdateOrgOutput, error) {
	_, orgID, _, err := h.checkOrgAdminAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	org, err := h.svc.Orgs.Update(ctx, orgID, svc.UpdateOrgInput{Name: input.Body.Name})
	if err != nil {
		return nil, notFound(err)
	}
	return &UpdateOrgOutput{Body: org}, nil
}

func (h *Handler) SetNetworkIsolation(ctx context.Context, input *SetNetworkIsolationInput) (*UpdateOrgOutput, error) {
	_, orgID, _, err := h.checkOrgAdminAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	if err := h.svc.Isolation.Set(ctx, orgID, input.Body.Enabled); err != nil {
		return nil, huma.Error500InternalServerError("network isolation: " + err.Error())
	}
	org, err := h.svc.Orgs.Get(ctx, orgID)
	if err != nil {
		return nil, notFound(err)
	}
	return &UpdateOrgOutput{Body: org}, nil
}

func (h *Handler) DeleteOrg(ctx context.Context, input *OrgPathInput) (*struct{}, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	orgID, err := parseUUID(input.OrgID)
	if err != nil {
		return nil, err
	}
	role, err := h.svc.Orgs.MemberRole(ctx, orgID, userID)
	if err != nil {
		return nil, notFound(err)
	}
	if role != db.RoleOwner {
		return nil, huma.Error403Forbidden("only the owner can delete an organization")
	}
	if err := h.allow(ctx, deleteWorkspace, uuid.Nil); err != nil {
		return nil, err
	}
	return nil, h.svc.Orgs.Delete(ctx, orgID)
}

func toMemberDTO(m db.OrganizationMember) MemberDTO {
	return MemberDTO{
		ID:        m.ID.String(),
		UserID:    m.UserID.String(),
		Role:      m.Role,
		UserName:  m.User.Username,
		UserEmail: m.User.Email,
	}
}

func (h *Handler) ListMembers(ctx context.Context, input *OrgPathInput) (*ListMembersOutput, error) {
	callerID, orgID, _, err := h.checkOrgMemberAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	admin := h.enforceAdminRole(ctx, orgID, callerID) == nil
	var elsewhere []uuid.UUID
	if admin {
		if elsewhere, err = h.svc.Orgs.MembersElsewhere(ctx, orgID); err != nil {
			return nil, err
		}
	}
	members, err := h.svc.Orgs.ListMembers(ctx, orgID)
	if err != nil {
		return nil, err
	}
	dtos := make([]MemberDTO, len(members))
	for i, m := range members {
		dtos[i] = toMemberDTO(m)
		if admin && !slices.Contains(elsewhere, m.UserID) {
			dtos[i].TOTPEnabled = &m.User.TOTPEnabled
		}
	}
	return &ListMembersOutput{Body: dtos}, nil
}

// accessAs is the rule for bringing someone in with a role.
func accessAs(role db.MemberRole) GridRule {
	if role == db.RoleAdmin {
		return givePower
	}
	return giveAccess
}

func (h *Handler) AddMember(ctx context.Context, input *AddMemberInput) (*AddMemberOutput, error) {
	_, orgID, _, err := h.checkOrgAdminAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	if err := h.allow(ctx, accessAs(input.Body.Role), uuid.Nil); err != nil {
		return nil, err
	}
	member, err := h.svc.Orgs.AddMember(ctx, orgID, svc.AddMemberInput{
		Email: input.Body.Email,
		Role:  input.Body.Role,
	})
	if errors.Is(err, svc.ErrLimitReached) {
		return nil, huma.Error403Forbidden(err.Error())
	}
	if errors.Is(err, svc.ErrAlreadyMember) {
		return nil, huma.Error409Conflict(err.Error())
	}
	if err != nil {
		return nil, notFound(err)
	}
	dto := toMemberDTO(*member)
	return &AddMemberOutput{Body: &dto}, nil
}

func (h *Handler) UpdateMember(ctx context.Context, input *UpdateMemberInput) (*struct{}, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	orgID, err := parseUUID(input.OrgID)
	if err != nil {
		return nil, err
	}
	targetID, err := parseUUID(input.UserID)
	if err != nil {
		return nil, err
	}
	// Prevent demoting the owner
	targetRole, err := h.svc.Orgs.MemberRole(ctx, orgID, targetID)
	if err != nil {
		return nil, notFound(err)
	}
	if targetRole == db.RoleOwner {
		return nil, huma.Error403Forbidden("cannot change the owner's role")
	}
	// Only admins/owners can update roles
	callerRole, err := h.svc.Orgs.MemberRole(ctx, orgID, userID)
	if err != nil {
		return nil, huma.Error403Forbidden("not a member of this organization")
	}
	if callerRole == db.RoleMember {
		return nil, huma.Error403Forbidden("insufficient permissions")
	}
	if callerRole == db.RoleAdmin && targetRole == db.RoleAdmin && targetID != userID {
		return nil, huma.Error403Forbidden("only the owner can change another admin's role")
	}
	if input.Body.Role == db.RoleAdmin && targetRole != db.RoleAdmin {
		if err := h.allow(ctx, givePower, uuid.Nil); err != nil {
			return nil, err
		}
	}
	err = h.svc.Orgs.UpdateMemberRole(ctx, orgID, targetID, input.Body.Role)
	if errors.Is(err, svc.ErrOwnerMembership) {
		return nil, huma.Error403Forbidden("cannot change the owner's role")
	}
	return nil, err
}

func toInvitationDTO(inv db.OrgInvitation) InvitationDTO {
	dto := InvitationDTO{
		ID:        inv.ID.String(),
		OrgID:     inv.OrgID.String(),
		Email:     inv.Email,
		Role:      inv.Role,
		ExpiresAt: inv.ExpiresAt.Format("2006-01-02T15:04:05Z07:00"),
		Emailed:   inv.EmailedAt != nil,
	}
	if !dto.Emailed {
		dto.Token = inv.Token
	}
	return dto
}

func (h *Handler) CreateInvitation(ctx context.Context, input *CreateInvitationInput) (*CreateInvitationOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	orgID, err := parseUUID(input.OrgID)
	if err != nil {
		return nil, err
	}
	role, err := h.svc.Orgs.MemberRole(ctx, orgID, userID)
	if err != nil {
		return nil, huma.Error403Forbidden("not a member of this organization")
	}
	if role == db.RoleMember {
		return nil, huma.Error403Forbidden("insufficient permissions")
	}
	if err := h.allow(ctx, accessAs(input.Body.Role), uuid.Nil); err != nil {
		return nil, err
	}
	inv, err := h.svc.Orgs.CreateInvitation(ctx, orgID, userID, input.Body.Email, input.Body.Role)
	if errors.Is(err, svc.ErrLimitReached) {
		return nil, huma.Error403Forbidden(err.Error())
	}
	if err != nil {
		return nil, invitationError(err)
	}
	dto := toInvitationDTO(*inv)
	return &CreateInvitationOutput{Body: &dto}, nil
}

func (h *Handler) SendInvitation(ctx context.Context, input *SendInvitationInput) (*struct{}, error) {
	_, orgID, _, err := h.checkOrgAdminAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	if err := h.allow(ctx, giveAccess, uuid.Nil); err != nil {
		return nil, err
	}
	id, err := parseUUID(input.InvitationID)
	if err != nil {
		return nil, err
	}
	return nil, invitationError(h.svc.Orgs.SendInvitation(ctx, orgID, id))
}

// invitationError gives what stopped an invitation's email its status.
func invitationError(err error) error {
	switch {
	case errors.Is(err, svc.ErrInvitationNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, svc.ErrInvitationJustSent):
		return huma.Error429TooManyRequests(err.Error())
	case errors.Is(err, svc.ErrInvitationAddress):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, svc.ErrInvitationNotSent), errors.Is(err, svc.ErrNoEmailConfig):
		return huma.Error409Conflict(err.Error())
	}
	return err
}

func (h *Handler) ListInvitations(ctx context.Context, input *OrgPathInput) (*ListInvitationsOutput, error) {
	_, orgID, _, err := h.checkOrgAdminAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	invs, err := h.svc.Orgs.ListInvitations(ctx, orgID)
	if err != nil {
		return nil, err
	}
	// Whoever holds the link takes the account: it is for who may invite.
	mayInvite := h.allow(ctx, giveAccess, uuid.Nil) == nil
	dtos := make([]InvitationDTO, len(invs))
	for i, inv := range invs {
		dtos[i] = toInvitationDTO(inv)
		if !mayInvite {
			dtos[i].Token = ""
		}
	}
	return &ListInvitationsOutput{Body: dtos}, nil
}

func (h *Handler) GetInvitation(ctx context.Context, input *InvitationTokenInput) (*InvitationInfoOutput, error) {
	inv, err := h.svc.Orgs.GetInvitationByToken(ctx, input.Token)
	if err != nil {
		return nil, huma.Error404NotFound("invitation not found or expired")
	}
	out := &InvitationInfoOutput{}
	out.Body.Email = inv.Email
	out.Body.OrgName = inv.OrgName
	out.Body.Role = string(inv.Role)
	out.Body.AccountExists = h.svc.Orgs.InvitationAccountExists(ctx, inv.Email)
	return out, nil
}

func (h *Handler) AcceptInvitation(ctx context.Context, input *AcceptInvitationInput) (*AcceptInvitationOutput, error) {
	_, err := h.svc.Orgs.AcceptInvitation(ctx, input.Token, input.Body.Username, input.Body.Password)
	if errors.Is(err, svc.ErrInvitationAccountExists) {
		return nil, huma.Error409Conflict(err.Error())
	}
	if errors.Is(err, svc.ErrLimitReached) {
		return nil, huma.Error403Forbidden(err.Error())
	}
	if err != nil {
		return nil, huma.Error400BadRequest("could not accept invitation")
	}
	out := &AcceptInvitationOutput{}
	out.Body.Message = "account created successfully"
	return out, nil
}

func (h *Handler) ResetMemberTOTP(ctx context.Context, input *ResetMemberTOTPInput) (*struct{}, error) {
	callerID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	orgID, err := parseUUID(input.OrgID)
	if err != nil {
		return nil, err
	}
	targetID, err := parseUUID(input.UserID)
	if err != nil {
		return nil, err
	}
	err = h.svc.Auth.ResetMemberTOTP(ctx, orgID, callerID, targetID, input.Body.Password, input.Body.Code)
	switch {
	case err == nil:
		return nil, nil
	case errors.Is(err, svc.ErrResetNotAllowed), errors.Is(err, svc.ErrResetNeedsOwn):
		return nil, huma.Error403Forbidden(err.Error())
	case errors.Is(err, gorm.ErrRecordNotFound):
		return nil, notFound(err)
	case errors.Is(err, svc.ErrTwoFactorOff), errors.Is(err, svc.ErrResetElsewhere):
		return nil, huma.Error409Conflict(err.Error())
	}
	return nil, tooManyOr(err, huma.Error422UnprocessableEntity)
}

// RemoveMemberOutput is what went with the person, each once: a client tells
// by it a server that takes nothing but the person, which answers nothing.
type RemoveMemberOutput struct {
	Body struct {
		Nodes       []uuid.UUID `json:"removed_nodes"`
		AgentTokens []uuid.UUID `json:"revoked_agent_tokens"`
	}
}

func (h *Handler) RemoveMember(ctx context.Context, input *RemoveMemberInput) (*RemoveMemberOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	orgID, err := parseUUID(input.OrgID)
	if err != nil {
		return nil, err
	}
	targetID, err := parseUUID(input.UserID)
	if err != nil {
		return nil, err
	}
	targetRole, err := h.svc.Orgs.MemberRole(ctx, orgID, targetID)
	if err != nil {
		return nil, notFound(err)
	}
	if targetRole == db.RoleOwner {
		return nil, huma.Error403Forbidden("cannot remove the owner")
	}
	callerRole, err := h.svc.Orgs.MemberRole(ctx, orgID, userID)
	if err != nil {
		return nil, huma.Error403Forbidden("not a member of this organization")
	}
	if callerRole == db.RoleMember && targetID != userID {
		return nil, huma.Error403Forbidden("insufficient permissions")
	}
	if callerRole == db.RoleAdmin && targetRole == db.RoleAdmin && targetID != userID {
		return nil, huma.Error403Forbidden("only the owner can remove another admin")
	}
	if err := h.allow(ctx, removeMember, uuid.Nil); err != nil {
		return nil, err
	}
	take := cmp.Or(input.Body, &svc.MemberLeaving{}).Once()
	err = h.svc.Orgs.RemoveMember(ctx, orgID, targetID, take)
	if errors.Is(err, svc.ErrOwnerMembership) {
		return nil, huma.Error403Forbidden("cannot remove the owner")
	}
	if errors.Is(err, svc.ErrNotTheirs) || errors.Is(err, svc.ErrAgentMembership) {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	if err != nil {
		return nil, err
	}
	out := &RemoveMemberOutput{}
	out.Body.Nodes, out.Body.AgentTokens = take.Nodes, take.AgentTokens
	return out, nil
}

type OrgSandboxOutput struct {
	Body svc.SandboxOverview
}

type SetOrgSandboxInput struct {
	OrgID string `path:"orgId"`
	Body  struct {
		NewProjects bool `json:"new_projects" doc:"Start new projects sandboxed; existing projects keep their own"`
	}
}

// SetOrgSandbox sets whether new projects start sandboxed, and answers with
// the organization's sandboxing as the console shows it.
func (h *Handler) SetOrgSandbox(ctx context.Context, input *SetOrgSandboxInput) (*OrgSandboxOutput, error) {
	_, orgID, _, err := h.checkOrgAdminAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	if err := h.svc.Sandbox.SetNewProjects(ctx, orgID, input.Body.NewProjects); err != nil {
		if errors.Is(err, appk8s.ErrNoSandboxNode) {
			return nil, huma.Error409Conflict(err.Error())
		}
		return nil, huma.Error500InternalServerError("sandbox: " + err.Error())
	}
	overview, err := h.svc.Sandbox.Overview(ctx, orgID)
	if err != nil {
		return nil, huma.Error500InternalServerError("sandbox: " + err.Error())
	}
	return &OrgSandboxOutput{Body: overview}, nil
}

// GetOrgSandbox lists the sandboxed projects and levels a member can see, and
// the nodes prepared for them.
func (h *Handler) GetOrgSandbox(ctx context.Context, input *OrgPathInput) (*OrgSandboxOutput, error) {
	callerID, orgID, _, err := h.checkOrgMemberAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	overview, err := h.svc.Sandbox.Overview(ctx, orgID)
	if err != nil {
		return nil, huma.Error500InternalServerError("sandbox: " + err.Error())
	}
	visible, isAdmin, err := h.svc.Permissions.VisibleProjectIDs(ctx, orgID, callerID)
	if err != nil {
		return nil, err
	}
	if !isAdmin {
		seen := overview.Projects[:0]
		for _, p := range overview.Projects {
			if visible[p.ProjectID] {
				seen = append(seen, p)
			}
		}
		overview.Projects = seen
	}
	return &OrgSandboxOutput{Body: overview}, nil
}
