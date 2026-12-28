package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
)

// The comment a preview keeps on its pull request.
//
// There is one, edited as the preview changes, so a pull request's people are
// told of it once. What it says is worked out from the rows and compared with
// what it said last, whatever changed them. Anyone who reads the repository
// reads it: it names services and addresses, and never gives an error's text.

const (
	// previewCommentPoll is how often comments are compared with their previews.
	previewCommentPoll = 10 * time.Second
	// previewCommentRetry is how long a comment the provider did not take is left.
	previewCommentRetry = 3 * time.Minute
	// previewCommentTime bounds one pass over a project, which holds its lock.
	previewCommentTime = 20 * time.Second
	// previewOwnActivity is how near our own edit a pull request's last
	// activity is taken to be that edit.
	previewOwnActivity = time.Minute
)

// errCommentGone is a comment someone deleted.
var errCommentGone = errors.New("the comment is gone")

// commentRefused is a connection that may not write on pull requests: a GitHub
// App by its slug, and any other by its name.
type commentRefused struct{ provider, name string }

func (e commentRefused) Error() string {
	return "the connection " + e.name + " may not write on pull requests"
}

// previewCommenter writes and deletes comments; a test's own when set.
type previewCommenter interface {
	// put edits the comment id, or with id 0 the one of ours that has marker,
	// or else makes one. It answers the comment and when it was written.
	put(ctx context.Context, gi *db.GitIntegration, repo string, number int, id int64, marker, body string) (int64, time.Time, error)
	remove(ctx context.Context, gi *db.GitIntegration, repo string, number int, id int64) error
}

// providerComments writes comments wherever a connection's provider has them.
type providerComments struct{ git *GitIntegrationService }

func (c providerComments) of(gi *db.GitIntegration) previewCommenter {
	if gi.Provider == "github" {
		return gitHubComments{}
	}
	return tokenComments{git: c.git}
}

func (c providerComments) put(ctx context.Context, gi *db.GitIntegration, repo string, number int, id int64, marker, body string) (int64, time.Time, error) {
	return c.of(gi).put(ctx, gi, repo, number, id, marker, body)
}

func (c providerComments) remove(ctx context.Context, gi *db.GitIntegration, repo string, number int, id int64) error {
	return c.of(gi).remove(ctx, gi, repo, number, id)
}

// activity is when something last happened on a pull request, our own comment
// left out: editing it counts as activity there, and a preview deleted for
// being quiet would otherwise be started again by the comment that says so.
func (p PullRequest) activity(row *db.Preview) time.Time {
	if row == nil || row.CommentedAt == nil || row.Commit != p.Commit || p.UpdatedAt.After(row.CommentedAt.Add(previewOwnActivity)) {
		return p.UpdatedAt
	}
	return row.LastActivityAt
}

// StartComments keeps the comments in line for as long as ctx lives.
func (s *PreviewService) StartComments(ctx context.Context) {
	ticker := time.NewTicker(previewCommentPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		var roots []uuid.UUID
		if err := s.db.WithContext(ctx).Model(&db.PreviewSettings{}).Where("NOT comments_off").Pluck("project_id", &roots).Error; err != nil {
			log.Printf("preview comments: %v", err)
			continue
		}
		for _, root := range roots {
			if err := s.comment(ctx, root); err != nil {
				log.Printf("preview comments of project %s: %v", root, err)
			}
		}
	}
}

// comment brings a project's comments in line with its previews. A project
// being synced is left for the next pass.
func (s *PreviewService) comment(ctx context.Context, projectID uuid.UUID) error {
	unlock, ok := tryLockPreviews(projectID)
	if !ok {
		return nil
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(ctx, previewCommentTime)
	defer cancel()

	set, err := s.Settings(ctx, projectID)
	if err != nil || set == nil || set.CommentsOff {
		return err
	}
	root, err := s.projects.Get(ctx, projectID)
	if err != nil {
		return err
	}
	views, err := s.List(ctx, projectID)
	if err != nil {
		return err
	}
	said, skipped, refused := false, false, commentRefused{}
	for _, v := range views {
		// One that never ran has nothing to say, and a pull request that was
		// quiet when previews were turned on is left quiet.
		if v.CommentID == 0 && v.LevelID == nil && v.Status != db.PreviewFailed {
			continue
		}
		body, err := s.commentBody(ctx, root, v)
		if err != nil {
			return err
		}
		if body == v.CommentBody {
			continue
		}
		if at, ok := s.commentAfter.Load(v.ID); ok && time.Now().Before(at.(time.Time)) {
			skipped = true
			continue
		}
		var refusal commentRefused
		switch err := s.say(ctx, &v.Preview, body); {
		case err == nil:
			said = true
			s.commentAfter.Delete(v.ID)
		case errors.As(err, &refusal):
			s.commentAfter.Store(v.ID, time.Now().Add(previewCommentRetry))
			refused = refusal
		default:
			s.commentAfter.Store(v.ID, time.Now().Add(previewCommentRetry))
			log.Printf("comment on %s#%d: %v", v.Repo, v.Number, err)
		}
	}
	// Cleared once one was written and none is still waiting to be retried.
	if refused != (commentRefused{provider: set.CommentsRefusedBy, name: set.CommentsRefused}) && (refused.name != "" || said && !skipped) {
		return s.db.WithContext(ctx).Model(&db.PreviewSettings{}).Where("id = ?", set.ID).
			Updates(map[string]any{"comments_refused": refused.name, "comments_refused_by": refused.provider}).Error
	}
	return nil
}

// say writes body as p's comment and records it.
func (s *PreviewService) say(ctx context.Context, p *db.Preview, body string) error {
	var gi db.GitIntegration
	if err := s.db.WithContext(ctx).First(&gi, "id = ?", p.GitIntegrationID).Error; err != nil {
		return err
	}
	marker := previewMarker(p.ProjectID)
	id, at, err := s.comments.put(ctx, &gi, p.Repo, p.Number, p.CommentID, marker, marker+"\n"+body)
	if errors.Is(err, errCommentGone) {
		id, at, err = s.comments.put(ctx, &gi, p.Repo, p.Number, 0, marker, marker+"\n"+body)
	}
	if errors.As(err, new(commentRefused)) {
		if gi.Provider == "github" {
			return commentRefused{provider: gi.Provider, name: gi.GHAppSlug}
		}
		return commentRefused{provider: gi.Provider, name: gi.Name}
	}
	if err != nil {
		return err
	}
	p.CommentID, p.CommentBody, p.CommentedAt = id, body, &at
	return s.db.WithContext(ctx).Model(&db.Preview{}).Where("id = ?", p.ID).
		Updates(map[string]any{"comment_id": id, "comment_body": body, "commented_at": at}).Error
}

// sayClosed leaves the comment of a pull request that closed saying that its
// preview is gone. It is tried once: the row goes with the pull request.
func (s *PreviewService) sayClosed(ctx context.Context, set *db.PreviewSettings, p *db.Preview) {
	if p.CommentID == 0 || set.CommentsOff {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, previewCommentTime)
	defer cancel()
	if err := s.say(ctx, p, "**Preview deleted**\n\nIts services and their data are gone.\n"); err != nil {
		log.Printf("comment on %s#%d: %v", p.Repo, p.Number, err)
	}
}

// commented are a project's previews with a comment.
func (s *PreviewService) commented(ctx context.Context, projectID uuid.UUID) ([]db.Preview, error) {
	var rows []db.Preview
	err := s.db.WithContext(ctx).Where("project_id = ? AND comment_id <> 0", projectID).Find(&rows).Error
	return rows, err
}

// withdrawal reads what it takes to delete the comments of rows, and answers
// what deletes them, in the background, once a project has no more use for
// them. By then the connections may be gone as well.
func (s *PreviewService) withdrawal(ctx context.Context, projectID uuid.UUID, rows []db.Preview) func() {
	if len(rows) == 0 {
		return func() {}
	}
	through := map[uuid.UUID]*db.GitIntegration{}
	for _, p := range rows {
		if through[p.GitIntegrationID] != nil {
			continue
		}
		var gi db.GitIntegration
		if err := s.db.WithContext(ctx).First(&gi, "id = ?", p.GitIntegrationID).Error; err != nil {
			log.Printf("the comments on %s: %v", p.Repo, err)
			continue
		}
		through[p.GitIntegrationID] = &gi
	}
	return func() {
		go func() {
			defer lockPreviews(projectID)()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			// Turned on again meanwhile, they are wanted: the comments are found
			// by their marker.
			if set, err := s.Settings(ctx, projectID); err != nil || set != nil && !set.CommentsOff {
				return
			}
			for _, p := range rows {
				gi := through[p.GitIntegrationID]
				if gi == nil {
					continue
				}
				if err := s.comments.remove(ctx, gi, p.Repo, p.Number, p.CommentID); err != nil && !errors.Is(err, errCommentGone) {
					log.Printf("delete the comment on %s#%d: %v", p.Repo, p.Number, err)
					continue
				}
				s.db.WithContext(ctx).Model(&db.Preview{}).Where("id = ?", p.ID).
					Updates(map[string]any{"comment_id": 0, "comment_body": "", "commented_at": nil})
			}
		}()
	}
}

// previewMarker is the hidden line a project's comments are found by, when
// the row that knew its comment is gone: a pull request opened again.
func previewMarker(projectID uuid.UUID) string {
	return fmt.Sprintf("<!-- meshploy-preview:%s -->", projectID)
}

// commentBody is what a preview's comment says. It follows deployments and not
// whether the app stays up, so one that keeps restarting does not keep editing.
func (s *PreviewService) commentBody(ctx context.Context, root *db.Project, v PreviewView) (string, error) {
	name := mdCode(root.Name)
	console := ""
	if base := s.git.consoleBase(root.OrganizationID); strings.HasPrefix(base, "https://") {
		at := v.ProjectID
		if v.LevelID != nil {
			at = *v.LevelID
		}
		console = fmt.Sprintf("[Open in Meshploy](%s/projects/%s)", base, at)
	}
	end := func(lines ...string) string {
		if console != "" {
			lines = append(lines, console)
		}
		return strings.Join(lines, "\n\n") + "\n"
	}
	switch {
	case v.Status == db.PreviewWaiting:
		return end("**Preview of "+name+" is waiting**", "It starts by itself, once there is room for it."), nil
	case v.Status == db.PreviewIdle:
		return end("**Preview of "+name+" deleted**", "Nothing happened here for a while. The next push starts it again."), nil
	case v.Status == db.PreviewRemoved || v.Status == db.PreviewLive && v.LevelID == nil:
		return end("**Preview of "+name+" deleted**", "The next push starts it again."), nil
	case v.Status == db.PreviewFailed:
		return end("**Preview of "+name+" could not start**", "The reason is in Meshploy."), nil
	}

	var apps []uuid.UUID
	for _, sv := range v.Services {
		if sv.Type == db.ServiceTypeApplication {
			apps = append(apps, sv.ID)
		}
	}
	latest := map[uuid.UUID]db.DeploymentStatus{}
	if len(apps) > 0 {
		var rows []db.Deployment
		if err := s.db.WithContext(ctx).Select("service_id", "status").
			Where("service_id IN ?", apps).Order("created_at").Find(&rows).Error; err != nil {
			return "", err
		}
		for _, d := range rows { // the newest last
			latest[d.ServiceID] = d.Status
		}
	}
	building, failed := false, v.Error != ""
	var table strings.Builder
	table.WriteString("| Service | |\n| --- | --- |")
	for _, sv := range v.Services {
		if sv.Type != db.ServiceTypeApplication {
			continue
		}
		state := "Ready"
		switch latest[sv.ID] {
		case db.DeploymentSuccess, db.DeploymentRunning:
		case db.DeploymentPending, db.DeploymentBuilding, db.DeploymentDeploying:
			state, building = "Building", true
		case db.DeploymentFailed:
			state, failed = "Failed", true
		default:
			state, failed = "Not started", true
		}
		fmt.Fprintf(&table, "\n| %s | %s |", mdCode(sv.Name), state)
	}
	title := " is ready**"
	switch {
	case building:
		title = " is building**"
	case failed:
		title = " has a problem**"
	}
	lines := []string{"**Preview of " + name + title}

	// A route copied here carries nothing until its service first runs.
	var routes []db.Route
	if err := s.db.WithContext(ctx).Where("project_id = ?", v.LevelID).Order("hostname").Find(&routes).Error; err != nil {
		return "", err
	}
	var addresses []string
	for _, r := range routes {
		line := "- " + mdCode(r.Hostname)
		if r.Published {
			line = "- https://" + r.Hostname
		}
		if r.Zone == db.RouteZoneInternal {
			line += " (on the mesh only)"
		}
		addresses = append(addresses, line)
	}
	if len(addresses) > 0 {
		lines = append(lines, strings.Join(addresses, "\n"))
	}
	if len(apps) > 0 {
		lines = append(lines, table.String())
	}
	if commit := v.DeployedCommit; commit != "" {
		lines = append(lines, "Commit "+commit[:min(7, len(commit))])
	}
	return end(lines...), nil
}

// mdCode is text as code, where no name in it notifies anyone or is markup.
func mdCode(text string) string {
	return "`" + strings.NewReplacer("`", "'", "\n", " ", "\r", " ", "|", "/").Replace(text) + "`"
}

// ─── GitHub ───────────────────────────────────────────────────────────────────

// gitHubComments writes comments as the integration's App.
type gitHubComments struct{}

func (gitHubComments) put(ctx context.Context, gi *db.GitIntegration, repo string, number int, id int64, marker, body string) (int64, time.Time, error) {
	token, err := getInstallationToken(gi.GHAppID, string(gi.GHPrivateKey), string(gi.InstallationID))
	if err != nil {
		return 0, time.Time{}, err
	}
	if id == 0 {
		if id, err = findGitHubComment(ctx, token, gi.GHAppID, repo, number, marker); err != nil {
			return 0, time.Time{}, err
		}
	}
	method, path := http.MethodPatch, fmt.Sprintf("/repos/%s/issues/comments/%d", repo, id)
	if id == 0 {
		method, path = http.MethodPost, fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number)
	}
	var out struct {
		ID        int64     `json:"id"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	if err := gitHubCall(ctx, token, method, path, map[string]string{"body": body}, &out); err != nil {
		return 0, time.Time{}, err
	}
	return out.ID, out.UpdatedAt, nil
}

func (gitHubComments) remove(ctx context.Context, gi *db.GitIntegration, repo string, _ int, id int64) error {
	token, err := getInstallationToken(gi.GHAppID, string(gi.GHPrivateKey), string(gi.InstallationID))
	if err != nil {
		return err
	}
	return gitHubCall(ctx, token, http.MethodDelete, fmt.Sprintf("/repos/%s/issues/comments/%d", repo, id), nil, nil)
}

// findGitHubComment is the comment with marker that the App itself wrote, 0
// for none: anyone can write the marker in a comment of theirs.
func findGitHubComment(ctx context.Context, token, appID, repo string, number int, marker string) (int64, error) {
	for page := 1; ; page++ {
		var comments []struct {
			ID   int64  `json:"id"`
			Body string `json:"body"`
			App  *struct {
				ID int64 `json:"id"`
			} `json:"performed_via_github_app"`
		}
		path := fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100&page=%d", repo, number, page)
		if err := gitHubCall(ctx, token, http.MethodGet, path, nil, &comments); err != nil {
			return 0, err
		}
		for _, c := range comments {
			if c.App != nil && strconv.FormatInt(c.App.ID, 10) == appID && strings.HasPrefix(c.Body, marker) {
				return c.ID, nil
			}
		}
		if len(comments) < 100 {
			return 0, nil
		}
	}
}

// gitHubCall makes one call to GitHub's API as an installation.
func gitHubCall(ctx context.Context, token, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, gitHubAPI+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := gitHubClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		text, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		switch {
		// A 403 is also a rate limit, or a conversation that is locked.
		case resp.StatusCode == http.StatusForbidden && strings.Contains(string(text), "not accessible by integration"):
			return commentRefused{}
		case (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone) && strings.Contains(path, "/issues/comments/"):
			return errCommentGone
		}
		return fmt.Errorf("GitHub returned %d: %s", resp.StatusCode, text)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
