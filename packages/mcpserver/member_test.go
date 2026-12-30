package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/meshploy/packages/client"
)

// remove_org_member takes what it is named by name, and says what stayed, named
// or not.
func TestRemovingAMemberSaysWhatStayed(t *testing.T) {
	var sent map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/orgs/org-1/nodes", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "n-laptop", "name": "bob-laptop", "owner_id": "u-bob", "mesh_role": "mesh"},
			{"id": "n-desk", "name": "bob-desk", "owner_id": "u-bob", "mesh_role": "mesh"},
		})
	})
	mux.HandleFunc("GET /api/v1/orgs/org-1/agents", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "a-bot", "name": "deploy-bot", "tokens": []map[string]any{
			{"id": "t-prod", "name": "lovable-prod", "created_by": "u-bob"},
		}}})
	})
	mux.HandleFunc("DELETE /api/v1/orgs/org-1/members/u-bob", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sent)
		// It took the laptop and not the token.
		_ = json.NewEncoder(w).Encode(map[string]any{"removed_nodes": []string{"n-laptop"}, "revoked_agent_tokens": []string{}})
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()
	s := &srv{c: client.New(ts.URL, "t"), orgID: "org-1"}

	// A name that is none of theirs removes nobody.
	var req mcp.CallToolRequest
	req.Params.Arguments = map[string]any{"user_id": "u-bob", "remove_machines": "nope"}
	if res, err := s.handleRemoveOrgMember(t.Context(), req); err != nil || !res.IsError || sent != nil {
		t.Fatalf("%v %+v, sent %v; want a refusal and nothing sent", err, res, sent)
	}

	req.Params.Arguments = map[string]any{"user_id": "u-bob", "remove_machines": "bob-laptop, ", "revoke_agent_tokens": "lovable-prod"}
	res, err := s.handleRemoveOrgMember(t.Context(), req)
	if err != nil || res.IsError {
		t.Fatalf("%v %+v", err, res)
	}
	want := map[string]any{"remove_nodes": []any{"n-laptop"}, "revoke_agent_tokens": []any{"t-prod"}}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent %v, want %v", sent, want)
	}
	if got := res.Content[0].(mcp.TextContent).Text; got != "Removed u-bob from the organisation. What leaves the mesh does so within a minute, or once Headscale answers. Still on the mesh: bob-desk. An admin can remove them on the Nodes page. Still working: lovable-prod (deploy-bot). An admin can revoke them on the Connectors page." {
		t.Errorf("said %q", got)
	}
}

// A grant that comes from elsewhere says where, in both lists: it is changed there.
func TestListedPermissionsSayWhereTheyComeFrom(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"user_id":"u-bob","action":"view","via":{"label":"team","name":"Ops"}},{"user_id":"u-bob","action":"deploy"}]`))
	}))
	defer ts.Close()
	s := &srv{c: client.New(ts.URL, "t"), orgID: "org-1"}
	var req mcp.CallToolRequest
	req.Params.Arguments = map[string]any{"user_id": "u-bob", "resource_type": "project", "resource_id": "p-1"}
	for name, list := range map[string]func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error){
		"member": s.handleListMemberPermissions, "resource": s.handleListResourcePermissions,
	} {
		res, err := list(t.Context(), req)
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %+v", name, err, res)
		}
		if got := res.Content[0].(mcp.TextContent).Text; strings.Count(got, `"via"`) != 1 || !strings.Contains(got, `"Ops"`) {
			t.Errorf("%s: %s", name, got)
		}
	}
}
