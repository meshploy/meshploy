package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/meshploy/packages/client"
)

func TestSandboxToolsAreRegistered(t *testing.T) {
	saved := toolHooks
	t.Cleanup(func() { toolHooks = saved })
	toolHooks = nil

	ms := New(client.New("http://127.0.0.1:0", "t"), "org-1")
	res := ms.HandleMessage(context.Background(), json.RawMessage(
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	b, _ := json.Marshal(res)
	for _, tool := range []string{"get_sandbox", "set_sandbox"} {
		if !strings.Contains(string(b), `"`+tool+`"`) {
			t.Errorf("%s is not on the MCP surface", tool)
		}
	}
}

// set_sandbox reaches a project by its slug and a level by its ID, sends the
// switch as asked, and hands the API's refusal back as the tool's error.
func TestSetSandbox(t *testing.T) {
	const level, refused = "7f1c0d52-6a1e-4c1b-9d55-0c2f6f1f0a01", "7f1c0d52-6a1e-4c1b-9d55-0c2f6f1f0a02"
	var got []string
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/projects"):
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "p1", "name": "Shop", "slug": "shop"}})
		case strings.HasSuffix(r.URL.Path, "/sandbox") && r.Method == http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			got = append(got, r.URL.Path+" "+strings.TrimSpace(string(body)))
			if strings.Contains(r.URL.Path, "/projects/"+refused+"/") {
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"detail":"no node can run sandboxed projects: prepare a node first"}`)
				return
			}
			_, _ = io.WriteString(w, `{"on":true,"required":false}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(h.Close)
	s := &srv{c: client.New(h.URL, "t"), orgID: "org-1"}

	call := func(ref string) *mcp.CallToolResult {
		var req mcp.CallToolRequest
		req.Params.Arguments = map[string]any{"project_id": ref, "on": true}
		res, err := s.handleSetSandbox(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := call("shop"); res.IsError {
		t.Fatalf("by slug: %v", res.Content)
	}
	if res := call(level); res.IsError {
		t.Fatalf("a level by ID: %v", res.Content)
	}
	want := []string{
		`/api/v1/orgs/org-1/projects/p1/sandbox {"on":true}`,
		`/api/v1/orgs/org-1/projects/` + level + `/sandbox {"on":true}`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sent:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	res := call(refused)
	text, _ := json.Marshal(res.Content)
	if !res.IsError || !strings.Contains(string(text), "prepare a node first") {
		t.Errorf("a refusal should come back as the tool's error with the API's reason, got %s", text)
	}
}

// A level's slug reaches the level, except where the project itself would be
// deleted or renamed.
func TestToolsTakeALevelsSlug(t *testing.T) {
	var asked []string
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/projects"):
			_, _ = io.WriteString(w, `[{"id":"p-shop","name":"Shop","slug":"shop","levels":[{"project_id":"p-st","name":"staging","namespace":"shop-staging"}]}]`)
		case strings.HasSuffix(r.URL.Path, "/environments"):
			_, _ = io.WriteString(w, `[{"project_id":"p-st","name":"staging","namespace":"shop-staging"}]`)
		default:
			asked = append(asked, r.Method+" "+r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(h.Close)
	s := &srv{c: client.New(h.URL, "t"), orgID: "org-1"}
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "index.html"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ref := "shop-staging"
	call := func(tool func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)) *mcp.CallToolResult {
		var req mcp.CallToolRequest
		req.Params.Arguments = map[string]any{
			"project_id": ref, "path": folder, "service": "api", "emails": "ann@example.test",
			"on": true, "name": "renamed", "type": "projects", "id": "shop-staging",
		}
		asked = nil
		res, err := tool(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	for name, tool := range map[string]func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error){
		"deploy_folder": s.handleDeployFolder, "share_app": s.handleShareApp, "get_sandbox": s.handleGetSandbox, "set_sandbox": s.handleSetSandbox,
	} {
		if call(tool); len(asked) == 0 || !strings.Contains(asked[0], "/projects/p-st/") {
			t.Errorf("%s asked %v, want the level", name, asked)
		}
	}
	if text, _ := json.Marshal(call(s.handleGetResource).Content); !strings.Contains(string(text), "p-st") {
		t.Errorf("get_resource: %s, want the level", text)
	}
	if text, _ := json.Marshal(call(s.handleListResources).Content); !strings.Contains(string(text), "shop-staging") {
		t.Errorf("list_resources: %s, want the level", text)
	}
	if res := call(s.handleDeleteProject); !res.IsError || len(asked) != 0 {
		t.Errorf("delete_project reached a level: %v", asked)
	}
	if res := call(s.handleUpdateProject); !res.IsError || len(asked) != 0 {
		t.Errorf("update_project reached a level: %v", asked)
	}
	// The ID the list gives for a level is taken too.
	ref = "p-st"
	if call(s.handleDeployFolder); len(asked) == 0 || !strings.Contains(asked[0], "/projects/p-st/") {
		t.Errorf("deploy_folder by a level's ID asked %v", asked)
	}
	// A wrong level is answered with the ones there are.
	ref = "shop-qa"
	if text, _ := json.Marshal(call(s.handleSetSandbox).Content); !strings.Contains(string(text), "shop-staging (staging)") || len(asked) != 0 {
		t.Errorf("set_sandbox on no level: %s, asked %v; want the levels named", text, asked)
	}
}
