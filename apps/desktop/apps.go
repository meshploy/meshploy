package main

import (
	"sort"
	"strings"
)

// An app is what a person opens: the service a space's routes lead to, with
// every address it answers at. A space lists routes, and one site is often
// several of them (pnath.com and www.pnath.com), so the window groups them.

// Address is one hostname an app answers at.
type Address struct {
	Hostname string `json:"hostname"`
	URL      string `json:"url"`
	// Internal is answered on the space's mesh only.
	Internal bool `json:"internal"`
	// Redirect is an address that sends its visitors on to the app's own.
	Redirect bool `json:"redirect,omitempty"`
	// Paused is an address kept and not served.
	Paused bool `json:"paused,omitempty"`
}

// OpenApp is one app: named after its service, or after its hostname when
// its routes lead to no service (a node's port, an outside address).
type OpenApp struct {
	Name    string `json:"name"`
	Project string `json:"project"`
	// Named is an app named after its service.
	Named bool `json:"named"`
	// URL is the address Open uses: the main one.
	URL string `json:"url"`
	// Addresses are the app's own, served ones first with the main one at
	// the head, then those redirecting to it, then the paused ones.
	Addresses []Address `json:"addresses"`
	// Internal is an app answered on the space's mesh alone: every address
	// it is served at is internal.
	Internal bool `json:"internal"`
}

// Apps are a space's apps: the ones that answer at some address, the ones
// paused at every address, and redirects whose destination the space did
// not say.
type Apps struct {
	Open      []OpenApp `json:"open"`
	Paused    []OpenApp `json:"paused"`
	Redirects []Address `json:"redirects"`
}

// routeInfo is one route as the grouping needs it.
type routeInfo struct {
	ID        string
	Hostname  string
	ProjectID string
	Project   string
	// ServiceID and ServiceName are the service its main rule leads to;
	// empty when it leads to none, or to one the person cannot see.
	ServiceID   string
	ServiceName string
	// Redirect is a route whose main rule redirects, to the route
	// RedirectTo names when the space said which.
	Redirect   bool
	RedirectTo string
	Internal   bool
	Published  bool
	// Share is a share made with meshploy share: listed with the shares,
	// not as an app.
	Share bool
}

// groupApps makes apps of routes. The routes leading to one service in one
// project are one app; a route leading to no service is an app of its own; a
// redirect joins the app of the route it leads to. An app with an address
// served is open, its paused addresses shown with it; an app paused at every
// address is apart.
func groupApps(routes []routeInfo) Apps {
	byID := map[string]routeInfo{}
	kept := routes[:0:0]
	for _, r := range routes {
		if !r.Share {
			kept = append(kept, r)
		}
	}
	routes = kept
	for _, r := range routes {
		if r.ID != "" {
			byID[r.ID] = r
		}
	}
	// home is the route a redirect ends at, following a chain a few steps.
	home := func(r routeInfo) (routeInfo, bool) {
		for i := 0; i < 5 && r.Redirect; i++ {
			next, ok := byID[r.RedirectTo]
			if !ok {
				return r, false
			}
			r = next
		}
		return r, !r.Redirect
	}
	key := func(r routeInfo) string {
		if r.ServiceID != "" {
			return "svc:" + r.ProjectID + "/" + r.ServiceID
		}
		return "host:" + r.Hostname
	}

	apps := map[string]*OpenApp{}
	var order []string
	var redirects []Address
	for _, r := range routes {
		dest := r
		if r.Redirect {
			d, ok := home(r)
			if !ok {
				redirects = append(redirects, Address{Hostname: r.Hostname, URL: "https://" + r.Hostname,
					Internal: r.Internal, Redirect: true, Paused: !r.Published})
				continue
			}
			dest = d
		}
		k := key(dest)
		a, ok := apps[k]
		if !ok {
			a = &OpenApp{Name: dest.Hostname, Project: dest.Project}
			if dest.ServiceID != "" && dest.ServiceName != "" {
				a.Name, a.Named = dest.ServiceName, true
			}
			apps[k] = a
			order = append(order, k)
		}
		a.Addresses = append(a.Addresses, Address{Hostname: r.Hostname, URL: "https://" + r.Hostname,
			Internal: r.Internal, Redirect: r.Redirect, Paused: !r.Published})
	}

	var out Apps
	for _, k := range order {
		a := apps[k]
		sort.SliceStable(a.Addresses, func(i, j int) bool { return addressFirst(a.Addresses[i], a.Addresses[j]) })
		served := a.Addresses[0]
		if served.Paused || served.Redirect {
			// No own address is served: the app is paused, opened at nothing.
			a.URL = ""
			out.Paused = append(out.Paused, *a)
			continue
		}
		a.URL = served.URL
		a.Internal = true
		for _, ad := range a.Addresses {
			if !ad.Paused && !ad.Redirect && !ad.Internal {
				a.Internal = false
			}
		}
		out.Open = append(out.Open, *a)
	}
	sortApps(out.Open)
	sortApps(out.Paused)
	sort.SliceStable(redirects, func(i, j int) bool { return redirects[i].Hostname < redirects[j].Hostname })
	out.Redirects = redirects
	if out.Open == nil {
		out.Open = []OpenApp{}
	}
	if out.Paused == nil {
		out.Paused = []OpenApp{}
	}
	if out.Redirects == nil {
		out.Redirects = []Address{}
	}
	return out
}

func sortApps(apps []OpenApp) {
	sort.SliceStable(apps, func(i, j int) bool {
		ni, nj := strings.ToLower(apps[i].Name), strings.ToLower(apps[j].Name)
		if ni != nj {
			return ni < nj
		}
		return apps[i].Project < apps[j].Project
	})
}

// addressFirst orders an app's addresses: its own served ones, then those
// redirecting to it, then paused ones; within each, mainFirst.
func addressFirst(a, b Address) bool {
	rank := func(x Address) int {
		switch {
		case x.Paused:
			return 2
		case x.Redirect:
			return 1
		}
		return 0
	}
	if rank(a) != rank(b) {
		return rank(a) < rank(b)
	}
	return mainFirst(a, b)
}

// mainFirst orders addresses with the one Open uses first: a public one
// before an internal one, one without "www." before one with it, then the
// shortest, then by name.
func mainFirst(a, b Address) bool {
	if a.Internal != b.Internal {
		return !a.Internal
	}
	aw, bw := strings.HasPrefix(a.Hostname, "www."), strings.HasPrefix(b.Hostname, "www.")
	if aw != bw {
		return !aw
	}
	if len(a.Hostname) != len(b.Hostname) {
		return len(a.Hostname) < len(b.Hostname)
	}
	return a.Hostname < b.Hostname
}
