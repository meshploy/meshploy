package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
)

// A service's variables are one block of KEY=VALUE lines that the API stores
// and replaces whole. These tools change one line of it and list its names,
// so an agent can add a variable beside values it must not read (an API key
// someone typed into the console) without reading and resending them. The
// block is read and written here, inside the tool: no value reaches the
// agent, and none is echoed back.

// envLineKey is the name a line of the block sets, as the API reads it:
// blank lines, comments and lines without "=" set none.
func envLineKey(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", false
	}
	name, _, ok := strings.Cut(line, "=")
	name = strings.TrimSpace(name)
	return name, ok && name != ""
}

// envBlockKeys are the names a block sets, in order, each once.
func envBlockKeys(block string) []string {
	seen := map[string]bool{}
	var keys []string
	for _, line := range strings.Split(block, "\n") {
		if k, ok := envLineKey(line); ok && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	return keys
}

// setEnvLine gives key the value in block: on the line that set it first,
// with any later lines setting it removed so the value is the one that
// counts, or on a new last line. Every other line is kept as it was.
func setEnvLine(block, key, value string) (string, bool) {
	lines := strings.Split(block, "\n")
	out := make([]string, 0, len(lines)+1)
	found := false
	for _, line := range lines {
		if k, ok := envLineKey(line); ok && k == key {
			if !found {
				out = append(out, key+"="+value)
				found = true
			}
			continue
		}
		out = append(out, line)
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	if !found {
		out = append(out, key+"="+value)
	}
	return strings.Join(out, "\n") + "\n", found
}

// unsetEnvLine removes every line setting key from block.
func unsetEnvLine(block, key string) (string, bool) {
	lines := strings.Split(block, "\n")
	out := make([]string, 0, len(lines))
	found := false
	for _, line := range lines {
		if k, ok := envLineKey(line); ok && k == key {
			found = true
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), found
}

// checkEnvKey refuses a name the block could not hold as one variable.
func checkEnvKey(key string) error {
	if key == "" {
		return fmt.Errorf("key is required")
	}
	if strings.ContainsAny(key, "= \t\r\n") || strings.HasPrefix(key, "#") {
		return fmt.Errorf("key %q cannot hold \"=\", spaces or line breaks, or start with \"#\"", key)
	}
	return nil
}

// envBlock reads and writes a service's runtime block, or its build block
// when build is set.
type envBlock struct {
	s                    *srv
	projectID, serviceID string
	build                bool
}

func (b envBlock) kind() string {
	if b.build {
		return "build variables"
	}
	return "runtime variables"
}

func (b envBlock) get() (string, error) {
	if b.build {
		return b.s.c.GetBuildEnvVars(b.s.orgID, b.projectID, b.serviceID)
	}
	return b.s.c.GetEnvVars(b.s.orgID, b.projectID, b.serviceID)
}

func (b envBlock) put(block string) error {
	if b.build {
		return b.s.c.SetBuildEnvVars(b.s.orgID, b.projectID, b.serviceID, block)
	}
	return b.s.c.SetEnvVars(b.s.orgID, b.projectID, b.serviceID, block)
}

func (s *srv) envBlockFor(req mcp.CallToolRequest) (envBlock, string, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	svc, err := s.c.GetServiceByName(s.orgID, projectID, mcp.ParseString(req, "service_id", ""))
	if err != nil {
		return envBlock{}, "", err
	}
	return envBlock{s: s, projectID: projectID, serviceID: svc.ID, build: mcp.ParseBoolean(req, "build", false)}, svc.Name, nil
}

func (s *srv) handleSetEnvVar(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	key := strings.TrimSpace(mcp.ParseString(req, "key", ""))
	value := mcp.ParseString(req, "value", "")
	if err := checkEnvKey(key); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if strings.ContainsAny(value, "\r\n") {
		return mcp.NewToolResultError("value cannot hold a line break"), nil
	}
	b, name, err := s.envBlockFor(req)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	block, err := b.get()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	next, changed := setEnvLine(block, key, value)
	if err := b.put(next); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	verb := "added to"
	if changed {
		verb = "changed in"
	}
	return mcp.NewToolResultText(fmt.Sprintf("%s %s %s's %s; the others are unchanged", key, verb, name, b.kind())), nil
}

func (s *srv) handleDeleteEnvVar(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	key := strings.TrimSpace(mcp.ParseString(req, "key", ""))
	if err := checkEnvKey(key); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	b, name, err := s.envBlockFor(req)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	block, err := b.get()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	next, found := unsetEnvLine(block, key)
	if !found {
		return mcp.NewToolResultError(fmt.Sprintf("%s's %s do not set %s", name, b.kind(), key)), nil
	}
	if err := b.put(next); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("%s removed from %s's %s; the others are unchanged", key, name, b.kind())), nil
}

// envResult is a block as a get tool answers: whole, or its names alone.
func envResult(block string, keysOnly bool) *mcp.CallToolResult {
	if !keysOnly {
		return mcp.NewToolResultText(block)
	}
	return mcp.NewToolResultText(strings.Join(envBlockKeys(block), "\n"))
}
