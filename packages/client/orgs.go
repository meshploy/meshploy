package client

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

type OrgMember struct {
	ID        string `json:"id"`
	UserID    string `json:"user_id"`
	Role      string `json:"role"`
	UserName  string `json:"user_name"`
	UserEmail string `json:"user_email"`
}

type Invitation struct {
	ID        string `json:"id"`
	OrgID     string `json:"org_id"`
	Email     string `json:"email"`
	Role      string `json:"role"`
	ExpiresAt string `json:"expires_at"`
	// Token is the link's. Empty for one that was emailed.
	Token   string `json:"token,omitempty"`
	Emailed bool   `json:"emailed"`
}

func (c *Client) ListMembers(orgID string) ([]OrgMember, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/members", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]OrgMember](resp)
}

func (c *Client) AddMember(orgID, email, role string) (*OrgMember, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/members", map[string]string{"email": email, "role": role})
	if err != nil {
		return nil, err
	}
	return decodePtr[OrgMember](resp)
}

func (c *Client) UpdateMember(orgID, userID, role string) error {
	return c.doNoContent("PATCH", "/api/v1/orgs/"+orgID+"/members/"+userID)
}

func (c *Client) UpdateMemberRole(orgID, userID, role string) error {
	return noContent(c.do("PATCH", "/api/v1/orgs/"+orgID+"/members/"+userID, map[string]string{"role": role}))
}

// MemberLeaving is what goes with someone removed: their machines that leave
// the mesh, and the agent tokens they created that are revoked.
type MemberLeaving struct {
	Nodes       []string `json:"remove_nodes,omitempty"`
	AgentTokens []string `json:"revoke_agent_tokens,omitempty"`
}

// RemoveMember removes userID with what take names, and answers what went with
// them. A server from before it answered removes the person alone: nothing.
func (c *Client) RemoveMember(orgID, userID string, take MemberLeaving) (MemberLeaving, error) {
	resp, err := c.do("DELETE", "/api/v1/orgs/"+orgID+"/members/"+userID, take)
	if err != nil {
		return MemberLeaving{}, err
	}
	if resp.StatusCode == http.StatusNoContent {
		resp.Body.Close()
		return MemberLeaving{}, nil
	}
	ok := resp.StatusCode < 400
	done, err := decode[struct {
		Nodes       []string `json:"removed_nodes"`
		AgentTokens []string `json:"revoked_agent_tokens"`
	}](resp)
	if err != nil && ok {
		err = fmt.Errorf("they were removed, but what went with them could not be read: %w", err)
	}
	return MemberLeaving{Nodes: done.Nodes, AgentTokens: done.AgentTokens}, err
}

// Me is the person behind the client's credential.
type Me struct {
	ID          string `json:"id"`
	TOTPEnabled bool   `json:"totp_enabled"`
}

func (c *Client) Me() (*Me, error) {
	resp, err := c.do("GET", "/api/v1/me", nil)
	if err != nil {
		return nil, err
	}
	return decodePtr[Me](resp)
}

// Reauth confirms it is the person behind the client's credential: with a
// code from their authenticator app when they use two-factor, else their
// password.
func (c *Client) Reauth(password, code string) error {
	return noContent(c.do("POST", "/api/v1/me/reauth", map[string]string{"password": password, "code": code}))
}

func (c *Client) CreateInvitation(orgID, email, role string) (*Invitation, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/invitations", map[string]string{"email": email, "role": role})
	if err != nil {
		return nil, err
	}
	return decodePtr[Invitation](resp)
}

func (c *Client) ListInvitations(orgID string) ([]Invitation, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/invitations", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]Invitation](resp)
}

// Leaving is a machine or an agent token that can go with someone removed.
type Leaving struct {
	ID    string
	Names []string // a machine's name and display name, or a token's name
	Label string   // its name, with a machine's display name or a token's agent
}

// Belongings are what can go with someone removed.
type Belongings struct {
	Machines, Tokens []Leaving
	// TokensUnknown is the server not saying which agent tokens they created:
	// only an admin lists them, and an older server does not say who made one.
	TokensUnknown bool
}

// Theirs are the machines on the mesh userID's own, but for phones, which
// leave with them whatever is chosen, and the live agent tokens they created.
func (c *Client) Theirs(orgID, userID string) (Belongings, error) {
	var theirs Belongings
	nodes, err := c.ListNodes(orgID)
	if err != nil {
		return theirs, err
	}
	for _, n := range nodes {
		// One already leaving the mesh is nothing left to choose.
		if n.OwnerID == userID && n.MeshRole == "mesh" && n.OS != "phone" && n.RemovalRequestedAt == nil {
			m := Leaving{ID: n.ID, Names: []string{n.Name}, Label: n.Name}
			if n.DisplayName != "" && n.DisplayName != n.Name {
				m.Names, m.Label = append(m.Names, n.DisplayName), n.Name+" ("+n.DisplayName+")"
			}
			theirs.Machines = append(theirs.Machines, m)
		}
	}
	agents, err := c.ListAgents(orgID)
	var status *StatusError
	if errors.As(err, &status) && status.Code == http.StatusForbidden {
		theirs.TokensUnknown = true
		return theirs, nil
	}
	if err != nil {
		return theirs, err
	}
	for _, a := range agents {
		for _, tok := range a.Tokens {
			if tok.RevokedAt != nil || tok.ExpiresAt != nil && tok.ExpiresAt.Before(time.Now()) {
				continue
			}
			switch tok.CreatedBy {
			case userID:
				theirs.Tokens = append(theirs.Tokens, Leaving{ID: tok.ID, Names: []string{tok.Name}, Label: tok.Name + " (" + a.Name + ")"})
			case "":
				theirs.TokensUnknown = true
			}
		}
	}
	return theirs, nil
}

// Removed says that name was removed, and names what of theirs did not go
// with them, with where to remove it.
func (b Belongings) Removed(name string, took MemberLeaving) string {
	kept := func(items []Leaving, took []string) string {
		var out []string
		for _, it := range items {
			if !slices.Contains(took, it.ID) {
				out = append(out, it.Label)
			}
		}
		return strings.Join(out, ", ")
	}
	said := "Removed " + name + " from the organisation."
	if len(took.Nodes) > 0 {
		said += " What leaves the mesh does so within a minute, or once Headscale answers."
	}
	if machines := kept(b.Machines, took.Nodes); machines != "" {
		said += " Still on the mesh: " + machines + ". An admin can remove them on the Nodes page."
	}
	if tokens := kept(b.Tokens, took.AgentTokens); tokens != "" {
		said += " Still working: " + tokens + ". An admin can revoke them on the Connectors page."
	}
	if b.TokensUnknown {
		said += " Any other agent token they created still works: an admin can revoke it on the Connectors page."
	}
	return said
}

// Pick are the ids of the items refs name, each by id, label or name; what
// names the kind, for the error that lists them when one names none.
func Pick(items []Leaving, refs []string, what string) ([]string, error) {
	list := func(items []Leaving) string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.Label + " " + it.ID
		}
		return strings.Join(out, ", ")
	}
	var ids []string
	for _, r := range refs {
		// An id or a whole label comes before a name others may share.
		var whole, named []Leaving
		for _, it := range items {
			switch {
			case r == it.ID || r == it.Label:
				whole = append(whole, it)
			case slices.Contains(it.Names, r):
				named = append(named, it)
			}
		}
		found := whole
		if len(found) == 0 {
			found = named
		}
		switch len(found) {
		case 0:
			return nil, fmt.Errorf("%q is not one of their %s (they have: %s)", r, what, list(items))
		case 1:
			ids = append(ids, found[0].ID)
		default:
			return nil, fmt.Errorf("%q names more than one of their %s: %s. Give the full name or the id", r, what, list(found))
		}
	}
	return ids, nil
}
