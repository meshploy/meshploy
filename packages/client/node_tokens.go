package client

type RegistrationToken struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

type ProvisioningToken struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Token     string `json:"token"` // plaintext — shown once on creation
	ExpiresAt string `json:"expires_at,omitempty"`
	Used      bool   `json:"used"`
}

func (c *Client) GetNodeRegistrationToken(orgID string) (*RegistrationToken, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/nodes/registration-token", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[RegistrationToken](resp)
}

func (c *Client) GenerateNodeRegistrationToken(orgID string) (*RegistrationToken, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/nodes/registration-token", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[RegistrationToken](resp)
}

// CreateProvisioningToken mints a single-use token for a machine to join with,
// as the default role (a workload and build node).
func (c *Client) CreateProvisioningToken(orgID, label string) (*ProvisioningToken, error) {
	return c.CreateProvisioningTokenFor(orgID, label, "")
}

// CreateProvisioningTokenFor mints one for a machine that joins as role:
// "mesh" for one that only joins the network (a Mac, a Windows machine, a
// desktop), or a cluster role; empty is the default.
func (c *Client) CreateProvisioningTokenFor(orgID, label, role string) (*ProvisioningToken, error) {
	body := map[string]string{"label": label}
	if role != "" {
		body["mesh_role"] = role
	}
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/node-provisioning-tokens", body)
	if err != nil {
		return nil, err
	}
	return decodePtr[ProvisioningToken](resp)
}
