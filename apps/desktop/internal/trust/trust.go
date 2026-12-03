// Package trust fetches a local install's own certificate authority and
// checks it against a fingerprint, before the app trusts it for that install.
//
// The fetch itself cannot be checked by TLS: the authority is what TLS would
// check it against. A match with the network announcement only shows the
// announcement and the server agree, and anyone on the network can send
// both; what makes the authority trustworthy is the person comparing its
// fingerprint with the one the install itself shows them, its installer's
// output or its console.
package trust

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Path is where an install serves its authority, over plain HTTP too.
const Path = "/meshploy-ca.crt"

// Fingerprint is a certificate's SHA-256, lowercase hex, as an install
// announces it (without its "sha256:" prefix).
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// ParseFingerprint reads "sha256:<hex>" or bare hex, with or without colons.
func ParseFingerprint(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "sha256:")
	s = strings.ReplaceAll(s, ":", "")
	if b, err := hex.DecodeString(s); err != nil || len(b) != sha256.Size {
		return "", errors.New("not a SHA-256 fingerprint")
	}
	return s, nil
}

// FingerprintPEM is the fingerprint of the first certificate in a PEM text.
func FingerprintPEM(text string) (string, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil || block.Type != "CERTIFICATE" {
		return "", errors.New("not a certificate")
	}
	return Fingerprint(block.Bytes), nil
}

// ErrMismatch is an authority that is not the one announced.
var ErrMismatch = errors.New("the install's certificate authority does not match the fingerprint it announced")

// Fetch gets the authority from the install at base (its console address)
// and returns it as PEM when its fingerprint is want.
func Fetch(ctx context.Context, base, want string) (string, error) {
	want, err := ParseFingerprint(want)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%q is not an address", base)
	}
	// Plain HTTP: nothing can be verified before the authority is known, and
	// a fetch over HTTPS with checks off would only look safer.
	u.Scheme, u.Path = "http", Path
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch the install's certificate authority: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the install does not serve its certificate authority (%s)", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	block, _ := pem.Decode(body)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", errors.New("what the install served is not a certificate")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("read the install's certificate authority: %w", err)
	}
	if !cert.IsCA {
		return "", errors.New("the install served a certificate that is not an authority")
	}
	if Fingerprint(block.Bytes) != want {
		return "", ErrMismatch
	}
	return string(pem.EncodeToMemory(block)), nil
}
