package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gorm.io/gorm"
	"k8s.io/client-go/kubernetes"
)

type VolumeService struct {
	db         *gorm.DB
	k8s        kubernetes.Interface
	deployment *DeploymentService
}

// volumeSlug generates a stable K8s PVC name: vol-<6 random hex chars>.
func volumeSlug() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return "vol-" + hex.EncodeToString(b)
}

func (s *VolumeService) List(ctx context.Context, projectID uuid.UUID) ([]db.Volume, error) {
	var volumes []db.Volume
	err := s.db.WithContext(ctx).
		Preload("Mounts").
		Where("project_id = ?", projectID).
		Order("created_at DESC").
		Find(&volumes).Error
	return volumes, err
}

func (s *VolumeService) Get(ctx context.Context, volumeID, projectID uuid.UUID) (*db.Volume, error) {
	var volume db.Volume
	err := s.db.WithContext(ctx).
		Preload("Mounts.Volume").
		First(&volume, "id = ? AND project_id = ?", volumeID, projectID).Error
	return &volume, err
}

func (s *VolumeService) Create(ctx context.Context, projectID uuid.UUID, name string, storageGB int, nodeID *uuid.UUID) (*db.Volume, error) {
	if err := schedulable(ctx, s.db, projectID, nodeID); err != nil {
		return nil, err
	}
	if name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if storageGB <= 0 {
		storageGB = storageDefault(ctx, s.db, projectID, 5)
	}
	if err := checkProjectQuota(ctx, s.db, projectID, QuotaVolume, storageGB); err != nil {
		return nil, err
	}
	nodeName, err := s.resolveNodeName(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	slug := volumeSlug()
	volume := &db.Volume{
		ProjectID: projectID,
		Name:      name,
		Slug:      slug,
		StorageGB: storageGB,
		Status:    db.VolumeIdle,
		NodeID:    nodeID,
	}
	if err := s.db.WithContext(ctx).Create(volume).Error; err != nil {
		return nil, err
	}

	// Provision the PVC if K8s is available. We need the project namespace.
	// nodeName == "" leaves the claim unpinned, so the provisioner picks a node
	// when the first pod mounts it (WaitForFirstConsumer).
	if s.k8s != nil {
		var project db.Project
		if err := s.db.WithContext(ctx).First(&project, "id = ?", projectID).Error; err == nil {
			if err := appk8s.EnsureNamespace(ctx, s.k8s, project.Slug); err == nil {
				if err := appk8s.EnsureVolumePVC(ctx, s.k8s, slug, project.Slug, storageGB, nodeName); err == nil {
					// Creating the claim is not the same as having storage. An
					// unpinned claim stays unbound until a pod mounts it, so read
					// the real state rather than declaring the volume ready
					// because the API call returned.
					if st, err := appk8s.GetVolumePVCStatus(ctx, s.k8s, slug, project.Slug); err == nil && st.Bound {
						s.db.WithContext(ctx).Model(volume).Update("status", db.VolumeReady)
						volume.Status = db.VolumeReady
					}
				}
			}
		}
	}
	return volume, nil
}

// resolveNodeName maps a node id to its Kubernetes node name. A nil id means
// auto-schedule and yields an empty name.
func (s *VolumeService) resolveNodeName(ctx context.Context, nodeID *uuid.UUID) (string, error) {
	if nodeID == nil {
		return "", nil
	}
	var node db.Node
	if err := s.db.WithContext(ctx).First(&node, "id = ?", *nodeID).Error; err != nil {
		return "", fmt.Errorf("target node not found")
	}
	return node.Name, nil
}

// PVCStatus reports where a volume's claim actually lives. The stored NodeID is
// a request; this is the truth, and the two diverge whenever a claim was bound
// before the request changed or the claim was removed outside Meshploy.
func (s *VolumeService) PVCStatus(ctx context.Context, volumeID uuid.UUID) (appk8s.VolumePVCStatus, error) {
	var volume db.Volume
	if err := s.db.WithContext(ctx).First(&volume, "id = ?", volumeID).Error; err != nil {
		return appk8s.VolumePVCStatus{}, err
	}
	if s.k8s == nil {
		return appk8s.VolumePVCStatus{}, nil
	}
	var project db.Project
	if err := s.db.WithContext(ctx).First(&project, "id = ?", volume.ProjectID).Error; err != nil {
		return appk8s.VolumePVCStatus{}, err
	}
	return appk8s.GetVolumePVCStatus(ctx, s.k8s, volume.Slug, project.Slug)
}

// SetNode changes which node a volume is provisioned on.
//
// Node-local storage cannot be moved, so this only succeeds while the claim is
// unbound: the claim is recreated with the new pin (nothing has been written to
// it yet, so there is no data to lose). A bound claim is refused with an
// explanation rather than silently accepting a change that cannot take effect -
// the failure mode otherwise is a pod that stays Pending forever against a node
// it can never reach.
func (s *VolumeService) SetNode(ctx context.Context, volumeID uuid.UUID, nodeID *uuid.UUID) (*db.Volume, error) {
	var volume db.Volume
	if err := s.db.WithContext(ctx).First(&volume, "id = ?", volumeID).Error; err != nil {
		return nil, err
	}
	if err := schedulable(ctx, s.db, volume.ProjectID, nodeID); err != nil {
		return nil, err
	}
	nodeName, err := s.resolveNodeName(ctx, nodeID)
	if err != nil {
		return nil, err
	}

	var project db.Project
	if err := s.db.WithContext(ctx).First(&project, "id = ?", volume.ProjectID).Error; err != nil {
		return nil, err
	}

	if s.k8s != nil {
		status, err := appk8s.GetVolumePVCStatus(ctx, s.k8s, volume.Slug, project.Slug)
		if err != nil {
			return nil, err
		}
		if status.Bound && status.Node != nodeName {
			return nil, fmt.Errorf(
				"volume is already provisioned on %q — local storage cannot be moved; delete and recreate the volume to place it elsewhere",
				status.Node)
		}
		// Unbound: recreate the claim so the new pin takes effect. Deleting an
		// unbound claim discards no data.
		if status.Exists && status.Node != nodeName {
			if err := appk8s.DeleteVolumePVC(ctx, s.k8s, volume.Slug, project.Slug); err != nil {
				return nil, err
			}
		}
		if err := appk8s.EnsureVolumePVC(ctx, s.k8s, volume.Slug, project.Slug, volume.StorageGB, nodeName); err != nil {
			return nil, err
		}
	}

	if err := s.db.WithContext(ctx).Model(&volume).Update("node_id", nodeID).Error; err != nil {
		return nil, err
	}
	return s.getVolumeByID(ctx, volumeID)
}

func (s *VolumeService) getVolumeByID(ctx context.Context, volumeID uuid.UUID) (*db.Volume, error) {
	var v db.Volume
	err := s.db.WithContext(ctx).Preload("Mounts").First(&v, "id = ?", volumeID).Error
	return &v, err
}

// CheckDelete refuses a volume a service still mounts.
func (s *VolumeService) CheckDelete(ctx context.Context, volumeID uuid.UUID) error {
	var volume db.Volume
	if err := s.db.WithContext(ctx).Preload("Mounts").First(&volume, "id = ?", volumeID).Error; err != nil {
		return err
	}
	if len(volume.Mounts) > 0 {
		return fmt.Errorf("volume is still attached to %d service(s) — detach before deleting", len(volume.Mounts))
	}
	return nil
}

func (s *VolumeService) Delete(ctx context.Context, volumeID uuid.UUID) error {
	if err := s.CheckDelete(ctx, volumeID); err != nil {
		return err
	}
	var volume db.Volume
	if err := s.db.WithContext(ctx).First(&volume, "id = ?", volumeID).Error; err != nil {
		return err
	}

	// Delete K8s PVC if available.
	if s.k8s != nil {
		var project db.Project
		if err := s.db.WithContext(ctx).First(&project, "id = ?", volume.ProjectID).Error; err == nil {
			_ = appk8s.DeleteVolumePVC(ctx, s.k8s, volume.Slug, project.Slug)
		}
	}
	return s.db.WithContext(ctx).Delete(&db.Volume{}, "id = ?", volumeID).Error
}

// Attach mounts a volume to a service at the given path.
// Enforces: app service only, not already attached, and forces replicas to 1.
func (s *VolumeService) Attach(ctx context.Context, volumeID, serviceID uuid.UUID, mountPath string) (*db.VolumeMount, error) {
	if mountPath == "" {
		return nil, fmt.Errorf("mount_path is required")
	}
	if !strings.HasPrefix(mountPath, "/") {
		return nil, fmt.Errorf("mount_path must be an absolute path")
	}

	var volume db.Volume
	if err := s.db.WithContext(ctx).Preload("Mounts").First(&volume, "id = ?", volumeID).Error; err != nil {
		return nil, err
	}
	if len(volume.Mounts) > 0 {
		return nil, fmt.Errorf("volume is already attached to another service — detach it first")
	}

	var svc db.Service
	if err := s.db.WithContext(ctx).First(&svc, "id = ?", serviceID).Error; err != nil {
		return nil, err
	}
	if svc.Type != db.ServiceTypeApplication {
		return nil, fmt.Errorf("volumes can only be attached to application services")
	}
	if at, err := modelAt(ctx, s.db, serviceID, func(m string) bool { return within(mountPath, m) || within(m, mountPath) }); err != nil {
		return nil, err
	} else if at != "" {
		return nil, fmt.Errorf("a model is mounted at %s: choose another path", at)
	}

	mount := &db.VolumeMount{
		VolumeID:  volumeID,
		ServiceID: serviceID,
		MountPath: mountPath,
	}
	if err := s.db.WithContext(ctx).Create(mount).Error; err != nil {
		return nil, err
	}

	// Enforce single replica when a volume is attached (RWO constraint).
	if svc.Replicas > 1 {
		s.db.WithContext(ctx).Model(&db.Service{}).Where("id = ?", serviceID).Update("replicas", 1)
	}

	// Re-apply the K8s deployment to mount the PVC immediately.
	if s.deployment != nil {
		_ = s.deployment.ReapplyService(ctx, serviceID)
	}
	return mount, nil
}

// Detach removes a volume mount. K8s deployment is re-applied immediately.
func (s *VolumeService) Detach(ctx context.Context, mountID uuid.UUID) error {
	var mount db.VolumeMount
	if err := s.db.WithContext(ctx).First(&mount, "id = ?", mountID).Error; err != nil {
		return err
	}
	if err := s.db.WithContext(ctx).Delete(&db.VolumeMount{}, "id = ?", mountID).Error; err != nil {
		return err
	}
	if s.deployment != nil {
		_ = s.deployment.ReapplyService(ctx, mount.ServiceID)
	}
	return nil
}

func (s *VolumeService) ListMounts(ctx context.Context, volumeID uuid.UUID) ([]db.VolumeMount, error) {
	var mounts []db.VolumeMount
	err := s.db.WithContext(ctx).Where("volume_id = ?", volumeID).Find(&mounts).Error
	return mounts, err
}

func (s *VolumeService) ListServiceMounts(ctx context.Context, serviceID uuid.UUID) ([]db.VolumeMount, error) {
	var mounts []db.VolumeMount
	err := s.db.WithContext(ctx).
		Preload("Volume").
		Where("service_id = ?", serviceID).
		Find(&mounts).Error
	return mounts, err
}

// resolveServiceVolumeMounts is used by DeploymentService to load volume mounts during deploy.
func resolveServiceVolumeMounts(ctx context.Context, gdb *gorm.DB, serviceID uuid.UUID) []appk8s.VolumeAttachment {
	var mounts []db.VolumeMount
	gdb.WithContext(ctx).Preload("Volume").Where("service_id = ?", serviceID).Find(&mounts)
	attachments := make([]appk8s.VolumeAttachment, 0, len(mounts))
	for _, m := range mounts {
		if m.Volume.Slug != "" {
			attachments = append(attachments, appk8s.VolumeAttachment{
				PVCName:   m.Volume.Slug,
				MountPath: m.MountPath,
			})
		}
	}
	return attachments
}

// ErrVolumeNotFound is returned when a volume is not found.
var ErrVolumeNotFound = errors.New("volume not found")

// ─── Backup config ────────────────────────────────────────────────────────────

type VolumeBackupConfigInput struct {
	StorageIntegrationID uuid.UUID
	Schedule             string
	RetentionDays        int
	PathPrefix           string
	Enabled              bool
}

func (s *VolumeService) GetBackupConfig(ctx context.Context, volumeID uuid.UUID) (*db.VolumeBackupConfig, error) {
	var cfg db.VolumeBackupConfig
	err := s.db.WithContext(ctx).Where("volume_id = ?", volumeID).First(&cfg).Error
	if err != nil {
		return nil, err
	}
	return &cfg, nil
}

// UpsertLosesBackups is BackupService.UpdateLosesBackups for a volume.
func (s *VolumeService) UpsertLosesBackups(ctx context.Context, volumeID uuid.UUID, in VolumeBackupConfigInput) (bool, error) {
	current, err := s.GetBackupConfig(ctx, volumeID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return keepsLess(current.RetentionDays, retentionOrDefault(in.RetentionDays)) ||
		pauses(current.Enabled, in.Enabled, current.LastBackupAt), nil
}

func (s *VolumeService) UpsertBackupConfig(ctx context.Context, volumeID uuid.UUID, input VolumeBackupConfigInput) (*db.VolumeBackupConfig, error) {
	var vol db.Volume
	if err := s.db.WithContext(ctx).Preload("Project").First(&vol, "id = ?", volumeID).Error; err != nil {
		return nil, err
	}
	if err := storageScope.inOrg(ctx, s.db, vol.Project.OrganizationID, &input.StorageIntegrationID, "storage integration"); err != nil {
		return nil, err
	}
	prefix := input.PathPrefix
	if prefix == "" {
		prefix = "volumes/" + volumeID.String()
	}
	cfg := db.VolumeBackupConfig{
		VolumeID:             volumeID,
		StorageIntegrationID: input.StorageIntegrationID,
		Schedule:             input.Schedule,
		RetentionDays:        retentionOrDefault(input.RetentionDays),
		PathPrefix:           prefix,
		Enabled:              input.Enabled,
	}
	err := s.db.WithContext(ctx).
		Where(db.VolumeBackupConfig{VolumeID: volumeID}).
		Assign(db.VolumeBackupConfig{
			StorageIntegrationID: cfg.StorageIntegrationID,
			Schedule:             cfg.Schedule,
			RetentionDays:        cfg.RetentionDays,
			PathPrefix:           cfg.PathPrefix,
			Enabled:              cfg.Enabled,
		}).
		FirstOrCreate(&cfg).Error
	if err != nil {
		return nil, err
	}
	// Update fields on existing row.
	err = s.db.WithContext(ctx).Model(&cfg).Updates(map[string]any{
		"storage_integration_id": cfg.StorageIntegrationID,
		"schedule":               cfg.Schedule,
		"retention_days":         cfg.RetentionDays,
		"path_prefix":            cfg.PathPrefix,
		"enabled":                cfg.Enabled,
	}).Error
	return &cfg, err
}

func (s *VolumeService) DeleteBackupConfig(ctx context.Context, volumeID uuid.UUID) error {
	return s.db.WithContext(ctx).
		Where("volume_id = ?", volumeID).
		Delete(&db.VolumeBackupConfig{}).Error
}
