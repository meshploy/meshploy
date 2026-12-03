package service_test

import (
	"context"
	"testing"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/require"
)

// A person asks what they may connect to from their own machines: a member
// sees a database only once it is switched on for their machines, an admin
// sees every one, nobody sees a password, and a web app stays with its routes.
func TestWhatAPersonMayReachFromTheirMachines(t *testing.T) {
	ctx := context.Background()
	svcs, orgID, ownerID, gdb := setupAgentFixture(t)

	ravi := meshdb.User{Username: "ravi", Email: "ravi@example.com", Kind: meshdb.UserHuman}
	require.NoError(t, gdb.Create(&ravi).Error)
	_, err := svcs.Orgs.AddMember(ctx, orgID, service.AddMemberInput{Email: ravi.Email, Role: meshdb.RoleMember})
	require.NoError(t, err)
	_, err = svcs.Nodes.Register(ctx, orgID, "gw-1", "100.64.0.1", meshdb.K3sRoleServer)
	require.NoError(t, err)

	shop := meshdb.Project{OrganizationID: orgID, Name: "shop", Slug: "shop"}
	ops := meshdb.Project{OrganizationID: orgID, Name: "ops", Slug: "ops"}
	require.NoError(t, gdb.Create(&shop).Error)
	require.NoError(t, gdb.Create(&ops).Error)
	pg := meshdb.Service{ProjectID: shop.ID, Name: "orders-db", Slug: "orders-db", Type: meshdb.ServiceTypeDatabase}
	web := meshdb.Service{ProjectID: shop.ID, Name: "web", Slug: "web"}
	cache := meshdb.Service{ProjectID: ops.ID, Name: "cache", Slug: "cache", Type: meshdb.ServiceTypeDatabase}
	for _, s := range []*meshdb.Service{&pg, &web, &cache} {
		require.NoError(t, gdb.Create(s).Error)
	}
	require.NoError(t, gdb.Create(&meshdb.DatabaseConfig{ServiceID: pg.ID, Engine: meshdb.DatabasePostgres, Version: "16",
		DBName: "orders", DBUser: "shop", DBPassword: "s3cret"}).Error)
	require.NoError(t, gdb.Create(&meshdb.ServicePort{ServiceID: pg.ID, Name: "pg", Port: 5432, IsPublic: true, NodePort: 31432}).Error)
	require.NoError(t, gdb.Create(&meshdb.TCPRoute{OrganizationID: orgID, ProjectID: shop.ID, GatewayPort: 15432, ServiceID: &pg.ID,
		ServicePort: 5432, Zone: meshdb.TCPZoneMesh}).Error)
	require.NoError(t, gdb.Create(&meshdb.ServicePort{ServiceID: web.ID, Name: "http", Port: 3000, IsHTTP: true, IsPublic: true, NodePort: 30300}).Error)
	require.NoError(t, gdb.Create(&meshdb.ServicePort{ServiceID: cache.ID, Name: "redis", Port: 6379, IsPublic: true, NodePort: 30379}).Error)
	require.NoError(t, svcs.Permissions.Grant(ctx, orgID, ravi.ID, shop.ID, meshdb.ResourceProject, meshdb.ActionView))

	names := func(list []service.Reachable) []string {
		out := []string{}
		for _, r := range list {
			out = append(out, r.Name)
		}
		return out
	}

	// Ravi's database is not his to connect to until it is switched on.
	mine, err := svcs.MeshAccess.MyReach(ctx, orgID, ravi.ID, false)
	require.NoError(t, err)
	require.Empty(t, names(mine), "the web app is opened at its routes, and the database is not switched on")

	require.NoError(t, svcs.MeshAccess.SetReach(ctx, orgID, ravi.ID, meshdb.ResourceService, pg.ID, true))
	mine, err = svcs.MeshAccess.MyReach(ctx, orgID, ravi.ID, false)
	require.NoError(t, err)
	require.Equal(t, []string{"orders-db"}, names(mine), "another project's database is not his")
	db := mine[0]
	require.True(t, db.Database)
	require.Equal(t, "postgres", db.Engine)
	require.Equal(t, "orders", db.DBName)
	require.Equal(t, "shop", db.DBUser)
	require.Equal(t, "switched on for your machines", db.Why)
	require.Equal(t, service.ReachEndpoint{Host: "100.64.0.1", Port: 15432, On: "gateway"}, db.Endpoints[0], "its TCP route first")
	require.Equal(t, 31432, db.Endpoints[1].Port)

	// An admin reaches every database listening on the mesh.
	all, err := svcs.MeshAccess.MyReach(ctx, orgID, ownerID, true)
	require.NoError(t, err)
	require.Equal(t, []string{"cache", "orders-db"}, names(all))
}
