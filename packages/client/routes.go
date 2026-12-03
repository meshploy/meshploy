package client

import "fmt"

type Route struct {
	ID       string `json:"id"`
	Hostname string `json:"hostname"`
	// Targets are its path rules, each sending what falls under its path to
	// a service, a node or an address.
	Targets []RouteTarget `json:"targets"`
	Zone    string        `json:"zone"`
	// Published is false for a paused route: kept, not served.
	Published bool   `json:"published"`
	CreatedAt string `json:"created_at"`

	// DomainID is set when the hostname is a subdomain of a base domain, whose
	// ownership was proved once for the whole zone. Nil means a custom
	// hostname, proved on its own.
	DomainID *string `json:"domain_id"`
	// CustomDomainVerified and CustomDomainVerifyToken matter only for a custom
	// hostname. Until a TXT record at VerifyRecordName carrying the token is
	// found, no certificate is issued for it, so the route fails TLS even once
	// its DNS points at the gateway.
	CustomDomainVerified    bool   `json:"custom_domain_verified"`
	CustomDomainVerifyToken string `json:"custom_domain_verify_token"`

	// ShareOwnerID marks a share (meshploy share): whose it is. ShareExpiresAt
	// is when it stops by itself, nil when kept until stopped; SharedFrom
	// names whose machine it is.
	ShareOwnerID   *string `json:"share_owner_id,omitempty"`
	ShareExpiresAt *string `json:"share_expires_at,omitempty"`
	SharedFrom     string  `json:"shared_from,omitempty"`
}

// RouteTarget is one path rule of a route.
type RouteTarget struct {
	Path        string  `json:"path"`
	ServiceID   *string `json:"service_id"`
	ServicePort int     `json:"service_port"`
	NodeID      *string `json:"node_id"`
	// TargetIP and TargetPort are where the gateway forwards: for a service,
	// its NodePort on the gateway, which is zero until the service has
	// deployed.
	TargetIP        string  `json:"target_ip"`
	TargetPort      int     `json:"target_port"`
	RedirectRouteID *string `json:"redirect_route_id"`
}

// Main is the rule for "/", or the first when none is: what most requests
// reach. Nil for a route with no targets.
func (r Route) Main() *RouteTarget {
	for i := range r.Targets {
		if r.Targets[i].Path == "/" {
			return &r.Targets[i]
		}
	}
	if len(r.Targets) > 0 {
		return &r.Targets[0]
	}
	return nil
}

// LeadsTo is whether any of its rules sends requests to the service.
func (r Route) LeadsTo(serviceID string) bool {
	for _, t := range r.Targets {
		if t.ServiceID != nil && *t.ServiceID == serviceID {
			return true
		}
	}
	return false
}

// Target says where the route sends requests, for a person reading a list:
// its main rule's address, or why it has none yet, and how many other paths
// it has.
func (r Route) Target() string {
	t := r.Main()
	if t == nil {
		return "no target"
	}
	var s string
	switch {
	case t.RedirectRouteID != nil:
		s = "redirect"
	case t.TargetPort == 0:
		s = "waiting for its service to deploy"
	default:
		s = fmt.Sprintf("%s:%d", t.TargetIP, t.TargetPort)
	}
	if n := len(r.Targets) - 1; n == 1 {
		s += " (+1 path)"
	} else if n > 1 {
		s += fmt.Sprintf(" (+%d paths)", n)
	}
	return s
}

// IsCustomHostname reports whether the route's hostname is its own, rather
// than a subdomain of a base domain.
func (r Route) IsCustomHostname() bool { return r.DomainID == nil }

// NeedsOwnershipProof reports whether the route will get no certificate until
// its TXT record is found.
func (r Route) NeedsOwnershipProof() bool { return r.IsCustomHostname() && !r.CustomDomainVerified }

// VerifyRecordName is where the ownership TXT record for a custom hostname goes.
func (r Route) VerifyRecordName() string { return "_meshploy-verify." + r.Hostname }

type CreateRouteBody struct {
	// Domain-based (preferred)
	DomainID  *string `json:"domain_id,omitempty"`
	Zone      string  `json:"zone,omitempty"`
	Subdomain string  `json:"subdomain,omitempty"`

	// Raw hostname fallback
	Hostname *string `json:"hostname,omitempty"`

	// Target: either service_id OR node_id+port
	ServiceID *string `json:"service_id,omitempty"`
	NodeID    *string `json:"node_id,omitempty"`
	Port      *int    `json:"port,omitempty"`

	// Direct override (bypass resolution)
	TargetIP   *string `json:"target_ip,omitempty"`
	TargetPort *int    `json:"target_port,omitempty"`

	// RedirectRouteID makes the target a redirect to another route's hostname,
	// in place of a service, node or address. RedirectCode is 301 or 302; nil
	// leaves the API's 301.
	RedirectRouteID *string `json:"-"`
	RedirectCode    *int    `json:"-"`

	// TargetTLS makes the hop to an address target HTTPS.
	TargetTLS bool `json:"-"`
	// Path and StripPath route one prefix of the hostname; empty means "/".
	Path      string `json:"-"`
	StripPath bool   `json:"-"`

	// Published false creates the route paused: it exists, serves nothing and
	// gets no certificate. A migration creates every route this way and
	// publishes each as its group moves.
	Published *bool `json:"published,omitempty"`
}

// routeWire is what the API actually takes: a zone, and the targets as a list.
//
// The friendly body above names one target inline, because that is what every
// caller wants; this is the translation. Sending the friendly shape straight to
// the API is what `meshploy route create` and the migration were both doing,
// and the API refused both with "expected required property targets".
type routeWire struct {
	DomainID  *string           `json:"domain_id,omitempty"`
	Zone      string            `json:"zone"`
	Subdomain string            `json:"subdomain,omitempty"`
	Hostname  *string           `json:"hostname,omitempty"`
	Published *bool             `json:"published,omitempty"`
	Targets   []routeWireTarget `json:"targets"`
}

type routeWireTarget struct {
	Path            string  `json:"path"`
	StripPath       bool    `json:"strip_path"`
	ServiceID       *string `json:"service_id,omitempty"`
	NodeID          *string `json:"node_id,omitempty"`
	TargetIP        *string `json:"target_ip,omitempty"`
	TargetTLS       *bool   `json:"target_tls,omitempty"`
	Port            *int    `json:"port,omitempty"`
	RedirectRouteID *string `json:"redirect_route_id,omitempty"`
	RedirectCode    *int    `json:"redirect_code,omitempty"`
}

func (c *Client) ListRoutes(orgID, projectID string) ([]Route, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/routes", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]Route](resp)
}

func (c *Client) CreateRoute(orgID, projectID string, body CreateRouteBody) (*Route, error) {
	zone := body.Zone
	if zone == "" {
		zone = "public"
	}
	path := body.Path
	if path == "" {
		path = "/"
	}
	target := routeWireTarget{
		Path: path, StripPath: body.StripPath,
		ServiceID: body.ServiceID, NodeID: body.NodeID, TargetIP: body.TargetIP,
		RedirectRouteID: body.RedirectRouteID, RedirectCode: body.RedirectCode,
	}
	// A service target resolves its own port; a node or address target is the
	// one that needs the number.
	switch {
	case body.TargetPort != nil:
		target.Port = body.TargetPort
	case body.ServiceID == nil && body.Port != nil:
		target.Port = body.Port
	}
	if body.TargetTLS {
		tls := true
		target.TargetTLS = &tls
	}
	wire := routeWire{
		DomainID: body.DomainID, Zone: zone, Subdomain: body.Subdomain,
		Hostname: body.Hostname, Published: body.Published,
		Targets: []routeWireTarget{target},
	}
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/routes", wire)
	if err != nil {
		return nil, err
	}
	return decodePtr[Route](resp)
}

// PublishRoute serves a paused route's hostname again.
func (c *Client) PublishRoute(orgID, projectID, routeID string) (*Route, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/routes/"+routeID+"/publish", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[Route](resp)
}

// PauseRoute keeps a route and stops serving it: 404, no certificate.
func (c *Client) PauseRoute(orgID, projectID, routeID string) (*Route, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/routes/"+routeID+"/pause", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[Route](resp)
}

// VerifyRouteHostname looks for a custom hostname's ownership TXT record and,
// once found, lets a certificate be issued for it. Verifying a verified route
// is not an error.
func (c *Client) VerifyRouteHostname(orgID, projectID, routeID string) (*Route, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/routes/"+routeID+"/verify-hostname", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[Route](resp)
}

// FindRoute returns one route by ID or hostname from a project.
func (c *Client) FindRoute(orgID, projectID, ref string) (*Route, error) {
	routes, err := c.ListRoutes(orgID, projectID)
	if err != nil {
		return nil, err
	}
	for i := range routes {
		if routes[i].ID == ref || routes[i].Hostname == ref {
			return &routes[i], nil
		}
	}
	return nil, fmt.Errorf("route %q not found in this project", ref)
}

func (c *Client) DeleteRoute(orgID, projectID, routeID string) error {
	return c.doNoContent("DELETE", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/routes/"+routeID)
}

// AddRouteTarget adds a path to a route: a second path on a hostname one route
// already serves, as a compose app's /api beside its /.
func (c *Client) AddRouteTarget(orgID, projectID, routeID string, body CreateRouteBody) error {
	t := routeWireTarget{Path: body.Path, StripPath: body.StripPath, ServiceID: body.ServiceID, NodeID: body.NodeID,
		TargetIP: body.TargetIP, RedirectRouteID: body.RedirectRouteID, RedirectCode: body.RedirectCode}
	if t.Path == "" {
		t.Path = "/"
	}
	switch {
	case body.TargetPort != nil:
		t.Port = body.TargetPort
	case body.ServiceID == nil && body.Port != nil:
		t.Port = body.Port
	}
	if body.TargetTLS {
		tls := true
		t.TargetTLS = &tls
	}
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/projects/"+projectID+"/routes/"+routeID+"/targets", t)
	if err != nil {
		return err
	}
	_, err = decode[map[string]any](resp)
	return err
}
