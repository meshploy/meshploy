package service_test

import (
	"context"
	"fmt"
	"testing"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/require"
)

// A stack's file names a git connection as its author pleases: one reserved
// for another project is not its own, as on the forms, or it would clone with
// that project's credentials. Its own project's reserved one, it builds with.
func TestAStackClonesOnlyWithAConnectionItsProjectMayUse(t *testing.T) {
	ctx := context.Background()
	svcs, orgID, projID, userID := setupStackTest(t)
	org, pid, uid := parseUUID(t, orgID), parseUUID(t, projID), parseUUID(t, userID)
	other, err := svcs.Projects.Create(ctx, org, "other", "other")
	require.NoError(t, err)

	apply := func(name string, project *meshdb.Project) (*meshdb.BuildConfig, []string) {
		conn := meshdb.GitIntegration{OrganizationID: org, ProjectID: &project.ID, Provider: "github", Name: name}
		require.NoError(t, svcs.DB.Create(&conn).Error)
		spec := fmt.Sprintf("services:\n  %s:\n    image: nginx\n    x-meshploy:\n      source:\n        git: https://github.com/acme/%s\n        integration_id: %s\n", name, name, conn.ID)
		stack, err := svcs.Stacks.Create(ctx, pid, service.CreateStackInput{Name: name, Spec: spec})
		require.NoError(t, err)
		result, err := svcs.Stacks.Apply(ctx, stack.ID, uid, nil)
		var errs []string
		if err != nil {
			errs = append(errs, err.Error())
		} else {
			for _, e := range result.Errors {
				errs = append(errs, fmt.Sprint(e))
			}
		}
		var bc meshdb.BuildConfig
		svcs.DB.Joins("JOIN services ON services.id = build_configs.service_id").Where("services.stack_id = ?", stack.ID).Limit(1).Find(&bc)
		require.True(t, bc.GitIntegrationID == nil || *bc.GitIntegrationID == conn.ID)
		return &bc, errs
	}

	bc, errs := apply("theirs", other)
	require.NotEmpty(t, errs, "another project's reserved connection is refused")
	require.Nil(t, bc.GitIntegrationID, "and not stored")

	project, err := svcs.Projects.Get(ctx, pid)
	require.NoError(t, err)
	bc, errs = apply("ours", project)
	require.Empty(t, errs)
	require.NotNil(t, bc.GitIntegrationID, "its own project's reserved connection is used")
}
