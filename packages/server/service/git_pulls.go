package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/meshploy/packages/db"
)

// Pull requests on GitLab, which calls them merge requests, and on Gitea and
// Forgejo, read with the connection's own token.

// gitCallError is an answer that was not a success.
type gitCallError struct {
	provider string
	status   int
	text     string
}

func (e gitCallError) Error() string {
	return fmt.Sprintf("%s returned %d: %s", e.provider, e.status, strings.TrimSpace(e.text))
}

// gitProviderLabel is a provider's name as people write it.
func gitProviderLabel(provider string) string {
	switch provider {
	case "github":
		return "GitHub"
	case "gitlab":
		return "GitLab"
	case "gitea":
		return "Gitea"
	case "bitbucket":
		return "Bitbucket"
	}
	return provider
}

// call makes one call to a GitLab or Gitea connection's API, path being what
// follows its version. A refused token is renewed once.
func (s *GitIntegrationService) call(ctx context.Context, gi *db.GitIntegration, method, path string, in, out any) error {
	base := strings.TrimRight(gi.BaseURL, "/") + "/api/v1"
	if gi.Provider == "gitlab" {
		base = gitLabBase(gi.BaseURL) + "/api/v4"
	}
	var body []byte
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = b
	}
	for _, renew := range []bool{false, true} {
		token, err := s.resolveOAuthToken(ctx, gi, renew)
		if errors.Is(err, errUnauthorized) {
			return errGitTokenExpired
		}
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", hookAuthScheme(gi.Provider)+" "+token)
		req.Header.Set("Accept", "application/json")
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := gitHubClient.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusUnauthorized && !renew && gi.AuthMethod == "oauth" {
			resp.Body.Close()
			continue
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			return errGitTokenExpired
		}
		if resp.StatusCode >= 300 {
			text, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
			return gitCallError{provider: gitProviderLabel(gi.Provider), status: resp.StatusCode, text: string(text)}
		}
		if out == nil {
			return nil
		}
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return errGitTokenExpired
}

// gitLabProject addresses a project by its path, slashes encoded.
func gitLabProject(repo string) string {
	return "/projects/" + url.PathEscape(strings.Trim(repo, "/"))
}

// openMergeRequests lists every open merge request of a GitLab project.
func (s *GitIntegrationService) openMergeRequests(ctx context.Context, gi *db.GitIntegration, repo string) ([]PullRequest, error) {
	var out []PullRequest
	for page := 1; ; page++ {
		var got []struct {
			IID             int       `json:"iid"`
			Title           string    `json:"title"`
			WebURL          string    `json:"web_url"`
			SourceBranch    string    `json:"source_branch"`
			SHA             string    `json:"sha"`
			SourceProjectID int64     `json:"source_project_id"` // null once a fork is deleted
			TargetProjectID int64     `json:"target_project_id"`
			UpdatedAt       time.Time `json:"updated_at"`
		}
		// GitLab keeps the list's answers for hours, by a time that not every
		// push moves, and would name an old commit. Asked for the labels'
		// details, it answers afresh.
		path := fmt.Sprintf("%s/merge_requests?state=opened&with_labels_details=true&order_by=created_at&sort=asc&per_page=100&page=%d", gitLabProject(repo), page)
		if err := s.call(ctx, gi, http.MethodGet, path, nil, &got); err != nil {
			return nil, fmt.Errorf("list merge requests: %w", err)
		}
		// An empty page is the only end every server agrees on: one may cap a
		// page below what was asked for.
		if len(got) == 0 {
			return out, nil
		}
		for _, m := range got {
			out = append(out, PullRequest{
				Number: m.IID, Title: m.Title, URL: m.WebURL, Branch: m.SourceBranch, Commit: m.SHA,
				Fork:      m.SourceProjectID == 0 || m.SourceProjectID != m.TargetProjectID,
				UpdatedAt: m.UpdatedAt,
			})
		}
	}
}

// openGiteaPulls lists every open pull request of a Gitea repository.
func (s *GitIntegrationService) openGiteaPulls(ctx context.Context, gi *db.GitIntegration, repo string) ([]PullRequest, error) {
	var out []PullRequest
	for page := 1; ; page++ {
		var got []struct {
			Number    int       `json:"number"`
			Title     string    `json:"title"`
			HTMLURL   string    `json:"html_url"`
			UpdatedAt time.Time `json:"updated_at"`
			Head      struct {
				Ref    string `json:"ref"`
				SHA    string `json:"sha"`
				RepoID int64  `json:"repo_id"`
			} `json:"head"`
			Base struct {
				RepoID int64 `json:"repo_id"`
			} `json:"base"`
		}
		path := fmt.Sprintf("/repos/%s/pulls?state=open&sort=oldest&limit=50&page=%d", strings.Trim(repo, "/"), page)
		if err := s.call(ctx, gi, http.MethodGet, path, nil, &got); err != nil {
			return nil, fmt.Errorf("list pull requests: %w", err)
		}
		if len(got) == 0 {
			return out, nil
		}
		for _, p := range got {
			out = append(out, PullRequest{
				Number: p.Number, Title: p.Title, URL: p.HTMLURL, Branch: p.Head.Ref, Commit: p.Head.SHA,
				// Anyone who can read a repository can push to refs/for there,
				// which opens a pull request that names the repository as its
				// own source. It has no branch, and what it has is a stranger's.
				Fork:      p.Head.RepoID == 0 || p.Head.RepoID != p.Base.RepoID || strings.HasPrefix(p.Head.Ref, "refs/"),
				UpdatedAt: p.UpdatedAt,
			})
		}
	}
}

// ─── Comments ─────────────────────────────────────────────────────────────────

// tokenComments writes comments on GitLab and Gitea, as whoever the
// connection's token belongs to.
type tokenComments struct{ git *GitIntegrationService }

// commentPaths are where a pull request's comments are listed and added, and
// where one of them is.
func commentPaths(gi *db.GitIntegration, repo string, number int, id int64) (all, one string) {
	if gi.Provider == "gitlab" {
		all = fmt.Sprintf("%s/merge_requests/%d/notes", gitLabProject(repo), number)
		return all, fmt.Sprintf("%s/%d", all, id)
	}
	issues := "/repos/" + strings.Trim(repo, "/") + "/issues"
	return fmt.Sprintf("%s/%d/comments", issues, number), fmt.Sprintf("%s/comments/%d", issues, id)
}

func (c tokenComments) put(ctx context.Context, gi *db.GitIntegration, repo string, number int, id int64, marker, body string) (int64, time.Time, error) {
	if id == 0 {
		found, err := c.find(ctx, gi, repo, number, marker)
		if err != nil {
			return 0, time.Time{}, refusedOrGone(err, false)
		}
		id = found
	}
	all, one := commentPaths(gi, repo, number, id)
	method, path := http.MethodPost, all
	if id != 0 {
		method, path = http.MethodPatch, one
		if gi.Provider == "gitlab" {
			method = http.MethodPut
		}
	}
	var out struct {
		ID        int64     `json:"id"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	if err := c.git.call(ctx, gi, method, path, map[string]string{"body": body}, &out); err != nil {
		return 0, time.Time{}, refusedOrGone(err, id != 0)
	}
	return out.ID, out.UpdatedAt, nil
}

func (c tokenComments) remove(ctx context.Context, gi *db.GitIntegration, repo string, number int, id int64) error {
	_, one := commentPaths(gi, repo, number, id)
	return refusedOrGone(c.git.call(ctx, gi, http.MethodDelete, one, nil, nil), true)
}

// find is the comment with marker that the token's owner wrote, 0 for none:
// anyone can write the marker in a comment of theirs.
func (c tokenComments) find(ctx context.Context, gi *db.GitIntegration, repo string, number int, marker string) (int64, error) {
	var me struct {
		ID int64 `json:"id"`
	}
	if err := c.git.call(ctx, gi, http.MethodGet, "/user", nil, &me); err != nil {
		return 0, err
	}
	type person struct {
		ID int64 `json:"id"`
	}
	all, _ := commentPaths(gi, repo, number, 0)
	seen := int64(0)
	for page := 1; ; page++ {
		var got []struct {
			ID     int64  `json:"id"`
			Body   string `json:"body"`
			Author person `json:"author"` // GitLab
			User   person `json:"user"`   // Gitea
		}
		path := fmt.Sprintf("%s?per_page=100&limit=50&page=%d", all, page)
		if err := c.git.call(ctx, gi, http.MethodGet, path, nil, &got); err != nil {
			return 0, err
		}
		// Gitea answers every page with all of them.
		if len(got) == 0 || got[0].ID == seen {
			return 0, nil
		}
		seen = got[0].ID
		for _, m := range got {
			if m.Author.ID+m.User.ID == me.ID && strings.HasPrefix(m.Body, marker) {
				return m.ID, nil
			}
		}
	}
}

// refusedOrGone reads what a comment's error means to a preview. One comment
// that is not found is gone; a pull request that is not found is an error.
func refusedOrGone(err error, one bool) error {
	var answer gitCallError
	if errors.As(err, &answer) {
		switch {
		case answer.status == http.StatusForbidden:
			return commentRefused{}
		case answer.status == http.StatusNotFound && one:
			return errCommentGone
		}
	}
	return err
}
