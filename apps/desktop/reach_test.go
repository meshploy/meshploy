package main

import (
	"errors"
	"testing"
	"time"

	"github.com/meshploy/packages/client"
)

// Databases are what a person may reach that is a database and answers
// somewhere, at its first endpoint, by project then name.
func TestDatabasesOf(t *testing.T) {
	got := databasesOf([]client.Reachable{
		{Name: "orders-db", Database: true, Engine: "postgres", Project: "shop", DBName: "orders", DBUser: "shop",
			Endpoints: []client.ReachEndpoint{{Host: "100.64.0.1", Port: 15432, On: "gateway"}, {Host: "100.64.0.1", Port: 31432}}},
		{Name: "cache", Database: true, Engine: "redis", Project: "ops", Endpoints: []client.ReachEndpoint{{Host: "100.64.0.1", Port: 30379}}},
		{Name: "grpc-api", Project: "shop", Endpoints: []client.ReachEndpoint{{Host: "100.64.0.1", Port: 30900}}},
		{Name: "unpublished", Database: true, Project: "shop"},
	})
	if len(got) != 2 || got[0].Name != "cache" || got[1].Address != "100.64.0.1:15432" || got[1].DBUser != "shop" {
		t.Fatalf("%+v", got)
	}
}

// The shares from this computer are those of its machine: by node ID when
// it is known, else by the name it joined with.
func TestFromHere(t *testing.T) {
	end := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	list := []client.PortShare{
		{ID: "a", NodeID: "n1", NodeName: "laptop", Port: 3000, ExpiresAt: &end},
		{ID: "b", NodeID: "n2", NodeName: "desktop", Port: 8080},
	}
	if got := fromHere(list, "n1", "whatever"); len(got) != 1 || got[0].ID != "a" || got[0].Ends != "2026-12-04T10:00:00Z" || got[0].With == nil {
		t.Fatalf("by id: %+v", got)
	}
	if got := fromHere(list, "", "Desktop"); len(got) != 1 || got[0].ID != "b" || got[0].Ends != "" {
		t.Fatalf("by name: %+v", got)
	}
}

func TestTooOld(t *testing.T) {
	for _, c := range []struct {
		err  string
		want bool
	}{
		{"list_my_reach: HTTP 404: 404 page not found", true},
		{"unknown tool: list_port_shares", true},
		{"HTTP 403: forbidden", false},
	} {
		if got := tooOld(errors.New(c.err)); got != c.want {
			t.Errorf("tooOld(%q) = %v, want %v", c.err, got, c.want)
		}
	}
}
