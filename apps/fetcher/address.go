package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// maxRedirects is how many times a source may send us on.
const maxRedirects = 5

// errRefused is an address that is never downloaded from: asking again does
// not change it.
type errRefused struct{ why string }

func (e errRefused) Error() string { return e.why }

// notPublic are the ranges the standard library does not name.
var notPublic = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{
		"0.0.0.0/8", "100.64.0.0/10", // "this network"; shared addresses, the mesh among them
		"192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4",
		"fec0::/10",
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

// Prefixes that carry an IPv4 address inside, and where.
var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

// allowed reports whether an address is on the public internet. Everything
// else is somebody's own network: this node, the cluster, the mesh, a cloud's
// metadata service.
func allowed(a netip.Addr) bool {
	a = a.Unmap()
	if b := a.As16(); a.Is6() {
		if nat64.Contains(a) {
			return allowed(netip.AddrFrom4([4]byte(b[12:16])))
		}
		if sixToFour.Contains(a) {
			return allowed(netip.AddrFrom4([4]byte(b[2:6])))
		}
	}
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// newClient downloads over https only, from addresses ok allows. The check is
// made as each connection opens, on the address it opens to, so neither a
// redirect nor a name that resolves differently the second time passes it.
func newClient(ok func(netip.Addr) bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !ok(ap.Addr()) {
				return errRefused{fmt.Sprintf("%s is not a public address, and models are only downloaded from the public internet", address)}
			}
			return nil
		},
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil, // a proxy would connect for us, unchecked
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: time.Minute,
			DisableCompression:    true, // the checksum is of the file as stored
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" {
				return errRefused{"the source sent us to an address that is not https"}
			}
			if len(via) > maxRedirects {
				return errRefused{"the source redirected too many times"}
			}
			// The token is the first host's alone, subdomains included.
			if req.URL.Host != via[0].URL.Host {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}
}

func isRefused(err error) bool {
	var r errRefused
	return errors.As(err, &r)
}
