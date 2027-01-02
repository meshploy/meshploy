package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"github.com/minio/minio-go/v7"
)

// Restore checks: a backup proved by restoring it. The newest backup of a
// database is restored into a scratch copy of the database (its image, a
// password of its own, storage that goes with it), the copy is counted, and
// it is thrown away. A database's backups are checked after a scheduled
// backup, at most once a day or once a week as its backup config says (or
// not at all), and whenever someone asks; a failed check is announced, as a
// failed backup is. The copy is capped (appk8s.ScratchResources), so a check
// takes longer rather than taking a node's CPU from what runs there.

const (
	// restoreCheckDaily and restoreCheckWeekly are the least time between two
	// scheduled checks of one database, a few hours short of a day or a week
	// so a backup taken at the same hour each time is checked each time.
	restoreCheckDaily  = 20 * time.Hour
	restoreCheckWeekly = 7*24*time.Hour - 4*time.Hour
	// restoreCheckKept is how many checks a database keeps.
	restoreCheckKept = 60
	// restoreCheckTook bounds one check, the copy's start included.
	restoreCheckTook = 90 * time.Minute
	// scratchMinDisk and scratchMaxDisk bound what a copy may write; within
	// them it may write 20 times its compressed backup.
	scratchMinDisk = int64(2) << 30
	scratchMaxDisk = int64(200) << 30
)

// ErrCheckRunning is returned when a database's restore check is already
// running.
var ErrCheckRunning = errors.New("a restore check of this database is already running")

// RestoreChecks are a database's checks, newest first.
func (s *BackupService) RestoreChecks(ctx context.Context, serviceID uuid.UUID, limit int) ([]db.RestoreCheck, error) {
	var out []db.RestoreCheck
	err := s.db.WithContext(ctx).Where("service_id = ?", serviceID).Order("started_at DESC").Limit(limit).Find(&out).Error
	return out, err
}

// CheckRestore starts a check of a backup config's newest backup, now.
func (s *BackupService) CheckRestore(ctx context.Context, id, serviceID uuid.UUID) (*db.RestoreCheck, error) {
	var cfg db.BackupConfig
	if err := s.db.WithContext(ctx).Where("id = ? AND service_id = ?", id, serviceID).First(&cfg).Error; err != nil {
		return nil, err
	}
	if s.k8s == nil {
		return nil, fmt.Errorf("kubernetes not available")
	}
	var running int64
	s.db.WithContext(ctx).Model(&db.RestoreCheck{}).Where("backup_config_id = ? AND status = ?", id, db.RestoreCheckRunning).Count(&running)
	if running > 0 {
		return nil, ErrCheckRunning
	}
	check := &db.RestoreCheck{BackupConfigID: id, ServiceID: serviceID, Manual: true, Status: db.RestoreCheckRunning, StartedAt: time.Now()}
	if err := s.db.WithContext(ctx).Create(check).Error; err != nil {
		return nil, err
	}
	go s.runRestoreCheck(context.Background(), check)
	return check, nil
}

// StartRestoreChecks checks the backups that are due every ten minutes,
// until ctx ends: one at a time, so checks never compete for a node.
func (s *BackupService) StartRestoreChecks(ctx context.Context) {
	if s.k8s == nil {
		return
	}
	// A check the API was running when it stopped never ends on its own.
	s.db.WithContext(ctx).Model(&db.RestoreCheck{}).Where("status = ?", db.RestoreCheckRunning).
		Updates(map[string]any{"status": db.RestoreCheckFailed, "finished_at": time.Now(), "error": "Meshploy restarted during the check"})
	for {
		// The first round waits a little, so an API that just started has
		// its own work done before a copy is started.
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Minute):
		}
		appk8s.SweepScratchDatabases(ctx, s.k8s, restoreCheckTook+30*time.Minute)
		for _, cfg := range s.dueRestoreChecks(ctx, time.Now()) {
			check := &db.RestoreCheck{BackupConfigID: cfg.ID, ServiceID: cfg.ServiceID, Status: db.RestoreCheckRunning, StartedAt: time.Now()}
			if err := s.db.WithContext(ctx).Create(check).Error; err != nil {
				log.Printf("restore check %s: %v", cfg.ID, err)
				continue
			}
			s.runRestoreCheck(ctx, check)
		}
	}
}

// dueRestoreChecks are the backup configs whose newest backup is newer than
// their last check, and whose last check is a day or a week old.
func (s *BackupService) dueRestoreChecks(ctx context.Context, now time.Time) []db.BackupConfig {
	var cfgs []db.BackupConfig
	if err := s.db.WithContext(ctx).Where("enabled AND last_backup_status = ? AND last_backup_at IS NOT NULL", db.BackupSuccess).Find(&cfgs).Error; err != nil {
		return nil
	}
	var due []db.BackupConfig
	for _, c := range cfgs {
		var last db.RestoreCheck
		if s.db.WithContext(ctx).Where("backup_config_id = ?", c.ID).Order("started_at DESC").Limit(1).Find(&last).Error != nil ||
			last.Status == db.RestoreCheckRunning || !restoreCheckDue(c.RestoreChecks, last.StartedAt, *c.LastBackupAt, now) {
			continue
		}
		due = append(due, c)
	}
	return due
}

// restoreCheckDue is whether a database checked as every says, last checked
// at checked (zero when never), whose last backup was at backedUp, is checked
// now.
func restoreCheckDue(every db.RestoreCheckEvery, checked, backedUp, now time.Time) bool {
	gap := restoreCheckDaily
	switch every {
	case db.RestoreChecksOff:
		return false
	case db.RestoreChecksWeekly:
		gap = restoreCheckWeekly
	}
	return checked.IsZero() || backedUp.After(checked) && now.Sub(checked) >= gap
}

// runRestoreCheck runs one check to its end and records it.
func (s *BackupService) runRestoreCheck(ctx context.Context, check *db.RestoreCheck) {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()
	s.k3s.Wait(ctx)
	defer s.k3s.BackingUp()()
	ctx, cancel := context.WithTimeout(ctx, restoreCheckTook)
	defer cancel()

	err := s.restoreCheck(ctx, check)
	now := time.Now()
	check.FinishedAt = &now
	check.Status = db.RestoreCheckPassed
	if err != nil {
		check.Status = db.RestoreCheckFailed
		check.Error = err.Error()
		log.Printf("restore check %s of %s: %v", check.ID, check.Key, err)
	}
	if err := s.db.Save(check).Error; err != nil {
		log.Printf("restore check %s: save: %v", check.ID, err)
	}
	s.pruneRestoreChecks(check.BackupConfigID)
	if check.Status == db.RestoreCheckFailed {
		s.announceRestoreCheck(check)
	}
}

// restoreCheck restores the newest backup into a scratch copy and counts it.
func (s *BackupService) restoreCheck(ctx context.Context, check *db.RestoreCheck) error {
	var cfg db.BackupConfig
	if err := s.db.WithContext(ctx).Preload("Service.Project").Preload("StorageIntegration").First(&cfg, "id = ?", check.BackupConfigID).Error; err != nil {
		return fmt.Errorf("load backup config: %w", err)
	}
	var dc db.DatabaseConfig
	if err := s.db.WithContext(ctx).Where("service_id = ?", cfg.ServiceID).First(&dc).Error; err != nil {
		return fmt.Errorf("load database config: %w", err)
	}
	objs, err := s.ListObjects(ctx, cfg.ID, cfg.ServiceID)
	if err != nil {
		return fmt.Errorf("list backups: %w", err)
	}
	if len(objs) == 0 {
		return errors.New("there is no backup in storage to restore")
	}
	newest := objs[0]
	check.Key, check.BackupAt, check.Bytes = newest.Key, newest.LastModified, newest.Size
	s.db.Model(check).Updates(map[string]any{"key": check.Key, "backup_at": check.BackupAt, "bytes": check.Bytes})

	// The copy runs outside its project, which is where its image is checked.
	if err := appk8s.CheckImage(ctx, s.k8s, cfg.Service.Project.Slug, cfg.Service.Image); err != nil {
		return err
	}
	// The copy has its own password, so nothing that knows the database's
	// can reach it.
	pass, err := randomHex(16)
	if err != nil {
		return err
	}
	scratch := dc
	scratch.DBPassword = db.EncryptedString(pass)
	restore, err := restoreCmd(dc.Engine, dc.DBUser, dc.DBName, pass)
	if err != nil {
		return err
	}
	name := "check-" + strings.ReplaceAll(check.ID.String(), "-", "")[:16]
	if err := appk8s.CreateScratchDatabase(ctx, s.k8s, appk8s.ScratchDatabase{
		Name:      name,
		Image:     cfg.Service.Image,
		Env:       dbEnvVars(scratch),
		Args:      dbArgs(scratch),
		DataPath:  dbDataPath(dc.Engine),
		DiskLimit: scratchDisk(newest.Size),
	}); err != nil {
		return fmt.Errorf("start a scratch copy: %w", err)
	}
	defer func() {
		if err := appk8s.DeleteScratchDatabase(context.Background(), s.k8s, name); err != nil {
			log.Printf("restore check %s: remove scratch copy: %v", check.ID, err)
		}
	}()
	if err := appk8s.AwaitScratchDatabase(ctx, s.k8s, name, 10*time.Minute); err != nil {
		return err
	}
	if err := s.awaitScratchReady(ctx, name, dc.Engine, dc.DBUser, dc.DBName, pass); err != nil {
		return err
	}

	s3c, err := newS3Client(cfg.StorageIntegration)
	if err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	obj, err := s3c.GetObject(ctx, cfg.StorageIntegration.Bucket, newest.Key, minio.GetObjectOptions{})
	if err != nil {
		return fmt.Errorf("read the backup: %w", err)
	}
	defer obj.Close()

	ns, rest := appk8s.RestoreCheckNamespace, s.cluster.RestConfig()
	restarts := s.containerRestarts(ctx, ns, name, appk8s.ScratchContainer)
	began := time.Now()
	_, stderr, err := appk8s.ExecOutput(ctx, s.k8s, rest, ns, name, appk8s.ScratchContainer, restore, obj)
	if err != nil {
		if evicted, msg := appk8s.ScratchEvicted(context.Background(), s.k8s, name); evicted {
			return fmt.Errorf("the restored data outgrew the scratch copy's %s of disk: %s", humanBytes(scratchDisk(newest.Size)), msg)
		}
		if appk8s.ScratchOutOfMemory(context.Background(), s.k8s, name) {
			return fmt.Errorf("the restore needed more than the scratch copy's %s of memory", appk8s.ScratchMemoryLimit)
		}
		return fmt.Errorf("the restore failed: %s", lastLines(stderr, err))
	}
	if dc.Engine == db.DatabaseRedis || dc.Engine == db.DatabaseDragonfly {
		if err := s.awaitRedisReload(ctx, ns, name, appk8s.ScratchContainer, pass, restarts); err != nil {
			return err
		}
	}
	// psql goes on past a statement that fails and still exits 0: what a
	// restore would have left out is in what it wrote.
	if line := firstSQLError(stderr); line != "" {
		return fmt.Errorf("the restore reported an error: %s", line)
	}
	check.RestoreSeconds = int(time.Since(began).Seconds())

	count, err := countCmd(dc.Engine, dc.DBUser, dc.DBName, pass)
	if err != nil {
		return nil
	}
	out, _, err := appk8s.ExecOutput(ctx, s.k8s, rest, ns, name, appk8s.ScratchContainer, count, nil)
	if err != nil {
		return fmt.Errorf("the backup restored, but the copy could not be counted: %v", err)
	}
	tables, rows, ok := parseCount(out)
	if !ok {
		return fmt.Errorf("the backup restored, but the copy could not be counted: %q", strings.TrimSpace(out))
	}
	if dc.Engine != db.DatabaseRedis && dc.Engine != db.DatabaseDragonfly {
		check.Tables = &tables
	}
	check.Rows = &rows
	return nil
}

// awaitScratchReady waits for a scratch copy's real server: answering on its
// pod address, which the temporary server of the image's first start does
// not listen on.
func (s *BackupService) awaitScratchReady(ctx context.Context, name string, engine db.DatabaseEngine, user, dbName, pass string) error {
	ready, err := readyCmd(engine, user, dbName, pass)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(5 * time.Minute)
	last := ""
	for time.Now().Before(deadline) {
		_, stderr, err := appk8s.ExecOutput(ctx, s.k8s, s.cluster.RestConfig(), appk8s.RestoreCheckNamespace, name, appk8s.ScratchContainer, ready, nil)
		if err == nil {
			return nil
		}
		last = lastLines(stderr, err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return fmt.Errorf("the scratch copy started, but its database did not answer within 5 minutes: %s", last)
}

// readyCmd succeeds once a database's real server answers.
func readyCmd(engine db.DatabaseEngine, user, dbName, pass string) ([]string, error) {
	u, n, p := shellEsc(user), shellEsc(dbName), shellEsc(pass)
	var c string
	switch engine {
	case db.DatabasePostgres:
		c = fmt.Sprintf(`pg_isready -q -h "$POD_IP" -U '%s' -d '%s'`, u, n)
	case db.DatabaseMySQL:
		c = fmt.Sprintf(`mysqladmin ping --silent -h "$POD_IP" -u '%s' -p'%s'`, u, p)
	case db.DatabaseMongoDB:
		c = fmt.Sprintf(`"$(command -v mongosh || command -v mongo)" --quiet --host "$POD_IP" -u '%s' -p '%s' --authenticationDatabase admin --eval 'db.adminCommand({ping: 1}).ok' | grep -q 1`, u, p)
	case db.DatabaseClickHouse:
		c = fmt.Sprintf(`clickhouse-client --host "$POD_IP" -u '%s' --password '%s' -q 'SELECT 1' >/dev/null`, u, p)
	case db.DatabaseRedis, db.DatabaseDragonfly:
		// No temporary server here, and Redis may refuse outside addresses.
		c = redisAuth(pass) + `[ "$(redis-cli ping)" = PONG ]`
	default:
		return nil, fmt.Errorf("restore checks do not support %s", engine)
	}
	return []string{"sh", "-c", c}, nil
}

// countCmd prints what a restored database holds: tables (or collections)
// and rows (or documents, or keys), separated by blanks.
func countCmd(engine db.DatabaseEngine, user, dbName, pass string) ([]string, error) {
	u, p := shellEsc(user), shellEsc(pass)
	lit := strings.ReplaceAll(dbName, "'", "''")
	var c string
	switch engine {
	case db.DatabasePostgres:
		q := `SELECT count(*), coalesce(sum(greatest(c.reltuples, 0)), 0)::bigint FROM pg_class c JOIN pg_namespace s ON s.oid = c.relnamespace ` +
			`WHERE c.relkind IN ('r', 'p') AND s.nspname NOT IN ('pg_catalog', 'information_schema') AND s.nspname NOT LIKE 'pg_toast%'`
		c = fmt.Sprintf(`PGPASSWORD='%s' psql -q -X -U '%s' -d '%s' -tA -F ' ' -c 'ANALYZE' -c '%s'`, p, u, shellEsc(dbName), shellEsc(q))
	case db.DatabaseMySQL:
		// A restored table's row estimate is stale until it is analysed, and
		// MySQL 8 caches the estimates for a day; the session asks for them
		// fresh, which older servers do not know and --force passes.
		tables := `SELECT concat('ANALYZE TABLE ` + "`" + `', replace(table_name, '` + "`" + `', '` + "``" + `'), '` + "`" + `;') FROM information_schema.tables ` +
			`WHERE table_schema = '` + lit + `' AND table_type = 'BASE TABLE'`
		q := `SET SESSION information_schema_stats_expiry = 0; SELECT count(*), coalesce(sum(table_rows), 0) FROM information_schema.tables ` +
			`WHERE table_schema = '` + lit + `' AND table_type = 'BASE TABLE'`
		login := fmt.Sprintf(`-u '%s' -p'%s'`, u, p)
		c = fmt.Sprintf(`mysql -N -B %[1]s -e '%[2]s' 2>/dev/null | mysql %[1]s '%[3]s' >/dev/null 2>&1; mysql --force -N -B %[1]s -e '%[4]s' 2>/dev/null | tail -1`,
			login, shellEsc(tables), shellEsc(dbName), shellEsc(q))
	case db.DatabaseMongoDB:
		js := `const d = db.getSiblingDB('` + strings.ReplaceAll(dbName, "'", `\'`) + `'); let c = 0, r = 0; ` +
			`d.getCollectionNames().forEach(n => { if (!n.startsWith('system.')) { c++; r += d.getCollection(n).estimatedDocumentCount() } }); print(c + ' ' + r)`
		c = fmt.Sprintf(`"$(command -v mongosh || command -v mongo)" --quiet -u '%s' -p '%s' --authenticationDatabase admin --eval '%s'`, u, p, shellEsc(js))
	case db.DatabaseClickHouse:
		q := `SELECT count(), sum(ifNull(total_rows, 0)) FROM system.tables WHERE database = '` + lit + `' AND NOT is_temporary AND engine NOT LIKE '%View'`
		c = fmt.Sprintf(`clickhouse-client -u '%s' --password '%s' -q '%s'`, u, p, shellEsc(q))
	case db.DatabaseRedis, db.DatabaseDragonfly:
		c = redisAuth(pass) + `redis-cli info keyspace | sed -n 's/.*keys=\([0-9]*\).*/\1/p' | awk '{ s += $1 } END { print 0, s + 0 }'`
	default:
		return nil, fmt.Errorf("restore checks do not count %s", engine)
	}
	return []string{"sh", "-c", c}, nil
}

// parseCount reads countCmd's output.
func parseCount(out string) (int, int64, bool) {
	f := strings.Fields(strings.TrimSpace(out))
	if len(f) < 2 {
		return 0, 0, false
	}
	t, err1 := strconv.Atoi(f[len(f)-2])
	r, err2 := strconv.ParseFloat(f[len(f)-1], 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return t, int64(r), true
}

// firstSQLError is the first error a restore printed, if any.
func firstSQLError(stderr string) string {
	for _, l := range strings.Split(stderr, "\n") {
		if strings.Contains(l, "ERROR:") || strings.HasPrefix(l, "ERROR ") {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// lastLines is the end of what a command wrote, or its error.
func lastLines(stderr string, err error) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	if len(lines) > 3 {
		lines = lines[len(lines)-3:]
	}
	if t := strings.TrimSpace(strings.Join(lines, " ")); t != "" {
		return t
	}
	if err != nil {
		return err.Error()
	}
	return "no reason given"
}

// scratchDisk is what a copy may write for a compressed backup of size.
func scratchDisk(size int64) int64 {
	return min(max(size*20, scratchMinDisk), scratchMaxDisk)
}

// pruneRestoreChecks keeps a database's newest checks.
func (s *BackupService) pruneRestoreChecks(cfgID uuid.UUID) {
	keep := s.db.Model(&db.RestoreCheck{}).Select("id").Where("backup_config_id = ?", cfgID).Order("started_at DESC").Limit(restoreCheckKept)
	s.db.Where("backup_config_id = ? AND id NOT IN (?)", cfgID, keep).Delete(&db.RestoreCheck{})
}

// announceRestoreCheck reports a failed check.
func (s *BackupService) announceRestoreCheck(check *db.RestoreCheck) {
	if s.notif == nil {
		return
	}
	ctx := context.Background()
	var svc db.Service
	if s.db.WithContext(ctx).Preload("Project").First(&svc, "id = ?", check.ServiceID).Error != nil {
		return
	}
	s.notif.Dispatch(ctx, svc.Project.OrganizationID, "restore_check.failed", NotificationData{
		ServiceName: svc.Name,
		ProjectName: svc.Project.Name,
		Link:        backupsLink(svc),
		Error:       failureTail(check.Error, s.notif.serviceSecrets(ctx, svc.ID)),
	})
}
