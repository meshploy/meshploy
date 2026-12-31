package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/meshploy/packages/db"
	"github.com/meshploy/packages/server/config"
	"github.com/meshploy/packages/server/middleware"
	"github.com/meshploy/packages/server/service"
	"gorm.io/gorm"
)

// sweepExceptions are the calls allowed to reach across a project or an
// organization, each with its reason. A key is "METHOD path" for every
// variant of a route, "METHOD path variant" for one (variants are printed by
// the test: "B:serviceId", "C:field.domain_id", ...), and "METHOD path variant
// as admin" for the owner and admins alone.
var sweepExceptions = map[string]string{
	"GET /api/v1/invitations/{token}":               "public: the invitation's token is the right to read it",
	"POST /api/v1/invitations/{token}/accept":       "public: the invitation's token is the right to accept it",
	"POST /api/v1/invitations/{token}/join C:token": "the token is a secret: whoever names one holds it, and an invitation for another address is refused",

	// What an owner or admin may do to any project of their organization.
	"DELETE " + sweepOrg + "/services/{serviceId}/deploy-hook-call B:serviceId": "an organization route: any service of the organization",
	"POST " + sweepOrg + "/members/{userId}/permissions B:field.resource_id":    "an organization route: a grant on any project of the organization",
	"PUT " + sweepOrg + "/mesh/reach B:field.resource_id":                       "an organization route: reach on any project of the organization",
	"GET " + sweepOrg + "/projects/{resourceId}/permissions B:resourceId":       "an organization route: the grants on any project of the organization",
	"GET " + sweepOrg + "/productions/{resourceId}/permissions B:resourceId":    "an organization route: the grants on any project's production of the organization",
	"GET " + sweepOrg + "/services/{resourceId}/permissions":                    "an organization route, read within the organization: empty for an id from elsewhere",
	"GET " + sweepOrg + "/stacks/{resourceId}/permissions":                      "an organization route, read within the organization: empty for an id from elsewhere",
	"GET " + sweepOrg + "/jobs/{resourceId}/permissions":                        "an organization route, read within the organization: empty for an id from elsewhere",
	"DELETE " + sweepOrg + "/members/{userId}/permissions B:field.resource_id":  "an organization route: a grant on any project of the organization",
	"DELETE " + sweepOrg + "/members/{userId}/permissions C:field.resource_id":  "removes the organization's own grant rows only: nothing for an id from elsewhere",

	// A ticket opens nothing by itself: the terminal it is presented to checks
	// its holder's rights there (TestATerminalTellsAStrangerNothing).
	"POST /api/v1/terminal/ticket B:field.project_id": "the terminal it opens checks the rights",
	"POST /api/v1/terminal/ticket C:field.project_id": "the terminal it opens checks the rights",
	"POST /api/v1/terminal/ticket C:field.node_id":    "the terminal it opens checks the rights",

	// Detaching removes the service's or job's own row only: one not attached,
	// whoever's group it names, is done already.
	"DELETE " + sweepProject + "/services/{serviceId}/variable-groups/{groupId}": "removes the service's own attachment only: nothing for an id from elsewhere",
	"DELETE " + sweepProject + "/jobs/{jobId}/variable-groups/{groupId}":         "removes the job's own attachment only: nothing for an id from elsewhere",

	// A route may lead to another project for whoever may change what it leads to.
	"POST " + sweepProject + "/routes B:field.service_id as admin":                               "an owner or admin may change that service, so may route to it",
	"POST " + sweepProject + "/routes/{routeId}/targets B:field.service_id as admin":             "an owner or admin may change that service, so may route to it",
	"PATCH " + sweepProject + "/routes/{routeId}/targets/{targetId} B:field.service_id as admin": "an owner or admin may change that service, so may route to it",
	"POST " + sweepProject + "/tcp-routes B:field.service_id as admin":                           "an owner or admin may change that service, so may route to it",
	"POST " + sweepProject + "/routes B:field.redirect_route_id":                                 "a redirect opens nothing: it sends a browser to a name already served",
	"POST " + sweepProject + "/routes/{routeId}/targets B:field.redirect_route_id":               "a redirect opens nothing: it sends a browser to a name already served",
	"PATCH " + sweepProject + "/routes/{routeId}/targets/{targetId} B:field.redirect_route_id":   "a redirect opens nothing: it sends a browser to a name already served",

	// Lists filtered inside the organization: a stranger's id finds nothing.
	"GET " + sweepOrg + "/console-sessions C:field.user_id":   "a filter on the organization's sessions: empty for a stranger",
	"GET " + sweepOrg + "/cli-sessions C:field.user_id":       "a filter on the organization's CLI logins: empty for a stranger",
	"GET " + sweepOrg + "/session-counts C:field.user_id":     "a filter on the organization's sessions: empty for a stranger",
	"GET " + sweepOrg + "/oauth/connections C:field.user_id":  "a filter on the organization's connections: empty for a stranger",
	"GET " + sweepOrg + "/oauth/connections C:field.agent_id": "a filter on the organization's connections: empty for a stranger",
}

const sweepProject = sweepOrg + "/projects/{projectId}"

// sweepBlind is how many cases the sweep cannot judge, listed by the test.
const sweepBlind = 26

// sweepUnseeded is how many path parameters the sweep has nothing to fill
// with, listed by the test: their routes are not swept on that id.
const sweepUnseeded = 19

// alternatives are body ids that stand in place of the others, so they are
// sent only when they are what is foreign.
var alternatives = map[string]bool{"redirect_route_id": true}

const sweepOrg = "/api/v1/orgs/{orgId}"

// idSet is one copy of every resource, keyed by what names it in a URL (the
// path segment before the parameter) or in a body (the property), both
// through norm. A lookup tries "<segment before>/<segment>" first, for the
// names two resources share ("jobs/runs", "stacks/runs").
type idSet map[string]string

// norm makes "variable-groups", "variable_group_id" and "variable_group_ids"
// one key.
func norm(s string) string {
	s = strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(s))
	for _, suffix := range []string{"ids", "id", "s"} {
		s = strings.TrimSuffix(s, suffix)
	}
	return s
}

func (s idSet) put(id any, names ...string) {
	for _, n := range names {
		key := norm(n)
		if a, b, two := strings.Cut(n, "/"); two {
			key = norm(a) + "/" + norm(b)
		}
		s[key] = fmt.Sprint(id)
	}
}

// find is the value for a body property: its own key, else the longest key it
// ends with ("to_node_id" is a node).
func (s idSet) find(prop string) (string, bool) {
	key, best := norm(prop), ""
	if v, ok := s[key]; ok {
		return v, true
	}
	for k := range s {
		if strings.HasSuffix(key, k) && len(k) > len(best) {
			best = k
		}
	}
	return s[best], best != ""
}

func (s idSet) id(name string) uuid.UUID { return uuid.MustParse(s[norm(name)]) }

// addMember makes a person or an agent, and their membership of orgID.
func addMember(t *testing.T, tx *gorm.DB, orgID uuid.UUID, name string, role db.MemberRole, kind db.UserType) uuid.UUID {
	t.Helper()
	u := db.User{Username: name, Kind: kind}
	if kind != db.UserAgent {
		u.Email = name + "@example.test"
	}
	must(t, tx.Create(&u).Error)
	must(t, tx.Create(&db.OrganizationMember{OrganizationID: orgID, UserID: u.ID, Role: role}).Error)
	return u.ID
}

// seedOrg makes an organization with one of everything that belongs to an
// organization, and returns its owner.
func seedOrg(t *testing.T, tx *gorm.DB, tag string) (idSet, uuid.UUID) {
	set := idSet{}
	mk := func(v any) { t.Helper(); must(t, tx.Create(v).Error) }
	org := db.Organization{RunnersEnabled: true, PreviewsEnabled: true, Name: tag, Slug: tag}
	mk(&org)
	person := func(name string, role db.MemberRole, kind db.UserType) uuid.UUID {
		return addMember(t, tx, org.ID, tag+"-"+name, role, kind)
	}
	owner := person("owner", db.RoleOwner, db.UserHuman)
	other := person("other", db.RoleMember, db.UserHuman)
	agent := person("agent", db.RoleMember, db.UserAgent)
	set.put(org.ID, "orgs")
	set.put(other, "members", "user_id", "owner_id")
	set.put(agent, "agents")

	token := db.AgentToken{AgentID: agent, Name: "key", TokenHash: tag + "-agent", TokenPrefix: "magt", CreatedBy: owner}
	mk(&token)
	set.put(token.ID, "agents/tokens")
	session := db.ConsoleSession{UserID: owner, LastSeenAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	mk(&session)
	set.put(session.ID, "sessions", "console-sessions")
	cli := db.CLIToken{UserID: owner, Host: "laptop", TokenHash: tag + "-cli", TokenPrefix: "mcli"}
	mk(&cli)
	set.put(cli.ID, "cli-sessions")
	client := db.OAuthClient{ClientID: tag, ClientName: tag, RedirectURIs: "http://localhost/cb"}
	mk(&client)
	grant := db.OAuthGrant{OrganizationID: org.ID, ApprovedBy: owner, PrincipalID: owner, ClientRef: client.ID, ClientName: tag}
	mk(&grant)
	set.put(grant.ID, "connections")
	invitation := db.OrgInvitation{OrgID: org.ID, Email: tag + "-guest@example.test", Role: db.RoleMember, Token: tag + "-invitation", InvitedBy: owner, ExpiresAt: time.Now().Add(time.Hour)}
	mk(&invitation)
	set.put(invitation.ID, "orgs/invitations")
	set.put(invitation.Token, "invitations")

	domain := db.Domain{OrganizationID: org.ID, BaseDomain: tag + ".example.test", Verified: true, IsPrimary: true, DNSMode: db.DNSModeOnDemand}
	mk(&domain)
	set.put(domain.ID, "domains")
	node := db.Node{OrganizationID: org.ID, Name: tag + "-node", Status: db.NodeOnline, K3sRole: db.K3sRoleAgent}
	mk(&node)
	set.put(node.ID, "nodes")
	mk(&db.Node{OrganizationID: org.ID, Name: tag + "-gateway", TailscaleIP: "127.0.0.1", Status: db.NodeOnline, K3sRole: db.K3sRoleServer})
	storage := db.StorageIntegration{OrganizationID: org.ID, Name: tag, Provider: db.StorageS3, Bucket: "b", AccessKeyID: "k", SecretAccessKey: "s"}
	mk(&storage)
	set.put(storage.ID, "storage-integrations")
	registry := db.RegistryIntegration{OrganizationID: org.ID, Name: tag, Provider: db.RegistryCustom, Endpoint: "registry.example.test"}
	mk(&registry)
	set.put(registry.ID, "registry-integrations")
	git := db.GitIntegration{OrganizationID: org.ID, Provider: "gitea", AuthMethod: "oauth", Name: tag, BaseURL: "https://git.example.test", Connected: true}
	mk(&git)
	set.put(git.ID, "git-integrations")
	dns := db.DNSProvider{OrganizationID: org.ID, Name: tag, Kind: "cloudflare", Token: "t"}
	mk(&dns)
	set.put(dns.ID, "dns-providers")
	channel := db.NotificationChannel{OrganizationID: org.ID, Name: tag, Type: db.NotificationWebhook, Config: db.JSONObject{"url": "http://127.0.0.1:1"}}
	mk(&channel)
	set.put(channel.ID, "notification-channels")
	delivery := db.NotificationDelivery{OrganizationID: org.ID, ChannelID: channel.ID, Event: "deploy.failed"}
	mk(&delivery)
	set.put(delivery.ID, "notification-deliveries")
	pool := db.RunnerPool{OrganizationID: org.ID, Name: tag, GitIntegrationID: git.ID, Owner: "acme", MaxConcurrent: 1}
	mk(&pool)
	set.put(pool.ID, "runner-pools")
	rule := db.MeshRule{OrganizationID: org.ID, FromKind: "all", ToNodeID: node.ID, Ports: "80"}
	mk(&rule)
	set.put(rule.ID, "rules")
	ignore := db.IgnoredEndpoint{OrganizationID: org.ID, NodeID: node.ID, Address: "10.0.0.1", Port: 80}
	mk(&ignore)
	set.put(ignore.ID, "ignores")
	return set, owner
}

// seedProject adds a project to org's set, with one of everything that
// belongs to a project, and returns the two together.
func seedProject(t *testing.T, tx *gorm.DB, org idSet, tag string) idSet {
	set := idSet{}
	for k, v := range org {
		set[k] = v
	}
	mk := func(v any) { t.Helper(); must(t, tx.Create(v).Error) }
	orgID, nodeID, domainID := org.id("orgs"), org.id("nodes"), org.id("domains")

	project := db.Project{OrganizationID: orgID, Name: tag, Slug: tag}
	mk(&project)
	level := db.Project{OrganizationID: orgID, Name: tag, Slug: tag + "-staging", ParentProjectID: &project.ID, EnvLevel: 1, EnvName: "staging"}
	mk(&level)
	set.put(project.ID, "projects", "productions", "resource_id", "relative_to")
	set.put(level.ID, "level_id")

	stack := db.Stack{ProjectID: project.ID, Name: "stack", Spec: "services: {}", Status: db.StackIdle}
	mk(&stack)
	set.put(stack.ID, "stacks")
	stackRun := db.StackRun{StackID: stack.ID, Kind: "apply", Status: "succeeded"}
	mk(&stackRun)
	set.put(stackRun.ID, "stacks/runs")

	lineage := uuid.New()
	svc := db.Service{ProjectID: project.ID, Name: "app", Slug: "app", Type: db.ServiceTypeApplication, Image: "nginx:1", Replicas: 1, LineageID: &lineage}
	mk(&svc)
	set.put(svc.ID, "services", "attach")
	port := db.ServicePort{ServiceID: svc.ID, Name: "http", Port: 80, IsHTTP: true, IsPrimary: true, IsPublic: true, NodePort: 30080}
	mk(&port)
	set.put(port.ID, "service_port_id")
	mk(&db.BuildConfig{ServiceID: svc.ID, Builder: db.BuilderImage})
	deployment := db.Deployment{ServiceID: svc.ID, Status: db.DeploymentSuccess, Image: "nginx:1", Log: "done"}
	mk(&deployment)
	set.put(deployment.ID, "deployments")
	backup := db.BackupConfig{ServiceID: svc.ID, StorageIntegrationID: org.id("storage-integrations"), Schedule: "0 3 * * *", RetentionDays: 7}
	mk(&backup)
	set.put(backup.ID, "backups")

	job := db.Job{ProjectID: project.ID, Name: "job", Image: "busybox", Status: db.JobStatusIdle}
	mk(&job)
	set.put(job.ID, "jobs")
	jobRun := db.JobRun{JobID: job.ID, Status: db.JobStatusSuccess}
	mk(&jobRun)
	set.put(jobRun.ID, "jobs/runs")

	route := db.Route{OrganizationID: orgID, ProjectID: project.ID, DomainID: &domainID, Zone: db.RouteZonePublic, Subdomain: tag, Hostname: tag + "." + tag + ".example.test", Published: true}
	mk(&route)
	set.put(route.ID, "routes", "port-shares")
	elsewhere := db.Route{OrganizationID: orgID, ProjectID: project.ID, DomainID: &domainID, Zone: db.RouteZonePublic, Subdomain: tag + "2", Hostname: tag + "2." + tag + ".example.test", Published: true}
	mk(&elsewhere)
	set.put(elsewhere.ID, "redirect_route_id")
	target := db.RouteTarget{RouteID: route.ID, Path: "/", ServiceID: &svc.ID, ServicePort: 80}
	mk(&target)
	set.put(target.ID, "targets")
	tcp := db.TCPRoute{OrganizationID: orgID, ProjectID: project.ID, GatewayPort: 20000 + len(tag), ServiceID: &svc.ID, ServicePort: 80, Zone: db.TCPZoneMesh, Status: db.TCPRouteOpen, Published: true}
	mk(&tcp)
	set.put(tcp.ID, "tcp-routes")

	volume := db.Volume{ProjectID: project.ID, Name: "data", Slug: tag + "-data", StorageGB: 1, Status: db.VolumeIdle, NodeID: &nodeID}
	mk(&volume)
	set.put(volume.ID, "volumes")
	mount := db.VolumeMount{VolumeID: volume.ID, ServiceID: svc.ID, MountPath: "/data"}
	mk(&mount)
	set.put(mount.ID, "mounts")
	mk(&db.VolumeBackupConfig{VolumeID: volume.ID, StorageIntegrationID: org.id("storage-integrations"), Schedule: "0 3 * * *", RetentionDays: 7})

	group := db.VariableGroup{ProjectID: project.ID, Name: "shared"}
	mk(&group)
	set.put(group.ID, "variable-groups", "group_id")
	mk(&db.ServiceVariableGroup{ServiceID: svc.ID, GroupID: group.ID})
	mk(&db.JobVariableGroup{JobID: job.ID, GroupID: group.ID})
	item := db.VariableGroupItem{GroupID: group.ID, Key: "KEY", Value: "value", IsSecret: true}
	mk(&item)
	set.put(item.ID, "items")
	file := db.ConfigFile{ProjectID: project.ID, Name: "conf", Path: "/etc/conf", Content: "x"}
	mk(&file)
	set.put(file.ID, "config-files")
	modelToken := db.ModelCredential{OrganizationID: orgID, ProjectID: &project.ID, Name: "hub", Token: "hf_x"}
	mk(&modelToken)
	set.put(modelToken.ID, "model-tokens", "credential_id")
	model := db.Model{ProjectID: project.ID, Name: "model", Source: db.ModelURL, StorageGB: 1, SpecHash: "x",
		Files: []db.ModelFile{{Path: "a", URL: "https://example.test/a"}}}
	mk(&model)
	set.put(model.ID, "models")
	mk(&db.ServiceModel{ServiceID: svc.ID, ModelID: model.ID, MountPath: "/models/model"})

	mk(&db.PreviewSettings{ProjectID: project.ID, BaseLevelID: level.ID})
	preview := db.Preview{ProjectID: project.ID, GitIntegrationID: org.id("git-integrations"), Repo: "acme/app", Number: 1, Status: db.PreviewWaiting, LastActivityAt: time.Now()}
	mk(&preview)
	set.put(preview.ID, "previews")

	promo := db.PromotionGroup{ProjectID: project.ID, Name: "release", Path: db.StringArray{"staging", "production"}}
	mk(&promo)
	mk(&db.PromotionGroupMember{GroupID: promo.ID, ProjectID: project.ID, LineageID: lineage})
	set.put(promo.ID, "promotion-groups")
	set.put(lineage, "promotion-groups/services")
	return set
}

// sample is a value a handler accepts for a property that is no id; anything
// else gets "zz-sweep", its enum's first value, 1 or false.
var sample = map[string]any{
	"schedule": "0 3 * * *", "email": "zz-sweep@example.test", "mount_path": "/zz", "path": "/zz",
	"password": "password123", "base_domain": "zz-sweep.example.test", "image": "nginx:1",
	"spec": "services: {}", "ports": "80", "role": "member", "range": "1h",
	"resource_type": "project", "subdomain": "zz-sweep",
}

// sweepRequest fills one route's query and body from its OpenAPI operation.
type sweepRequest struct {
	oa *huma.OpenAPI
	// own answers every id; foreign answers the one named by field, when it can.
	own, foreign idSet
	field        string
	// ids collects the id fields seen, so the caller knows which to vary.
	ids map[string]bool
}

func (q *sweepRequest) value(name string, s *huma.Schema, required bool) (any, bool) {
	if s == nil {
		return nil, false
	}
	if s.Ref != "" {
		s = q.oa.Components.Schemas.SchemaFromRef(s.Ref)
	}
	switch s.Type {
	case "object":
		out := map[string]any{}
		for prop, ps := range s.Properties {
			if v, ok := q.value(prop, ps, slices.Contains(s.Required, prop)); ok {
				out[prop] = v
			}
		}
		return out, required || len(out) > 0
	case "array":
		v, ok := q.value(name, s.Items, required)
		return []any{v}, ok
	case "string":
		if strings.HasSuffix(name, "_id") || strings.HasSuffix(name, "_ids") || s.Format == "uuid" {
			if v, ok := q.own.find(name); ok {
				q.ids[name] = true
				if alternatives[name] && name != q.field {
					return nil, false
				}
				if f, has := q.foreign.find(name); has && name == q.field {
					return f, true
				}
				return v, true
			}
		}
		switch {
		case !required:
			return nil, false
		case sample[name] != nil:
			return sample[name], true
		case len(s.Enum) > 0:
			return s.Enum[0], true
		case s.Format == "uuid":
			return uuid.NewString(), true
		case s.Format == "date-time":
			return time.Now().Add(time.Hour).Format(time.RFC3339), true
		}
		return "zz-sweep", true
	case "integer", "number":
		if strings.HasSuffix(name, "port") {
			return 18080, true // a target is a service and a port, or nothing
		}
		return 1, required
	case "boolean":
		return false, required
	}
	return nil, false
}

// TestRoutesStayInsideTheirParent calls every registered route with the
// caller's own organization and project in the URL and, one place at a time,
// the id of something in another project or another organization: in the
// path, the query or the body. Whatever the caller's role, the answer must be
// 403 or 404 (400, 401 or 422 where the request is refused before that). Every route
// that answers otherwise is listed at once.
//
// A route added tomorrow is swept with no change here, as long as its
// parameters are named like its neighbours'. The log lists what the sweep
// could not judge: routes whose plain call (everything the caller's own) does
// not succeed here, so a refusal proves nothing, and parameters it had
// nothing to put in.
func TestRoutesStayInsideTheirParent(t *testing.T) {
	database := newAuthzTestDB(t)

	orgA, owner := seedOrg(t, database, "one")
	orgC, _ := seedOrg(t, database, "two")
	mine := seedProject(t, database, orgA, "mine")
	neighbour := seedProject(t, database, orgA, "neighbour")
	for k := range orgA {
		delete(neighbour, k) // the organization's own: not another project's
	}
	stranger := seedProject(t, database, orgC, "stranger")
	// nowhere names what exists nowhere, in every place stranger names
	// something: another organization's id must answer as one of these.
	nowhere := idSet{}
	for k := range stranger {
		nowhere[k] = uuid.NewString()
	}

	// An owner and an admin may do anything to their organization; a member and
	// an agent may update the first project, and nothing else.
	type caller struct {
		name string
		id   uuid.UUID
		all  bool
	}
	sessions := map[string]uuid.UUID{owner.String(): mine.id("sessions")}
	join := func(name string, role db.MemberRole, kind db.UserType) caller {
		id := addMember(t, database, mine.id("orgs"), "one-"+name, role, kind)
		if role == db.RoleMember {
			must(t, database.Create(&db.ResourcePermission{OrganizationID: mine.id("orgs"), UserID: id, ResourceType: db.ResourceProject, ResourceID: mine.id("projects"), Action: db.ActionUpdate}).Error)
		}
		if kind == db.UserHuman {
			session := db.ConsoleSession{UserID: id, LastSeenAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
			must(t, database.Create(&session).Error)
			sessions[id.String()] = session.ID
		}
		return caller{name, id, role != db.RoleMember}
	}
	callers := []caller{{"owner", owner, true}, join("admin", db.RoleAdmin, db.UserHuman),
		join("member", db.RoleMember, db.UserHuman), join("robot", db.RoleMember, db.UserAgent)}

	// A call that gets through (the defect looked for) must not hide the next
	// one, so every table is copied now and put back after a call that wrote.
	// shortcut: needs a superuser (session_replication_role), which the dev Postgres and the one testcontainers starts give; restore table by table in key order if that changes.
	var tables []string
	must(t, database.Raw("SELECT tablename FROM pg_tables WHERE schemaname = 'public'").Scan(&tables).Error)
	restoreSQL := "DO $$ BEGIN SET LOCAL session_replication_role = replica;\nTRUNCATE \"" + strings.Join(tables, `", "`) + "\";\n"
	for i, table := range tables {
		must(t, database.Exec(fmt.Sprintf(`CREATE TABLE zz_sweep_%d AS TABLE %q`, i, table)).Error)
		restoreSQL += fmt.Sprintf("INSERT INTO %q SELECT * FROM zz_sweep_%d;\n", table, i)
	}
	restoreSQL += "END $$"

	// A cluster that refuses every connection: with none at all a deploy
	// started in the background panics, and with KUBECONFIG it would be a real one.
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	must(t, os.WriteFile(kubeconfig, []byte("apiVersion: v1\nkind: Config\ncurrent-context: c\nclusters: [{name: c, cluster: {server: \"https://127.0.0.1:1\"}}]\ncontexts: [{name: c, context: {cluster: c, user: c}}]\nusers: [{name: c, user: {token: t}}]\n"), 0o600))
	cfg := &config.Config{JWTSecret: "test-secret", KubeconfigPath: kubeconfig}
	svc := service.New(database, cfg)
	h := New(cfg, svc)
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			user := uuid.MustParse(req.Header.Get("X-Sweep-User"))
			ctx := middleware.ContextWithCredential(middleware.ContextWithUser(req.Context(), user), middleware.CredentialSession)
			next.ServeHTTP(w, req.WithContext(middleware.ContextWithSession(ctx, sessions[user.String()])))
		})
	})
	r.Use(middleware.OrgMember(func(ctx context.Context, orgID, userID uuid.UUID) error {
		_, err := svc.Orgs.MemberRole(ctx, orgID, userID)
		return err
	}))
	api := humachi.New(r, huma.DefaultConfig("test", "1"))
	h.Register(api)
	h.RegisterRaw(r)

	call := func(user uuid.UUID, method, path string, query url.Values, body any) (code int) {
		var payload bytes.Buffer
		if body != nil {
			must(t, json.NewEncoder(&payload).Encode(body))
		}
		// A stream that never ends is cut here; what it answered first stands.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req := httptest.NewRequest(method, path+"?"+query.Encode(), &payload).WithContext(ctx)
		req.Header.Set("X-Sweep-User", user.String())
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		defer func() {
			if recover() != nil {
				code = 599 // a panic, printed as such
			}
		}()
		r.ServeHTTP(rec, req)
		if method != http.MethodGet && (rec.Code < 300 || rec.Code >= 500) {
			// A deploy the call started in the background may still be writing:
			// Postgres then ends one of the two, and the copy is put back again.
			err := database.Exec(restoreSQL).Error
			for i := 0; err != nil && i < 5; i++ {
				err = database.Exec(restoreSQL).Error
			}
			must(t, err)
		}
		if os.Getenv("SWEEP_DEBUG") != "" && rec.Code >= 400 {
			t.Logf("DEBUG %d %s %s %s %.300s", rec.Code, method, path, payload.String(), rec.Body.String())
		}
		return rec.Code
	}

	var defects, blind []string
	emptyParams := map[string]bool{}
	used := map[string]bool{}
	sweep := func(method, route string) {
		var op *huma.Operation
		if item := api.OpenAPI().Paths[route]; item != nil {
			op = map[string]*huma.Operation{"GET": item.Get, "POST": item.Post, "PUT": item.Put, "PATCH": item.Patch, "DELETE": item.Delete}[method]
		}

		// Each path parameter and the key its values are found under.
		type param struct{ name, key, short string }
		var params []param
		var static []string
		for _, seg := range strings.Split(route, "/") {
			if !strings.HasPrefix(seg, "{") {
				static = append(static, seg)
				continue
			}
			p := param{name: strings.Trim(seg, "{}"), short: norm(static[len(static)-1])}
			if len(static) > 1 {
				p.key = norm(static[len(static)-2]) + "/" + p.short
			}
			params = append(params, p)
		}
		lookup := func(set idSet, p param) (string, bool) {
			if v, ok := set[p.key]; ok {
				return v, true
			}
			v, ok := set[p.short]
			return v, ok
		}

		// send makes the call: the path's parameters from foreign starting at
		// the from-th (the rest the caller's own), or one query or body field.
		send := func(user uuid.UUID, foreign idSet, from int, field string) (code int, sent string, ids map[string]bool) {
			path := route
			for i, p := range params {
				v, ok := lookup(mine, p)
				if !ok {
					v = "zz-sweep"
					emptyParams[method+" "+route+" {"+p.name+"}"] = true
				}
				if f, has := lookup(foreign, p); has && i >= from && p.name != "orgId" {
					v = f
				}
				path = strings.Replace(path, "{"+p.name+"}", url.PathEscape(v), 1)
			}
			q := &sweepRequest{oa: api.OpenAPI(), own: mine, foreign: foreign, field: field, ids: map[string]bool{}}
			query := url.Values{}
			var body any
			if op != nil {
				for _, p := range op.Parameters {
					if v, ok := q.value(p.Name, p.Schema, p.Required); ok && p.In == "query" {
						query.Set(p.Name, fmt.Sprint(v))
					}
				}
				if op.RequestBody != nil && op.RequestBody.Content["application/json"] != nil {
					body, _ = q.value("", op.RequestBody.Content["application/json"].Schema, true)
				}
			}
			return call(user, method, path, query, body), path, q.ids
		}

		plain, _, fields := send(owner, nil, len(params), "")
		unproved := map[string]bool{}
		for _, who := range callers {
			for _, other := range []struct {
				name string
				set  idSet
			}{{"B", neighbour}, {"C", stranger}} {
				attempt := func(variant string, from int, field string) {
					key := method + " " + route
					for _, k := range []string{key, key + " " + variant, key + " " + variant + " as admin"} {
						if sweepExceptions[k] != "" && (who.all || !strings.HasSuffix(k, " as admin")) {
							used[k] = true
							return
						}
					}
					code, sent, _ := send(who.id, other.set, from, field)
					if other.name == "C" {
						if none, _, _ := send(who.id, nowhere, from, field); none != code {
							defects = append(defects, fmt.Sprintf("%d  %s %s  %s  as %s: %d for an id that exists nowhere", code, method, route, variant, who.name, none))
						}
					}
					// Where the plain call does not succeed either, a refusal proves
					// something only when it is the check every route goes through
					// that refuses, or an access refusal the plain call did not get.
					refused := code != plain && (code == http.StatusForbidden || code == http.StatusNotFound)
					if plain/100 != 2 && !refused && svc.Permissions.CheckPath(context.Background(), sent) == nil {
						unproved[variant] = true
					}
					switch code {
					case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound,
						http.StatusUnprocessableEntity: // a validation that says the same of an id from elsewhere and of none
						return
					}
					if code != plain || plain/100 == 2 {
						defects = append(defects, fmt.Sprintf("%d  %s %s  %s  as %s", code, method, route, variant, who.name))
					}
				}
				for i, p := range params {
					// The owner's other project is theirs to name; what is
					// under it is not this project's.
					if _, has := lookup(other.set, p); !has || p.name == "orgId" || (p.name == "projectId" && other.name == "B" && who.all) {
						continue
					}
					attempt(other.name+":"+p.name, i, "")
				}
				for field := range fields {
					if _, has := other.set.find(field); !has || (norm(field) == "project" && other.name == "B" && who.all) {
						continue
					}
					attempt(other.name+":field."+field, len(params), field)
				}
			}
		}
		for variant := range unproved {
			blind = append(blind, fmt.Sprintf("%d  %s %s  %s", plain, method, route, variant))
		}
	}
	must(t, chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		sweep(method, route)
		return nil
	}))

	for key := range sweepExceptions {
		if !used[key] {
			t.Errorf("exception %q matches no route: remove it", key)
		}
	}
	sort.Strings(blind)
	t.Logf("%d cases the sweep cannot judge, their plain call failing here:\n%s", len(blind), strings.Join(blind, "\n"))
	// A route whose plain call stops succeeding here is no longer judged: one
	// more such case fails, so it is looked at rather than lost in the log.
	if len(blind) > sweepBlind {
		t.Errorf("%d cases cannot be judged, %d before: make their plain call succeed, or test them apart and raise sweepBlind", len(blind), sweepBlind)
	}
	var empty []string
	for k := range emptyParams {
		empty = append(empty, k)
	}
	sort.Strings(empty)
	t.Logf("%d path parameters with nothing to fill them:\n%s", len(empty), strings.Join(empty, "\n"))
	if len(empty) > sweepUnseeded {
		t.Errorf("%d path parameters have nothing to fill them, %d before: seed the new one in seedOrg or seedProject, or raise sweepUnseeded", len(empty), sweepUnseeded)
	}
	if len(defects) > 0 {
		sort.Strings(defects)
		t.Errorf("%d calls reached outside their parent (status, route, what was foreign, caller):\n%s", len(defects), strings.Join(defects, "\n"))
	}
}
