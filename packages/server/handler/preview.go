package handler

import (
	"context"
	"errors"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	svc "github.com/meshploy/packages/server/service"
)

// Pull request previews. See service/preview.go.

// PreviewSettingsBody is a project's preview settings, which it has none of
// while previews are off.
type PreviewSettingsBody struct {
	Enabled  bool                `json:"enabled"`
	Settings *db.PreviewSettings `json:"settings,omitempty"`
	Repos    []string            `json:"repos" doc:"The repositories whose pull requests are previewed, or would be: those a service here is built from through a GitHub App, GitLab or Gitea"`
	// ProductionServices are named whoever may not open them: what matters is
	// that a preview calls them.
	ProductionServices []string `json:"production_services" doc:"Services in production, databases aside, that previews call: they have no copy in the preview or the levels it borrows from, or their address is typed into a variable or config file"`
}

func (h *Handler) previewSettingsOutput(ctx context.Context, projectID uuid.UUID, set *db.PreviewSettings) (*PreviewSettingsOutput, error) {
	repos, err := h.svc.Previews.Repos(ctx, projectID)
	if err != nil {
		return nil, previewError(err)
	}
	production, err := h.svc.Previews.ProductionServices(ctx, projectID)
	if err != nil {
		return nil, previewError(err)
	}
	return &PreviewSettingsOutput{Body: PreviewSettingsBody{Enabled: set != nil, Settings: set, Repos: repos, ProductionServices: production}}, nil
}

type PreviewSettingsOutput struct {
	Body PreviewSettingsBody
}

type SetPreviewSettingsInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      struct {
		BaseLevelID           string `json:"base_level_id" format:"uuid" doc:"The level previews copy, and borrow what they lack from"`
		MaxActive             int    `json:"max_active,omitempty" minimum:"0" maximum:"20" doc:"How many run at once; 5 when left out"`
		IdleDays              int    `json:"idle_days,omitempty" minimum:"0" maximum:"30" doc:"Days without activity on the pull request before its preview is deleted; 7 when left out"`
		UseProductionDatabase bool   `json:"use_production_database,omitempty" doc:"Let previews use production's databases instead of empty ones. An owner or admin turns it on"`
		CommentsOff           bool   `json:"comments_off,omitempty" doc:"Do not comment on the pull requests; each preview otherwise keeps one comment there with its addresses and how its deployment went"`
	}
}

type ListPreviewsOutput struct {
	Body []svc.PreviewView
}

type PreviewPathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	PreviewID string `path:"previewId"`
}

func (h *Handler) registerPreviewRoutes(api huma.API) {
	base := "/api/v1/orgs/{orgId}/projects/{projectId}"
	security := []map[string][]string{{"bearer": {}}}
	huma.Register(api, huma.Operation{
		OperationID: "get-preview-settings", Method: "GET", Path: base + "/preview-settings",
		Summary: "How a project previews its pull requests", Tags: []string{"Projects"}, Security: security,
	}, h.GetPreviewSettings)
	huma.Register(api, huma.Operation{
		OperationID: "set-preview-settings", Method: "PUT", Path: base + "/preview-settings",
		Summary: "Turn pull request previews on, or change how they are made", Tags: []string{"Projects"}, Security: security,
	}, h.SetPreviewSettings)
	huma.Register(api, huma.Operation{
		OperationID: "disable-previews", Method: "DELETE", Path: base + "/preview-settings",
		Summary: "Turn pull request previews off and delete the ones there are", Tags: []string{"Projects"}, Security: security,
	}, h.DisablePreviews)
	huma.Register(api, huma.Operation{
		OperationID: "list-previews", Method: "GET", Path: base + "/previews",
		Summary: "List a project's pull request previews", Tags: []string{"Projects"}, Security: security,
	}, h.ListPreviews)
	huma.Register(api, huma.Operation{
		OperationID: "sync-previews", Method: "POST", Path: base + "/previews/sync",
		Summary: "Look at the open pull requests now", Tags: []string{"Projects"}, Security: security,
	}, h.SyncPreviews)
	huma.Register(api, huma.Operation{
		OperationID: "delete-preview", Method: "DELETE", Path: base + "/previews/{previewId}",
		Summary: "Delete a preview until its pull request's next push", Tags: []string{"Projects"}, Security: security,
	}, h.DeletePreview)
}

func previewError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, svc.ErrPreviewBase), errors.Is(err, svc.ErrPreviewsOnLevel), errors.Is(err, svc.ErrPreviewLimits):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, svc.ErrPreviewsOff), errors.Is(err, svc.ErrFeatureOff):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, svc.ErrK8sNotConfigured):
		return huma.Error503ServiceUnavailable(err.Error())
	}
	return notFound(err)
}

func (h *Handler) GetPreviewSettings(ctx context.Context, input *ProjectPathInput) (*PreviewSettingsOutput, error) {
	_, _, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionView, "")
	if err != nil {
		return nil, err
	}
	set, err := h.svc.Previews.Settings(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return h.previewSettingsOutput(ctx, projectID, set)
}

func (h *Handler) SetPreviewSettings(ctx context.Context, input *SetPreviewSettingsInput) (*PreviewSettingsOutput, error) {
	userID, orgID, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionUpdate, "")
	if err != nil {
		return nil, err
	}
	base, err := parseUUID(input.Body.BaseLevelID)
	if err != nil {
		return nil, err
	}
	if input.Body.UseProductionDatabase {
		before, err := h.svc.Previews.Settings(ctx, projectID)
		if err != nil {
			return nil, err
		}
		if before == nil || !before.UseProductionDatabase {
			if err := h.enforceAdminRole(ctx, orgID, userID); err != nil {
				return nil, err
			}
			if err := h.requirePerson(ctx, "let previews use production's databases"); err != nil {
				return nil, err
			}
		}
	}
	set, err := h.svc.Previews.Enable(ctx, projectID, svc.PreviewSettingsInput{
		BaseLevelID:           base,
		MaxActive:             input.Body.MaxActive,
		IdleDays:              input.Body.IdleDays,
		UseProductionDatabase: input.Body.UseProductionDatabase,
		CommentsOff:           input.Body.CommentsOff,
	})
	if err != nil {
		return nil, previewError(err)
	}
	h.svc.Previews.SyncSoon(projectID)
	return h.previewSettingsOutput(ctx, projectID, set)
}

func (h *Handler) DisablePreviews(ctx context.Context, input *ProjectPathInput) (*struct{}, error) {
	_, _, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionUpdate, "")
	if err != nil {
		return nil, err
	}
	return nil, previewError(h.svc.Previews.Disable(ctx, projectID))
}

func (h *Handler) ListPreviews(ctx context.Context, input *ProjectPathInput) (*ListPreviewsOutput, error) {
	_, _, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionView, "")
	if err != nil {
		return nil, err
	}
	out, err := h.svc.Previews.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	return &ListPreviewsOutput{Body: out}, nil
}

func (h *Handler) SyncPreviews(ctx context.Context, input *ProjectPathInput) (*struct{}, error) {
	_, _, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionUpdate, "")
	if err != nil {
		return nil, err
	}
	set, err := h.svc.Previews.Settings(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if set == nil {
		return nil, previewError(svc.ErrPreviewsOff)
	}
	h.svc.Previews.SyncSoon(projectID)
	return nil, nil
}

func (h *Handler) DeletePreview(ctx context.Context, input *PreviewPathInput) (*struct{}, error) {
	_, _, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionUpdate, "")
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(input.PreviewID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid preview id")
	}
	return nil, previewError(h.svc.Previews.Remove(ctx, projectID, id))
}
