// Package spaces is the app's list of Meshploy installs: the ones found on
// this network, added by address, or listed by an account, each with what the
// app needs to reach it and, once signed in, its token.
//
// The list is kept in the user's config folder. Tokens are kept apart from it,
// in a file only the user can read, so the list can be shown, logged or sent
// with a bug report without carrying a credential.
package spaces

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/client"
)

// Kind is how a space came into the list.
type Kind string

const (
	// KindFound is a local install announced on this network.
	KindFound Kind = "found"
	// KindAddress is an install added by its address.
	KindAddress Kind = "address"
	// KindAccount is a space an account lists.
	KindAccount Kind = "account"
)

// Space is one install the app knows.
type Space struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind Kind   `json:"kind"`
	// ConsoleURL is where a person opens it; APIURL where the app calls it;
	// HeadscaleURL where a machine joins its mesh, when it said.
	ConsoleURL   string `json:"console_url"`
	APIURL       string `json:"api_url"`
	HeadscaleURL string `json:"headscale_url,omitempty"`
	Version      string `json:"version,omitempty"`
	// CAPEM is the install's own certificate authority, for a local install
	// whose certificates no public authority signs. The app trusts it for this
	// space alone; CAFingerprint is what it was checked against.
	CAPEM         string `json:"ca_pem,omitempty"`
	CAFingerprint string `json:"ca_fingerprint,omitempty"`
	// CAConfirmed is the person having compared CAFingerprint with the one
	// the install itself shows them (its installer's output, its console).
	// A network announcement proves nothing, since anyone on the network can
	// send one, so until then the app neither signs in to the space nor joins
	// its mesh.
	CAConfirmed bool `json:"ca_confirmed,omitempty"`
	// OrgID is the organisation the token acts in, once signed in.
	OrgID string `json:"org_id,omitempty"`
	// OAuthClientID and OAuthRedirect are how an account plane registered
	// this app, for an account space: kept so a later sign-in reuses them.
	OAuthClientID string `json:"oauth_client_id,omitempty"`
	// AccountID and Email are who an account space is signed in as, so two
	// accounts on one account plane are told apart.
	AccountID     string    `json:"account_id,omitempty"`
	Email         string    `json:"email,omitempty"`
	OAuthRedirect string    `json:"oauth_redirect,omitempty"`
	AddedAt       time.Time `json:"added_at"`
}

// Store is the list and the tokens, saved after every change.
type Store struct {
	dir    string
	mu     sync.Mutex
	spaces []Space
	tokens map[string]string
}

const (
	listFile   = "spaces.json"
	tokensFile = "tokens.json"
)

// ErrNotFound is a space the list does not hold.
var ErrNotFound = errors.New("no such space")

// Open reads the list from dir, which is created when missing.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, tokens: map[string]string{}}
	if err := readJSON(filepath.Join(dir, listFile), &s.spaces); err != nil {
		return nil, fmt.Errorf("read the list of spaces: %w", err)
	}
	if err := readJSON(filepath.Join(dir, tokensFile), &s.tokens); err != nil {
		return nil, fmt.Errorf("read the saved sign-ins: %w", err)
	}
	return s, nil
}

// DefaultDir is the user's config folder for the app.
func DefaultDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "Meshploy"), nil
}

// List is every space, local installs first, then by name.
func (s *Store) List() []Space {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]Space(nil), s.spaces...)
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Kind == KindFound) != (out[j].Kind == KindFound) {
			return out[i].Kind == KindFound
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// Get is one space.
func (s *Store) Get(id string) (Space, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sp := range s.spaces {
		if sp.ID == id {
			return sp, nil
		}
	}
	return Space{}, ErrNotFound
}

// Add keeps a space. One already listed at the same API address is updated in
// place, keeping its ID and sign-in: finding a box again, or adding by address
// one that was found, is the same install.
func (s *Store) Add(sp Space) (Space, error) {
	sp.APIURL = strings.TrimRight(sp.APIURL, "/")
	sp.ConsoleURL = strings.TrimRight(sp.ConsoleURL, "/")
	if sp.APIURL == "" {
		return Space{}, errors.New("a space needs the address of its API")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, have := range s.spaces {
		// An install is one entry per address; an account plane holds many
		// accounts, each an entry of its own (Adopt tells them apart).
		if sp.Kind == KindAccount || have.Kind == KindAccount {
			if sp.ID != "" && have.ID == sp.ID {
				sp.AddedAt = have.AddedAt
				s.spaces[i] = sp
				return sp, s.saveLocked()
			}
			continue
		}
		if have.APIURL == sp.APIURL {
			sp.ID, sp.AddedAt, sp.OrgID = have.ID, have.AddedAt, have.OrgID
			if sp.OAuthClientID == "" {
				sp.OAuthClientID, sp.OAuthRedirect = have.OAuthClientID, have.OAuthRedirect
			}
			if sp.CAPEM == "" {
				sp.CAPEM, sp.CAFingerprint, sp.CAConfirmed = have.CAPEM, have.CAFingerprint, have.CAConfirmed
			}
			s.spaces[i] = sp
			return sp, s.saveLocked()
		}
	}
	sp.ID = uuid.NewString()
	sp.AddedAt = time.Now().UTC()
	s.spaces = append(s.spaces, sp)
	return sp, s.saveLocked()
}

// Unconfirmed is a space trusting an authority of its own that the person
// has not yet compared with what the install shows them.
func (sp Space) Unconfirmed() bool { return sp.CAPEM != "" && !sp.CAConfirmed }

// ErrFingerprint is a fingerprint the person confirmed that is not the one
// the space holds.
var ErrFingerprint = errors.New("that is not the fingerprint of this space's certificate authority")

// ConfirmCA records that the person compared the space's authority with the
// install's own; fingerprint is the one they were shown, which must be the
// one the space holds.
func (s *Store) ConfirmCA(id, fingerprint string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.spaces {
		if s.spaces[i].ID != id {
			continue
		}
		if s.spaces[i].CAPEM == "" || fingerprint == "" || s.spaces[i].CAFingerprint != fingerprint {
			return ErrFingerprint
		}
		s.spaces[i].CAConfirmed = true
		return s.saveLocked()
	}
	return ErrNotFound
}

// Remove forgets a space and its sign-in.
func (s *Store) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, sp := range s.spaces {
		if sp.ID == id {
			s.spaces = append(s.spaces[:i], s.spaces[i+1:]...)
			delete(s.tokens, id)
			delete(s.tokens, id+refreshSuffix)
			return s.saveLocked()
		}
	}
	return ErrNotFound
}

// refreshSuffix keys an account space's refresh token beside its access token.
const refreshSuffix = "#refresh"

// SignedInAccount keeps an account space's tokens and the client the account
// plane registered the app as; an empty access token signs it out.
func (s *Store) SignedInAccount(id, access, refresh, clientID, redirect string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.spaces {
		if s.spaces[i].ID != id {
			continue
		}
		if clientID != "" {
			s.spaces[i].OAuthClientID, s.spaces[i].OAuthRedirect = clientID, redirect
		}
		if access == "" {
			delete(s.tokens, id)
			delete(s.tokens, id+refreshSuffix)
			delete(s.tokens, id+expiresSuffix)
		} else {
			s.tokens[id] = access
			s.tokens[id+refreshSuffix] = refresh
		}
		return s.saveLocked()
	}
	return ErrNotFound
}

// Adopt records who an account space signed in as. When another entry is
// already that account on the same account plane, the sign-in moves to it
// and this entry goes (when it was new) or is signed out (when it was
// another account before); the entry that holds the sign-in is returned.
func (s *Store) Adopt(id, accountID, email string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	self := -1
	for i := range s.spaces {
		if s.spaces[i].ID == id {
			self = i
		}
	}
	if self < 0 {
		return "", ErrNotFound
	}
	me := s.spaces[self]
	for i, other := range s.spaces {
		if i == self || other.Kind != KindAccount || other.APIURL != me.APIURL || other.AccountID != accountID {
			continue
		}
		s.tokens[other.ID] = s.tokens[id]
		s.tokens[other.ID+refreshSuffix] = s.tokens[id+refreshSuffix]
		s.tokens[other.ID+expiresSuffix] = s.tokens[id+expiresSuffix]
		s.spaces[i].Email = email
		s.spaces[i].OAuthClientID, s.spaces[i].OAuthRedirect = me.OAuthClientID, me.OAuthRedirect
		delete(s.tokens, id)
		delete(s.tokens, id+refreshSuffix)
		delete(s.tokens, id+expiresSuffix)
		if me.AccountID == "" {
			s.spaces = append(s.spaces[:self], s.spaces[self+1:]...)
		}
		return other.ID, s.saveLocked()
	}
	s.spaces[self].AccountID, s.spaces[self].Email = accountID, email
	return id, s.saveLocked()
}

// expiresSuffix keys when an account space's access token runs out.
const expiresSuffix = "#expires"

// SetAccessExpiry records when an account space's access token runs out, so
// it is renewed before it does rather than after a refused call.
func (s *Store) SetAccessExpiry(id string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if at.IsZero() {
		delete(s.tokens, id+expiresSuffix)
	} else {
		s.tokens[id+expiresSuffix] = at.UTC().Format(time.RFC3339)
	}
	return s.saveLocked()
}

// AccessExpiry is when an account space's access token runs out; zero when
// it is not known.
func (s *Store) AccessExpiry(id string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, _ := time.Parse(time.RFC3339, s.tokens[id+expiresSuffix])
	return t
}

// cacheFile holds what spaces last answered, for showing at once on start.
const cacheFile = "cache.json"

// Remember keeps what a space last answered under key, to show before it
// answers again.
func (s *Store) Remember(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cache := map[string]json.RawMessage{}
	_ = readJSON(filepath.Join(s.dir, cacheFile), &cache)
	cache[key] = b
	return writeJSON(filepath.Join(s.dir, cacheFile), cache, 0o600)
}

// Recall reads what Remember kept under key into v; false when nothing was.
func (s *Store) Recall(key string, v any) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cache := map[string]json.RawMessage{}
	if readJSON(filepath.Join(s.dir, cacheFile), &cache) != nil || cache[key] == nil {
		return false
	}
	return json.Unmarshal(cache[key], v) == nil
}

// RefreshToken is an account space's refresh token.
func (s *Store) RefreshToken(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens[id+refreshSuffix]
}

// SignedIn keeps a space's token and the organisation it acts in; an empty
// token signs it out.
func (s *Store) SignedIn(id, token, orgID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.spaces {
		if s.spaces[i].ID != id {
			continue
		}
		s.spaces[i].OrgID = orgID
		if token == "" {
			delete(s.tokens, id)
		} else {
			s.tokens[id] = token
		}
		return s.saveLocked()
	}
	return ErrNotFound
}

// Token is a space's token, empty when it is not signed in.
func (s *Store) Token(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens[id]
}

func (s *Store) saveLocked() error {
	if err := writeJSON(filepath.Join(s.dir, listFile), s.spaces, 0o600); err != nil {
		return err
	}
	return writeJSON(filepath.Join(s.dir, tokensFile), s.tokens, 0o600)
}

// Client is a client for the space, signed in when it is, trusting its own
// authority on top of the system's when it has one.
func (s *Store) Client(sp Space) (*client.Client, error) {
	c := client.New(sp.APIURL, s.Token(sp.ID))
	rt, err := Transport(sp.CAPEM)
	if err != nil {
		return nil, err
	}
	if rt != nil {
		c.SetTransport(rt)
	}
	return c, nil
}

// Transport trusts caPEM besides the system's authorities; nil when there is
// no CA to add, which leaves the default transport.
func Transport(caPEM string) (http.RoundTripper, error) {
	if caPEM == "" {
		return nil, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM([]byte(caPEM)) {
		return nil, errors.New("the saved certificate authority cannot be read")
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return t, nil
}

// Normalize turns what a person typed into an install's base address:
// https unless they said otherwise, no path, query or trailing slash.
func Normalize(typed string) (string, error) {
	t := strings.TrimSpace(typed)
	if t == "" {
		return "", errors.New("type the address of a Meshploy install")
	}
	if !strings.Contains(t, "://") {
		t = "https://" + t
	}
	u, err := url.Parse(t)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not an address", typed)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", fmt.Errorf("%q is not a web address", typed)
	}
	return u.Scheme + "://" + u.Host, nil
}

// ConsoleOf is where the console of an install whose domain was typed answers:
// console.<domain>. Empty for an address, a port or a name of the platform's.
func ConsoleOf(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Port() != "" || net.ParseIP(u.Hostname()) != nil || !strings.Contains(u.Host, ".") ||
		strings.HasPrefix(u.Host, "console.") || strings.HasPrefix(u.Host, "api.") {
		return ""
	}
	return u.Scheme + "://console." + u.Host
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// writeJSON replaces path whole, so a crash leaves the old file or the new
// one, never half of either.
func writeJSON(path string, v any, mode os.FileMode) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
