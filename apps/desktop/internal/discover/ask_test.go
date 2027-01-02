package discover

import (
	"testing"

	"github.com/miekg/dns"
)

func answer(t *testing.T, rrs ...string) []byte {
	t.Helper()
	m := new(dns.Msg)
	m.Response = true
	for i, s := range rrs {
		rr, err := dns.NewRR(s)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			m.Answer = append(m.Answer, rr)
		} else {
			m.Extra = append(m.Extra, rr)
		}
	}
	b, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadAnswer(t *testing.T) {
	name := `Meshploy\ on\ box._meshploy._tcp.local.`
	got := readAnswer(answer(t,
		"_meshploy._tcp.local. 10 IN PTR "+name,
		name+" 10 IN SRV 0 0 443 meshbox.local.",
		name+` 10 IN TXT "console=https://192.168.1.5" "headscale=https://192.168.1.5:8443" "ca=sha256:ab"`))
	if len(got) != 1 {
		t.Fatalf("heard %+v", got)
	}
	want := Found{Name: "Meshploy on box", Host: "meshbox.local", ConsoleURL: "https://192.168.1.5", APIURL: "https://192.168.1.5",
		HeadscaleURL: "https://192.168.1.5:8443", CAFingerprint: "sha256:ab"}
	if got[0] != want {
		t.Errorf("heard %+v, want %+v", got[0], want)
	}
	for what, b := range map[string][]byte{
		"another service": answer(t, `_ipp._tcp.local. 10 IN PTR Printer._ipp._tcp.local.`, `Printer._ipp._tcp.local. 10 IN TXT "console=https://x"`),
		"no console":      answer(t, "_meshploy._tcp.local. 10 IN PTR "+name),
		"not DNS":         []byte("hello"),
		"nothing":         nil,
	} {
		if got := readAnswer(b); len(got) != 0 {
			t.Errorf("%s: heard %+v", what, got)
		}
	}
}
