package dnsprovider_test

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/meshploy/packages/hostagent/dnsprovider"
)

func TestZoneForPrefersTheLongestMatch(t *testing.T) {
	zones := []dnsprovider.Zone{{ID: "a", Name: "example.com"}, {ID: "b", Name: "eu.example.com"}, {ID: "c", Name: "ample.com"}}
	z, ok := dnsprovider.ZoneFor(zones, "acme.eu.example.com")
	if !ok || z.ID != "b" {
		t.Errorf("got %+v, %v", z, ok)
	}
	z, ok = dnsprovider.ZoneFor(zones, "example.com")
	if !ok || z.ID != "a" {
		t.Errorf("a zone's own name is in it: got %+v, %v", z, ok)
	}
	if _, ok = dnsprovider.ZoneFor(zones, "notexample.com"); ok {
		t.Error("a suffix that is not a parent label is not a match")
	}
}

func pointingFixture(t *testing.T) (*fakeCloudflare, dnsprovider.Provider, dnsprovider.Zone) {
	t.Helper()
	cf := &fakeCloudflare{token: "good", writable: map[string]bool{"z1": true}, records: map[string][]dnsprovider.Record{}}
	srv := httptest.NewServer(cf)
	t.Cleanup(srv.Close)
	return cf, dnsprovider.NewCloudflare("good", srv.URL), dnsprovider.Zone{ID: "z1", Name: "example.com"}
}

// Pointing a domain writes its wildcard and, with nothing there yet, the name
// itself; pointing again writes nothing more; unpointing takes away exactly
// what was written.
func TestPointAndUnpointADomain(t *testing.T) {
	cf, p, zone := pointingFixture(t)
	ctx := context.Background()

	noErr(t, dnsprovider.PointDomain(ctx, p, zone, "acme.example.com", "203.0.113.7", "meshploy:d1"))
	count(t, cf.records["z1"], 2, "pointing")
	for _, r := range cf.records["z1"] {
		if r.Type != "A" || r.Content != "203.0.113.7" || r.Comment != "meshploy:d1" {
			t.Errorf("wrote %+v", r)
		}
	}
	ok, err := dnsprovider.Pointed(ctx, p, zone, "acme.example.com", "203.0.113.7")
	noErr(t, err)
	if !ok {
		t.Error("the domain is pointed here")
	}

	noErr(t, dnsprovider.PointDomain(ctx, p, zone, "acme.example.com", "203.0.113.7", "meshploy:d1"))
	count(t, cf.records["z1"], 2, "pointing twice writes nothing twice")

	noErr(t, dnsprovider.UnpointDomain(ctx, p, zone, "acme.example.com", "meshploy:d1"))
	count(t, cf.records["z1"], 0, "unpointing")
}

// The operator's records are theirs: one already pointing the wildcard here
// is used, one pointing it elsewhere stops the add, a name with records of its
// own gets none of Meshploy's, and unpointing leaves all of them.
func TestPointingLeavesTheOperatorsRecordsAlone(t *testing.T) {
	cf, p, zone := pointingFixture(t)
	ctx := context.Background()
	cf.records["z1"] = []dnsprovider.Record{
		{ID: "op1", Type: "A", Name: "*.acme.example.com", Content: "203.0.113.7"},
		{ID: "op2", Type: "MX", Name: "acme.example.com", Content: "mail.example.com"},
	}
	noErr(t, dnsprovider.PointDomain(ctx, p, zone, "acme.example.com", "203.0.113.7", "meshploy:d1"))
	count(t, cf.records["z1"], 2, "nothing written: the wildcard already answers, and the name has records")
	noErr(t, dnsprovider.UnpointDomain(ctx, p, zone, "acme.example.com", "meshploy:d1"))
	count(t, cf.records["z1"], 2, "nothing removed that Meshploy did not write")

	cf.records["z1"] = []dnsprovider.Record{{ID: "op3", Type: "CNAME", Name: "*.other.example.com", Content: "elsewhere.net"}}
	isErr(t, dnsprovider.CanPoint(ctx, p, zone, "other.example.com", "203.0.113.7", "meshploy:d2"), dnsprovider.ErrConflict, "elsewhere.net")
	noErr(t, dnsprovider.CanPoint(ctx, p, zone, "free.example.com", "203.0.113.7", "meshploy:d2"))
	count(t, cf.records["z1"], 1, "asking writes nothing")
	err := dnsprovider.PointDomain(ctx, p, zone, "other.example.com", "203.0.113.7", "meshploy:d2")
	isErr(t, err, dnsprovider.ErrConflict, "elsewhere.net")
}

// The gateway's address moved: Meshploy's own record is replaced, not left
// beside the new one.
func TestPointingReplacesItsOwnStaleRecord(t *testing.T) {
	cf, p, zone := pointingFixture(t)
	ctx := context.Background()
	noErr(t, dnsprovider.PointDomain(ctx, p, zone, "acme.example.com", "203.0.113.7", "meshploy:d1"))
	noErr(t, dnsprovider.PointDomain(ctx, p, zone, "acme.example.com", "198.51.100.9", "meshploy:d1"))
	var wild []string
	for _, r := range cf.records["z1"] {
		if r.Name == "*.acme.example.com" {
			wild = append(wild, r.Content)
		}
	}
	if !slices.Equal(wild, []string{"198.51.100.9"}) {
		t.Errorf("the wildcard points at %v", wild)
	}
}

// On Cloudflare a regional wildcard carries every domain under it: nothing is
// written for one, and it is still pointed. A wildcard above that points
// elsewhere is no help, so the domain gets its own records as before.
func TestARegionalWildcardIsEnoughOnCloudflare(t *testing.T) {
	cf, p, zone := pointingFixture(t)
	ctx := context.Background()
	cf.records["z1"] = []dnsprovider.Record{{ID: "op", Type: "A", Name: "*.eu.example.com", Content: "203.0.113.7"}}

	noErr(t, dnsprovider.PointDomain(ctx, p, zone, "acme.eu.example.com", "203.0.113.7", "meshploy:d1"))
	count(t, cf.records["z1"], 1, "nothing written under the regional wildcard")
	ok, err := dnsprovider.Pointed(ctx, p, zone, "acme.eu.example.com", "203.0.113.7")
	noErr(t, err)
	if !ok {
		t.Error("the domain is pointed here")
	}

	cf.records["z1"] = []dnsprovider.Record{{ID: "op", Type: "A", Name: "*.eu.example.com", Content: "198.51.100.1"}}
	noErr(t, dnsprovider.PointDomain(ctx, p, zone, "acme.eu.example.com", "203.0.113.7", "meshploy:d1"))
	count(t, cf.records["z1"], 3, "a wildcard pointing elsewhere: the domain's own two")
}
