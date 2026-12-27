package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/meshploy/packages/db"
	svc "github.com/meshploy/packages/server/service"
)

// CI runners: the runners GitHub App, pools, and their job history. Anyone in
// the organisation sees them; owners and admins make and remove them, since a
// pool involves a GitHub App and the workspace's machines.

type RunnerAppInput struct {
	OrgPathInput
	Body struct {
		// GithubOrg is the GitHub organisation to make the App in, the one
		// whose workflows run on the workspace's machines.
		GithubOrg string `json:"github_org" minLength:"1" maxLength:"100"`
	}
}

type RunnerAppOutput struct {
	Body struct {
		Integration *db.GitIntegration `json:"integration"`
		GithubURL   string             `json:"github_url"`
		Manifest    string             `json:"manifest"`
	}
}

type RunnerAppsOutput struct {
	Body []db.GitIntegration
}

type RunnerPoolPathInput struct {
	OrgPathInput
	PoolID string `path:"poolId"`
}

type CreateRunnerPoolInput struct {
	OrgPathInput
	Body struct {
		Name             string   `json:"name" maxLength:"32" doc:"The pool's name, which workflows ask for with runs-on"`
		GitIntegrationID string   `json:"git_integration_id" doc:"The runners GitHub App"`
		Repo             string   `json:"repo,omitempty" maxLength:"100" doc:"One repository of the organisation; empty for all of it"`
		MaxConcurrent    int      `json:"max_concurrent,omitempty" doc:"The most runners at once (default 2)"`
		Nodes            []string `json:"nodes,omitempty" maxItems:"100" doc:"The machines its runners may run on, by cluster name; empty for any that runs workloads"`
		Sandboxed        bool     `json:"sandboxed,omitempty" doc:"Run runners in the sandboxed runtime"`
		Size             string   `json:"size,omitempty" enum:"small,standard,large" doc:"What each runner reserves: small 1 CPU and 2 GB, standard 2 CPU and 4 GB (the default), large 4 CPU and 8 GB"`
	}
}

type UpdateRunnerPoolInput struct {
	RunnerPoolPathInput
	Body struct {
		MaxConcurrent *int      `json:"max_concurrent,omitempty" doc:"The most runners at once"`
		Nodes         *[]string `json:"nodes,omitempty" maxItems:"100" doc:"The machines its runners may run on; an empty list for any that runs workloads"`
		Sandboxed     *bool     `json:"sandboxed,omitempty"`
		Enabled       *bool     `json:"enabled,omitempty" doc:"False pauses the pool: GitHub gives it no jobs while its listener is stopped"`
		Size          *string   `json:"size,omitempty" enum:"small,standard,large" doc:"What each runner reserves"`
	}
}

type RunnerPoolOutput struct {
	Body *svc.RunnerPoolView
}

type CreatedRunnerPoolOutput struct {
	Body *db.RunnerPool
}

type RunnerPoolsOutput struct {
	Body []svc.RunnerPoolView
}

type RunnerJobsInput struct {
	RunnerPoolPathInput
	State  string `query:"state" enum:"open,done" default:"done" doc:"open: jobs waiting or running, oldest first; done: finished jobs, newest first, a page at a time"`
	Limit  int    `query:"limit" doc:"A page's size (default 50, at most 200)"`
	Before string `query:"before" doc:"The next field of the page before, to read the one after it"`
	After  string `query:"after" doc:"Only jobs finished after this time (RFC 3339), to add new ones above a page already shown"`
	Repo   string `query:"repo" doc:"owner/repo"`
	Result string `query:"result"`
	Node   string `query:"node" doc:"The machine a job ran on"`
}

type RunnerJobsOutput struct {
	Body *svc.RunnerJobPage
}

type RunnerSummaryOutput struct {
	Body *svc.RunnerPoolSummary
}

type StartRunnerOutput struct {
	Body struct {
		Name string `json:"name"`
	}
}

// runnerError answers a runner service error as the API says it.
func runnerError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, svc.ErrRunnerPoolNotFound), errors.Is(err, svc.ErrGitIntegrationNotFound):
		return huma.Error404NotFound(err.Error())
	case errors.Is(err, svc.ErrRunnerPoolTaken), errors.Is(err, svc.ErrRunnerNameInUse), errors.Is(err, svc.ErrFeatureOff):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, svc.ErrRunnerPoolName), errors.Is(err, svc.ErrInvalidRunnerInput), errors.Is(err, svc.ErrRunnerCursor),
		errors.Is(err, svc.ErrRunnerAppNotReady), errors.Is(err, svc.ErrRunnerNotListening),
		errors.Is(err, svc.ErrRunnerNoCluster):
		return huma.Error422UnprocessableEntity(err.Error())
	}
	return err
}

func (h *Handler) registerRunnerRoutes(api huma.API) {
	const tag = "Runners"
	sec := []map[string][]string{{"bearer": {}}}

	huma.Register(api, huma.Operation{
		OperationID: "create-runners-github-app", Method: http.MethodPost, Path: "/api/v1/orgs/{orgId}/runners/github-app",
		Summary: "Start a GitHub App that runs CI jobs on this workspace's machines (manifest flow)", Tags: []string{tag}, Security: sec,
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *RunnerAppInput) (*RunnerAppOutput, error) {
		callerID, orgID, _, err := h.checkOrgAdminAccess(ctx, in.OrgID, "")
		if err != nil {
			return nil, err
		}
		// The App is private, and a private App installs only on the account
		// that owns it: made under a person, it could never reach their
		// organisation's workflows.
		if strings.TrimSpace(in.Body.GithubOrg) == "" {
			return nil, huma.Error422UnprocessableEntity("name the GitHub organisation whose workflows should run here")
		}
		row, url, manifest, err := h.svc.GitIntegrations.InitGitHubRunnersApp(ctx, orgID, strings.TrimSpace(in.Body.GithubOrg), &callerID)
		if err != nil {
			return nil, runnerError(err)
		}
		out := &RunnerAppOutput{}
		out.Body.Integration, out.Body.GithubURL, out.Body.Manifest = row, url, manifest
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-runners-github-apps", Method: http.MethodGet, Path: "/api/v1/orgs/{orgId}/runners/github-apps",
		Summary: "The runners GitHub Apps, installed or not", Tags: []string{tag}, Security: sec,
	}, func(ctx context.Context, in *OrgPathInput) (*RunnerAppsOutput, error) {
		_, orgID, _, err := h.checkOrgMemberAccess(ctx, in.OrgID, "")
		if err != nil {
			return nil, err
		}
		apps, err := h.svc.GitIntegrations.ListRunnerApps(ctx, orgID)
		if err != nil {
			return nil, err
		}
		return &RunnerAppsOutput{Body: apps}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-runner-pools", Method: http.MethodGet, Path: "/api/v1/orgs/{orgId}/runner-pools",
		Summary: "Runner pools, with their runners and jobs now", Tags: []string{tag}, Security: sec,
	}, func(ctx context.Context, in *OrgPathInput) (*RunnerPoolsOutput, error) {
		_, orgID, _, err := h.checkOrgMemberAccess(ctx, in.OrgID, "")
		if err != nil {
			return nil, err
		}
		pools, err := h.svc.Runners.ListPools(ctx, orgID)
		if err != nil {
			return nil, err
		}
		return &RunnerPoolsOutput{Body: pools}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "create-runner-pool", Method: http.MethodPost, Path: "/api/v1/orgs/{orgId}/runner-pools",
		Summary: "Make a runner pool; GitHub learns of it within seconds", Tags: []string{tag}, Security: sec,
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *CreateRunnerPoolInput) (*CreatedRunnerPoolOutput, error) {
		_, orgID, _, err := h.checkOrgAdminAccess(ctx, in.OrgID, "")
		if err != nil {
			return nil, err
		}
		appID, err := uuid.Parse(in.Body.GitIntegrationID)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("git_integration_id is not an id")
		}
		pool, err := h.svc.Runners.CreatePool(ctx, orgID, svc.RunnerPoolInput{
			Name: in.Body.Name, GitIntegrationID: appID, Repo: in.Body.Repo,
			MaxConcurrent: in.Body.MaxConcurrent, Nodes: in.Body.Nodes, Sandboxed: in.Body.Sandboxed, Size: in.Body.Size,
		})
		if err != nil {
			return nil, runnerError(err)
		}
		return &CreatedRunnerPoolOutput{Body: pool}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-runner-pool", Method: http.MethodGet, Path: "/api/v1/orgs/{orgId}/runner-pools/{poolId}",
		Summary: "A runner pool, with its runners and jobs now", Tags: []string{tag}, Security: sec,
	}, func(ctx context.Context, in *RunnerPoolPathInput) (*RunnerPoolOutput, error) {
		_, orgID, poolID, err := h.checkOrgMemberAccess(ctx, in.OrgID, in.PoolID)
		if err != nil {
			return nil, err
		}
		pool, err := h.svc.Runners.GetPool(ctx, orgID, poolID)
		if err != nil {
			return nil, runnerError(err)
		}
		return &RunnerPoolOutput{Body: pool}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "update-runner-pool", Method: http.MethodPatch, Path: "/api/v1/orgs/{orgId}/runner-pools/{poolId}",
		Summary: "Change a pool's maximum, machines or sandboxing, or pause it", Tags: []string{tag}, Security: sec,
	}, func(ctx context.Context, in *UpdateRunnerPoolInput) (*RunnerPoolOutput, error) {
		_, orgID, poolID, err := h.checkOrgAdminAccess(ctx, in.OrgID, in.PoolID)
		if err != nil {
			return nil, err
		}
		if _, err := h.svc.Runners.UpdatePool(ctx, orgID, poolID, svc.RunnerPoolUpdate{
			MaxConcurrent: in.Body.MaxConcurrent, Nodes: in.Body.Nodes, Sandboxed: in.Body.Sandboxed, Enabled: in.Body.Enabled, Size: in.Body.Size,
		}); err != nil {
			return nil, runnerError(err)
		}
		pool, err := h.svc.Runners.GetPool(ctx, orgID, poolID)
		if err != nil {
			return nil, runnerError(err)
		}
		return &RunnerPoolOutput{Body: pool}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "delete-runner-pool", Method: http.MethodDelete, Path: "/api/v1/orgs/{orgId}/runner-pools/{poolId}",
		Summary: "Remove a runner pool, from GitHub too, with its runners and history", Tags: []string{tag}, Security: sec,
		DefaultStatus: http.StatusNoContent,
	}, func(ctx context.Context, in *RunnerPoolPathInput) (*struct{}, error) {
		_, orgID, poolID, err := h.checkOrgAdminAccess(ctx, in.OrgID, in.PoolID)
		if err != nil {
			return nil, err
		}
		return nil, runnerError(h.svc.Runners.DeletePool(ctx, orgID, poolID))
	})

	huma.Register(api, huma.Operation{
		OperationID: "list-runner-jobs", Method: http.MethodGet, Path: "/api/v1/orgs/{orgId}/runner-pools/{poolId}/jobs",
		Summary: "A pool's jobs: those open now, or its history a page at a time, filtered", Tags: []string{tag}, Security: sec,
	}, func(ctx context.Context, in *RunnerJobsInput) (*RunnerJobsOutput, error) {
		_, orgID, poolID, err := h.checkOrgMemberAccess(ctx, in.OrgID, in.PoolID)
		if err != nil {
			return nil, err
		}
		q := svc.RunnerJobQuery{Open: in.State == "open", Limit: in.Limit, Before: in.Before, Repo: in.Repo, Result: in.Result, Node: in.Node}
		if in.After != "" {
			t, err := time.Parse(time.RFC3339Nano, in.After)
			if err != nil {
				return nil, huma.Error422UnprocessableEntity("after is not a time")
			}
			q.After = &t
		}
		page, err := h.svc.Runners.ListJobs(ctx, orgID, poolID, q)
		if err != nil {
			return nil, runnerError(err)
		}
		return &RunnerJobsOutput{Body: page}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "get-runner-pool-summary", Method: http.MethodGet, Path: "/api/v1/orgs/{orgId}/runner-pools/{poolId}/summary",
		Summary: "A pool's last 24 hours, and what its history may be filtered by", Tags: []string{tag}, Security: sec,
	}, func(ctx context.Context, in *RunnerPoolPathInput) (*RunnerSummaryOutput, error) {
		_, orgID, poolID, err := h.checkOrgMemberAccess(ctx, in.OrgID, in.PoolID)
		if err != nil {
			return nil, err
		}
		sum, err := h.svc.Runners.Summary(ctx, orgID, poolID)
		if err != nil {
			return nil, runnerError(err)
		}
		return &RunnerSummaryOutput{Body: sum}, nil
	})

	huma.Register(api, huma.Operation{
		OperationID: "start-runner", Method: http.MethodPost, Path: "/api/v1/orgs/{orgId}/runner-pools/{poolId}/runners",
		Summary: "Start one runner for a pool now; it takes the pool's next job, then exits", Tags: []string{tag}, Security: sec,
		DefaultStatus: http.StatusCreated,
	}, func(ctx context.Context, in *RunnerPoolPathInput) (*StartRunnerOutput, error) {
		_, orgID, poolID, err := h.checkOrgAdminAccess(ctx, in.OrgID, in.PoolID)
		if err != nil {
			return nil, err
		}
		name, err := h.svc.Runners.StartRunner(ctx, orgID, poolID)
		if err != nil {
			return nil, runnerError(err)
		}
		out := &StartRunnerOutput{}
		out.Body.Name = name
		return out, nil
	})
}
