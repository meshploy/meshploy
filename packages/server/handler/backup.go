package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
)

// ─── Per-service backup configs ───────────────────────────────────────────────

type ListBackupsOutput struct {
	Body []db.BackupConfig
}

type CreateBackupInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	Body      struct {
		StorageIntegrationID string `json:"storage_integration_id" minLength:"1"`
		Schedule             string `json:"schedule"               minLength:"1"`
		RetentionDays        int    `json:"retention_days,omitempty"`
		PathPrefix           string `json:"path_prefix,omitempty"`
	}
}

type CreateBackupOutput struct {
	Body *db.BackupConfig
}

type UpdateBackupBody struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	ID        string `path:"id"`
	Body      struct {
		Schedule      *string `json:"schedule,omitempty"`
		RetentionDays *int    `json:"retention_days,omitempty"`
		PathPrefix    *string `json:"path_prefix,omitempty"`
		Enabled       *bool   `json:"enabled,omitempty"`
		RestoreChecks *string `json:"restore_checks,omitempty" enum:"daily,weekly,off" doc:"How often the newest backup is restored into a scratch copy to prove it"`
	}
}

type BackupPathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
	ID        string `path:"id"`
}

// ─── System backup ────────────────────────────────────────────────────────────

type SystemBackupOutput struct {
	Body *db.SystemBackupConfig
}

type UpsertSystemBackupInput struct {
	OrgID string `path:"orgId"`
	Body  struct {
		StorageIntegrationID string `json:"storage_integration_id" minLength:"1"`
		Schedule             string `json:"schedule"               minLength:"1"`
		RetentionDays        int    `json:"retention_days,omitempty"`
		PathPrefix           string `json:"path_prefix,omitempty"`
		Enabled              *bool  `json:"enabled,omitempty" default:"true"`
	}
}

// ─── Routes ───────────────────────────────────────────────────────────────────

func (h *Handler) registerBackupRoutes(api huma.API) {
	const tag = "Backups"

	// ── Per-service backup configs ─────────────────────────────────────────

	huma.Register(api, huma.Operation{
		OperationID: "list-backup-configs",
		Method:      http.MethodGet,
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups",
		Summary:     "List backup configs for a service",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *struct {
		OrgID     string `path:"orgId"`
		ProjectID string `path:"projectId"`
		ServiceID string `path:"serviceId"`
	}) (*ListBackupsOutput, error) {
		_, _, serviceID, _, err := h.checkAccess(ctx, in.OrgID, in.ServiceID, db.ResourceService, db.ActionView, in.ProjectID)
		if err != nil {
			return nil, err
		}
		items, err := h.svc.Backups.List(ctx, serviceID)
		if err != nil {
			return nil, err
		}
		return &ListBackupsOutput{Body: items}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "create-backup-config",
		Method:        http.MethodPost,
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups",
		Summary:       "Add a backup config for a service",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *CreateBackupInput) (*CreateBackupOutput, error) {
		_, orgID, serviceID, projectID, err := h.checkAccess(ctx, in.OrgID, in.ServiceID, db.ResourceService, db.ActionUpdate, in.ProjectID)
		if err != nil {
			return nil, err
		}
		storageID, err := uuid.Parse(in.Body.StorageIntegrationID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid storage integration ID")
		}
		create := service.CreateBackupInput{
			StorageIntegrationID: storageID,
			Schedule:             in.Body.Schedule,
			RetentionDays:        in.Body.RetentionDays,
			PathPrefix:           in.Body.PathPrefix,
		}
		if loses, err := h.svc.Backups.CreateLosesBackups(ctx, serviceID, create); err != nil {
			return nil, err
		} else if loses {
			if err := h.requireReauthInProduction(ctx, *projectID, "cut back a database's backups"); err != nil {
				return nil, err
			}
		}
		item, err := h.svc.Backups.Create(ctx, orgID, serviceID, create)
		if err != nil {
			return nil, err
		}
		return &CreateBackupOutput{Body: item}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-backup-config",
		Method:      http.MethodPatch,
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}",
		Summary:     "Update a backup config",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *UpdateBackupBody) (*CreateBackupOutput, error) {
		_, _, serviceID, projectID, err := h.checkAccess(ctx, in.OrgID, in.ServiceID, db.ResourceService, db.ActionUpdate, in.ProjectID)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid ID")
		}
		var every *db.RestoreCheckEvery
		if in.Body.RestoreChecks != nil {
			e := db.RestoreCheckEvery(*in.Body.RestoreChecks)
			every = &e
		}
		update := service.UpdateBackupInput{
			Schedule:      in.Body.Schedule,
			RetentionDays: in.Body.RetentionDays,
			PathPrefix:    in.Body.PathPrefix,
			Enabled:       in.Body.Enabled,
			RestoreChecks: every,
		}
		if loses, err := h.svc.Backups.UpdateLosesBackups(ctx, id, serviceID, update); err != nil {
			return nil, err
		} else if loses {
			if err := h.requireReauthInProduction(ctx, *projectID, "cut back a database's backups"); err != nil {
				return nil, err
			}
		}
		item, err := h.svc.Backups.Update(ctx, id, serviceID, update)
		if err != nil {
			return nil, err
		}
		return &CreateBackupOutput{Body: item}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-backup-config",
		Method:        http.MethodDelete,
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}",
		Summary:       "Delete a backup config",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *BackupPathInput) (*struct{}, error) {
		_, _, serviceID, projectID, err := h.checkAccess(ctx, in.OrgID, in.ServiceID, db.ResourceService, db.ActionUpdate, in.ProjectID)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid ID")
		}
		// Its backups stay, but a new config could then keep them for less long
		// with nothing to compare it to.
		if err := h.requireReauthInProduction(ctx, *projectID, "deleted a database's backup config"); err != nil {
			return nil, err
		}
		return nil, h.svc.Backups.Delete(ctx, id, serviceID)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "trigger-backup-config",
		Method:        http.MethodPost,
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}/trigger",
		Summary:       "Manually trigger a backup",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *BackupPathInput) (*CreateBackupOutput, error) {
		_, _, serviceID, _, err := h.checkAccess(ctx, in.OrgID, in.ServiceID, db.ResourceService, db.ActionDeploy, in.ProjectID)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid ID")
		}
		item, err := h.svc.Backups.Trigger(ctx, id, serviceID)
		if err != nil {
			return nil, err
		}
		return &CreateBackupOutput{Body: item}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-backup-objects",
		Method:      http.MethodGet,
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}/objects",
		Summary:     "List restore points for a backup config",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *BackupPathInput) (*struct {
		Body []service.BackupObject
	}, error) {
		_, _, serviceID, _, err := h.checkAccess(ctx, in.OrgID, in.ServiceID, db.ResourceService, db.ActionView, in.ProjectID)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid ID")
		}
		items, err := h.svc.Backups.ListObjects(ctx, id, serviceID)
		if err != nil {
			return nil, err
		}
		return &struct{ Body []service.BackupObject }{Body: items}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "restore-backup",
		Method:        http.MethodPost,
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}/restore",
		Summary:       "Restore a database from a backup object",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *struct {
		OrgID     string `path:"orgId"`
		ProjectID string `path:"projectId"`
		ServiceID string `path:"serviceId"`
		ID        string `path:"id"`
		Body      struct {
			Key string `json:"key" minLength:"1"`
		}
	}) (*struct{}, error) {
		_, _, serviceID, projectID, err := h.checkAccess(ctx, in.OrgID, in.ServiceID, db.ResourceService, db.ActionDeploy, in.ProjectID)
		if err != nil {
			return nil, err
		}
		if err := h.requireReauthInProduction(ctx, *projectID, "restored a backup over a database"); err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid ID")
		}
		if err := h.svc.Backups.Restore(ctx, id, serviceID, in.Body.Key); errors.Is(err, service.ErrBackupKey) {
			return nil, huma.Error404NotFound(err.Error())
		} else if err != nil {
			return nil, err
		}
		return nil, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-restore-checks",
		Method:      http.MethodGet,
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/restore-checks",
		Summary:     "A database's restore checks, newest first: its backups restored into a scratch copy and counted",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *struct {
		OrgID     string `path:"orgId"`
		ProjectID string `path:"projectId"`
		ServiceID string `path:"serviceId"`
	}) (*struct{ Body []db.RestoreCheck }, error) {
		_, _, serviceID, _, err := h.checkAccess(ctx, in.OrgID, in.ServiceID, db.ResourceService, db.ActionView, in.ProjectID)
		if err != nil {
			return nil, err
		}
		items, err := h.svc.Backups.RestoreChecks(ctx, serviceID, 30)
		if err != nil {
			return nil, err
		}
		return &struct{ Body []db.RestoreCheck }{Body: items}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "check-restore",
		Method:        http.MethodPost,
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}/check",
		Summary:       "Restore the newest backup into a scratch copy of the database and count it, without touching the database",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *BackupPathInput) (*struct{ Body *db.RestoreCheck }, error) {
		_, _, serviceID, _, err := h.checkAccess(ctx, in.OrgID, in.ServiceID, db.ResourceService, db.ActionDeploy, in.ProjectID)
		if err != nil {
			return nil, err
		}
		id, err := uuid.Parse(in.ID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid ID")
		}
		check, err := h.svc.Backups.CheckRestore(ctx, id, serviceID)
		if errors.Is(err, service.ErrCheckRunning) {
			return nil, huma.Error409Conflict(err.Error())
		}
		if err != nil {
			return nil, err
		}
		return &struct{ Body *db.RestoreCheck }{Body: check}, nil
	})

	// ── System backup (admin-only) ─────────────────────────────────────────

	huma.Register(api, huma.Operation{
		OperationID: "get-system-backup",
		Method:      http.MethodGet,
		Path:        "/api/v1/orgs/{orgId}/system-backup",
		Summary:     "Get system backup config for an org",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *struct {
		OrgID string `path:"orgId"`
	}) (*SystemBackupOutput, error) {
		_, orgID, _, err := h.checkOrgAdminAccess(ctx, in.OrgID, "")
		if err != nil {
			return nil, err
		}
		item, err := h.svc.Backups.GetSystem(ctx, orgID)
		if err != nil {
			return nil, err
		}
		return &SystemBackupOutput{Body: item}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "upsert-system-backup",
		Method:      http.MethodPut,
		Path:        "/api/v1/orgs/{orgId}/system-backup",
		Summary:     "Create or update system backup config",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *UpsertSystemBackupInput) (*SystemBackupOutput, error) {
		_, orgID, _, err := h.checkOrgAdminAccess(ctx, in.OrgID, "")
		if err != nil {
			return nil, err
		}
		storageID, err := uuid.Parse(in.Body.StorageIntegrationID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid storage integration ID")
		}
		upsert := service.UpsertSystemBackupInput{
			StorageIntegrationID: storageID,
			Schedule:             in.Body.Schedule,
			RetentionDays:        in.Body.RetentionDays,
			PathPrefix:           in.Body.PathPrefix,
			Enabled:              in.Body.Enabled == nil || *in.Body.Enabled,
		}
		if loses, err := h.svc.Backups.UpsertSystemLosesBackups(ctx, orgID, upsert); err != nil {
			return nil, err
		} else if loses {
			if err := h.requireReauth(ctx, "cut back the system backups"); err != nil {
				return nil, err
			}
		}
		item, err := h.svc.Backups.UpsertSystem(ctx, orgID, upsert)
		if err != nil {
			return nil, err
		}
		return &SystemBackupOutput{Body: item}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "trigger-system-backup",
		Method:        http.MethodPost,
		Path:          "/api/v1/orgs/{orgId}/system-backup/trigger",
		Summary:       "Manually trigger the system backup",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *struct {
		OrgID string `path:"orgId"`
	}) (*SystemBackupOutput, error) {
		_, orgID, _, err := h.checkOrgAdminAccess(ctx, in.OrgID, "")
		if err != nil {
			return nil, err
		}
		item, err := h.svc.Backups.TriggerSystem(ctx, orgID)
		if err != nil {
			return nil, err
		}
		return &SystemBackupOutput{Body: item}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-system-backup-objects",
		Method:      http.MethodGet,
		Path:        "/api/v1/orgs/{orgId}/system-backup/objects",
		Summary:     "List restore points for the system backup",
		Tags:        []string{tag},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *struct {
		OrgID string `path:"orgId"`
	}) (*struct {
		Body []service.BackupObject
	}, error) {
		_, orgID, _, err := h.checkOrgAdminAccess(ctx, in.OrgID, "")
		if err != nil {
			return nil, err
		}
		items, err := h.svc.Backups.ListSystemObjects(ctx, orgID)
		if err != nil {
			return nil, err
		}
		return &struct{ Body []service.BackupObject }{Body: items}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "restore-system-backup",
		Method:        http.MethodPost,
		Path:          "/api/v1/orgs/{orgId}/system-backup/restore",
		Summary:       "Restore system database from a backup object",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusAccepted,
	}, func(ctx context.Context, in *struct {
		OrgID string `path:"orgId"`
		Body  struct {
			Key string `json:"key" minLength:"1"`
		}
	}) (*struct{}, error) {
		_, orgID, _, err := h.checkOrgAdminAccess(ctx, in.OrgID, "")
		if err != nil {
			return nil, err
		}
		if err := h.requireReauth(ctx, "restored the system database"); err != nil {
			return nil, err
		}
		return nil, h.svc.Backups.RestoreSystem(ctx, orgID, in.Body.Key)
	})

	huma.Register(api, huma.Operation{
		OperationID:   "delete-system-backup",
		Method:        http.MethodDelete,
		Path:          "/api/v1/orgs/{orgId}/system-backup",
		Summary:       "Delete system backup config",
		Tags:          []string{tag},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *struct {
		OrgID string `path:"orgId"`
	}) (*struct{}, error) {
		_, orgID, _, err := h.checkOrgAdminAccess(ctx, in.OrgID, "")
		if err != nil {
			return nil, err
		}
		// As for a database's: a new config could then keep them for less long.
		if err := h.requireReauth(ctx, "deleted the system backup config"); err != nil {
			return nil, err
		}
		return nil, h.svc.Backups.DeleteSystem(ctx, orgID)
	})
}
