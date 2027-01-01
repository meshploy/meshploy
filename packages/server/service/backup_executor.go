package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	minio "github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ─── S3 helpers ───────────────────────────────────────────────────────────────

func newS3Client(sto db.StorageIntegration) (*minio.Client, error) {
	endpoint := sto.Endpoint
	secure := true
	if endpoint == "" {
		endpoint = "s3.amazonaws.com"
	} else if after, ok := strings.CutPrefix(endpoint, "http://"); ok {
		endpoint = after
		secure = false
	} else {
		endpoint, _ = strings.CutPrefix(endpoint, "https://")
	}
	return minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(string(sto.AccessKeyID), string(sto.SecretAccessKey), ""),
		Secure: secure,
		Region: sto.Region,
	})
}

func uploadToS3(ctx context.Context, client *minio.Client, bucket, key string, r io.Reader) error {
	// -1 size triggers streaming multipart upload. PartSize is capped at 16 MB
	// (down from minio's 128 MB default) so concurrent uploads don't exhaust
	// the API container's memory.
	_, err := client.PutObject(ctx, bucket, key, r, -1, minio.PutObjectOptions{
		ContentType: "application/gzip",
		PartSize:    16 * 1024 * 1024,
	})
	return err
}

func purgeOldBackups(ctx context.Context, client *minio.Client, bucket, listPrefix string, retentionDays int) {
	if retentionDays <= 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -retentionDays)

	for obj := range client.ListObjects(ctx, bucket, minio.ListObjectsOptions{
		Prefix:    listPrefix,
		Recursive: true,
	}) {
		if obj.Err != nil {
			log.Printf("backup retention: list: %v", obj.Err)
			continue
		}
		if obj.LastModified.Before(cutoff) {
			if err := client.RemoveObject(ctx, bucket, obj.Key, minio.RemoveObjectOptions{}); err != nil {
				log.Printf("backup retention: remove %s: %v", obj.Key, err)
			} else {
				log.Printf("backup retention: removed %s (age %s)", obj.Key, time.Since(obj.LastModified).Round(time.Hour))
			}
		}
	}
}

// backupKey builds the S3 object key for a backup file.
// Format: {prefix}/{name}/{timestamp}{ext}   (prefix omitted when empty)
func backupKey(pathPrefix, name string, t time.Time, ext string) string {
	ts := t.UTC().Format("2006-01-02T15-04-05")
	base := fmt.Sprintf("%s/%s%s", name, ts, ext)
	if pathPrefix != "" {
		return strings.TrimSuffix(pathPrefix, "/") + "/" + base
	}
	return base
}

// backupListPrefix returns the S3 prefix used to list all objects for a given
// backup config, so retention can purge only the relevant objects.
func backupListPrefix(pathPrefix, name string) string {
	if pathPrefix != "" {
		return strings.TrimSuffix(pathPrefix, "/") + "/" + name + "/"
	}
	return name + "/"
}

// ─── DB status helpers ────────────────────────────────────────────────────────

func (s *BackupService) markStart(ctx context.Context, id uuid.UUID) {
	now := time.Now()
	s.db.WithContext(ctx).Model(&db.BackupConfig{}).Where("id = ?", id).Updates(map[string]any{
		"last_backup_status": db.BackupRunning,
		"last_backup_at":     now,
	})
}

// markSkipped records a run that had nothing to do. It moves last_backup_at on
// like any other run, so the schedule goes to its next occurrence rather than
// staying due and skipping again every minute.
//
// It tells the operator once. A database stopped and forgotten would otherwise
// go unbacked-up in silence, and a nightly reminder that nothing happened is
// how people learn to ignore the notifications that matter - so the notice is
// sent on the first skip after a run that did something, and not again until
// the database has run a backup since.
func (s *BackupService) markSkipped(ctx context.Context, cfg *db.BackupConfig) {
	first := firstSkip(cfg.LastBackupStatus)
	now := time.Now()
	s.db.WithContext(ctx).Model(&db.BackupConfig{}).Where("id = ?", cfg.ID).Updates(map[string]any{
		"last_backup_status": db.BackupSkipped,
		"last_backup_at":     now,
	})
	if first && s.notif != nil {
		s.notif.Dispatch(ctx, cfg.Service.Project.OrganizationID, "backup.skipped", NotificationData{
			ServiceName: cfg.Service.Name,
			ProjectName: cfg.Service.Project.Name,
			Link:        backupsLink(cfg.Service),
		})
	}
}

// firstSkip reports whether this skipped run is the one worth telling the
// operator about: the first since a run that did something. A database that
// stays stopped goes on skipping quietly, and one started and stopped again
// gets a fresh notice, because by then the silence means something new.
func firstSkip(previous *db.BackupStatus) bool {
	return previous == nil || *previous != db.BackupSkipped
}

func (s *BackupService) markEnd(ctx context.Context, id uuid.UUID, status db.BackupStatus) {
	s.db.WithContext(ctx).Model(&db.BackupConfig{}).Where("id = ?", id).
		Update("last_backup_status", status)
	if s.notif != nil && (status == db.BackupSuccess || status == db.BackupFailed) {
		var cfg db.BackupConfig
		if s.db.WithContext(ctx).Preload("Service.Project").First(&cfg, "id = ?", id).Error == nil {
			event := "backup.failed"
			if status == db.BackupSuccess {
				event = "backup.success"
			}
			s.notif.Dispatch(ctx, cfg.Service.Project.OrganizationID, event, NotificationData{
				ServiceName: cfg.Service.Name,
				ProjectName: cfg.Service.Project.Name,
				Link:        backupsLink(cfg.Service),
			})
		}
	}
}

func (s *BackupService) markSysStart(ctx context.Context, id uuid.UUID) {
	now := time.Now()
	s.db.WithContext(ctx).Model(&db.SystemBackupConfig{}).Where("id = ?", id).Updates(map[string]any{
		"last_backup_status": db.BackupRunning,
		"last_backup_at":     now,
	})
}

func (s *BackupService) markSysEnd(ctx context.Context, id uuid.UUID, status db.BackupStatus) {
	s.db.WithContext(ctx).Model(&db.SystemBackupConfig{}).Where("id = ?", id).
		Update("last_backup_status", status)
	if s.notif != nil && (status == db.BackupSuccess || status == db.BackupFailed) {
		var cfg db.SystemBackupConfig
		if s.db.WithContext(ctx).First(&cfg, "id = ?", id).Error == nil {
			event := "backup.failed"
			if status == db.BackupSuccess {
				event = "backup.success"
			}
			s.notif.Dispatch(ctx, cfg.OrganizationID, event, NotificationData{
				Detail: "System backup of this server's own database",
				Link:   "/settings",
			})
		}
	}
}

// ─── Dump command builder ─────────────────────────────────────────────────────

// shellEsc single-quote-escapes a value for safe embedding in a sh -c string.
func shellEsc(s string) string {
	return strings.ReplaceAll(s, "'", `'"'"'`)
}

// dumpCmd returns the shell command to dump the database and write gzipped output
// to stdout. The command runs inside the existing DB pod (which has the dump tools).
// Returns an error for engines that are not yet supported.
func dumpCmd(engine db.DatabaseEngine, dbUser, dbName, dbPass string) ([]string, error) {
	u, n, p := shellEsc(dbUser), shellEsc(dbName), shellEsc(dbPass)
	switch engine {
	case db.DatabasePostgres:
		return []string{"sh", "-c", fmt.Sprintf(
			"PGPASSWORD='%s' pg_dump -U '%s' -d '%s' | gzip", p, u, n,
		)}, nil

	case db.DatabaseMySQL:
		return []string{"sh", "-c", fmt.Sprintf(
			"mysqldump -u '%s' -p'%s' '%s' | gzip", u, p, n,
		)}, nil

	case db.DatabaseMongoDB:
		// mongodump --archive writes a binary archive stream to stdout.
		return []string{"sh", "-c", fmt.Sprintf(
			"mongodump --authenticationDatabase admin -u '%s' -p '%s' -d '%s' --archive --gzip", u, p, n,
		)}, nil

	case db.DatabaseRedis, db.DatabaseDragonfly:
		// The snapshot goes to a file first and is sent only if it is one:
		// piped straight into gzip, a failed run sent its error text as the
		// backup and still exited 0. Redis hands a replica its snapshot
		// (--rdb); Dragonfly has no SYNC for that and saves one in Redis's
		// format on request instead.
		snap := redisDataDir + "/meshploy-backup.rdb"
		take := "redis-cli --rdb '" + snap + "' >/dev/null"
		if engine == db.DatabaseDragonfly {
			take = "redis-cli save rdb meshploy-backup >/dev/null"
		}
		return []string{"sh", "-c", fmt.Sprintf(
			"%[1]srm -f '%[2]s'; %[3]s && [ \"$(head -c 5 '%[2]s')\" = REDIS ] && gzip -c '%[2]s'; rc=$?; rm -f '%[2]s'; exit $rc",
			redisAuth(dbPass), snap, take,
		)}, nil

	case db.DatabaseClickHouse:
		// ClickHouse has no dump tool that keeps its engines, views and
		// dictionaries, so its own BACKUP writes the database as one zip to
		// the server's backups folder (allowed by the image's default
		// config), which is streamed out and removed. The database is kept
		// in the backup as clickHouseBackupDB, so the zip restores into a
		// database of any name.
		f := clickHouseBackupFile()
		path := clickHouseBackupDir + "/" + f
		q := fmt.Sprintf("BACKUP DATABASE %s AS %s TO File('%s')", chIdent(dbName), clickHouseBackupDB, f)
		return []string{"sh", "-c", fmt.Sprintf(
			"%s; clickhouse-client -u '%s' --password '%s' -q '%s' >/dev/null && cat '%s'; rc=$?; rm -f '%s'; exit $rc",
			clickHouseSweep, u, p, shellEsc(q), path, path,
		)}, nil

	default:
		return nil, fmt.Errorf("unsupported engine for automated backup: %s", engine)
	}
}

// redisAuth signs in every redis-cli a script runs after it: redis-cli reads
// the password from its environment, so it is not in the process list and
// draws no warning.
func redisAuth(pass string) string {
	if pass == "" {
		return ""
	}
	return "export REDISCLI_AUTH='" + shellEsc(pass) + "'; "
}

// redisDataDir is where Redis and Dragonfly keep their snapshots: the
// volume Meshploy mounts, their working directory.
var redisDataDir = dbDataPath(db.DatabaseRedis)

// redisRestoreScript checks the snapshot read from stdin, puts it where the
// server loads one from, and stops the server without saving, so its
// container restarts and loads it. Neither engine loads a snapshot while it
// runs. The stop is left to a child that outlives the script, so the exec
// that ran it ends cleanly before the server goes.
func redisRestoreScript(engine db.DatabaseEngine, pass string) string {
	f := redisDataDir + "/meshploy-restore.rdb"
	place := `[ "$(redis-cli config get appendonly | tail -1)" = no ] || { rm -f '` + f + `'; echo "the append-only file is on, and it would be loaded instead of the snapshot" >&2; exit 1; }; ` +
		// Its own saves would write over the snapshot before the restart.
		`redis-cli config set save "" >/dev/null && ` +
		`while redis-cli info persistence | grep -q 'rdb_bgsave_in_progress:1'; do sleep 1; done && ` +
		`mv '` + f + `' "$(redis-cli config get dir | tail -1)/$(redis-cli config get dbfilename | tail -1)"`
	if engine == db.DatabaseDragonfly {
		// Dragonfly loads the newest dump-* snapshot, so the restored one is
		// the only one left.
		place = `while redis-cli info persistence | grep -q '^saving:1'; do sleep 1; done && ` +
			`rm -f '` + redisDataDir + `'/dump-* && ` +
			`mv '` + f + `' "` + redisDataDir + `/dump-$(date -u +%Y-%m-%dT%H:%M:%S).rdb"`
	}
	return redisAuth(pass) +
		`gunzip > '` + f + `' && [ "$(head -c 5 '` + f + `')" = REDIS ] || { rm -f '` + f + `'; echo "this backup holds no snapshot" >&2; exit 1; }; ` +
		place + ` || exit 1; ` +
		`nohup sh -c 'sleep 1; redis-cli shutdown nosave' >/dev/null 2>&1 &`
}

// clickHouseBackupDir is where ClickHouse's File() backups live: the
// "backups" folder its default config allows, under its data path.
var clickHouseBackupDir = dbDataPath(db.DatabaseClickHouse) + "/backups"

// clickHouseBackupDB is the name a ClickHouse database has inside its backup.
const clickHouseBackupDB = "backup"

// clickHouseSweep removes backup files a run left behind when its pod or the
// API stopped mid-way, so they do not fill the database's volume. A day is
// longer than any run.
var clickHouseSweep = "find '" + clickHouseBackupDir + "' -maxdepth 1 -name 'meshploy-*.zip' -mmin +1440 -delete 2>/dev/null"

// clickHouseBackupFile names one run's file in the backups folder.
func clickHouseBackupFile() string {
	return fmt.Sprintf("meshploy-%d.zip", time.Now().UnixNano())
}

// chIdent quotes a ClickHouse identifier.
func chIdent(name string) string {
	return "`" + strings.NewReplacer(`\`, `\\`, "`", "\\`").Replace(name) + "`"
}

// ─── Service DB backup ────────────────────────────────────────────────────────

// execBackup runs the full backup pipeline for a per-service BackupConfig.
// It is safe to call concurrently; the inFlight guard in backup.go prevents
// duplicate executions for the same config ID. The semaphore caps total
// concurrent backups across the entire service.
func (s *BackupService) execBackup(ctx context.Context, cfgID uuid.UUID) {
	defer s.k3s.BackingUp()()
	s.sem <- struct{}{}
	defer func() { <-s.sem }()
	// 1. Load config with all needed associations.
	var cfg db.BackupConfig
	if err := s.db.WithContext(ctx).
		Preload("Service.Project").
		Preload("StorageIntegration").
		First(&cfg, "id = ?", cfgID).Error; err != nil {
		log.Printf("backup %s: load config: %v", cfgID, err)
		return
	}
	if !cfg.Enabled {
		return
	}
	// A stopped database has nothing to dump, and stopping it was an
	// operator's choice: the run is recorded as skipped, not failed, and the
	// schedule moves on.
	if cfg.Service.Status == db.ServiceStopped {
		log.Printf("backup %s: %s is stopped, nothing to back up", cfgID, cfg.Service.Name)
		s.markSkipped(ctx, &cfg)
		return
	}

	// 2. Load DatabaseConfig (1:1 with Service, separate preload to avoid deep nesting).
	var dc db.DatabaseConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", cfg.ServiceID).First(&dc).Error; err != nil {
		log.Printf("backup %s: load database config: %v", cfgID, err)
		s.markEnd(ctx, cfgID, db.BackupFailed)
		return
	}

	s.markStart(ctx, cfgID)
	log.Printf("backup %s: starting (%s %s)", cfgID, dc.Engine, dc.DBName)

	// 3. Build dump command.
	cmd, err := dumpCmd(dc.Engine, dc.DBUser, dc.DBName, string(dc.DBPassword))
	if err != nil {
		log.Printf("backup %s: %v", cfgID, err)
		s.markEnd(ctx, cfgID, db.BackupFailed)
		return
	}

	// 4. K8s must be available to exec into the pod.
	if s.k8s == nil {
		log.Printf("backup %s: kubernetes not available", cfgID)
		s.markEnd(ctx, cfgID, db.BackupFailed)
		return
	}

	// 5. Find a running pod for this DB deployment.
	podName, err := appk8s.FindRunningPod(ctx, s.k8s, cfg.Service.Project.Slug, dc.Slug)
	if err != nil {
		log.Printf("backup %s: find pod: %v", cfgID, err)
		s.markEnd(ctx, cfgID, db.BackupFailed)
		return
	}

	// 6. Execute the dump command inside the pod; stream stdout back.
	// The container name equals the DB slug (set by ApplyDatabaseDeployment).
	reader, err := appk8s.ExecDumpCommand(ctx, s.k8s, s.cluster.RestConfig(),
		cfg.Service.Project.Slug, podName, dc.Slug, cmd)
	if err != nil {
		log.Printf("backup %s: exec dump: %v", cfgID, err)
		s.markEnd(ctx, cfgID, db.BackupFailed)
		return
	}
	defer reader.Close()

	// 7. Stream the dump directly into S3 (no temp file).
	s3c, err := newS3Client(cfg.StorageIntegration)
	if err != nil {
		log.Printf("backup %s: s3 client: %v", cfgID, err)
		s.markEnd(ctx, cfgID, db.BackupFailed)
		return
	}

	ext := ".sql.gz"
	switch dc.Engine {
	case db.DatabaseMongoDB:
		ext = ".dump.gz"
	case db.DatabaseClickHouse:
		ext = ".zip"
	case db.DatabaseRedis, db.DatabaseDragonfly:
		ext = ".rdb.gz"
	}
	key := backupKey(cfg.PathPrefix, dc.Slug, time.Now(), ext)
	if err := uploadToS3(ctx, s3c, cfg.StorageIntegration.Bucket, key, reader); err != nil {
		log.Printf("backup %s: upload: %v", cfgID, err)
		s.markEnd(ctx, cfgID, db.BackupFailed)
		return
	}

	s.markEnd(ctx, cfgID, db.BackupSuccess)
	log.Printf("backup %s: success, key=%s", cfgID, key)

	// 8. Enforce retention: delete objects older than retention_days.
	purgeOldBackups(ctx, s3c, cfg.StorageIntegration.Bucket,
		backupListPrefix(cfg.PathPrefix, dc.Slug), cfg.RetentionDays)
}

// ─── Restore helpers ─────────────────────────────────────────────────────────

// restoreCmd returns the shell command to restore a gzipped dump read from stdin.
func restoreCmd(engine db.DatabaseEngine, dbUser, dbName, dbPass string) ([]string, error) {
	u, n, p := shellEsc(dbUser), shellEsc(dbName), shellEsc(dbPass)
	switch engine {
	case db.DatabasePostgres:
		return []string{"sh", "-c", fmt.Sprintf(
			"gunzip | PGPASSWORD='%s' psql -U '%s' -d '%s'", p, u, n,
		)}, nil
	case db.DatabaseMySQL:
		return []string{"sh", "-c", fmt.Sprintf(
			"gunzip | mysql -u '%s' -p'%s' '%s'", u, p, n,
		)}, nil
	case db.DatabaseMongoDB:
		// mongorestore --archive --gzip reads a gzipped archive from stdin.
		return []string{"sh", "-c", fmt.Sprintf(
			"mongorestore --authenticationDatabase admin -u '%s' -p '%s' -d '%s' --archive --gzip", u, p, n,
		)}, nil
	case db.DatabaseClickHouse:
		// The zip is written to the backups folder and restored first into a
		// scratch database, which proves it restores before the live one is
		// touched. Then the live database is dropped and restored from the
		// same file. Renaming the scratch database over it would be quicker,
		// but its views would keep reading the scratch name.
		f := clickHouseBackupFile()
		path := clickHouseBackupDir + "/" + f
		scratch := dbName + "_meshploy_restore"
		client := fmt.Sprintf("clickhouse-client -u '%s' --password '%s' -q", u, p)
		run := func(q string) string { return client + " '" + shellEsc(q) + "'" }
		from := fmt.Sprintf("FROM File('%s')", f)
		// A database that has never been backed up has no backups folder
		// yet: a new level's own copy, or a restore check's scratch copy.
		// The server writes there too, so it is made the data folder's.
		dir := "mkdir -p '" + clickHouseBackupDir + "' && chown \"$(stat -c %u:%g '" + dbDataPath(db.DatabaseClickHouse) + "')\" '" + clickHouseBackupDir + "'"
		steps := []string{
			dir,
			"cat > '" + path + "'",
			run("DROP DATABASE IF EXISTS " + chIdent(scratch) + " SYNC"),
			run(fmt.Sprintf("RESTORE DATABASE %s AS %s %s", clickHouseBackupDB, chIdent(scratch), from)),
			run("DROP DATABASE " + chIdent(scratch) + " SYNC"),
			run("DROP DATABASE IF EXISTS " + chIdent(dbName) + " SYNC"),
			run(fmt.Sprintf("RESTORE DATABASE %s AS %s %s", clickHouseBackupDB, chIdent(dbName), from)),
		}
		return []string{"sh", "-c", fmt.Sprintf(
			"%s; %s; rc=$?; rm -f '%s'; exit $rc",
			clickHouseSweep, strings.Join(steps, " && "), path,
		)}, nil
	case db.DatabaseRedis, db.DatabaseDragonfly:
		return []string{"sh", "-c", redisRestoreScript(engine, dbPass)}, nil
	default:
		return nil, fmt.Errorf("restore not supported for engine: %s", engine)
	}
}

// listBackupObjects lists all objects under listPrefix, sorted newest first.
func listBackupObjects(ctx context.Context, client *minio.Client, bucket, listPrefix string) ([]BackupObject, error) {
	var objs []BackupObject
	for obj := range client.ListObjects(ctx, bucket, minio.ListObjectsOptions{
		Prefix:    listPrefix,
		Recursive: true,
	}) {
		if obj.Err != nil {
			return nil, obj.Err
		}
		objs = append(objs, BackupObject{
			Key:          obj.Key,
			Size:         obj.Size,
			LastModified: obj.LastModified,
		})
	}
	sort.Slice(objs, func(i, j int) bool {
		return objs[i].LastModified.After(objs[j].LastModified)
	})
	return objs, nil
}

func (s *BackupService) execRestore(ctx context.Context, cfgID uuid.UUID, key string) error {
	var cfg db.BackupConfig
	if err := s.db.WithContext(ctx).
		Preload("Service.Project").
		Preload("StorageIntegration").
		First(&cfg, "id = ?", cfgID).Error; err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	return s.restoreObject(ctx, cfg.StorageIntegration, key, cfg.Service)
}

// RestoreInto restores a backup one database took into another database of the
// same engine: how an environment level's own database starts as a clone of
// the one above. The object is read with the source's storage integration and
// written with the target's credentials, in the target's namespace. Runs to
// completion; the caller decides whether to wait.
func (s *BackupService) RestoreInto(ctx context.Context, sourceCfgID uuid.UUID, key string, targetServiceID uuid.UUID) error {
	var cfg db.BackupConfig
	if err := s.db.WithContext(ctx).Preload("StorageIntegration").First(&cfg, "id = ?", sourceCfgID).Error; err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	if err := s.ownBackup(ctx, cfg, key); err != nil {
		return err
	}
	var target db.Service
	if err := s.db.WithContext(ctx).Preload("Project").First(&target, "id = ?", targetServiceID).Error; err != nil {
		return fmt.Errorf("load target: %w", err)
	}
	return s.restoreObject(ctx, cfg.StorageIntegration, key, target)
}

// LatestBackup is the newest backup a database has, and the config that took
// it: what a clone restores. It fails when there is none, so a clone is
// refused rather than started with nothing to restore.
func (s *BackupService) LatestBackup(ctx context.Context, serviceID uuid.UUID) (uuid.UUID, BackupObject, error) {
	var cfgs []db.BackupConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).Find(&cfgs).Error; err != nil {
		return uuid.Nil, BackupObject{}, err
	}
	var bestCfg uuid.UUID
	var best BackupObject
	for _, c := range cfgs {
		objs, err := s.ListObjects(ctx, c.ID, serviceID)
		if err != nil || len(objs) == 0 {
			continue
		}
		if bestCfg == uuid.Nil || objs[0].LastModified.After(best.LastModified) {
			bestCfg, best = c.ID, objs[0]
		}
	}
	if bestCfg == uuid.Nil {
		return uuid.Nil, BackupObject{}, ErrNoBackup
	}
	return bestCfg, best, nil
}

// ErrNoBackup is returned when a database has no backup to restore from.
var ErrNoBackup = errors.New("this database has no backup yet")

// restoreObject streams a backup object into target's running database pod.
func (s *BackupService) restoreObject(ctx context.Context, storage db.StorageIntegration, key string, target db.Service) error {
	defer s.k3s.BackingUp()()
	var dc db.DatabaseConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", target.ID).First(&dc).Error; err != nil {
		return fmt.Errorf("load database config: %w", err)
	}

	cmd, err := restoreCmd(dc.Engine, dc.DBUser, dc.DBName, string(dc.DBPassword))
	if err != nil {
		return err
	}

	s3c, err := newS3Client(storage)
	if err != nil {
		return fmt.Errorf("s3 client: %w", err)
	}

	obj, err := s3c.GetObject(ctx, storage.Bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return fmt.Errorf("get object: %w", err)
	}
	defer obj.Close()

	if s.k8s == nil {
		return fmt.Errorf("kubernetes not available")
	}

	podName, err := appk8s.FindRunningPod(ctx, s.k8s, target.Project.Slug, dc.Slug)
	if err != nil {
		return fmt.Errorf("find pod: %w", err)
	}

	restarts := s.containerRestarts(ctx, target.Project.Slug, podName, dc.Slug)
	if err := appk8s.ExecRestoreCommand(ctx, s.k8s, s.cluster.RestConfig(),
		target.Project.Slug, podName, dc.Slug, cmd, obj); err != nil {
		return err
	}
	if dc.Engine == db.DatabaseRedis || dc.Engine == db.DatabaseDragonfly {
		return s.awaitRedisReload(ctx, target.Project.Slug, podName, dc.Slug, string(dc.DBPassword), restarts)
	}
	return nil
}

// containerRestarts is how many times a database's container has restarted,
// or -1 when it cannot be read.
func (s *BackupService) containerRestarts(ctx context.Context, namespace, podName, container string) int32 {
	pod, err := s.k8s.CoreV1().Pods(namespace).Get(ctx, podName, metav1.GetOptions{})
	if err != nil {
		return -1
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name == container {
			return cs.RestartCount
		}
	}
	return -1
}

// awaitRedisReload waits for a Redis or Dragonfly restore to take: its
// container restarted after the restore stopped the server, and the server
// answering again, which it does only once the snapshot is loaded. Until
// then a restore that reported success could still be serving the old data.
func (s *BackupService) awaitRedisReload(ctx context.Context, namespace, podName, container, pass string, before int32) error {
	ping := []string{"sh", "-c", redisAuth(pass) + "redis-cli ping"}
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
		if before >= 0 && s.containerRestarts(ctx, namespace, podName, container) <= before {
			continue
		}
		r, err := appk8s.ExecDumpCommand(ctx, s.k8s, s.cluster.RestConfig(), namespace, podName, container, ping)
		if err != nil {
			continue
		}
		out, err := io.ReadAll(r)
		r.Close()
		if err == nil && strings.TrimSpace(string(out)) == "PONG" {
			return nil
		}
	}
	return fmt.Errorf("the snapshot was put in place, but the database did not come back within 3 minutes")
}

func (s *BackupService) execSystemRestore(ctx context.Context, cfgID uuid.UUID, key string) error {
	defer s.k3s.BackingUp()()
	var cfg db.SystemBackupConfig
	if err := s.db.WithContext(ctx).
		Preload("StorageIntegration").
		First(&cfg, "id = ?", cfgID).Error; err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	if s.cfg == nil || s.cfg.DatabaseURL == "" {
		return fmt.Errorf("DATABASE_URL not set")
	}

	s3c, err := newS3Client(cfg.StorageIntegration)
	if err != nil {
		return fmt.Errorf("s3 client: %w", err)
	}

	obj, err := s3c.GetObject(ctx, cfg.StorageIntegration.Bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return fmt.Errorf("get object: %w", err)
	}
	defer obj.Close()

	safeURL := shellEsc(s.cfg.DatabaseURL)
	shellCmd := exec.CommandContext(ctx, "sh", "-c", fmt.Sprintf("gunzip | psql '%s'", safeURL))
	shellCmd.Stdin = obj
	var stderrBuf bytes.Buffer
	shellCmd.Stderr = &stderrBuf

	if err := shellCmd.Run(); err != nil {
		return fmt.Errorf("%w; stderr=%s", err, stderrBuf.String())
	}
	return nil
}

// ─── System backup ────────────────────────────────────────────────────────────

// execSystemBackup dumps Meshploy's own PostgreSQL database using pg_dump from
// within the API process. Acquires the shared semaphore before running.
// within the API process. This requires postgresql-client in the runtime image
// (see apps/api/Dockerfile). The DATABASE_URL is used directly, so the dump
// connects through the same network path the API uses.
func (s *BackupService) execSystemBackup(ctx context.Context, cfgID uuid.UUID) {
	defer s.k3s.BackingUp()()
	s.sem <- struct{}{}
	defer func() { <-s.sem }()

	var cfg db.SystemBackupConfig
	if err := s.db.WithContext(ctx).
		Preload("StorageIntegration").
		First(&cfg, "id = ?", cfgID).Error; err != nil {
		log.Printf("system-backup %s: load: %v", cfgID, err)
		return
	}
	if !cfg.Enabled {
		return
	}
	if s.cfg == nil || s.cfg.DatabaseURL == "" {
		log.Printf("system-backup %s: DATABASE_URL not set", cfgID)
		return
	}

	s.markSysStart(ctx, cfgID)
	log.Printf("system-backup %s: starting", cfgID)

	// Build the shell command: pg_dump <url> | gzip, streaming stdout to the pipe.
	safeURL := shellEsc(s.cfg.DatabaseURL)
	pr, pw := io.Pipe()

	shellCmd := exec.CommandContext(ctx, "sh", "-c", fmt.Sprintf("pg_dump '%s' | gzip", safeURL))
	shellCmd.Stdout = pw
	var stderrBuf bytes.Buffer
	shellCmd.Stderr = &stderrBuf

	go func() {
		if runErr := shellCmd.Run(); runErr != nil {
			pw.CloseWithError(fmt.Errorf("%w; stderr=%s", runErr, stderrBuf.String()))
		} else {
			pw.Close()
		}
	}()

	s3c, err := newS3Client(cfg.StorageIntegration)
	if err != nil {
		log.Printf("system-backup %s: s3 client: %v", cfgID, err)
		s.markSysEnd(ctx, cfgID, db.BackupFailed)
		pr.Close()
		return
	}

	key := backupKey(cfg.PathPrefix, "system", time.Now(), ".sql.gz")
	if err := uploadToS3(ctx, s3c, cfg.StorageIntegration.Bucket, key, pr); err != nil {
		log.Printf("system-backup %s: upload: %v", cfgID, err)
		s.markSysEnd(ctx, cfgID, db.BackupFailed)
		return
	}

	s.markSysEnd(ctx, cfgID, db.BackupSuccess)
	log.Printf("system-backup %s: success, key=%s", cfgID, key)

	purgeOldBackups(ctx, s3c, cfg.StorageIntegration.Bucket,
		backupListPrefix(cfg.PathPrefix, "system"), cfg.RetentionDays)
}
