package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	appk8s "github.com/meshploy/packages/server/k8s"
	"gorm.io/gorm"
)

// Pull request previews.
//
// A preview is a level off to the side of a project's chain
// (db.Project.PreviewOf), made for one open pull request: a copy of the
// services built from its repository, building its newest commit, at their
// usual names with the level's suffix (app-pr-12). What it does not have it
// borrows from the level it copies and up, but for a database of
// production's, which it gets an empty one in place of.
//
// The pull requests a provider lists are the one source of truth, and Sync
// brings the previews in line with them. A webhook only makes it run sooner,
// so a missed one costs minutes, and a connection that sends no pull request
// events works as it is.

// PreviewService keeps previews in line with the open pull requests.
type PreviewService struct {
	db          *gorm.DB
	git         *GitIntegrationService
	varGroups   *VariableGroupService
	projects    *ProjectService
	promotions  *PromotionService
	deployments *DeploymentService
	k3s         *K3sHold
	// pulls lists a repository's open pull requests; a test's own when set.
	pulls func(ctx context.Context, integration *db.GitIntegration, repo string) ([]PullRequest, error)
	// changes lists the files between two commits; a test's own when set.
	changes func(repo, from, to string) []string
	// comments writes on pull requests, and commentAfter holds, by preview,
	// when one that failed is tried again. See preview_comment.go.
	comments     previewCommenter
	commentAfter sync.Map
}

const (
	defaultMaxPreviews = 5
	defaultPreviewIdle = 7
	// previewPoll is how often open pull requests are looked at without a
	// webhook having asked.
	previewPoll = 3 * time.Minute
	// previewPushDelay lets a push reach the provider's list of pull requests.
	previewPushDelay = 5 * time.Second
	// previewNamespaceDelay is when a preview is tried again whose last
	// namespace, of the same name, was still being deleted.
	previewNamespaceDelay = 15 * time.Second
)

// Errors a caller can explain to the operator.
var (
	ErrIsPreview         = errors.New("this is a pull request's preview, not a level: nothing is promoted through it, and it goes with its pull request")
	ErrPreviewBase       = errors.New("previews copy one of this project's own levels")
	ErrPreviewsOnLevel   = errors.New("previews are set up on the project itself, not on one of its levels")
	ErrPreviewLimits     = errors.New("between 1 and 20 previews at once, each kept between 1 and 30 days")
	ErrPreviewsOff       = errors.New("previews are not on for this project")
	ErrPreviewNamesTaken = errors.New("no free name for the preview's level")
	errNamespaceGoing    = errors.New("the namespace of the last preview is still being deleted")

	// ErrPreviewProductionDatabase refuses a preview what would reach a
	// production database; the message names it.
	ErrPreviewProductionDatabase = errors.New("a preview does not use production's database")
)

// previewLocks holds one lock per project over making and deleting its
// previews, and the levels they copy.
var previewLocks sync.Map

func lockPreviews(root uuid.UUID) (unlock func()) {
	l, _ := previewLocks.LoadOrStore(root, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// tryLockPreviews is lockPreviews for work that can wait for its next turn.
func tryLockPreviews(root uuid.UUID) (unlock func(), ok bool) {
	l, _ := previewLocks.LoadOrStore(root, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	return mu.Unlock, mu.TryLock()
}

// ─── Settings ─────────────────────────────────────────────────────────────────

// Settings returns a project's preview settings, nil when previews are off.
func (s *PreviewService) Settings(ctx context.Context, projectID uuid.UUID) (*db.PreviewSettings, error) {
	return previewSettings(ctx, s.db, projectID)
}

func previewSettings(ctx context.Context, gdb *gorm.DB, root uuid.UUID) (*db.PreviewSettings, error) {
	var rows []db.PreviewSettings
	if err := gdb.WithContext(ctx).Where("project_id = ?", root).Limit(1).Find(&rows).Error; err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// PreviewSettingsInput is what an operator sets. Zero limits are the defaults.
type PreviewSettingsInput struct {
	BaseLevelID           uuid.UUID
	MaxActive             int
	IdleDays              int
	UseProductionDatabase bool
	CommentsOff           bool
}

// Enable turns previews on for a project, or changes how they are made.
// Previews made from another level, or under another rule about databases,
// are deleted; the next Sync makes them again.
func (s *PreviewService) Enable(ctx context.Context, projectID uuid.UUID, in PreviewSettingsInput) (*db.PreviewSettings, error) {
	project, err := s.projects.Get(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if project.ParentProjectID != nil {
		return nil, ErrPreviewsOnLevel
	}
	if err := requireFeature(ctx, s.db, project.OrganizationID, FeaturePreviews); err != nil {
		return nil, err
	}
	if in.MaxActive == 0 {
		in.MaxActive = defaultMaxPreviews
	}
	if in.IdleDays == 0 {
		in.IdleDays = defaultPreviewIdle
	}
	if in.MaxActive < 1 || in.MaxActive > 20 || in.IdleDays < 1 || in.IdleDays > 30 {
		return nil, ErrPreviewLimits
	}
	defer lockPreviews(projectID)()
	levels, err := s.projects.Levels(ctx, projectID)
	if err != nil {
		return nil, err
	}
	known := false
	for _, l := range levels {
		known = known || l.ProjectID == in.BaseLevelID
	}
	if !known {
		return nil, ErrPreviewBase
	}
	set, err := s.Settings(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if set == nil {
		set = &db.PreviewSettings{ProjectID: projectID}
	} else if set.BaseLevelID != in.BaseLevelID || set.UseProductionDatabase != in.UseProductionDatabase {
		if err := s.reset(ctx, projectID); err != nil {
			return nil, err
		}
	}
	if in.CommentsOff && !set.CommentsOff {
		rows, err := s.commented(ctx, projectID)
		if err != nil {
			return nil, err
		}
		defer s.withdrawal(ctx, projectID, rows)()
		set.CommentsRefused, set.CommentsRefusedBy = "", ""
	}
	set.CommentsOff = in.CommentsOff
	// Checked under the old settings says nothing about these.
	set.CheckedAt, set.LastError = nil, ""
	set.BaseLevelID, set.MaxActive, set.IdleDays, set.UseProductionDatabase = in.BaseLevelID, in.MaxActive, in.IdleDays, in.UseProductionDatabase
	if err := s.db.WithContext(ctx).Save(set).Error; err != nil {
		return nil, err
	}
	s.eachHook(ctx, set, s.git.ensurePushHookQuietly)
	return set, nil
}

// Disable turns previews off and deletes the ones there are.
func (s *PreviewService) Disable(ctx context.Context, projectID uuid.UUID) error {
	defer lockPreviews(projectID)()
	set, err := s.Settings(ctx, projectID)
	if err != nil {
		return err
	}
	rows, err := s.commented(ctx, projectID)
	if err != nil {
		return err
	}
	if err := s.promotions.deletePreviewLevels(ctx, "parent_project_id = ?", projectID); err != nil {
		return err
	}
	if err := s.db.WithContext(ctx).Where("project_id = ?", projectID).Delete(&db.Preview{}).Error; err != nil {
		return err
	}
	if err := s.db.WithContext(ctx).Where("project_id = ?", projectID).Delete(&db.PreviewSettings{}).Error; err != nil {
		return err
	}
	s.withdrawal(ctx, projectID, rows)()
	if set != nil {
		s.eachHook(ctx, set, s.git.removePushHookQuietly)
	}
	return nil
}

// forget is called before a project's previews go with it, or with the level
// they copy, and answers what is left to do once they have: delete their
// comments, and the webhooks nothing else needs. The caller holds lockPreviews.
func (s *PreviewService) forget(ctx context.Context, projectID uuid.UUID) (after func()) {
	set, err := s.Settings(ctx, projectID)
	if err != nil || set == nil {
		return func() {}
	}
	rows, err := s.commented(ctx, projectID)
	if err != nil {
		log.Printf("previews of project %s: comments: %v", projectID, err)
	}
	withdraw := s.withdrawal(ctx, projectID, rows)
	sources, err := s.sources(ctx, set)
	if err != nil {
		log.Printf("previews of project %s: webhooks: %v", projectID, err)
	}
	return func() {
		withdraw()
		for repo, src := range sources {
			s.git.removePushHookQuietly(src.integration.ID, repo)
		}
	}
}

// reset deletes the levels of a project's previews, which wait to be made
// again. The rows stay, as they know the comments on the pull requests.
func (s *PreviewService) reset(ctx context.Context, projectID uuid.UUID) error {
	if err := s.promotions.deletePreviewLevels(ctx, "parent_project_id = ?", projectID); err != nil {
		return err
	}
	return s.db.WithContext(ctx).Model(&db.Preview{}).Where("project_id = ?", projectID).
		Updates(map[string]any{"level_id": nil, "status": db.PreviewWaiting, "error": "", "deployed_commit": ""}).Error
}

// ─── Reading ──────────────────────────────────────────────────────────────────

// Repos are the repositories a project's previews are made of, or, with
// previews off, would be when they copied its lowest level. None means there
// is no pull request to read.
func (s *PreviewService) Repos(ctx context.Context, projectID uuid.UUID) ([]string, error) {
	set, err := s.settingsOrLowest(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if set == nil {
		return []string{}, nil
	}
	sources, err := s.sources(ctx, set)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(sources))
	for repo := range sources {
		out = append(out, repo)
	}
	sort.Strings(out)
	return out, nil
}

// settingsOrLowest is a project's preview settings, or, with previews off, the
// ones that copy its lowest level. Nil for a project without a level.
func (s *PreviewService) settingsOrLowest(ctx context.Context, projectID uuid.UUID) (*db.PreviewSettings, error) {
	set, err := s.Settings(ctx, projectID)
	if err != nil || set != nil {
		return set, err
	}
	levels, err := s.projects.Levels(ctx, projectID)
	if err != nil || len(levels) == 0 {
		return nil, err
	}
	return &db.PreviewSettings{ProjectID: levels[0].ProjectID, BaseLevelID: levels[len(levels)-1].ProjectID}, nil
}

// ProductionServices names the services in production, databases aside, that
// previews made with the settings as they are call: borrowed through the
// variables they publish, or by an address typed into a variable or a config
// file. Those run with production's own data, whatever the settings say of
// its databases.
func (s *PreviewService) ProductionServices(ctx context.Context, projectID uuid.UUID) ([]string, error) {
	set, err := s.settingsOrLowest(ctx, projectID)
	if err != nil || set == nil {
		return []string{}, err
	}
	sources, err := s.sources(ctx, set)
	if err != nil {
		return nil, err
	}
	root, err := s.projects.Get(ctx, set.ProjectID)
	if err != nil {
		return nil, err
	}
	var production []db.Service
	if err := s.db.WithContext(ctx).Where("project_id = ? AND type <> ?", root.ID, db.ServiceTypeDatabase).
		Order("name").Find(&production).Error; err != nil {
		return nil, err
	}
	addresses := map[uuid.UUID][]string{}
	for i := range production {
		sv := &production[i]
		addresses[sv.ID] = []string{workloadName(ctx, s.db, sv) + "." + root.Slug, slugify(sv.Name) + "." + root.Slug}
	}
	var hosts []struct {
		ServiceID uuid.UUID
		Hostname  string
	}
	if err := s.db.WithContext(ctx).Model(&db.RouteTarget{}).Select("route_targets.service_id, routes.hostname").
		Joins("JOIN routes ON routes.id = route_targets.route_id").
		Where("routes.project_id = ? AND route_targets.service_id IS NOT NULL", root.ID).Scan(&hosts).Error; err != nil {
		return nil, err
	}
	at := map[string][]uuid.UUID{} // the services at a hostname, databases included
	for _, h := range hosts {
		at[h.Hostname] = append(at[h.Hostname], h.ServiceID)
	}

	called := map[uuid.UUID]bool{}
	for _, src := range sources {
		copied := map[uuid.UUID]bool{} // a pull request there brings its own
		for _, sv := range src.services {
			copied[lineageOf(sv)] = true
		}
		for i := range src.services {
			sv := &src.services[i]
			groups, err := s.varGroups.ListForService(ctx, sv.ID)
			if err != nil {
				return nil, err
			}
			// Refused, it is refused a deploy too, which says why.
			used, err := s.varGroups.nearestCopies(ctx, set.BaseLevelID, groups)
			if err != nil {
				used = nil
			}
			text, err := s.varGroups.typedText(ctx, sv, groups)
			if err != nil {
				return nil, err
			}
			var own uuid.UUID // sv's production copy, whose address it may well know as its own
			for _, other := range production {
				if lineageOf(other) == lineageOf(*sv) {
					own = other.ID
				}
			}
			for hostname, services := range at {
				if !slices.Contains(services, own) && namesAddress(text, hostname) {
					for _, id := range services {
						called[id] = true
					}
				}
			}
			for _, other := range production {
				if other.ID == own {
					continue
				}
				borrowed := !copied[lineageOf(other)] && slices.ContainsFunc(used, func(g db.VariableGroup) bool {
					return g.ServiceID != nil && *g.ServiceID == other.ID
				})
				if borrowed || slices.ContainsFunc(addresses[other.ID], func(a string) bool { return namesAddress(text, a) }) {
					called[other.ID] = true
				}
			}
		}
	}
	names := []string{}
	for _, sv := range production {
		if called[sv.ID] {
			names = append(names, sv.Name)
		}
	}
	return names, nil
}

// PreviewView is a preview with what runs in it and where it answers.
type PreviewView struct {
	db.Preview
	LevelName string             `json:"level_name,omitempty"`
	Services  []PreviewedService `json:"services"`
	Hostnames []string           `json:"hostnames"`
}

// PreviewedService is a service of a preview, and how it is doing.
type PreviewedService struct {
	ID     uuid.UUID        `json:"id"`
	Name   string           `json:"name"`
	Type   db.ServiceType   `json:"type"`
	Status db.ServiceStatus `json:"status"`
}

// List returns a project's previews, the most recently active first.
func (s *PreviewService) List(ctx context.Context, projectID uuid.UUID) ([]PreviewView, error) {
	var rows []db.Preview
	if err := s.db.WithContext(ctx).Preload("Level").Where("project_id = ?", projectID).
		Order("last_activity_at DESC, number DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	var levels []uuid.UUID
	for _, p := range rows {
		if p.LevelID != nil {
			levels = append(levels, *p.LevelID)
		}
	}
	var services []db.Service
	var routes []db.Route
	if len(levels) > 0 {
		if err := s.db.WithContext(ctx).Where("project_id IN ?", levels).Order("name").Find(&services).Error; err != nil {
			return nil, err
		}
		if err := s.db.WithContext(ctx).Where("project_id IN ?", levels).Order("hostname").Find(&routes).Error; err != nil {
			return nil, err
		}
	}
	out := make([]PreviewView, len(rows))
	for i, p := range rows {
		v := PreviewView{Preview: p, Services: []PreviewedService{}, Hostnames: []string{}}
		if p.LevelID != nil {
			if p.Level != nil {
				v.LevelName = p.Level.EnvName
			}
			for _, sv := range services {
				if sv.ProjectID == *p.LevelID {
					v.Services = append(v.Services, PreviewedService{ID: sv.ID, Name: sv.Name, Type: sv.Type, Status: sv.Status})
				}
			}
			for _, r := range routes {
				if r.ProjectID == *p.LevelID {
					v.Hostnames = append(v.Hostnames, r.Hostname)
				}
			}
		}
		out[i] = v
	}
	return out, nil
}

// Remove deletes a preview's level until its pull request's next push.
func (s *PreviewService) Remove(ctx context.Context, projectID, previewID uuid.UUID) error {
	defer lockPreviews(projectID)()
	var p db.Preview
	if err := s.db.WithContext(ctx).First(&p, "id = ? AND project_id = ?", previewID, projectID).Error; err != nil {
		return err
	}
	if err := s.dropLevel(ctx, &p); err != nil {
		return err
	}
	p.Status, p.Error, p.DeployedCommit = db.PreviewRemoved, "", p.Commit
	return s.save(ctx, &p)
}

// ─── Sync ─────────────────────────────────────────────────────────────────────

// Start looks at every project's pull requests now and then, for as long as
// ctx lives.
func (s *PreviewService) Start(ctx context.Context) {
	ticker := time.NewTicker(previewPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		s.k3s.Wait(ctx)
		var roots []uuid.UUID
		if err := s.db.WithContext(ctx).Model(&db.PreviewSettings{}).Pluck("project_id", &roots).Error; err != nil {
			log.Printf("previews: %v", err)
			continue
		}
		for _, root := range roots {
			if err := s.Sync(ctx, root); err != nil {
				log.Printf("previews of project %s: %v", root, err)
			}
		}
	}
}

// SyncSoon syncs a project in the background. What goes wrong is left on its
// settings, as at any other check.
func (s *PreviewService) SyncSoon(projectID uuid.UUID) {
	go func() {
		s.k3s.Wait(context.Background())
		if err := s.Sync(context.Background(), projectID); err != nil {
			log.Printf("previews of project %s: %v", projectID, err)
		}
	}()
}

// OnRepoEvent syncs the projects with previews of repo, after a webhook said
// something happened there. It returns at once.
func (s *PreviewService) OnRepoEvent(integrationID uuid.UUID, repo string, pushed bool) {
	go func() {
		ctx := context.Background()
		s.k3s.Wait(ctx)
		var roots []uuid.UUID
		if err := s.db.WithContext(ctx).Model(&db.PreviewSettings{}).
			Joins("JOIN projects ON projects.id = preview_settings.project_id").
			Joins("JOIN git_integrations g ON g.organization_id = projects.organization_id").
			Where("g.id = ?", integrationID).Pluck("preview_settings.project_id", &roots).Error; err != nil || len(roots) == 0 {
			return
		}
		if pushed {
			time.Sleep(previewPushDelay)
		}
		for _, root := range roots {
			set, err := s.Settings(ctx, root)
			if err != nil || set == nil {
				continue
			}
			sources, err := s.sources(ctx, set)
			if err != nil || sources[normalizeRepoPath(repo)] == nil {
				continue
			}
			if err := s.Sync(ctx, root); err != nil {
				log.Printf("previews of project %s: %v", root, err)
			}
		}
	}()
}

// source is a repository previews are made of: the connection that reads it,
// and the services built from it, each the copy the base level uses.
type source struct {
	integration db.GitIntegration
	services    []db.Service
}

// sources are the repositories of the services the base level uses, keyed by
// normalized path: its own copies, and those above it for what it does not
// have. A repository is read through the first of its services' connections
// that lists pull requests, and services of the same path on another host are
// another repository's.
func (s *PreviewService) sources(ctx context.Context, set *db.PreviewSettings) (map[string]*source, error) {
	levels, err := s.projects.Levels(ctx, set.ProjectID)
	if err != nil {
		return nil, err
	}
	at := -1
	for i, l := range levels {
		if l.ProjectID == set.BaseLevelID {
			at = i
		}
	}
	if at < 0 {
		return nil, ErrPreviewBase
	}
	seen := map[uuid.UUID]bool{}
	byRepo := map[string][]db.Service{}
	for i := at; i >= 0; i-- { // the base level first, then up
		var services []db.Service
		if err := s.db.WithContext(ctx).Preload("Ports").Preload("BuildConfig").
			Where("project_id = ? AND type = ?", levels[i].ProjectID, db.ServiceTypeApplication).
			Order("name").Find(&services).Error; err != nil {
			return nil, err
		}
		for _, sv := range services {
			if seen[lineageOf(sv)] {
				continue
			}
			seen[lineageOf(sv)] = true
			if sv.BuildConfig != nil && sv.BuildConfig.GitRepo != "" {
				repo := normalizeRepoPath(sv.BuildConfig.GitRepo)
				byRepo[repo] = append(byRepo[repo], sv)
			}
		}
	}
	var ids []uuid.UUID
	for _, services := range byRepo {
		for _, sv := range services {
			if sv.BuildConfig.GitIntegrationID != nil {
				ids = append(ids, *sv.BuildConfig.GitIntegrationID)
			}
		}
	}
	connections := map[uuid.UUID]*db.GitIntegration{}
	if len(ids) > 0 {
		var rows []db.GitIntegration
		if err := s.db.WithContext(ctx).Find(&rows, "id IN ?", ids).Error; err != nil {
			return nil, err
		}
		for i := range rows {
			connections[rows[i].ID] = &rows[i]
		}
	}
	out := map[string]*source{}
	for repo, services := range byRepo {
		for _, sv := range services {
			if sv.BuildConfig.GitIntegrationID == nil {
				continue
			}
			gi := connections[*sv.BuildConfig.GitIntegrationID]
			if gi == nil || !listsPulls(gi) {
				continue
			}
			src := &source{integration: *gi}
			for _, other := range services {
				var through *db.GitIntegration
				if other.BuildConfig.GitIntegrationID != nil {
					through = connections[*other.BuildConfig.GitIntegrationID]
				}
				if repoHost(through, other.BuildConfig.GitRepo) == repoHost(gi, sv.BuildConfig.GitRepo) {
					src.services = append(src.services, other)
				}
			}
			out[repo] = src
			break
		}
	}
	return out, nil
}

// listsPulls reports whether previews can be made through a connection.
func listsPulls(gi *db.GitIntegration) bool {
	switch gi.Provider {
	case "github":
		return gi.AuthMethod == "app" && gi.Purpose == ""
	case "gitlab", "gitea":
		return true
	}
	return false
}

// repoHost is the host a repository is cloned from.
func repoHost(gi *db.GitIntegration, repo string) string {
	u, err := url.Parse(repoWebURL(gi, repo))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Host)
}

// eachHook does something to the hook of each repository a project's previews
// read. A hook reports what happens there at once; without one a preview still
// follows, minutes later.
func (s *PreviewService) eachHook(ctx context.Context, set *db.PreviewSettings, do func(integration uuid.UUID, repo string)) {
	sources, err := s.sources(ctx, set)
	if err != nil {
		log.Printf("previews of project %s: webhooks: %v", set.ProjectID, err)
		return
	}
	for repo, src := range sources {
		do(src.integration.ID, repo)
	}
}

// Sync brings a project's previews in line with its open pull requests: one
// for each, up to the limit, building the newest commit, and none for a pull
// request that has closed. One from a fork gets none: its code is a
// stranger's, and would run beside the project's own with its variables.
func (s *PreviewService) Sync(ctx context.Context, projectID uuid.UUID) error {
	defer lockPreviews(projectID)()
	set, err := s.Settings(ctx, projectID)
	if err != nil {
		return err
	}
	if set == nil {
		return ErrPreviewsOff
	}
	if s.deployments.K8sConfigured() {
		err = s.sync(ctx, set)
	} else {
		err = ErrK8sNotConfigured
	}
	message := ""
	if err != nil {
		message = err.Error()
	}
	if uerr := s.db.WithContext(ctx).Model(&db.PreviewSettings{}).Where("id = ?", set.ID).
		Updates(map[string]any{"last_error": message, "checked_at": time.Now()}).Error; uerr != nil {
		return errors.Join(err, uerr)
	}
	return err
}

// wanted is an open pull request beside its preview's row, nil until it has one.
type wanted struct {
	pr     PullRequest
	repo   string
	source *source
	row    *db.Preview
}

func (s *PreviewService) sync(ctx context.Context, set *db.PreviewSettings) error {
	sources, err := s.sources(ctx, set)
	if err != nil {
		return err
	}
	var rows []db.Preview
	if err := s.db.WithContext(ctx).Where("project_id = ?", set.ProjectID).Find(&rows).Error; err != nil {
		return err
	}
	type key struct {
		repo   string
		number int
	}
	rowOf := map[key]*db.Preview{}
	for i := range rows {
		rowOf[key{rows[i].Repo, rows[i].Number}] = &rows[i]
	}

	var problems []error
	var open []wanted
	unread := map[string]bool{} // repositories whose list could not be read
	for repo, src := range sources {
		pulls, err := s.listPulls(ctx, &src.integration, repo)
		if err != nil {
			unread[repo] = true
			problems = append(problems, fmt.Errorf("%s: %w", repo, err))
			continue
		}
		for _, pr := range pulls {
			if pr.Fork {
				continue
			}
			open = append(open, wanted{pr: pr, repo: repo, source: src, row: rowOf[key{repo, pr.Number}]})
		}
	}

	// Closed pull requests first, so the ones waiting get their place. A list
	// that could not be read says nothing about what is closed.
	isOpen := map[key]bool{}
	for _, w := range open {
		isOpen[key{w.repo, w.pr.Number}] = true
	}
	live := 0
	for i := range rows {
		p := &rows[i]
		if unread[p.Repo] || isOpen[key{p.Repo, p.Number}] {
			if p.LevelID != nil {
				live++
			}
			continue
		}
		if err := s.dropLevel(ctx, p); err != nil {
			problems = append(problems, fmt.Errorf("delete %s#%d's preview: %w", p.Repo, p.Number, err))
			live++
			continue
		}
		s.sayClosed(ctx, set, p)
		if err := s.db.WithContext(ctx).Delete(&db.Preview{}, "id = ?", p.ID).Error; err != nil {
			return err
		}
	}

	// The ones that have a place keep it, and the rest go by what is newest.
	sort.SliceStable(open, func(i, j int) bool {
		a, b := open[i], open[j]
		if ha, hb := a.row != nil && a.row.LevelID != nil, b.row != nil && b.row.LevelID != nil; ha != hb {
			return ha
		}
		return a.pr.activity(a.row).After(b.pr.activity(b.row))
	})
	held := checkProjectHold(ctx, s.db, set.ProjectID)
	if held != nil {
		problems = append(problems, held)
	}
	again := false
	defer func() {
		if again {
			time.AfterFunc(previewNamespaceDelay, func() { s.SyncSoon(set.ProjectID) })
		}
	}()
	idleBefore := time.Now().Add(-time.Duration(set.IdleDays) * 24 * time.Hour)
	for _, w := range open {
		if w.pr.Commit == "" {
			continue // GitLab names none while it works a new one out
		}
		p, active := w.row, w.pr.activity(w.row)
		if p == nil {
			p = &db.Preview{ProjectID: set.ProjectID, GitIntegrationID: w.source.integration.ID, Repo: w.repo, Number: w.pr.Number}
		}
		p.Title, p.URL, p.Branch, p.Commit = w.pr.Title, w.pr.URL, w.pr.Branch, w.pr.Commit
		p.LastActivityAt = active
		if p.Status == db.PreviewLive && p.LevelID == nil {
			p.Status = db.PreviewRemoved // its level was deleted as a level
		}
		switch {
		case p.LastActivityAt.Before(idleBefore):
			if p.LevelID != nil {
				if err := s.dropLevel(ctx, p); err != nil {
					problems = append(problems, fmt.Errorf("delete %s#%d's preview: %w", p.Repo, p.Number, err))
					break
				}
				live--
			}
			if p.Status != db.PreviewRemoved {
				p.Status, p.Error, p.DeployedCommit = db.PreviewIdle, "", ""
			}
		case held != nil:
			if p.Status == "" {
				p.Status = db.PreviewWaiting
			}
		case p.Status == db.PreviewRemoved && p.DeployedCommit == p.Commit:
			// Until the next push.
		case p.LevelID == nil && live >= set.MaxActive:
			p.Status, p.Error = db.PreviewWaiting, ""
		case p.LevelID == nil:
			err := s.create(ctx, set, p, w.source.services)
			if errors.Is(err, errNamespaceGoing) {
				p.LevelID, p.Status, p.Error = nil, db.PreviewWaiting, ""
				again = true
				break
			}
			if err != nil {
				p.LevelID, p.Status, p.Error = nil, db.PreviewFailed, err.Error()
				break
			}
			live++
			s.deploy(ctx, set, p, w.source)
		case p.DeployedCommit != p.Commit:
			s.deploy(ctx, set, p, w.source)
		}
		if err := s.save(ctx, p); err != nil {
			return err
		}
	}
	return errors.Join(problems...)
}

func (s *PreviewService) listPulls(ctx context.Context, gi *db.GitIntegration, repo string) ([]PullRequest, error) {
	if s.pulls != nil {
		return s.pulls(ctx, gi, repo)
	}
	return s.git.openPullRequests(ctx, gi, repo)
}

// changedFiles are the files that differ between two commits of repo, none when
// that cannot be told.
func (s *PreviewService) changedFiles(ctx context.Context, gi *db.GitIntegration, repo, from, to string) []string {
	if s.changes != nil {
		return s.changes(repo, from, to)
	}
	files, err := s.git.changedFiles(ctx, gi, repo, from, to)
	if err != nil {
		log.Printf("previews: what changed in %s from %s to %s: %v", repo, shortCommit(from), shortCommit(to), err)
		return nil
	}
	return files
}

func (s *PreviewService) save(ctx context.Context, p *db.Preview) error {
	return s.db.WithContext(ctx).Omit("Project", "Level", "GitIntegration").Save(p).Error
}

// dropLevel deletes the level a preview runs in, if it has one.
func (s *PreviewService) dropLevel(ctx context.Context, p *db.Preview) error {
	if p.LevelID == nil {
		return nil
	}
	var level db.Project
	err := s.db.WithContext(ctx).First(&level, "id = ?", *p.LevelID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil {
		if _, err := s.promotions.deleteLevel(ctx, level); err != nil {
			return err
		}
	}
	p.LevelID, p.Level = nil, nil
	return nil
}

// create makes a preview's level with its copies of the services, all or
// nothing, and records it on p. Nothing runs yet.
func (s *PreviewService) create(ctx context.Context, set *db.PreviewSettings, p *db.Preview, services []db.Service) error {
	root, err := s.projects.Get(ctx, set.ProjectID)
	if err != nil {
		return err
	}
	base, err := s.projects.Get(ctx, set.BaseLevelID)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		name, err := previewName(tx, root, p.Number)
		if err != nil {
			return err
		}
		if going, err := appk8s.NamespaceTerminating(ctx, s.deployments.k8s, root.Slug+"-"+name); err != nil {
			return err
		} else if going {
			return errNamespaceGoing
		}
		level := db.Project{
			OrganizationID:  root.OrganizationID,
			Name:            root.Name,
			Slug:            root.Slug + "-" + name,
			ParentProjectID: &root.ID,
			PreviewOf:       &base.ID,
			EnvName:         name,
			EnvLevel:        db.PreviewEnvLevel,
			Sandboxed:       base.Sandboxed,
		}
		if err := tx.Create(&level).Error; err != nil {
			return err
		}
		copies, made := map[uuid.UUID]uuid.UUID{}, map[string]db.PreviewCopy{}
		for _, sv := range services {
			def, err := definitionOf(ctx, tx, sv)
			if err != nil {
				return err
			}
			dst, err := copyForPreview(ctx, tx, sv, level.ID)
			if err != nil {
				return err
			}
			copies[sv.ID] = dst.ID
			made[lineageOf(sv).String()] = db.PreviewCopy{Definition: def}
		}
		if err := linkCopies(tx, level.ID, copies); err != nil {
			return err
		}
		p.Copies = made
		p.LevelID, p.Status, p.Error, p.DeployedCommit = &level.ID, db.PreviewLive, "", ""
		return tx.Omit("Project", "Level", "GitIntegration").Save(p).Error
	})
}

// previewName is a free level name for a pull request: pr-12, or pr-12-2 when
// another repository's number 12, or a level, has that one.
func previewName(tx *gorm.DB, root *db.Project, number int) (string, error) {
	for i := 1; i <= 20; i++ {
		name := fmt.Sprintf("pr-%d", number)
		if i > 1 {
			name = fmt.Sprintf("%s-%d", name, i)
		}
		if len(root.Slug)+1+len(name) > maxNamespace {
			return "", fmt.Errorf("the preview's namespace, %q, is longer than Kubernetes allows (%d characters)", root.Slug+"-"+name, maxNamespace)
		}
		var taken int64
		if err := tx.Model(&db.Project{}).
			Where("slug = ? OR (parent_project_id = ? AND env_name = ?)", root.Slug+"-"+name, root.ID, name).
			Count(&taken).Error; err != nil {
			return "", err
		}
		if taken == 0 {
			return name, nil
		}
	}
	return "", ErrPreviewNamesTaken
}

// deploy sends p.Commit to build in the preview's level, giving it the
// databases it may not borrow first. What goes wrong is left on p. A commit is
// sent once: a failed build is the pull request's to fix, with a push. A
// service the push has nothing for keeps running what it runs.
func (s *PreviewService) deploy(ctx context.Context, set *db.PreviewSettings, p *db.Preview, src *source) {
	p.DeployedCommit, p.Error = p.Commit, ""
	var problems []string
	defer func() { p.Error = strings.Join(problems, "\n") }()

	if err := s.refresh(ctx, p, src.services); err != nil {
		problems = append(problems, "bring its settings up to date: "+err.Error())
		return
	}
	if err := s.provisionVolumes(ctx, *p.LevelID); err != nil {
		problems = append(problems, err.Error())
		return
	}
	var services []db.Service
	if err := s.db.WithContext(ctx).Preload("BuildConfig").Where("project_id = ? AND type = ?", *p.LevelID, db.ServiceTypeApplication).
		Order("name").Find(&services).Error; err != nil {
		problems = append(problems, err.Error())
		return
	}
	if !set.UseProductionDatabase {
		if err := s.ownDatabases(ctx, set, *p.LevelID, services); err != nil {
			problems = append(problems, err.Error())
			return
		}
	}
	changed := map[string][]string{}
	for _, sv := range services {
		if err := s.db.WithContext(ctx).Model(&db.BuildConfig{}).Where("service_id = ?", sv.ID).
			Update("branch", p.Branch).Error; err != nil {
			problems = append(problems, sv.Name+": "+err.Error())
			continue
		}
		if sv.BuildConfig != nil && s.untouched(ctx, src, p, sv, sv.BuildConfig.WatchPaths, changed) {
			continue
		}
		// The commit it replaces: finishing after this one, it would win.
		if err := s.deployments.cancelActive(ctx, sv.ID, "Replaced by a newer commit."); err != nil {
			problems = append(problems, sv.Name+": "+err.Error())
			continue
		}
		if _, err := s.deployments.Trigger(ctx, TriggerInput{ServiceID: sv.ID, Commit: p.Commit}); err != nil {
			problems = append(problems, sv.Name+": "+err.Error())
			continue
		}
		if made, ok := p.Copies[lineageOf(sv).String()]; ok {
			made.Commit = p.Commit
			p.Copies[lineageOf(sv).String()] = made
		}
	}
}

// ownDatabases gives a preview an empty database in place of each one its
// services would borrow from above the level it copies, or from production
// when it copies that. A database of the copied level's own is shared.
func (s *PreviewService) ownDatabases(ctx context.Context, set *db.PreviewSettings, level uuid.UUID, services []db.Service) error {
	done := map[uuid.UUID]bool{}
	for _, sv := range services {
		attached, err := s.varGroups.ListForService(ctx, sv.ID)
		if err != nil {
			return err
		}
		used, err := s.varGroups.nearestCopies(ctx, set.BaseLevelID, attached)
		if err != nil {
			return err
		}
		for _, g := range used {
			if g.ServiceID == nil || done[*g.ServiceID] {
				continue
			}
			done[*g.ServiceID] = true
			var pub db.Service
			if err := s.db.WithContext(ctx).Preload("Project").First(&pub, "id = ?", *g.ServiceID).Error; err != nil {
				return err
			}
			home := pub.Project
			inProject := home.ID == set.ProjectID || (home.ParentProjectID != nil && *home.ParentProjectID == set.ProjectID)
			shared := home.ID == set.BaseLevelID && home.ParentProjectID != nil
			if pub.Type != db.ServiceTypeDatabase || !inProject || shared {
				continue
			}
			if _, err := s.promotions.OwnDatabase(ctx, level, pub.ID, false); err != nil && !errors.Is(err, ErrHasOwnDatabase) {
				return fmt.Errorf("an empty %s: %w", pub.Name, err)
			}
		}
	}
	return nil
}

// ─── Keeping previews off production's databases ──────────────────────────────

// keepFromProduction refuses the groups a preview of root would use when one
// is published by a production database, unless its settings let it.
func (s *VariableGroupService) keepFromProduction(ctx context.Context, root uuid.UUID, groups []db.VariableGroup) error {
	var publishers []uuid.UUID
	for _, g := range groups {
		if g.ServiceID != nil {
			publishers = append(publishers, *g.ServiceID)
		}
	}
	if len(publishers) == 0 {
		return nil
	}
	set, err := previewSettings(ctx, s.db, root)
	if err != nil || (set != nil && set.UseProductionDatabase) {
		return err
	}
	var names []string
	if err := s.db.WithContext(ctx).Model(&db.Service{}).
		Joins("JOIN projects ON projects.id = services.project_id").
		Where("services.id IN ? AND services.type = ? AND projects.parent_project_id IS NULL", publishers, db.ServiceTypeDatabase).
		Order("services.name").Pluck("services.name", &names).Error; err != nil {
		return err
	}
	if len(names) > 0 {
		return fmt.Errorf("%w: its variables come from %s in production", ErrPreviewProductionDatabase, strings.Join(names, ", "))
	}
	return nil
}

// checkTypedDatabases refuses a preview's service whose variables or config
// files have the address of a production database typed in, which no variable
// group shows. A database Meshploy does not run cannot be told from any other address.
func (s *VariableGroupService) checkTypedDatabases(ctx context.Context, serviceID uuid.UUID) error {
	var sv db.Service
	if err := s.db.WithContext(ctx).Preload("Project").Preload("BuildConfig").First(&sv, "id = ?", serviceID).Error; err != nil {
		return err
	}
	if sv.Project.PreviewOf == nil {
		return nil
	}
	set, err := previewSettings(ctx, s.db, *sv.Project.ParentProjectID)
	if err != nil || (set != nil && set.UseProductionDatabase) {
		return err
	}
	groups, err := s.ListForService(ctx, serviceID)
	if err != nil {
		return err
	}
	text, err := s.typedText(ctx, &sv, groups)
	if err != nil {
		return err
	}

	var databases []db.Service
	if err := s.db.WithContext(ctx).Preload("Project").Preload("Ports").Preload("DatabaseConfig").
		Joins("JOIN projects ON projects.id = services.project_id").
		Where("services.type = ? AND projects.organization_id = ? AND projects.parent_project_id IS NULL", db.ServiceTypeDatabase, sv.Project.OrganizationID).
		Find(&databases).Error; err != nil {
		return err
	}
	for i := range databases {
		d := &databases[i]
		addresses := []string{
			workloadName(ctx, s.db, d) + "." + d.Project.Slug,
			slugify(d.Name) + "." + d.Project.Slug,
		}
		for _, port := range d.Ports {
			if port.NodePort != 0 {
				addresses = append(addresses, fmt.Sprintf(":%d", port.NodePort))
			}
		}
		for _, a := range addresses {
			if namesAddress(text, a) {
				return fmt.Errorf("%w: %s has the address of %s in production typed into its variables or a config file", ErrPreviewProductionDatabase, sv.Name, d.Name)
			}
		}
	}
	return nil
}

// typedText is all the text someone wrote for sv that it runs or builds with:
// its variables, those of its groups that no service publishes, and its config
// files.
func (s *VariableGroupService) typedText(ctx context.Context, sv *db.Service, groups []db.VariableGroup) (string, error) {
	typed := []string{string(sv.EnvVars)}
	if sv.BuildConfig != nil {
		typed = append(typed, string(sv.BuildConfig.BuildEnvVars), buildArgLines(sv.BuildConfig.BuildArgs))
	}
	for _, g := range groups {
		if g.ServiceID != nil {
			continue // resolved, and checked, by nearestCopies
		}
		var items []db.VariableGroupItem
		if err := s.db.WithContext(ctx).Where("group_id = ?", g.ID).Find(&items).Error; err != nil {
			return "", err
		}
		for _, item := range items {
			typed = append(typed, string(item.Value))
		}
	}
	var files []db.ConfigFile
	if err := s.db.WithContext(ctx).Where("id IN (?)",
		s.db.Model(&db.ServiceConfigFile{}).Select("config_file_id").Where("service_id = ?", sv.ID)).Find(&files).Error; err != nil {
		return "", err
	}
	for _, f := range files {
		typed = append(typed, string(f.Content))
	}
	return strings.Join(typed, "\n"), nil
}

// namesAddress reports whether address stands in text as a whole, and not as
// part of a longer name or number: pg.shop is not in my-pg.shop, nor in
// pg.shop-staging.
func namesAddress(text, address string) bool {
	part := func(c byte) bool {
		return c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	for from := 0; ; {
		i := strings.Index(text[from:], address)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(address)
		if (address[0] == ':' || start == 0 || !part(text[start-1])) && (end == len(text) || !part(text[end])) {
			return true
		}
		from = start + 1
	}
}
