package k8s

import (
	"context"
	"net"
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// A pool's pods reach every pod and the internet, and of the cluster's nodes the
// ports meant for them; nothing comes in through this policy.
func TestTheMeshEgressPolicy(t *testing.T) {
	p := MeshEgressPolicy("shop", []string{"100.64.0.2", "100.64.0.1", "203.0.113.7", "100.64.0.2"}, []string{"172.18.0.5"})
	if len(p.Spec.PolicyTypes) != 1 || p.Spec.PolicyTypes[0] != networkingv1.PolicyTypeEgress {
		t.Fatalf("policy types %v, want egress only: isolation holds what comes in", p.Spec.PolicyTypes)
	}
	if len(p.Spec.Ingress) != 0 {
		t.Errorf("ingress rules %v, want none", p.Spec.Ingress)
	}
	rules := p.Spec.Egress
	if len(rules) != 4 {
		t.Fatalf("%d rules, want pods, the internet, nodes, the API", len(rules))
	}
	if sel := rules[0].To[0].NamespaceSelector; sel == nil || len(sel.MatchLabels)+len(sel.MatchExpressions) != 0 {
		t.Errorf("first rule %+v, want every pod in the cluster", rules[0].To[0])
	}
	reaches := func(b *networkingv1.IPBlock, ip string) bool {
		in := func(cidr string) bool { _, n, _ := net.ParseCIDR(cidr); return n.Contains(net.ParseIP(ip)) }
		return in(b.CIDR) && !slices.ContainsFunc(b.Except, in)
	}
	for ip, want := range map[string]bool{
		"1.1.1.1": true, "203.0.113.8": true, // the internet
		"100.64.0.9": false, "10.42.0.1": false, "172.18.0.3": false, "192.168.1.1": false, "169.254.169.254": false,
		"203.0.113.7": false, // a node's public address, past the ports below
	} {
		if got := reaches(rules[1].To[0].IPBlock, ip); got != want {
			t.Errorf("%s on any port: %v, want %v", ip, got, want)
		}
	}
	if r := rules[3]; len(r.To) != 1 || r.To[0].IPBlock.CIDR != "172.18.0.5/32" || len(r.Ports) != 1 || r.Ports[0].Port.IntVal != 4000 {
		t.Errorf("the API's container opens as %+v, want its own port alone", r)
	}
	if to := rules[2].To; len(to) != 3 || to[0].IPBlock.CIDR != "100.64.0.1/32" || to[1].IPBlock.CIDR != "100.64.0.2/32" || to[2].IPBlock.CIDR != "203.0.113.7/32" {
		t.Errorf("nodes %+v, want each address alone, sorted, once", to)
	}
	open := map[int32]bool{}
	for _, p := range rules[2].Ports {
		open[p.Port.IntVal] = true
	}
	for _, port := range []int32{80, 443, 4000, 30000} {
		if !open[port] {
			t.Errorf("port %d of a node is closed to pods", port)
		}
	}
	for _, port := range []int32{22, 5000, 6443, 9100, 10250} {
		if open[port] {
			t.Errorf("port %d of a node is open to pods", port)
		}
	}
	if bare := MeshEgressPolicy("solo", nil, nil); len(bare.Spec.Egress) != 2 {
		t.Errorf("with no nodes %d rules, want two", len(bare.Spec.Egress))
	}
}

// Only addresses inside the mesh count: a node's public one comes from its row.
func TestNodeMeshAddresses(t *testing.T) {
	client := fake.NewSimpleClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "gw"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{
			{Type: corev1.NodeInternalIP, Address: "100.64.0.1"},
			{Type: corev1.NodeExternalIP, Address: "159.195.4.75"},
			{Type: corev1.NodeHostName, Address: "gw"},
		}}},
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "w1"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{
			{Type: corev1.NodeInternalIP, Address: "10.0.0.5"},
		}}},
	)
	got, err := NodeMeshAddresses(context.Background(), client)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "100.64.0.1" {
		t.Errorf("got %v, want the gateway's mesh address only", got)
	}
}
