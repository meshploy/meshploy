package proxy

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/proxy/cache"
	"github.com/meshploy/packages/proxy/meshgate"
	"gorm.io/gorm"
)

type Handler struct {
	cache *cache.Cache
	// mesh decides who on the mesh opens an internal route; nil serves them
	// to anyone who reaches them, as a proxy built without it does.
	mesh *meshgate.Gate
	// pages is where the edge's own pages find whose brand to show, and
	// whether a service that does not answer was stopped; nil shows
	// Meshploy's brand and says only that it does not answer.
	pages Pages
	// limits holds back requests to services that take only so many at once.
	limits limiter
	// stopped stands in for the database's answer in tests.
	stopped func(ctx context.Context, serviceID uuid.UUID) bool
}

// CheckInternal has internal routes answer only the callers mesh allows.
func (h *Handler) CheckInternal(mesh *meshgate.Gate) { h.mesh = mesh }

// Pages is what the edge's own pages ask: whose brand a host shows (by its
// route's organisation, or by the domain it sits under when it has none) and
// whether a service was stopped on purpose.
type Pages interface {
	BrandName(ctx context.Context, host string, orgID uuid.UUID) string
	Stopped(ctx context.Context, serviceID uuid.UUID) bool
}

// Brand has the edge's own pages ask the database, as a proxy beside it does.
func (h *Handler) Brand(gdb *gorm.DB) { h.pages = dbPages{gdb} }

// AnswerPages has the edge's own pages ask p.
func (h *Handler) AnswerPages(p Pages) { h.pages = p }

// dbPages answers from the database.
type dbPages struct{ db *gorm.DB }

func (d dbPages) BrandName(ctx context.Context, host string, orgID uuid.UUID) string {
	if orgID != uuid.Nil {
		return db.BrandOf(ctx, d.db, orgID).Name
	}
	return db.BrandForHost(ctx, d.db, host).Name
}

func (d dbPages) Stopped(ctx context.Context, serviceID uuid.UUID) bool {
	var status db.ServiceStatus
	if d.db.WithContext(ctx).Model(&db.Service{}).Where("id = ?", serviceID).Pluck("status", &status).Error != nil {
		return false
	}
	return status == db.ServiceStopped
}

// brandName is the name the edge's own pages are signed with, escaped for them.
func (h *Handler) brandName(ctx context.Context, host string, orgID uuid.UUID) string {
	name := db.DefaultBrand.Name
	if h.pages != nil {
		if n := h.pages.BrandName(ctx, host, orgID); n != "" {
			name = n
		}
	}
	return html.EscapeString(name)
}

// UnroutedHeader marks the proxy's answer for a hostname no route serves. The
// edge's Caddyfile names it too.
const UnroutedHeader = "X-Meshploy-Unrouted"

func NewHandler(c *cache.Cache) *Handler {
	return &Handler{cache: c}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	forgetVisitorIdentity(r.Header)
	hostname := r.Host
	// Strip port if present (e.g. "app.domain.com:443" → "app.domain.com")
	if i := strings.IndexByte(hostname, ':'); i != -1 {
		hostname = hostname[:i]
	}

	reqPath := r.URL.Path
	if reqPath == "" {
		reqPath = "/"
	}

	entry, ok := h.cache.Get(hostname, reqPath)
	if !ok {
		// A hostname the platform being migrated from still serves goes to
		// its edge, as it arrived: the Host kept, and the X-Forwarded-Proto
		// Caddy set, so that edge serves it rather than redirecting to HTTPS.
		if upstream, found := h.cache.FallbackFor(hostname); found {
			h.forwardToFallback(w, r, hostname, upstream)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// Tells the edge this 404 is the proxy's, not a route's.
		w.Header().Set(UnroutedHeader, "1")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, notFoundPage, h.brandName(r.Context(), hostname, uuid.Nil), html.EscapeString(hostname))
		return
	}

	if entry.Internal && h.mesh != nil {
		v := h.mesh.Check(visitor(r), meshgate.Target{RouteID: entry.RouteID, ServiceID: entry.ServiceID,
			ProjectID: entry.ProjectID, OrgID: entry.OrgID})
		if !v.Allowed {
			log.Printf("proxy: %s refused to %s (%s): %s", hostname, visitor(r), v.Machine, v.Reason)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, notSharedPage, h.brandName(r.Context(), hostname, entry.OrgID), html.EscapeString(hostname))
			return
		}
	}

	if runGates(w, r, Target{Host: hostname, RouteID: entry.RouteID, ServiceID: entry.ServiceID,
		ProjectID: entry.ProjectID, OrgID: entry.OrgID}) {
		return
	}

	// Redirect target - respond immediately without proxying.
	if entry.RedirectHostname != "" {
		code := entry.RedirectCode
		if code == 0 {
			code = http.StatusMovedPermanently
		}
		location := "https://" + entry.RedirectHostname + r.URL.RequestURI()
		http.Redirect(w, r, location, code)
		return
	}

	// Strip the matched path prefix before forwarding when requested.
	if entry.StripPath && entry.Path != "/" {
		stripped := strings.TrimPrefix(reqPath, entry.Path)
		if stripped == "" {
			stripped = "/"
		}
		r.URL.Path = stripped
		if r.URL.RawPath != "" {
			r.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, entry.Path)
		}
	}

	if entry.Limit != nil && entry.ServiceID != uuid.Nil {
		leave, ok := h.limits.enter(r.Context(), entry.ServiceID, *entry.Limit)
		if !ok {
			h.busy(w, r, hostname, entry)
			return
		}
		defer leave()
	}

	scheme := "http"
	if entry.TargetTLS {
		scheme = "https"
	}
	target, _ := url.Parse(fmt.Sprintf("%s://%s:%d", scheme, entry.TargetIP, entry.TargetPort))
	proxy := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) { forwardedRequest(pr, target) }}
	if entry.SharedFrom != "" {
		// A share's machine is a laptop that sleeps: a visitor learns that
		// in seconds, not after the usual dial timeout.
		proxy.Transport = shareTransport
	}
	if entry.TargetTLS {
		// The target is named by address, so its certificate has no name to be
		// verified against - it is typically self-signed, on this machine's
		// loopback or across the mesh, both of which are already private. TLS
		// here is for the target's sake, because it speaks nothing else.
		proxy.Transport = tlsBackendTransport
	}

	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("proxy: %s → %s error: %v", hostname, target.Host, err)
		h.unavailable(w, r, hostname, entry)
	}

	proxy.ServeHTTP(w, r)
}

// unavailable answers a request its target did not take. A browser gets a
// page saying whether the service was stopped on purpose or is not answering,
// which is what someone opening the address wants to know; every other caller
// gets the JSON it always has, except for a share, which is never a 502.
func (h *Handler) unavailable(w http.ResponseWriter, r *http.Request, hostname string, entry cache.TargetEntry) {
	serviceID, orgID := entry.ServiceID, entry.OrgID
	if entry.SharedFrom != "" && !strings.Contains(r.Header.Get("Accept"), "text/html") {
		// A script polling a share learns the same as a browser: whose
		// machine it is, and that it is not answering, not a bad gateway.
		b, _ := json.Marshal(map[string]string{"error": "not answering", "shared_from": entry.SharedFrom})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write(b)
		return
	}
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Error(w, `{"error":"upstream unavailable"}`, http.StatusBadGateway)
		return
	}
	code, title, text := http.StatusBadGateway, "Not answering",
		"It is not answering right now. If it was just deployed or restarted, it is starting: try again in a moment."
	if entry.SharedFrom != "" {
		// A share is on someone's own machine, which may be asleep, offline
		// or no longer running what was shared: whose it is, not a 502.
		code, title = http.StatusServiceUnavailable, "Not answering"
		text = "This is shared from " + html.EscapeString(entry.SharedFrom) + ", which is not answering right now: " +
			"the computer may be asleep or offline, or what it shares is not running. It answers again once it is."
	} else if h.serviceStopped(r.Context(), serviceID) {
		code, title, text = http.StatusServiceUnavailable, "Stopped",
			"It has been stopped by whoever runs it, and answers again once it is started."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	fmt.Fprintf(w, unavailablePage, h.brandName(r.Context(), hostname, orgID), html.EscapeString(hostname), code, title, text)
}

// serviceStopped reports whether a service was stopped on purpose.
func (h *Handler) serviceStopped(ctx context.Context, serviceID uuid.UUID) bool {
	if serviceID == uuid.Nil {
		return false
	}
	if h.stopped != nil {
		return h.stopped(ctx, serviceID)
	}
	if h.pages == nil {
		return false
	}
	return h.pages.Stopped(ctx, serviceID)
}

// forwardToFallback hands a request to the old platform's edge.
func (h *Handler) forwardToFallback(w http.ResponseWriter, r *http.Request, hostname, upstream string) {
	target := &url.URL{Scheme: "http", Host: upstream}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) { forwardedRequest(pr, target) },
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("proxy: %s → old edge %s error: %v", hostname, upstream, err)
			http.Error(w, `{"error":"upstream unavailable"}`, http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}

// forwardedRequest is what a workload, or the old edge, is handed: the
// request as the visitor sent it, its Host kept for host-aware upstreams, and
// who the visitor was, the way Traefik told an app moved from Dokploy -
// X-Forwarded-For and X-Real-Ip both the visitor. Caddy, in front, set
// X-Forwarded-For to the visitor alone; the default director added Caddy's
// loopback address to it and set no X-Real-Ip, so an app that logs or limits
// by address saw one address for everyone. The old edge trusts this hop's
// forwarded headers, so it keeps X-Real-Ip rather than naming the proxy.
func forwardedRequest(pr *httputil.ProxyRequest, target *url.URL) {
	pr.SetURL(target)
	pr.Out.Host = pr.In.Host
	client := visitor(pr.In)
	pr.Out.Header.Set("X-Forwarded-For", client)
	pr.Out.Header.Set("X-Real-Ip", client)
	pr.Out.Header.Set("X-Forwarded-Host", pr.In.Host)
	proto := pr.In.Header.Get("X-Forwarded-Proto")
	if proto == "" {
		proto = "http"
	}
	pr.Out.Header.Set("X-Forwarded-Proto", proto)
}

// Headers naming who a visitor is signed in as are set only by a gate that
// let the visitor through. Whatever a request arrives with is dropped before
// any gate runs, so an app that trusts them is never handed an identity the
// visitor wrote: behind no gate it gets none and can refuse the request.
const (
	visitorEmailHeader  = "X-Meshploy-Email"
	visitorHeaderPrefix = "X-Meshploy-User-"
)

func forgetVisitorIdentity(h http.Header) {
	for k := range h {
		k = http.CanonicalHeaderKey(k)
		if k == visitorEmailHeader || strings.HasPrefix(k, visitorHeaderPrefix) {
			h.Del(k)
		}
	}
}

// visitor is who sent the request. Caddy, on this machine's loopback, says who
// in X-Forwarded-For; anything else reaching the proxy - a machine on the
// mesh, through PROXY_BIND - is its own visitor, and what it claims about
// others is not taken.
func visitor(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			return strings.TrimSpace(first)
		}
	}
	return host
}

// tlsBackendTransport is shared, so connections to TLS targets are pooled the
// way the default transport pools plain ones.
// shareTransport reaches a share's machine, giving up on one that does not
// answer within seconds.
var shareTransport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	MaxIdleConns:          100,
	IdleConnTimeout:       90 * time.Second,
	ResponseHeaderTimeout: 2 * time.Minute,
	ExpectContinueTimeout: time.Second,
}

var tlsBackendTransport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	ForceAttemptHTTP2:     true,
	MaxIdleConns:          100,
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
	ExpectContinueTimeout: time.Second,
	TLSClientConfig:       &tls.Config{InsecureSkipVerify: true},
}

const notFoundPage = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>No route - %[1]s</title>
  <style>
    *{box-sizing:border-box;margin:0;padding:0}
    body{background:#0a0a0a;color:#a1a1aa;font-family:ui-monospace,monospace;
         display:flex;align-items:center;justify-content:center;min-height:100vh;padding:2rem}
    .card{border:1px solid #27272a;border-radius:12px;padding:2.5rem 3rem;max-width:420px;width:100%%;text-align:center}
    .code{font-size:3rem;font-weight:700;color:#3f3f46;margin-bottom:1rem}
    h1{font-size:1rem;font-weight:600;color:#e4e4e7;margin-bottom:.5rem}
    p{font-size:.8rem;line-height:1.6;margin-bottom:1.5rem}
    .host{font-size:.75rem;background:#18181b;border:1px solid #27272a;border-radius:6px;
          padding:.35rem .75rem;display:inline-block;color:#71717a}
    a{color:#71717a;font-size:.75rem;text-decoration:none;border-bottom:1px solid #27272a}
    a:hover{color:#a1a1aa}
  </style>
</head>
<body>
  <div class="card">
    <div class="code">404</div>
    <h1>No route configured</h1>
    <p>There is no %[1]s service mapped to this hostname.</p>
    <div class="host">%[2]s</div>
  </div>
</body>
</html>`

// notSharedPage answers an internal route a caller may not open.
const notSharedPage = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>Not shared with you - %[1]s</title>
  <style>
    *{box-sizing:border-box;margin:0;padding:0}
    body{background:#0a0a0a;color:#a1a1aa;font-family:ui-monospace,monospace;
         display:flex;align-items:center;justify-content:center;min-height:100vh;padding:2rem}
    .card{border:1px solid #27272a;border-radius:12px;padding:2.5rem 3rem;max-width:420px;width:100%%;text-align:center}
    .code{font-size:3rem;font-weight:700;color:#3f3f46;margin-bottom:1rem}
    h1{font-size:1rem;font-weight:600;color:#e4e4e7;margin-bottom:.5rem}
    p{font-size:.8rem;line-height:1.6;margin-bottom:1.5rem}
    .host{font-size:.75rem;background:#18181b;border:1px solid #27272a;border-radius:6px;
          padding:.35rem .75rem;display:inline-block;color:#71717a}
    a{color:#71717a;font-size:.75rem;text-decoration:none;border-bottom:1px solid #27272a}
    a:hover{color:#a1a1aa}
  </style>
</head>
<body>
  <div class="card">
    <div class="code">403</div>
    <h1>Not shared with you</h1>
    <p>This internal route is open to the people granted what it serves, from machines they own. Ask an admin of the organisation for access, or join this machine to the mesh under your own name.</p>
    <div class="host">%[2]s</div>
  </div>
</body>
</html>`

// unavailablePage answers a browser whose route's target did not answer:
// %[3]d the status, %[4]s and %[5]s what happened.
const unavailablePage = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>%[4]s - %[1]s</title>
  <style>
    *{box-sizing:border-box;margin:0;padding:0}
    body{background:#0a0a0a;color:#a1a1aa;font-family:ui-monospace,monospace;
         display:flex;align-items:center;justify-content:center;min-height:100vh;padding:2rem}
    .card{border:1px solid #27272a;border-radius:12px;padding:2.5rem 3rem;max-width:420px;width:100%%;text-align:center}
    .code{font-size:3rem;font-weight:700;color:#3f3f46;margin-bottom:1rem}
    h1{font-size:1rem;font-weight:600;color:#e4e4e7;margin-bottom:.5rem}
    p{font-size:.8rem;line-height:1.6;margin-bottom:1.5rem}
    .host{font-size:.75rem;background:#18181b;border:1px solid #27272a;border-radius:6px;
          padding:.35rem .75rem;display:inline-block;color:#71717a}
  </style>
</head>
<body>
  <div class="card">
    <div class="code">%[3]d</div>
    <h1>%[4]s</h1>
    <p>%[5]s</p>
    <div class="host">%[2]s</div>
  </div>
</body>
</html>`
