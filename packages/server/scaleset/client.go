// Package scaleset talks to GitHub's runner scale set service: the protocol
// actions-runner-controller uses to learn how many runners a pool needs and
// to register each one with a single-use config.
//
// Ported in part from github.com/actions/scaleset (MIT, Copyright GitHub,
// Inc.; see LICENSE-scaleset in this folder), keeping only what Meshploy uses:
// the registration handshake, scale sets, message sessions and just-in-time
// runner configs. It is not a dependency because that module needs a newer Go
// than Meshploy builds with, and brings Docker and a CLI through its module
// graph.
package scaleset

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// The Actions service's paths, relative to the URL the registration
// handshake gives.
const (
	scaleSetPath   = "_apis/runtime/runnerscalesets"
	runnerPath     = "_apis/distributedtask/pools/0/agents"
	runnerGroupAPI = "_apis/runtime/runnergroups/"
	apiVersion     = "6.0-preview"
)

// maxCapacityHeader carries a pool's maximum on every poll, so GitHub assigns
// it no more jobs than it can run.
const maxCapacityHeader = "X-ScaleSetMaxCapacity"

// PollTimeout bounds one long poll. GitHub holds a poll about 50 seconds; the
// margin lets it hold longer, and a stuck connection fails here instead.
const PollTimeout = 2 * time.Minute

// Scope is where runners register: an organisation, or one repository of it.
type Scope struct {
	Owner string
	Repo  string // empty for the organisation
}

// String is the scope as GitHub's runner registration names it.
func (s Scope) String() string {
	if s.Repo == "" {
		return s.Owner
	}
	return s.Owner + "/" + s.Repo
}

func (s Scope) configURL() string {
	return "https://github.com/" + s.String()
}

func (s Scope) registrationTokenPath() string {
	if s.Repo == "" {
		return "/orgs/" + url.PathEscape(s.Owner) + "/actions/runners/registration-token"
	}
	return "/repos/" + url.PathEscape(s.Owner) + "/" + url.PathEscape(s.Repo) + "/actions/runners/registration-token"
}

// TokenSource gives a GitHub App installation access token for the scope's
// owner; the caller mints and caches it.
type TokenSource func(ctx context.Context) (string, error)

// Client is one scope's connection to the Actions service.
type Client struct {
	scope   Scope
	token   TokenSource
	http    *http.Client
	apiBase string // https://api.github.com, overridden in tests

	mu    sync.Mutex
	admin adminToken
}

type adminToken struct {
	token     string
	url       string
	expiresAt time.Time
}

// New makes a client for scope. httpClient may be nil.
func New(scope Scope, token TokenSource, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{scope: scope, token: token, http: httpClient, apiBase: "https://api.github.com"}
}

// Error is an answer from GitHub other than the one expected.
type Error struct {
	Status int
	Body   string
	Op     string
}

func (e *Error) Error() string {
	body := strings.TrimSpace(e.Body)
	if len(body) > 300 {
		body = body[:300] + "..."
	}
	return fmt.Sprintf("%s: GitHub answered %d %s", e.Op, e.Status, body)
}

// ErrSessionConflict is a scale set another listener already holds a session
// for.
var ErrSessionConflict = errors.New("another listener holds this scale set's session")

// errQueueTokenExpired is a session whose queue token has run out.
var errQueueTokenExpired = errors.New("message queue token expired")

func readError(op string, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return &Error{Status: resp.StatusCode, Body: string(b), Op: op}
}

// adminConnection gives the Actions service's URL and an admin token,
// refreshed a minute before it expires: an installation token buys a runner
// registration token, which the registration handshake trades for both.
func (c *Client) adminConnection(ctx context.Context) (adminToken, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.admin.token != "" && time.Now().Add(time.Minute).Before(c.admin.expiresAt) {
		return c.admin, nil
	}
	inst, err := c.token(ctx)
	if err != nil {
		return adminToken{}, fmt.Errorf("installation token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+c.scope.registrationTokenPath(), nil)
	if err != nil {
		return adminToken{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+inst)
	resp, err := c.http.Do(req)
	if err != nil {
		return adminToken{}, fmt.Errorf("registration token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return adminToken{}, readError("registration token", resp)
	}
	var rt struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rt); err != nil || rt.Token == "" {
		return adminToken{}, errors.New("registration token: no token in GitHub's answer")
	}

	body, _ := json.Marshal(map[string]string{"url": c.scope.configURL(), "runner_event": "register"})
	conn, err := c.registerHandshake(ctx, rt.Token, body)
	if err != nil {
		return adminToken{}, err
	}
	c.admin = conn
	return conn, nil
}

// registerHandshake trades a registration token for the Actions service's URL
// and an admin token. A token just minted is not always accepted at once, so
// a 401 or 403 is tried again a few times.
func (c *Client) registerHandshake(ctx context.Context, regToken string, body []byte) (adminToken, error) {
	var last error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return adminToken{}, ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBase+"/actions/runner-registration", bytes.NewReader(body))
		if err != nil {
			return adminToken{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "RemoteAuth "+regToken)
		resp, err := c.http.Do(req)
		if err != nil {
			last = err
			continue
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			last = readError("runner registration", resp)
			resp.Body.Close()
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			err := readError("runner registration", resp)
			resp.Body.Close()
			return adminToken{}, err
		}
		var conn struct {
			URL   string `json:"url"`
			Token string `json:"token"`
		}
		err = json.NewDecoder(resp.Body).Decode(&conn)
		resp.Body.Close()
		if err != nil || conn.URL == "" || conn.Token == "" {
			return adminToken{}, errors.New("runner registration: no service URL or token in GitHub's answer")
		}
		exp, err := tokenExpiry(conn.Token)
		if err != nil {
			return adminToken{}, fmt.Errorf("runner registration: %w", err)
		}
		return adminToken{token: conn.Token, url: conn.URL, expiresAt: exp}, nil
	}
	return adminToken{}, last
}

// tokenExpiry reads a JWT's expiry without verifying it: the token is GitHub's
// to check, and the client only needs to know when to fetch another.
func tokenExpiry(token string) (time.Time, error) {
	var claims jwt.RegisteredClaims
	if _, _, err := jwt.NewParser().ParseUnverified(token, &claims); err != nil {
		return time.Time{}, fmt.Errorf("read admin token: %w", err)
	}
	if claims.ExpiresAt == nil {
		return time.Time{}, errors.New("admin token has no expiry")
	}
	return claims.ExpiresAt.Time, nil
}

// serviceURL joins the service's base URL, a path and a query, with the API
// version GitHub expects.
func serviceURL(base, path string, query url.Values) string {
	u := strings.TrimRight(base, "/") + "/" + strings.TrimLeft(path, "/")
	q := url.Values{}
	for k, v := range query {
		q[k] = v
	}
	if q.Get("api-version") == "" {
		q.Set("api-version", apiVersion)
	}
	return u + "?" + q.Encode()
}

// service sends a request to the Actions service with the admin token and
// decodes a JSON answer into out (when out is not nil).
func (c *Client) service(ctx context.Context, op, method, path string, query url.Values, in any, want int, out any) error {
	admin, err := c.adminConnection(ctx)
	if err != nil {
		return err
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, serviceURL(admin.url, path, query), body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+admin.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		return readError(op, resp)
	}
	if out == nil {
		return nil
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	// The service sometimes starts its JSON with a byte order mark.
	return json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), out)
}

// DefaultRunnerGroup is the id of the scope's default runner group, the one
// every repository of an organisation may use unless its owner says
// otherwise.
func (c *Client) DefaultRunnerGroup(ctx context.Context) (int, error) {
	var list struct {
		Count int           `json:"count"`
		Value []RunnerGroup `json:"value"`
	}
	if err := c.service(ctx, "runner group", http.MethodGet, runnerGroupAPI, url.Values{"groupName": {"Default"}}, nil, http.StatusOK, &list); err != nil {
		return 0, err
	}
	if len(list.Value) != 1 {
		return 0, fmt.Errorf("runner group: expected one named Default, GitHub listed %d", len(list.Value))
	}
	return list.Value[0].ID, nil
}

// ScaleSet finds the scale set named name in a runner group, or nil.
func (c *Client) ScaleSet(ctx context.Context, groupID int, name string) (*ScaleSet, error) {
	var list struct {
		Count int        `json:"count"`
		Value []ScaleSet `json:"value"`
	}
	q := url.Values{"runnerGroupId": {strconv.Itoa(groupID)}, "name": {name}}
	if err := c.service(ctx, "find scale set", http.MethodGet, scaleSetPath, q, nil, http.StatusOK, &list); err != nil {
		return nil, err
	}
	switch len(list.Value) {
	case 0:
		return nil, nil
	case 1:
		return &list.Value[0], nil
	default:
		return nil, fmt.Errorf("find scale set: GitHub listed %d named %q", len(list.Value), name)
	}
}

// CreateScaleSet registers a scale set. Its name is also the label workflows
// ask for (runs-on), unless labels are given.
func (c *Client) CreateScaleSet(ctx context.Context, s ScaleSet) (*ScaleSet, error) {
	if len(s.Labels) == 0 {
		if s.Name == "" {
			return nil, errors.New("create scale set: a name is needed")
		}
		s.Labels = []Label{{Name: s.Name}}
	}
	for i := range s.Labels {
		if s.Labels[i].Type == "" {
			s.Labels[i].Type = "System"
		}
	}
	var out ScaleSet
	if err := c.service(ctx, "create scale set", http.MethodPost, scaleSetPath, nil, s, http.StatusOK, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteScaleSet removes a scale set from GitHub.
func (c *Client) DeleteScaleSet(ctx context.Context, id int) error {
	return c.service(ctx, "delete scale set", http.MethodDelete, fmt.Sprintf("%s/%d", scaleSetPath, id), nil, nil, http.StatusNoContent, nil)
}

// JITConfig mints a single-use config that registers one runner named name in
// the scale set. The encoded config is the runner's only credential.
func (c *Client) JITConfig(ctx context.Context, scaleSetID int, name, workFolder string) (*JITConfig, error) {
	in := map[string]string{"name": name, "workFolder": workFolder}
	var out JITConfig
	if err := c.service(ctx, "runner config", http.MethodPost, fmt.Sprintf("%s/%d/generatejitconfig", scaleSetPath, scaleSetID), nil, in, http.StatusOK, &out); err != nil {
		return nil, err
	}
	if out.Encoded == "" {
		return nil, errors.New("runner config: GitHub gave an empty config")
	}
	return &out, nil
}

// RemoveRunner unregisters a runner, one that died before taking its job say.
func (c *Client) RemoveRunner(ctx context.Context, runnerID int64) error {
	return c.service(ctx, "remove runner", http.MethodDelete, fmt.Sprintf("%s/%d", runnerPath, runnerID), nil, nil, http.StatusNoContent, nil)
}
