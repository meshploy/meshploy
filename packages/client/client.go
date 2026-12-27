package client

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct {
	baseURL    string
	token      string
	headers    map[string]string
	httpClient *http.Client
}

// SetHeader sends a header with every request: the API's own /mcp handler
// marks the calls it makes on a connection's behalf.
func (c *Client) SetHeader(key, value string) {
	if c.headers == nil {
		c.headers = map[string]string{}
	}
	c.headers[key] = value
}

// SetTransport sends the client's requests through rt instead of the network:
// Meshploy Cloud carries them to a linked server over its connection.
func (c *Client) SetTransport(rt http.RoundTripper) {
	c.httpClient.Transport = rt
}

func New(baseURL, token string) *Client {
	return &Client{
		baseURL: baseURL,
		token:   token,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

func (c *Client) do(method, path string, body any) (*http.Response, error) {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.baseURL+path, bodyReader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.authorize(req)
	return c.httpClient.Do(req)
}

// authorize puts the client's credential, and its extra headers, on req.
func (c *Client) authorize(req *http.Request) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
}

// StatusError is an answer of the API that refuses or fails a request, but for
// one that asks to confirm (ErrReauthRequired).
type StatusError struct {
	Code int
	Body string
}

// Error is the API's own sentence, with what it says of each field. An answer
// that holds none (a proxy's page, the router's plain 404) is given as it came,
// behind its status.
func (e *StatusError) Error() string {
	var problem struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
		Errors []struct {
			Message  string `json:"message"`
			Location string `json:"location"`
			// The value sent is left out: it can be a secret.
		} `json:"errors"`
	}
	text := strings.TrimSpace(e.Body)
	if json.Unmarshal([]byte(e.Body), &problem) == nil {
		if problem.Detail == "" {
			text = cmp.Or(problem.Title, text)
		} else {
			var more []string
			for _, d := range problem.Errors {
				if d.Message == "" || strings.Contains(problem.Detail, d.Message) {
					continue
				}
				if d.Location != "" {
					d.Message += " (" + d.Location + ")"
				}
				more = append(more, d.Message)
			}
			if len(more) == 0 {
				return problem.Detail
			}
			return problem.Detail + ": " + strings.Join(more, ", ")
		}
	}
	if text == "" {
		return fmt.Sprintf("HTTP %d", e.Code)
	}
	return fmt.Sprintf("HTTP %d: %s", e.Code, text)
}

func decode[T any](resp *http.Response) (T, error) {
	defer resp.Body.Close()
	var out T
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		var zero T
		return zero, httpError(resp.StatusCode, b)
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		var zero T
		return zero, fmt.Errorf("decode response: %w", err)
	}
	return out, nil
}

func decodePtr[T any](resp *http.Response) (*T, error) {
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return nil, httpError(resp.StatusCode, b)
	}
	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &out, nil
}

func (c *Client) doNoContent(method, path string) error {
	return noContent(c.do(method, path, nil))
}

// noContent is the error of a request whose answer has nothing to decode.
func noContent(resp *http.Response, err error) error {
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return httpError(resp.StatusCode, b)
	}
	return nil
}

// ErrReauthRequired is the API asking the person to confirm it is them
// (Reauth) before it does what was asked.
var ErrReauthRequired = errors.New("confirm it's you first: run meshploy auth confirm, then try again")

// httpError is the error of an answer that failed with status and body b.
func httpError(status int, b []byte) error {
	var problem struct{ Title string }
	// The title is handler.ReauthRequiredTitle, which this module cannot import.
	if status == http.StatusForbidden && json.Unmarshal(b, &problem) == nil && problem.Title == "Reauthentication required" {
		return ErrReauthRequired
	}
	return &StatusError{status, string(b)}
}

func ErrNotFound(resource, ref string) error {
	return fmt.Errorf("%s %q not found", resource, ref)
}

// ── Auth ──────────────────────────────────────────────────────────────────────

type LoginInput struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type LoginOutput struct {
	Token        string `json:"token"`
	TOTPRequired bool   `json:"totp_required"`
	MFAToken     string `json:"mfa_token"`
}

type completeTOTPInput struct {
	MFAToken string `json:"mfa_token"`
	Code     string `json:"code"`
}

type tokenBody2 struct {
	Token string `json:"token"`
}

func (c *Client) Login(email, password string) (LoginOutput, error) {
	resp, err := c.do("POST", "/api/v1/auth/login", LoginInput{Email: email, Password: password})
	if err != nil {
		return LoginOutput{}, err
	}
	return decode[LoginOutput](resp)
}

func (c *Client) CompleteTOTPLogin(mfaToken, code string) (string, error) {
	resp, err := c.do("POST", "/api/v1/auth/totp", completeTOTPInput{MFAToken: mfaToken, Code: code})
	if err != nil {
		return "", err
	}
	out, err := decode[tokenBody2](resp)
	return out.Token, err
}

// ── Nodes ─────────────────────────────────────────────────────────────────────

type Node struct {
	ID          string `json:"id"`
	Name        string `json:"name"`         // its hostname, also its name in the cluster
	DisplayName string `json:"display_name"` // the name given in the console, if any
	TailscaleIP string `json:"tailscale_ip"`
	Status      string `json:"status"`
	K3sRole     string `json:"k3s_role"`
	MeshRole    string `json:"mesh_role"`
	HeadscaleID string `json:"headscale_id"`
	OS          string `json:"os,omitempty"`       // "phone", "darwin", "windows"; empty is Linux
	OwnerID     string `json:"owner_id,omitempty"` // the person it acts as on the mesh
	// RemovalRequestedAt is set while it is leaving the mesh.
	RemovalRequestedAt *string `json:"removal_requested_at,omitempty"`
	// PublicIP is set on the gateway, the one node the internet reaches.
	PublicIP  string `json:"public_ip"`
	CreatedAt string `json:"created_at"`
}

// GatewayPublicIP is the address a hostname's A record points at, or "" when
// the gateway has not recorded one.
func (c *Client) GatewayPublicIP(orgID string) string {
	nodes, err := c.ListNodes(orgID)
	if err != nil {
		return ""
	}
	for _, n := range nodes {
		if n.K3sRole == "server" {
			return n.PublicIP
		}
	}
	return ""
}

func (c *Client) ListNodes(orgID string) ([]Node, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/nodes", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]Node](resp)
}

// Label is what the node is called: its given name, else its hostname.
func (n Node) Label() string {
	if n.DisplayName != "" {
		return n.DisplayName
	}
	return n.Name
}

// RenameNode gives a node a new readable name, here and on the mesh.
func (c *Client) RenameNode(orgID, nodeID, name string) (*Node, error) {
	resp, err := c.do("PATCH", "/api/v1/orgs/"+orgID+"/nodes/"+nodeID, map[string]string{"display_name": name})
	if err != nil {
		return nil, err
	}
	return decodePtr[Node](resp)
}

// NodeRemoval reports whether a node removal finished. One that is waiting
// for Headscale finishes in the background.
type NodeRemoval struct {
	Removed bool   `json:"removed"`
	Error   string `json:"error,omitempty"`
}

func (c *Client) DeleteNode(orgID, nodeID string) (*NodeRemoval, error) {
	resp, err := c.do("DELETE", "/api/v1/orgs/"+orgID+"/nodes/"+nodeID, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		return nil, httpError(resp.StatusCode, b)
	}
	if resp.StatusCode == http.StatusNoContent {
		return &NodeRemoval{Removed: true}, nil // an older server
	}
	var r NodeRemoval
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	return &r, nil
}

type K3sJoinToken struct {
	Token     string `json:"token"`
	ServerURL string `json:"server_url"`
}

// Cluster-credential endpoints are org-scoped and admin-only - they hand out
// credentials that let a machine join the mesh and the k3s cluster.

func (c *Client) GetK3sJoinToken(orgID string) (K3sJoinToken, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/cluster/join-token", nil)
	if err != nil {
		return K3sJoinToken{}, err
	}
	return decode[K3sJoinToken](resp)
}

type HeadscalePreAuthKey struct {
	Key          string `json:"key"`
	HeadscaleURL string `json:"headscale_url"`
}

func (c *Client) GetHeadscalePreAuthKey(orgID string) (HeadscalePreAuthKey, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/cluster/headscale-preauth-key", nil)
	if err != nil {
		return HeadscalePreAuthKey{}, err
	}
	return decode[HeadscalePreAuthKey](resp)
}

func (c *Client) CreateHeadscalePreAuthKey(orgID string) (HeadscalePreAuthKey, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/cluster/headscale-preauth-key", nil)
	if err != nil {
		return HeadscalePreAuthKey{}, err
	}
	return decode[HeadscalePreAuthKey](resp)
}

// ── Org ───────────────────────────────────────────────────────────────────────

type Org struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

func (c *Client) ListOrgs() ([]Org, error) {
	resp, err := c.do("GET", "/api/v1/orgs", nil)
	if err != nil {
		return nil, err
	}
	return decode[[]Org](resp)
}

// ── Registration token ────────────────────────────────────────────────────────

type tokenBody struct {
	Token string `json:"token"`
}

func (c *Client) GetRegistrationToken(orgID string) (string, error) {
	resp, err := c.do("GET", "/api/v1/orgs/"+orgID+"/node-registration-token", nil)
	if err != nil {
		return "", err
	}
	out, err := decode[tokenBody](resp)
	return out.Token, err
}

func (c *Client) RotateRegistrationToken(orgID string) (string, error) {
	resp, err := c.do("POST", "/api/v1/orgs/"+orgID+"/node-registration-token", nil)
	if err != nil {
		return "", err
	}
	out, err := decode[tokenBody](resp)
	return out.Token, err
}
