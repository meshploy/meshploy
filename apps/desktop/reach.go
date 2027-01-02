package main

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/meshploy/apps/desktop/internal/join"
	"github.com/meshploy/apps/desktop/internal/localport"
	"github.com/meshploy/packages/client"
)

// What a person reaches in a space besides its apps: the databases they may
// connect to from their machines, the ports they share from this computer,
// and what others shared with them.

// SpaceRef names a space in the window: one added directly (ID), or one an
// account reaches (Account and Workspace).
type SpaceRef struct {
	ID        string `json:"id,omitempty"`
	Account   string `json:"account,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

func (r SpaceRef) viaAccount() bool { return r.Account != "" }

// Database is a database the person may connect to from their machines:
// what to connect to and as, never its password.
type Database struct {
	Name    string `json:"name"`
	Engine  string `json:"engine"`
	Version string `json:"version,omitempty"`
	Project string `json:"project"`
	DBName  string `json:"db_name,omitempty"`
	DBUser  string `json:"db_user,omitempty"`
	// Address is host:port on the space's network, the first way in.
	Address string `json:"address"`
	Why     string `json:"why"`
}

// databasesOf keeps the databases of what a person may reach, each at its
// first endpoint, ordered by project and name.
func databasesOf(list []client.Reachable) []Database {
	out := []Database{}
	for _, r := range list {
		if !r.Database || len(r.Endpoints) == 0 {
			continue
		}
		e := r.Endpoints[0]
		out = append(out, Database{Name: r.Name, Engine: r.Engine, Version: r.Version, Project: r.Project,
			DBName: r.DBName, DBUser: r.DBUser, Address: fmt.Sprintf("%s:%d", e.Host, e.Port), Why: r.Why})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Project != out[j].Project {
			return out[i].Project < out[j].Project
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// Databases are the databases the person may connect to from their machines
// in a space. Through an account whose plane does not offer it yet, none.
func (a *App) Databases(ref SpaceRef) ([]Database, error) {
	var reach client.MyReach
	if ref.viaAccount() {
		if err := a.call(ref.Account, ref.Workspace, "list_my_reach", map[string]any{}, &reach); err != nil {
			if tooOld(err) {
				return []Database{}, nil
			}
			return nil, err
		}
		return databasesOf(reach.Reachable), nil
	}
	sp, c, err := a.signedClient(ref.ID)
	if err != nil {
		return nil, err
	}
	if reach, err = c.MyReach(sp.OrgID); err != nil {
		if isNotFound(err) {
			// An install too old to answer it.
			return []Database{}, nil
		}
		return nil, err
	}
	return databasesOf(reach.Reachable), nil
}

// Share is one share as the window shows it.
type Share struct {
	ID       string   `json:"id"`
	URL      string   `json:"url"`
	Hostname string   `json:"hostname"`
	Public   bool     `json:"public"`
	Port     int      `json:"port"`
	Machine  string   `json:"machine"`
	Online   bool     `json:"online"`
	With     []string `json:"with"`
	Owner    string   `json:"owner"`
	// Ends is when it stops by itself, RFC 3339; empty when kept until
	// stopped.
	Ends string `json:"ends,omitempty"`
}

// Shares are a space's shares as this computer sees them: the person's own
// from this computer, and those others made with them.
type Shares struct {
	// Joined says this computer is a machine of the space, which it shares
	// from; Machine is its name there.
	FromHere []Share `json:"from_here"`
	WithMe   []Share `json:"with_me"`
}

func shareOf(s client.PortShare) Share {
	out := Share{ID: s.ID, URL: s.URL, Hostname: s.Hostname, Public: s.Public, Port: s.Port, Machine: s.NodeName,
		Online: s.NodeOnline, With: s.With, Owner: s.Owner}
	if out.With == nil {
		out.With = []string{}
	}
	if s.ExpiresAt != nil {
		out.Ends = s.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return out
}

// thisMachine is how this computer is named among a space's machines: its
// node ID when /etc/meshploy/node.conf is readable (it is root's), else the
// name it joined with.
func (a *App) thisMachine() (id, name string) {
	if b, err := os.ReadFile("/etc/meshploy/node.conf"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "NODE_ID="); ok {
				id = strings.Trim(v, `"'`)
			}
		}
	}
	return id, join.ThisNode(a.hostname)
}

// fromHere keeps the shares made from this computer.
func fromHere(list []client.PortShare, id, name string) []Share {
	out := []Share{}
	for _, s := range list {
		if (id != "" && s.NodeID == id) || (id == "" && strings.EqualFold(s.NodeName, name)) {
			out = append(out, shareOf(s))
		}
	}
	return out
}

// Shares lists a space's shares as this computer sees them.
func (a *App) Shares(ref SpaceRef) (Shares, error) {
	var mine, withMe []client.PortShare
	if ref.viaAccount() {
		if err := a.call(ref.Account, ref.Workspace, "list_port_shares", map[string]any{}, &mine); err != nil {
			if tooOld(err) {
				return Shares{FromHere: []Share{}, WithMe: []Share{}}, nil
			}
			return Shares{}, err
		}
		if err := a.call(ref.Account, ref.Workspace, "list_port_shares", map[string]any{"with_me": true}, &withMe); err != nil && !tooOld(err) {
			return Shares{}, err
		}
	} else {
		sp, c, err := a.signedClient(ref.ID)
		if err != nil {
			return Shares{}, err
		}
		if mine, err = c.ListPortShares(sp.OrgID, false); err != nil {
			if isNotFound(err) {
				return Shares{FromHere: []Share{}, WithMe: []Share{}}, nil
			}
			return Shares{}, err
		}
		withMe, _ = c.ListPortSharesWithMe(sp.OrgID)
	}
	id, name := a.thisMachine()
	out := Shares{FromHere: fromHere(mine, id, name), WithMe: []Share{}}
	for _, s := range withMe {
		out.WithMe = append(out.WithMe, shareOf(s))
	}
	return out, nil
}

// ShareForm is what the window's Share a port form sends.
type ShareForm struct {
	Port   int      `json:"port"`
	With   []string `json:"with"`
	Public bool     `json:"public"`
	Name   string   `json:"name"`
	// For is how long: 1h, 8h, 24h or 7d; UntilStopped keeps it with no end.
	For          string `json:"for"`
	UntilStopped bool   `json:"until_stopped"`
}

// SharePort shares a port of this computer in a space.
func (a *App) SharePort(ref SpaceRef, f ShareForm) (Share, error) {
	if f.Port < 1 || f.Port > 65535 {
		return Share{}, errors.New("a port is a number from 1 to 65535")
	}
	if err := localport.Check(f.Port); err != nil {
		return Share{}, err
	}
	id, name := a.thisMachine()
	node := id
	if node == "" {
		node = name
	}
	defer a.changed()
	if ref.viaAccount() {
		args := map[string]any{"node": node, "port": f.Port, "public": f.Public, "name": f.Name,
			"for": f.For, "until_stopped": f.UntilStopped, "with": strings.Join(f.With, ",")}
		var s client.PortShare
		if err := a.call(ref.Account, ref.Workspace, "share_port", args, &s); err != nil {
			return Share{}, err
		}
		return shareOf(s), nil
	}
	sp, c, err := a.signedClient(ref.ID)
	if err != nil {
		return Share{}, err
	}
	s, err := c.CreatePortShare(sp.OrgID, client.PortShareBody{Node: node, Port: f.Port, With: f.With, Public: f.Public,
		Name: f.Name, For: f.For, UntilStopped: f.UntilStopped})
	if err != nil {
		return Share{}, err
	}
	return shareOf(*s), nil
}

// ExtendShare gives a share a new end, from now, or none.
func (a *App) ExtendShare(ref SpaceRef, shareID, forDuration string, untilStopped bool) (Share, error) {
	defer a.changed()
	if ref.viaAccount() {
		var s client.PortShare
		err := a.call(ref.Account, ref.Workspace, "extend_port_share",
			map[string]any{"share_id": shareID, "for": forDuration, "until_stopped": untilStopped}, &s)
		return shareOf(s), err
	}
	sp, c, err := a.signedClient(ref.ID)
	if err != nil {
		return Share{}, err
	}
	s, err := c.ExtendPortShare(sp.OrgID, shareID, forDuration, untilStopped)
	if err != nil {
		return Share{}, err
	}
	return shareOf(*s), nil
}

// StopShare stops a share.
func (a *App) StopShare(ref SpaceRef, shareID string) error {
	defer a.changed()
	if ref.viaAccount() {
		return a.call(ref.Account, ref.Workspace, "stop_port_share", map[string]any{"share_id": shareID}, nil)
	}
	sp, c, err := a.signedClient(ref.ID)
	if err != nil {
		return err
	}
	return c.StopPortShare(sp.OrgID, shareID)
}

// toolMissing is an account plane that does not offer a tool yet.
func toolMissing(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "tool") && (strings.Contains(m, "not found") || strings.Contains(m, "unknown"))
}

// tooOld is a call, through an account, that the account plane or the
// space behind it cannot answer yet: the plane has no such tool, or the
// space's API, older than the tool, answers 404. Its section stays empty
// instead of the window showing the error.
func tooOld(err error) bool { return toolMissing(err) || isNotFound(err) }

// isNotFound is an install that answers 404: too old to have the endpoint.
func isNotFound(err error) bool {
	return strings.Contains(err.Error(), "404")
}
