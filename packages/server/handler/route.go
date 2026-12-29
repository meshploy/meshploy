package handler

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	svc "github.com/meshploy/packages/server/service"
)

// ── Path params ───────────────────────────────────────────────────────────────

type RoutePathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	RouteID   string `path:"routeId"`
}

type RouteTargetPathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	RouteID   string `path:"routeId"`
	TargetID  string `path:"targetId"`
}

type ListRoutesInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
}

type ListOrgRoutesInput struct {
	OrgID string `path:"orgId"`
}

// ── Output types ──────────────────────────────────────────────────────────────

type ListRoutesOutput struct{ Body []db.Route }
type GetRouteOutput struct{ Body *db.Route }
type GetRouteTargetOutput struct{ Body *db.RouteTarget }

// ── Create route ──────────────────────────────────────────────────────────────

type CreateRouteInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      struct {
		DomainID  *string `json:"domain_id,omitempty"`
		Zone      string  `json:"zone"`
		Subdomain string  `json:"subdomain,omitempty"`
		Hostname  *string `json:"hostname,omitempty"`
		Published *bool   `json:"published,omitempty" doc:"False creates the route paused: kept, not served. Defaults to true"`
		Targets   []struct {
			Path            string  `json:"path"`
			StripPath       bool    `json:"strip_path"`
			ServiceID       *string `json:"service_id,omitempty"`
			ServicePortID   *string `json:"service_port_id,omitempty"` // which port to route to; nil = primary
			NodeID          *string `json:"node_id,omitempty"`
			TargetIP        *string `json:"target_ip,omitempty"`
			TargetTLS       *bool   `json:"target_tls,omitempty" doc:"The target speaks HTTPS, so the hop to it does too. Address targets only"`
			Port            *int    `json:"port,omitempty"`
			RedirectRouteID *string `json:"redirect_route_id,omitempty"`
			RedirectCode    *int    `json:"redirect_code,omitempty"`
		} `json:"targets"`
	}
}

type CreateRouteOutput struct{ Body *db.Route }

// ── Add / update / delete target ─────────────────────────────────────────────

type UpsertTargetInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	RouteID   string `path:"routeId"`
	Body      struct {
		Path            string  `json:"path"`
		StripPath       bool    `json:"strip_path"`
		ServiceID       *string `json:"service_id,omitempty"`
		ServicePortID   *string `json:"service_port_id,omitempty"`
		NodeID          *string `json:"node_id,omitempty"`
		TargetIP        *string `json:"target_ip,omitempty"`
		TargetTLS       *bool   `json:"target_tls,omitempty" doc:"The target speaks HTTPS, so the hop to it does too. Address targets only"`
		Port            *int    `json:"port,omitempty"`
		RedirectRouteID *string `json:"redirect_route_id,omitempty"`
		RedirectCode    *int    `json:"redirect_code,omitempty"`
	}
}

type AddTargetInput = UpsertTargetInput

type UpdateTargetInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	RouteID   string `path:"routeId"`
	TargetID  string `path:"targetId"`
	Body      struct {
		Path            string  `json:"path"`
		StripPath       bool    `json:"strip_path"`
		ServiceID       *string `json:"service_id,omitempty"`
		ServicePortID   *string `json:"service_port_id,omitempty"`
		NodeID          *string `json:"node_id,omitempty"`
		TargetIP        *string `json:"target_ip,omitempty"`
		TargetTLS       *bool   `json:"target_tls,omitempty" doc:"The target speaks HTTPS, so the hop to it does too. Address targets only"`
		Port            *int    `json:"port,omitempty"`
		RedirectRouteID *string `json:"redirect_route_id,omitempty"`
		RedirectCode    *int    `json:"redirect_code,omitempty"`
	}
}

// ── Registration ──────────────────────────────────────────────────────────────

func (h *Handler) registerRouteRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-org-routes",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/routes",
		Summary:     "List all routes in an organization",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListOrgRoutes)

	huma.Register(api, huma.Operation{
		OperationID: "list-routes",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes",
		Summary:     "List routes in a project",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListRoutes)

	huma.Register(api, huma.Operation{
		OperationID: "create-route",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes",
		Summary:     "Create a route",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.CreateRoute)

	huma.Register(api, huma.Operation{
		OperationID: "get-route",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes/{routeId}",
		Summary:     "Get a route",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetRoute)

	huma.Register(api, huma.Operation{
		OperationID: "delete-route",
		Method:      "DELETE",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes/{routeId}",
		Summary:     "Delete a route",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.DeleteRoute)

	huma.Register(api, huma.Operation{
		OperationID: "move-route",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes/{routeId}/move",
		Summary:     "Move a route to another base domain, optionally leaving a redirect on the old hostname",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.MoveRoute)

	huma.Register(api, huma.Operation{
		OperationID: "verify-custom-hostname",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes/{routeId}/verify-hostname",
		Summary:     "Verify DNS ownership of a custom-domain route via TXT record",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.VerifyCustomHostname)

	huma.Register(api, huma.Operation{
		OperationID: "publish-route",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes/{routeId}/publish",
		Summary:     "Publish a route: serve traffic for its hostname",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.PublishRoute)

	huma.Register(api, huma.Operation{
		OperationID: "pause-route",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes/{routeId}/pause",
		Summary:     "Pause a route: keep it, answer 404 and issue no certificate",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.PauseRoute)

	// Target CRUD
	huma.Register(api, huma.Operation{
		OperationID: "add-route-target",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes/{routeId}/targets",
		Summary:     "Add a path target to a route",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.AddRouteTarget)

	huma.Register(api, huma.Operation{
		OperationID: "update-route-target",
		Method:      "PATCH",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes/{routeId}/targets/{targetId}",
		Summary:     "Update a route target",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.UpdateRouteTarget)

	huma.Register(api, huma.Operation{
		OperationID: "delete-route-target",
		Method:      "DELETE",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/routes/{routeId}/targets/{targetId}",
		Summary:     "Delete a route target",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.DeleteRouteTarget)

}

// ── Handlers ──────────────────────────────────────────────────────────────────

func (h *Handler) ListOrgRoutes(ctx context.Context, input *ListOrgRoutesInput) (*ListRoutesOutput, error) {
	_, orgID, _, err := h.checkOrgMemberAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	routes, err := h.svc.Routes.ListByOrg(ctx, orgID)
	if err != nil {
		return nil, err
	}
	return &ListRoutesOutput{Body: routes}, nil
}

func (h *Handler) ListRoutes(ctx context.Context, input *ListRoutesInput) (*ListRoutesOutput, error) {
	r, err := h.readProject(ctx, input.OrgID, input.ProjectID)
	if err != nil {
		return nil, err
	}
	projectID := r.projectID
	routes, err := h.svc.Routes.ListByProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if r.limited() {
		// The routes that lead to a service they were granted, and no others.
		mine := routes[:0]
		for _, rt := range routes {
			for _, t := range rt.Targets {
				if t.ServiceID != nil && r.inner.Services[*t.ServiceID] {
					mine = append(mine, rt)
					break
				}
			}
		}
		routes = mine
	}
	return &ListRoutesOutput{Body: routes}, nil
}

func (h *Handler) CreateRoute(ctx context.Context, input *CreateRouteInput) (*CreateRouteOutput, error) {
	userID, orgID, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionCreate, "")
	if err != nil {
		return nil, err
	}

	var domainID *uuid.UUID
	if input.Body.DomainID != nil {
		id, err := parseUUID(*input.Body.DomainID)
		if err != nil {
			return nil, err
		}
		domainID = &id
	}

	targets := make([]svc.TargetInput, 0, len(input.Body.Targets))
	for _, t := range input.Body.Targets {
		ti, err := parseTargetBody(t.Path, t.StripPath, t.ServiceID, t.ServicePortID, t.NodeID, t.TargetIP, t.RedirectRouteID, t.Port, t.RedirectCode)
		if t.TargetTLS != nil {
			ti.TargetTLS = *t.TargetTLS
		}
		// The service it names may not have deployed yet. The route then waits
		// for that deploy, which gives it an address and publishes it; one
		// created paused stays paused until it is published.
		ti.AllowUnresolved = true
		if err != nil {
			return nil, err
		}
		if err := h.svc.Permissions.MayLeadTo(ctx, orgID, userID, projectID, ti.ServiceID); err != nil {
			return nil, err
		}
		targets = append(targets, ti)
	}

	hostname := ""
	if input.Body.Hostname != nil {
		hostname = *input.Body.Hostname
	}

	route, err := h.svc.Routes.Create(ctx, svc.CreateRouteInput{
		OrgID:     orgID,
		ProjectID: projectID,
		DomainID:  domainID,
		Zone:      db.RouteZone(input.Body.Zone),
		Subdomain: input.Body.Subdomain,
		Hostname:  hostname,
		Targets:   targets,
		Paused:    input.Body.Published != nil && !*input.Body.Published,
	})
	if err != nil {
		return nil, err
	}
	return &CreateRouteOutput{Body: route}, nil
}

func (h *Handler) GetRoute(ctx context.Context, input *RoutePathInput) (*GetRouteOutput, error) {
	_, _, routeID, parentID, err := h.checkAccess(ctx, input.OrgID, input.RouteID, db.ResourceRoute, db.ActionView, input.ProjectID)
	if err != nil {
		return nil, err
	}
	route, err := h.svc.Routes.Get(ctx, routeID, *parentID)
	if err != nil {
		return nil, notFound(err)
	}
	return &GetRouteOutput{Body: route}, nil
}

func (h *Handler) DeleteRoute(ctx context.Context, input *RoutePathInput) (*struct{}, error) {
	_, _, routeID, _, err := h.checkAccess(ctx, input.OrgID, input.RouteID, db.ResourceRoute, db.ActionDelete, input.ProjectID)
	if err != nil {
		return nil, err
	}
	return nil, h.svc.Routes.Delete(ctx, routeID)
}

func (h *Handler) PublishRoute(ctx context.Context, input *RoutePathInput) (*GetRouteOutput, error) {
	return h.setRoutePublished(ctx, input, true)
}

func (h *Handler) PauseRoute(ctx context.Context, input *RoutePathInput) (*GetRouteOutput, error) {
	return h.setRoutePublished(ctx, input, false)
}

func (h *Handler) setRoutePublished(ctx context.Context, input *RoutePathInput, published bool) (*GetRouteOutput, error) {
	userID, orgID, routeID, parentID, err := h.checkAccess(ctx, input.OrgID, input.RouteID, db.ResourceRoute, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	if published {
		// Serving what the route leads to takes what making it would.
		route, err := h.svc.Routes.Get(ctx, routeID, *parentID)
		if err != nil {
			return nil, notFound(err)
		}
		for _, t := range route.Targets {
			if err := h.svc.Permissions.MayLeadTo(ctx, orgID, userID, *parentID, t.ServiceID); err != nil {
				return nil, err
			}
		}
	}
	route, err := h.svc.Routes.SetPublished(ctx, routeID, *parentID, published, userID)
	if err != nil {
		return nil, notFound(err)
	}
	return &GetRouteOutput{Body: route}, nil
}

type MoveRouteInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	RouteID   string `path:"routeId"`
	Body      struct {
		DomainID     string `json:"domain_id" required:"true" doc:"The base domain to move the route to"`
		KeepRedirect bool   `json:"keep_redirect,omitempty" doc:"Leave the old hostname answering with a 301 to the new one"`
	}
}

type MoveRouteOutput struct {
	Body struct {
		Route *db.Route `json:"route"`
		// Redirect is the route left on the old hostname, when one was asked for.
		Redirect *db.Route `json:"redirect,omitempty"`
	}
}

func (h *Handler) MoveRoute(ctx context.Context, input *MoveRouteInput) (*MoveRouteOutput, error) {
	_, _, routeID, projectID, err := h.checkAccess(ctx, input.OrgID, input.RouteID, db.ResourceRoute, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	domainID, err := parseUUID(input.Body.DomainID)
	if err != nil {
		return nil, err
	}
	moved, redirect, err := h.svc.Routes.MoveRoute(ctx, svc.MoveRouteInput{
		RouteID: routeID, ProjectID: *projectID, DomainID: domainID, KeepRedirect: input.Body.KeepRedirect,
	})
	if err != nil {
		return nil, err
	}
	out := &MoveRouteOutput{}
	out.Body.Route, out.Body.Redirect = moved, redirect
	return out, nil
}

func (h *Handler) VerifyCustomHostname(ctx context.Context, input *RoutePathInput) (*GetRouteOutput, error) {
	_, _, routeID, _, err := h.checkAccess(ctx, input.OrgID, input.RouteID, db.ResourceRoute, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	route, err := h.svc.Routes.VerifyCustomHostname(ctx, routeID)
	if err != nil {
		return nil, err
	}
	return &GetRouteOutput{Body: route}, nil
}

func (h *Handler) AddRouteTarget(ctx context.Context, input *AddTargetInput) (*GetRouteTargetOutput, error) {
	userID, orgID, routeID, projectID, err := h.checkAccess(ctx, input.OrgID, input.RouteID, db.ResourceRoute, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	ti, err := parseTargetBody(input.Body.Path, input.Body.StripPath, input.Body.ServiceID, input.Body.ServicePortID, input.Body.NodeID, input.Body.TargetIP, input.Body.RedirectRouteID, input.Body.Port, input.Body.RedirectCode)
	if input.Body.TargetTLS != nil {
		ti.TargetTLS = *input.Body.TargetTLS
	}
	if err != nil {
		return nil, err
	}
	if err := h.svc.Permissions.MayLeadTo(ctx, orgID, userID, *projectID, ti.ServiceID); err != nil {
		return nil, err
	}
	target, err := h.svc.Routes.AddTarget(ctx, routeID, ti)
	if err != nil {
		return nil, err
	}
	return &GetRouteTargetOutput{Body: target}, nil
}

func (h *Handler) UpdateRouteTarget(ctx context.Context, input *UpdateTargetInput) (*GetRouteTargetOutput, error) {
	userID, orgID, _, projectID, err := h.checkAccess(ctx, input.OrgID, input.RouteID, db.ResourceRoute, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	targetID, err := parseUUID(input.TargetID)
	if err != nil {
		return nil, err
	}
	ti, err := parseTargetBody(input.Body.Path, input.Body.StripPath, input.Body.ServiceID, input.Body.ServicePortID, input.Body.NodeID, input.Body.TargetIP, input.Body.RedirectRouteID, input.Body.Port, input.Body.RedirectCode)
	if input.Body.TargetTLS != nil {
		ti.TargetTLS = *input.Body.TargetTLS
	}
	if err != nil {
		return nil, err
	}
	if err := h.svc.Permissions.MayLeadTo(ctx, orgID, userID, *projectID, ti.ServiceID); err != nil {
		return nil, err
	}
	target, err := h.svc.Routes.UpdateTarget(ctx, targetID, ti)
	if err != nil {
		return nil, err
	}
	return &GetRouteTargetOutput{Body: target}, nil
}

func (h *Handler) DeleteRouteTarget(ctx context.Context, input *RouteTargetPathInput) (*struct{}, error) {
	_, _, _, _, err := h.checkAccess(ctx, input.OrgID, input.RouteID, db.ResourceRoute, db.ActionUpdate, input.ProjectID)
	if err != nil {
		return nil, err
	}
	targetID, err := parseUUID(input.TargetID)
	if err != nil {
		return nil, err
	}
	return nil, h.svc.Routes.DeleteTarget(ctx, targetID)
}

// ── Shared helper ─────────────────────────────────────────────────────────────

func parseTargetBody(path string, stripPath bool, serviceID, servicePortID, nodeID, targetIP, redirectRouteID *string, port, redirectCode *int) (svc.TargetInput, error) {
	ti := svc.TargetInput{Path: path, StripPath: stripPath}
	if serviceID != nil {
		id, err := parseUUID(*serviceID)
		if err != nil {
			return ti, huma.Error400BadRequest("invalid service_id")
		}
		ti.ServiceID = &id
	}
	if servicePortID != nil {
		id, err := parseUUID(*servicePortID)
		if err != nil {
			return ti, huma.Error400BadRequest("invalid service_port_id")
		}
		ti.ServicePortID = &id
	}
	if nodeID != nil {
		id, err := parseUUID(*nodeID)
		if err != nil {
			return ti, huma.Error400BadRequest("invalid node_id")
		}
		ti.NodeID = &id
	}
	if targetIP != nil {
		ti.TargetIP = *targetIP
	}
	if redirectRouteID != nil {
		id, err := parseUUID(*redirectRouteID)
		if err != nil {
			return ti, huma.Error400BadRequest("invalid redirect_route_id")
		}
		ti.RedirectRouteID = &id
	}
	if port != nil {
		ti.Port = *port
	}
	if redirectCode != nil {
		ti.RedirectCode = *redirectCode
	}
	return ti, nil
}
