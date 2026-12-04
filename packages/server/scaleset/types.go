package scaleset

import (
	"time"

	"github.com/google/uuid"
)

// RunnerGroup is a group of runners an organisation decides which
// repositories may use.
type RunnerGroup struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"isDefaultGroup"`
}

// Label is one name a workflow's runs-on matches.
type Label struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

// ScaleSet is a pool of runners as GitHub knows it.
type ScaleSet struct {
	ID            int           `json:"id,omitempty"`
	Name          string        `json:"name,omitempty"`
	RunnerGroupID int           `json:"runnerGroupId,omitempty"`
	Labels        []Label       `json:"labels,omitempty"`
	RunnerSetting RunnerSetting `json:"RunnerSetting"`
	Statistics    *Statistics   `json:"statistics,omitempty"`
}

// RunnerSetting is how the scale set's runners behave. Meshploy pins the
// runner image, so runners never update themselves.
type RunnerSetting struct {
	DisableUpdate bool `json:"disableUpdate,omitempty"`
}

// Statistics is the scale set's state as GitHub sees it now. TotalAssignedJobs
// counts the jobs waiting for a runner and those running: how many runners the
// pool needs.
type Statistics struct {
	TotalAvailableJobs     int `json:"totalAvailableJobs"`
	TotalAcquiredJobs      int `json:"totalAcquiredJobs"`
	TotalAssignedJobs      int `json:"totalAssignedJobs"`
	TotalRunningJobs       int `json:"totalRunningJobs"`
	TotalRegisteredRunners int `json:"totalRegisteredRunners"`
	TotalBusyRunners       int `json:"totalBusyRunners"`
	TotalIdleRunners       int `json:"totalIdleRunners"`
}

// RunnerRef names a runner GitHub registered.
type RunnerRef struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	ScaleSetID int    `json:"runnerScaleSetId"`
}

// JITConfig registers one runner, once.
type JITConfig struct {
	Runner  *RunnerRef `json:"runner"`
	Encoded string     `json:"encodedJITConfig"`
}

// The kinds of job message a session delivers.
const (
	JobAvailable = "JobAvailable"
	JobAssigned  = "JobAssigned"
	JobStarted   = "JobStarted"
	JobCompleted = "JobCompleted"
)

// Job is one workflow job's message, with what GitHub said about it. Fields a
// kind of message does not carry are empty.
type Job struct {
	Kind            string    `json:"messageType"`
	RunnerRequestID int64     `json:"runnerRequestId"`
	Repo            string    `json:"repositoryName"`
	Owner           string    `json:"ownerName"`
	JobID           string    `json:"jobId"`
	WorkflowRef     string    `json:"jobWorkflowRef"`
	JobName         string    `json:"jobDisplayName"`
	WorkflowRunID   int64     `json:"workflowRunId"`
	Event           string    `json:"eventName"`
	Labels          []string  `json:"requestLabels"`
	QueueTime       time.Time `json:"queueTime"`
	ScaleSetAssign  time.Time `json:"scaleSetAssignTime"`
	RunnerAssign    time.Time `json:"runnerAssignTime"`
	FinishTime      time.Time `json:"finishTime"`
	// JobStarted and JobCompleted.
	RunnerID   int64  `json:"runnerId"`
	RunnerName string `json:"runnerName"`
	// JobCompleted: succeeded, failed, canceled, skipped, abandoned...
	Result string `json:"result"`
}

// Message is one batch from a session: GitHub's statistics now, and the job
// messages since the last batch, in order.
type Message struct {
	ID         int
	Statistics *Statistics
	Jobs       []Job
}

// sessionState is a message session as GitHub returns it.
type sessionState struct {
	SessionID        uuid.UUID   `json:"sessionId,omitempty"`
	OwnerName        string      `json:"ownerName,omitempty"`
	MessageQueueURL  string      `json:"messageQueueUrl,omitempty"`
	QueueAccessToken string      `json:"messageQueueAccessToken,omitempty"`
	Statistics       *Statistics `json:"statistics,omitempty"`
}
