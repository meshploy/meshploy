package service

import (
	"context"
	"errors"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"gorm.io/gorm"
)

// scope is how a row says whose it is: the column naming it, and the one
// naming what it belongs to.
type scope struct {
	model     any
	id, owner string
	// under is the collection the owner is named by in a URL, when it is not
	// the one just before.
	under string
}

// pathScopes says, for a collection named under another in a URL, which row
// ties the two. It is the one place a route's ids are tied to each other: a
// new kind of resource is added here, and its handlers have nothing to check.
// A pair that is not here is its handler's to check; the handler package's
// TestRoutesStayInsideTheirParent finds one that does not.
//
// Promotion groups are left out on purpose: they belong to the project and
// are named under its levels.
var pathScopes = map[string]scope{
	"orgs/projects":                projectScope,
	"orgs/productions":             projectScope,
	"orgs/members":                 memberScope,
	"orgs/agents":                  memberScope,
	"orgs/nodes":                   {model: &db.Node{}, id: "id", owner: "organization_id"},
	"orgs/domains":                 {model: &db.Domain{}, id: "id", owner: "organization_id"},
	"orgs/dns-providers":           {model: &db.DNSProvider{}, id: "id", owner: "organization_id"},
	"orgs/git-integrations":        {model: &db.GitIntegration{}, id: "id", owner: "organization_id"},
	"orgs/registry-integrations":   registryScope,
	"orgs/storage-integrations":    storageScope,
	"orgs/notification-channels":   {model: &db.NotificationChannel{}, id: "id", owner: "organization_id"},
	"orgs/notification-deliveries": {model: &db.NotificationDelivery{}, id: "id", owner: "organization_id"},
	"orgs/runner-pools":            {model: &db.RunnerPool{}, id: "id", owner: "organization_id"},
	"orgs/invitations":             {model: &db.OrgInvitation{}, id: "id", owner: "org_id"},
	"agents/tokens":                {model: &db.AgentToken{}, id: "id", owner: "agent_id"},

	"projects/services":        projectScoped[db.ResourceService],
	"projects/stacks":          projectScoped[db.ResourceStack],
	"projects/jobs":            projectScoped[db.ResourceJob],
	"projects/routes":          projectScoped[db.ResourceRoute],
	"projects/tcp-routes":      {model: &db.TCPRoute{}, id: "id", owner: "project_id"},
	"projects/volumes":         {model: &db.Volume{}, id: "id", owner: "project_id"},
	"projects/variable-groups": {model: &db.VariableGroup{}, id: "id", owner: "project_id"},
	"projects/previews":        {model: &db.Preview{}, id: "id", owner: "project_id"},
	"projects/config-files":    {model: &db.ConfigFile{}, id: "id", owner: "project_id"},
	// A model is named under the levels that may use it, not only its own:
	// ModelService finds it among those.

	"services/deployments":  {model: &db.Deployment{}, id: "id", owner: "service_id"},
	"services/backups":      {model: &db.BackupConfig{}, id: "id", owner: "service_id"},
	"stacks/runs":           {model: &db.StackRun{}, id: "id", owner: "stack_id"},
	"jobs/runs":             {model: &db.JobRun{}, id: "id", owner: "job_id"},
	"routes/targets":        {model: &db.RouteTarget{}, id: "id", owner: "route_id"},
	"volumes/mounts":        {model: &db.VolumeMount{}, id: "id", owner: "volume_id"},
	"variable-groups/items": {model: &db.VariableGroupItem{}, id: "id", owner: "group_id"},
	// config-files/{fileId}/attach/{serviceId}: a service of the file's project.
	"config-files/attach": {model: &db.Service{}, id: "id", owner: "project_id", under: "projects"},
}

var (
	projectScope  = scope{model: &db.Project{}, id: "id", owner: "organization_id"}
	memberScope   = scope{model: &db.OrganizationMember{}, id: "user_id", owner: "organization_id"}
	registryScope = scope{model: &db.RegistryIntegration{}, id: "id", owner: "organization_id"}
	storageScope  = scope{model: &db.StorageIntegration{}, id: "id", owner: "organization_id"}

	// projectScoped is each kind of resource a grant names that lives in a project.
	projectScoped = map[db.ResourceType]scope{
		db.ResourceService: {model: &db.Service{}, id: "id", owner: "project_id"},
		db.ResourceStack:   {model: &db.Stack{}, id: "id", owner: "project_id"},
		db.ResourceJob:     {model: &db.Job{}, id: "id", owner: "project_id"},
		db.ResourceRoute:   {model: &db.Route{}, id: "id", owner: "project_id"},
	}
)

// holds reports whether id belongs to owner: one id, or a query of several.
func (sc scope) holds(ctx context.Context, gdb *gorm.DB, owner any, id uuid.UUID) (bool, error) {
	var n int64
	err := gdb.WithContext(ctx).Model(sc.model).
		Where(sc.id+" = ? AND "+sc.owner+" IN (?)", id, owner).Count(&n).Error
	return n > 0, err
}

// inOrg is a 404 unless id, named in a request's body, is orgID's. It says
// the same of an id that exists elsewhere and of one that exists nowhere.
func (sc scope) inOrg(ctx context.Context, gdb *gorm.DB, orgID uuid.UUID, id *uuid.UUID, what string) error {
	if id == nil {
		return nil
	}
	return sc.mustHold(ctx, gdb, orgID, *id, what)
}

// mustHold is a 404 naming what, unless id belongs to owner.
func (sc scope) mustHold(ctx context.Context, gdb *gorm.DB, owner any, id uuid.UUID, what string) error {
	ok, err := sc.holds(ctx, gdb, owner, id)
	if err == nil && !ok {
		err = huma.Error404NotFound(what + " not found")
	}
	return err
}

// resourceInOrg is inOrg for what a grant names: a project, or something in one.
func resourceInOrg(ctx context.Context, gdb *gorm.DB, orgID uuid.UUID, rt db.ResourceType, id uuid.UUID) error {
	sc, inProject := projectScoped[rt]
	if rt == db.ResourceProduction {
		// Production is the project's own row; any other level is granted as one.
		orgProjects := gdb.Model(&db.Project{}).Select("id").Where("organization_id = ? AND parent_project_id IS NULL", orgID)
		return scope{model: &db.Project{}, id: "id", owner: "id"}.mustHold(ctx, gdb, orgProjects, id, "production")
	}
	if !inProject {
		return projectScope.inOrg(ctx, gdb, orgID, &id, "project")
	}
	projects := gdb.Model(&db.Project{}).Select("id").Where("organization_id = ?", orgID)
	return sc.mustHold(ctx, gdb, projects, id, string(rt))
}

// targetInOrg refuses a route's target naming a service or a node of another
// organization. Both are checked whichever one is used: what is stored is
// read again later.
func targetInOrg(ctx context.Context, gdb *gorm.DB, orgID uuid.UUID, serviceID, nodeID *uuid.UUID) error {
	if serviceID != nil {
		if err := resourceInOrg(ctx, gdb, orgID, db.ResourceService, *serviceID); err != nil {
			return err
		}
	}
	if nodeID != nil {
		if _, err := nodeInOrg(ctx, gdb, orgID, *nodeID); err != nil {
			return err
		}
	}
	return nil
}

// CheckPath is a 404 when an API path names something under a parent it does
// not belong to: another project's volume under this project, another
// service's deployment under this service. What the caller may do with it is
// the handler's to check.
func (s *PermissionService) CheckPath(ctx context.Context, path string) error {
	ids := map[string]uuid.UUID{}
	segments, last := strings.Split(path, "/"), ""
	for i := 1; i < len(segments); i++ {
		id, err := uuid.Parse(segments[i])
		if err != nil {
			continue
		}
		collection, parent := segments[i-1], last
		ids[collection], last = id, collection
		sc, known := pathScopes[parent+"/"+collection]
		if !known {
			continue
		}
		if sc.under != "" {
			parent = sc.under
		}
		if err := sc.mustHold(ctx, s.db, ids[parent], id, "resource"); err != nil {
			return err
		}
	}
	return nil
}

// MayLeadTo refuses a route of projectID, or a TCP port, leading to a service
// of another project unless userID may change that service: traffic is opened
// to it, and a port of it published. Another organization's service is not
// found, as one that exists nowhere.
func (s *PermissionService) MayLeadTo(ctx context.Context, orgID, userID, projectID uuid.UUID, serviceID *uuid.UUID) error {
	if serviceID == nil {
		return nil
	}
	if err := resourceInOrg(ctx, s.db, orgID, db.ResourceService, *serviceID); err != nil {
		return err
	}
	var target db.Service
	if err := s.db.WithContext(ctx).Select("id", "project_id").First(&target, "id = ?", *serviceID).Error; err != nil {
		return err
	}
	if target.ProjectID == projectID {
		return nil // theirs to route to already
	}
	if err := s.CheckAccess(ctx, orgID, userID, target.ID, db.ResourceService, db.ActionUpdate, &target.ProjectID); err != nil {
		return refused(err, "you may not change that service, so you may not route to it")
	}
	return nil
}

// Attachable refuses a service or job of projectID a variable group it may not
// attach: a shared group of its project or its levels, or one a service of the
// organization publishes about itself. That one takes view on its service,
// wherever it is, since it carries what reaches it, a database's password included.
func (s *PermissionService) Attachable(ctx context.Context, orgID, userID, projectID, groupID uuid.UUID) error {
	var g db.VariableGroup
	if err := s.db.WithContext(ctx).Select("project_id", "service_id").First(&g, "id = ?", groupID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return huma.Error404NotFound("variable group not found")
		}
		return err
	}
	theirs, err := rootProject(ctx, s.db, g.ProjectID)
	if err != nil {
		return err
	}
	ours, err := rootProject(ctx, s.db, projectID)
	if err != nil {
		return err
	}
	if theirs != ours {
		if g.ServiceID == nil {
			return huma.Error404NotFound("variable group not found")
		}
		if err := projectScope.mustHold(ctx, s.db, orgID, theirs, "variable group"); err != nil {
			return err
		}
	}
	if g.ServiceID == nil {
		return nil // a shared group of its own project
	}
	if err := s.CheckAccess(ctx, orgID, userID, *g.ServiceID, db.ResourceService, db.ActionView, &g.ProjectID); err != nil {
		return refused(err, "you may not view the service that publishes this group, so you may not attach it")
	}
	return nil
}

// refused is a 403 saying why when CheckAccess refused, and err as it is when
// it failed: a database that cannot be read is no refusal.
func refused(err error, why string) error {
	if errors.Is(err, errForbidden) {
		return huma.Error403Forbidden(why)
	}
	return err
}
