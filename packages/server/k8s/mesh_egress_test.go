package k8s

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// A pool's pods reach every pod and anything outside the mesh, and of the
// mesh only the cluster's nodes; nothing comes in through this policy.
func TestTheMeshEgressPolicy(t *testing.T) {
	p := MeshEgressPolicy("shop", []string{"100.64.0.2", "100.64.0.1", "100.64.0.2"})
	if len(p.Spec.PolicyTypes) != 1 || p.Spec.PolicyTypes[0] != networkingv1.PolicyTypeEgress {
		t.Fatalf("policy types %v, want egress only: isolation holds what comes in", p.Spec.PolicyTypes)
	}
	if len(p.Spec.Ingress) != 0 {
		t.Errorf("ingress rules %v, want none", p.Spec.Ingress)
	}
	rules := p.Spec.Egress
	if len(rules) != 3 {
		t.Fatalf("%d rules, want pods, outside the mesh, nodes", len(rules))
	}
	if sel := rules[0].To[0].NamespaceSelector; sel == nil || len(sel.MatchLabels)+len(sel.MatchExpressions) != 0 {
		t.Errorf("first rule %+v, want every pod in the cluster", rules[0].To[0])
	}
	if b := rules[1].To[0].IPBlock; b == nil || b.CIDR != "0.0.0.0/0" || len(b.Except) != 1 || b.Except[0] != MeshPrefix {
		t.Errorf("second rule %+v, want everything but the mesh", rules[1].To[0].IPBlock)
	}
	if to := rules[2].To; len(to) != 2 || to[0].IPBlock.CIDR != "100.64.0.1/32" || to[1].IPBlock.CIDR != "100.64.0.2/32" {
		t.Errorf("nodes %+v, want each mesh address alone, sorted, once", to)
	}
	if bare := MeshEgressPolicy("solo", nil); len(bare.Spec.Egress) != 2 {
		t.Errorf("with no nodes %d rules, want two", len(bare.Spec.Egress))
	}
}

// Only addresses inside the mesh count: a node's public address is reached
// through the second rule already.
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
