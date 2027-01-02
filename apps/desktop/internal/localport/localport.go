// Package localport tells whether what runs on a port of this computer can be
// reached from its mesh, which is how a share reaches it.
package localport

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"time"
)

// meshRange holds every machine's address on a mesh.
var meshRange = netip.MustParsePrefix("100.64.0.0/10")

// Check is why a port cannot be shared yet: what answers on it listens on
// localhost alone. Nil where nothing answers, which may be started later, and
// where the computer has no mesh address of its own to try.
func Check(port int) error {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && meshRange.Contains(p.Addr()) {
			return check(p.Addr().String(), port)
		}
	}
	return nil
}

func check(mesh string, port int) error {
	if answers(mesh, port) || !(answers("127.0.0.1", port) || answers("::1", port)) {
		return nil
	}
	return fmt.Errorf("port %d only answers on this computer itself. Start the program on 0.0.0.0, then share it", port)
}

func answers(host string, port int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
