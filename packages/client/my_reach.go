package client

// ReachEndpoint is one address and port something answers at on the mesh.
type ReachEndpoint struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	// On is "gateway" for a TCP route on the gateway, or "cluster" for a
	// port answering on every cluster machine.
	On string `json:"on"`
}

// Reachable is something the caller can connect to from their own machines:
// a database (with what to connect to and as, never the password) or a
// service listening on a port of its own.
type Reachable struct {
	ServiceID string          `json:"service_id"`
	Name      string          `json:"name"`
	Database  bool            `json:"database"`
	Engine    string          `json:"engine,omitempty"`
	Version   string          `json:"version,omitempty"`
	DBName    string          `json:"db_name,omitempty"`
	DBUser    string          `json:"db_user,omitempty"`
	Project   string          `json:"project"`
	ProjectID string          `json:"project_id"`
	Endpoints []ReachEndpoint `json:"endpoints"`
	Why       string          `json:"why"`
}

// MyReach is what the caller may reach from their machines, and whether the
// mesh enforces it yet.
type MyReach struct {
	Enforced  bool        `json:"enforced"`
	Reachable []Reachable `json:"reachable"`
}

// MyReach asks what the caller may connect to from their own machines in an
// organisation.
func (c *Client) MyReach(orgID string) (MyReach, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/mesh/mine", nil)
	if err != nil {
		return MyReach{}, err
	}
	return decode[MyReach](resp)
}
