package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
)

// projectReader is how a caller reads a project: in full, with view on the
// project, or limited to the services, stacks and jobs they were granted in
// it (inner is set then).
type projectReader struct {
	userID, orgID, projectID uuid.UUID
	inner                    *service.InnerGrants
}

func (r projectReader) limited() bool { return r.inner != nil }

// readProject lets in whoever may see a project: view on it, or a grant on
// something inside it, which is what puts a project on a member's list. Any
// other caller is refused as checkAccess refuses them, with the ids still
// filled in: ListEnvironments reads them after a refusal.
func (h *Handler) readProject(ctx context.Context, orgIDStr, projectIDStr string) (projectReader, error) {
	userID, orgID, projectID, _, err := h.checkInside(ctx, orgIDStr, projectIDStr, db.ActionView)
	r := projectReader{userID: userID, orgID: orgID, projectID: projectID}
	if err == nil {
		return r, nil
	}
	var se huma.StatusError
	if !errors.As(err, &se) || se.GetStatus() != http.StatusForbidden {
		return r, err
	}
	inner, gerr := h.svc.Permissions.GrantsInProject(ctx, orgID, userID, projectID)
	if gerr != nil {
		return r, gerr
	}
	if inner.Empty() {
		return r, err
	}
	r.inner = &inner
	return r, nil
}

// checkAccess authenticates the caller, parses all path IDs, and enforces
// resource-level permission for project-scoped resources (service, stack, job,
// route, volume). Pass parentIDStr="" when there is no parent project in the
// URL (e.g. project-level checks where resourceID IS the project).
//
// Returns the parsed IDs so callers do not need to re-parse them.
func (h *Handler) checkAccess(
	ctx context.Context,
	orgIDStr, resourceIDStr string,
	rt db.ResourceType,
	action db.ResourceAction,
	parentIDStr string,
) (userID, orgID, resourceID uuid.UUID, parentID *uuid.UUID, err error) {
	userID, err = requireUser(ctx)
	if err != nil {
		return
	}
	orgID, err = parseUUID(orgIDStr)
	if err != nil {
		return
	}
	resourceID, err = parseUUID(resourceIDStr)
	if err != nil {
		return
	}
	// projectCheckID is what CheckAccess uses for the org-ownership verification
	// and the project-level grant fallback. For project-type resources the
	// resource IS the project, so we pass it as both resource and parent.
	var projectCheckID *uuid.UUID
	if parentIDStr != "" {
		pid, e := parseUUID(parentIDStr)
		if e != nil {
			err = e
			return
		}
		parentID = &pid
		projectCheckID = parentID
	} else if rt == db.ResourceProject || rt == db.ResourceProduction {
		projectCheckID = &resourceID
	}
	if accessErr := h.svc.Permissions.CheckAccess(ctx, orgID, userID, resourceID, rt, action, projectCheckID); accessErr != nil {
		err = refusal(accessErr, huma.Error403Forbidden, "access denied")
	}
	return
}

// checkInside is checkAccess for what is in one level: its services, volumes
// or variable groups. A grant on production alone opens it there, where
// ResourceProject asks for the project itself, all its levels included.
func (h *Handler) checkInside(ctx context.Context, orgIDStr, projectIDStr string, action db.ResourceAction) (userID, orgID, projectID uuid.UUID, parentID *uuid.UUID, err error) {
	return h.checkAccess(ctx, orgIDStr, projectIDStr, db.ResourceProduction, action, "")
}

// checkOrgAdminAccess authenticates the caller and enforces admin/owner role
// for org-level admin resources (registry, storage, email config, system backup).
// Pass resourceIDStr="" when there is no specific resource ID in the path.
func (h *Handler) checkOrgAdminAccess(
	ctx context.Context,
	orgIDStr, resourceIDStr string,
) (callerID, orgID, resourceID uuid.UUID, err error) {
	callerID, err = requireUser(ctx)
	if err != nil {
		return
	}
	orgID, err = parseUUID(orgIDStr)
	if err != nil {
		return
	}
	if resourceIDStr != "" {
		resourceID, err = parseUUID(resourceIDStr)
		if err != nil {
			return
		}
	}
	err = h.enforceAdminRole(ctx, orgID, callerID)
	return
}

// checkOrgMemberAccess authenticates the caller and verifies org membership
// for org-level member-accessible resources (git integrations, notifications,
// nodes). Pass resourceIDStr="" when there is no specific resource ID in the
// path.
func (h *Handler) checkOrgMemberAccess(
	ctx context.Context,
	orgIDStr, resourceIDStr string,
) (callerID, orgID, resourceID uuid.UUID, err error) {
	callerID, err = requireUser(ctx)
	if err != nil {
		return
	}
	orgID, err = parseUUID(orgIDStr)
	if err != nil {
		return
	}
	if resourceIDStr != "" {
		resourceID, err = parseUUID(resourceIDStr)
		if err != nil {
			return
		}
	}
	if _, roleErr := h.svc.Orgs.MemberRole(ctx, orgID, callerID); roleErr != nil {
		err = huma.Error403Forbidden("not a member of this organization")
	}
	return
}

// requirePerson refuses an agent what gives lasting power, an admin or an
// agent's rights: a key in the wrong hands must not make an admin, or an agent
// with rights, that outlives it. Nor does a person's assistant through MCP: a
// prompt it reads is not the person asking. what finishes the refusal.
func (h *Handler) requirePerson(ctx context.Context, what string) error {
	callerID, err := requireUser(ctx)
	if err != nil {
		return err
	}
	if middleware.CredentialFromContext(ctx) == middleware.CredentialOAuth {
		return huma.Error403Forbidden("only a person, not an assistant through MCP, may " + what)
	}
	if agent, err := h.isAgent(ctx, callerID); err != nil || !agent {
		return err
	}
	return huma.Error403Forbidden("only a person may " + what)
}

// requirePersonFor is requirePerson when the call gives power: when it makes
// someone admin, or when what it acts on is an agent.
func (h *Handler) requirePersonFor(ctx context.Context, gives bool, what string) error {
	if !gives {
		return nil
	}
	return h.requirePerson(ctx, what)
}

// isAgent reports whether id is an agent. One whose organization cannot be
// told is one still: what it may do is refused rather than granted.
func (h *Handler) isAgent(ctx context.Context, id uuid.UUID) (bool, error) {
	_, err := h.svc.Agents.AgentOrg(ctx, id)
	switch {
	case errors.Is(err, service.ErrAgentNotFound):
		return false, nil
	case err == nil, errors.Is(err, service.ErrAgentAmbiguous):
		return true, nil
	}
	return false, err
}
