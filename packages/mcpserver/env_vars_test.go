package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/meshploy/packages/client"
)

func TestSetEnvLine(t *testing.T) {
	cases := []struct {
		name, block, key, value, want string
		changed                       bool
	}{
		{"added last", "# keys\nA=1\n\n", "B", "2", "# keys\nA=1\nB=2\n", false},
		{"added to nothing", "", "A", "1", "A=1\n", false},
		{"changed in place", "A=1\nB=2\nC=3", "B", "x", "A=1\nB=x\nC=3\n", true},
		{"spaced name", "A = 1\nB=2", "A", "9", "A=9\nB=2\n", true},
		{"later copies dropped", "A=1\nB=2\nA=3", "A", "4", "A=4\nB=2\n", true},
		{"comment kept", "# A=old\nA=1", "A", "2", "# A=old\nA=2\n", true},
	}
	for _, c := range cases {
		got, changed := setEnvLine(c.block, c.key, c.value)
		if got != c.want || changed != c.changed {
			t.Errorf("%s: got %q, %v; want %q, %v", c.name, got, changed, c.want, c.changed)
		}
	}
}

func TestUnsetEnvLineAndKeys(t *testing.T) {
	got, found := unsetEnvLine("A=1\n# B=no\nB=2\nA=3\n", "A")
	if !found || got != "# B=no\nB=2\n" {
		t.Errorf("unset: got %q, %v", got, found)
	}
	if _, found := unsetEnvLine("A=1", "B"); found {
		t.Error("unset found a name the block does not set")
	}
	keys := envBlockKeys("# C=no\nA=1\n\nB=2\nA=3\nbroken\n=x\n")
	if strings.Join(keys, ",") != "A,B" {
		t.Errorf("keys = %v", keys)
	}
}

func TestCheckEnvKey(t *testing.T) {
	for _, bad := range []string{"", "A=B", "A B", "#A", "A\nB"} {
		if checkEnvKey(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := checkEnvKey("KITE_API_KEY"); err != nil {
		t.Error(err)
	}
}

// envAPI is a service whose runtime and build blocks are held as the API
// would hold them, written whole.
func envAPI(t *testing.T, runtime, build *string) *srv {
	t.Helper()
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/services") && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "s1", "name": "web"}})
		case strings.HasSuffix(p, "/services/s1/env-vars"):
			_ = json.NewEncoder(w).Encode(map[string]string{"env_vars": *runtime})
		case strings.HasSuffix(p, "/services/s1") && r.Method == http.MethodPatch:
			var body struct {
				EnvVars string `json:"env_vars"`
			}
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &body)
			*runtime = body.EnvVars
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(p, "/build-config/env-vars") && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]string{"build_env_vars": *build})
		case strings.HasSuffix(p, "/build-config/env-vars") && r.Method == http.MethodPut:
			var body struct {
				BuildEnvVars string `json:"build_env_vars"`
			}
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &body)
			*build = body.BuildEnvVars
			_, _ = io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(h.Close)
	return &srv{c: client.New(h.URL, "t"), orgID: "org-1"}
}

func toolText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func callEnvTool(t *testing.T, h func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any) *mcp.CallToolResult {
	t.Helper()
	var req mcp.CallToolRequest
	args["project_id"], args["service_id"] = "p1", "web"
	req.Params.Arguments = args
	res, err := h(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// One variable is set beside a secret the agent never reads: the secret's
// line survives, and nothing the tools answer carries a value.
func TestEnvVarToolsKeepTheRest(t *testing.T) {
	runtime, build := "PORT=8000\nKITE_API_SECRET=s3cret\n", "NODE_ENV=production\n"
	s := envAPI(t, &runtime, &build)

	res := callEnvTool(t, s.handleSetEnvVar, map[string]any{"key": "LOG_LEVEL", "value": "debug"})
	if res.IsError || runtime != "PORT=8000\nKITE_API_SECRET=s3cret\nLOG_LEVEL=debug\n" {
		t.Fatalf("set: %q, block now %q", toolText(t, res), runtime)
	}
	if txt := toolText(t, res); strings.Contains(txt, "debug") || strings.Contains(txt, "s3cret") {
		t.Errorf("set echoed a value: %q", txt)
	}

	res = callEnvTool(t, s.handleSetEnvVar, map[string]any{"key": "NODE_ENV", "value": "staging", "build": true})
	if res.IsError || build != "NODE_ENV=staging\n" || !strings.Contains(runtime, "LOG_LEVEL=debug") {
		t.Fatalf("set build: %q, build %q", toolText(t, res), build)
	}

	res = callEnvTool(t, s.handleGetEnvVars, map[string]any{"keys_only": true})
	if txt := toolText(t, res); txt != "PORT\nKITE_API_SECRET\nLOG_LEVEL" {
		t.Errorf("keys_only = %q", txt)
	}
	res = callEnvTool(t, s.handleGetEnvVars, map[string]any{})
	if txt := toolText(t, res); !strings.Contains(txt, "PORT=8000") {
		t.Errorf("full read lost its values: %q", txt)
	}

	res = callEnvTool(t, s.handleDeleteEnvVar, map[string]any{"key": "LOG_LEVEL"})
	if res.IsError || runtime != "PORT=8000\nKITE_API_SECRET=s3cret\n" {
		t.Fatalf("delete: %q, block now %q", toolText(t, res), runtime)
	}
	if res := callEnvTool(t, s.handleDeleteEnvVar, map[string]any{"key": "MISSING"}); !res.IsError {
		t.Error("deleting a name that is not set succeeded")
	}
	if res := callEnvTool(t, s.handleSetEnvVar, map[string]any{"key": "A", "value": "1\nB=2"}); !res.IsError {
		t.Error("a value with a line break was written")
	}
}
