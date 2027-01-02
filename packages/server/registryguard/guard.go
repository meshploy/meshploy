// Package registryguard stands between a pool's builds and the built-in
// registry. The registry asks nobody who they are, which suits an install whose
// projects are all its own people's. In a pool a project's pods do not reach
// it: a build pushes through this guard instead, with a pass of its own that
// opens the one image it makes and the folder it is made from.
//
// The nodes still pull from the registry itself. They are the operator's, and
// what a project may name as its image is checked before it runs
// (k8s.CheckImagesIn).
package registryguard

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// User is the name a pass is presented under; the password is the pass.
const User = "meshploy-build"

// Pass is what one build may do in the registry.
type Pass struct {
	// Repo and Tag are the image it pushes.
	Repo string `json:"repo"`
	Tag  string `json:"tag"`
	// SourceRepo and SourceDigest are the uploaded folder it is built from,
	// which it reads; empty for a build that clones.
	SourceRepo   string `json:"source_repo,omitempty"`
	SourceDigest string `json:"source_digest,omitempty"`
	Expires      int64  `json:"exp"`
}

// Guard signs passes and lets through what each one opens.
type Guard struct {
	key   []byte
	proxy *httputil.ReverseProxy
}

// New guards the registry at upstream, its base URL. secret signs the passes.
func New(secret string, upstream *url.URL) *Guard {
	// A key of its own, so a pass is never valid as anything else the secret
	// signs or encrypts.
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("meshploy registry pass"))
	return &Guard{key: mac.Sum(nil), proxy: &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(upstream)
			// The registry says where an upload continues by the host it was
			// asked at, which must be this one.
			r.Out.Host = r.In.Host
			r.Out.Header.Del("Authorization")
		},
	}}
}

func (g *Guard) sign(payload string) string {
	mac := hmac.New(sha256.New, g.key)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// Issue is the password that carries p.
func (g *Guard) Issue(p Pass) string {
	b, _ := json.Marshal(p)
	payload := base64.RawURLEncoding.EncodeToString(b)
	return payload + "." + g.sign(payload)
}

var errPass = errors.New("not a pass this registry gave, or one that has expired")

func (g *Guard) read(password string, now time.Time) (Pass, error) {
	var p Pass
	payload, sig, ok := strings.Cut(password, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(g.sign(payload))) {
		return p, errPass
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(b, &p) != nil || now.Unix() >= p.Expires {
		return Pass{}, errPass
	}
	return p, nil
}

func (g *Guard) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, password, ok := r.BasicAuth()
	pass, err := g.read(password, time.Now())
	if !ok || user != User || err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="meshploy"`)
		refuse(w, http.StatusUnauthorized, "UNAUTHORIZED", "sign in with the pass the build was given")
		return
	}
	if !pass.opens(r) {
		refuse(w, http.StatusForbidden, "DENIED", "this build may push its own image only")
		return
	}
	if r.Method == http.MethodPost {
		// A layer taken from another repository instead of sent: only from its
		// own. Without these the registry starts an ordinary upload, which is
		// what a client expects when it does not have the layer.
		q := r.URL.Query()
		if from, ok := q["from"]; q.Has("mount") && (!ok || len(from) != 1 || from[0] != pass.Repo) {
			q.Del("mount")
			q.Del("from")
			r.URL.RawQuery = q.Encode()
		}
	}
	g.proxy.ServeHTTP(w, r)
}

var (
	digestRe = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	uploadRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// opens says whether p lets r through. What it does not name is refused:
// listing repositories or tags, another tag, and deleting anything.
func (p Pass) opens(r *http.Request) bool {
	// The registry reads the path decoded; one that says something else
	// encoded is not one a registry client sends.
	if r.URL.RawPath != "" || p.Repo == "" || p.Tag == "" {
		return false
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/v2/")
	if !ok {
		return false
	}
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	if path == "" {
		return read
	}
	if p.SourceRepo != "" && path == p.SourceRepo+"/blobs/"+p.SourceDigest {
		return read && digestRe.MatchString(p.SourceDigest)
	}
	rest, ok := strings.CutPrefix(path, p.Repo+"/")
	if !ok {
		return false
	}
	switch {
	case rest == "blobs/uploads/":
		return r.Method == http.MethodPost
	case strings.HasPrefix(rest, "blobs/uploads/"):
		if !uploadRe.MatchString(strings.TrimPrefix(rest, "blobs/uploads/")) {
			return false
		}
		switch r.Method {
		case http.MethodGet, http.MethodPatch, http.MethodPut, http.MethodDelete:
			return true
		}
		return false
	case strings.HasPrefix(rest, "blobs/"):
		return read && digestRe.MatchString(strings.TrimPrefix(rest, "blobs/"))
	case strings.HasPrefix(rest, "manifests/"):
		ref := strings.TrimPrefix(rest, "manifests/")
		return (read || r.Method == http.MethodPut) && (ref == p.Tag || digestRe.MatchString(ref))
	}
	return false
}

// refuse answers as a registry does, so a build's log says why.
func refuse(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]string{{"code": code, "message": message}}})
}
