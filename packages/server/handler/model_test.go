package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
)

// Someone given staging alone sees production's model, which staging may use,
// but neither what production does with it nor how to download it.
func TestAModelShowsWhatItsReaderMaySee(t *testing.T) {
	f := newReauthFixture(t)
	_, f.api = humatest.New(t)
	f.h.Register(f.api)
	prod := db.Project{OrganizationID: f.org.ID, Name: "shop", Slug: "shop"}
	must(t, f.database.Create(&prod).Error)
	staging := db.Project{OrganizationID: f.org.ID, Name: "shop", Slug: "shop-staging", EnvName: "staging", ParentProjectID: &prod.ID, EnvLevel: 1}
	must(t, f.database.Create(&staging).Error)
	node := db.Node{OrganizationID: f.org.ID, Name: "n1"}
	must(t, f.database.Create(&node).Error)
	m := db.Model{ProjectID: prod.ID, Name: "faces", Source: db.ModelURL, StorageGB: 1, SpecHash: "x",
		Files: []db.ModelFile{{Path: "faces.pt", URL: "https://files.example/faces.pt?signature=opens-it"}}}
	must(t, f.database.Create(&m).Error)
	for _, p := range []db.Project{prod, staging} {
		s := db.Service{ProjectID: p.ID, Name: "in-" + p.Slug, Type: db.ServiceTypeApplication}
		must(t, f.database.Create(&s).Error)
		must(t, f.database.Create(&db.ServiceModel{ServiceID: s.ID, ModelID: m.ID, MountPath: "/m"}).Error)
		must(t, f.database.Create(&db.ModelCopy{ModelID: m.ID, ProjectID: p.ID, NodeID: node.ID, SpecHash: "x", ClaimName: p.Slug, Status: db.ModelReady}).Error)
		must(t, f.database.Create(&db.ModelAPI{ServiceID: s.ID, ModelID: &m.ID}).Error)
	}
	admin, viewer := f.person(t, "admin", db.RoleAdmin), f.person(t, "viewer", db.RoleMember)
	must(t, f.database.Create(&db.ResourcePermission{OrganizationID: f.org.ID, UserID: viewer, ResourceType: db.ResourceProject, ResourceID: staging.ID, Action: db.ActionView}).Error)

	see := func(who uuid.UUID) modelDTO {
		t.Helper()
		resp := f.api.GetCtx(f.session(t, who, 0), "/api/v1/orgs/"+f.org.ID.String()+"/projects/"+staging.ID.String()+"/models/"+m.ID.String())
		if resp.Code != http.StatusOK {
			t.Fatalf("%d %s", resp.Code, resp.Body)
		}
		var d modelDTO
		must(t, json.Unmarshal(resp.Body.Bytes(), &d))
		return d
	}
	d := see(viewer)
	if len(d.Services) != 1 || d.Services[0].ServiceName != "in-shop-staging" || d.Elsewhere != 1 || len(d.Copies) != 1 || len(d.APIs) != 1 || d.APIs[0].Name != "in-shop-staging" {
		t.Errorf("a reader of staging sees %+v", d)
	}
	if d.Files[0].URL != "https://files.example" || !d.Files[0].RunsCode {
		t.Errorf("its file: %+v", d.Files[0])
	}
	d = see(admin)
	if len(d.Services) != 2 || d.Elsewhere != 0 || len(d.Copies) != 2 || len(d.APIs) != 2 || d.Files[0].URL != "https://files.example/faces.pt?signature=opens-it" {
		t.Errorf("an admin sees %+v", d)
	}
}
