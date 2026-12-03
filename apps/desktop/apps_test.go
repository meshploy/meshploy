package main

import (
	"reflect"
	"testing"
)

// The productivity project as a real space lists it: a site on two
// addresses (one paused), five redirects to it, umami, and auth-ui paused at
// its only address. It is three apps, not ten.
func TestGroupApps(t *testing.T) {
	r := func(id, host, svc, name string, published bool) routeInfo {
		return routeInfo{ID: id, Hostname: host, ProjectID: "p1", Project: "productivity", ServiceID: svc, ServiceName: name, Published: published}
	}
	redirect := func(id, host, to string) routeInfo {
		return routeInfo{ID: id, Hostname: host, ProjectID: "p1", Project: "productivity", Redirect: true, RedirectTo: to, Published: true}
	}
	got := groupApps([]routeInfo{
		r("r1", "pritthishnath.com", "s1", "portfolio", true),
		r("r2", "portfolio.meshp.pnath.com", "s1", "portfolio", false),
		redirect("r3", "www.pritthishnath.com", "r1"),
		redirect("r4", "pnath.com", "r1"),
		redirect("r5", "www.pnath.com", "r4"), // a chain: www.pnath.com to pnath.com to the site
		redirect("r6", "pnath.in", "r1"),
		r("r7", "umami-6d5315.meshp.pnath.com", "s2", "umami", true),
		r("r8", "auth-ui.meshp.pnath.com", "s3", "auth-ui", false),
		redirect("r9", "gone.pnath.com", "elsewhere"), // leads somewhere the space did not list
		{Hostname: "printer.internal.acme.dev", ProjectID: "p2", Project: "ops", Internal: true, Published: true},
	})

	names := func(as []OpenApp) []string {
		out := []string{}
		for _, a := range as {
			out = append(out, a.Name)
		}
		return out
	}
	if n := names(got.Open); !reflect.DeepEqual(n, []string{"portfolio", "printer.internal.acme.dev", "umami"}) {
		t.Fatalf("open apps: %v", n)
	}
	site := got.Open[0]
	hosts := []string{}
	for _, a := range site.Addresses {
		hosts = append(hosts, a.Hostname)
	}
	want := []string{"pritthishnath.com", "pnath.in", "pnath.com", "www.pnath.com", "www.pritthishnath.com", "portfolio.meshp.pnath.com"}
	if site.URL != "https://pritthishnath.com" || !reflect.DeepEqual(hosts, want) {
		t.Fatalf("portfolio: %s %v", site.URL, hosts)
	}
	if !site.Addresses[1].Redirect || !site.Addresses[5].Paused || site.Addresses[0].Redirect {
		t.Fatalf("marks: %+v", site.Addresses)
	}
	if got.Open[2].Named != true || got.Open[1].Named || !got.Open[1].Internal {
		t.Fatalf("named or internal: %+v", got.Open)
	}
	if n := names(got.Paused); !reflect.DeepEqual(n, []string{"auth-ui"}) || got.Paused[0].URL != "" {
		t.Fatalf("paused: %+v", got.Paused)
	}
	if len(got.Redirects) != 1 || got.Redirects[0].Hostname != "gone.pnath.com" {
		t.Fatalf("redirects with nowhere known: %+v", got.Redirects)
	}
}

// A public address is the main one over an internal one, and a bare name
// over its www twin.
func TestMainAddress(t *testing.T) {
	got := groupApps([]routeInfo{
		{Hostname: "app.internal.acme.dev", ServiceID: "s", ServiceName: "app", Internal: true, Published: true},
		{Hostname: "www.app.acme.dev", ServiceID: "s", ServiceName: "app", Published: true},
		{Hostname: "app.acme.dev", ServiceID: "s", ServiceName: "app", Published: true},
	})
	if a := got.Open[0]; a.URL != "https://app.acme.dev" || a.Internal || a.Addresses[2].Hostname != "app.internal.acme.dev" {
		t.Fatalf("%+v", a)
	}
}

// A share is listed with the shares, never as an app.
func TestSharesAreNotApps(t *testing.T) {
	got := groupApps([]routeInfo{
		{ID: "r1", Hostname: "umami.pnath.com", ServiceID: "s", ServiceName: "umami", Published: true},
		{ID: "r2", Hostname: "3000-pritthish.internal.pnath.com", Internal: true, Published: true, Share: true},
	})
	if len(got.Open) != 1 || got.Open[0].Name != "umami" {
		t.Fatalf("%+v", got.Open)
	}
}
