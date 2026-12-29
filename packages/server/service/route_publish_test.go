package service_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (e tcpEnv) httpRoute(t *testing.T, hostname string, paused bool) *meshdb.Route {
	t.Helper()
	var gateway meshdb.Node
	require.NoError(t, e.gdb.First(&gateway, "name = ?", "gateway").Error)
	port := 8080
	route, err := e.svcs.Routes.Create(context.Background(), service.CreateRouteInput{
		OrgID: e.org.ID, ProjectID: e.project.ID, Hostname: hostname, Paused: paused,
		Targets: []service.TargetInput{{Path: "/", NodeID: &gateway.ID, Port: port}},
	})
	require.NoError(t, err)
	return route
}

// A route is live by default, as creating one always was. Paused, it keeps its
// targets but no certificate is authorised for it, and publishing brings it
// back, recording who did.
func TestRoutePublishAndPause(t *testing.T) {
	ctx := context.Background()
	e := newTCPEnv(t)
	me := uuid.New()

	live := e.httpRoute(t, "live.example.com", false)
	assert.True(t, live.Published)
	require.NoError(t, e.gdb.Model(live).Update("custom_domain_verified", true).Error)
	assert.True(t, e.svcs.Routes.HasRoute(ctx, "live.example.com"))
	assert.True(t, e.svcs.Routes.IsCustomDomainVerified(ctx, "live.example.com"))

	paused, err := e.svcs.Routes.SetPublished(ctx, live.ID, e.project.ID, false, me)
	require.NoError(t, err)
	assert.False(t, paused.Published)
	assert.Len(t, paused.Targets, 1, "pausing keeps the targets")
	require.NotNil(t, paused.PublishedChangedBy)
	assert.Equal(t, me, *paused.PublishedChangedBy)
	assert.False(t, e.svcs.Routes.HasRoute(ctx, "live.example.com"), "a paused route gets no certificate")
	assert.False(t, e.svcs.Routes.IsCustomDomainVerified(ctx, "live.example.com"))

	back, err := e.svcs.Routes.SetPublished(ctx, live.ID, e.project.ID, true, me)
	require.NoError(t, err)
	assert.True(t, back.Published)
	assert.True(t, e.svcs.Routes.HasRoute(ctx, "live.example.com"))

	// Created paused, it is stored paused: GORM would otherwise drop the false
	// and write the column default.
	prepared := e.httpRoute(t, "prepared.example.com", true)
	var stored meshdb.Route
	require.NoError(t, e.gdb.First(&stored, "id = ?", prepared.ID).Error)
	assert.False(t, stored.Published)
	assert.False(t, e.svcs.Routes.HasRoute(ctx, "prepared.example.com"))

	// Another project cannot publish it.
	other, err := e.svcs.Projects.Create(ctx, e.org.ID, "other", "other")
	require.NoError(t, err)
	_, err = e.svcs.Routes.SetPublished(ctx, prepared.ID, other.ID, true, me)
	assert.Error(t, err)
}

// Routes that existed before the column was added are live afterwards, so an
// upgrade takes nothing offline.
func TestExistingRoutesArePublishedAfterUpgrade(t *testing.T) {
	e := newTCPEnv(t)
	route := e.httpRoute(t, "old.example.com", false)

	require.NoError(t, e.gdb.Migrator().DropColumn(&meshdb.Route{}, "published"))
	require.NoError(t, meshdb.Migrate(e.gdb))

	var stored meshdb.Route
	require.NoError(t, e.gdb.First(&stored, "id = ?", route.ID).Error)
	assert.True(t, stored.Published)
}

// A paused TCP route keeps its port reserved and reports itself paused;
// publishing puts it back to pending until the gateway opens the listener.
func TestTCPRoutePublishAndPause(t *testing.T) {
	ctx := context.Background()
	e := newTCPEnv(t)
	var gateway meshdb.Node
	require.NoError(t, e.gdb.First(&gateway, "name = ?", "gateway").Error)

	route, err := e.create(7000, service.CreateTCPRouteInput{NodeID: &gateway.ID, NodePort: 9000, Paused: true})
	require.NoError(t, err)
	assert.False(t, route.Published)
	assert.Equal(t, meshdb.TCPRoutePaused, route.Status)

	_, err = e.create(7000, service.CreateTCPRouteInput{NodeID: &gateway.ID, NodePort: 9001})
	assert.Error(t, err, "a paused route still holds its port")

	published, err := e.svcs.TCPRoutes.SetPublished(ctx, route.ID, e.project.ID, true, uuid.New())
	require.NoError(t, err)
	assert.True(t, published.Published)
	assert.Equal(t, meshdb.TCPRoutePending, published.Status)
}

// The HTTP twin of TestATargetFromAnotherOrgIsNotFound: a route's targets are
// resolved in the route's own organisation, whether the target is a service or
// another route to redirect to.
func TestAnHTTPTargetFromAnotherOrgIsNotFound(t *testing.T) {
	ctx := context.Background()
	e := newTCPEnv(t)

	other := meshdb.Organization{Name: "other-http", Slug: "other-http"}
	require.NoError(t, e.gdb.Create(&other).Error)
	otherProject, err := e.svcs.Projects.Create(ctx, other.ID, "other-http", "other-http")
	require.NoError(t, err)
	otherSvc, err := e.svcs.Workloads.Create(ctx, otherProject.ID, service.CreateWorkloadInput{
		Name: "theirs", Type: meshdb.ServiceTypeApplication, Image: "nginx:1.27",
	})
	require.NoError(t, err)
	otherRoute, err := e.svcs.Routes.Create(ctx, service.CreateRouteInput{
		OrgID: other.ID, ProjectID: otherProject.ID, Hostname: "theirs.example.com",
	})
	require.NoError(t, err)

	mine := e.httpRoute(t, "mine.example.com", false)

	_, err = e.svcs.Routes.AddTarget(ctx, mine.ID, service.TargetInput{Path: "/x", ServiceID: &otherSvc.ID})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "service not found")

	_, err = e.svcs.Routes.AddTarget(ctx, mine.ID, service.TargetInput{Path: "/y", RedirectRouteID: &otherRoute.ID})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redirect target route not found")

	// Named beside a redirect, a node would be stored and read again later.
	otherNode := meshdb.Node{OrganizationID: other.ID, Name: "theirs-http", TailscaleIP: "100.64.9.10", Status: "online"}
	require.NoError(t, e.gdb.Create(&otherNode).Error)
	next := e.httpRoute(t, "next.example.com", false)
	_, err = e.svcs.Routes.AddTarget(ctx, mine.ID, service.TargetInput{Path: "/z", RedirectRouteID: &next.ID, NodeID: &otherNode.ID})
	require.ErrorContains(t, err, "no such node in this organization")
}

// A migration creates services stopped and their routes paused, so neither has
// an address until the group moves. A paused route therefore has to be
// creatable without one, and publishing is where it has to become true.
func TestAPausedRouteMayWaitForItsAddress(t *testing.T) {
	ctx := context.Background()
	e := newTCPEnv(t)

	svc, err := e.svcs.Workloads.Create(ctx, e.project.ID, service.CreateWorkloadInput{
		Name: "web", Type: meshdb.ServiceTypeApplication, Image: "nginx:1.27",
	})
	require.NoError(t, err)

	// Without the flag, a service that has never deployed is refused.
	_, err = e.svcs.Routes.Create(ctx, service.CreateRouteInput{
		OrgID: e.org.ID, ProjectID: e.project.ID, Hostname: "eager.example.com",
		Targets: []service.TargetInput{{Path: "/", ServiceID: &svc.ID}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "has not been deployed yet")

	// Paused, it is kept with the target unresolved.
	route, err := e.svcs.Routes.Create(ctx, service.CreateRouteInput{
		OrgID: e.org.ID, ProjectID: e.project.ID, Hostname: "waiting.example.com", Paused: true,
		Targets: []service.TargetInput{{Path: "/", ServiceID: &svc.ID, AllowUnresolved: true}},
	})
	require.NoError(t, err)
	require.Len(t, route.Targets, 1)
	assert.Equal(t, 0, route.Targets[0].TargetPort, "an unresolved target has no port yet")
	assert.False(t, route.Published)

	// Publishing it while it still cannot resolve is refused: better a failed
	// publish than a hostname that answers nothing.
	_, err = e.svcs.Routes.SetPublished(ctx, route.ID, e.project.ID, true, uuid.New())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "has not been deployed yet")

	// Once the service has a published port - which a deploy assigns - the
	// publish resolves it.
	var port meshdb.ServicePort
	require.NoError(t, e.gdb.First(&port, "service_id = ?", svc.ID).Error)
	require.NoError(t, e.gdb.Model(&meshdb.ServicePort{}).Where("id = ?", port.ID).
		Updates(map[string]any{"node_port": 31555, "is_public": true, "is_http": true, "is_primary": true}).Error)

	published, err := e.svcs.Routes.SetPublished(ctx, route.ID, e.project.ID, true, uuid.New())
	require.NoError(t, err)
	assert.True(t, published.Published)
	require.Len(t, published.Targets, 1)
	assert.Equal(t, 31555, published.Targets[0].TargetPort, "publishing resolved the address")
	assert.NotEmpty(t, published.Targets[0].TargetIP)
}

// A route that names a service's own port keeps to it: made routable if it
// was not - a compose port published on loopback, which Dokploy's Traefik still
// served a domain on - and reached again when the paused route is published,
// rather than whichever port is primary.
func TestARouteKeepsToThePortItNamed(t *testing.T) {
	ctx := context.Background()
	e := newTCPEnv(t)
	svc, err := e.svcs.Workloads.Create(ctx, e.project.ID, service.CreateWorkloadInput{
		Name: "ui", Type: meshdb.ServiceTypeApplication, Image: "nginx:1"})
	require.NoError(t, err)
	require.NoError(t, e.gdb.Where("service_id = ?", svc.ID).Delete(&meshdb.ServicePort{}).Error)
	require.NoError(t, e.gdb.Create(&[]meshdb.ServicePort{
		{ServiceID: svc.ID, Name: "api", Port: 9000, IsHTTP: true, IsPublic: true, IsPrimary: true},
		{ServiceID: svc.ID, Name: "web", Port: 80, IsHTTP: true},
	}).Error)

	route, err := e.svcs.Routes.Create(ctx, service.CreateRouteInput{
		OrgID: e.org.ID, ProjectID: e.project.ID, Hostname: "ui.example.com", Paused: true,
		Targets: []service.TargetInput{{Path: "/", ServiceID: &svc.ID, Port: 80, AllowUnresolved: true}},
	})
	require.NoError(t, err)
	require.Len(t, route.Targets, 1)
	assert.Equal(t, 80, route.Targets[0].ServicePort)
	var web meshdb.ServicePort
	require.NoError(t, e.gdb.First(&web, "service_id = ? AND port = 80", svc.ID).Error)
	assert.True(t, web.IsPublic, "the port a route names is routable")

	// The deploy assigns NodePorts; publishing then resolves the named port.
	require.NoError(t, e.gdb.Model(&meshdb.ServicePort{}).Where("service_id = ? AND port = 80", svc.ID).Update("node_port", 30080).Error)
	require.NoError(t, e.gdb.Model(&meshdb.ServicePort{}).Where("service_id = ? AND port = 9000", svc.ID).Update("node_port", 30900).Error)
	live, err := e.svcs.Routes.SetPublished(ctx, route.ID, e.project.ID, true, uuid.New())
	require.NoError(t, err)
	assert.Equal(t, 30080, live.Targets[0].TargetPort, "the named port, not the primary one")
}

// A port the service never declared is declared by the route that names it:
// a compose service Traefik reached on its container port with no ports: at all.
func TestARouteDeclaresThePortItNames(t *testing.T) {
	ctx := context.Background()
	e := newTCPEnv(t)
	svc, err := e.svcs.Workloads.Create(ctx, e.project.ID, service.CreateWorkloadInput{
		Name: "pgadmin", Type: meshdb.ServiceTypeApplication, Image: "dpage/pgadmin4"})
	require.NoError(t, err)

	route, err := e.svcs.Routes.Create(ctx, service.CreateRouteInput{
		OrgID: e.org.ID, ProjectID: e.project.ID, Hostname: "pga.example.com", Paused: true,
		Targets: []service.TargetInput{{Path: "/", ServiceID: &svc.ID, Port: 80, AllowUnresolved: true}},
	})
	require.NoError(t, err)
	assert.Equal(t, 80, route.Targets[0].ServicePort)
	var sp meshdb.ServicePort
	require.NoError(t, e.gdb.First(&sp, "service_id = ? AND port = 80", svc.ID).Error)
	assert.True(t, sp.IsPublic && sp.IsHTTP)
}
