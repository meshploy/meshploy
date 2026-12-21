package handler

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/meshploy/packages/db"
	svc "github.com/meshploy/packages/server/service"
)

// ── I/O types ─────────────────────────────────────────────────────────────────

type TCPRoutePathInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	RouteID   string `path:"routeId"`
}

type ListTCPRoutesInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
}

type ListOrgTCPRoutesInput struct {
	OrgID string `path:"orgId"`
}

type ListTCPRoutesOutput struct{ Body []db.TCPRoute }

// OrgTCPRoutesOutput carries the ports the gateway already uses alongside the
// routes, so a form can say a port is taken before it is submitted.
type OrgTCPRoutesOutput struct {
	Body struct {
		Routes   []db.TCPRoute `json:"routes"`
		Reserved []int         `json:"reserved" doc:"Ports the gateway uses for itself, which a route may never take"`
	}
}
type GetTCPRouteOutput struct{ Body *db.TCPRoute }

type CreateTCPRouteInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	Body      struct {
		GatewayPort  int      `json:"gateway_port" minimum:"0" maximum:"65535" doc:"The port the gateway listens on. Off the public zone it may be left out, and the target's port is used"`
		Zone         *string  `json:"zone,omitempty" enum:"public,mesh,local" doc:"Where the port is reachable from: every interface, the mesh address alone, or loopback alone. Defaults to public"`
		ServiceID    *string  `json:"service_id,omitempty"   doc:"Route to this service's published port"`
		ServicePort  *int     `json:"service_port,omitempty" doc:"Which of its ports; left out, the one it publishes"`
		NodeID       *string  `json:"node_id,omitempty"      doc:"Route to a port on this node instead, for something running outside Meshploy"`
		NodePort     *int     `json:"node_port,omitempty"    doc:"The port on that node"`
		TargetIP     *string  `json:"target_ip,omitempty"    doc:"Route to an address the gateway can reach, loopback included. The proxy shares the gateway's network"`
		TargetPort   *int     `json:"target_port,omitempty"  doc:"The port at that address"`
		AllowedCIDRs []string `json:"allowed_cidrs,omitempty" doc:"Addresses or ranges allowed to connect. Empty means anyone who can reach the gateway"`
		Published    *bool    `json:"published,omitempty"     doc:"False creates the route with its port closed. Defaults to true"`
	}
}

// UpdateTCPRouteBody changes only the fields it carries. Retargeting is a
// delete and a create: a route is its gateway port plus what it points at, and
// silently moving the target under a port people are connecting to is worse
// than making them say so.
type UpdateTCPRouteInput struct {
	OrgID     string `path:"orgId"`
	ProjectID string `path:"projectId"`
	RouteID   string `path:"routeId"`
	Body      struct {
		GatewayPort  *int     `json:"gateway_port,omitempty" minimum:"1" maximum:"65535"`
		AllowedCIDRs []string `json:"allowed_cidrs,omitempty"`
	}
}

// ── Registration ──────────────────────────────────────────────────────────────

func (h *Handler) registerTCPRouteRoutes(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "list-tcp-routes",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/tcp-routes",
		Summary:     "List TCP routes in a project",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListTCPRoutes)

	huma.Register(api, huma.Operation{
		OperationID: "list-org-tcp-routes",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/tcp-routes",
		Summary:     "List every published TCP port in an organization, with the gateway's own",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.ListOrgTCPRoutes)

	huma.Register(api, huma.Operation{
		OperationID:   "create-tcp-route",
		Method:        "POST",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/tcp-routes",
		Summary:       "Publish a TCP port on the gateway",
		Tags:          []string{"Routes"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 201,
	}, h.CreateTCPRoute)

	huma.Register(api, huma.Operation{
		OperationID: "get-tcp-route",
		Method:      "GET",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/tcp-routes/{routeId}",
		Summary:     "Get a TCP route",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.GetTCPRoute)

	huma.Register(api, huma.Operation{
		OperationID: "update-tcp-route",
		Method:      "PATCH",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/tcp-routes/{routeId}",
		Summary:     "Change a TCP route's port or who may connect",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.UpdateTCPRoute)

	huma.Register(api, huma.Operation{
		OperationID: "publish-tcp-route",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/tcp-routes/{routeId}/publish",
		Summary:     "Open a paused TCP route's port again",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.PublishTCPRoute)

	huma.Register(api, huma.Operation{
		OperationID: "pause-tcp-route",
		Method:      "POST",
		Path:        "/api/v1/orgs/{orgId}/projects/{projectId}/tcp-routes/{routeId}/pause",
		Summary:     "Close a TCP route's port and keep the route",
		Tags:        []string{"Routes"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, h.PauseTCPRoute)

	huma.Register(api, huma.Operation{
		OperationID:   "delete-tcp-route",
		Method:        "DELETE",
		Path:          "/api/v1/orgs/{orgId}/projects/{projectId}/tcp-routes/{routeId}",
		Summary:       "Stop publishing a TCP port",
		Tags:          []string{"Routes"},
		Security:      []map[string][]string{{"bearer": {}}},
		DefaultStatus: 204,
	}, h.DeleteTCPRoute)
}

// ── Handlers ──────────────────────────────────────────────────────────────────

func (h *Handler) ListTCPRoutes(ctx context.Context, input *ListTCPRoutesInput) (*ListTCPRoutesOutput, error) {
	r, err := h.readProject(ctx, input.OrgID, input.ProjectID)
	if err != nil {
		return nil, err
	}
	projectID := r.projectID
	routes, err := h.svc.TCPRoutes.List(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if r.limited() {
		// The project's own lists are not a limited reader's.
		routes = routes[:0]
	}
	return &ListTCPRoutesOutput{Body: routes}, nil
}

func (h *Handler) ListOrgTCPRoutes(ctx context.Context, input *ListOrgTCPRoutesInput) (*OrgTCPRoutesOutput, error) {
	_, orgID, _, err := h.checkOrgMemberAccess(ctx, input.OrgID, "")
	if err != nil {
		return nil, err
	}
	routes, err := h.svc.TCPRoutes.ListForOrg(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := &OrgTCPRoutesOutput{}
	out.Body.Routes, out.Body.Reserved = routes, svc.ReservedPorts()
	return out, nil
}

func (h *Handler) CreateTCPRoute(ctx context.Context, input *CreateTCPRouteInput) (*GetTCPRouteOutput, error) {
	userID, orgID, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionCreate, "")
	if err != nil {
		return nil, err
	}
	in := svc.CreateTCPRouteInput{
		OrgID:        orgID,
		ProjectID:    projectID,
		GatewayPort:  input.Body.GatewayPort,
		AllowedCIDRs: input.Body.AllowedCIDRs,
		Paused:       input.Body.Published != nil && !*input.Body.Published,
	}
	if input.Body.ServiceID != nil {
		id, err := parseUUID(*input.Body.ServiceID)
		if err != nil {
			return nil, err
		}
		if err := h.svc.Permissions.MayLeadTo(ctx, orgID, userID, projectID, &id); err != nil {
			return nil, err
		}
		in.ServiceID = &id
	}
	if input.Body.NodeID != nil {
		id, err := parseUUID(*input.Body.NodeID)
		if err != nil {
			return nil, err
		}
		in.NodeID = &id
	}
	if input.Body.ServicePort != nil {
		in.ServicePort = *input.Body.ServicePort
	}
	if input.Body.NodePort != nil {
		in.NodePort = *input.Body.NodePort
	}
	if input.Body.TargetIP != nil {
		in.TargetIP = *input.Body.TargetIP
	}
	if input.Body.TargetPort != nil {
		in.TargetPort = *input.Body.TargetPort
	}
	if input.Body.Zone != nil {
		in.Zone = db.TCPRouteZone(*input.Body.Zone)
	}

	route, err := h.svc.TCPRoutes.Create(ctx, in)
	if err != nil {
		return nil, refusal(err, huma.Error422UnprocessableEntity, "")
	}
	return &GetTCPRouteOutput{Body: route}, nil
}

func (h *Handler) GetTCPRoute(ctx context.Context, input *TCPRoutePathInput) (*GetTCPRouteOutput, error) {
	_, _, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionView, "")
	if err != nil {
		return nil, err
	}
	routeID, err := parseUUID(input.RouteID)
	if err != nil {
		return nil, err
	}
	route, err := h.svc.TCPRoutes.Get(ctx, routeID, projectID)
	if err != nil {
		return nil, notFound(err)
	}
	return &GetTCPRouteOutput{Body: route}, nil
}

func (h *Handler) PublishTCPRoute(ctx context.Context, input *TCPRoutePathInput) (*GetTCPRouteOutput, error) {
	return h.setTCPRoutePublished(ctx, input, true)
}

func (h *Handler) PauseTCPRoute(ctx context.Context, input *TCPRoutePathInput) (*GetTCPRouteOutput, error) {
	return h.setTCPRoutePublished(ctx, input, false)
}

func (h *Handler) setTCPRoutePublished(ctx context.Context, input *TCPRoutePathInput, published bool) (*GetTCPRouteOutput, error) {
	userID, orgID, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionUpdate, "")
	if err != nil {
		return nil, err
	}
	routeID, err := parseUUID(input.RouteID)
	if err != nil {
		return nil, err
	}
	if published {
		// Serving what the port leads to takes what making it would.
		route, err := h.svc.TCPRoutes.Get(ctx, routeID, projectID)
		if err != nil {
			return nil, notFound(err)
		}
		if err := h.svc.Permissions.MayLeadTo(ctx, orgID, userID, projectID, route.ServiceID); err != nil {
			return nil, err
		}
	}
	route, err := h.svc.TCPRoutes.SetPublished(ctx, routeID, projectID, published, userID)
	if err != nil {
		return nil, notFound(err)
	}
	return &GetTCPRouteOutput{Body: route}, nil
}

func (h *Handler) UpdateTCPRoute(ctx context.Context, input *UpdateTCPRouteInput) (*GetTCPRouteOutput, error) {
	_, _, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionUpdate, "")
	if err != nil {
		return nil, err
	}
	routeID, err := parseUUID(input.RouteID)
	if err != nil {
		return nil, err
	}
	route, err := h.svc.TCPRoutes.Update(ctx, routeID, projectID, svc.UpdateTCPRouteInput{
		GatewayPort:  input.Body.GatewayPort,
		AllowedCIDRs: input.Body.AllowedCIDRs,
	})
	if err != nil {
		return nil, huma.Error422UnprocessableEntity(err.Error())
	}
	return &GetTCPRouteOutput{Body: route}, nil
}

func (h *Handler) DeleteTCPRoute(ctx context.Context, input *TCPRoutePathInput) (*struct{}, error) {
	_, _, projectID, _, err := h.checkAccess(ctx, input.OrgID, input.ProjectID, db.ResourceProject, db.ActionDelete, "")
	if err != nil {
		return nil, err
	}
	routeID, err := parseUUID(input.RouteID)
	if err != nil {
		return nil, err
	}
	if err := h.svc.TCPRoutes.Delete(ctx, routeID, projectID); err != nil {
		return nil, err
	}
	return nil, nil
}
