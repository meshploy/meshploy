package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/meshploy/apps/desktop/internal/discover"
	"github.com/meshploy/apps/desktop/internal/spaces"
	"github.com/meshploy/apps/desktop/internal/trust"
)

func testAuthority(t *testing.T) (string, string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Caddy Local Authority"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), trust.Fingerprint(der)
}

func testApp(t *testing.T) (*App, *spaces.Store) {
	t.Helper()
	store, err := spaces.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp(store)
	a.ctx = context.Background()
	return a, store
}

// A found install is kept only with the fingerprint the person compared, and
// that must be its authority's: the announcement alone trusts nothing.
func TestAddFoundNeedsTheComparedFingerprint(t *testing.T) {
	caPEM, fp := testAuthority(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == trust.Path {
			w.Write([]byte(caPEM))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	a, store := testApp(t)
	f := discover.Found{Name: "Meshploy on meshbox", ConsoleURL: srv.URL, APIURL: srv.URL, CAFingerprint: "sha256:" + fp}

	got, err := a.CheckFound(f)
	if err != nil || got.Fingerprint != fp {
		t.Fatalf("check: %+v %v", got, err)
	}
	if len(store.List()) != 0 {
		t.Fatal("checking kept the install")
	}

	if _, err := a.AddFound(f, ""); !errors.Is(err, errUnconfirmed) {
		t.Errorf("added with nothing confirmed: %v", err)
	}
	_, other := testAuthority(t)
	if _, err := a.AddFound(f, other); !errors.Is(err, trust.ErrMismatch) {
		t.Errorf("added with another fingerprint: %v", err)
	}
	if len(store.List()) != 0 {
		t.Fatal("a refused add kept the install")
	}

	sp, err := a.AddFound(f, fp)
	if err != nil {
		t.Fatal(err)
	}
	if !sp.CAConfirmed || sp.Unconfirmed() || sp.CAFingerprint != fp {
		t.Errorf("kept unconfirmed: %+v", sp.Space)
	}
}

// A space kept before the person compared its authority (as every found
// install was before the comparison existed) neither signs in nor joins until
// they do.
func TestUnconfirmedSpaceIsHeldBack(t *testing.T) {
	caPEM, fp := testAuthority(t)
	a, store := testApp(t)
	sp, err := store.Add(spaces.Space{Name: "meshbox", Kind: spaces.KindFound, APIURL: "https://192.168.50.211",
		ConsoleURL: "https://192.168.50.211", CAPEM: caPEM, CAFingerprint: fp})
	if err != nil {
		t.Fatal(err)
	}
	_ = store.SignedIn(sp.ID, "mcli-token", "org-1")

	if _, err := a.SignIn(sp.ID); !errors.Is(err, errUnconfirmed) {
		t.Errorf("sign-in: %v", err)
	}
	if _, err := a.Join(sp.ID); !errors.Is(err, errUnconfirmed) {
		t.Errorf("join: %v", err)
	}
	if _, err := a.Reach(sp.ID); !errors.Is(err, errUnconfirmed) {
		t.Errorf("apps: %v", err)
	}

	_, other := testAuthority(t)
	if err := a.ConfirmAuthority(sp.ID, other); !errors.Is(err, spaces.ErrFingerprint) {
		t.Errorf("confirmed with another fingerprint: %v", err)
	}
	if err := a.ConfirmAuthority(sp.ID, fp); err != nil {
		t.Fatal(err)
	}
	again, _ := store.Get(sp.ID)
	if again.Unconfirmed() {
		t.Error("still unconfirmed")
	}
	// Adding the same install by its address keeps what was confirmed.
	merged, _ := store.Add(spaces.Space{Name: "meshbox", Kind: spaces.KindAddress, APIURL: "https://192.168.50.211"})
	if !merged.CAConfirmed || merged.CAPEM == "" {
		t.Errorf("the merge lost the confirmation: %+v", merged)
	}
}

// Only web pages are opened: addresses come from servers.
func TestWebURL(t *testing.T) {
	for u, want := range map[string]bool{
		"https://console.acme.dev/cli-login?code=X": true,
		"http://192.168.50.211":                     true,
		"file:///etc/passwd":                        false,
		"javascript:alert(1)":                       false,
		"ssh://host":                                false,
		"smb://evil/share":                          false,
		"https://":                                  false,
		"/relative":                                 false,
	} {
		if webURL(u) != want {
			t.Errorf("%s: want %v", u, want)
		}
	}
}
