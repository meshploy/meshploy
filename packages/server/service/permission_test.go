package service_test

import (
	"context"
	"errors"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"gorm.io/gorm"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupPermissionFixture creates an org with one owner and one member, plus a project.
func setupPermissionFixture(t *testing.T) (svcs *service.Services, orgID, ownerID, memberID, projectID string) {
	t.Helper()
	ctx := context.Background()
	db := newTestDB(t)
	svcs = newServices(db)

	owner, err := svcs.Auth.Register(ctx, service.RegisterInput{
		Username: "owner",
		Email:    "owner@example.com",
		Password: "password123",
	})
	require.NoError(t, err)
	ownerID = owner.ID.String()

	// Grab the org created by Register
	orgs, err := svcs.Orgs.ListForUser(ctx, owner.ID)
	require.NoError(t, err)
	require.Len(t, orgs, 1)
	orgID = orgs[0].ID.String()

	// Create a member user and add to the org
	member, err := svcs.Orgs.AcceptInvitation(ctx, func() string {
		inv, err2 := svcs.Orgs.CreateInvitation(ctx, orgs[0].ID, owner.ID, "member@example.com", meshdb.RoleMember)
		require.NoError(t, err2)
		return inv.Token
	}(), "member", "password123")
	require.NoError(t, err)
	memberID = member.ID.String()

	// Create a project
	project, err := svcs.Projects.Create(ctx, orgs[0].ID, "test-project", "test-project")
	require.NoError(t, err)
	projectID = project.ID.String()

	return
}

func TestPermissionGrant(t *testing.T) {
	ctx := context.Background()
	svcs, orgID, _, memberID, projectID := setupPermissionFixture(t)

	oID := parseUUID(t, orgID)
	mID := parseUUID(t, memberID)
	pID := parseUUID(t, projectID)

	t.Run("grant creates a permission row", func(t *testing.T) {
		err := svcs.Permissions.Grant(ctx, oID, mID, pID, meshdb.ResourceProject, meshdb.ActionView)
		require.NoError(t, err)

		perms, err := svcs.Permissions.ListForUser(ctx, oID, mID)
		require.NoError(t, err)
		require.Len(t, perms, 1)
		assert.Equal(t, meshdb.ActionView, perms[0].Action)
		assert.Equal(t, meshdb.ResourceProject, perms[0].ResourceType)
	})

	t.Run("duplicate grant is idempotent", func(t *testing.T) {
		err := svcs.Permissions.Grant(ctx, oID, mID, pID, meshdb.ResourceProject, meshdb.ActionView)
		require.NoError(t, err)

		perms, err := svcs.Permissions.ListForUser(ctx, oID, mID)
		require.NoError(t, err)
		assert.Len(t, perms, 1, "duplicate grant must not create extra rows")
	})
}

func TestPermissionRevoke(t *testing.T) {
	ctx := context.Background()
	svcs, orgID, _, memberID, projectID := setupPermissionFixture(t)

	oID := parseUUID(t, orgID)
	mID := parseUUID(t, memberID)
	pID := parseUUID(t, projectID)

	require.NoError(t, svcs.Permissions.Grant(ctx, oID, mID, pID, meshdb.ResourceProject, meshdb.ActionView))

	t.Run("revoke removes the permission row", func(t *testing.T) {
		err := svcs.Permissions.Revoke(ctx, oID, mID, pID, meshdb.ResourceProject, meshdb.ActionView)
		require.NoError(t, err)

		perms, err := svcs.Permissions.ListForUser(ctx, oID, mID)
		require.NoError(t, err)
		assert.Empty(t, perms)
	})

	t.Run("revoke on non-existent grant is a no-op", func(t *testing.T) {
		err := svcs.Permissions.Revoke(ctx, oID, mID, pID, meshdb.ResourceProject, meshdb.ActionDeploy)
		require.NoError(t, err)
	})
}

func TestCheckAccess(t *testing.T) {
	ctx := context.Background()
	svcs, orgID, ownerID, memberID, projectID := setupPermissionFixture(t)

	oID := parseUUID(t, orgID)
	owID := parseUUID(t, ownerID)
	mID := parseUUID(t, memberID)
	pID := parseUUID(t, projectID)

	t.Run("owner bypasses all checks", func(t *testing.T) {
		err := svcs.Permissions.CheckAccess(ctx, oID, owID, pID, meshdb.ResourceProject, meshdb.ActionDelete, nil)
		require.NoError(t, err)
	})

	t.Run("member denied without grant", func(t *testing.T) {
		err := svcs.Permissions.CheckAccess(ctx, oID, mID, pID, meshdb.ResourceProject, meshdb.ActionView, nil)
		require.Error(t, err)
	})

	t.Run("member allowed with direct grant", func(t *testing.T) {
		require.NoError(t, svcs.Permissions.Grant(ctx, oID, mID, pID, meshdb.ResourceProject, meshdb.ActionView))
		err := svcs.Permissions.CheckAccess(ctx, oID, mID, pID, meshdb.ResourceProject, meshdb.ActionView, nil)
		require.NoError(t, err)
	})

	t.Run("project-level grant cascades to resource", func(t *testing.T) {
		// member has project view - can view a service within it
		app, err := svcs.Workloads.Create(ctx, pID, service.CreateWorkloadInput{Name: "app", Image: "nginx:1"})
		require.NoError(t, err)
		err = svcs.Permissions.CheckAccess(ctx, oID, mID, app.ID, meshdb.ResourceService, meshdb.ActionView, &pID)
		require.NoError(t, err)

		// and nothing that is not in it, whoever asks
		other, err := svcs.Projects.Create(ctx, oID, "other", "other")
		require.NoError(t, err)
		theirs, err := svcs.Workloads.Create(ctx, other.ID, service.CreateWorkloadInput{Name: "app", Image: "nginx:1"})
		require.NoError(t, err)
		elsewhere := theirs.ID
		// Not found, as what exists nowhere, whoever asks.
		for _, who := range []uuid.UUID{mID, owID} {
			var status huma.StatusError
			require.ErrorAs(t, svcs.Permissions.CheckAccess(ctx, oID, who, elsewhere, meshdb.ResourceService, meshdb.ActionView, &pID), &status)
			assert.Equal(t, 404, status.GetStatus())
		}
	})

	t.Run("project-level grant does not allow different action", func(t *testing.T) {
		fakeServiceID := parseUUID(t, "00000000-0000-0000-0000-000000000002")
		err := svcs.Permissions.CheckAccess(ctx, oID, mID, fakeServiceID, meshdb.ResourceService, meshdb.ActionDeploy, &pID)
		require.Error(t, err, "member has project view but not deploy — service deploy should be denied")
	})
}

func TestVisibleProjectIDs(t *testing.T) {
	ctx := context.Background()
	svcs, orgID, ownerID, memberID, projectID := setupPermissionFixture(t)

	oID := parseUUID(t, orgID)
	owID := parseUUID(t, ownerID)
	mID := parseUUID(t, memberID)
	pID := parseUUID(t, projectID)

	t.Run("admin sees all projects (nil map)", func(t *testing.T) {
		ids, isAdmin, err := svcs.Permissions.VisibleProjectIDs(ctx, oID, owID)
		require.NoError(t, err)
		assert.True(t, isAdmin)
		assert.Nil(t, ids)
	})

	t.Run("member with no grants sees no projects", func(t *testing.T) {
		ids, isAdmin, err := svcs.Permissions.VisibleProjectIDs(ctx, oID, mID)
		require.NoError(t, err)
		assert.False(t, isAdmin)
		assert.Empty(t, ids)
	})

	t.Run("member with view grant sees the project", func(t *testing.T) {
		require.NoError(t, svcs.Permissions.Grant(ctx, oID, mID, pID, meshdb.ResourceProject, meshdb.ActionView))

		ids, isAdmin, err := svcs.Permissions.VisibleProjectIDs(ctx, oID, mID)
		require.NoError(t, err)
		assert.False(t, isAdmin)
		assert.True(t, ids[pID])
	})
}

// A service's list of who manages it holds members only. Someone an app is
// shared with holds a view grant on it, but is no member and never uses the
// console, so the list leaves them out.
func TestListForResourceHoldsMembersOnly(t *testing.T) {
	ctx := context.Background()
	svcs, orgID, _, gdb := setupAgentFixture(t)

	ravi := meshdb.User{Username: "ravi", Email: "ravi@example.com", Kind: meshdb.UserHuman}
	asha := meshdb.User{Username: "guest-asha", Email: "asha@example.com", Kind: "guest"}
	require.NoError(t, gdb.Create(&ravi).Error)
	require.NoError(t, gdb.Create(&asha).Error)
	_, err := svcs.Orgs.AddMember(ctx, orgID, service.AddMemberInput{Email: ravi.Email, Role: meshdb.RoleMember})
	require.NoError(t, err)
	shop := meshdb.Project{OrganizationID: orgID, Name: "shop", Slug: "shop"}
	require.NoError(t, gdb.Create(&shop).Error)
	web := meshdb.Service{ProjectID: shop.ID, Name: "web", Slug: "web"}
	require.NoError(t, gdb.Create(&web).Error)
	for _, u := range []meshdb.User{ravi, asha} {
		require.NoError(t, gdb.Create(&meshdb.ResourcePermission{OrganizationID: orgID, UserID: u.ID,
			ResourceType: meshdb.ResourceService, ResourceID: web.ID, Action: meshdb.ActionView}).Error)
	}

	rows, err := svcs.Permissions.ListForResource(ctx, orgID, meshdb.ResourceService, web.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, ravi.ID, rows[0].UserID)
}

// Actions is each action CheckAccess allows, and nothing for what is not where
// it is named, read with where it is checked once.
func TestActionsAreWhatCheckAccessAllows(t *testing.T) {
	ctx := context.Background()
	svcs, orgID, ownerID, memberID, projectID := setupPermissionFixture(t)
	oID, owID, mID, pID := parseUUID(t, orgID), parseUUID(t, ownerID), parseUUID(t, memberID), parseUUID(t, projectID)
	app, err := svcs.Workloads.Create(ctx, pID, service.CreateWorkloadInput{Name: "app", Image: "nginx:1"})
	require.NoError(t, err)
	other, err := svcs.Projects.Create(ctx, oID, "other", "other")
	require.NoError(t, err)
	theirs, err := svcs.Workloads.Create(ctx, other.ID, service.CreateWorkloadInput{Name: "app", Image: "nginx:1"})
	require.NoError(t, err)
	require.NoError(t, svcs.Permissions.Grant(ctx, oID, mID, pID, meshdb.ResourceProject, meshdb.ActionView))
	require.NoError(t, svcs.Permissions.Grant(ctx, oID, mID, app.ID, meshdb.ResourceService, meshdb.ActionDeploy))

	queries := 0
	require.NoError(t, svcs.DB.Callback().Query().After("gorm:query").Register("count", func(*gorm.DB) { queries++ }))
	require.NoError(t, svcs.DB.Callback().Row().After("gorm:row").Register("count", func(*gorm.DB) { queries++ }))
	actions := func(user, service uuid.UUID) []meshdb.ResourceAction {
		return svcs.Permissions.Actions(ctx, oID, user, service, meshdb.ResourceService, &pID)
	}
	all := []meshdb.ResourceAction{meshdb.ActionView, meshdb.ActionDeploy, meshdb.ActionCreate, meshdb.ActionUpdate, meshdb.ActionDelete}
	assert.Equal(t, all, actions(owID, app.ID))
	queries = 0
	assert.Equal(t, []meshdb.ResourceAction{meshdb.ActionView, meshdb.ActionDeploy}, actions(mID, app.ID))
	// Where the service is takes 3 queries (membership, project, service),
	// read once; each of the five actions then looks for its grants, at most
	// 3 (service, project, level's project) when none is found: 3 + 5×3 = 18
	// at worst, 15 here, against 27 when each action read where it is again.
	assert.LessOrEqual(t, queries, 15, "where the service is, checked once for all five actions")
	assert.Empty(t, actions(owID, theirs.ID), "another project's service, as owner")
	assert.Empty(t, actions(mID, theirs.ID), "another project's service, as member")
	assert.Empty(t, actions(uuid.New(), app.ID), "no member")
}

// A failure reading the database is not a refusal: it surfaces as itself, not
// as "you may not".
func TestARouteOrGroupCheckThatFailsIsNotARefusal(t *testing.T) {
	ctx := context.Background()
	svcs, orgID, _, memberID, projectID := setupPermissionFixture(t)
	oID, mID, pID := parseUUID(t, orgID), parseUUID(t, memberID), parseUUID(t, projectID)
	other, err := svcs.Projects.Create(ctx, oID, "other", "other")
	require.NoError(t, err)
	theirs, err := svcs.Workloads.Create(ctx, other.ID, service.CreateWorkloadInput{Name: "app", Image: "nginx:1"})
	require.NoError(t, err)
	var group meshdb.VariableGroup // the one each service publishes about itself
	require.NoError(t, svcs.DB.First(&group, "service_id = ?", theirs.ID).Error)

	boom := errors.New("connection lost")
	require.NoError(t, svcs.DB.Callback().Query().Before("gorm:query").Register("fail-grants", func(tx *gorm.DB) {
		if tx.Statement.Table == "resource_permissions" {
			_ = tx.AddError(boom)
		}
	}))
	assert.ErrorIs(t, svcs.Permissions.MayLeadTo(ctx, oID, mID, pID, &theirs.ID), boom)
	assert.ErrorIs(t, svcs.Permissions.Attachable(ctx, oID, mID, pID, group.ID), boom)
}
