package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
)

// Admins alone allow a phone, for a person of their organisation, and it joins
// only as that person, signed in.
func TestPhoneRoutes(t *testing.T) {
	const key, spent = "Y31sIwpBotwFnTgVwXRzcgE7", "AAAAAAAAAAAAAAAAAAAAAAAA"
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/node/register" && r.URL.Query().Get("key") != key {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"node":{"id":"7","ipAddresses":["100.64.0.7"]}}`))
	}))
	t.Cleanup(hs.Close)
	database := newAuthzTestDB(t)
	cfg := &config.Config{HeadscaleURL: hs.URL, HeadscaleKey: "key"}
	_, api := humatest.New(t)
	New(cfg, service.New(database, cfg)).registerNodeRoutes(api)

	org := db.Organization{Name: "Home", Slug: "home"}
	must(t, database.Create(&org).Error)
	person := func(name string, role db.MemberRole) uuid.UUID {
		user := db.User{Username: name, Email: name + "@example.test", Password: "x"}
		must(t, database.Create(&user).Error)
		if role != "" {
			must(t, database.Create(&db.OrganizationMember{OrganizationID: org.ID, UserID: user.ID, Role: role}).Error)
		}
		return user.ID
	}
	admin, paul, outsider := person("admin", db.RoleAdmin), person("paul", db.RoleMember), person("sam", "")

	as := func(id uuid.UUID) context.Context {
		if id == uuid.Nil {
			return context.Background()
		}
		return middleware.ContextWithCredential(middleware.ContextWithUser(context.Background(), id), middleware.CredentialSession)
	}
	allow := "/api/v1/orgs/" + org.ID.String() + "/phone-allowances"
	for _, tc := range []struct {
		what   string
		caller uuid.UUID
		path   string
		body   map[string]any
		want   int
	}{
		{"allow, signed out", uuid.Nil, allow, map[string]any{"user_id": paul}, http.StatusUnauthorized},
		{"allow, a member", paul, allow, map[string]any{"user_id": paul}, http.StatusForbidden},
		{"allow, an outsider", outsider, allow, map[string]any{"user_id": outsider}, http.StatusForbidden},
		{"allow, not a person here", admin, allow, map[string]any{"user_id": outsider}, http.StatusBadRequest},
		{"join, signed out", uuid.Nil, "/api/v1/nodes/join-phone", map[string]any{"key": key}, http.StatusUnauthorized},
		{"join, not allowed", paul, "/api/v1/nodes/join-phone", map[string]any{"key": key}, http.StatusForbidden},
		{"allow", admin, allow, map[string]any{"user_id": paul}, http.StatusOK},
		{"join, allowed for another", admin, "/api/v1/nodes/join-phone", map[string]any{"key": key}, http.StatusForbidden},
		{"join, a bad key", paul, "/api/v1/nodes/join-phone", map[string]any{"key": "../x"}, http.StatusUnprocessableEntity},
		{"join, a spent key", paul, "/api/v1/nodes/join-phone", map[string]any{"key": spent}, http.StatusUnprocessableEntity},
	} {
		if res := api.PostCtx(as(tc.caller), tc.path, tc.body); res.Code != tc.want {
			t.Errorf("%s: %d, want %d: %s", tc.what, res.Code, tc.want, res.Body)
		}
	}

	// Whose phone is awaited is known before anyone confirms, and asking
	// spends nothing.
	for caller, want := range map[uuid.UUID]string{paul: `"allowed":true`, admin: `"allowed":false`} {
		if res := api.GetCtx(as(caller), "/api/v1/nodes/join-phone"); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), want) {
			t.Errorf("is a phone awaited: %d %s, want %s", res.Code, res.Body, want)
		}
	}
	if res := api.Get("/api/v1/nodes/join-phone"); res.Code != http.StatusUnauthorized {
		t.Errorf("is a phone awaited, signed out: %d", res.Code)
	}

	cli := middleware.ContextWithCredential(as(paul), middleware.CredentialCLI)
	if res := api.PostCtx(cli, "/api/v1/nodes/join-phone", map[string]any{"key": key}); res.Code != http.StatusForbidden {
		t.Errorf("join with a CLI's token: %d, want 403: %s", res.Code, res.Body)
	}

	res := api.PostCtx(as(paul), "/api/v1/nodes/join-phone", map[string]any{"key": key})
	var got struct {
		Name        string `json:"name"`
		TailscaleIP string `json:"tailscale_ip"`
	}
	must(t, json.Unmarshal(res.Body.Bytes(), &got))
	if res.Code != http.StatusOK || got.Name != "paul-phone" || got.TailscaleIP != "100.64.0.7" {
		t.Fatalf("join: %d %s", res.Code, res.Body)
	}

	must(t, database.Model(&db.Node{}).Where("name = ?", got.Name).Update("owner_id", admin).Error)
	if res := api.PostCtx(as(admin), allow, map[string]any{"user_id": paul}); res.Code != http.StatusOK {
		t.Fatalf("allow again: %d %s", res.Code, res.Body)
	}
	if res := api.PostCtx(as(paul), "/api/v1/nodes/join-phone", map[string]any{"key": key}); res.Code != http.StatusConflict {
		t.Errorf("join, another's machine: %d %s", res.Code, res.Body)
	}
}
