package handler

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/service"
)

type Handler struct {
	cfg *config.Config
	svc *service.Services
}

func New(cfg *config.Config, svc *service.Services) *Handler {
	return &Handler{cfg: cfg, svc: svc}
}

// Register wires all Huma (OpenAPI) routes onto the router.
func (h *Handler) Register(api huma.API) {
	api.UseMiddleware(h.scopePath(api))
	h.registerHealthRoute(api)
	h.registerAuthRoutes(api)
	h.registerReauthRoutes(api)
	h.registerGridRoutes(api)
	h.registerOrgRoutes(api)
	h.registerProjectRoutes(api)
	h.registerEnvironmentRoutes(api)
	h.registerImageRetention(api)
	h.registerPlacement(api)
	h.registerPromotionRoutes(api)
	h.registerPreviewRoutes(api)
	h.registerFeatureRoutes(api)
	h.registerNodeRoutes(api)
	h.registerDiscoveryRoutes(api)
	h.registerWorkloadRoutes(api)
	h.registerDomainRoutes(api)
	h.registerOnDemandTLSRoutes(api)
	h.registerEdgeFallbackRoutes(api)
	h.registerRouteRoutes(api)
	h.registerShareRoutes(api)
	h.registerTCPRouteRoutes(api)
	h.registerDeploymentRoutes(api)
	h.registerGitIntegrationRoutes(api)
	h.registerRegistryRoutes(api)
	h.registerStorageRoutes(api)
	h.registerDNSProviderRoutes(api)
	h.registerBackupRoutes(api)
	h.registerNotificationRoutes(api)
	h.registerEmailConfigRoutes(api)
	h.registerVariableGroupRoutes(api)
	h.registerConfigFileRoutes(api)
	h.registerModelRoutes(api)
	h.registerModelTokenRoutes(api)
	h.registerJobRoutes(api)
	h.registerStackRoutes(api)
	h.registerTemplateRoutes(api)
	h.registerVolumeRoutes(api)
	h.registerSystemRoutes(api)
	h.registerPermissionRoutes(api)
	h.registerAgentRoutes(api)
	h.registerCLILoginRoutes(api)
	h.registerSignInLinkRoutes(api)
	h.registerConsoleSessionRoutes(api)
	h.registerMeshAccessRoutes(api)
	h.registerMeshReachRoutes(api)
	h.registerAccessRuleRoutes(api)
	h.registerOAuthRoutes(api)
	h.registerEntitlementRoutes(api)
	h.registerFleetRoutes(api)
	h.registerMyAccountRoutes(api)
	h.registerBrandRoutes(api)
	h.registerTerminalRoutes(api)
	h.registerMetricsHistoryRoutes(api)
	h.registerRunnerRoutes(api)

	// Extension routes last, so an extension can rely on the CE surface
	// already being mounted. Empty in CE builds.
	for _, fn := range routeHooks {
		fn(api, h)
	}
}

// RegisterRaw wires routes that need raw http.HandlerFunc access:
// OAuth redirects, SSE log streams, and WebSocket connections.
func (h *Handler) RegisterRaw(r chi.Router) {
	r = r.With(h.scopeRaw)
	// The installer is public (see publicRules); the uninstaller is not, and
	// enforces that in the handler as well as in the middleware.
	r.Get("/install.sh", h.ServeInstallScript)
	r.Get("/uninstall.sh", h.ServeUninstallScript)
	// Mesh-only joins for machines install.sh cannot run on, public like it.
	r.Get("/join/{script}", h.ServeJoinScript)

	// The edge's proxy, when it has no database: authed by the edge node's
	// secret (edge.go).
	r.Get("/api/v1/edge/snapshot", h.EdgeSnapshot)
	r.Post("/api/v1/edge/tcp-status", h.EdgeTCPStatus)

	// Template icons - public image bytes, served for <img src>.
	r.Get("/api/v1/templates/{templateId}/icon", h.ServeTemplateIcon)

	// Remote MCP (Streamable HTTP) - authed by an agent token, permission-scoped.
	h.registerOAuthRaw(r)
	r.Handle("/mcp", http.HandlerFunc(h.MCPHandler))
	r.Handle("/mcp/*", http.HandlerFunc(h.MCPHandler))

	// Git OAuth / App callbacks
	r.Get("/api/v1/github/app-callback", h.GitHubAppCallback)
	r.Get("/api/v1/github/callback", h.GitHubCallback)
	r.Get("/api/v1/gitlab/callback", h.GitLabOAuthCallback)
	r.Get("/api/v1/gitea/callback", h.GiteaOAuthCallback)
	r.Get("/api/v1/bitbucket/callback", h.BitbucketOAuthCallback)

	// SSE log streams
	r.Get("/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/deployments/{deploymentId}/logs/stream",
		h.StreamDeploymentLogs)
	r.Get("/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/logs/stream",
		h.StreamServiceLogs)
	r.Get("/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/logs",
		h.GetServiceLogs)

	// A folder uploaded as a service's source, streamed rather than buffered.
	r.Post("/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/source",
		h.UploadServiceSource)

	// WebSocket: node terminal
	r.Get("/api/v1/orgs/{orgId}/nodes/{nodeId}/terminal", h.NodeTerminal)

	// WebSocket: service pod terminal
	r.Get("/api/v1/orgs/{orgId}/projects/{projectId}/services/{serviceId}/pods/{podName}/terminal",
		h.ServiceTerminal)

	// Inbound webhooks - no auth, validated by HMAC / deploy token
	r.Post("/api/v1/webhooks/github/{integrationId}", h.GitHubWebhook)
	r.Post("/api/v1/webhooks/git/{provider}/{integrationId}", h.GitWebhook)
	r.Post("/api/v1/webhooks/deploy/{serviceId}", h.DeployWebhook)
}
