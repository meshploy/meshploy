package client

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// PreviewSettings is how a project previews its pull requests.
type PreviewSettings struct {
	BaseLevelID           string     `json:"base_level_id"`
	MaxActive             int        `json:"max_active"`
	IdleDays              int        `json:"idle_days"`
	UseProductionDatabase bool       `json:"use_production_database"`
	CommentsOff           bool       `json:"comments_off"`
	CommentsRefused       string     `json:"comments_refused"`
	CommentsRefusedBy     string     `json:"comments_refused_by"`
	LastError             string     `json:"last_error"`
	CheckedAt             *time.Time `json:"checked_at"`
}

// ProjectPreviews is a project's preview settings, nil while previews are
// off, and the repositories whose pull requests it reads, or would.
type ProjectPreviews struct {
	Enabled  bool             `json:"enabled"`
	Settings *PreviewSettings `json:"settings"`
	Repos    []string         `json:"repos"`
	// ProductionServices are the services in production, databases aside, that
	// previews call.
	ProductionServices []string `json:"production_services"`
}

// SetPreviewSettingsBody is every setting: one left out goes to its default.
type SetPreviewSettingsBody struct {
	BaseLevelID           string `json:"base_level_id"`
	MaxActive             int    `json:"max_active,omitempty"`
	IdleDays              int    `json:"idle_days,omitempty"`
	UseProductionDatabase bool   `json:"use_production_database"`
	CommentsOff           bool   `json:"comments_off"`
}

// Preview is an open pull request, and the level that runs it when it has one.
type Preview struct {
	ID        string `json:"id"`
	Repo      string `json:"repo"`
	Number    int    `json:"number"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	Branch    string `json:"branch"`
	Status    string `json:"status"`
	Error     string `json:"error"`
	LevelID   string `json:"level_id"`
	LevelName string `json:"level_name"`
	Services  []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"services"`
	Hostnames []string `json:"hostnames"`
}

func previewsPath(orgID, projectID string) string {
	return "/api/v1/orgs/" + orgID + "/projects/" + projectID
}

func (c *Client) GetPreviewSettings(orgID, projectID string) (*ProjectPreviews, error) {
	resp, err := c.do("GET", previewsPath(orgID, projectID)+"/preview-settings", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[ProjectPreviews](resp)
}

// SetPreviewSettings turns previews on, or changes them. Another level to
// copy, or another rule for production's databases, makes them all again.
func (c *Client) SetPreviewSettings(orgID, projectID string, body SetPreviewSettingsBody) (*ProjectPreviews, error) {
	resp, err := c.do("PUT", previewsPath(orgID, projectID)+"/preview-settings", body)
	if err != nil {
		return nil, err
	}
	return decodePtr[ProjectPreviews](resp)
}

// DisablePreviews turns previews off and deletes the ones there are.
func (c *Client) DisablePreviews(orgID, projectID string) error {
	return c.doNoContent("DELETE", previewsPath(orgID, projectID)+"/preview-settings")
}

func (c *Client) ListPreviews(orgID, projectID string) ([]Preview, error) {
	resp, err := c.do("GET", previewsPath(orgID, projectID)+"/previews", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]Preview](resp)
}

// SyncPreviews has the open pull requests looked at now. It returns before
// that is done.
func (c *Client) SyncPreviews(orgID, projectID string) error {
	return c.doNoContent(http.MethodPost, previewsPath(orgID, projectID)+"/previews/sync")
}

// DeletePreview deletes a preview until its pull request's next push.
func (c *Client) DeletePreview(orgID, projectID, previewID string) error {
	return c.doNoContent("DELETE", previewsPath(orgID, projectID)+"/previews/"+previewID)
}

// GetProjectOf resolves a project by ID or slug, or by that of one of its
// levels, with the levels it has below production.
func (c *Client) GetProjectOf(orgID, ref string) (*Project, error) {
	projects, err := c.ListProjects(orgID)
	if err != nil {
		return nil, err
	}
	for i, p := range projects {
		if p.ID == ref || p.Slug == ref {
			return &projects[i], nil
		}
		for _, l := range p.Levels {
			if l.ProjectID == ref || (l.Namespace != "" && l.Namespace == ref) {
				return &projects[i], nil
			}
		}
	}
	if strings.Contains(ref, "-pr-") {
		return nil, fmt.Errorf("%w; give the project, not one of its previews", ErrNotFound("project", ref))
	}
	return nil, ErrNotFound("project", ref)
}
