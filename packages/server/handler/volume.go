package handler

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
)

// ─── Input / output types ─────────────────────────────────────────────────────

type VolumeProjectPathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
}

type VolumePathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	VolumeID  string `path:"volumeId"`
}

type VolumeMountPathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	VolumeID  string `path:"volumeId"`
	MountID   string `path:"mountId"`
}

type ServiceMountsPathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	ServiceID string `path:"serviceId"`
}

type ListVolumesOutput struct {
	Body []db.Volume
}

type GetVolumeOutput struct {
	Body *db.Volume
}

type CreateVolumeBody struct {
	Name      string `json:"name"`
	StorageGB int    `json:"storage_gb"`
	// NodeID pins the volume to a node. Omit or send null to auto-schedule,
	// letting the provisioner choose when the first pod mounts it.
	NodeID *string `json:"node_id,omitempty"`
}

// SetVolumeNodeBody changes where a volume is provisioned. Only takes effect
// while the claim is unbound - node-local storage cannot be moved once written.
type SetVolumeNodeBody struct {
	NodeID *string `json:"node_id"` // null = auto-schedule
}

type SetVolumeNodeInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	VolumeID  string `path:"volumeId"`
	Body      SetVolumeNodeBody
}

// VolumePlacement is the truth about where a claim lives, as opposed to the
// requested NodeID on the volume record.
type VolumePlacement struct {
	Exists bool   `json:"exists"`
	Phase  string `json:"phase"`
	Bound  bool   `json:"bound"`
	Node   string `json:"node"`
}

type VolumePlacementOutput struct {
	Body VolumePlacement
}

type CreateVolumeInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      CreateVolumeBody
}

type AttachVolumeBody struct {
	ServiceID string `json:"service_id"`
	MountPath string `json:"mount_path"`
}

type AttachVolumeInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	VolumeID  string `path:"volumeId"`
	Body      AttachVolumeBody
}

type GetVolumeMountOutput struct {
	Body *db.VolumeMount
}

type ListVolumeMountsOutput struct {
	Body []db.VolumeMount
}

type VolumeBackupConfigOutput struct {
	Body *db.VolumeBackupConfig
}

type UpsertVolumeBackupBody struct {
	StorageIntegrationID string `json:"storage_integration_id"`
	Schedule             string `json:"schedule"`
	RetentionDays        int    `json:"retention_days"`
	PathPrefix           string `json:"path_prefix,omitempty"`
	Enabled              *bool  `json:"enabled,omitempty" default:"true"`
}

type UpsertVolumeBackupInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	VolumeID  string `path:"volumeId"`
	Body      UpsertVolumeBackupBody
}

// ─── Route registration ───────────────────────────────────────────────────────

func (h *Handler) registerVolumeRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID:   "set-volume-node",
		Method:        "PUT",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/node",
		Summary:       "Pin a volume to a node, or clear the pin to auto-schedule",
		Tags:          []string{"volumes"},
		DefaultStatus: 200,
	}, h.SetVolumeNode)

	huma.Register(api, huma.Operation{
		OperationID: "get-volume-placement",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/placement",
		Summary:     "Where the volume's claim is actually bound or pinned",
		Tags:        []string{"volumes"},
	}, h.GetVolumePlacement)

	huma.Register(api, huma.Operation{
		OperationID: "list-volumes",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/volumes",
		Tags:        []string{"volumes"},
	}, h.ListVolumes)

	huma.Register(api, huma.Operation{
		OperationID:   "create-volume",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/volumes",
		Tags:          []string{"volumes"},
		DefaultStatus: 201,
	}, h.CreateVolume)

	huma.Register(api, huma.Operation{
		OperationID: "get-volume",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}",
		Tags:        []string{"volumes"},
	}, h.GetVolume)

	huma.Register(api, huma.Operation{
		OperationID:   "delete-volume",
		Method:        "DELETE",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}",
		Tags:          []string{"volumes"},
		DefaultStatus: 204,
	}, h.DeleteVolume)

	huma.Register(api, huma.Operation{
		OperationID:   "attach-volume",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/mounts",
		Tags:          []string{"volumes"},
		DefaultStatus: 201,
	}, h.AttachVolume)

	huma.Register(api, huma.Operation{
		OperationID:   "detach-volume",
		Method:        "DELETE",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/mounts/{mountId}",
		Tags:          []string{"volumes"},
		DefaultStatus: 204,
	}, h.DetachVolume)

	huma.Register(api, huma.Operation{
		OperationID: "list-service-mounts",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/mounts",
		Tags:        []string{"volumes"},
	}, h.ListServiceMounts)

	huma.Register(api, huma.Operation{
		OperationID: "get-volume-backup",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/backup",
		Tags:        []string{"volumes"},
	}, h.GetVolumeBackup)

	huma.Register(api, huma.Operation{
		OperationID: "upsert-volume-backup",
		Method:      "PUT",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/backup",
		Tags:        []string{"volumes"},
	}, h.UpsertVolumeBackup)

	huma.Register(api, huma.Operation{
		OperationID:   "delete-volume-backup",
		Method:        "DELETE",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/backup",
		Tags:          []string{"volumes"},
		DefaultStatus: 204,
	}, h.DeleteVolumeBackup)
}

// ─── Handlers ─────────────────────────────────────────────────────────────────

func (h *Handler) ListVolumes(ctx context.Context, input *VolumeProjectPathInput) (*ListVolumesOutput, error) {
	r, err := h.readProject(ctx, input.OrgID, input.ProjectID)
	if err != nil {
		return nil, err
	}
	projectID := r.projectID
	volumes, err := h.svc.Volumes.List(ctx, projectID)
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to list volumes: " + err.Error())
	}
	if r.limited() {
		// The project's own lists are not a limited reader's.
		volumes = volumes[:0]
	}
	return &ListVolumesOutput{Body: volumes}, nil
}

func (h *Handler) CreateVolume(ctx context.Context, input *CreateVolumeInput) (*GetVolumeOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionCreate)
	if err != nil {
		return nil, err
	}
	nodeID, err := optionalUUID(input.Body.NodeID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid node_id")
	}
	volume, err := h.svc.Volumes.Create(ctx, projectID, input.Body.Name, input.Body.StorageGB, nodeID)
	if err != nil {
		return nil, refusal(err, huma.Error400BadRequest, "")
	}
	return &GetVolumeOutput{Body: volume}, nil
}

// optionalUUID converts an optional string id into a *uuid.UUID. A nil or empty
// value means "unset" (auto-schedule), which is distinct from an invalid id.
func optionalUUID(v *string) (*uuid.UUID, error) {
	if v == nil || *v == "" {
		return nil, nil
	}
	id, err := uuid.Parse(*v)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (h *Handler) SetVolumeNode(ctx context.Context, input *SetVolumeNodeInput) (*GetVolumeOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionUpdate)
	if err != nil {
		return nil, err
	}
	volumeID, err := parseUUID(input.VolumeID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid volume id")
	}
	if _, err := h.svc.Volumes.Get(ctx, volumeID, projectID); err != nil {
		return nil, huma.Error404NotFound("volume not found")
	}
	nodeID, err := optionalUUID(input.Body.NodeID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid node_id")
	}
	volume, err := h.svc.Volumes.SetNode(ctx, volumeID, nodeID)
	if err != nil {
		return nil, refusal(err, huma.Error422UnprocessableEntity, "")
	}
	return &GetVolumeOutput{Body: volume}, nil
}

func (h *Handler) GetVolumePlacement(ctx context.Context, input *VolumePathInput) (*VolumePlacementOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionView)
	if err != nil {
		return nil, err
	}
	volumeID, err := parseUUID(input.VolumeID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid volume id")
	}
	if _, err := h.svc.Volumes.Get(ctx, volumeID, projectID); err != nil {
		return nil, huma.Error404NotFound("volume not found")
	}
	st, err := h.svc.Volumes.PVCStatus(ctx, volumeID)
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to read volume placement", err)
	}
	return &VolumePlacementOutput{Body: VolumePlacement{
		Exists: st.Exists, Phase: st.Phase, Bound: st.Bound, Node: st.Node,
	}}, nil
}

func (h *Handler) GetVolume(ctx context.Context, input *VolumePathInput) (*GetVolumeOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionView)
	if err != nil {
		return nil, err
	}
	volumeID, err := parseUUID(input.VolumeID)
	if err != nil {
		return nil, err
	}
	volume, err := h.svc.Volumes.Get(ctx, volumeID, projectID)
	if err != nil {
		return nil, huma.Error404NotFound("volume not found")
	}
	return &GetVolumeOutput{Body: volume}, nil
}

func (h *Handler) DeleteVolume(ctx context.Context, input *VolumePathInput) (*struct{}, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionDelete)
	if err != nil {
		return nil, err
	}
	volumeID, err := parseUUID(input.VolumeID)
	if err != nil {
		return nil, err
	}
	if err := h.svc.Volumes.CheckDelete(ctx, volumeID); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	if err := h.allow(ctx, eraseData, projectID); err != nil {
		return nil, err
	}
	if err := h.svc.Volumes.Delete(ctx, volumeID); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return nil, nil
}

func (h *Handler) AttachVolume(ctx context.Context, input *AttachVolumeInput) (*GetVolumeMountOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.Body.ServiceID, db.ResourceService, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	volumeID, err := parseUUID(input.VolumeID)
	if err != nil {
		return nil, err
	}
	mount, err := h.svc.Volumes.Attach(ctx, volumeID, serviceID, input.Body.MountPath)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return &GetVolumeMountOutput{Body: mount}, nil
}

func (h *Handler) DetachVolume(ctx context.Context, input *VolumeMountPathInput) (*struct{}, error) {
	// ServiceID not in path - check project-level update as the target service's parent
	if _, _, _, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionUpdate); err != nil {
		return nil, err
	}
	mountID, err := parseUUID(input.MountID)
	if err != nil {
		return nil, err
	}
	if err := h.svc.Volumes.Detach(ctx, mountID); err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	return nil, nil
}

func (h *Handler) ListServiceMounts(ctx context.Context, input *ServiceMountsPathInput) (*ListVolumeMountsOutput, error) {
	_, _, serviceID, _, err := h.checkAccess(ctx, input.OrgID, input.ServiceID, db.ResourceService, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	mounts, err := h.svc.Volumes.ListServiceMounts(ctx, serviceID)
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to list mounts: " + err.Error())
	}
	return &ListVolumeMountsOutput{Body: mounts}, nil
}

func (h *Handler) GetVolumeBackup(ctx context.Context, input *VolumePathInput) (*VolumeBackupConfigOutput, error) {
	if _, _, _, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionView); err != nil {
		return nil, err
	}
	volumeID, err := parseUUID(input.VolumeID)
	if err != nil {
		return nil, err
	}
	cfg, err := h.svc.Volumes.GetBackupConfig(ctx, volumeID)
	if err != nil {
		return nil, huma.Error404NotFound("no backup config")
	}
	return &VolumeBackupConfigOutput{Body: cfg}, nil
}

func (h *Handler) UpsertVolumeBackup(ctx context.Context, input *UpsertVolumeBackupInput) (*VolumeBackupConfigOutput, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionUpdate)
	if err != nil {
		return nil, err
	}
	volumeID, err := parseUUID(input.VolumeID)
	if err != nil {
		return nil, err
	}
	storageID, err := uuid.Parse(input.Body.StorageIntegrationID)
	if err != nil {
		return nil, huma.Error400BadRequest("invalid storage_integration_id")
	}
	upsert := service.VolumeBackupConfigInput{
		StorageIntegrationID: storageID,
		Schedule:             input.Body.Schedule,
		RetentionDays:        input.Body.RetentionDays,
		PathPrefix:           input.Body.PathPrefix,
		Enabled:              input.Body.Enabled == nil || *input.Body.Enabled,
	}
	if loses, err := h.svc.Volumes.UpsertLosesBackups(ctx, volumeID, upsert); err != nil {
		return nil, err
	} else if loses {
		if err := h.allow(ctx, cutBackups, projectID); err != nil {
			return nil, err
		}
	}
	cfg, err := h.svc.Volumes.UpsertBackupConfig(ctx, volumeID, upsert)
	if err != nil {
		return nil, refusal(err, huma.Error400BadRequest, "")
	}
	return &VolumeBackupConfigOutput{Body: cfg}, nil
}

func (h *Handler) DeleteVolumeBackup(ctx context.Context, input *VolumePathInput) (*struct{}, error) {
	_, _, projectID, _, err := h.checkInside(ctx, input.OrgID, input.ProjectID, db.ActionUpdate)
	if err != nil {
		return nil, err
	}
	volumeID, err := parseUUID(input.VolumeID)
	if err != nil {
		return nil, err
	}
	if err := h.allow(ctx, cutBackups, projectID); err != nil {
		return nil, err
	}
	return nil, h.svc.Volumes.DeleteBackupConfig(ctx, volumeID)
}
