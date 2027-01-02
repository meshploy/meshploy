package localport

import (
	"net"
	"testing"
)

// Only a program on localhost alone is refused: one on every address can be
// reached, and one not running yet may be started on either.
func TestCheck(t *testing.T) {
	const mesh = "127.0.0.2"
	port := func(addr string) (int, func() error) {
		l, err := net.Listen("tcp4", addr)
		if err != nil {
			t.Fatal(err)
		}
		return l.Addr().(*net.TCPAddr).Port, l.Close
	}
	local, closeLocal := port("127.0.0.1:0")
	if check(mesh, local) == nil {
		t.Error("a program on localhost alone was let through")
	}
	closeLocal()
	if err := check(mesh, local); err != nil {
		t.Errorf("nothing running: %v", err)
	}
	all, closeAll := port("0.0.0.0:0")
	defer closeAll()
	if err := check(mesh, all); err != nil {
		t.Errorf("on every address: %v", err)
	}
}
