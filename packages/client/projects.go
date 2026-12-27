package client

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type Project struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	CreatedAt string `json:"created_at"`
	// Levels are those below production, on the list alone.
	Levels []EnvironmentLevel `json:"levels,omitempty"`
}

// level is one of p's levels, as the project it is to every other call.
func (p Project) level(l EnvironmentLevel) Project {
	return Project{ID: l.ProjectID, Name: p.Name + " (" + l.Name + ")", Slug: l.Namespace}
}

// WithLevels lists each project followed by its levels. A server too old to
// send their slugs has its projects alone listed.
func WithLevels(projects []Project) []Project {
	var all []Project
	for _, p := range projects {
		all = append(all, p)
		for _, l := range p.Levels {
			if l.Namespace != "" {
				all = append(all, p.level(l))
			}
		}
	}
	return all
}

func (c *Client) ListProjects(orgID string) ([]Project, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]Project](resp)
}

// CreateProject makes a project, deriving its slug from the name: the slug is
// the Kubernetes namespace, which the API requires, constrained to [a-z0-9-].
func (c *Client) CreateProject(orgID, name string) (*Project, error) {
	return c.CreateProjectWithSlug(orgID, name, ProjectSlug(name))
}

// CreateProjectWithSlug makes a project with a slug the caller chooses.
func (c *Client) CreateProjectWithSlug(orgID, name, slug string) (*Project, error) {
	return c.CreateProjectSandboxed(orgID, name, slug, nil)
}

// CreateProjectSandboxed makes a project, saying whether it starts sandboxed;
// nil leaves it to the organization's setting.
func (c *Client) CreateProjectSandboxed(orgID, name, slug string, sandboxed *bool) (*Project, error) {
	body := map[string]any{"name": name, "slug": slug}
	if sandboxed != nil {
		body["sandboxed"] = *sandboxed
	}
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects", body)
	if err != nil {
		return nil, err
	}
	return decodePtr[Project](resp)
}

// ProjectSlug turns a project name into a name Kubernetes accepts: lower case,
// spaces and underscores as hyphens, and nothing else but letters, digits and
// hyphens. The same rule the server applies to a service name.
func ProjectSlug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '_' || r == '-' || r == '.':
			b.WriteRune('-')
		}
	}
	slug := strings.Trim(b.String(), "-")
	for strings.Contains(slug, "--") {
		slug = strings.ReplaceAll(slug, "--", "-")
	}
	if slug == "" {
		return "project"
	}
	if len(slug) > 50 {
		slug = strings.Trim(slug[:50], "-")
	}
	return slug
}

func (c *Client) DeleteProject(orgID, projectID string) error {
	return c.doNoContent("DELETE", "/api/v1/orgs/"+orgID+"/projects/"+projectID)
}

func (c *Client) UpdateProject(orgID, projectID, name string) (*Project, error) {
	resp, err := c.do("PATCH", "/api/v1/orgs/"+orgID+"/projects/"+projectID, map[string]string{"name": name})
	if err != nil {
		return nil, err
	}
	return decodePtr[Project](resp)
}

// GetProjectBySlugOrID resolves a project by ID or slug, and no level: what
// deletes or renames a project must not reach one. GetProjectOrLevel does.
func (c *Client) GetProjectBySlugOrID(orgID, ref string) (*Project, error) {
	projects, err := c.ListProjects(orgID)
	if err != nil {
		return nil, err
	}
	return findProject(projects, ref)
}

func findProject(projects []Project, ref string) (*Project, error) {
	for i, p := range projects {
		if p.ID == ref || p.Slug == ref {
			return &projects[i], nil
		}
	}
	return nil, ErrNotFound("project", ref)
}

// EnvironmentLevel is one level of a project; ProjectID is the level's own.
type EnvironmentLevel struct {
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

// ListEnvironments lists the levels of a project the caller may open,
// production first; a 403 when there is none.
func (c *Client) ListEnvironments(orgID, projectID string) ([]EnvironmentLevel, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/environments", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]EnvironmentLevel](resp)
}

// GetProjectOrLevel resolves a project, or an environment level of one, by ID
// or slug, a pull request's preview (shop-pr-12) included.
func (c *Client) GetProjectOrLevel(orgID, ref string) (*Project, error) {
	projects, err := c.ListProjects(orgID)
	if err != nil {
		return nil, err
	}
	if p, err := findProject(WithLevels(projects), ref); err == nil {
		return p, nil
	}
	// An older server lists its levels without their slugs. A level's slug is its namespace, made of
	// its project's slug and the name it was created with, which a rename
	// leaves as it is.
	var seen []string
	for _, p := range projects {
		if !strings.HasPrefix(ref, p.Slug+"-") {
			continue
		}
		levels, err := c.ListEnvironments(orgID, p.ID)
		// One closed to the caller holds none of theirs: look under the next.
		var status *StatusError
		if errors.As(err, &status) && status.Code == http.StatusForbidden {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, l := range levels {
			if l.Namespace == ref {
				level := p.level(l)
				return &level, nil
			}
			if l.Namespace != p.Slug {
				seen = append(seen, l.Namespace+" ("+l.Name+")")
			}
		}
	}
	// A pull request's preview is a level no list of levels holds.
	for _, p := range projects {
		name, ok := strings.CutPrefix(ref, p.Slug+"-")
		if !ok || !strings.HasPrefix(name, "pr-") {
			continue
		}
		previews, err := c.ListPreviews(orgID, p.ID)
		if err != nil {
			continue // a server without previews, or a project closed to the caller
		}
		for _, v := range previews {
			if v.LevelID != "" && v.LevelName == name {
				return &Project{ID: v.LevelID, Name: p.Name + " (" + name + ")", Slug: ref}, nil
			}
		}
	}
	if len(seen) > 0 {
		return nil, fmt.Errorf("%w; the levels there: %s", ErrNotFound("project", ref), strings.Join(seen, ", "))
	}
	return nil, ErrNotFound("project", ref)
}

// SandboxState is whether a project's, or a level's, pods run on gVisor, and
// whether a rule requires it.
type SandboxState struct {
	On       bool   `json:"on"`
	Required bool   `json:"required"`
	Why      string `json:"why,omitempty"`
}

// SandboxOverview is the organization's prepared nodes and sandboxed projects.
type SandboxOverview struct {
	Nodes    []string `json:"nodes"`
	Projects []struct {
		ID        string `json:"id"`
		ProjectID string `json:"project_id"`
		Name      string `json:"name"`
		Level     string `json:"level,omitempty"`
		Required  bool   `json:"required"`
	} `json:"projects"`
}

func (c *Client) GetSandboxOverview(orgID string) (*SandboxOverview, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/sandbox", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[SandboxOverview](resp)
}

func (c *Client) GetProjectSandbox(orgID, projectID string) (*SandboxState, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/sandbox", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[SandboxState](resp)
}

// SetProjectSandbox switches a project, or a level, in or out of the sandbox.
// Its running workloads move at once: services roll, databases restart.
func (c *Client) SetProjectSandbox(orgID, projectID string, on bool) (*SandboxState, error) {
	resp, err := c.do("PUT", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/sandbox", map[string]bool{"on": on})
	if err != nil {
		return nil, err
	}
	return decodePtr[SandboxState](resp)
}
