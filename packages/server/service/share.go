package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	db "github.com/meshploy/packages/db"
	"gorm.io/gorm"
)

// Sharing from a machine: a member makes a port of a machine they enrolled
// themselves reachable at an address, for named people on the mesh or, where
// allowed, for anyone on the internet.
//
// A share is not an object of its own. It is a route to that machine and port
// (a Node + port target), marked with its owner, so the proxy, the mesh gate,
// grants, listing and removal all work on it as on any route. What sharing
// adds is the rules: whose machine, which name, who may open it, and how long
// it lasts.
//
// Where it lives follows the machine. A computer joined to a project
// (Node.ProjectID) shares into that project, on the domain reserved for it if
// it has one: a space's shares are its own, at its own addresses, and a
// public one counts against the project's public addresses. Any other
// machine shares into its owner's personal project, on the primary domain.

// DefaultShareFor is how long a share lasts when nobody says: forgotten shares
// are how open ports pile up.
const DefaultShareFor = 24 * time.Hour

// MaxShareFor bounds a share's lifetime short of "until stopped", which has
// to be asked for by name.
const MaxShareFor = 30 * 24 * time.Hour

// ShareService makes, lists, extends and stops shares, and stops expired ones.
type ShareService struct {
	db          *gorm.DB
	routes      *RouteService
	domains     *DomainService
	permissions *PermissionService
	// pool: the organisation's switch lets no member share publicly, as its
	// projects belong to people who do not trust each other; each project's
	// own does (MESH_POOL).
	pool bool
}

// SetPool turns pool mode on or off.
func (s *ShareService) SetPool(on bool) { s.pool = on }

// ShareInput is a share asked for.
type ShareInput struct {
	// Node is the machine, by ID or name; it must be one the caller owns.
	Node string
	Port int
	// With names the members it is shared with, by email. Private shares
	// with nobody named are the caller's own, which is a fine way to open a
	// laptop's port from a phone.
	With []string
	// Public serves it on the internet rather than on the mesh.
	Public bool
	// Name is the public address's first part, before the member's name;
	// the port when empty.
	Name string
	// For is how long it lasts; zero is DefaultShareFor. UntilStopped keeps
	// it with no end.
	For          time.Duration
	UntilStopped bool
}

// PortShare is a share as its owner sees it.
type PortShare struct {
	ID         uuid.UUID  `json:"id"`
	Hostname   string     `json:"hostname"`
	URL        string     `json:"url"`
	Public     bool       `json:"public"`
	NodeID     uuid.UUID  `json:"node_id"`
	NodeName   string     `json:"node_name"`
	NodeOnline bool       `json:"node_online"`
	Port       int        `json:"port"`
	With       []string   `json:"with"`
	Owner      string     `json:"owner"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// Errors a caller can act on.
var (
	ErrShareNotYourMachine = errors.New("you can share only from a machine of your own: one you added with a token you made")
	ErrSharePublicRefused  = errors.New("members of this organisation may not share on the internet: an owner or admin can allow it")
	ErrSharePublicInSpace  = errors.New("this space does not let its members share on the internet")
	ErrShareNoDomain       = errors.New("this workspace has no domain to give a share its address")
	ErrShareNotFound       = errors.New("no such share")
)

var shareLabelUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)

// shareLabel is s as one DNS label: lower case, letters, digits and hyphens.
func shareLabel(s string) string {
	s = shareLabelUnsafe.ReplaceAllString(strings.ToLower(s), "-")
	s = strings.Trim(s, "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	return s
}

// Create makes a share for caller in orgID.
func (s *ShareService) Create(ctx context.Context, orgID, caller uuid.UUID, in ShareInput) (*PortShare, error) {
	if in.Port < 1 || in.Port > 65535 {
		return nil, huma.Error422UnprocessableEntity("a port is between 1 and 65535")
	}
	lifetime, err := shareLifetime(in.For, in.UntilStopped)
	if err != nil {
		return nil, err
	}
	var user db.User
	if err := s.db.WithContext(ctx).First(&user, "id = ?", caller).Error; err != nil {
		return nil, err
	}
	node, err := s.callersMachine(ctx, orgID, caller, in.Node)
	if err != nil {
		return nil, err
	}
	admin, err := s.permissions.IsAdminOrOwner(ctx, orgID, caller)
	if err != nil {
		return nil, err
	}
	with, err := s.members(ctx, orgID, caller, in.With)
	if err != nil {
		return nil, err
	}
	if in.Public && len(with) > 0 {
		return nil, huma.Error422UnprocessableEntity("a public share is open to anyone: name people only on a private one")
	}
	project, domain, err := s.place(ctx, orgID, &user, node, admin, in.Public)
	if err != nil {
		return nil, err
	}

	member := shareLabel(user.Username)
	if member == "" {
		member = "member"
	}
	first := fmt.Sprintf("%d", in.Port)
	zone := db.RouteZoneInternal
	if in.Public {
		zone = db.RouteZonePublic
		if n := shareLabel(in.Name); n != "" {
			first = n
		}
	}
	base := first + "-" + member

	// The address is derived, never typed; a name taken by another route
	// gets the first free suffix, as two shares of one port do.
	var route *db.Route
	for i := 1; i <= 20; i++ {
		sub := base
		if i > 1 {
			sub = fmt.Sprintf("%s-%d", base, i)
		}
		if s.taken(ctx, hostnameFor(zone, sub, domain)) {
			continue
		}
		route, err = s.routes.Create(ctx, CreateRouteInput{OrgID: orgID, ProjectID: project.ID, DomainID: &domain.ID,
			Zone: zone, Subdomain: sub, Targets: []TargetInput{{NodeID: &node.ID, Port: in.Port}}})
		var he huma.StatusError
		if errors.As(err, &he) && he.GetStatus() == 409 {
			continue // taken between the look and the write
		}
		break
	}
	if err != nil {
		return nil, err
	}
	if route == nil {
		return nil, huma.Error409Conflict("no free address for this share: stop one of your shares of this port first")
	}

	var expires *time.Time
	if lifetime > 0 {
		t := time.Now().Add(lifetime).UTC()
		expires = &t
	}
	from := fmt.Sprintf("%s's %s", user.Username, node.Label())
	if err := s.db.WithContext(ctx).Model(route).Updates(map[string]any{
		"share_owner_id": caller, "share_expires_at": expires, "shared_from": from}).Error; err != nil {
		_ = s.routes.Delete(ctx, route.ID)
		return nil, err
	}
	// Who may open a private share: its owner, from their other machines,
	// and the people named. Owners and admins pass the gate anyway.
	if !in.Public {
		for _, u := range append([]db.User{user}, with...) {
			if err := s.permissions.Grant(ctx, orgID, u.ID, route.ID, db.ResourceRoute, db.ActionView); err != nil {
				_ = s.routes.Delete(ctx, route.ID)
				return nil, err
			}
		}
	}
	return s.Get(ctx, orgID, caller, route.ID, false)
}

// place is the project a share from node goes into and the domain it takes
// its address on, after the checks that depend on where it lands: whether it
// may be public there, and, for a public one in a project, room under the
// project's limit.
func (s *ShareService) place(ctx context.Context, orgID uuid.UUID, user *db.User, node *db.Node, admin, public bool) (*db.Project, *db.Domain, error) {
	var org db.Organization
	if err := s.db.WithContext(ctx).First(&org, "id = ?", orgID).Error; err != nil {
		return nil, nil, err
	}
	if node.ProjectID == nil {
		if public && !admin && !org.MembersSharePublicly {
			return nil, nil, huma.Error403Forbidden(ErrSharePublicRefused.Error())
		}
		domain, err := s.domains.Primary(ctx, orgID)
		if err != nil || domain == nil {
			return nil, nil, huma.Error422UnprocessableEntity(ErrShareNoDomain.Error())
		}
		project, err := s.personalProject(ctx, orgID, user)
		return project, domain, err
	}

	var project db.Project
	if err := s.db.WithContext(ctx).First(&project, "id = ? AND organization_id = ?", *node.ProjectID, orgID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, huma.Error404NotFound("the project this machine joined is gone")
		}
		return nil, nil, err
	}
	// Joined while they could deploy there; sharing from it asks the same.
	if err := s.permissions.CheckAccess(ctx, orgID, user.ID, project.ID, db.ResourceProduction, db.ActionDeploy, &project.ID); err != nil {
		if errors.Is(err, errForbidden) {
			return nil, nil, huma.Error403Forbidden("you no longer have access to the project this machine joined")
		}
		return nil, nil, err
	}
	if public && !admin && !project.MembersSharePublicly && (s.pool || !org.MembersSharePublicly) {
		return nil, nil, huma.Error403Forbidden(ErrSharePublicInSpace.Error())
	}
	if public {
		if err := checkProjectQuota(ctx, s.db, project.ID, QuotaPublic, 0); err != nil {
			return nil, nil, err
		}
	}
	var domain db.Domain
	err := s.db.WithContext(ctx).Where("project_id = ? AND verified AND retiring_at IS NULL", project.ID).
		Order("created_at").First(&domain).Error
	if err == nil {
		return &project, &domain, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}
	primary, err := s.domains.Primary(ctx, orgID)
	if err != nil || primary == nil {
		return nil, nil, huma.Error422UnprocessableEntity(ErrShareNoDomain.Error())
	}
	return &project, primary, nil
}

// SetProjectPublic lets the members of a project share publicly from the
// computers they join to it, or stops them. A level follows its project, so
// only a project is accepted.
func (s *ShareService) SetProjectPublic(ctx context.Context, orgID, projectID uuid.UUID, on bool) (*db.Project, error) {
	var p db.Project
	if err := s.db.WithContext(ctx).First(&p, "id = ? AND organization_id = ?", projectID, orgID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, huma.Error404NotFound("project not found")
		}
		return nil, err
	}
	if p.ParentProjectID != nil {
		return nil, huma.Error422UnprocessableEntity("a level follows its project: set this on the project")
	}
	if err := s.db.WithContext(ctx).Model(&p).Update("members_share_publicly", on).Error; err != nil {
		return nil, err
	}
	p.MembersSharePublicly = on
	return &p, nil
}

// shareLifetime is how long a share lasts: 0 for one kept until stopped.
func shareLifetime(d time.Duration, untilStopped bool) (time.Duration, error) {
	switch {
	case untilStopped && d != 0:
		return 0, huma.Error422UnprocessableEntity("a share lasts for a time or until stopped, not both")
	case untilStopped:
		return 0, nil
	case d == 0:
		return DefaultShareFor, nil
	case d < time.Minute:
		return 0, huma.Error422UnprocessableEntity("a share lasts at least a minute")
	case d > MaxShareFor:
		return 0, huma.Error422UnprocessableEntity("a share lasts at most 30 days: keep a longer one until stopped")
	}
	return d, nil
}

// taken is a hostname some route holds already.
func (s *ShareService) taken(ctx context.Context, hostname string) bool {
	var n int64
	s.db.WithContext(ctx).Model(&db.Route{}).Where("hostname = ?", hostname).Count(&n)
	return n > 0
}

// callersMachine is the machine named, which must be in the organisation and
// the caller's own. Named by ID or by name.
func (s *ShareService) callersMachine(ctx context.Context, orgID, caller uuid.UUID, ref string) (*db.Node, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, huma.Error422UnprocessableEntity("say which machine: its ID or its name")
	}
	q := s.db.WithContext(ctx).Where("organization_id = ?", orgID)
	if id, err := uuid.Parse(ref); err == nil {
		q = q.Where("id = ?", id)
	} else {
		q = q.Where("(name = ? OR display_name = ?)", ref, ref)
	}
	var nodes []db.Node
	if err := q.Find(&nodes).Error; err != nil {
		return nil, err
	}
	var mine []db.Node
	for _, n := range nodes {
		if n.OwnerID != nil && *n.OwnerID == caller {
			mine = append(mine, n)
		}
	}
	switch {
	case len(nodes) == 0:
		return nil, huma.Error404NotFound(fmt.Sprintf("no machine %q in this organisation", ref))
	case len(mine) == 0:
		return nil, huma.Error403Forbidden(ErrShareNotYourMachine.Error())
	case len(mine) > 1:
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("you have more than one machine named %q: name it by its ID", ref))
	}
	return &mine[0], nil
}

// members are the people emailed, each a person in the organisation other
// than the caller.
func (s *ShareService) members(ctx context.Context, orgID, caller uuid.UUID, emails []string) ([]db.User, error) {
	var out []db.User
	seen := map[uuid.UUID]bool{caller: true}
	for _, e := range emails {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		var u db.User
		err := s.db.WithContext(ctx).Model(&db.User{}).
			Joins("JOIN organization_members m ON m.user_id = users.id AND m.organization_id = ?", orgID).
			Where("LOWER(users.email) = ? AND users.kind = ?", e, db.UserHuman).First(&u).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("%s is not a person in this organisation: invite them first", e))
		}
		if err != nil {
			return nil, err
		}
		if !seen[u.ID] {
			seen[u.ID] = true
			out = append(out, u)
		}
	}
	return out, nil
}

// personalProject is the member's personal project, made on their first
// share. It is a row alone: nothing is ever deployed in it, so it needs no
// namespace.
func (s *ShareService) personalProject(ctx context.Context, orgID uuid.UUID, user *db.User) (*db.Project, error) {
	var p db.Project
	err := s.db.WithContext(ctx).Where("organization_id = ? AND personal_of = ?", orgID, user.ID).First(&p).Error
	if err == nil {
		return &p, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	p = db.Project{OrganizationID: orgID, Name: user.Username + "'s shares",
		Slug: "shares-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12], PersonalOf: &user.ID}
	if err := s.db.WithContext(ctx).Create(&p).Error; err != nil {
		if isUniqueViolation(err) {
			// Made by a share asked for at the same moment.
			if err := s.db.WithContext(ctx).Where("organization_id = ? AND personal_of = ?", orgID, user.ID).First(&p).Error; err == nil {
				return &p, nil
			}
		}
		return nil, err
	}
	return &p, nil
}

// List is the caller's shares, or every share in the organisation for an
// owner or admin who asks for all.
func (s *ShareService) List(ctx context.Context, orgID, caller uuid.UUID, all bool) ([]PortShare, error) {
	q := s.db.WithContext(ctx).Preload("Targets").Where("organization_id = ? AND share_owner_id IS NOT NULL", orgID)
	if all {
		admin, err := s.permissions.IsAdminOrOwner(ctx, orgID, caller)
		if err != nil {
			return nil, err
		}
		if !admin {
			return nil, huma.Error403Forbidden("only an owner or admin sees everyone's shares")
		}
	} else {
		q = q.Where("share_owner_id = ?", caller)
	}
	var routes []db.Route
	if err := q.Order("created_at DESC").Find(&routes).Error; err != nil {
		return nil, err
	}
	out := make([]PortShare, 0, len(routes))
	for i := range routes {
		sh, err := s.view(ctx, &routes[i])
		if err != nil {
			return nil, err
		}
		out = append(out, *sh)
	}
	return out, nil
}

// ListWithMe is the shares other people made with the caller: private shares
// naming them, which they may open from their machines.
func (s *ShareService) ListWithMe(ctx context.Context, orgID, caller uuid.UUID) ([]PortShare, error) {
	var routes []db.Route
	err := s.db.WithContext(ctx).Preload("Targets").
		Where("organization_id = ? AND share_owner_id IS NOT NULL AND share_owner_id <> ?", orgID, caller).
		Where("id IN (?)", s.db.Model(&db.ResourcePermission{}).Select("resource_id").
			Where("resource_type = ? AND user_id = ?", db.ResourceRoute, caller)).
		Order("created_at DESC").Find(&routes).Error
	if err != nil {
		return nil, err
	}
	out := make([]PortShare, 0, len(routes))
	for i := range routes {
		sh, err := s.view(ctx, &routes[i])
		if err != nil {
			return nil, err
		}
		out = append(out, *sh)
	}
	return out, nil
}

// Get is one share, the caller's own or, for an owner or admin, anyone's.
func (s *ShareService) Get(ctx context.Context, orgID, caller, id uuid.UUID, asAdmin bool) (*PortShare, error) {
	route, err := s.own(ctx, orgID, caller, id, asAdmin)
	if err != nil {
		return nil, err
	}
	return s.view(ctx, route)
}

// own is a share route the caller may change: their own, or any for an owner
// or admin.
func (s *ShareService) own(ctx context.Context, orgID, caller, id uuid.UUID, anyone bool) (*db.Route, error) {
	var route db.Route
	err := s.db.WithContext(ctx).Preload("Targets").
		Where("id = ? AND organization_id = ? AND share_owner_id IS NOT NULL", id, orgID).First(&route).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, huma.Error404NotFound(ErrShareNotFound.Error())
	}
	if err != nil {
		return nil, err
	}
	if *route.ShareOwnerID != caller {
		admin := false
		if anyone {
			if admin, err = s.permissions.IsAdminOrOwner(ctx, orgID, caller); err != nil {
				return nil, err
			}
		}
		if !admin {
			return nil, huma.Error404NotFound(ErrShareNotFound.Error())
		}
	}
	return &route, nil
}

func (s *ShareService) view(ctx context.Context, r *db.Route) (*PortShare, error) {
	sh := &PortShare{ID: r.ID, Hostname: r.Hostname, URL: "https://" + r.Hostname, Public: r.Zone == db.RouteZonePublic,
		ExpiresAt: r.ShareExpiresAt, CreatedAt: r.CreatedAt, With: []string{}}
	if len(r.Targets) > 0 && r.Targets[0].NodeID != nil {
		sh.NodeID, sh.Port = *r.Targets[0].NodeID, r.Targets[0].TargetPort
		var n db.Node
		if err := s.db.WithContext(ctx).Select("name", "display_name", "status").First(&n, "id = ?", sh.NodeID).Error; err == nil {
			sh.NodeName, sh.NodeOnline = n.Label(), n.Status == db.NodeOnline
		}
	}
	var owner db.User
	if err := s.db.WithContext(ctx).Select("username").First(&owner, "id = ?", *r.ShareOwnerID).Error; err == nil {
		sh.Owner = owner.Username
	}
	var with []string
	s.db.WithContext(ctx).Model(&db.ResourcePermission{}).
		Joins("JOIN users ON users.id = resource_permissions.user_id").
		Where("resource_permissions.resource_type = ? AND resource_permissions.resource_id = ? AND resource_permissions.user_id <> ?",
			db.ResourceRoute, r.ID, *r.ShareOwnerID).
		Order("users.email").Pluck("users.email", &with)
	if with != nil {
		sh.With = with
	}
	return sh, nil
}

// Extend gives a share a new end, from now, or none.
func (s *ShareService) Extend(ctx context.Context, orgID, caller, id uuid.UUID, d time.Duration, untilStopped bool) (*PortShare, error) {
	route, err := s.own(ctx, orgID, caller, id, true)
	if err != nil {
		return nil, err
	}
	lifetime, err := shareLifetime(d, untilStopped)
	if err != nil {
		return nil, err
	}
	var expires *time.Time
	if lifetime > 0 {
		t := time.Now().Add(lifetime).UTC()
		expires = &t
	}
	if err := s.db.WithContext(ctx).Model(route).Update("share_expires_at", expires).Error; err != nil {
		return nil, err
	}
	return s.Get(ctx, orgID, caller, id, true)
}

// Stop ends a share: its route and the grants it gave go.
func (s *ShareService) Stop(ctx context.Context, orgID, caller, id uuid.UUID) error {
	route, err := s.own(ctx, orgID, caller, id, true)
	if err != nil {
		return err
	}
	return s.routes.Delete(ctx, route.ID)
}

// StopExpired stops every share whose time is up, and says how many.
func (s *ShareService) StopExpired(ctx context.Context) (int, error) {
	var ids []uuid.UUID
	if err := s.db.WithContext(ctx).Model(&db.Route{}).
		Where("share_owner_id IS NOT NULL AND share_expires_at IS NOT NULL AND share_expires_at < ?", time.Now()).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		if err := s.routes.Delete(ctx, id); err != nil {
			log.Printf("shares: could not stop expired share %s: %v", id, err)
			continue
		}
		n++
	}
	return n, nil
}

// Reap stops expired shares every minute until ctx ends.
func (s *ShareService) Reap(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if n, err := s.StopExpired(ctx); err != nil {
			log.Printf("shares: %v", err)
		} else if n > 0 {
			log.Printf("shares: stopped %d that ran out", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
