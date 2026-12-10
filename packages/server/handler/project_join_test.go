package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
)

// A member joins their own computer to a project they may deploy in, without
// being an admin. What they get must be no more than that: a token for a
// machine that joins the network only, never the cluster, and is theirs.
func TestAMemberMintsAJoinTokenForTheirOwnComputer(t *testing.T) {
	ctx := context.Background()
	database := newAuthzTestDB(t)
	svc := service.New(database)
	h := New(nil, svc)

	owner, err := svc.Auth.Register(ctx, service.RegisterInput{Username: "owner", Email: "owner@example.com", Password: "password123"})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	orgs, err := svc.Orgs.ListForUser(ctx, owner.ID)
	if err != nil || len(orgs) != 1 {
		t.Fatalf("orgs: %v", err)
	}
	org := orgs[0].ID
	space, err := svc.Projects.Create(ctx, org, "Noor", "noor")
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	other, err := svc.Projects.Create(ctx, org, "Kai", "kai")
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	member := db.User{Username: "noor", Email: "noor@example.com"}
	viewer := db.User{Username: "vic", Email: "vic@example.com"}
	for _, u := range []*db.User{&member, &viewer} {
		if err := database.Create(u).Error; err != nil {
			t.Fatalf("user: %v", err)
		}
		if err := database.Create(&db.OrganizationMember{OrganizationID: org, UserID: u.ID, Role: db.RoleMember}).Error; err != nil {
			t.Fatalf("member: %v", err)
		}
	}
	grants := []db.ResourcePermission{
		{OrganizationID: org, UserID: member.ID, ResourceType: db.ResourceProject, ResourceID: space.ID, Action: db.ActionView},
		{OrganizationID: org, UserID: member.ID, ResourceType: db.ResourceProject, ResourceID: space.ID, Action: db.ActionDeploy},
		{OrganizationID: org, UserID: viewer.ID, ResourceType: db.ResourceProject, ResourceID: space.ID, Action: db.ActionView},
	}
	for i := range grants {
		if err := database.Create(&grants[i]).Error; err != nil {
			t.Fatalf("grant: %v", err)
		}
	}

	as := func(user uuid.UUID) humatest.TestAPI {
		_, api := humatest.New(t)
		api.UseMiddleware(func(hc huma.Context, next func(huma.Context)) {
			next(huma.WithContext(hc, middleware.ContextWithUser(hc.Context(), user)))
		})
		h.registerNodeRoutes(api)
		return api
	}
	base := "/api/v1/orgs/" + org.String()
	join := func(project uuid.UUID) string { return base + "/projects/" + project.String() + "/join-tokens" }
	body := map[string]any{"label": "Noor's MacBook"}

	api := as(member.ID)
	resp := api.Post(join(space.ID), body)
	if resp.Code != http.StatusOK {
		t.Fatalf("a member who may deploy: got %d, want 200: %s", resp.Code, resp.Body.String())
	}
	var minted struct {
		Token     string     `json:"token"`
		MeshRole  string     `json:"mesh_role"`
		ProjectID *uuid.UUID `json:"project_id"`
		CreatedBy *uuid.UUID `json:"created_by"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &minted); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if minted.Token == "" || minted.MeshRole != string(db.MeshRoleMesh) {
		t.Errorf("token %q role %q: want a token for a mesh-only machine", minted.Token, minted.MeshRole)
	}
	if minted.ProjectID == nil || *minted.ProjectID != space.ID {
		t.Errorf("project %v, want %v", minted.ProjectID, space.ID)
	}
	if minted.CreatedBy == nil || *minted.CreatedBy != member.ID {
		t.Errorf("created by %v, want the member", minted.CreatedBy)
	}

	for _, c := range []struct {
		name string
		api  humatest.TestAPI
		path string
	}{
		{"a member with no grant on the project", api, join(other.ID)},
		{"a member who may only view", as(viewer.ID), join(space.ID)},
		{"a member asking the admins' endpoint", api, base + "/node-provisioning-tokens"},
	} {
		if code := c.api.Post(c.path, body).Code; code < 400 || code >= 500 {
			t.Errorf("%s: got %d, want refused", c.name, code)
		}
	}

	// Registering with it as a cluster node is refused before the token is
	// spent, and hands out nothing; as a mesh-only machine it is the member's.
	refused := api.Post("/api/v1/nodes/self-register", map[string]any{
		"token": minted.Token, "name": "noor-mac", "tailscale_ip": "100.64.0.40", "mesh_role": "workload",
	})
	if refused.Code != http.StatusUnprocessableEntity {
		t.Fatalf("joining the cluster with it: got %d, want 422: %s", refused.Code, refused.Body.String())
	}
	var leak struct {
		K3sToken string `json:"k3s_token"`
	}
	_ = json.Unmarshal(refused.Body.Bytes(), &leak)
	if leak.K3sToken != "" {
		t.Fatal("a refused registration handed out the cluster's join token")
	}
	// Asking for no role, which on Linux would mean a cluster node.
	if r := api.Post("/api/v1/nodes/self-register", map[string]any{
		"token": minted.Token, "name": "noor-mac", "tailscale_ip": "100.64.0.40",
	}); r.Code != http.StatusOK {
		t.Fatalf("joining as a mesh-only machine: got %d: %s", r.Code, r.Body.String())
	}
	var node db.Node
	if err := database.Where("name = ?", "noor-mac").First(&node).Error; err != nil {
		t.Fatalf("node: %v", err)
	}
	if node.MeshRole != db.MeshRoleMesh || node.OwnerID == nil || *node.OwnerID != member.ID ||
		node.ProjectID == nil || *node.ProjectID != space.ID {
		t.Errorf("node role %q owner %v project %v: want mesh, the member, the project", node.MeshRole, node.OwnerID, node.ProjectID)
	}
}
