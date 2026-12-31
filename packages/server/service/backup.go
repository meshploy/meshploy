package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	appk8s "github.com/meshploy/packages/server/k8s"
	"github.com/minio/minio-go/v7"
	cronparser "github.com/robfig/cron/v3"
	"gorm.io/gorm"
	"k8s.io/client-go/kubernetes"
)

const maxConcurrentBackups = 3

type BackupService struct {
	db      *gorm.DB
	k8s     kubernetes.Interface
	cluster appk8s.Driver // exec into database pods; nil exactly when k8s is
	cfg     *config.Config
	notif   *NotificationService
	k3s     *K3sHold
	// inFlight prevents duplicate concurrent runs for the same backup config.
	// Key type: uuid.UUID for service backups, string "sys:<uuid>" for system backups.
	inFlight sync.Map
	// sem caps the number of simultaneously running backup jobs (across both
	// service and system backups). This bounds API memory and K8s pod CPU.
	sem chan struct{}
	// checkMu runs one restore check at a time (restore_check.go).
	checkMu sync.Mutex
}

// BackupObject is a single restore point returned by ListObjects.
type BackupObject struct {
	Key          string    `json:"key"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"last_modified"`
}

// ─── Per-service backup configs ───────────────────────────────────────────────

type CreateBackupInput struct {
	StorageIntegrationID uuid.UUID
	Schedule             string
	RetentionDays        int
	PathPrefix           string
}

type UpdateBackupInput struct {
	Schedule      *string
	RetentionDays *int
	PathPrefix    *string
	Enabled       *bool
	RestoreChecks *db.RestoreCheckEvery
}

func (s *BackupService) List(ctx context.Context, serviceID uuid.UUID) ([]db.BackupConfig, error) {
	items := make([]db.BackupConfig, 0)
	err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).Find(&items).Error
	return items, err
}

// retentionOrDefault is how long a new config keeps backups when asked for days.
func retentionOrDefault(days int) int {
	if days <= 0 {
		return 30
	}
	return days
}

// keepsLess says whether keeping backups for days instead of current deletes
// some that would have been kept: 0 keeps them all.
func keepsLess(current, days int) bool {
	return days > 0 && (current <= 0 || days < current)
}

// pauses says whether enabled stops a config that has run: its backups go on
// being deleted as they age, with none made to replace them. One that never
// ran has none to lose.
func pauses(wasEnabled, enabled bool, lastBackupAt *time.Time) bool {
	return wasEnabled && !enabled && lastBackupAt != nil
}

// anyKeepsLonger says whether one of a service's configs keeps its backups for
// longer than days. Wherever it writes: another can be the same place.
func anyKeepsLonger(configs []db.BackupConfig, days int) bool {
	return slices.ContainsFunc(configs, func(c db.BackupConfig) bool { return keepsLess(c.RetentionDays, days) })
}

// CreateLosesBackups says whether adding a config deletes backups another of
// the service's keeps.
func (s *BackupService) CreateLosesBackups(ctx context.Context, serviceID uuid.UUID, in CreateBackupInput) (bool, error) {
	configs, err := s.List(ctx, serviceID)
	return anyKeepsLonger(configs, retentionOrDefault(in.RetentionDays)), err
}

// UpdateLosesBackups says whether a change to a config deletes backups that
// would have been kept, or stops making them.
func (s *BackupService) UpdateLosesBackups(ctx context.Context, id, serviceID uuid.UUID, in UpdateBackupInput) (bool, error) {
	configs, err := s.List(ctx, serviceID)
	n := slices.IndexFunc(configs, func(c db.BackupConfig) bool { return c.ID == id })
	if err != nil || n < 0 {
		return false, err
	}
	current := configs[n]
	days := current.RetentionDays
	if in.RetentionDays != nil {
		days = *in.RetentionDays
	}
	moved := in.PathPrefix != nil && *in.PathPrefix != current.PathPrefix
	return keepsLess(current.RetentionDays, days) || moved && anyKeepsLonger(configs, days) ||
		in.Enabled != nil && pauses(current.Enabled, *in.Enabled, current.LastBackupAt), nil
}

func (s *BackupService) Create(ctx context.Context, orgID, serviceID uuid.UUID, in CreateBackupInput) (*db.BackupConfig, error) {
	if err := storageScope.inOrg(ctx, s.db, orgID, &in.StorageIntegrationID, "storage integration"); err != nil {
		return nil, err
	}
	item := &db.BackupConfig{
		ServiceID:            serviceID,
		StorageIntegrationID: in.StorageIntegrationID,
		Schedule:             in.Schedule,
		RetentionDays:        retentionOrDefault(in.RetentionDays),
		PathPrefix:           in.PathPrefix,
		Enabled:              true,
	}
	return item, s.db.WithContext(ctx).Create(item).Error
}

func (s *BackupService) Update(ctx context.Context, id, serviceID uuid.UUID, in UpdateBackupInput) (*db.BackupConfig, error) {
	var item db.BackupConfig
	if err := s.db.WithContext(ctx).Where("id = ? AND service_id = ?", id, serviceID).First(&item).Error; err != nil {
		return nil, err
	}
	updates := map[string]any{}
	if in.Schedule != nil {
		updates["schedule"] = *in.Schedule
	}
	if in.RetentionDays != nil {
		updates["retention_days"] = *in.RetentionDays
	}
	if in.PathPrefix != nil {
		updates["path_prefix"] = *in.PathPrefix
	}
	if in.Enabled != nil {
		updates["enabled"] = *in.Enabled
	}
	if in.RestoreChecks != nil {
		updates["restore_checks"] = *in.RestoreChecks
	}
	if len(updates) > 0 {
		if err := s.db.WithContext(ctx).Model(&item).Updates(updates).Error; err != nil {
			return nil, err
		}
	}
	return &item, nil
}

func (s *BackupService) Delete(ctx context.Context, id, serviceID uuid.UUID) error {
	return s.db.WithContext(ctx).
		Where("id = ? AND service_id = ?", id, serviceID).
		Delete(&db.BackupConfig{}).Error
}

// Trigger marks the backup as pending and fires execBackup in a goroutine.
// The inFlight guard prevents a double-run if the scheduler is also active.
func (s *BackupService) Trigger(ctx context.Context, id, serviceID uuid.UUID) (*db.BackupConfig, error) {
	var item db.BackupConfig
	if err := s.db.WithContext(ctx).Where("id = ? AND service_id = ?", id, serviceID).First(&item).Error; err != nil {
		return nil, err
	}
	// Asked for by a person, so they get the answer now rather than a run that
	// quietly does nothing: a stopped database cannot be dumped.
	var svc db.Service
	if err := s.db.WithContext(ctx).Select("name", "status").First(&svc, "id = ?", serviceID).Error; err == nil &&
		svc.Status == db.ServiceStopped {
		return nil, huma.Error422UnprocessableEntity(
			fmt.Sprintf("%s is stopped, so there is nothing to back up - start it first", svc.Name))
	}
	now := time.Now()
	if err := s.db.WithContext(ctx).Model(&item).Updates(map[string]any{
		"last_backup_status": db.BackupPending,
		"last_backup_at":     now,
	}).Error; err != nil {
		return nil, err
	}

	if _, loaded := s.inFlight.LoadOrStore(item.ID, struct{}{}); !loaded {
		go func() {
			defer s.inFlight.Delete(item.ID)
			s.execBackup(context.Background(), item.ID)
		}()
	}
	return &item, nil
}

// ─── System backup config ─────────────────────────────────────────────────────

type UpsertSystemBackupInput struct {
	StorageIntegrationID uuid.UUID
	Schedule             string
	RetentionDays        int
	PathPrefix           string
	Enabled              bool
}

func (s *BackupService) GetSystem(ctx context.Context, orgID uuid.UUID) (*db.SystemBackupConfig, error) {
	var item db.SystemBackupConfig
	err := s.db.WithContext(ctx).Where("organization_id = ?", orgID).First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &item, err
}

// UpsertSystemLosesBackups is UpdateLosesBackups for the system backup.
func (s *BackupService) UpsertSystemLosesBackups(ctx context.Context, orgID uuid.UUID, in UpsertSystemBackupInput) (bool, error) {
	current, err := s.GetSystem(ctx, orgID)
	if err != nil || current == nil {
		return false, err
	}
	return keepsLess(current.RetentionDays, retentionOrDefault(in.RetentionDays)) ||
		pauses(current.Enabled, in.Enabled, current.LastBackupAt), nil
}

func (s *BackupService) UpsertSystem(ctx context.Context, orgID uuid.UUID, in UpsertSystemBackupInput) (*db.SystemBackupConfig, error) {
	if err := storageScope.inOrg(ctx, s.db, orgID, &in.StorageIntegrationID, "storage integration"); err != nil {
		return nil, err
	}
	retentionDays := retentionOrDefault(in.RetentionDays)

	var item db.SystemBackupConfig
	err := s.db.WithContext(ctx).Where("organization_id = ?", orgID).First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		item = db.SystemBackupConfig{
			OrganizationID:       orgID,
			StorageIntegrationID: in.StorageIntegrationID,
			Schedule:             in.Schedule,
			RetentionDays:        retentionDays,
			PathPrefix:           in.PathPrefix,
			Enabled:              in.Enabled,
		}
		return &item, s.db.WithContext(ctx).Create(&item).Error
	}
	if err != nil {
		return nil, err
	}
	updates := map[string]any{
		"storage_integration_id": in.StorageIntegrationID,
		"schedule":               in.Schedule,
		"retention_days":         retentionDays,
		"path_prefix":            in.PathPrefix,
		"enabled":                in.Enabled,
	}
	return &item, s.db.WithContext(ctx).Model(&item).Updates(updates).Error
}

func (s *BackupService) DeleteSystem(ctx context.Context, orgID uuid.UUID) error {
	return s.db.WithContext(ctx).
		Where("organization_id = ?", orgID).
		Delete(&db.SystemBackupConfig{}).Error
}

// TriggerSystem marks the system backup pending and fires execSystemBackup.
func (s *BackupService) TriggerSystem(ctx context.Context, orgID uuid.UUID) (*db.SystemBackupConfig, error) {
	var item db.SystemBackupConfig
	if err := s.db.WithContext(ctx).Where("organization_id = ?", orgID).First(&item).Error; err != nil {
		return nil, err
	}
	now := time.Now()
	if err := s.db.WithContext(ctx).Model(&item).Updates(map[string]any{
		"last_backup_status": db.BackupPending,
		"last_backup_at":     now,
	}).Error; err != nil {
		return nil, err
	}

	sysKey := "sys:" + item.ID.String()
	if _, loaded := s.inFlight.LoadOrStore(sysKey, struct{}{}); !loaded {
		go func() {
			defer s.inFlight.Delete(sysKey)
			s.execSystemBackup(context.Background(), item.ID)
		}()
	}
	return &item, nil
}

// ─── Scheduler ────────────────────────────────────────────────────────────────

// StartScheduler ticks every minute and runs any backup configs whose cron
// schedule is overdue. Safe to call once at startup in a goroutine.
func (s *BackupService) StartScheduler(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.schedulerTick(ctx)
		}
	}
}

func (s *BackupService) schedulerTick(ctx context.Context) {
	if s.k3s.Upgrading() {
		return // still due once the cluster's upgrade is over
	}
	now := time.Now()

	// ── Per-service backups ──────────────────────────────────────────────────
	var cfgs []db.BackupConfig
	if err := s.db.WithContext(ctx).Where("enabled = true").Find(&cfgs).Error; err != nil {
		log.Printf("backup scheduler: query: %v", err)
		return
	}
	for _, cfg := range cfgs {
		if !isDue(cfg.Schedule, cfg.LastBackupAt, cfg.CreatedAt, now) {
			continue
		}
		if _, loaded := s.inFlight.LoadOrStore(cfg.ID, struct{}{}); loaded {
			continue
		}
		id := cfg.ID
		go func() {
			defer s.inFlight.Delete(id)
			s.execBackup(context.Background(), id)
		}()
	}

	// ── System backups ───────────────────────────────────────────────────────
	var sysCfgs []db.SystemBackupConfig
	if err := s.db.WithContext(ctx).Where("enabled = true").Find(&sysCfgs).Error; err != nil {
		return
	}
	for _, cfg := range sysCfgs {
		if !isDue(cfg.Schedule, cfg.LastBackupAt, cfg.CreatedAt, now) {
			continue
		}
		sysKey := "sys:" + cfg.ID.String()
		if _, loaded := s.inFlight.LoadOrStore(sysKey, struct{}{}); loaded {
			continue
		}
		cfgID := cfg.ID
		go func() {
			defer s.inFlight.Delete(sysKey)
			s.execSystemBackup(context.Background(), cfgID)
		}()
	}
}

// StartRetentionReaper runs once at startup then every 24 hours. It enforces
// retention_days for every backup config regardless of whether a backup ran
// recently - handles changed policies, long-failing configs, and disabled
// configs that still have old objects in S3.
func (s *BackupService) StartRetentionReaper(ctx context.Context) {
	// Short initial delay to let the API finish starting up before hitting S3.
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Minute):
	}

	s.reapAll(ctx)

	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.reapAll(ctx)
		}
	}
}

func (s *BackupService) reapAll(ctx context.Context) {
	// ── Per-service backup configs ───────────────────────────────────────────
	var cfgs []db.BackupConfig
	if err := s.db.WithContext(ctx).
		Preload("StorageIntegration").
		Preload("Service").
		Where("retention_days > 0").
		Find(&cfgs).Error; err != nil {
		log.Printf("retention reaper: query backup_configs: %v", err)
		return
	}
	for _, cfg := range cfgs {
		s3c, err := newS3Client(cfg.StorageIntegration)
		if err != nil {
			log.Printf("retention reaper: s3 client for backup %s: %v", cfg.ID, err)
		} else {
			var dc db.DatabaseConfig
			if err := s.db.WithContext(ctx).Where("service_id = ?", cfg.ServiceID).First(&dc).Error; err != nil {
				log.Printf("retention reaper: db config for backup %s: %v", cfg.ID, err)
			} else {
				purgeOldBackups(ctx, s3c, cfg.StorageIntegration.Bucket,
					backupListPrefix(cfg.PathPrefix, dc.Slug), cfg.RetentionDays)
			}
		}
		// Brief pause between configs to avoid bursting S3 API rate limits.
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}

	// ── System backup configs ────────────────────────────────────────────────
	var sysCfgs []db.SystemBackupConfig
	if err := s.db.WithContext(ctx).
		Preload("StorageIntegration").
		Where("retention_days > 0").
		Find(&sysCfgs).Error; err != nil {
		log.Printf("retention reaper: query system_backup_configs: %v", err)
		return
	}
	for _, cfg := range sysCfgs {
		s3c, err := newS3Client(cfg.StorageIntegration)
		if err != nil {
			log.Printf("retention reaper: s3 client for system backup %s: %v", cfg.ID, err)
		} else {
			purgeOldBackups(ctx, s3c, cfg.StorageIntegration.Bucket,
				backupListPrefix(cfg.PathPrefix, "system"), cfg.RetentionDays)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// ─── Restore ─────────────────────────────────────────────────────────────────

// ListObjects returns all available restore points for a backup config, newest first.
func (s *BackupService) ListObjects(ctx context.Context, id, serviceID uuid.UUID) ([]BackupObject, error) {
	var cfg db.BackupConfig
	if err := s.db.WithContext(ctx).
		Preload("StorageIntegration").
		Where("id = ? AND service_id = ?", id, serviceID).First(&cfg).Error; err != nil {
		return nil, err
	}
	var dc db.DatabaseConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", cfg.ServiceID).First(&dc).Error; err != nil {
		return nil, err
	}
	s3c, err := newS3Client(cfg.StorageIntegration)
	if err != nil {
		return nil, err
	}
	return listBackupObjects(ctx, s3c, cfg.StorageIntegration.Bucket,
		backupListPrefix(cfg.PathPrefix, dc.Slug))
}

// ErrBackupKey is a key that is not one of a backup config's own objects.
var ErrBackupKey = errors.New("not one of this database's backups")

// ownBackup refuses a key outside cfg's own objects: a bucket can hold other
// databases' backups, which a restore or a download through this config must
// never reach.
func (s *BackupService) ownBackup(ctx context.Context, cfg db.BackupConfig, key string) error {
	var dc db.DatabaseConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", cfg.ServiceID).First(&dc).Error; err != nil {
		return err
	}
	if !strings.HasPrefix(key, backupListPrefix(cfg.PathPrefix, dc.Slug)) || strings.Contains(key, "..") {
		return ErrBackupKey
	}
	return nil
}

// DownloadURL is a link that fetches one of a backup config's objects straight
// from storage for a quarter of an hour, named as a file to save. Only the
// config's own objects are linked.
func (s *BackupService) DownloadURL(ctx context.Context, id, serviceID uuid.UUID, key string) (string, error) {
	var cfg db.BackupConfig
	if err := s.db.WithContext(ctx).
		Preload("StorageIntegration").
		Where("id = ? AND service_id = ?", id, serviceID).First(&cfg).Error; err != nil {
		return "", err
	}
	if err := s.ownBackup(ctx, cfg, key); err != nil {
		return "", err
	}
	s3c, err := newS3Client(cfg.StorageIntegration)
	if err != nil {
		return "", err
	}
	params := url.Values{"response-content-disposition": {fmt.Sprintf("attachment; filename=%q", path.Base(key))}}
	u, err := s3c.PresignedGetObject(ctx, cfg.StorageIntegration.Bucket, key, 15*time.Minute, params)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// DeleteObjects removes every backup a config has kept, for a database whose
// data is to go with it. Deleting a database leaves its backups otherwise, as
// what is left to recover it from.
func (s *BackupService) DeleteObjects(ctx context.Context, id, serviceID uuid.UUID) error {
	var cfg db.BackupConfig
	if err := s.db.WithContext(ctx).
		Preload("StorageIntegration").
		Where("id = ? AND service_id = ?", id, serviceID).First(&cfg).Error; err != nil {
		return err
	}
	objs, err := s.ListObjects(ctx, id, serviceID)
	if err != nil {
		return err
	}
	s3c, err := newS3Client(cfg.StorageIntegration)
	if err != nil {
		return err
	}
	for _, o := range objs {
		if err := s3c.RemoveObject(ctx, cfg.StorageIntegration.Bucket, o.Key, minio.RemoveObjectOptions{}); err != nil {
			return fmt.Errorf("remove %s: %w", o.Key, err)
		}
	}
	return nil
}

// Restore asynchronously restores the database from the given S3 key.
// Returns immediately with 202; the restore runs in the background.
func (s *BackupService) Restore(ctx context.Context, id, serviceID uuid.UUID, key string) error {
	// Validate the config exists before accepting.
	var cfg db.BackupConfig
	if err := s.db.WithContext(ctx).Where("id = ? AND service_id = ?", id, serviceID).First(&cfg).Error; err != nil {
		return err
	}
	if err := s.ownBackup(ctx, cfg, key); err != nil {
		return err
	}
	go func() {
		bg := context.Background()
		err := s.execRestore(bg, id, key)
		if err != nil {
			log.Printf("restore %s key=%s: %v", id, key, err)
		} else {
			log.Printf("restore %s key=%s: success", id, key)
		}
		// A restore is the one operation where silence is worst: it either put
		// the data back or it did not, and nothing else reports which.
		s.announceRestore(bg, id, err)
	}()
	return nil
}

// announceRestore reports the outcome of a service restore.
func (s *BackupService) announceRestore(ctx context.Context, cfgID uuid.UUID, err error) {
	if s.notif == nil {
		return
	}
	var cfg db.BackupConfig
	if s.db.WithContext(ctx).Preload("Service.Project").First(&cfg, "id = ?", cfgID).Error != nil {
		return
	}
	event := "restore.success"
	if err != nil {
		event = "restore.failed"
	}
	data := NotificationData{
		ServiceName: cfg.Service.Name,
		ProjectName: cfg.Service.Project.Name,
		Link:        backupsLink(cfg.Service),
	}
	if err != nil {
		data.Error = failureTail(err.Error(), s.notif.serviceSecrets(ctx, cfg.ServiceID))
	}
	s.notif.Dispatch(ctx, cfg.Service.Project.OrganizationID, event, data)
}

func backupsLink(svc db.Service) string {
	return fmt.Sprintf("/projects/%s/services/%s/backups", svc.ProjectID, svc.ID)
}

// ListSystemObjects returns all available restore points for the system backup, newest first.
func (s *BackupService) ListSystemObjects(ctx context.Context, orgID uuid.UUID) ([]BackupObject, error) {
	var cfg db.SystemBackupConfig
	if err := s.db.WithContext(ctx).
		Preload("StorageIntegration").
		Where("organization_id = ?", orgID).First(&cfg).Error; err != nil {
		return nil, err
	}
	s3c, err := newS3Client(cfg.StorageIntegration)
	if err != nil {
		return nil, err
	}
	return listBackupObjects(ctx, s3c, cfg.StorageIntegration.Bucket,
		backupListPrefix(cfg.PathPrefix, "system"))
}

// RestoreSystem asynchronously restores the system database from the given S3 key.
func (s *BackupService) RestoreSystem(ctx context.Context, orgID uuid.UUID, key string) error {
	var cfg db.SystemBackupConfig
	if err := s.db.WithContext(ctx).Where("organization_id = ?", orgID).First(&cfg).Error; err != nil {
		return err
	}
	go func() {
		bg := context.Background()
		err := s.execSystemRestore(bg, cfg.ID, key)
		if err != nil {
			log.Printf("system-restore org=%s key=%s: %v", orgID, key, err)
		} else {
			log.Printf("system-restore org=%s key=%s: success", orgID, key)
		}
		if s.notif != nil {
			event := "restore.success"
			if err != nil {
				event = "restore.failed"
			}
			data := NotificationData{Detail: "System restore of this server's own database", Link: "/settings"}
			if err != nil {
				data.Error = failureTail(err.Error(), nil)
			}
			s.notif.Dispatch(bg, orgID, event, data)
		}
	}()
	return nil
}

// isDue returns true if the cron schedule is overdue relative to the last run
// (or the config's creation time if it has never run).
func isDue(schedule string, lastAt *time.Time, createdAt time.Time, now time.Time) bool {
	sched, err := cronparser.ParseStandard(schedule)
	if err != nil {
		log.Printf("backup scheduler: invalid schedule %q: %v", schedule, err)
		return false
	}
	ref := createdAt
	if lastAt != nil {
		ref = *lastAt
	}
	return now.After(sched.Next(ref))
}
