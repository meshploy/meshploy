package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type shareWorld struct {
	svcs               *service.Services
	db                 *gorm.DB
	org                uuid.UUID
	admin, ravi, priya meshdb.User
	laptop, gateway    meshdb.Node
}

func newShareWorld(t *testing.T) *shareWorld {
	t.Helper()
	db := newTestDB(t)
	w := &shareWorld{svcs: newServices(db), db: db}
	w.org = seedOrg(t, db, "acme", nil)
	for _, u := range []struct {
		p    *meshdb.User
		name string
		role meshdb.MemberRole
	}{{&w.admin, "admin", meshdb.RoleOwner}, {&w.ravi, "ravi", meshdb.RoleMember}, {&w.priya, "priya", meshdb.RoleMember}} {
		*u.p = meshdb.User{Username: u.name, Email: u.name + "@acme.test"}
		require.NoError(t, db.Create(u.p).Error)
		require.NoError(t, db.Create(&meshdb.OrganizationMember{OrganizationID: w.org, UserID: u.p.ID, Role: u.role}).Error)
	}
	require.NoError(t, db.Create(&meshdb.Domain{OrganizationID: w.org, BaseDomain: "acme.test", Verified: true, IsPrimary: true, DNSMode: "ondemand"}).Error)
	w.laptop = meshdb.Node{OrganizationID: w.org, Name: "ravi-laptop", TailscaleIP: "100.64.0.7", Status: meshdb.NodeOnline,
		MeshRole: meshdb.MeshRoleMesh, OwnerID: &w.ravi.ID}
	require.NoError(t, db.Create(&w.laptop).Error)
	w.gateway = meshdb.Node{OrganizationID: w.org, Name: "gw", TailscaleIP: "100.64.0.1", Status: meshdb.NodeOnline, K3sRole: meshdb.K3sRoleServer}
	require.NoError(t, db.Create(&w.gateway).Error)
	return w
}

func shareStatus(err error) int {
	if se, ok := err.(huma.StatusError); ok {
		return se.GetStatus()
	}
	return 0
}

// A member shares a port of their own laptop with a colleague: the address is
// derived, the share is a route to that machine and port in their personal
// project, only the people named (and the owner) are granted it, and it ends
// by itself after a day.
func TestAMemberSharesAPortOfTheirOwnMachine(t *testing.T) {
	ctx := context.Background()
	w := newShareWorld(t)

	sh, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000, With: []string{"Priya@acme.test"}})
	require.NoError(t, err)
	assert.Equal(t, "3000-ravi.internal.acme.test", sh.Hostname)
	assert.False(t, sh.Public)
	assert.Equal(t, w.laptop.ID, sh.NodeID)
	assert.Equal(t, 3000, sh.Port)
	assert.Equal(t, []string{"priya@acme.test"}, sh.With)
	require.NotNil(t, sh.ExpiresAt)
	assert.WithinDuration(t, time.Now().Add(24*time.Hour), *sh.ExpiresAt, time.Minute)

	var route meshdb.Route
	require.NoError(t, w.db.Preload("Targets").First(&route, "id = ?", sh.ID).Error)
	assert.Equal(t, meshdb.RouteZoneInternal, route.Zone)
	assert.Equal(t, "ravi's ravi-laptop", route.SharedFrom)
	require.Len(t, route.Targets, 1)
	assert.Equal(t, "100.64.0.7", route.Targets[0].TargetIP)

	var project meshdb.Project
	require.NoError(t, w.db.First(&project, "id = ?", route.ProjectID).Error)
	require.NotNil(t, project.PersonalOf)
	assert.Equal(t, w.ravi.ID, *project.PersonalOf)

	var granted []uuid.UUID
	w.db.Model(&meshdb.ResourcePermission{}).Where("resource_type = ? AND resource_id = ?", meshdb.ResourceRoute, sh.ID).Pluck("user_id", &granted)
	assert.ElementsMatch(t, []uuid.UUID{w.ravi.ID, w.priya.ID}, granted)

	// The same port shared again gets the next free name, in the same
	// personal project.
	again, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: w.laptop.ID.String(), Port: 3000})
	require.NoError(t, err)
	assert.Equal(t, "3000-ravi-2.internal.acme.test", again.Hostname)
	var personal int64
	w.db.Model(&meshdb.Project{}).Where("personal_of = ?", w.ravi.ID).Count(&personal)
	assert.EqualValues(t, 1, personal)

	list, err := w.svcs.Shares.List(ctx, w.org, w.ravi.ID, false)
	require.NoError(t, err)
	assert.Len(t, list, 2)
	priyas, err := w.svcs.Shares.List(ctx, w.org, w.priya.ID, false)
	require.NoError(t, err)
	assert.Empty(t, priyas, "a share made with someone is not theirs")
	withPriya, err := w.svcs.Shares.ListWithMe(ctx, w.org, w.priya.ID)
	require.NoError(t, err)
	require.Len(t, withPriya, 1, "but it is shared with them")
	assert.Equal(t, "ravi", withPriya[0].Owner)
	withRavi, err := w.svcs.Shares.ListWithMe(ctx, w.org, w.ravi.ID)
	require.NoError(t, err)
	assert.Empty(t, withRavi, "one's own shares are not shared with one")
}

// A machine given a name is shown and found by it, and its hostname still finds it.
// A machine joined to a project shares from it for whoever may deploy in its
// production, that alone being enough; seeing it is not.
func TestSharingFromAProjectTakesDeployInProduction(t *testing.T) {
	ctx := context.Background()
	w := newShareWorld(t)
	shop := meshdb.Project{OrganizationID: w.org, Name: "shop", Slug: "shop"}
	require.NoError(t, w.db.Create(&shop).Error)
	require.NoError(t, w.db.Model(&w.laptop).Update("project_id", shop.ID).Error)
	grant := func(a meshdb.ResourceAction) {
		require.NoError(t, w.db.Create(&meshdb.ResourcePermission{OrganizationID: w.org, UserID: w.ravi.ID,
			ResourceType: meshdb.ResourceProduction, ResourceID: shop.ID, Action: a}).Error)
	}

	grant(meshdb.ActionView)
	_, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000})
	assert.Equal(t, 403, shareStatus(err), "view alone: %v", err)
	grant(meshdb.ActionDeploy)
	_, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000})
	require.NoError(t, err)
}

func TestASharedMachineIsCalledByItsGivenName(t *testing.T) {
	ctx := context.Background()
	w := newShareWorld(t)
	require.NoError(t, w.db.Model(&meshdb.Node{}).Where("id = ?", w.laptop.ID).Update("display_name", "ravis-mac").Error)

	sh, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravis-mac", Port: 3000})
	require.NoError(t, err)
	assert.Equal(t, "ravis-mac", sh.NodeName)
	var route meshdb.Route
	require.NoError(t, w.db.First(&route, "id = ?", sh.ID).Error)
	assert.Equal(t, "ravi's ravis-mac", route.SharedFrom, "the page a visitor sees names it as its owner does")

	_, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3001})
	require.NoError(t, err, "its hostname still finds it")
	list, err := w.svcs.Shares.List(ctx, w.org, w.ravi.ID, false)
	require.NoError(t, err)
	require.Len(t, list, 2)
	for _, l := range list {
		assert.Equal(t, "ravis-mac", l.NodeName)
	}
}

func TestASharesRules(t *testing.T) {
	ctx := context.Background()
	w := newShareWorld(t)

	// Only from a machine of your own.
	_, err := w.svcs.Shares.Create(ctx, w.org, w.priya.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000})
	assert.Equal(t, 403, shareStatus(err), "%v", err)
	_, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "gw", Port: 22})
	assert.Equal(t, 403, shareStatus(err), "%v", err)

	// Only with people in the organisation.
	_, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000, With: []string{"stranger@else.test"}})
	assert.Equal(t, 422, shareStatus(err), "%v", err)

	// A member shares on the internet only where the organisation allows it.
	_, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000, Public: true})
	assert.Equal(t, 403, shareStatus(err), "%v", err)
	require.NoError(t, w.db.Model(&meshdb.Organization{}).Where("id = ?", w.org).Update("members_share_publicly", true).Error)
	pub, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000, Public: true, Name: "Demo App"})
	require.NoError(t, err)
	assert.Equal(t, "demo-app-ravi.acme.test", pub.Hostname)
	assert.True(t, pub.Public)
	var grants int64
	w.db.Model(&meshdb.ResourcePermission{}).Where("resource_id = ?", pub.ID).Count(&grants)
	assert.Zero(t, grants, "a public share names nobody")

	// Lifetimes: bounded, or until stopped by name.
	_, err = w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 4000, For: 90 * 24 * time.Hour})
	assert.Equal(t, 422, shareStatus(err), "%v", err)
	kept, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 4000, UntilStopped: true})
	require.NoError(t, err)
	assert.Nil(t, kept.ExpiresAt)

	// Another member can neither see nor stop it; an admin can do both.
	_, err = w.svcs.Shares.Get(ctx, w.org, w.priya.ID, kept.ID, true)
	assert.Equal(t, 404, shareStatus(err), "%v", err)
	assert.Equal(t, 404, shareStatus(w.svcs.Shares.Stop(ctx, w.org, w.priya.ID, kept.ID)))
	_, err = w.svcs.Shares.List(ctx, w.org, w.priya.ID, true)
	assert.Equal(t, 403, shareStatus(err), "%v", err)
	all, err := w.svcs.Shares.List(ctx, w.org, w.admin.ID, true)
	require.NoError(t, err)
	assert.Len(t, all, 2)

	// Extending gives a new end from now.
	ext, err := w.svcs.Shares.Extend(ctx, w.org, w.ravi.ID, kept.ID, 2*time.Hour, false)
	require.NoError(t, err)
	require.NotNil(t, ext.ExpiresAt)
	assert.WithinDuration(t, time.Now().Add(2*time.Hour), *ext.ExpiresAt, time.Minute)

	// Stopping removes the route and what it granted.
	require.NoError(t, w.svcs.Shares.Stop(ctx, w.org, w.admin.ID, pub.ID))
	var left int64
	w.db.Model(&meshdb.Route{}).Where("id = ?", pub.ID).Count(&left)
	assert.Zero(t, left)
}

// A share whose time is up is stopped by itself, with what it granted; one
// kept until stopped stays.
func TestAnExpiredShareStopsByItself(t *testing.T) {
	ctx := context.Background()
	w := newShareWorld(t)
	short, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 3000, With: []string{"priya@acme.test"}})
	require.NoError(t, err)
	kept, err := w.svcs.Shares.Create(ctx, w.org, w.ravi.ID, service.ShareInput{Node: "ravi-laptop", Port: 4000, UntilStopped: true})
	require.NoError(t, err)
	require.NoError(t, w.db.Model(&meshdb.Route{}).Where("id = ?", short.ID).Update("share_expires_at", time.Now().Add(-time.Minute)).Error)

	n, err := w.svcs.Shares.StopExpired(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	var routes []uuid.UUID
	w.db.Model(&meshdb.Route{}).Where("share_owner_id IS NOT NULL").Pluck("id", &routes)
	assert.Equal(t, []uuid.UUID{kept.ID}, routes)
	var grants int64
	w.db.Model(&meshdb.ResourcePermission{}).Where("resource_id = ?", short.ID).Count(&grants)
	assert.Zero(t, grants)
}
