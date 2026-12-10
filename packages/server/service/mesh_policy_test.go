package service_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	meshdb "github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/service"
)

var updateGolden = flag.Bool("update", false, "rewrite golden files")

// A small install: a gateway, a worker, an admin's laptop, a member's laptop
// granted one database, a laptop nobody owns, and a machine of another
// organisation's member.
func meshFixture() service.MeshInputs {
	org := uuid.MustParse("00000000-0000-0000-0000-0000000000a1")
	other := uuid.MustParse("00000000-0000-0000-0000-0000000000a2")
	admin := uuid.MustParse("00000000-0000-0000-0000-0000000000b1")
	member := uuid.MustParse("00000000-0000-0000-0000-0000000000b2")
	stranger := uuid.MustParse("00000000-0000-0000-0000-0000000000b3")
	id := func(n string) uuid.UUID { return uuid.MustParse("00000000-0000-0000-0000-0000000000" + n) }
	return service.MeshInputs{
		Nodes: []service.MeshNode{
			{ID: id("c1"), OrgID: org, Name: "gw-1", IP: "100.64.0.1", Kind: service.MeshGateway},
			{ID: id("c2"), OrgID: org, Name: "worker-1", IP: "100.64.0.2", Kind: service.MeshCluster},
			{ID: id("c3"), OrgID: org, Name: "Asha's MacBook", IP: "100.64.0.3", Kind: service.MeshConnected, OwnerID: &admin},
			{ID: id("c4"), OrgID: org, Name: "ravi-laptop", IP: "100.64.0.4", Kind: service.MeshConnected, OwnerID: &member},
			{ID: id("c5"), OrgID: org, Name: "old-box", IP: "100.64.0.5", Kind: service.MeshConnected},
			{ID: id("c6"), OrgID: other, Name: "elsewhere", IP: "100.64.0.6", Kind: service.MeshConnected, OwnerID: &stranger},
			{ID: id("c7"), OrgID: org, Name: "joining", Kind: service.MeshCluster},
		},
		Members: []service.MeshMember{
			{OrgID: org, UserID: admin, Name: "asha", Role: meshdb.RoleAdmin},
			{OrgID: org, UserID: member, Name: "ravi", Role: meshdb.RoleMember},
			{OrgID: other, UserID: stranger, Name: "sam", Role: meshdb.RoleMember},
		},
		Grants: []service.MeshGrant{
			{UserID: member, What: "postgres in shop", NodePorts: []int{31432}, GatewayPorts: []int{5433}},
		},
	}
}

// The rendered policy is a checked-in file a reviewer can read: a change to
// what the mesh allows shows as a diff of it.
func TestTheMeshPolicyRendersAsReviewed(t *testing.T) {
	got, err := service.BuildMeshPolicy(meshFixture()).Headscale()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "mesh_policy.golden.json")
	if *updateGolden {
		if err := os.WriteFile(path, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to write it)", err)
	}
	if strings.TrimSpace(string(want)) != strings.TrimSpace(string(got)) {
		t.Errorf("the policy changed; review it and run with -update:\n%s", got)
	}
}

// What each machine may reach, as the report says it.
func TestEachMachineReachesWhatItsOwnerMayUse(t *testing.T) {
	p := service.BuildMeshPolicy(meshFixture())
	byName := map[string]service.MeshMachine{}
	for _, m := range p.Machines {
		byName[m.Name] = m
	}
	reaches := func(machine, to string, port int) bool {
		for _, r := range byName[machine].Reaches {
			if r.To == "every machine" || strings.Contains(r.To, to) {
				if len(r.Ports) == 0 && r.To == "every machine" {
					return true
				}
				for _, p := range r.Ports {
					if p == port {
						return true
					}
				}
				if len(r.Ports) == 0 && strings.Contains(r.To, to) {
					return true
				}
			}
		}
		return false
	}

	if !byName["Asha's MacBook"].Everything || byName["Asha's MacBook"].OwnerName != "asha" {
		t.Errorf("an admin's machine should reach everything: %+v", byName["Asha's MacBook"])
	}
	// Everything is their own organisation's: never another's machines.
	for _, r := range p.Rules {
		if contains(r.From, hostOf(p, "Asha's MacBook")) && containsDest(r.To, hostOf(p, "elsewhere")) {
			t.Errorf("an admin's machine reaches another organisation's: %+v", r)
		}
	}
	if byName["ravi-laptop"].Everything {
		t.Error("a member's machine reaches everything")
	}
	if !reaches("ravi-laptop", "worker-1", 31432) || !reaches("ravi-laptop", "gw-1", 5433) {
		t.Errorf("a member's machine should reach its database's ports: %+v", byName["ravi-laptop"].Reaches)
	}
	if reaches("ravi-laptop", "worker-1", 22) || reaches("ravi-laptop", "worker-1", 5432) {
		t.Errorf("a member's machine reaches other ports on the database's machines: %+v", byName["ravi-laptop"].Reaches)
	}
	if reaches("old-box", "worker-1", 31432) || !reaches("old-box", "gw-1", 53) {
		t.Errorf("a machine with no owner should reach only the gateway's basics: %+v", byName["old-box"].Reaches)
	}
	if !reaches("worker-1", "gw-1", 6443) || !reaches("gw-1", "ravi-laptop", 22) {
		t.Error("the cluster's own traffic is not allowed")
	}
	// Another organisation's member, granted nothing here, reaches none of it.
	if reaches("elsewhere", "worker-1", 31432) || byName["elsewhere"].Everything {
		t.Errorf("another organisation's machine reaches this one's: %+v", byName["elsewhere"].Reaches)
	}
	if hostOf(p, "joining") != "" {
		t.Error("a machine not yet on the mesh was given an address")
	}
}

func hostOf(p service.MeshPolicy, name string) string {
	for _, m := range p.Machines {
		if m.Name == name && m.IP != "" {
			for h, ip := range p.Hosts {
				if ip == m.IP+"/32" {
					return h
				}
			}
		}
	}
	return ""
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func containsDest(ds []service.MeshDest, host string) bool {
	for _, d := range ds {
		if d.Host == host {
			return true
		}
	}
	return false
}

// A machine joining is unknown until it registers, and registers through the
// gateway's API over the mesh: every machine may reach the gateway's DNS and
// API, whether Meshploy knows it or not.
func TestAMachineNotYetRegisteredCanRegister(t *testing.T) {
	b, err := service.BuildMeshPolicy(meshFixture()).Headscale()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"src": [
        "*"
      ],
      "dst": [
        "gw-1-00c1:53",
        "gw-1-00c1:4000"`) {
		t.Errorf("the gateway's DNS and API are not open to every machine:\n%s", b)
	}
}

// Through a cluster agent the API runs on a machine of its own: every machine
// registers through it there, it reaches every machine, and the gateway (the
// edge) keeps its DNS but has no API port to open.
func TestAnAPIApartFromTheGatewayIsOnThePolicy(t *testing.T) {
	in := meshFixture()
	in.API = &service.MeshAPI{IP: "100.64.0.9", Port: 4100}
	p := service.BuildMeshPolicy(in)
	if p.Hosts["meshploy-api"] != "100.64.0.9/32" {
		t.Fatalf("the API's machine is not a host: %v", p.Hosts)
	}
	b, err := p.Headscale()
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		`"src": [
        "*"
      ],
      "dst": [
        "meshploy-api:4100"
      ]`,
		`"src": [
        "meshploy-api"
      ],
      "dst": [
        "asha-s-macbook-00c3:*",`,
		`"dst": [
        "gw-1-00c1:53"
      ]`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "gw-1-00c1:4000") {
		t.Errorf("the gateway's API port is open with the API elsewhere:\n%s", s)
	}
}

// A pool: one organisation hosting two people's projects side by side. Its
// operator (an admin) has a laptop; Noor shares port 3000 and 8080 from hers;
// Kai shares nothing; a machine nobody owns; a network rule from every
// connected machine to Kai's laptop, and a grant of Noor's on a database,
// neither of which a pool honours.
func meshPoolFixture() service.MeshInputs {
	org := uuid.MustParse("00000000-0000-0000-0000-0000000000a1")
	operator := uuid.MustParse("00000000-0000-0000-0000-0000000000b1")
	noor := uuid.MustParse("00000000-0000-0000-0000-0000000000b2")
	kai := uuid.MustParse("00000000-0000-0000-0000-0000000000b3")
	id := func(n string) uuid.UUID { return uuid.MustParse("00000000-0000-0000-0000-0000000000" + n) }
	return service.MeshInputs{
		Pool: true,
		Nodes: []service.MeshNode{
			{ID: id("c1"), OrgID: org, Name: "pool-gw", IP: "100.64.0.1", Kind: service.MeshGateway},
			{ID: id("c2"), OrgID: org, Name: "pool-worker", IP: "100.64.0.2", Kind: service.MeshCluster},
			{ID: id("c3"), OrgID: org, Name: "ops-laptop", IP: "100.64.0.3", Kind: service.MeshConnected, OwnerID: &operator},
			{ID: id("c4"), OrgID: org, Name: "noor-mac", IP: "100.64.0.4", Kind: service.MeshConnected, OwnerID: &noor, Shared: []int{3000, 8080}},
			{ID: id("c5"), OrgID: org, Name: "kai-pc", IP: "100.64.0.5", Kind: service.MeshConnected, OwnerID: &kai},
			{ID: id("c6"), OrgID: org, Name: "stray", IP: "100.64.0.6", Kind: service.MeshConnected},
		},
		Members: []service.MeshMember{
			{OrgID: org, UserID: operator, Name: "ops", Role: meshdb.RoleAdmin},
			{OrgID: org, UserID: noor, Name: "noor", Role: meshdb.RoleMember},
			{OrgID: org, UserID: kai, Name: "kai", Role: meshdb.RoleMember},
		},
		Grants: []service.MeshGrant{
			{UserID: noor, What: "postgres in noor-space", NodePorts: []int{31432}, GatewayPorts: []int{5433}},
		},
		Rules: []service.MeshNetRule{
			{ID: id("d1"), OrgID: org, FromKind: meshdb.MeshRuleFromAll, ToNodeID: id("c5"), Note: "everyone to kai"},
		},
	}
}

func TestThePoolPolicyRendersAsReviewed(t *testing.T) {
	got, err := service.BuildMeshPolicy(meshPoolFixture()).Headscale()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "mesh_policy_pool.golden.json")
	if *updateGolden {
		if err := os.WriteFile(path, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to write it)", err)
	}
	if strings.TrimSpace(string(want)) != strings.TrimSpace(string(got)) {
		t.Errorf("the pool policy changed; review it and run with -update:\n%s", got)
	}
}

// meshAllows says whether the policy's Headscale rules let from reach to on
// port: what Headscale would enforce, read from the rendered rules rather
// than the report.
func meshAllows(t *testing.T, p service.MeshPolicy, from, to string, port int) bool {
	t.Helper()
	src, dst := hostOf(p, from), hostOf(p, to)
	if src == "" || dst == "" {
		t.Fatalf("no host for %q or %q", from, to)
	}
	for _, r := range p.Rules {
		if !contains(r.From, src) && !contains(r.From, "*") {
			continue
		}
		for _, d := range r.To {
			if d.Host != dst {
				continue
			}
			if len(d.Ports) == 0 {
				return true
			}
			for _, x := range d.Ports {
				if x == port {
					return true
				}
			}
		}
	}
	return false
}

// In a pool nobody's machine reaches another's, the cluster's machines reach
// no connected machine, and the gateway reaches a machine only on what it
// shares.
func TestAPoolKeepsConnectedMachinesApart(t *testing.T) {
	p := service.BuildMeshPolicy(meshPoolFixture())
	laptops := []string{"ops-laptop", "noor-mac", "kai-pc", "stray"}

	// The gateway forwards Noor's shares, and nothing else of any laptop's.
	for _, port := range []int{3000, 8080} {
		if !meshAllows(t, p, "pool-gw", "noor-mac", port) {
			t.Errorf("the gateway cannot reach noor-mac:%d, which she shares", port)
		}
	}
	for _, port := range []int{22, 9100, 5432, 3001} {
		if meshAllows(t, p, "pool-gw", "noor-mac", port) {
			t.Errorf("the gateway reaches noor-mac:%d, which she does not share", port)
		}
	}
	for _, l := range []string{"kai-pc", "stray", "ops-laptop"} {
		if meshAllows(t, p, "pool-gw", l, 22) || meshAllows(t, p, "pool-gw", l, 3000) {
			t.Errorf("the gateway reaches %s, which shares nothing", l)
		}
	}

	// The cluster's machines, where every tenant's pods run, reach no laptop.
	for _, l := range laptops {
		for _, port := range []int{22, 3000, 5432} {
			if meshAllows(t, p, "pool-worker", l, port) {
				t.Errorf("a worker reaches %s:%d", l, port)
			}
		}
	}

	// No laptop reaches another, whatever its owner's role, the network rule
	// to Kai's included.
	for _, a := range laptops {
		for _, b := range laptops {
			if a == b {
				continue
			}
			for _, port := range []int{22, 3000, 8080} {
				if meshAllows(t, p, a, b, port) {
					t.Errorf("%s reaches %s:%d", a, b, port)
				}
			}
		}
	}

	// A member's laptop reaches the gateway's DNS, API and web ports, and no
	// worker: the granted database's ports included.
	for _, port := range []int{53, 4000, 80, 443} {
		if !meshAllows(t, p, "noor-mac", "pool-gw", port) {
			t.Errorf("noor-mac cannot reach the gateway on %d", port)
		}
	}
	if meshAllows(t, p, "noor-mac", "pool-gw", 5433) || meshAllows(t, p, "noor-mac", "pool-worker", 31432) {
		t.Error("a grant opened the cluster's ports in a pool")
	}
	if meshAllows(t, p, "noor-mac", "pool-gw", 22) || meshAllows(t, p, "noor-mac", "pool-worker", 10250) {
		t.Error("a member's laptop reaches more of the cluster than the gateway's basics")
	}

	// A machine nobody owns gets the basics only.
	if !meshAllows(t, p, "stray", "pool-gw", 53) || meshAllows(t, p, "stray", "pool-gw", 443) {
		t.Error("a machine with no owner should reach the gateway's DNS and API only")
	}

	// The operator's laptop reaches the cluster it runs, all of it.
	if !meshAllows(t, p, "ops-laptop", "pool-worker", 22) || !meshAllows(t, p, "ops-laptop", "pool-gw", 6443) {
		t.Error("the operator's laptop cannot reach the cluster")
	}

	// The cluster's own traffic is untouched.
	if !meshAllows(t, p, "pool-worker", "pool-gw", 6443) || !meshAllows(t, p, "pool-gw", "pool-worker", 10250) {
		t.Error("the cluster's own traffic is not allowed in a pool")
	}

	// No machine is marked as reaching everything.
	for _, m := range p.Machines {
		if m.Everything {
			t.Errorf("%s reaches every machine in a pool", m.Name)
		}
	}
}

// Through a cluster agent the API's machine reaches the cluster and, in a
// pool, no connected machine.
func TestAPoolKeepsTheAPIOffConnectedMachines(t *testing.T) {
	in := meshPoolFixture()
	in.API = &service.MeshAPI{IP: "100.64.0.9", Port: 4100}
	p := service.BuildMeshPolicy(in)
	for _, r := range p.Rules {
		if !contains(r.From, "meshploy-api") {
			continue
		}
		for _, l := range []string{"noor-mac", "kai-pc", "ops-laptop", "stray"} {
			if containsDest(r.To, hostOf(p, l)) {
				t.Errorf("the API reaches %s in a pool: %+v", l, r)
			}
		}
		if !containsDest(r.To, hostOf(p, "pool-worker")) {
			t.Errorf("the API does not reach the cluster: %+v", r)
		}
	}
}

// Pool mode off is exactly today's policy: the same inputs with Pool unset
// render byte for byte what they did, Shared ignored.
func TestPoolModeOffIsTodaysPolicy(t *testing.T) {
	plain := meshFixture()
	before, err := service.BuildMeshPolicy(plain).Headscale()
	if err != nil {
		t.Fatal(err)
	}
	withShares := meshFixture()
	withShares.Nodes[3].Shared = []int{3000}
	after, err := service.BuildMeshPolicy(withShares).Headscale()
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("shared ports changed the policy with pool mode off:\n%s", after)
	}
	golden, err := os.ReadFile(filepath.Join("testdata", "mesh_policy.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(golden)) != strings.TrimSpace(string(before)) {
		t.Error("pool mode off no longer renders the reviewed policy")
	}
}
