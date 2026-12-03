package trust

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
	"strings"
	"testing"
	"time"
)

func authority(t *testing.T, isCA bool) []byte {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Caddy Local Authority"},
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: isCA, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func serve(t *testing.T, der []byte) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != Path {
			http.NotFound(w, r)
			return
		}
		pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: der})
	}))
}

// The authority is trusted only when it is the one announced.
func TestFetchChecksTheFingerprint(t *testing.T) {
	der := authority(t, true)
	srv := serve(t, der)
	defer srv.Close()
	base := strings.Replace(srv.URL, "http://", "https://", 1) // as a console address is given

	got, err := Fetch(context.Background(), base, "sha256:"+Fingerprint(der))
	if err != nil || !strings.Contains(got, "BEGIN CERTIFICATE") {
		t.Fatalf("matching: %v", err)
	}
	other := authority(t, true)
	if _, err := Fetch(context.Background(), base, Fingerprint(other)); !errors.Is(err, ErrMismatch) {
		t.Errorf("another fingerprint: %v", err)
	}
	if _, err := Fetch(context.Background(), base, "not hex"); err == nil {
		t.Error("a bad fingerprint was accepted")
	}

	leaf := authority(t, false)
	srv2 := serve(t, leaf)
	defer srv2.Close()
	if _, err := Fetch(context.Background(), srv2.URL, Fingerprint(leaf)); err == nil {
		t.Error("a certificate that is not an authority was accepted")
	}
}

func TestParseFingerprint(t *testing.T) {
	hexFP := strings.Repeat("ab", 32)
	for _, in := range []string{hexFP, "sha256:" + hexFP, "SHA256:" + strings.ToUpper(hexFP), strings.TrimSuffix(strings.Repeat("AB:", 32), ":")} {
		if got, err := ParseFingerprint(in); err != nil || got != hexFP {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
}

func TestFingerprintPEM(t *testing.T) {
	der := authority(t, true)
	got, err := FingerprintPEM(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))
	if err != nil || got != Fingerprint(der) {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := FingerprintPEM("not a certificate"); err == nil {
		t.Error("read a fingerprint from nothing")
	}
}
