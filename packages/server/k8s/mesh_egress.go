package k8s

import (
	"context"
	"net"
	"slices"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"
)

// On an install hosting people who do not trust each other (a pool), a pod
// must not reach the machines people connect to the mesh: every pod's
// traffic to a mesh address leaves through its node, which the mesh policy
// lets reach a connected machine on the ports it shares, so any pod could
// otherwise open a share meant for someone else's space. The proxy delivers
// shares from outside the cluster and is not held by this.
//
// So each Meshploy namespace in a pool keeps a second policy, apart from its
// isolation (which holds only what comes in and which an organization may
// turn off): its pods reach each other and the internet, and nothing private,
// neither the mesh nor the networks a node is on. Of the cluster's own nodes,
// at their mesh and public addresses, they reach the ports meant for them: the
// web, the API a build pushes through, a published port. What else a
// node listens on, such as its metrics, is not for a tenant's code.
// Only IPv4 is allowed out, as the clusters Meshploy makes are IPv4 only.

// MeshEgressPolicyName names the policy that keeps a pool's pods off the mesh.
const MeshEgressPolicyName = "meshploy-mesh-egress"

// MeshPrefix is the mesh's IPv4 range, Headscale's default.
const MeshPrefix = "100.64.0.0/10"

// notTheInternet are the ranges a pool's pods have no business in: the mesh,
// private networks (the pods' own gateway and the nodes' container networks
// among them) and the address cloud providers answer a machine's settings on.
var notTheInternet = []string{MeshPrefix, "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"}

// apiPort is the API's on the gateway, where a pool's builds push their images
// (package registryguard). The registry's own port is not open to pods.
const apiPort = 4000

// nodePorts are what a pool's pods reach on the cluster's nodes.
func nodePorts() []networkingv1.NetworkPolicyPort {
	tcp, udp := corev1.ProtocolTCP, corev1.ProtocolUDP
	port := func(proto *corev1.Protocol, first, last int32) networkingv1.NetworkPolicyPort {
		p := intstr.FromInt32(first)
		out := networkingv1.NetworkPolicyPort{Protocol: proto, Port: &p}
		if last > first {
			out.EndPort = &last
		}
		return out
	}
	return []networkingv1.NetworkPolicyPort{
		port(&tcp, 80, 0), port(&tcp, 443, 0), port(&udp, 443, 0),
		port(&tcp, apiPort, 0),
		port(&tcp, 30000, 32767), port(&udp, 30000, 32767), // published ports
	}
}

// MeshEgressPolicy is the policy for one namespace. nodes are the cluster
// nodes' addresses, on the mesh and public, one IPv4 each. api are the API
// container's own: its port is published by the container engine, so on the
// gateway a packet to it is on its way there by the time a policy reads it.
func MeshEgressPolicy(namespace string, nodes, api []string) *networkingv1.NetworkPolicy {
	nodes = slices.Compact(slices.Sorted(slices.Values(nodes)))
	outside := slices.Clone(notTheInternet)
	_, mesh, _ := net.ParseCIDR(MeshPrefix)
	for _, ip := range nodes {
		if !mesh.Contains(net.ParseIP(ip)) {
			outside = append(outside, ip+"/32")
		}
	}
	each := func(ips []string) []networkingv1.NetworkPolicyPeer {
		var to []networkingv1.NetworkPolicyPeer
		for _, ip := range ips {
			to = append(to, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: ip + "/32"}})
		}
		return to
	}
	rules := []networkingv1.NetworkPolicyEgressRule{
		// Every pod in the cluster: what Services and DNS lead to.
		{To: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{}}}},
		{To: []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: outside}}}},
	}
	if len(nodes) > 0 {
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{To: each(nodes), Ports: nodePorts()})
	}
	if len(api) > 0 {
		tcp, port := corev1.ProtocolTCP, intstr.FromInt32(apiPort)
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{To: each(api),
			Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &port}}})
	}
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name: MeshEgressPolicyName, Namespace: namespace,
			Labels: map[string]string{"managed-by": "meshploy"},
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress:      rules,
		},
	}
}

// ApplyMeshEgress puts a namespace's mesh egress policy in place, or brings
// it up to date.
func ApplyMeshEgress(ctx context.Context, client kubernetes.Interface, namespace string, nodes, api []string) error {
	return applyPolicy(ctx, client, MeshEgressPolicy(namespace, nodes, api))
}

// RemoveMeshEgress takes a namespace's mesh egress policy away.
func RemoveMeshEgress(ctx context.Context, client kubernetes.Interface, namespace string) error {
	err := client.NetworkingV1().NetworkPolicies(namespace).Delete(ctx, MeshEgressPolicyName, metav1.DeleteOptions{})
	if k8serrors.IsNotFound(err) {
		return nil
	}
	return err
}

// MeshEgressNamespaces are the namespaces that hold the mesh egress policy.
func MeshEgressNamespaces(ctx context.Context, client kubernetes.Interface) (map[string]bool, error) {
	return namespacesWithPolicy(ctx, client, MeshEgressPolicyName)
}

// NodeMeshAddresses are the nodes' addresses inside the mesh's range: a
// Meshploy node joins the cluster on its mesh address.
func NodeMeshAddresses(ctx context.Context, client kubernetes.Interface) ([]string, error) {
	_, mesh, _ := net.ParseCIDR(MeshPrefix)
	nodes, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range nodes.Items {
		for _, a := range n.Status.Addresses {
			if a.Type != corev1.NodeInternalIP && a.Type != corev1.NodeExternalIP {
				continue
			}
			if ip := net.ParseIP(a.Address); ip != nil && mesh.Contains(ip) {
				out = append(out, ip.String())
			}
		}
	}
	return out, nil
}

// applyPolicy creates a Meshploy policy, or brings it up to date.
func applyPolicy(ctx context.Context, client kubernetes.Interface, want *networkingv1.NetworkPolicy) error {
	policies := client.NetworkingV1().NetworkPolicies(want.Namespace)
	have, err := policies.Get(ctx, want.Name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		_, err = policies.Create(ctx, want, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	if equality.Semantic.DeepEqual(have.Spec, want.Spec) && have.Labels["managed-by"] == "meshploy" {
		return nil
	}
	have.Labels, have.Spec = want.Labels, want.Spec
	_, err = policies.Update(ctx, have, metav1.UpdateOptions{})
	return err
}

// namespacesWithPolicy are the namespaces holding the Meshploy policy named.
func namespacesWithPolicy(ctx context.Context, client kubernetes.Interface, name string) (map[string]bool, error) {
	list, err := client.NetworkingV1().NetworkPolicies("").List(ctx, metav1.ListOptions{LabelSelector: "managed-by=meshploy"})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range list.Items {
		if p.Name == name {
			out[p.Namespace] = true
		}
	}
	return out, nil
}
