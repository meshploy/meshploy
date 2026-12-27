package handler

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	svc "github.com/meshploy/packages/server/service"
)

// Workspace features. See service/feature.go. Whether each is on is on the
// organization, which every member reads; what uses it is for owners and
// admins, since it names projects.

type WorkspaceFeaturesOutput struct {
	Body []svc.WorkspaceFeatureView
}

type SetWorkspaceFeatureInput struct {
	OrgID   string `path:"orgId"`
	Feature string `path:"feature" enum:"runners,previews"`
	Body    struct {
		Enabled bool `json:"enabled"`
	}
}

func (h *Handler) registerFeatureRoutes(api huma.API) {
	security := []map[string][]string{{"bearer": {}}}
	huma.Register(api, huma.Operation{
		OperationID: "list-workspace-features", Method: "GET", Path: "/api/v1/orgs/{orgId}/features",
		Summary: "The features a workspace turns on, and what uses each (owner or admin)", Tags: []string{"Organizations"}, Security: security,
	}, h.ListWorkspaceFeatures)
	huma.Register(api, huma.Operation{
		OperationID: "set-workspace-feature", Method: "PUT", Path: "/api/v1/orgs/{orgId}/features/{feature}",
		Summary: "Turn a feature on, or off when nothing uses it (owner or admin)", Tags: []string{"Organizations"}, Security: security,
	}, h.SetWorkspaceFeature)
}

func (h *Handler) ListWorkspaceFeatures(ctx context.Context, input *OrgPathInput) (*WorkspaceFeaturesOutput, error) {
	_, orgID, _, err := h.checkOrgAdminAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	list, err := h.svc.Features.List(ctx, orgID)
	if err != nil {
		return nil, notFound(err)
	}
	return &WorkspaceFeaturesOutput{Body: list}, nil
}

func (h *Handler) SetWorkspaceFeature(ctx context.Context, input *SetWorkspaceFeatureInput) (*UpdateOrgOutput, error) {
	_, orgID, _, err := h.checkOrgAdminAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	err = h.svc.Features.Set(ctx, orgID, svc.WorkspaceFeature(input.Feature), input.Body.Enabled)
	switch {
	case errors.Is(err, svc.ErrFeatureInUse):
		return nil, huma.Error409Conflict(err.Error())
	case err != nil:
		return nil, notFound(err)
	}
	org, err := h.svc.Orgs.Get(ctx, orgID)
	if err != nil {
		return nil, notFound(err)
	}
	return &UpdateOrgOutput{Body: org}, nil
}
