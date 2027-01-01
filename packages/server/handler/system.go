package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/hostagent"
	"github.com/meshploy/packages/server/service"
)

type VersionInfoOutput struct {
	Body *service.VersionInfo
}

func (h *Handler) registerSystemRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-version",
		Method:      "GET",
		Path:        "/api/v1/system/version",
		Summary:     "Get current and latest platform version",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetVersion)

	huma.Register(api, huma.Operation{
		OperationID: "get-host-agent",
		Method:      "GET",
		Path:        "/api/v1/system/host-agent",
		Summary:     "Whether the gateway's host agent is reporting",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetHostAgent)

	huma.Register(api, huma.Operation{
		OperationID: "get-dokploy-migration",
		Method:      "GET",
		Path:        "/api/v1/system/migrate/dokploy",
		Summary:     "The latest Dokploy detection and plan from the host agent, and their requests",
		Description: "Instance owner only: the plan names every app, domain and path on the server.",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetDokployMigration)

	huma.Register(api, huma.Operation{
		OperationID:   "request-dokploy-migration",
		Method:        "POST",
		Path:          "/api/v1/system/migrate/dokploy/{kind}",
		Summary:       "Ask the host agent to run a stage of the Dokploy migration",
		Description:   "detect and plan are read-only on the host. credential mints the migration's agent token and leaves it for the agent to take, which it does once. prepare is stage 1: it builds the Meshploy side with everything stopped and every route paused, and still touches nothing of Dokploy's. move takes one group (body: group) - the first kind that stops anything. cutover hands over ports 80 and 443. rollback undoes one group, or everything when no group is given. finish removes what is left of the old platform, which cannot be undone; volumes: true takes its volumes with it. Queues the request; follow it with GET /system/migrate/dokploy.",
		Tags:          []string{"System"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 202,
	}, h.RequestDokployMigration)

	huma.Register(api, huma.Operation{
		OperationID: "check-for-updates",
		Method:      "POST",
		Path:        "/api/v1/system/check-updates",
		Summary:     "Ask GitHub for the newest release or build now, past the caches",
		Description: "Forced checks are limited to one every 30 seconds; a sooner one returns the last answer.",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.CheckForUpdates)

	huma.Register(api, huma.Operation{
		OperationID: "get-edge",
		Method:      "GET",
		Path:        "/api/v1/system/edge",
		Summary:     "The gateway's edge name, which a custom hostname points at with a CNAME",
		Description: "Name is edge.<primary domain>. Resolves says whether it resolves to the gateway's public address now; until it does, point a hostname at public_ip instead.",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetEdge)

	huma.Register(api, huma.Operation{
		OperationID: "get-exposure",
		Method:      "GET",
		Path:        "/api/v1/system/exposure",
		Summary:     "Report whether this gateway runs without a host firewall",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetExposure)

	huma.Register(api, huma.Operation{
		OperationID: "list-dismissed-notices",
		Method:      "GET",
		Path:        "/api/v1/system/notices",
		Summary:     "List the console advisories the current user has dismissed",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListDismissedNotices)

	huma.Register(api, huma.Operation{
		OperationID: "dismiss-notice",
		Method:      "POST",
		Path:        "/api/v1/system/notices/{key}/dismiss",
		Summary:     "Dismiss a console advisory for the current user",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.DismissNotice)

	huma.Register(api, huma.Operation{
		OperationID: "get-upgrade",
		Method:      "GET",
		Path:        "/api/v1/system/upgrade",
		Summary:     "Report whether this server can be upgraded from the console, and the last upgrade",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetUpgrade)

	huma.Register(api, huma.Operation{
		OperationID:   "request-upgrade",
		Method:        "POST",
		Path:          "/api/v1/system/upgrade",
		Summary:       "Queue an upgrade of this server to the latest build on its channel, or a switch to the other channel",
		Tags:          []string{"System"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusAccepted,
	}, h.RequestUpgrade)

	huma.Register(api, huma.Operation{
		OperationID: "get-edge-upgrade",
		Method:      "GET",
		Path:        "/api/v1/system/edge-upgrade",
		Summary:     "Report the upgrade of the edge this server reaches its cluster through",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetEdgeUpgrade)

	huma.Register(api, huma.Operation{
		OperationID:   "request-edge-upgrade",
		Method:        "POST",
		Path:          "/api/v1/system/edge-upgrade",
		Summary:       "Ask the edge this server reaches its cluster through to upgrade itself and its cluster agent",
		Tags:          []string{"System"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusAccepted,
	}, h.RequestEdgeUpgrade)

	huma.Register(api, huma.Operation{
		OperationID: "get-k3s",
		Method:      "GET",
		Path:        "/api/v1/system/k3s",
		Summary:     "Report the cluster's k3s release, the next validated one, and the last upgrade",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetK3s)

	huma.Register(api, huma.Operation{
		OperationID:   "request-k3s-upgrade",
		Method:        "POST",
		Path:          "/api/v1/system/k3s/upgrade",
		Summary:       "Queue an upgrade of the cluster to the next validated k3s release",
		Tags:          []string{"System"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusAccepted,
	}, h.RequestK3sUpgrade)

	huma.Register(api, huma.Operation{
		OperationID:   "set-k3s-settings",
		Method:        "PUT",
		Path:          "/api/v1/system/k3s/settings",
		Summary:       "Choose whether the server takes validated k3s patches by itself, and at what hour",
		Tags:          []string{"System"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: http.StatusAccepted,
	}, h.SetK3sSettings)

	huma.Register(api, huma.Operation{
		OperationID: "get-channels",
		Method:      "GET",
		Path:        "/api/v1/system/channels",
		Summary:     "Describe the stable and edge channels, where this server is, and whether it may switch",
		Tags:        []string{"System"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetChannels)
}

type ExposureOutput struct {
	Body *service.Exposure
}

// GetExposure is deliberately readable by any authenticated member rather than
// admins only: it reports nothing an operator could act on maliciously - the
// ports are Meshploy's own published defaults, documented in the compose file --
// and hiding it from the person who happens to be signed in is how it goes
// unnoticed.
type EdgeOutput struct {
	Body service.Edge
}

func (h *Handler) GetEdge(ctx context.Context, _ *struct{}) (*EdgeOutput, error) {
	if _, err := requireUser(ctx); err != nil {
		return nil, err
	}
	return &EdgeOutput{Body: h.svc.Domains.Edge(ctx)}, nil
}

func (h *Handler) GetExposure(ctx context.Context, _ *struct{}) (*ExposureOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.svc.System.GetExposure(ctx, userID)
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to read exposure state", err)
	}
	return &ExposureOutput{Body: &out}, nil
}

type DismissedNoticesOutput struct {
	Body struct {
		Dismissed []string `json:"dismissed"`
	}
}

// ListDismissedNotices is per user, like dismissing one: an advisory somebody
// else waved away is still news to the person reading the console now.
func (h *Handler) ListDismissedNotices(ctx context.Context, _ *struct{}) (*DismissedNoticesOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := h.svc.System.DismissedNotices(ctx, userID)
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to read dismissed notices", err)
	}
	out := &DismissedNoticesOutput{}
	out.Body.Dismissed = keys
	return out, nil
}

type DismissNoticeInput struct {
	Key string `path:"key" doc:"Notice key, e.g. host-exposure"`
}

func (h *Handler) DismissNotice(ctx context.Context, input *DismissNoticeInput) (*struct{}, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.svc.System.DismissNotice(ctx, userID, input.Key); err != nil {
		return nil, huma.Error400BadRequest("could not dismiss notice", err)
	}
	return nil, nil
}

func (h *Handler) GetVersion(ctx context.Context, _ *struct{}) (*VersionInfoOutput, error) {
	if _, err := requireUser(ctx); err != nil {
		return nil, err
	}
	info := h.svc.System.GetVersionInfo(ctx)
	return &VersionInfoOutput{Body: &info}, nil
}

func (h *Handler) GetDokployMigration(ctx context.Context, _ *struct{}) (*struct{ Body service.MigrationState }, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	st, err := h.svc.System.GetMigrationState(ctx, userID)
	if errors.Is(err, service.ErrMigrationNotOwner) {
		return nil, huma.Error403Forbidden(err.Error())
	}
	if err != nil {
		return nil, err
	}
	return &struct{ Body service.MigrationState }{Body: st}, nil
}

func (h *Handler) RequestDokployMigration(ctx context.Context, in *struct {
	Kind string `path:"kind" enum:"detect,plan,credential,prepare,move,cutover,rollback,finish"`
	Body struct {
		// Group names what a move or a rollback applies to. A rollback with no
		// group undoes the whole migration.
		Group string `json:"group,omitempty" maxLength:"200"`
		// Volumes lets finish remove the old platform's volumes as well. Left
		// out, the data stays on the disk.
		Volumes bool `json:"volumes,omitempty"`
		// EdgeFirst takes the ports before every group has moved: the old
		// edge moves to a side port and keeps serving what has not moved.
		EdgeFirst bool `json:"edge_first,omitempty"`
	}
}) (*struct{ Body service.HostRequestState }, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	// Both can hand the host the key of an admin agent.
	if in.Kind == "credential" || in.Kind == "prepare" {
		if err := h.requireServerOwner(ctx, "migrate it"); err != nil {
			return nil, err
		}
		if err := h.allow(ctx, changeServer, uuid.Nil); err != nil {
			return nil, err
		}
	}
	args := map[string]string{}
	if in.Body.Group != "" {
		args["group"] = in.Body.Group
	}
	if in.Body.Volumes {
		args["volumes"] = "true"
	}
	if in.Body.EdgeFirst && in.Kind == "cutover" {
		args["edge_first"] = "true"
	}
	if len(args) == 0 {
		args = nil
	}
	st, err := h.svc.System.RequestMigration(ctx, userID, in.Kind, args)
	switch {
	case errors.Is(err, service.ErrMigrationNotOwner):
		return nil, huma.Error403Forbidden(err.Error())
	case errors.Is(err, service.ErrHostAgentNotReporting):
		return nil, huma.Error409Conflict(err.Error())
	case errors.Is(err, service.ErrUnknownHostRequest):
		return nil, huma.Error404NotFound(err.Error())
	case err != nil:
		return nil, err
	}
	return &struct{ Body service.HostRequestState }{Body: st}, nil
}

func (h *Handler) GetHostAgent(ctx context.Context, _ *struct{}) (*struct{ Body service.HostAgentStatus }, error) {
	if _, err := requireUser(ctx); err != nil {
		return nil, err
	}
	return &struct{ Body service.HostAgentStatus }{Body: h.svc.System.HostAgentStatus()}, nil
}

func (h *Handler) CheckForUpdates(ctx context.Context, _ *struct{}) (*VersionInfoOutput, error) {
	if _, err := requireUser(ctx); err != nil {
		return nil, err
	}
	info := h.svc.System.CheckForUpdates(ctx)
	return &VersionInfoOutput{Body: &info}, nil
}

type UpgradeStatusOutput struct {
	Body *service.UpgradeStatus
}

// GetUpgrade is readable by any member, so everyone signed in can see that an
// upgrade is under way; the service gives the log only to the instance owner.
func (h *Handler) GetUpgrade(ctx context.Context, _ *struct{}) (*UpgradeStatusOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	st, err := h.svc.System.GetUpgradeStatus(ctx, userID)
	if err != nil {
		return nil, huma.Error500InternalServerError("failed to read the upgrade status", err)
	}
	return &UpgradeStatusOutput{Body: &st}, nil
}

type RequestUpgradeInput struct {
	// Optional: a bare POST upgrades on the server's own channel.
	Body *struct {
		Channel string `json:"channel,omitempty" enum:"stable,edge" doc:"Switch to this channel. Omit to stay on the server's own."`
		Edition string `json:"edition,omitempty" enum:"enterprise" doc:"Switch to the Enterprise images the active licence grants. Omit to keep the images the server runs."`
	}
}

// RequestUpgrade upgrades on the server's own channel, or switches channel or
// edition. What reaches the host is the channel, which the runner checks again,
// and for a switch to Enterprise the image the verified licence names, never
// one the client sent.
func (h *Handler) RequestUpgrade(ctx context.Context, input *RequestUpgradeInput) (*UpgradeStatusOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	var opts service.UpgradeOptions
	if input.Body != nil {
		opts.Channel, opts.Edition = input.Body.Channel, input.Body.Edition
	}
	st, err := h.svc.System.RequestUpgrade(ctx, userID, opts)
	switch {
	case errors.Is(err, service.ErrNotInstanceOwner):
		return nil, huma.Error403Forbidden(err.Error())
	case errors.Is(err, service.ErrUnknownChannel), errors.Is(err, service.ErrUnknownEdition):
		return nil, huma.Error400BadRequest(err.Error())
	case errors.Is(err, service.ErrUpgradeNotEnabled),
		errors.Is(err, service.ErrUpgradeRunning),
		errors.Is(err, service.ErrUpgradeDevBuild),
		errors.Is(err, service.ErrChannelSwitchRefused),
		errors.Is(err, service.ErrEditionSwitchRefused):
		return nil, huma.Error409Conflict(err.Error())
	case err != nil:
		return nil, huma.Error500InternalServerError("failed to queue the upgrade", err)
	}
	return &UpgradeStatusOutput{Body: &st}, nil
}

type ChannelsOutput struct {
	Body *service.Channels
}

// GetChannels is readable by any member, like the version; switching is the
// instance owner's, and RequestUpgrade checks that.
func (h *Handler) GetChannels(ctx context.Context, _ *struct{}) (*ChannelsOutput, error) {
	if _, err := requireUser(ctx); err != nil {
		return nil, err
	}
	out := h.svc.System.GetChannels(ctx)
	return &ChannelsOutput{Body: &out}, nil
}

type EdgeUpgradeInput struct {
	Request string `query:"request" doc:"A request id RequestEdgeUpgrade returned, to read how it went"`
}

type EdgeUpgradeOutput struct {
	Body *service.EdgeUpgrade
}

type RequestEdgeUpgradeInput struct {
	Body *struct {
		Channel string `json:"channel,omitempty" enum:"stable,edge" doc:"Upgrade to this channel's latest build. Omit for the edge's own."`
	}
}

type RequestEdgeUpgradeOutput struct {
	Body struct {
		Request string `json:"request" doc:"Follow it with GET /api/v1/system/edge-upgrade?request=<id>"`
	}
}

// GetEdgeUpgrade reports the upgrade of the edge an agent-reached cluster
// runs on, which its own updater does and its host agent reports.
func (h *Handler) GetEdgeUpgrade(ctx context.Context, input *EdgeUpgradeInput) (*EdgeUpgradeOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	st, err := h.svc.System.GetEdgeUpgrade(ctx, userID, input.Request)
	if err != nil {
		return nil, edgeUpgradeError(err)
	}
	return &EdgeUpgradeOutput{Body: &st}, nil
}

// RequestEdgeUpgrade asks the edge to upgrade itself and its cluster agent.
func (h *Handler) RequestEdgeUpgrade(ctx context.Context, input *RequestEdgeUpgradeInput) (*RequestEdgeUpgradeOutput, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	channel := ""
	if input.Body != nil {
		channel = input.Body.Channel
	}
	id, err := h.svc.System.RequestEdgeUpgrade(ctx, userID, channel)
	if err != nil {
		return nil, edgeUpgradeError(err)
	}
	out := &RequestEdgeUpgradeOutput{}
	out.Body.Request = id
	return out, nil
}

func edgeUpgradeError(err error) error {
	switch {
	case errors.Is(err, service.ErrNotInstanceOwner):
		return huma.Error403Forbidden(err.Error())
	case errors.Is(err, service.ErrUnknownChannel):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, service.ErrNoEdge), errors.Is(err, service.ErrUpgradeRunning):
		return huma.Error409Conflict(err.Error())
	}
	return huma.Error502BadGateway("the edge could not be reached", err)
}

type GetK3sInput struct {
	Request string `query:"request" format:"uuid" doc:"A request id an upgrade or a settings change returned, to read how it went"`
}

type K3sRequestOutput struct {
	Body struct {
		Request string `json:"request" doc:"Follow it with GET /api/v1/system/k3s?request=<id>"`
	}
}

type RequestK3sUpgradeInput struct {
	Body struct {
		Release string `json:"release" minLength:"1" maxLength:"64" doc:"The release GET /api/v1/system/k3s gives as next: refused when the server would move to another"`
	}
}

type SetK3sSettingsInput struct {
	Body struct {
		Auto bool `json:"auto" doc:"Take validated patches of the same Kubernetes minor at night"`
		Hour int  `json:"hour" minimum:"0" maximum:"23" doc:"The hour it starts at, on the server's clock"`
	}
}

func (h *Handler) GetK3s(ctx context.Context, input *GetK3sInput) (*struct{ Body service.K3sStatus }, error) {
	userID, err := requireUser(ctx)
	if err != nil {
		return nil, err
	}
	st, err := h.svc.System.GetK3s(ctx, userID, input.Request)
	if err != nil {
		return nil, k3sError(err)
	}
	return &struct{ Body service.K3sStatus }{Body: st}, nil
}

// allowK3sChange is the person who owns the server, having confirmed it's them.
func (h *Handler) allowK3sChange(ctx context.Context, what string) (uuid.UUID, error) {
	if err := h.requireServerOwner(ctx, what); err != nil {
		return uuid.Nil, err
	}
	if err := h.allow(ctx, changeServer, uuid.Nil); err != nil {
		return uuid.Nil, err
	}
	return requireUser(ctx)
}

func (h *Handler) RequestK3sUpgrade(ctx context.Context, input *RequestK3sUpgradeInput) (*K3sRequestOutput, error) {
	userID, err := h.allowK3sChange(ctx, "upgrade its k3s")
	if err != nil {
		return nil, err
	}
	return k3sRequest(h.svc.System.RequestK3sUpgrade(ctx, userID, input.Body.Release))
}

func (h *Handler) SetK3sSettings(ctx context.Context, input *SetK3sSettingsInput) (*K3sRequestOutput, error) {
	userID, err := h.allowK3sChange(ctx, "choose when its k3s takes patches")
	if err != nil {
		return nil, err
	}
	return k3sRequest(h.svc.System.SetK3sSettings(ctx, userID, hostagent.K3sSettings{Auto: input.Body.Auto, Hour: input.Body.Hour}))
}

func k3sRequest(id string, err error) (*K3sRequestOutput, error) {
	if err != nil {
		return nil, k3sError(err)
	}
	out := &K3sRequestOutput{}
	out.Body.Request = id
	return out, nil
}

func k3sError(err error) error {
	switch {
	case errors.Is(err, service.ErrNotInstanceOwner):
		return huma.Error403Forbidden(err.Error())
	case errors.Is(err, service.ErrK3sUpgradeRunning), errors.Is(err, service.ErrHostAgentNotReporting):
		return huma.Error409Conflict(err.Error())
	}
	return huma.Error500InternalServerError("could not read or change this server's k3s", err)
}
