package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gorm.io/gorm"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"
)

type JobService struct {
	db    *gorm.DB
	k8s   kubernetes.Interface
	notif *NotificationService
	// varGroups resolves the groups a job has attached. Assigned after
	// construction in service.New.
	varGroups *VariableGroupService
	// sandbox picks the runtime a job's pods take.
	sandbox *SandboxService
}

// jobEnv is a job's environment, composed the way a service's is: its own
// variables, then its attached groups (its own win on a clash), with ${NAME}
// references resolved against the result.
//
// A job that runs against a database attaches that database's group and writes
// DATABASE_URL=${PRIMARY_PG_DB_URL}, rather than carrying a second copy of the
// password that nothing rotates.
//
// Variables that cannot be read are an error, not an empty set: a migration
// run without its DATABASE_URL does not fail safely.
func (s *JobService) jobEnv(ctx context.Context, job *db.Job) ([]corev1.EnvVar, error) {
	own := appk8s.ParseEnvBlock(string(job.EnvVars))
	if s.varGroups == nil {
		return own, nil
	}
	groupEnvs, err := s.varGroups.CollectEnvVarsForJob(ctx, job.ID)
	if err != nil {
		return nil, fmt.Errorf("read the job's variable groups: %w", err)
	}
	envs, unknown, looped := resolveEnvRefs(mergeSecretEnvs(own, groupEnvs))
	if len(unknown) > 0 {
		log.Printf("job %s: left as written, not defined for this job: ${%s}", job.Name, strings.Join(unknown, "}, ${"))
	}
	if len(looped) > 0 {
		log.Printf("job %s: left as written, their references go round in a loop: %s", job.Name, strings.Join(looped, ", "))
	}
	return envs, nil
}

// ─── Input types ─────────────────────────────────────────────────────────────

type CreateJobInput struct {
	ProjectID uuid.UUID
	Name      string
	IsCron    bool
	Image     string
	Command   string
	// Cron-only
	Schedule          string
	ConcurrencyPolicy db.ConcurrencyPolicy
	HistoryLimit      int
	// Resources
	CPURequest    string
	CPULimit      string
	MemoryRequest string
	MemoryLimit   string
	// Env
	EnvVars string // raw .env block
	// Placement
	NodeID *uuid.UUID
}

type UpdateJobInput struct {
	IsCron            *bool
	Name              *string
	Image             *string
	Command           *string
	Schedule          *string
	ConcurrencyPolicy *db.ConcurrencyPolicy
	HistoryLimit      *int
	CPURequest        *string
	CPULimit          *string
	MemoryRequest     *string
	MemoryLimit       *string
	EnvVars           *string
	NodeID            *uuid.UUID
}

// ─── Read ─────────────────────────────────────────────────────────────────────

func (s *JobService) List(ctx context.Context, projectID uuid.UUID) ([]db.Job, error) {
	var rows []db.Job
	err := s.db.WithContext(ctx).
		Where("project_id = ?", projectID).
		Order("created_at DESC").
		Find(&rows).Error
	return rows, err
}

func (s *JobService) Get(ctx context.Context, jobID, projectID uuid.UUID) (*db.Job, error) {
	var row db.Job
	err := s.db.WithContext(ctx).First(&row, "id = ? AND project_id = ?", jobID, projectID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("job not found")
	}
	return &row, err
}

func (s *JobService) getByID(ctx context.Context, jobID uuid.UUID) (*db.Job, error) {
	var row db.Job
	err := s.db.WithContext(ctx).First(&row, "id = ?", jobID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("job not found")
	}
	return &row, err
}

func (s *JobService) ListRuns(ctx context.Context, jobID uuid.UUID) ([]db.JobRun, error) {
	var rows []db.JobRun
	err := s.db.WithContext(ctx).
		Where("job_id = ?", jobID).
		Order("created_at DESC").
		Limit(50).
		Find(&rows).Error
	return rows, err
}

func (s *JobService) DeleteRun(ctx context.Context, runID uuid.UUID) error {
	res := s.db.WithContext(ctx).Delete(&db.JobRun{}, "id = ?", runID)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("run not found")
	}
	return nil
}

// ─── Write ────────────────────────────────────────────────────────────────────

func (s *JobService) Create(ctx context.Context, in CreateJobInput) (*db.Job, error) {
	if err := schedulable(ctx, s.db, in.ProjectID, in.NodeID); err != nil {
		return nil, err
	}
	k8sName, err := jobK8sName(in.Name)
	if err != nil {
		return nil, err
	}

	policy := in.ConcurrencyPolicy
	if policy == "" {
		policy = db.ConcurrencyAllow
	}
	historyLimit := in.HistoryLimit
	if historyLimit == 0 {
		historyLimit = 5
	}

	row := db.Job{
		ProjectID:         in.ProjectID,
		NodeID:            in.NodeID,
		Name:              in.Name,
		IsCron:            in.IsCron,
		Image:             in.Image,
		Command:           in.Command,
		Schedule:          in.Schedule,
		ConcurrencyPolicy: policy,
		HistoryLimit:      historyLimit,
		CPURequest:        orDefault(in.CPURequest, appk8s.DefaultCPURequest),
		CPULimit:          orDefault(in.CPULimit, appk8s.DefaultCPULimit),
		MemoryRequest:     orDefault(in.MemoryRequest, appk8s.DefaultMemoryRequest),
		MemoryLimit:       orDefault(in.MemoryLimit, appk8s.DefaultMemoryLimit),
		EnvVars:           db.EncryptedString(in.EnvVars),
		Status:            db.JobStatusIdle,
		K8sName:           k8sName,
	}

	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		return nil, err
	}

	if row.IsCron && s.k8s != nil && row.Schedule != "" {
		s.applyCronJob(ctx, &row)
	}

	return &row, nil
}

func (s *JobService) Update(ctx context.Context, jobID uuid.UUID, in UpdateJobInput) (*db.Job, error) {
	var row db.Job
	if err := s.db.WithContext(ctx).First(&row, "id = ?", jobID).Error; err != nil {
		return nil, fmt.Errorf("job not found")
	}

	updates := map[string]any{}
	if in.IsCron != nil {
		updates["is_cron"] = *in.IsCron
	}
	if in.Name != nil {
		updates["name"] = *in.Name
	}
	if in.Image != nil {
		updates["image"] = *in.Image
	}
	if in.Command != nil {
		updates["command"] = *in.Command
	}
	if in.Schedule != nil {
		updates["schedule"] = *in.Schedule
	}
	if in.ConcurrencyPolicy != nil {
		updates["concurrency_policy"] = *in.ConcurrencyPolicy
	}
	if in.HistoryLimit != nil {
		updates["history_limit"] = *in.HistoryLimit
	}
	if in.CPURequest != nil {
		updates["cpu_request"] = *in.CPURequest
	}
	if in.CPULimit != nil {
		updates["cpu_limit"] = *in.CPULimit
	}
	if in.MemoryRequest != nil {
		updates["memory_request"] = *in.MemoryRequest
	}
	if in.MemoryLimit != nil {
		updates["memory_limit"] = *in.MemoryLimit
	}
	if in.EnvVars != nil {
		updates["env_vars"] = db.EncryptedString(*in.EnvVars)
	}
	if in.NodeID != nil {
		if err := schedulable(ctx, s.db, row.ProjectID, in.NodeID); err != nil {
			return nil, err
		}
		updates["node_id"] = in.NodeID
	}

	if err := s.db.WithContext(ctx).Model(&row).Updates(updates).Error; err != nil {
		return nil, err
	}

	// Re-fetch to get the final state after updates.
	s.db.WithContext(ctx).First(&row, "id = ?", jobID)

	if s.k8s != nil {
		if row.IsCron && row.Schedule != "" {
			s.applyCronJob(ctx, &row)
		} else if in.IsCron != nil && !*in.IsCron {
			// Disabled scheduling - remove the CronJob if it exists.
			var project db.Project
			if s.db.WithContext(ctx).First(&project, "id = ?", row.ProjectID).Error == nil {
				_ = appk8s.DeleteCronJob(ctx, s.k8s, project.Slug, row.K8sName)
			}
		}
	}

	return &row, nil
}

func (s *JobService) Delete(ctx context.Context, jobID uuid.UUID) error {
	var row db.Job
	if err := s.db.WithContext(ctx).First(&row, "id = ?", jobID).Error; err != nil {
		return fmt.Errorf("job not found")
	}

	if row.IsCron && s.k8s != nil {
		var project db.Project
		if s.db.WithContext(ctx).First(&project, "id = ?", row.ProjectID).Error == nil {
			_ = appk8s.DeleteCronJob(ctx, s.k8s, project.Slug, row.K8sName)
		}
	}

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := forgetResourceGrants(ctx, tx, db.ResourceJob, jobID); err != nil {
			return err
		}
		res := tx.Delete(&db.Job{}, "id = ?", jobID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("job not found")
		}
		return nil
	})
}

// ReapplySchedules brings a project's schedules in the cluster up to date,
// after a hold on it began or ended.
func (s *JobService) ReapplySchedules(ctx context.Context, projectID uuid.UUID) error {
	if s.k8s == nil {
		return nil
	}
	var jobs []db.Job
	if err := s.db.WithContext(ctx).Where("project_id = ? AND is_cron AND schedule <> ''", projectID).Find(&jobs).Error; err != nil {
		return err
	}
	for i := range jobs {
		s.applyCronJob(ctx, &jobs[i])
	}
	return nil
}

// ReapplySchedule brings one job's schedule in the cluster up to date with its
// variables. A job without one reads them when it runs.
func (s *JobService) ReapplySchedule(ctx context.Context, jobID uuid.UUID) error {
	var job db.Job
	if err := s.db.WithContext(ctx).First(&job, "id = ?", jobID).Error; err != nil {
		return err
	}
	if s.k8s != nil && job.IsCron && job.Schedule != "" {
		s.applyCronJob(ctx, &job)
	}
	return nil
}

// applyCronJob ensures the K8s CronJob matches the current job config.
func (s *JobService) applyCronJob(ctx context.Context, job *db.Job) {
	var project db.Project
	if err := s.db.WithContext(ctx).First(&project, "id = ?", job.ProjectID).Error; err != nil {
		return
	}
	nodeName := ""
	if job.NodeID != nil {
		var node db.Node
		if s.db.WithContext(ctx).First(&node, "id = ?", job.NodeID).Error == nil {
			nodeName = node.Name
		}
	}
	envVars, err := s.jobEnv(ctx, job)
	if err != nil {
		// The schedule is left as it was rather than rewritten without the
		// variables; the job says why until its variables can be read.
		log.Printf("job %s: schedule not updated: %v", job.Name, err)
		s.db.WithContext(ctx).Model(job).Update("status", db.JobStatusFailed)
		return
	}
	runtime, err := s.sandbox.RuntimeFor(ctx, project.ID, nodeName)
	if err != nil {
		log.Printf("job %s: schedule not updated: %v", job.Name, err)
		s.db.WithContext(ctx).Model(job).Update("status", db.JobStatusFailed)
		return
	}
	_ = appk8s.EnsureNamespace(ctx, s.k8s, project.Slug)
	err = appk8s.ApplyCronJob(ctx, s.k8s, appk8s.CronJobParams{
		RuntimeClass:      runtime,
		Name:              job.K8sName,
		Namespace:         project.Slug,
		Schedule:          job.Schedule,
		ConcurrencyPolicy: dbConcurrencyToK8s(job.ConcurrencyPolicy),
		HistoryLimit:      int32(job.HistoryLimit),
		Image:             job.Image,
		Command:           job.Command,
		EnvVars:           envVars,
		CPURequest:        job.CPURequest,
		CPULimit:          job.CPULimit,
		MemRequest:        job.MemoryRequest,
		MemLimit:          job.MemoryLimit,
		NodeName:          nodeName,
		JobID:             job.ID.String(),
		// A schedule fires in the cluster, where no check runs: a held
		// project's is paused there.
		Suspend: checkProjectHold(ctx, s.db, job.ProjectID) != nil,
	})
	if err != nil {
		log.Printf("job %s: schedule not updated: %v", job.Name, err)
		s.db.WithContext(ctx).Model(job).Update("status", db.JobStatusFailed)
	}
}

func dbConcurrencyToK8s(p db.ConcurrencyPolicy) batchv1.ConcurrencyPolicy {
	switch p {
	case db.ConcurrencyForbid:
		return batchv1.ForbidConcurrent
	case db.ConcurrencyReplace:
		return batchv1.ReplaceConcurrent
	default:
		return batchv1.AllowConcurrent
	}
}

// StartReconciler runs a background loop that records JobRuns for cron-fired K8s Jobs.
func (s *JobService) StartReconciler(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.reconcileCronRuns(context.Background())
		}
	}
}

func (s *JobService) reconcileCronRuns(ctx context.Context) {
	k8sJobs, err := appk8s.ListCronRuns(ctx, s.k8s)
	if err != nil {
		return
	}

	for _, kj := range k8sJobs {
		isSucceeded := kj.Status.Succeeded > 0
		isFailed := kj.Status.Failed > 0

		if !isSucceeded && !isFailed {
			continue // still running
		}

		// Skip if we already have a record for this K8s job.
		var existing db.JobRun
		if s.db.WithContext(ctx).Where("k8s_job_name = ?", kj.Name).First(&existing).Error == nil {
			continue
		}

		jobIDStr := kj.Labels["meshploy-job-id"]
		if jobIDStr == "" {
			continue
		}
		jobID, err := uuid.Parse(jobIDStr)
		if err != nil {
			continue
		}
		var job db.Job
		if err := s.db.WithContext(ctx).First(&job, "id = ?", jobID).Error; err != nil {
			continue
		}

		status := db.JobStatusSuccess
		if isFailed {
			status = db.JobStatusFailed
		}

		log := appk8s.FetchContainerLog(ctx, s.k8s, kj.Namespace, kj.Name, "job")

		var startedAt, finishedAt *time.Time
		if kj.Status.StartTime != nil {
			t := kj.Status.StartTime.Time
			startedAt = &t
		}
		if kj.Status.CompletionTime != nil {
			t := kj.Status.CompletionTime.Time
			finishedAt = &t
		}

		run := db.JobRun{
			JobID:      job.ID,
			Status:     status,
			StartedAt:  startedAt,
			FinishedAt: finishedAt,
			Log:        log,
			K8sJobName: kj.Name,
		}
		s.db.WithContext(ctx).Create(&run)

		updates := map[string]any{"status": status}
		if finishedAt != nil {
			updates["last_run_at"] = finishedAt.Format(time.RFC3339)
		}
		s.db.WithContext(ctx).Model(&job).Updates(updates)
	}
}

// Trigger creates a JobRun and launches the K8s Job in a background goroutine.
// If no k8s client is configured, the run stays pending (dev mode).
func (s *JobService) Trigger(ctx context.Context, jobID uuid.UUID) (*db.JobRun, error) {
	job, err := s.getByID(ctx, jobID)
	if err != nil {
		return nil, err
	}
	if err := checkProjectHold(ctx, s.db, job.ProjectID); err != nil {
		return nil, err
	}

	// Build a unique K8s job name from the run ID (filled in after Create).
	run := db.JobRun{
		JobID:  job.ID,
		Status: db.JobStatusPending,
	}
	if err := s.db.WithContext(ctx).Create(&run).Error; err != nil {
		return nil, err
	}

	// k8sJobName: "r-" + first 16 hex chars of the run UUID (no dashes, always unique)
	k8sJobName := "r-" + strings.ReplaceAll(run.ID.String(), "-", "")[:16]
	s.db.WithContext(ctx).Model(&run).Update("k8s_job_name", k8sJobName)
	run.K8sJobName = k8sJobName

	s.db.WithContext(ctx).Model(job).Update("status", db.JobStatusPending)

	if s.k8s == nil {
		// No k8s - leave pending (dev mode without a cluster).
		return &run, nil
	}

	// Load project namespace and optional node name before spawning goroutine.
	var project db.Project
	if err := s.db.WithContext(ctx).First(&project, "id = ?", job.ProjectID).Error; err != nil {
		return nil, fmt.Errorf("project not found: %w", err)
	}
	namespace := project.Slug

	nodeName := ""
	if job.NodeID != nil {
		var node db.Node
		if s.db.WithContext(ctx).First(&node, "id = ?", job.NodeID).Error == nil {
			nodeName = node.Name
		}
	}

	var runtime string
	envVars, err := s.jobEnv(ctx, job)
	if err == nil {
		runtime, err = s.sandbox.RuntimeFor(ctx, job.ProjectID, nodeName)
	}
	if err != nil {
		// Recorded as a failed run, so the history says why it never started.
		now := time.Now()
		s.db.WithContext(ctx).Model(&run).Updates(map[string]any{
			"status": db.JobStatusFailed, "finished_at": &now, "log": "Not started: " + err.Error() + "\n"})
		s.db.WithContext(ctx).Model(job).Update("status", db.JobStatusFailed)
		run.Status, run.FinishedAt, run.Log = db.JobStatusFailed, &now, "Not started: "+err.Error()+"\n"
		return &run, nil
	}

	params := appk8s.RunJobParams{
		JobName:    k8sJobName,
		Namespace:  namespace,
		Image:      job.Image,
		Command:    job.Command,
		EnvVars:    envVars,
		CPURequest: job.CPURequest,
		CPULimit:   job.CPULimit,
		MemRequest: job.MemoryRequest,
		MemLimit:   job.MemoryLimit,
		NodeName:   nodeName,

		RuntimeClass: runtime,
	}

	go s.executeRun(job, &run, namespace, params, project.OrganizationID, project.Name)

	return &run, nil
}

func (s *JobService) executeRun(job *db.Job, run *db.JobRun, namespace string, params appk8s.RunJobParams, orgID uuid.UUID, projectName string) {
	bgCtx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	now := time.Now()
	s.db.Model(run).Updates(map[string]any{
		"status":     db.JobStatusRunning,
		"started_at": &now,
	})
	s.db.Model(job).Update("status", db.JobStatusRunning)

	if err := appk8s.EnsureNamespace(bgCtx, s.k8s, namespace); err != nil {
		s.failRun(bgCtx, job, run, "failed to ensure namespace: "+err.Error(), orgID, projectName)
		return
	}

	if err := appk8s.CreateRunJob(bgCtx, s.k8s, params); err != nil {
		s.failRun(bgCtx, job, run, "failed to create k8s job: "+err.Error(), orgID, projectName)
		return
	}

	result := appk8s.WaitForRunJob(bgCtx, s.k8s, namespace, params.JobName, 30*time.Minute)

	status := db.JobStatusSuccess
	if !result.Success {
		status = db.JobStatusFailed
	}
	finished := time.Now()
	s.db.Model(run).Updates(map[string]any{
		"status":      status,
		"log":         result.Log,
		"finished_at": &finished,
	})
	s.db.Model(job).Updates(map[string]any{
		"status":      status,
		"last_run_at": finished.Format(time.RFC3339),
	})
	if s.notif != nil {
		event := "job.success"
		if !result.Success {
			event = "job.failed"
		}
		data := NotificationData{
			ServiceName: job.Name,
			ProjectName: projectName,
			Link:        jobRunsLink(job),
		}
		if !result.Success {
			data.Error = failureTail(result.Log, s.notif.jobSecrets(bgCtx, job))
		}
		s.notif.Dispatch(bgCtx, orgID, event, data)
	}
}

func (s *JobService) failRun(ctx context.Context, job *db.Job, run *db.JobRun, msg string, orgID uuid.UUID, projectName string) {
	finished := time.Now()
	s.db.Model(run).Updates(map[string]any{
		"status":      db.JobStatusFailed,
		"log":         msg,
		"finished_at": &finished,
	})
	s.db.Model(job).Update("status", db.JobStatusFailed)
	if s.notif != nil {
		s.notif.Dispatch(ctx, orgID, "job.failed", NotificationData{
			ServiceName: job.Name,
			ProjectName: projectName,
			Link:        jobRunsLink(job),
			Error:       failureTail(msg, s.notif.jobSecrets(ctx, job)),
		})
	}
}

func jobRunsLink(job *db.Job) string {
	return fmt.Sprintf("/projects/%s/jobs/%s/runs", job.ProjectID, job.ID)
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func jobK8sName(name string) (string, error) {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	slug := strings.ToLower(strings.ReplaceAll(name, " ", "-"))
	// K8s name limit: 63 chars; leave room for suffix.
	if len(slug) > 50 {
		slug = slug[:50]
	}
	return fmt.Sprintf("%s-%s", slug, hex.EncodeToString(b)), nil
}

func orDefault(v, d string) string {
	if v == "" {
		return d
	}
	return v
}
