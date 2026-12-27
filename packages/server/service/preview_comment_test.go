package service_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pullComments is GitHub's side of the comments: what each says, and how
// often one was written.
type pullComments struct {
	mu     sync.Mutex
	bodies map[int64]string
	writes int
	last   int64
	err    error
}

func (w *previewWorld) comments() *pullComments {
	c := &pullComments{bodies: map[int64]string{}}
	service.UseCommentsForTest(w.svcs, service.PullCommentsForTest{
		Put: func(_ string, _ int, id int64, marker, body string) (int64, time.Time, error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.err != nil {
				return 0, time.Time{}, c.err
			}
			if _, ok := c.bodies[id]; id != 0 && !ok {
				return 0, time.Time{}, service.ErrCommentGoneForTest
			}
			if id == 0 {
				c.last++
				id = c.last
			}
			c.bodies[id] = body
			c.writes++
			return id, time.Now(), nil
		},
		Remove: func(_ string, id int64) error {
			c.mu.Lock()
			defer c.mu.Unlock()
			delete(c.bodies, id)
			return nil
		},
	})
	return c
}

func (c *pullComments) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.bodies)
}

func (w *previewWorld) comment(t *testing.T) {
	t.Helper()
	require.NoError(t, service.CommentForTest(w.svcs, w.prod))
}

// deployed ends every deployment of a level's services with status.
func (w *previewWorld) deployed(t *testing.T, p service.PreviewView, status meshdb.DeploymentStatus) {
	t.Helper()
	for _, sv := range p.Services {
		require.NoError(t, w.db.Model(&meshdb.Deployment{}).Where("service_id = ?", sv.ID).Update("status", status).Error)
	}
}

// A preview keeps one comment, written when what it says changes and at no
// other time, and closing the pull request leaves it saying so.
func TestAPreviewKeepsOneCommentOnItsPullRequest(t *testing.T) {
	w := newPreviewWorld(t)
	c := w.comments()
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})
	w.pulls = []service.PullRequest{pull(12, "aaaaaaaaaa")}
	p := w.sync(t)[12]

	w.deployed(t, p, meshdb.DeploymentBuilding)
	w.comment(t)
	require.Len(t, c.bodies, 1)
	assert.Contains(t, c.bodies[1], "<!-- meshploy-preview:"+w.prod.String()+" -->\n**Preview of `Shop` is building**")
	assert.Contains(t, c.bodies[1], "| `web` | Building |")
	assert.Contains(t, c.bodies[1], "Commit aaaaaaa")
	assert.Contains(t, c.bodies[1], "`app-pr-12.acme.test`")
	assert.NotContains(t, c.bodies[1], "https://app-pr-12.acme.test", "no link before it answers")
	w.comment(t)
	assert.Equal(t, 1, c.writes, "nothing changed")

	w.deployed(t, p, meshdb.DeploymentSuccess)
	require.NoError(t, w.db.Model(&meshdb.Route{}).Where("project_id = ?", *p.LevelID).Update("published", true).Error)
	w.comment(t)
	assert.Contains(t, c.bodies[1], "is ready**")
	assert.Contains(t, c.bodies[1], "- https://app-pr-12.acme.test\n")

	// An error's text can hold what a public repository should not show.
	require.NoError(t, w.db.Model(&meshdb.Preview{}).Where("id = ?", p.ID).Update("error", "secret-host refused").Error)
	w.comment(t)
	assert.Contains(t, c.bodies[1], "has a problem**")
	assert.NotContains(t, c.bodies[1], "secret-host")

	// Someone deleted it: the next change writes another.
	delete(c.bodies, 1)
	w.deployed(t, p, meshdb.DeploymentFailed)
	w.comment(t)
	require.Len(t, c.bodies, 1)
	assert.Contains(t, c.bodies[2], "| `web` | Failed |")

	w.pulls = nil
	w.sync(t)
	require.Len(t, c.bodies, 1)
	assert.Contains(t, c.bodies[2], "**Preview deleted**")
}

// Our own comment is activity to GitHub, and does not keep a preview.
func TestAPreviewsCommentDoesNotKeepIt(t *testing.T) {
	w := newPreviewWorld(t)
	c := w.comments()
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})
	quiet := pull(1, "a1")
	quiet.UpdatedAt = time.Now().Add(-8 * 24 * time.Hour)
	w.pulls = []service.PullRequest{quiet, pull(2, "a2")}
	w.sync(t)
	w.comment(t)
	assert.Equal(t, 1, c.writes, "one that was quiet already is left quiet")

	// 2 was last touched days ago, and commented on just now.
	require.NoError(t, w.db.Model(&meshdb.Preview{}).Where("number = 2").Update("last_activity_at", quiet.UpdatedAt).Error)
	w.pulls[1].UpdatedAt = time.Now()
	require.Equal(t, meshdb.PreviewIdle, w.sync(t)[2].Status)
	w.comment(t)
	assert.Contains(t, c.bodies[1], "Nothing happened here for a while")
	w.pulls[1].UpdatedAt = time.Now()
	assert.Equal(t, meshdb.PreviewIdle, w.sync(t)[2].Status, "the comment that says so does not start it again")

	w.pulls[1].UpdatedAt = time.Now().Add(5 * time.Minute)
	assert.Equal(t, meshdb.PreviewLive, w.sync(t)[2].Status, "someone else's does")
}

// Copying another level keeps the comments; switching them off, or previews,
// takes them away.
func TestPreviewCommentsGoWithTheirSetting(t *testing.T) {
	ctx := context.Background()
	w := newPreviewWorld(t)
	c := w.comments()
	in := service.PreviewSettingsInput{BaseLevelID: w.staging}
	w.enable(t, in)
	w.pulls = []service.PullRequest{pull(1, "a1"), pull(2, "a2")}
	w.sync(t)
	w.comment(t)
	require.Equal(t, 2, c.count())

	in.BaseLevelID, in.MaxActive = w.prod, 1
	w.enable(t, in)
	views := w.sync(t)
	w.comment(t)
	require.Equal(t, 2, c.count())
	waiting := 0
	for _, v := range views {
		if v.Status == meshdb.PreviewWaiting {
			waiting++
			assert.Contains(t, c.bodies[v.CommentID], "is waiting**")
		}
	}
	assert.Equal(t, 1, waiting)

	gone := func() bool { return c.count() == 0 }
	in.CommentsOff = true
	w.enable(t, in)
	require.Eventually(t, gone, 5*time.Second, 20*time.Millisecond)
	w.comment(t)
	assert.Zero(t, c.count())

	in.CommentsOff = false
	w.enable(t, in)
	require.Eventually(t, func() bool { w.comment(t); return c.count() > 0 }, 5*time.Second, 20*time.Millisecond)
	require.NoError(t, w.svcs.Previews.Disable(ctx, w.prod))
	require.Eventually(t, gone, 5*time.Second, 20*time.Millisecond)
}

// An App that may not write on pull requests is named in the settings until
// it may, and any other failure is only tried again.
func TestAnAppThatMayNotCommentIsNamed(t *testing.T) {
	ctx := context.Background()
	w := newPreviewWorld(t)
	c := w.comments()
	require.NoError(t, w.db.Model(&meshdb.GitIntegration{}).Where("organization_id = ?", w.org).Update("gh_app_slug", "acme-app").Error)
	w.enable(t, service.PreviewSettingsInput{BaseLevelID: w.staging})
	w.pulls = []service.PullRequest{pull(1, "a1")}
	w.sync(t)
	refused := func() string {
		t.Helper()
		w.comment(t)
		set, err := w.svcs.Previews.Settings(ctx, w.prod)
		require.NoError(t, err)
		return set.CommentsRefused
	}
	c.err = fmt.Errorf("GitHub returned 502")
	assert.Empty(t, refused())
	c.err = service.ErrCommentRefusedForTest
	assert.Equal(t, "acme-app", refused())
	c.err = nil
	assert.Empty(t, refused())
	assert.Equal(t, 1, c.writes)

	// Any other connection goes by its name, beside its provider.
	w.pulls = append(w.pulls, pull(2, "a2"))
	w.sync(t)
	require.NoError(t, w.db.Model(&meshdb.GitIntegration{}).Where("organization_id = ?", w.org).Update("provider", "gitea").Error)
	c.err = service.ErrCommentRefusedForTest
	assert.Equal(t, "gh", refused())
	set, err := w.svcs.Previews.Settings(ctx, w.prod)
	require.NoError(t, err)
	assert.Equal(t, "gitea", set.CommentsRefusedBy)
}
