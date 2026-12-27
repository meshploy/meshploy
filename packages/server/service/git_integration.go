package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"gorm.io/gorm"
)

// tokenRenewals holds a lock for each connection whose token was renewed.
var tokenRenewals sync.Map

// GitIntegrationService handles GitHub App setup, installation flows, and repo listing.
type GitIntegrationService struct {
	db      *gorm.DB
	cfg     *config.Config
	domains *DomainService
}

// apiBase is the API address a provider should be given now: the primary
// domain's, which can move, rather than API_BASE_URL, which is written once at
// install.
func (s *GitIntegrationService) apiBase(orgID uuid.UUID) string {
	if s.domains != nil {
		if u := s.domains.PlatformURL(context.Background(), orgID, "api"); u != "" {
			return u
		}
	}
	if s.cfg == nil {
		return ""
	}
	return strings.TrimRight(s.cfg.APIBaseURL, "/")
}

// consoleBase is the console address to show a provider, on the primary.
func (s *GitIntegrationService) consoleBase(orgID uuid.UUID) string {
	if s.domains != nil {
		if u := s.domains.PlatformURL(context.Background(), orgID, "console"); u != "" {
			return u
		}
	}
	if s.cfg == nil {
		return ""
	}
	return strings.TrimRight(s.cfg.FrontendURL, "/")
}

// registeredBase is where this integration's provider-side registrations
// point, taking an integration recorded before the field existed to have
// registered the install's API_BASE_URL.
func (s *GitIntegrationService) registeredBase(g *db.GitIntegration) string {
	if g.RegisteredAPIBase != "" {
		return g.RegisteredAPIBase
	}
	if s.cfg == nil {
		return ""
	}
	// install.sh writes API_BASE_URL as https://api.<DOMAIN>. Where it is unset
	// or still the development default, the install domain says the same thing
	// - and a blank here would make the integration invisible to the check that
	// stops its domain being removed.
	if u := strings.TrimRight(s.cfg.APIBaseURL, "/"); u != "" && !strings.Contains(u, "localhost") {
		return u
	}
	if s.cfg.Domain != "" {
		return "https://api." + s.cfg.Domain
	}
	return ""
}

// GitRepo is a minimal repo descriptor returned to callers.
type GitRepo struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
}

// ─── GitHub App per-integration flow ─────────────────────────────────────────

// InitGitHubIntegration creates a pending GitIntegration row (no credentials yet),
// then returns the GitHub manifest-setup URL and manifest JSON the frontend must
// POST to GitHub to create the GitHub App.
// Each call creates a separate GitHub App - multiple pending integrations are allowed.
// projectID, when given, reserves the connection for that project (a level's
// project, never the level); createdBy is who asked.
func (s *GitIntegrationService) InitGitHubIntegration(
	ctx context.Context,
	orgID uuid.UUID,
	githubOrg string,
	startedFrom string,
	projectID, createdBy *uuid.UUID,
) (row *db.GitIntegration, githubURL, manifest string, err error) {
	return s.initGitHubApp(ctx, orgID, githubOrg, startedFrom, projectID, createdBy, "")
}

// InitGitHubRunnersApp starts a GitHub App that only runs CI jobs on the
// workspace's machines: it may manage the organisation's self-hosted runners
// and nothing else, so it cannot read code and receives no events. It is an
// organisation's App, for runner pools, never a project's.
func (s *GitIntegrationService) InitGitHubRunnersApp(ctx context.Context, orgID uuid.UUID, githubOrg string, createdBy *uuid.UUID) (row *db.GitIntegration, githubURL, manifest string, err error) {
	if err := requireFeature(ctx, s.db, orgID, FeatureRunners); err != nil {
		return nil, "", "", err
	}
	return s.initGitHubApp(ctx, orgID, githubOrg, "", nil, createdBy, db.GitPurposeRunners)
}

// gitHubAppManifest is what a new App asks for: reading code, push and pull
// request events to build from, and writing on a pull request to say where its
// preview is; or for runners only the organisation's self-hosted runners.
func gitHubAppManifest(purpose string) (permissions map[string]string, events []string, hookActive bool) {
	if purpose == db.GitPurposeRunners {
		return map[string]string{
			"metadata":                         "read",
			"organization_self_hosted_runners": "write",
		}, []string{}, false
	}
	return map[string]string{
		"contents":      "read",
		"metadata":      "read",
		"pull_requests": "write",
	}, []string{"push", "pull_request"}, true
}

func (s *GitIntegrationService) initGitHubApp(
	ctx context.Context,
	orgID uuid.UUID,
	githubOrg string,
	startedFrom string,
	projectID, createdBy *uuid.UUID,
	purpose string,
) (row *db.GitIntegration, githubURL, manifest string, err error) {
	if projectID != nil {
		root, err := rootProject(ctx, s.db, *projectID)
		if err != nil {
			return nil, "", "", huma.Error404NotFound("project not found")
		}
		projectID = &root
	}
	if startedFrom == "console" || !IsConsoleName(startedFrom) {
		startedFrom = ""
	}
	autoName := "github-" + time.Now().UTC().Format("20060102-150405")
	apiBase := s.apiBase(orgID)
	row = &db.GitIntegration{
		OrganizationID:    orgID,
		Provider:          "github",
		AuthMethod:        "app",
		Name:              autoName,
		RegisteredAPIBase: apiBase,
		StartedFrom:       startedFrom,
		ProjectID:         projectID,
		CreatedBy:         createdBy,
		Purpose:           purpose,
	}
	if err = s.db.WithContext(ctx).Create(row).Error; err != nil {
		return nil, "", "", huma.Error500InternalServerError("failed to create git integration")
	}
	permissions, events, hookActive := gitHubAppManifest(purpose)

	state := buildState(row.ID.String(), s.cfg.JWTSecret)

	base := s.consoleBase(orgID)
	m := map[string]any{
		// What a repository's owner is asked to let in: the organisation's
		// brand, made unique, since GitHub refuses a name any App already has.
		// The runners App says so, as it sits beside the source App in the
		// organisation's installed Apps.
		"name":                appName(db.BrandOf(ctx, s.db, orgID).Name, gitAppLabel(purpose), time.Now()),
		"url":                 base,
		"redirect_url":        apiBase + "/api/v1/github/app-callback",
		"callback_urls":       []string{apiBase + "/api/v1/github/callback"},
		"setup_url":           apiBase + "/api/v1/github/callback",
		"public":              false,
		"default_permissions": permissions,
		"default_events":      events,
		"hook_attributes": map[string]any{
			"url":    apiBase + "/api/v1/webhooks/github/" + row.ID.String(),
			"active": hookActive,
		},
	}
	b, err := json.Marshal(m)
	if err != nil {
		_ = s.db.WithContext(ctx).Delete(row)
		return nil, "", "", fmt.Errorf("marshal manifest: %w", err)
	}
	manifest = string(b)

	if githubOrg != "" {
		githubURL = fmt.Sprintf("https://github.com/organizations/%s/settings/apps/new?state=%s", githubOrg, state)
	} else {
		githubURL = fmt.Sprintf("https://github.com/settings/apps/new?state=%s", state)
	}
	return row, githubURL, manifest, nil
}

// HandleAppCallback is called by the GitHub redirect after manifest app creation.
// It exchanges the code for GitHub App credentials and stores them on the
// specific GitIntegration row identified by the state token.
func (s *GitIntegrationService) HandleAppCallback(ctx context.Context, code, state string) error {
	integrationIDStr, err := validateState(state, s.cfg.JWTSecret)
	if err != nil {
		return fmt.Errorf("invalid state: %w", err)
	}
	integrationID, err := uuid.Parse(integrationIDStr)
	if err != nil {
		return fmt.Errorf("invalid state payload: not a valid integration ID")
	}

	var integration db.GitIntegration
	if err := s.db.WithContext(ctx).First(&integration, integrationID).Error; err != nil {
		return fmt.Errorf("integration not found")
	}
	if integration.Provider != "github" {
		return fmt.Errorf("integration is not a GitHub integration")
	}

	// Exchange code → app credentials.
	exchangeURL := fmt.Sprintf("https://api.github.com/app-manifests/%s/conversions", code)
	req, _ := http.NewRequest(http.MethodPost, exchangeURL, bytes.NewReader(nil))
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("GitHub API request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("GitHub returned %d: %s", resp.StatusCode, string(body))
	}

	var result struct {
		ID            int64  `json:"id"`
		Slug          string `json:"slug"`
		ClientID      string `json:"client_id"`
		ClientSecret  string `json:"client_secret"`
		PEM           string `json:"pem"`
		WebhookSecret string `json:"webhook_secret"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}

	updates := map[string]any{
		"gh_app_id":         fmt.Sprintf("%d", result.ID),
		"gh_app_slug":       result.Slug,
		"gh_client_id":      result.ClientID,
		"gh_client_secret":  db.EncryptedString(result.ClientSecret),
		"gh_private_key":    db.EncryptedString(result.PEM),
		"gh_webhook_secret": db.EncryptedString(result.WebhookSecret),
		"name":              result.Slug,
	}
	return s.db.WithContext(ctx).Model(&integration).Updates(updates).Error
}

// GitHubInstallURL returns the GitHub App installation URL for a specific integration.
// The state token encodes the integration ID so the install callback knows which row to update.
func (s *GitIntegrationService) GitHubInstallURL(ctx context.Context, integrationID uuid.UUID, githubOrg string) (string, error) {
	var integration db.GitIntegration
	if err := s.db.WithContext(ctx).First(&integration, integrationID).Error; err != nil {
		return "", huma.Error404NotFound("git integration not found")
	}
	if integration.GHAppSlug == "" {
		return "", huma.Error400BadRequest("GitHub App credentials not yet set — complete the manifest setup first")
	}

	state := buildState(integrationID.String(), s.cfg.JWTSecret)
	installURL := fmt.Sprintf("https://github.com/apps/%s/installations/new?state=%s", integration.GHAppSlug, state)
	if githubOrg != "" {
		targetID, err := fetchGitHubOrgID(githubOrg)
		if err != nil {
			return "", huma.Error400BadRequest("could not find GitHub org: " + err.Error())
		}
		installURL += fmt.Sprintf("&suggested_target_id=%d", targetID)
	}
	return installURL, nil
}

// StartedFrom is the platform name the connection a callback's state names was
// begun from, or "" for the console, which is also the answer for a state that
// does not verify; and the project it is reserved for, if any.
func (s *GitIntegrationService) StartedFrom(ctx context.Context, state string) (string, *uuid.UUID) {
	idText, err := validateState(state, s.cfg.JWTSecret)
	if err != nil {
		return "", nil
	}
	id, err := uuid.Parse(idText)
	if err != nil {
		return "", nil
	}
	var row db.GitIntegration
	if s.db.WithContext(ctx).Select("started_from", "project_id").First(&row, id).Error != nil {
		return "", nil
	}
	return row.StartedFrom, row.ProjectID
}

// CallbackPage is the console page GitHub's redirects return to for the App
// a state names: the runner pools for a runners App, the git connections
// otherwise (and for a state that does not verify).
func (s *GitIntegrationService) CallbackPage(ctx context.Context, state string) string {
	const connections = "/integrations/git"
	idText, err := validateState(state, s.cfg.JWTSecret)
	if err != nil {
		return connections
	}
	id, err := uuid.Parse(idText)
	if err != nil {
		return connections
	}
	var row db.GitIntegration
	if s.db.WithContext(ctx).Select("purpose").First(&row, id).Error == nil && row.Purpose == db.GitPurposeRunners {
		return "/runners"
	}
	return connections
}

// HandleGitHubCallback validates the install state, sets InstallationID on the
// specific GitIntegration row, and updates the name to the installed account login.
func (s *GitIntegrationService) HandleGitHubCallback(ctx context.Context, installationID, state string) (*db.GitIntegration, error) {
	integrationIDStr, err := validateState(state, s.cfg.JWTSecret)
	if err != nil {
		return nil, fmt.Errorf("invalid state: %w", err)
	}
	integrationID, err := uuid.Parse(integrationIDStr)
	if err != nil {
		return nil, fmt.Errorf("invalid state payload: not a valid integration ID")
	}

	var integration db.GitIntegration
	if err := s.db.WithContext(ctx).First(&integration, integrationID).Error; err != nil {
		return nil, fmt.Errorf("integration not found")
	}

	appJWT, err := generateAppJWT(integration.GHAppID, string(integration.GHPrivateKey))
	if err != nil {
		return nil, fmt.Errorf("failed to generate GitHub App JWT: %w", err)
	}
	accountLogin, err := fetchInstallationLogin(installationID, appJWT)
	if err != nil {
		accountLogin = integration.Name // keep existing name if fetch failed
	}

	updates := map[string]any{
		"installation_id": db.EncryptedString(installationID),
		"name":            accountLogin,
	}
	if err := s.db.WithContext(ctx).Model(&integration).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("failed to save installation: %w", err)
	}
	integration.InstallationID = db.EncryptedString(installationID)
	integration.Name = accountLogin
	integration.Connected = true
	return &integration, nil
}

// ─── Org-level integration management ────────────────────────────────────────

// InOrg reports whether the integration is orgID's. Every route that names an
// integration asks, since its id alone would otherwise reach another org's
// credentials.
func (s *GitIntegrationService) InOrg(ctx context.Context, orgID, id uuid.UUID) error {
	var n int64
	if err := s.db.WithContext(ctx).Model(&db.GitIntegration{}).
		Where("id = ? AND organization_id = ?", id, orgID).Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return ErrGitIntegrationNotFound
	}
	return nil
}

// ErrGitIntegrationReserved is a connection reserved for another project.
var ErrGitIntegrationReserved = errors.New("this git connection belongs to another project")

// UsableIn reports whether a project may build from a connection: one
// reserved for a project serves that project and its levels only.
func (s *GitIntegrationService) UsableIn(ctx context.Context, orgID, id, projectID uuid.UUID) error {
	var row db.GitIntegration
	// A runners App cannot read code: to a build it is no connection at all.
	err := s.db.WithContext(ctx).Select("id", "project_id").Where("id = ? AND organization_id = ? AND purpose = ''", id, orgID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrGitIntegrationNotFound
	}
	if err != nil || row.ProjectID == nil {
		return err
	}
	root, err := rootProject(ctx, s.db, projectID)
	if err != nil || root != *row.ProjectID {
		return ErrGitIntegrationReserved
	}
	return nil
}

// GetByID returns a single git integration by its ID (no org scoping - used internally).
func (s *GitIntegrationService) GetByID(ctx context.Context, id uuid.UUID) (*db.GitIntegration, error) {
	var row db.GitIntegration
	if err := s.db.WithContext(ctx).First(&row, id).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// List returns all git integrations for an org with Connected computed.
func (s *GitIntegrationService) List(ctx context.Context, orgID uuid.UUID) ([]db.GitIntegration, error) {
	rows := make([]db.GitIntegration, 0)
	// A runners App cannot read code, so it is no place to build from; the
	// runner pools list their own (ListRunnerApps).
	if err := s.db.WithContext(ctx).Where("organization_id = ? AND purpose = ''", orgID).Find(&rows).Error; err != nil {
		return nil, huma.Error500InternalServerError("failed to list git integrations")
	}
	for i := range rows {
		rows[i].Connected = string(rows[i].InstallationID) != ""
	}
	return rows, nil
}

// ListRunnerApps returns the org's runners Apps, connected or not.
func (s *GitIntegrationService) ListRunnerApps(ctx context.Context, orgID uuid.UUID) ([]db.GitIntegration, error) {
	rows := make([]db.GitIntegration, 0)
	if err := s.db.WithContext(ctx).Where("organization_id = ? AND purpose = ?", orgID, db.GitPurposeRunners).
		Order("created_at").Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].Connected = string(rows[i].InstallationID) != ""
	}
	return rows, nil
}

// Delete removes an integration by ID.
func (s *GitIntegrationService) Delete(ctx context.Context, id uuid.UUID) error {
	var integration db.GitIntegration
	if err := s.db.WithContext(ctx).First(&integration, id).Error; err != nil {
		return huma.Error404NotFound("git integration not found")
	}
	// A runners App registers its pools' runners: without it they stop with
	// nothing said, so the pools go first.
	var pools int64
	s.db.WithContext(ctx).Model(&db.RunnerPool{}).Where("git_integration_id = ?", id).Count(&pools)
	if pools > 0 {
		return huma.Error409Conflict(fmt.Sprintf("%d runner pools use this GitHub App: remove them first", pools))
	}
	if err := s.db.WithContext(ctx).Delete(&db.GitIntegration{}, id).Error; err != nil {
		return huma.Error500InternalServerError("failed to delete git integration")
	}
	return nil
}

// abandonedAppAfter is how long a GitHub App setup waits for GitHub before its
// row is removed. The row is made before the visit, because the App's webhook
// URL names it; a visit abandoned or blocked leaves one behind each time.
const abandonedAppAfter = time.Hour

// StartAbandonedAppReaper removes, hourly, the rows of GitHub App setups that
// GitHub never completed.
func (s *GitIntegrationService) StartAbandonedAppReaper(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		s.pruneAbandonedApps(ctx, time.Now().Add(-abandonedAppAfter))
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// pruneAbandonedApps deletes GitHub App rows made before cutoff that never got
// an App from GitHub. Nothing can build from one: it has no repositories.
func (s *GitIntegrationService) pruneAbandonedApps(ctx context.Context, cutoff time.Time) {
	res := s.db.WithContext(ctx).
		Where("provider = ? AND auth_method = ? AND gh_app_id = '' AND created_at < ?", "github", "app", cutoff).
		Delete(&db.GitIntegration{})
	if res.Error != nil {
		log.Printf("git: prune abandoned GitHub App setups: %v", res.Error)
	}
}

// OAuthReconnect resets the OAuth access token on a pending GitLab/Gitea OAuth
// integration and returns a fresh authorization URL using the stored client credentials.
func (s *GitIntegrationService) OAuthReconnect(ctx context.Context, integrationID uuid.UUID) (string, error) {
	var integration db.GitIntegration
	if err := s.db.WithContext(ctx).First(&integration, integrationID).Error; err != nil {
		return "", huma.Error404NotFound("git integration not found")
	}
	if integration.AuthMethod != "oauth" {
		return "", huma.Error400BadRequest("integration is not OAuth-based")
	}

	// Clear the stale tokens so the row returns to pending state.
	if err := s.db.WithContext(ctx).Model(&integration).Updates(map[string]any{
		"installation_id":      db.EncryptedString(""),
		"o_auth_refresh_token": db.EncryptedString(""),
		"o_auth_token_expiry":  nil,
	}).Error; err != nil {
		return "", huma.Error500InternalServerError("failed to reset integration")
	}

	state := buildState(integrationID.String(), s.cfg.JWTSecret)
	clientID := integration.OAuthClientID
	redirectURI := integration.OAuthRedirectURI

	var authURL string
	switch integration.Provider {
	case "gitlab":
		base := gitLabBase(integration.BaseURL)
		authURL = fmt.Sprintf("%s/oauth/authorize?client_id=%s&redirect_uri=%s&response_type=code&scope=%s&state=%s",
			base, url.QueryEscape(clientID), url.QueryEscape(redirectURI),
			url.QueryEscape("api read_user read_repository"), state)
	case "gitea":
		base := strings.TrimRight(integration.BaseURL, "/")
		authURL = fmt.Sprintf("%s/login/oauth/authorize?client_id=%s&redirect_uri=%s&response_type=code&state=%s",
			base, url.QueryEscape(clientID), url.QueryEscape(redirectURI), state)
	default:
		return "", huma.Error400BadRequest("unsupported provider: " + integration.Provider)
	}
	return authURL, nil
}

// ListBranches returns branch names for a specific repo in a git integration.
func (s *GitIntegrationService) ListBranches(ctx context.Context, integrationID uuid.UUID, repo string) ([]string, error) {
	var integration db.GitIntegration
	if err := s.db.WithContext(ctx).First(&integration, integrationID).Error; err != nil {
		return nil, huma.Error404NotFound("git integration not found")
	}

	switch integration.Provider {
	case "gitlab":
		token, err := s.resolveOAuthToken(ctx, &integration, false)
		if err == errUnauthorized {
			return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		branches, err := listGitLabBranches(integration.BaseURL, token, repo)
		if err == errUnauthorized {
			token, err = s.resolveOAuthToken(ctx, &integration, true)
			if err == errUnauthorized {
				return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
			}
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			branches, err = listGitLabBranches(integration.BaseURL, token, repo)
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("failed to list GitLab branches: " + err.Error())
		}
		return branches, nil
	case "gitea":
		token, err := s.resolveOAuthToken(ctx, &integration, false)
		if err == errUnauthorized {
			return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		branches, err := listGiteaBranches(integration.BaseURL, token, repo)
		if err == errUnauthorized {
			token, err = s.resolveOAuthToken(ctx, &integration, true)
			if err == errUnauthorized {
				return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
			}
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			branches, err = listGiteaBranches(integration.BaseURL, token, repo)
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("failed to list Gitea branches: " + err.Error())
		}
		return branches, nil
	case "bitbucket":
		token, err := s.resolveOAuthToken(ctx, &integration, false)
		if err == errUnauthorized {
			return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		branches, err := listBitbucketBranches(token, repo)
		if err == errUnauthorized {
			token, err = s.resolveOAuthToken(ctx, &integration, true)
			if err == errUnauthorized {
				return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
			}
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			branches, err = listBitbucketBranches(token, repo)
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("failed to list Bitbucket branches: " + err.Error())
		}
		return branches, nil
	}

	// GitHub App flow - credentials are on the integration row itself.
	if integration.GHAppID == "" || string(integration.InstallationID) == "" {
		return nil, huma.Error400BadRequest("GitHub App is not fully configured — complete setup and installation first")
	}
	token, err := getInstallationToken(integration.GHAppID, string(integration.GHPrivateKey), string(integration.InstallationID))
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to get GitHub installation token: " + err.Error())
	}

	var all []string
	page := 1
	for {
		reqURL := fmt.Sprintf("https://api.github.com/repos/%s/branches?per_page=100&page=%d", repo, page)
		req, _ := http.NewRequest(http.MethodGet, reqURL, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, huma.Error500InternalServerError("GitHub API request failed")
		}
		defer resp.Body.Close()

		var result []struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			return nil, huma.Error500InternalServerError("failed to decode GitHub response")
		}
		for _, b := range result {
			all = append(all, b.Name)
		}
		if len(result) < 100 {
			break
		}
		page++
	}
	return all, nil
}

// CreatePATIntegration creates a GitLab or Gitea integration using a personal access token.
// The token is validated by hitting the provider's /user endpoint before persisting.
func (s *GitIntegrationService) CreatePATIntegration(ctx context.Context, orgID uuid.UUID, provider, name, baseURL, groups, pat string) (*db.GitIntegration, error) {
	switch provider {
	case "gitlab":
		if err := validateGitToken(gitLabBase(baseURL)+"/api/v4/user", "Bearer", pat); err != nil {
			return nil, huma.Error400BadRequest("invalid GitLab token: " + err.Error())
		}
	case "gitea":
		if baseURL == "" {
			return nil, huma.Error400BadRequest("instance URL is required for Gitea")
		}
		if err := validateGitToken(strings.TrimRight(baseURL, "/")+"/api/v1/user", "token", pat); err != nil {
			return nil, huma.Error400BadRequest("invalid Gitea token: " + err.Error())
		}
	case "bitbucket":
		// An Atlassian API token, which Bitbucket takes as a bearer. Needs
		// read:repository:bitbucket to be of any use, and
		// write:webhook:bitbucket to deploy on push.
		if err := validateGitToken(bitbucketAPI+"/user", "Bearer", pat); err != nil {
			return nil, huma.Error400BadRequest("invalid Bitbucket API token: " + err.Error())
		}
	default:
		return nil, huma.Error400BadRequest("unsupported provider: " + provider)
	}

	row := db.GitIntegration{
		OrganizationID: orgID,
		Provider:       provider,
		AuthMethod:     "pat",
		Name:           name,
		InstallationID: db.EncryptedString(pat),
		BaseURL:        baseURL,
		Groups:         groups,
		WebhookSecret:  db.EncryptedString(newWebhookSecret()),
		// Where the push hooks it creates will deliver.
		RegisteredAPIBase: s.apiBase(orgID),
	}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		return nil, huma.Error500InternalServerError("failed to save git integration")
	}
	row.Connected = true
	return &row, nil
}

// InitOAuthIntegration creates a pending GitLab/Gitea integration record and returns
// the OAuth authorization URL the user should be redirected to.
func (s *GitIntegrationService) InitOAuthIntegration(ctx context.Context, orgID uuid.UUID, provider, name, baseURL, groups, redirectURI, clientID, clientSecret string) (*db.GitIntegration, string, error) {
	row := db.GitIntegration{
		OrganizationID:    orgID,
		Provider:          provider,
		AuthMethod:        "oauth",
		Name:              name,
		BaseURL:           baseURL,
		Groups:            groups,
		OAuthClientID:     clientID,
		OAuthClientSecret: db.EncryptedString(clientSecret),
		OAuthRedirectURI:  redirectURI,
		WebhookSecret:     db.EncryptedString(newWebhookSecret()),
		RegisteredAPIBase: s.apiBase(orgID),
	}
	if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
		return nil, "", huma.Error500InternalServerError("failed to save git integration")
	}

	state := buildState(row.ID.String(), s.cfg.JWTSecret)
	var authURL string
	switch provider {
	case "gitlab":
		base := gitLabBase(baseURL)
		authURL = fmt.Sprintf("%s/oauth/authorize?client_id=%s&redirect_uri=%s&response_type=code&scope=%s&state=%s",
			base, url.QueryEscape(clientID), url.QueryEscape(redirectURI),
			url.QueryEscape("api read_user read_repository"), state)
	case "gitea":
		base := strings.TrimRight(baseURL, "/")
		authURL = fmt.Sprintf("%s/login/oauth/authorize?client_id=%s&redirect_uri=%s&response_type=code&state=%s",
			base, url.QueryEscape(clientID), url.QueryEscape(redirectURI), state)
	case "bitbucket":
		authURL = bitbucketAuthorizeURL(clientID, redirectURI, state)
	default:
		_ = s.db.WithContext(ctx).Delete(&row)
		return nil, "", huma.Error400BadRequest("unsupported provider: " + provider)
	}

	return &row, authURL, nil
}

// HandleGitLabOAuthCallback exchanges the authorization code for an access token
// and stores it on the integration record.
func (s *GitIntegrationService) HandleGitLabOAuthCallback(ctx context.Context, code, state string) (*db.GitIntegration, error) {
	integrationID, err := validateState(state, s.cfg.JWTSecret)
	if err != nil {
		return nil, fmt.Errorf("invalid state: %w", err)
	}
	id, err := uuid.Parse(integrationID)
	if err != nil {
		return nil, fmt.Errorf("malformed integration ID in state")
	}

	var integration db.GitIntegration
	if err := s.db.WithContext(ctx).First(&integration, id).Error; err != nil {
		return nil, fmt.Errorf("integration not found")
	}

	base := gitLabBase(integration.BaseURL)
	redirectURI := integration.OAuthRedirectURI
	tok, err := exchangeOAuthCode(base+"/oauth/token",
		integration.OAuthClientID, string(integration.OAuthClientSecret), code, redirectURI)
	if err != nil {
		return nil, fmt.Errorf("token exchange failed: %w", err)
	}

	updates := map[string]any{
		"installation_id":      db.EncryptedString(tok.AccessToken),
		"o_auth_refresh_token": db.EncryptedString(tok.RefreshToken),
		"o_auth_token_expiry":  tok.Expiry,
	}
	if err := s.db.WithContext(ctx).Model(&integration).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("failed to persist access token")
	}
	integration.InstallationID = db.EncryptedString(tok.AccessToken)
	return &integration, nil
}

// HandleGiteaOAuthCallback does the same for Gitea.
func (s *GitIntegrationService) HandleGiteaOAuthCallback(ctx context.Context, code, state string) (*db.GitIntegration, error) {
	integrationID, err := validateState(state, s.cfg.JWTSecret)
	if err != nil {
		return nil, fmt.Errorf("invalid state: %w", err)
	}
	id, err := uuid.Parse(integrationID)
	if err != nil {
		return nil, fmt.Errorf("malformed integration ID in state")
	}

	var integration db.GitIntegration
	if err := s.db.WithContext(ctx).First(&integration, id).Error; err != nil {
		return nil, fmt.Errorf("integration not found")
	}

	base := strings.TrimRight(integration.BaseURL, "/")
	redirectURI := integration.OAuthRedirectURI
	tok, err := exchangeOAuthCode(base+"/login/oauth/access_token",
		integration.OAuthClientID, string(integration.OAuthClientSecret), code, redirectURI)
	if err != nil {
		return nil, fmt.Errorf("token exchange failed: %w", err)
	}

	updates := map[string]any{
		"installation_id":      db.EncryptedString(tok.AccessToken),
		"o_auth_refresh_token": db.EncryptedString(tok.RefreshToken),
		"o_auth_token_expiry":  tok.Expiry,
	}
	if err := s.db.WithContext(ctx).Model(&integration).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("failed to persist access token")
	}
	integration.InstallationID = db.EncryptedString(tok.AccessToken)
	return &integration, nil
}

// HandleBitbucketOAuthCallback does the same for Bitbucket. Separate from the
// other two because Bitbucket wants the client credentials as HTTP Basic.
func (s *GitIntegrationService) HandleBitbucketOAuthCallback(ctx context.Context, code, state string) (*db.GitIntegration, error) {
	integrationID, err := validateState(state, s.cfg.JWTSecret)
	if err != nil {
		return nil, fmt.Errorf("invalid state: %w", err)
	}
	id, err := uuid.Parse(integrationID)
	if err != nil {
		return nil, fmt.Errorf("malformed integration ID in state")
	}

	var integration db.GitIntegration
	if err := s.db.WithContext(ctx).First(&integration, id).Error; err != nil {
		return nil, fmt.Errorf("integration not found")
	}

	tok, err := bitbucketExchangeCode(integration.OAuthClientID, string(integration.OAuthClientSecret),
		code, integration.OAuthRedirectURI)
	if err != nil {
		return nil, fmt.Errorf("token exchange failed: %w", err)
	}

	updates := map[string]any{
		"installation_id":      db.EncryptedString(tok.AccessToken),
		"o_auth_refresh_token": db.EncryptedString(tok.RefreshToken),
		"o_auth_token_expiry":  tok.Expiry,
	}
	if err := s.db.WithContext(ctx).Model(&integration).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("failed to persist access token")
	}
	integration.InstallationID = db.EncryptedString(tok.AccessToken)
	return &integration, nil
}

// resolveOAuthToken returns a valid access token for an OAuth integration.
// If force is false: only refreshes when the token is within 5 minutes of expiry.
// If force is true: always refreshes using the refresh token (called after a 401 response).
// Returns errUnauthorized if refresh is impossible (no refresh token) so the
// caller can surface a reconnect prompt to the user.
func (s *GitIntegrationService) resolveOAuthToken(ctx context.Context, integration *db.GitIntegration, force bool) (string, error) {
	if integration.AuthMethod != "oauth" {
		return string(integration.InstallationID), nil
	}

	needsRefresh := force
	if !needsRefresh {
		// Proactively refresh when within 5 minutes of expiry (or already expired).
		if integration.OAuthTokenExpiry != nil && time.Until(*integration.OAuthTokenExpiry) <= 5*time.Minute {
			needsRefresh = true
		}
	}

	if !needsRefresh {
		return string(integration.InstallationID), nil
	}

	if string(integration.OAuthRefreshToken) == "" {
		return "", errUnauthorized
	}

	// One renewal at a time: a refresh token works once, and a provider may
	// revoke the whole connection when a spent one is presented again. Whoever
	// waited here uses what the other got.
	lock, _ := tokenRenewals.LoadOrStore(integration.ID, new(sync.Mutex))
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()
	var now db.GitIntegration
	if err := s.db.WithContext(ctx).First(&now, "id = ?", integration.ID).Error; err != nil {
		return "", err
	}
	renewed := now.InstallationID != integration.InstallationID
	integration.InstallationID, integration.OAuthRefreshToken, integration.OAuthTokenExpiry = now.InstallationID, now.OAuthRefreshToken, now.OAuthTokenExpiry
	if renewed {
		return string(integration.InstallationID), nil
	}

	var tokenURL string
	switch integration.Provider {
	case "gitlab":
		tokenURL = gitLabBase(integration.BaseURL) + "/oauth/token"
	case "gitea":
		tokenURL = strings.TrimRight(integration.BaseURL, "/") + "/login/oauth/access_token"
	case "bitbucket":
		// Bitbucket wants the client credentials as HTTP Basic, so it renews
		// through its own call rather than the shared one.
	default:
		return string(integration.InstallationID), nil
	}

	var tok oauthTokenResult
	var err error
	if integration.Provider == "bitbucket" {
		tok, err = bitbucketRefreshToken(integration.OAuthClientID, string(integration.OAuthClientSecret), string(integration.OAuthRefreshToken))
	} else {
		tok, err = refreshOAuthToken(tokenURL, integration.OAuthClientID, string(integration.OAuthClientSecret), string(integration.OAuthRefreshToken))
	}
	if err != nil {
		return "", errUnauthorized
	}

	updates := map[string]any{
		"installation_id":      db.EncryptedString(tok.AccessToken),
		"o_auth_refresh_token": db.EncryptedString(tok.RefreshToken),
		"o_auth_token_expiry":  tok.Expiry,
	}
	if err := s.db.WithContext(ctx).Model(integration).Updates(updates).Error; err != nil {
		return "", fmt.Errorf("failed to persist refreshed token")
	}
	integration.InstallationID = db.EncryptedString(tok.AccessToken)
	integration.OAuthRefreshToken = db.EncryptedString(tok.RefreshToken)
	integration.OAuthTokenExpiry = tok.Expiry
	return tok.AccessToken, nil
}

// ListRepos returns all repositories accessible via a GitHub App installation,
// GitLab PAT, or Gitea PAT depending on the integration provider.
func (s *GitIntegrationService) ListRepos(ctx context.Context, integrationID uuid.UUID) ([]GitRepo, error) {
	var integration db.GitIntegration
	if err := s.db.WithContext(ctx).First(&integration, integrationID).Error; err != nil {
		return nil, huma.Error404NotFound("git integration not found")
	}

	switch integration.Provider {
	case "gitlab":
		token, err := s.resolveOAuthToken(ctx, &integration, false)
		if err == errUnauthorized {
			return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		repos, err := listGitLabRepos(integration.BaseURL, token, integration.Groups)
		if err == errUnauthorized {
			// Token was rejected despite looking valid - force refresh and retry once.
			token, err = s.resolveOAuthToken(ctx, &integration, true)
			if err == errUnauthorized {
				return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
			}
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			repos, err = listGitLabRepos(integration.BaseURL, token, integration.Groups)
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("failed to list GitLab repositories: " + err.Error())
		}
		return repos, nil
	case "gitea":
		token, err := s.resolveOAuthToken(ctx, &integration, false)
		if err == errUnauthorized {
			return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		repos, err := listGiteaRepos(integration.BaseURL, token, integration.Groups)
		if err == errUnauthorized {
			token, err = s.resolveOAuthToken(ctx, &integration, true)
			if err == errUnauthorized {
				return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
			}
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			repos, err = listGiteaRepos(integration.BaseURL, token, integration.Groups)
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("failed to list Gitea repositories: " + err.Error())
		}
		return repos, nil
	case "bitbucket":
		token, err := s.resolveOAuthToken(ctx, &integration, false)
		if err == errUnauthorized {
			return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
		}
		if err != nil {
			return nil, huma.Error500InternalServerError(err.Error())
		}
		// Groups carries the workspace here, the way it carries a group on
		// GitLab and an org on Gitea.
		repos, err := listBitbucketRepos(token, integration.Groups)
		if err == errUnauthorized {
			token, err = s.resolveOAuthToken(ctx, &integration, true)
			if err == errUnauthorized {
				return nil, huma.Error401Unauthorized("access token expired — please reconnect the integration")
			}
			if err != nil {
				return nil, huma.Error500InternalServerError(err.Error())
			}
			repos, err = listBitbucketRepos(token, integration.Groups)
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("failed to list Bitbucket repositories: " + err.Error())
		}
		return repos, nil
	}

	// GitHub App flow - credentials are on the integration row itself.
	if integration.GHAppID == "" || string(integration.InstallationID) == "" {
		return nil, huma.Error400BadRequest("GitHub App is not fully configured — complete setup and installation first")
	}
	token, err := getInstallationToken(integration.GHAppID, string(integration.GHPrivateKey), string(integration.InstallationID))
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to get GitHub installation token: " + err.Error())
	}

	repos, err := fetchAllRepos(token)
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to list GitHub repositories: " + err.Error())
	}
	return repos, nil
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

// buildState creates a URL-safe state token: base64url("{id}:{hmac8hex}")
func buildState(id, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(id))
	sum := mac.Sum(nil)
	payload := fmt.Sprintf("%s:%x", id, sum[:8])
	return base64.RawURLEncoding.EncodeToString([]byte(payload))
}

// validateState decodes and verifies the state token, returns the id segment.
func validateState(state, secret string) (string, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(state)
	if err != nil {
		return "", fmt.Errorf("malformed state")
	}
	parts := strings.SplitN(string(decoded), ":", 2)
	if len(parts) != 2 {
		return "", fmt.Errorf("malformed state format")
	}
	id := parts[0]
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(id))
	expected := fmt.Sprintf("%x", mac.Sum(nil)[:8])
	if !hmac.Equal([]byte(expected), []byte(parts[1])) {
		return "", fmt.Errorf("state signature mismatch")
	}
	return id, nil
}

// fetchGitHubOrgID returns the numeric GitHub ID for a given org login name.
func fetchGitHubOrgID(orgName string) (int64, error) {
	req, _ := http.NewRequest(http.MethodGet, "https://api.github.com/orgs/"+url.PathEscape(orgName), nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return 0, fmt.Errorf("org %q not found on GitHub", orgName)
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GitHub returned %d", resp.StatusCode)
	}
	var result struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, err
	}
	return result.ID, nil
}

// generateAppJWT creates a short-lived RS256 JWT signed with the GitHub App private key.
func generateAppJWT(appID, privateKeyPEM string) (string, error) {
	key, err := parseRSAPrivateKey(privateKeyPEM)
	if err != nil {
		return "", fmt.Errorf("parse private key: %w", err)
	}
	now := time.Now()
	claims := jwt.RegisteredClaims{
		Issuer:    appID,
		IssuedAt:  jwt.NewNumericDate(now.Add(-60 * time.Second)),
		ExpiresAt: jwt.NewNumericDate(now.Add(9 * time.Minute)),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	return token.SignedString(key)
}

// gitHubAPI is where GitHub's API answers; a test's own server in a test.
var gitHubAPI = "https://api.github.com"

// gitHubClient gives up on a GitHub that does not answer.
var gitHubClient = &http.Client{Timeout: 30 * time.Second}

// PullRequest is an open pull request, as previews need it.
type PullRequest struct {
	Number int
	Title  string
	URL    string
	Branch string
	Commit string
	// Fork is set when its commits are not on a branch of the repository
	// itself, so someone who may not write there could have made them.
	Fork      bool
	UpdatedAt time.Time
}

// openPullRequests lists every open pull request of repo, through the
// connection that reads it. It is all of them or an error: one missing from
// the list is taken for closed.
func (s *GitIntegrationService) openPullRequests(ctx context.Context, integration *db.GitIntegration, repo string) ([]PullRequest, error) {
	switch integration.Provider {
	case "gitlab":
		return s.openMergeRequests(ctx, integration, repo)
	case "gitea":
		return s.openGiteaPulls(ctx, integration, repo)
	}
	token, err := getInstallationToken(integration.GHAppID, string(integration.GHPrivateKey), string(integration.InstallationID))
	if err != nil {
		return nil, err
	}
	type repository struct {
		ID int64 `json:"id"`
	}
	var out []PullRequest
	for page := 1; ; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			fmt.Sprintf("%s/repos/%s/pulls?state=open&sort=created&direction=asc&per_page=100&page=%d", gitHubAPI, repo, page), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		resp, err := gitHubClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("list pull requests: %w", err)
		}
		var pulls []struct {
			Number    int       `json:"number"`
			Title     string    `json:"title"`
			HTMLURL   string    `json:"html_url"`
			UpdatedAt time.Time `json:"updated_at"`
			Head      struct {
				Ref  string      `json:"ref"`
				SHA  string      `json:"sha"`
				Repo *repository `json:"repo"` // null once a fork is deleted
			} `json:"head"`
			Base struct {
				Repo *repository `json:"repo"`
			} `json:"base"`
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("list pull requests: GitHub returned %d", resp.StatusCode)
		}
		err = json.NewDecoder(resp.Body).Decode(&pulls)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("list pull requests: %w", err)
		}
		for _, p := range pulls {
			out = append(out, PullRequest{
				Number: p.Number, Title: p.Title, URL: p.HTMLURL, Branch: p.Head.Ref, Commit: p.Head.SHA,
				Fork:      p.Head.Repo == nil || p.Base.Repo == nil || p.Head.Repo.ID != p.Base.Repo.ID,
				UpdatedAt: p.UpdatedAt,
			})
		}
		if len(pulls) < 100 {
			return out, nil
		}
	}
}

// getInstallationToken exchanges the App JWT for a short-lived installation access token.
func getInstallationToken(appID, privateKeyPEM, installationID string) (string, error) {
	appJWT, err := generateAppJWT(appID, privateKeyPEM)
	if err != nil {
		return "", err
	}
	reqURL := fmt.Sprintf("%s/app/installations/%s/access_tokens", gitHubAPI, installationID)
	req, _ := http.NewRequest(http.MethodPost, reqURL, nil)
	req.Header.Set("Authorization", "Bearer "+appJWT)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := gitHubClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("GitHub API request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("GitHub returned %d: %s", resp.StatusCode, string(body))
	}
	var result struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("decode response: %w", err)
	}
	return result.Token, nil
}

// fetchInstallationLogin calls the GitHub API to get the account login name for an installation.
func fetchInstallationLogin(installationID, appJWT string) (string, error) {
	reqURL := fmt.Sprintf("https://api.github.com/app/installations/%s", installationID)
	req, _ := http.NewRequest(http.MethodGet, reqURL, nil)
	req.Header.Set("Authorization", "Bearer "+appJWT)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var result struct {
		Account struct {
			Login string `json:"login"`
		} `json:"account"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", err
	}
	return result.Account.Login, nil
}

// fetchAllRepos paginates GET /installation/repositories and returns all repos.
func fetchAllRepos(token string) ([]GitRepo, error) {
	var all []GitRepo
	page := 1
	for {
		reqURL := fmt.Sprintf("https://api.github.com/installation/repositories?per_page=100&page=%d", page)
		req, _ := http.NewRequest(http.MethodGet, reqURL, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		var result struct {
			Repositories []struct {
				FullName      string `json:"full_name"`
				DefaultBranch string `json:"default_branch"`
				Private       bool   `json:"private"`
			} `json:"repositories"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			return nil, err
		}
		for _, r := range result.Repositories {
			all = append(all, GitRepo{
				FullName:      r.FullName,
				DefaultBranch: r.DefaultBranch,
				Private:       r.Private,
			})
		}
		if len(result.Repositories) < 100 {
			break
		}
		page++
	}
	return all, nil
}

// ─── Shared auth helpers ──────────────────────────────────────────────────────

// newWebhookSecret returns the secret a provider signs its push deliveries
// with. 32 bytes: it is a key, not an identifier, and it is stored encrypted.
// gitAppLabel names what an App is for after the brand: nothing for the
// source App, Runners for the runners App.
func gitAppLabel(purpose string) string {
	if purpose == db.GitPurposeRunners {
		return "Runners"
	}
	return ""
}

// appName is a GitHub App name: the brand, the day it was made and a random
// suffix, as Brand-2026-10-25-k3x9qa, or Brand Runners-2026-10-25-k3x9qa
// with a label. App names are unique across GitHub and at most 34
// characters, so a long brand is cut to fit.
func appName(brand, label string, now time.Time) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		// Without a suffix the name may be taken, and GitHub asks for another.
		b = nil
	}
	suffix := make([]byte, len(b))
	for i, v := range b {
		suffix[i] = alphabet[int(v)%len(alphabet)]
	}
	tail := "-" + now.UTC().Format("2006-01-02")
	if len(suffix) > 0 {
		tail += "-" + string(suffix)
	}
	brand = strings.TrimSpace(brand)
	if brand == "" {
		brand = "Meshploy"
	}
	if label != "" {
		// The label is kept whole and the brand cut before it.
		tail = " " + label + tail
	}
	if max := 34 - len(tail); len(brand) > max {
		// At the last whole word that fits, if there is one.
		cut := brand[:max]
		if i := strings.LastIndexAny(cut, " -"); i > 0 && max < len(brand) && brand[max] != ' ' && brand[max] != '-' {
			cut = cut[:i]
		}
		brand = strings.TrimRight(cut, " -")
	}
	return brand + tail
}

func newWebhookSecret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand does not fail in practice, and a predictable secret is
		// worse than no auto-deploy: leave it empty and the receiver refuses
		// every delivery until the integration is set up again.
		return ""
	}
	return hex.EncodeToString(b)
}

// validateGitToken sends a GET to userURL with "Authorization: {scheme} {token}"
// and returns an error if the response is not 200.
func validateGitToken(userURL, scheme, token string) error {
	req, _ := http.NewRequest(http.MethodGet, userURL, nil)
	req.Header.Set("Authorization", scheme+" "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("unauthorized — check the token and its scopes")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

type oauthTokenResult struct {
	AccessToken  string
	RefreshToken string
	Expiry       *time.Time // nil if provider doesn't send expires_in
}

// exchangeOAuthCode exchanges an OAuth2 authorization code for an access token.
// Works for both GitLab (/oauth/token) and Gitea (/login/oauth/access_token).
func exchangeOAuthCode(tokenURL, clientID, clientSecret, code, redirectURI string) (oauthTokenResult, error) {
	body := url.Values{
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"code":          {code},
		"grant_type":    {"authorization_code"},
		"redirect_uri":  {redirectURI},
	}
	return doTokenRequest(tokenURL, body)
}

// refreshOAuthToken uses a refresh token to obtain a new access token.
func refreshOAuthToken(tokenURL, clientID, clientSecret, refreshToken string) (oauthTokenResult, error) {
	body := url.Values{
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"refresh_token": {refreshToken},
		"grant_type":    {"refresh_token"},
	}
	return doTokenRequest(tokenURL, body)
}

func doTokenRequest(tokenURL string, body url.Values) (oauthTokenResult, error) {
	req, _ := http.NewRequest(http.MethodPost, tokenURL, strings.NewReader(body.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return oauthTokenResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		return oauthTokenResult{}, fmt.Errorf("token endpoint returned %d: %s", resp.StatusCode, string(raw))
	}
	var result struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"` // seconds; 0 = not provided
		Error        string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return oauthTokenResult{}, fmt.Errorf("decode token response: %w", err)
	}
	if result.Error != "" {
		return oauthTokenResult{}, fmt.Errorf("OAuth error: %s", result.Error)
	}
	if result.AccessToken == "" {
		return oauthTokenResult{}, fmt.Errorf("empty access token in response")
	}
	var expiry *time.Time
	if result.ExpiresIn > 0 {
		t := time.Now().Add(time.Duration(result.ExpiresIn) * time.Second)
		expiry = &t
	}
	return oauthTokenResult{
		AccessToken:  result.AccessToken,
		RefreshToken: result.RefreshToken,
		Expiry:       expiry,
	}, nil
}

// errUnauthorized is returned by provider helpers when the API responds with
// 401/403. The caller can detect this and attempt a token refresh + retry.
var errUnauthorized = fmt.Errorf("unauthorized")

// ─── GitLab/Gitea provider helpers ───────────────────────────────────────────

func gitLabBase(baseURL string) string {
	if baseURL == "" {
		return "https://gitlab.com"
	}
	return strings.TrimRight(baseURL, "/")
}

func listGitLabRepos(baseURL, token, group string) ([]GitRepo, error) {
	base := gitLabBase(baseURL)
	var all []GitRepo
	page := 1
	for {
		var apiURL string
		if group != "" {
			apiURL = fmt.Sprintf("%s/api/v4/groups/%s/projects?per_page=100&page=%d&include_subgroups=true",
				base, url.PathEscape(group), page)
		} else {
			apiURL = fmt.Sprintf("%s/api/v4/projects?membership=true&per_page=100&page=%d", base, page)
		}
		req, _ := http.NewRequest(http.MethodGet, apiURL, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, errUnauthorized
		}
		if resp.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(resp.Body)
			return nil, fmt.Errorf("GitLab API returned %d: %s", resp.StatusCode, string(raw))
		}
		var result []struct {
			PathWithNamespace string `json:"path_with_namespace"`
			DefaultBranch     string `json:"default_branch"`
			Visibility        string `json:"visibility"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			return nil, err
		}
		for _, r := range result {
			all = append(all, GitRepo{
				FullName:      r.PathWithNamespace,
				DefaultBranch: r.DefaultBranch,
				Private:       r.Visibility != "public",
			})
		}
		if len(result) < 100 {
			break
		}
		page++
	}
	return all, nil
}

func listGitLabBranches(baseURL, token, projectPath string) ([]string, error) {
	base := gitLabBase(baseURL)
	encoded := strings.ReplaceAll(projectPath, "/", "%2F")
	var all []string
	page := 1
	for {
		reqURL := fmt.Sprintf("%s/api/v4/projects/%s/repository/branches?per_page=100&page=%d", base, encoded, page)
		req, _ := http.NewRequest(http.MethodGet, reqURL, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, errUnauthorized
		}
		if resp.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(resp.Body)
			return nil, fmt.Errorf("GitLab API returned %d: %s", resp.StatusCode, string(raw))
		}
		var result []struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			return nil, err
		}
		for _, b := range result {
			all = append(all, b.Name)
		}
		if len(result) < 100 {
			break
		}
		page++
	}
	return all, nil
}

func listGiteaRepos(baseURL, token, org string) ([]GitRepo, error) {
	base := strings.TrimRight(baseURL, "/")
	var all []GitRepo
	page := 1
	for {
		var apiURL string
		if org != "" {
			apiURL = fmt.Sprintf("%s/api/v1/orgs/%s/repos?limit=50&page=%d", base, url.PathEscape(org), page)
		} else {
			apiURL = fmt.Sprintf("%s/api/v1/repos/search?limit=50&page=%d", base, page)
		}
		req, _ := http.NewRequest(http.MethodGet, apiURL, nil)
		req.Header.Set("Authorization", "token "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, errUnauthorized
		}
		if resp.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(resp.Body)
			return nil, fmt.Errorf("Gitea API returned %d: %s", resp.StatusCode, string(raw))
		}
		// An organization's repositories come as a list, and a search wraps
		// its own in data.
		var repos []GitRepo
		if org != "" {
			err = json.NewDecoder(resp.Body).Decode(&repos)
		} else {
			err = json.NewDecoder(resp.Body).Decode(&struct{ Data *[]GitRepo }{&repos})
		}
		if err != nil {
			return nil, err
		}
		// A server may cap a page below what was asked for, so a short page
		// is not the last.
		if len(repos) == 0 {
			break
		}
		all = append(all, repos...)
		page++
	}
	return all, nil
}

func listGiteaBranches(baseURL, pat, repo string) ([]string, error) {
	base := strings.TrimRight(baseURL, "/")
	var all []string
	page := 1
	for {
		reqURL := fmt.Sprintf("%s/api/v1/repos/%s/branches?limit=50&page=%d", base, repo, page)
		req, _ := http.NewRequest(http.MethodGet, reqURL, nil)
		req.Header.Set("Authorization", "token "+pat)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, errUnauthorized
		}
		if resp.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(resp.Body)
			return nil, fmt.Errorf("Gitea API returned %d: %s", resp.StatusCode, string(raw))
		}
		var result []struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			return nil, err
		}
		for _, b := range result {
			all = append(all, b.Name)
		}
		// As above: only an empty page is past the last.
		if len(result) == 0 {
			break
		}
		page++
	}
	return all, nil
}

// parseRSAPrivateKey parses a PKCS1 or PKCS8 PEM-encoded RSA private key.
func parseRSAPrivateKey(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("failed to decode PEM block")
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		return x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("PKCS8 key is not RSA")
		}
		return rsaKey, nil
	default:
		return nil, fmt.Errorf("unsupported PEM block type: %s", block.Type)
	}
}
