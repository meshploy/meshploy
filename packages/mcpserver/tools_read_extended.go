package mcpserver

import (
	"context"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
	mcpsdk "github.com/mark3labs/mcp-go/server"

	"github.com/meshploy/packages/client"
)

func (s *srv) registerReadToolsExtended(ms *mcpsdk.MCPServer) {
	// ── Org members & invitations ─────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_org_members",
			mcp.WithDescription("List all members of the organization with their roles."),
		),
		s.handleListOrgMembers,
	)

	ms.AddTool(
		mcp.NewTool("list_invitations",
			mcp.WithDescription("List pending invitations for the organization."),
		),
		s.handleListInvitations,
	)

	// ── Permissions ───────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_member_permissions",
			mcp.WithDescription("List all resource permission grants for a specific member."),
			mcp.WithString("user_id", mcp.Required(), mcp.Description("User ID")),
		),
		s.handleListMemberPermissions,
	)

	ms.AddTool(
		mcp.NewTool("list_resource_permissions",
			mcp.WithDescription("List all users who have explicit permissions on a resource."),
			mcp.WithString("resource_type", mcp.Required(), mcp.Description("Resource type: project (all its environments), production (that one alone, by the project's ID), service, stack, or job"),
				mcp.Enum("project", "production", "service", "stack", "job")),
			mcp.WithString("resource_id", mcp.Required(), mcp.Description("Resource ID")),
		),
		s.handleListResourcePermissions,
	)

	// ── Backups ───────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_backup_configs",
			mcp.WithDescription("List backup configurations for a service."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
		),
		s.handleListBackupConfigs,
	)

	ms.AddTool(
		mcp.NewTool("list_backup_objects",
			mcp.WithDescription("List available backup objects (files) for a backup config."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("backup_config_id", mcp.Required(), mcp.Description("Backup config ID")),
		),
		s.handleListBackupObjects,
	)

	ms.AddTool(
		mcp.NewTool("get_system_backup",
			mcp.WithDescription("Get the system-wide (database + volumes) backup configuration."),
		),
		s.handleGetSystemBackup,
	)

	ms.AddTool(
		mcp.NewTool("list_system_backup_objects",
			mcp.WithDescription("List available system backup objects."),
		),
		s.handleListSystemBackupObjects,
	)

	// ── Notifications ─────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_notification_channels",
			mcp.WithDescription("List all notification channels (Slack, Discord, email, webhook)."),
		),
		s.handleListNotificationChannels,
	)

	// ── Domains ───────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_domains",
			mcp.WithDescription("List custom domains registered to the organization."),
		),
		s.handleListDomains,
	)

	// ── Node tokens ───────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("get_node_registration_token",
			mcp.WithDescription("Get the current node registration token (mreg-…) used when adding worker nodes."),
		),
		s.handleGetNodeRegistrationToken,
	)

	// ── Service details ───────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_service_pods",
			mcp.WithDescription("List running pods for a service. Requires K8s connectivity."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
		),
		s.handleListServicePods,
	)

	ms.AddTool(
		mcp.NewTool("get_database_config",
			mcp.WithDescription("Get the database configuration for a database-type service (engine, version, credentials)."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
		),
		s.handleGetDatabaseConfig,
	)

	ms.AddTool(
		mcp.NewTool("db_schema",
			mcp.WithDescription("Get the database schema (tables and columns) for a database-type service."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
		),
		s.handleDBSchema,
	)

	// ── Deployments ───────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("get_deployment",
			mcp.WithDescription("Get details of a specific deployment. Use list_deployments to find the deployment_id."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("service_id", mcp.Required(), mcp.Description("Service ID or name")),
			mcp.WithString("deployment_id", mcp.Required(), mcp.Description("Deployment ID")),
		),
		s.handleGetDeployment,
	)

	// ── Git integrations ──────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_git_integrations",
			mcp.WithDescription("List configured git integrations (GitHub, GitLab, Gitea, Bitbucket)."),
		),
		s.handleListGitIntegrations,
	)

	ms.AddTool(
		mcp.NewTool("list_git_repos",
			mcp.WithDescription("List repositories accessible via a git integration."),
			mcp.WithString("integration_id", mcp.Required(), mcp.Description("Git integration ID")),
		),
		s.handleListGitRepos,
	)

	ms.AddTool(
		mcp.NewTool("list_git_branches",
			mcp.WithDescription("List branches for a repository via a git integration."),
			mcp.WithString("integration_id", mcp.Required(), mcp.Description("Git integration ID")),
			mcp.WithString("repo_url", mcp.Required(), mcp.Description("Repository URL or full_name from list_git_repos")),
		),
		s.handleListGitBranches,
	)

	ms.AddTool(
		mcp.NewTool("detect_repository",
			mcp.WithDescription("Look at a repository's branch before creating a service from it: what the app is, and the builder, port, start command, memory and variables that fit it. "+
				"A repository holding several apps (a monorepo) lists them in apps, by folder: call again with root_dir set to a folder for that app's settings, then create_service with root_dir and the settings returned. "+
				"An app using its JavaScript workspace's own packages returns workspace_build with build_command, start_command, build_env_vars and watch_paths: pass them all to create_service. "+
				"unfetched names folders that are another repository a build never sees; tell the user."),
			mcp.WithString("repo", mcp.Required(), mcp.Description("Repository URL, or owner/name with integration_id")),
			mcp.WithString("branch", mcp.Required(), mcp.Description("Branch to look at")),
			mcp.WithString("integration_id", mcp.Description("Git integration ID for a private repository (list_git_integrations); omit for a public one")),
			mcp.WithString("root_dir", mcp.Description("The app's folder, as apps/web; omit for the root")),
		),
		s.handleDetectRepository,
	)

	// ── Registry & storage integrations ──────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_registry_integrations",
			mcp.WithDescription("List container registry integrations."),
		),
		s.handleListRegistryIntegrations,
	)

	ms.AddTool(
		mcp.NewTool("list_storage_integrations",
			mcp.WithDescription("List S3-compatible storage integrations used for backups."),
		),
		s.handleListStorageIntegrations,
	)

	ms.AddTool(
		mcp.NewTool("list_dns_providers",
			mcp.WithDescription("List connected DNS providers, with the zones each token may write records in as of its last check."),
		),
		s.handleListDNSProviders,
	)

	// ── Stacks ────────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_stack_services",
			mcp.WithDescription("List all services managed by a stack."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
			mcp.WithString("stack_id", mcp.Required(), mcp.Description("Stack ID or name")),
		),
		s.handleListStackServices,
	)

	// ── Routes ────────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_tcp_ports",
			mcp.WithDescription("List the TCP ports the gateway publishes for a project, with what each forwards to, whether it is listening, and who may connect."),
			mcp.WithString("project_id", mcp.Required(), mcp.Description("Project ID")),
		),
		s.handleListTCPPorts,
	)

	// ── Templates ─────────────────────────────────────────────────────────────

	ms.AddTool(
		mcp.NewTool("list_templates",
			mcp.WithDescription("List the one-click templates this server can deploy: ready-made apps with their compose and the values they ask for. Check here before writing a manifest by hand."),
		),
		s.handleListTemplates,
	)

	ms.AddTool(
		mcp.NewTool("get_template",
			mcp.WithDescription("Get a template's compose and the variables it declares, so you can see what deploying it would create, or edit the compose before deploying."),
			mcp.WithString("template_id", mcp.Required(), mcp.Description("Template ID, from list_templates")),
		),
		s.handleGetTemplate,
	)
}

// ── Handlers ──────────────────────────────────────────────────────────────────

func (s *srv) handleListOrgMembers(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	members, err := s.c.ListMembers(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPMember, 0, len(members))
	for _, m := range members {
		out = append(out, MCPMember{UserID: m.UserID, Role: m.Role, UserName: m.UserName, UserEmail: m.UserEmail})
	}
	return jsonResult(out)
}

func (s *srv) handleListInvitations(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	invs, err := s.c.ListInvitations(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPInvitation, 0, len(invs))
	for _, inv := range invs {
		out = append(out, MCPInvitation{ID: inv.ID, Email: inv.Email, Role: inv.Role, ExpiresAt: inv.ExpiresAt, Emailed: inv.Emailed})
	}
	return jsonResult(out)
}

func (s *srv) handleListMemberPermissions(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	userID := mcp.ParseString(req, "user_id", "")
	perms, err := s.c.ListMemberPermissions(s.orgID, userID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPPermission, 0, len(perms))
	for _, p := range perms {
		out = append(out, MCPPermission{
			ID:           p.ID,
			ResourceType: p.ResourceType,
			ResourceID:   p.ResourceID,
			Action:       p.Action,
			ResourceName: p.ResourceName,
			Via:          p.Via,
		})
	}
	return jsonResult(out)
}

func (s *srv) handleListResourcePermissions(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	resourceType := mcp.ParseString(req, "resource_type", "")
	resourceID := mcp.ParseString(req, "resource_id", "")
	perms, err := s.c.ListResourcePermissions(s.orgID, resourceType, resourceID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPPermissionsWithUser, 0, len(perms))
	for _, p := range perms {
		out = append(out, MCPPermissionsWithUser{UserID: p.UserID, UserName: p.UserName, UserEmail: p.UserEmail, Action: p.Action, Via: p.Via})
	}
	return jsonResult(out)
}

func (s *srv) handleListBackupConfigs(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	configs, err := s.c.ListBackupConfigs(s.orgID, projectID, svc.ID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPBackupConfig, 0, len(configs))
	for _, bc := range configs {
		out = append(out, MCPBackupConfig{
			ID:                   bc.ID,
			StorageIntegrationID: bc.StorageIntegrationID,
			Schedule:             bc.Schedule,
			RetentionDays:        bc.RetentionDays,
			Enabled:              bc.Enabled,
		})
	}
	return jsonResult(out)
}

func (s *srv) handleListBackupObjects(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	configID := mcp.ParseString(req, "backup_config_id", "")
	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	objects, err := s.c.ListBackupObjects(s.orgID, projectID, svc.ID, configID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPBackupObject, 0, len(objects))
	for _, o := range objects {
		out = append(out, MCPBackupObject{Key: o.Key, Size: o.Size, LastModified: o.LastModified})
	}
	return jsonResult(out)
}

func (s *srv) handleGetSystemBackup(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	sb, err := s.c.GetSystemBackup(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(map[string]any{
		"id":                     sb.ID,
		"storage_integration_id": sb.StorageIntegrationID,
		"schedule":               sb.Schedule,
		"retention_days":         sb.RetentionDays,
		"enabled":                sb.Enabled,
	})
}

func (s *srv) handleListSystemBackupObjects(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	objects, err := s.c.ListSystemBackupObjects(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPBackupObject, 0, len(objects))
	for _, o := range objects {
		out = append(out, MCPBackupObject{Key: o.Key, Size: o.Size, LastModified: o.LastModified})
	}
	return jsonResult(out)
}

func (s *srv) handleListNotificationChannels(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	channels, err := s.c.ListNotificationChannels(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPNotificationChannel, 0, len(channels))
	for _, ch := range channels {
		out = append(out, MCPNotificationChannel{ID: ch.ID, Name: ch.Name, Type: ch.Type, Enabled: ch.Enabled, Events: ch.Events})
	}
	return jsonResult(out)
}

func (s *srv) handleListDomains(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	domains, err := s.c.ListDomains(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPDomain, 0, len(domains))
	for _, d := range domains {
		out = append(out, MCPDomain{ID: d.ID, Domain: d.Domain, Verified: d.Verified, IsPrimary: d.IsPrimary, DNSMode: d.DNSMode})
	}
	return jsonResult(out)
}

func (s *srv) handleGetNodeRegistrationToken(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	tok, err := s.c.GetNodeRegistrationToken(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPRegistrationToken{Token: tok.Token, ExpiresAt: tok.ExpiresAt})
}

func (s *srv) handleListServicePods(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	pods, err := s.c.ListPods(s.orgID, projectID, svc.ID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPPod, 0, len(pods))
	for _, p := range pods {
		out = append(out, MCPPod{Name: p.Name, Phase: p.Phase, Ready: p.Ready, Restarts: p.Restarts, NodeName: p.NodeName, StartedAt: p.StartedAt})
	}
	return jsonResult(out)
}

func (s *srv) handleGetDatabaseConfig(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	dc, err := s.c.GetDatabaseConfig(s.orgID, projectID, svc.ID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(MCPDatabaseConfig{Engine: dc.Engine, Version: dc.Version, StorageGB: dc.StorageGB, DBName: dc.DBName, DBUser: dc.DBUser})
}

func (s *srv) handleDBSchema(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	tables, err := s.c.DBSchema(s.orgID, projectID, svc.ID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(tables)
}

func (s *srv) handleGetDeployment(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	serviceRef := mcp.ParseString(req, "service_id", "")
	deploymentID := mcp.ParseString(req, "deployment_id", "")
	svc, err := s.c.GetServiceByName(s.orgID, projectID, serviceRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	d, err := s.c.GetDeployment(s.orgID, projectID, svc.ID, deploymentID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	deployedAt := ""
	if d.DeployedAt != nil {
		deployedAt = *d.DeployedAt
	}
	return jsonResult(MCPDeployment{ID: d.ID, Status: d.Status, Image: d.Image, DeployedAt: deployedAt})
}

func (s *srv) handleListGitIntegrations(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	items, err := s.c.ListGitIntegrations(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPGitIntegration, 0, len(items))
	for _, g := range items {
		out = append(out, MCPGitIntegration{ID: g.ID, Name: g.Name, Provider: g.Provider, AuthMethod: g.AuthMethod, Connected: g.Connected})
	}
	return jsonResult(out)
}

func (s *srv) handleListGitRepos(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	integrationID := mcp.ParseString(req, "integration_id", "")
	repos, err := s.c.ListRepos(s.orgID, integrationID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(repos)
}

func (s *srv) handleListGitBranches(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	integrationID := mcp.ParseString(req, "integration_id", "")
	repoURL := mcp.ParseString(req, "repo_url", "")
	branches, err := s.c.ListBranches(s.orgID, integrationID, repoURL)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(branches)
}

func (s *srv) handleDetectRepository(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	d, err := s.c.DetectRepository(s.orgID, client.DetectBody{
		GitIntegrationID: mcp.ParseString(req, "integration_id", ""),
		Repo:             mcp.ParseString(req, "repo", ""),
		Branch:           mcp.ParseString(req, "branch", ""),
		RootDir:          mcp.ParseString(req, "root_dir", ""),
	})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(d)
}

func (s *srv) handleListRegistryIntegrations(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	items, err := s.c.ListRegistryIntegrations(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPRegistryIntegration, 0, len(items))
	for _, r := range items {
		out = append(out, MCPRegistryIntegration{ID: r.ID, Name: r.Name, Provider: r.Provider, Namespace: r.Namespace, Endpoint: r.Endpoint})
	}
	return jsonResult(out)
}

func (s *srv) handleListStorageIntegrations(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	items, err := s.c.ListStorageIntegrations(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPStorageIntegration, 0, len(items))
	for _, st := range items {
		out = append(out, MCPStorageIntegration{ID: st.ID, Name: st.Name, Provider: st.Provider, Endpoint: st.Endpoint, Region: st.Region, Bucket: st.Bucket})
	}
	return jsonResult(out)
}

func (s *srv) handleListDNSProviders(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	items, err := s.c.ListDNSProviders(s.orgID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(items)
}

func (s *srv) handleListStackServices(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	stackRef := mcp.ParseString(req, "stack_id", "")
	st, err := s.c.GetStackByName(s.orgID, projectID, stackRef)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	services, err := s.c.ListStackServices(s.orgID, projectID, st.ID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPService, 0, len(services))
	for _, svc := range services {
		out = append(out, MCPService{ID: svc.ID, Name: svc.Name, Type: svc.Type, Status: svc.Status, Image: svc.Image})
	}
	return jsonResult(out)
}

// suppress unused import warning
var _ = fmt.Sprintf

func (s *srv) handleListTCPPorts(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	projectID := mcp.ParseString(req, "project_id", "")
	routes, err := s.c.ListTCPRoutes(s.orgID, projectID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPTCPRoute, 0, len(routes))
	for _, r := range routes {
		out = append(out, toMCPTCPRoute(r))
	}
	return jsonResult(out)
}

func (s *srv) handleListTemplates(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	tpls, err := s.c.ListTemplates()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := make([]MCPTemplate, 0, len(tpls))
	for _, t := range tpls {
		out = append(out, toMCPTemplate(t))
	}
	return jsonResult(out)
}

func (s *srv) handleGetTemplate(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	templateID := mcp.ParseString(req, "template_id", "")
	if templateID == "" {
		return mcp.NewToolResultError("template_id is required"), nil
	}
	detail, err := s.c.GetTemplate(templateID)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	out := struct {
		Template MCPTemplate `json:"template"`
		Compose  string      `json:"compose"`
	}{Compose: detail.Compose}
	if detail.Manifest != nil {
		out.Template = toMCPTemplate(*detail.Manifest)
	}
	return jsonResult(out)
}
