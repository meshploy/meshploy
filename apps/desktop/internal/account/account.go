// Package account signs the app in to a Meshploy account (Meshploy Cloud, at
// app.meshploy.com) and lists the workspaces the account reaches.
//
// The account plane is an OAuth server for apps: the app registers itself as
// a public client, sends the person to approve it in their browser, and takes
// the answer on a loopback address of this machine (RFC 8252), proving with
// PKCE that it is the app that asked. No password passes through the app.
// What it gets opens the account's /mcp, where list_workspaces answers.
package account

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultURL is Meshploy Cloud's account plane.
const DefaultURL = "https://app.meshploy.com"

// callbackPath is where the browser brings the answer back to.
const callbackPath = "/callback"

// Wait is how long a person has to approve in the browser.
const Wait = 10 * time.Minute

var httpClient = &http.Client{Timeout: 60 * time.Second}

// Client is the app as the account plane registered it. A loopback redirect
// is registered with its port, so the app keeps both and listens on the same
// port the next time, registering again only when the port is taken.
type Client struct {
	ID       string `json:"client_id"`
	Redirect string `json:"redirect_uri"`
}

// Tokens are what an approval gives.
type Tokens struct {
	Access  string    `json:"access_token"`
	Refresh string    `json:"refresh_token"`
	Expires time.Time `json:"expires"`
}

// ErrDenied is an approval refused in the browser.
var ErrDenied = errors.New("the sign-in was refused in the browser")

// ErrSignedOut is an account whose tokens no longer open it: disconnected on
// the account's page, or expired. The person signs in again.
var ErrSignedOut = errors.New("this account's sign-in ended; sign in again")

// Approval is a sign-in waiting in the browser.
type Approval struct {
	// URL is the page the person approves on.
	URL    string
	Client Client

	base, verifier, state string
	ln                    net.Listener
	got                   chan result
}

type result struct {
	code string
	err  error
}

// Begin starts a sign-in: it listens on this machine for the browser's
// answer, registering the app first when it has no client that fits, and
// returns the page to open. Finish waits for the answer.
func Begin(ctx context.Context, base, name string, have Client) (*Approval, error) {
	base = strings.TrimRight(base, "/")
	ln, c, err := listen(ctx, base, name, have)
	if err != nil {
		return nil, err
	}
	verifier, state := random(32), random(16)
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {c.ID},
		"redirect_uri":          {c.Redirect},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"state":                 {state},
		"scope":                 {"mcp"},
	}
	a := &Approval{URL: base + "/oauth/authorize?" + q.Encode(), Client: c, base: base,
		verifier: verifier, state: state, ln: ln, got: make(chan result, 1)}
	go a.serve()
	return a, nil
}

// listen binds the port have's redirect names, or a new one with a client
// registered for it.
func listen(ctx context.Context, base, name string, have Client) (net.Listener, Client, error) {
	if u, err := url.Parse(have.Redirect); err == nil && have.ID != "" && u.Port() != "" {
		if ln, err := net.Listen("tcp", "127.0.0.1:"+u.Port()); err == nil {
			return ln, have, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, Client{}, fmt.Errorf("listen for the browser's answer: %w", err)
	}
	redirect := fmt.Sprintf("http://127.0.0.1:%d%s", ln.Addr().(*net.TCPAddr).Port, callbackPath)
	c, err := Register(ctx, base, name, redirect)
	if err != nil {
		ln.Close()
		return nil, Client{}, err
	}
	return ln, c, nil
}

// Register records the app with the account plane as a public client that
// answers on redirect.
func Register(ctx context.Context, base, name, redirect string) (Client, error) {
	body, _ := json.Marshal(map[string]any{
		"client_name":                name,
		"redirect_uris":              []string{redirect},
		"token_endpoint_auth_method": "none",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/agent-apps/register", bytes.NewReader(body))
	if err != nil {
		return Client{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		ClientID string `json:"client_id"`
	}
	if err := do(req, &out); err != nil {
		return Client{}, fmt.Errorf("register the app with %s: %w", base, err)
	}
	return Client{ID: out.ClientID, Redirect: redirect}, nil
}

// serve takes the browser's one answer.
func (a *Approval) serve() {
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != callbackPath {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		var res result
		switch {
		case q.Get("state") != a.state:
			// Not the answer to this sign-in: ignore it, and keep waiting.
			http.Error(w, "This answer is not for the sign-in the Meshploy app started.", http.StatusBadRequest)
			return
		case q.Get("error") == "access_denied":
			res.err = ErrDenied
		case q.Get("error") != "":
			res.err = fmt.Errorf("the account plane answered %s", q.Get("error"))
		case q.Get("code") == "":
			res.err = errors.New("the account plane answered without a code")
		default:
			res.code = q.Get("code")
		}
		page(w, res.err)
		select {
		case a.got <- res:
		default:
		}
	})
	_ = srv.Serve(a.ln)
}

// Finish waits for the approval and trades it for tokens. It stops listening
// whatever happens.
func (a *Approval) Finish(ctx context.Context) (Tokens, error) {
	defer a.ln.Close()
	ctx, cancel := context.WithTimeout(ctx, Wait)
	defer cancel()
	select {
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return Tokens{}, errors.New("the sign-in was not approved in time; sign in again")
		}
		return Tokens{}, ctx.Err()
	case res := <-a.got:
		if res.err != nil {
			return Tokens{}, res.err
		}
		return token(ctx, a.base, url.Values{
			"grant_type":    {"authorization_code"},
			"client_id":     {a.Client.ID},
			"code":          {res.code},
			"redirect_uri":  {a.Client.Redirect},
			"code_verifier": {a.verifier},
		})
	}
}

// Close stops waiting for an approval that Finish will not be called for.
func (a *Approval) Close() { a.ln.Close() }

// Refresh trades a refresh token for new tokens.
func Refresh(ctx context.Context, base string, c Client, refresh string) (Tokens, error) {
	t, err := token(ctx, strings.TrimRight(base, "/"), url.Values{
		"grant_type": {"refresh_token"}, "client_id": {c.ID}, "refresh_token": {refresh},
	})
	var oe *oauthError
	if errors.As(err, &oe) && (oe.Code == "invalid_grant" || oe.Code == "invalid_client") {
		return Tokens{}, ErrSignedOut
	}
	return t, err
}

func token(ctx context.Context, base string, form url.Values) (Tokens, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/agent-apps/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var out struct {
		Access    string `json:"access_token"`
		Refresh   string `json:"refresh_token"`
		ExpiresIn int    `json:"expires_in"`
	}
	if err := do(req, &out); err != nil {
		return Tokens{}, err
	}
	if out.Access == "" {
		return Tokens{}, errors.New("the account plane gave no token")
	}
	return Tokens{Access: out.Access, Refresh: out.Refresh,
		Expires: time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)}, nil
}

// Workspace is one workspace the account reaches: a Cloud workspace, or an
// organisation on a self-hosted server linked to the account.
type Workspace struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Server     string `json:"server"`
	ConsoleURL string `json:"console_url,omitempty"`
	Connected  bool   `json:"connected"`
	Note       string `json:"note,omitempty"`
}

// Me is who an account is.
type Me struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

// WhoAmI asks the account who it is. An account plane too old to say
// answers with an error.
func WhoAmI(ctx context.Context, base, access string) (Me, error) {
	text, err := CallTool(ctx, base, access, "whoami", map[string]any{})
	if err != nil {
		return Me{}, err
	}
	var me Me
	if err := json.Unmarshal([]byte(text), &me); err != nil || me.ID == "" {
		return Me{}, errors.New("the account did not say who it is")
	}
	return me, nil
}

// Workspaces asks the account's /mcp for its workspaces.
func Workspaces(ctx context.Context, base, access string) ([]Workspace, error) {
	text, err := CallTool(ctx, base, access, "list_workspaces", map[string]any{})
	if err != nil {
		return nil, err
	}
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "[") {
		// "No workspaces yet", in words.
		return []Workspace{}, nil
	}
	var out []Workspace
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return nil, fmt.Errorf("read the account's workspaces: %w", err)
	}
	return out, nil
}

// Space is one of the account's spaces on Meshploy's shared servers.
type Space struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	Status  string `json:"status"`
	Plan    string `json:"plan"`
	// Joinable is whether a computer can join it now; Note says why not.
	Joinable bool   `json:"joinable"`
	Note     string `json:"note,omitempty"`
}

// Spaces asks the account's /mcp for its spaces on shared servers.
func Spaces(ctx context.Context, base, access string) ([]Space, error) {
	text, err := CallTool(ctx, base, access, "list_spaces", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out []Space
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return nil, fmt.Errorf("read the account's spaces: %w", err)
	}
	return out, nil
}

// Join is what a computer joins a space's network with: a single-use token,
// good for a few minutes, and where it is used.
type Join struct {
	Token        string `json:"token"`
	APIURL       string `json:"api_url"`
	HeadscaleURL string `json:"headscale_url"`
}

// JoinSpace asks the account for a token to join this computer, called
// label, to one of its spaces on shared servers. A space whose limits leave
// no room answers with the reason as the error.
func JoinSpace(ctx context.Context, base, access, space, label string) (Join, error) {
	text, err := CallTool(ctx, base, access, "join_space", map[string]any{"space": space, "label": label})
	if err != nil {
		return Join{}, err
	}
	var j Join
	if err := json.Unmarshal([]byte(text), &j); err != nil || j.Token == "" || j.APIURL == "" {
		return Join{}, errors.New("the account did not give a token to join with")
	}
	return j, nil
}

// CallTool calls one tool on the account's /mcp, which keeps no session, and
// returns its text. A tool that fails answers with its message as the error.
func CallTool(ctx context.Context, base, access, name string, args map[string]any) (string, error) {
	base = strings.TrimRight(base, "/")
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": name, "arguments": args},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/mcp", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+access)
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode == http.StatusUnauthorized {
		return "", ErrSignedOut
	}
	if resp.StatusCode/100 != 2 {
		return "", fmt.Errorf("the account answered %s", resp.Status)
	}
	// An answer comes as JSON or as one server-sent event carrying it.
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		for _, line := range strings.Split(string(raw), "\n") {
			if d, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "data:"); ok {
				raw = []byte(strings.TrimSpace(d))
			}
		}
	}
	var rpc struct {
		Result *struct {
			Content []struct {
				Type, Text string
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpc); err != nil {
		return "", fmt.Errorf("read the account's answer: %w", err)
	}
	if rpc.Error != nil {
		return "", errors.New(rpc.Error.Message)
	}
	if rpc.Result == nil {
		return "", errors.New("the account gave no answer")
	}
	var b strings.Builder
	for _, c := range rpc.Result.Content {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	if rpc.Result.IsError {
		return "", errors.New(b.String())
	}
	return b.String(), nil
}

type oauthError struct {
	Code, Description string
}

func (e *oauthError) Error() string {
	if e.Description != "" {
		return e.Description
	}
	return e.Code
}

// do sends req and reads its JSON answer, or the OAuth error it gives.
func do(req *http.Request, into any) error {
	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return &oauthError{Code: e.Error, Description: e.Description}
		}
		return fmt.Errorf("answered %s", resp.Status)
	}
	return json.Unmarshal(raw, into)
}

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// page is what the browser shows after answering: the person goes back to
// the app.
func page(w http.ResponseWriter, err error) {
	title, line := "Signed in", "You can close this tab and go back to the Meshploy app."
	if err != nil {
		title, line = "Not signed in", err.Error()+". Go back to the Meshploy app to try again."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>%[1]s</title>
<body style="background:#0b0f0d;color:#e7ece9;font:16px/1.5 system-ui,sans-serif;display:grid;place-items:center;height:100vh;margin:0">
<div style="max-width:28rem;padding:2rem"><h1 style="font-size:1.25rem;margin:0 0 .5rem">%[1]s</h1><p style="margin:0;color:#9aa7a0">%[2]s</p></div>`,
		html.EscapeString(title), html.EscapeString(line))
}
