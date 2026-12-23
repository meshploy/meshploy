package handler

import (
	"errors"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/middleware"
)

// A database's password is its superuser's: someone who may only view the
// database is not given it, and may not query it on Postgres, where even a
// SELECT can read the server's files. Whoever may change it gets both.
func TestOnlyWhoMayChangeADatabaseGetsItsPassword(t *testing.T) {
	h, orgIDStr, adminCtx, memberCtx := setupClusterAuthz(t)
	orgID := uuid.MustParse(orgIDStr)
	gdb := h.svc.DB

	project := db.Project{OrganizationID: orgID, Name: "Shop", Slug: "shop"}
	if err := gdb.Create(&project).Error; err != nil {
		t.Fatal(err)
	}
	pid := project.ID.String()
	newDatabase := func(name string, engine db.DatabaseEngine) db.Service {
		svc := db.Service{ProjectID: project.ID, Name: name, Slug: name, Type: db.ServiceTypeDatabase}
		if err := gdb.Create(&svc).Error; err != nil {
			t.Fatal(err)
		}
		dc := db.DatabaseConfig{ServiceID: svc.ID, Engine: engine, Version: "16", Slug: name, DBName: "app", DBUser: "app", DBPassword: "s3cret"}
		if err := gdb.Create(&dc).Error; err != nil {
			t.Fatal(err)
		}
		return svc
	}
	pg := newDatabase("pg", db.DatabasePostgres)
	cache := newDatabase("cache", db.DatabaseRedis)

	memberID, _ := middleware.UserFromContext(memberCtx)
	for _, s := range []db.Service{pg, cache} {
		if err := h.svc.Permissions.Grant(adminCtx, orgID, memberID, s.ID, db.ResourceService, db.ActionView); err != nil {
			t.Fatal(err)
		}
	}
	path := func(s db.Service) *WorkloadPathInput {
		return &WorkloadPathInput{OrgID: orgIDStr, ProjectID: pid, ServiceID: s.ID.String()}
	}
	query := func(s db.Service) *DBQueryInput {
		in := &DBQueryInput{OrgID: orgIDStr, ProjectID: pid, ServiceID: s.ID.String()}
		in.Body.Query, in.Body.ReadOnly = "SELECT 1", true
		return in
	}
	forbidden := func(err error) bool {
		var se huma.StatusError
		return errors.As(err, &se) && se.GetStatus() == 403
	}

	got, err := h.GetDatabaseConfig(memberCtx, path(pg))
	if err != nil {
		t.Fatal(err)
	}
	if got.Body.DBPassword != "" || !got.Body.PasswordHidden || got.Body.DBUser != "app" {
		t.Errorf("a viewer's database config: password %q hidden %v user %q", got.Body.DBPassword, got.Body.PasswordHidden, got.Body.DBUser)
	}
	if _, err := h.DBQuery(memberCtx, query(pg)); !forbidden(err) {
		t.Errorf("a viewer queried Postgres: %v", err)
	}
	// Elsewhere a read-only query needs only view: it gets past the check and
	// fails on reaching a database this test does not run.
	if _, err := h.DBQuery(memberCtx, query(cache)); err == nil || forbidden(err) {
		t.Errorf("a viewer's read-only Redis command was not let through: %v", err)
	}

	admin, err := h.GetDatabaseConfig(adminCtx, path(pg))
	if err != nil || admin.Body.DBPassword != "s3cret" || admin.Body.PasswordHidden {
		t.Errorf("the admin's database config: %v %+v", err, admin)
	}
	if _, err := h.DBQuery(adminCtx, query(pg)); forbidden(err) {
		t.Errorf("the admin was refused a query: %v", err)
	}

	if err := h.svc.Permissions.Grant(adminCtx, orgID, memberID, pg.ID, db.ResourceService, db.ActionUpdate); err != nil {
		t.Fatal(err)
	}
	got, err = h.GetDatabaseConfig(memberCtx, path(pg))
	if err != nil || got.Body.DBPassword != "s3cret" || got.Body.PasswordHidden {
		t.Errorf("an editor's database config: %v %+v", err, got)
	}
	if _, err := h.DBQuery(memberCtx, query(pg)); forbidden(err) {
		t.Errorf("an editor was refused a query: %v", err)
	}
}
