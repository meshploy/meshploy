package discover

import (
	"context"
	"net"
	"strings"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/net/ipv4"
)

// mdnsGroup is where mDNS questions are asked.
var mdnsGroup = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

// askEvery is how often the question is repeated. Windows Firewall lets
// answers to a multicast question in for a few seconds after it.
const askEvery = time.Second

// ask finds installs by asking from a port of its own and reading the answers
// sent back to it, as RFC 6762 (6.7) has a responder do for such a question.
// Nothing listens on mDNS's own port, which is what makes Windows Firewall ask
// the person, on the app's first start, whether to let networks in.
func ask(ctx context.Context) ([]Found, error) {
	q := new(dns.Msg)
	q.Id = dns.Id()
	q.Question = []dns.Question{{Name: Service + ".local.", Qtype: dns.TypePTR, Qclass: dns.ClassINET | 1<<15}}
	question, err := q.Pack()
	if err != nil {
		return nil, err
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	answers := make(chan []Found)
	asked := 0
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 {
			continue
		}
		ip := ipv4Of(ifi)
		if ip == nil {
			continue
		}
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
		if err != nil {
			continue
		}
		if err := ipv4.NewPacketConn(conn).SetMulticastInterface(&ifi); err != nil {
			conn.Close()
			continue
		}
		asked++
		go func() { answers <- askOn(ctx, conn, question) }()
	}
	var out []Found
	for range asked {
		out = append(out, <-answers...)
	}
	return out, nil
}

// askOn asks on one interface until ctx ends.
func askOn(ctx context.Context, conn *net.UDPConn, question []byte) []Found {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetReadDeadline(time.Now()) })
	defer stop()
	go func() {
		tick := time.NewTicker(askEvery)
		defer tick.Stop()
		for {
			if _, err := conn.WriteToUDP(question, mdnsGroup); err != nil {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	var out []Found
	buf := make([]byte, 9000)
	for ctx.Err() == nil {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			// Windows reports an earlier send nobody took as a failed read.
			time.Sleep(10 * time.Millisecond)
			continue
		}
		out = append(out, readAnswer(buf[:n])...)
	}
	return out
}

func ipv4Of(ifi net.Interface) net.IP {
	addrs, err := ifi.Addrs()
	if err != nil {
		return nil
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			return n.IP
		}
	}
	return nil
}

// readAnswer is the installs one answer names. Each comes with its records
// beside it, which a responder adds for a question of this kind.
func readAnswer(b []byte) []Found {
	var m dns.Msg
	if err := m.Unpack(b); err != nil || !m.Response {
		return nil
	}
	hosts, texts := map[string]string{}, map[string][]string{}
	for _, rr := range append(append([]dns.RR{}, m.Answer...), m.Extra...) {
		switch r := rr.(type) {
		case *dns.SRV:
			hosts[strings.ToLower(r.Hdr.Name)] = r.Target
		case *dns.TXT:
			texts[strings.ToLower(r.Hdr.Name)] = r.Txt
		}
	}
	var out []Found
	suffix := "." + Service + ".local."
	for _, rr := range m.Answer {
		p, ok := rr.(*dns.PTR)
		if !ok || !strings.HasSuffix(strings.ToLower(p.Ptr), suffix) {
			continue
		}
		name := strings.ToLower(p.Ptr)
		if f, ok := FromTXT(p.Ptr[:len(p.Ptr)-len(suffix)], hosts[name], texts[name]); ok {
			out = append(out, f)
		}
	}
	return out
}
