package client

import (
	"net/url"
	"time"
)

// PortShare is a port of a member's own machine, reachable at an address for
// named people on the mesh or, where allowed, on the internet.
type PortShare struct {
	ID         string     `json:"id"`
	Hostname   string     `json:"hostname"`
	URL        string     `json:"url"`
	Public     bool       `json:"public"`
	NodeID     string     `json:"node_id"`
	NodeName   string     `json:"node_name"`
	NodeOnline bool       `json:"node_online"`
	Port       int        `json:"port"`
	With       []string   `json:"with"`
	Owner      string     `json:"owner"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// PortShareBody asks for a share. For is a lifetime such as 30m, 8h or 7d; empty
// is a day.
type PortShareBody struct {
	Node         string   `json:"node"`
	Port         int      `json:"port"`
	With         []string `json:"with,omitempty"`
	Public       bool     `json:"public,omitempty"`
	Name         string   `json:"name,omitempty"`
	For          string   `json:"for,omitempty"`
	UntilStopped bool     `json:"until_stopped,omitempty"`
}

// CreatePortShare shares a port of one of the caller's own machines.
func (c *Client) CreatePortShare(orgID string, body PortShareBody) (*PortShare, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/port-shares", body)
	if err != nil {
		return nil, err
	}
	return decodePtr[PortShare](resp)
}

// ListPortShares is the caller's shares, or every share in the organisation for
// an owner or admin asking for all.
func (c *Client) ListPortShares(orgID string, all bool) ([]PortShare, error) {
	path := "/api/v1/orgs/" + orgID + "/port-shares"
	if all {
		path += "?" + url.Values{"all": {"true"}}.Encode()
	}
	resp, err := c.do("GET", path, nil)
	if err != nil {
		return nil, err
	}
	return decode[[]PortShare](resp)
}

// ListPortSharesWithMe lists the shares other people made with the caller.
func (c *Client) ListPortSharesWithMe(orgID string) ([]PortShare, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/port-shares?with_me=true", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]PortShare](resp)
}

// ExtendPortShare gives a share a new end, from now, or none.
func (c *Client) ExtendPortShare(orgID, shareID, forDuration string, untilStopped bool) (*PortShare, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/port-shares/"+shareID+"/extend",
		map[string]any{"for": forDuration, "until_stopped": untilStopped})
	if err != nil {
		return nil, err
	}
	return decodePtr[PortShare](resp)
}

// StopPortShare stops a share.
func (c *Client) StopPortShare(orgID, shareID string) error {
	return c.doNoContent("DELETE", "/api/v1/orgs/"+orgID+"/port-shares/"+shareID)
}
