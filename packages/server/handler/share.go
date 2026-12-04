package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	svc "github.com/meshploy/packages/server/service"
)

// Shares: a member's port of a machine of their own, reachable at an address
// for named people on the mesh or, where allowed, on the internet. The rules
// live in service.ShareService.

type ShareBody struct {
	Node         string   `json:"node" doc:"The machine, by ID or name: one of the caller's own"`
	Port         int      `json:"port" minimum:"1" maximum:"65535"`
	With         []string `json:"with,omitempty" doc:"Emails of members it is shared with (private shares)"`
	Public       bool     `json:"public,omitempty" doc:"Serve it on the internet rather than on the mesh"`
	Name         string   `json:"name,omitempty" doc:"A public share's address starts with this; the port when empty"`
	For          string   `json:"for,omitempty" doc:"How long it lasts, as 30m, 8h or 7d; 24h when empty"`
	UntilStopped bool     `json:"until_stopped,omitempty" doc:"Keep it until stopped, with no end"`
}

type CreateShareInput struct {
	OrgID string `path:"orgId"`
	Body  ShareBody
}

type ListSharesInput struct {
	OrgID string `path:"orgId"`
	All   bool   `query:"all" doc:"Every share in the organisation (owners and admins)"`
	// WithMe lists the shares other people made with the caller instead.
	WithMe bool `query:"with_me" doc:"The shares other people made with the caller"`
}

type ShareIDInput struct {
	OrgID   string `path:"orgId"`
	ShareID string `path:"shareId"`
}

type ExtendShareInput struct {
	OrgID   string `path:"orgId"`
	ShareID string `path:"shareId"`
	Body    struct {
		For          string `json:"for,omitempty" doc:"How long from now, as 30m, 8h or 7d; 24h when empty"`
		UntilStopped bool   `json:"until_stopped,omitempty"`
	}
}

type ShareOutput struct{ Body *svc.PortShare }
type ListSharesOutput struct{ Body []svc.PortShare }

func (h *Handler) registerShareRoutes(api huma.API) {
	sec := []map[string][]string{{"bearer": {}}}
	huma.Register(api, huma.Operation{
		OperationID: "list-port-shares", Method: http.MethodGet, Path: "/api/v1/orgs/{orgId}/port-shares",
		Summary: "The caller's shares, every share for an owner or admin asking for all, or the shares made with the caller", Tags: []string{"Port shares"}, Security: sec,
	}, h.ListShares)
	huma.Register(api, huma.Operation{
		OperationID: "create-port-share", Method: http.MethodPost, Path: "/api/v1/orgs/{orgId}/port-shares", DefaultStatus: 201,
		Summary: "Share a port of a machine of your own", Tags: []string{"Port shares"}, Security: sec,
	}, h.CreateShare)
	huma.Register(api, huma.Operation{
		OperationID: "get-port-share", Method: http.MethodGet, Path: "/api/v1/orgs/{orgId}/port-shares/{shareId}",
		Summary: "One share", Tags: []string{"Port shares"}, Security: sec,
	}, h.GetShare)
	huma.Register(api, huma.Operation{
		OperationID: "extend-port-share", Method: http.MethodPost, Path: "/api/v1/orgs/{orgId}/port-shares/{shareId}/extend",
		Summary: "Give a share a new end, from now, or none", Tags: []string{"Port shares"}, Security: sec,
	}, h.ExtendShare)
	huma.Register(api, huma.Operation{
		OperationID: "stop-port-share", Method: http.MethodDelete, Path: "/api/v1/orgs/{orgId}/port-shares/{shareId}", DefaultStatus: 204,
		Summary: "Stop a share", Tags: []string{"Port shares"}, Security: sec,
	}, h.StopShare)
}

// parseShareFor reads a lifetime: Go's durations, and days as "7d".
func parseShareFor(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	if n := len(s); n > 1 && s[n-1] == 'd' {
		d, err := time.ParseDuration(s[:n-1] + "h")
		if err != nil {
			return 0, huma.Error422UnprocessableEntity("a lifetime is like 30m, 8h or 7d")
		}
		return d * 24, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, huma.Error422UnprocessableEntity("a lifetime is like 30m, 8h or 7d")
	}
	return d, nil
}

func (h *Handler) ListShares(ctx context.Context, in *ListSharesInput) (*ListSharesOutput, error) {
	caller, orgID, _, err := h.checkOrgMemberAccess(ctx, in.OrgID, "")
	if err != nil {
		return nil, err
	}
	if in.WithMe {
		out, err := h.svc.Shares.ListWithMe(ctx, orgID, caller)
		if err != nil {
			return nil, err
		}
		return &ListSharesOutput{Body: out}, nil
	}
	out, err := h.svc.Shares.List(ctx, orgID, caller, in.All)
	if err != nil {
		return nil, err
	}
	return &ListSharesOutput{Body: out}, nil
}

func (h *Handler) CreateShare(ctx context.Context, in *CreateShareInput) (*ShareOutput, error) {
	caller, orgID, _, err := h.checkOrgMemberAccess(ctx, in.OrgID, "")
	if err != nil {
		return nil, err
	}
	d, err := parseShareFor(in.Body.For)
	if err != nil {
		return nil, err
	}
	sh, err := h.svc.Shares.Create(ctx, orgID, caller, svc.ShareInput{Node: in.Body.Node, Port: in.Body.Port,
		With: in.Body.With, Public: in.Body.Public, Name: in.Body.Name, For: d, UntilStopped: in.Body.UntilStopped})
	if err != nil {
		return nil, err
	}
	return &ShareOutput{Body: sh}, nil
}

func (h *Handler) GetShare(ctx context.Context, in *ShareIDInput) (*ShareOutput, error) {
	caller, orgID, id, err := h.shareRef(ctx, in.OrgID, in.ShareID)
	if err != nil {
		return nil, err
	}
	sh, err := h.svc.Shares.Get(ctx, orgID, caller, id, true)
	if err != nil {
		return nil, err
	}
	return &ShareOutput{Body: sh}, nil
}

func (h *Handler) ExtendShare(ctx context.Context, in *ExtendShareInput) (*ShareOutput, error) {
	caller, orgID, id, err := h.shareRef(ctx, in.OrgID, in.ShareID)
	if err != nil {
		return nil, err
	}
	d, err := parseShareFor(in.Body.For)
	if err != nil {
		return nil, err
	}
	sh, err := h.svc.Shares.Extend(ctx, orgID, caller, id, d, in.Body.UntilStopped)
	if err != nil {
		return nil, err
	}
	return &ShareOutput{Body: sh}, nil
}

func (h *Handler) StopShare(ctx context.Context, in *ShareIDInput) (*struct{}, error) {
	caller, orgID, id, err := h.shareRef(ctx, in.OrgID, in.ShareID)
	if err != nil {
		return nil, err
	}
	return nil, h.svc.Shares.Stop(ctx, orgID, caller, id)
}

func (h *Handler) shareRef(ctx context.Context, orgStr, shareStr string) (caller, orgID, id uuid.UUID, err error) {
	caller, orgID, _, err = h.checkOrgMemberAccess(ctx, orgStr, "")
	if err != nil {
		return
	}
	if id, err = uuid.Parse(shareStr); err != nil {
		err = huma.Error400BadRequest("invalid share id")
	}
	return
}
