package db

//go:generate go run ./cmd/gen-dbml

import (
	"fmt"
	"os"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// ---------------------------------------------------------------------------
// Connection
// ---------------------------------------------------------------------------

// Open connects to Postgres using the provided DSN.
func Open(dsn string) (*gorm.DB, error) {
	conn, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		return nil, err
	}
	return conn, countEdgeChanges(conn)
}

// FromEnv connects using DATABASE_URL.
// Expected format: postgres://user:password@host:5432/dbname?sslmode=disable
func FromEnv() (*gorm.DB, error) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return nil, fmt.Errorf("DATABASE_URL is not set")
	}
	return Open(dsn)
}

// FromEnvLazily connects using DATABASE_URL without reaching the database
// first: each query connects, and fails while it is down. For a process that
// serves from its own saved copy while the database is away, so starting it
// must not wait for one.
func FromEnvLazily() (*gorm.DB, error) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return nil, fmt.Errorf("DATABASE_URL is not set")
	}
	conn, err := gorm.Open(postgres.Open(dsn), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		return nil, err
	}
	return conn, countEdgeChanges(conn)
}

// ---------------------------------------------------------------------------
// Extensible Migration Registry (Open-Core pattern)
//
// CE code calls Migrate() which runs all CE AutoMigrate + the eeHooks slice.
// The EE module registers its own migrations via RegisterMigration() from an
// init() function. Because the CE binary never imports the EE module, eeHooks
// stays empty in CE builds - the CE codebase remains completely unaware of EE.
// ---------------------------------------------------------------------------

var eeHooks []func(*gorm.DB) error

// RegisterMigration appends an EE migration function to the registry.
// Intended to be called from the EE module's init().
func RegisterMigration(fn func(*gorm.DB) error) {
	eeHooks = append(eeHooks, fn)
}

// MigrationsRegistered reports how many extension migrations are registered.
// Zero in a Community build.
func MigrationsRegistered() int { return len(eeHooks) }

// ---------------------------------------------------------------------------
// Migrate
// ---------------------------------------------------------------------------

// Migrate runs AutoMigrate for all CE models, applies supplementary DB-level
// constraints, and then calls any registered EE migration hooks.
func Migrate(db *gorm.DB) error {
	if err := countEdgeChanges(db); err != nil {
		return err
	}
	if err := db.AutoMigrate(
		// Identity & Access
		&User{},
		&TrustedDevice{},
		&RecoveryCode{},
		&DismissedNotice{},
		&AgentToken{},
		&CLILogin{},
		&CLIToken{},
		&SignInLink{},
		&ConsoleSession{},
		&OAuthClient{},
		&OAuthGrant{},
		&OAuthCode{},
		&OAuthToken{},
		&InstalledLicense{},
		&FleetLink{},
		&FleetPerson{},
		&FleetCall{},
		&Organization{},
		&OrganizationMember{},
		&ResourcePermission{},
		&MeshReach{},
		&MeshPolicyState{},
		&MeshRule{},

		// Projects & Infrastructure
		&Project{},
		&PromotionGroup{},
		&PromotionGroupMember{},
		&Node{},
		&NodeRegistrationToken{},
		&NodeProvisioningToken{},

		// Domains (a domain may name the DNS provider that writes its records)
		&DNSProvider{},
		&Domain{},

		// Workloads
		&Stack{},
		&StackRun{},
		&Service{},
		&ServicePort{},
		&BuildConfig{},
		&DatabaseConfig{},
		&Volume{},
		&VolumeMount{},
		&VolumeBackupConfig{},

		// Variable Groups
		&VariableGroup{},
		&VariableGroupItem{},
		&ServiceVariableGroup{},
		&ConfigFile{},
		&ServiceConfigFile{},

		// Models
		&ModelCredential{},
		&Model{},
		&ModelFile{},
		&ServiceModel{},
		&ModelCopy{},
		&ModelAPI{},

		// Discovery
		&IgnoredEndpoint{},

		// Traffic (Domain must migrate before Route; Route before RouteTarget)
		&Route{},
		&RouteTarget{},
		&TCPRoute{},
		&EdgeFallback{},
		&EdgeVersion{},

		// Deployment History
		&Deployment{},

		// Jobs & Cron Jobs
		&Job{},
		&JobRun{},
		&JobVariableGroup{}, // after Job: it references one

		// Integrations
		&StorageIntegration{},
		&RegistryIntegration{},
		&GitIntegration{},

		// Pull request previews (after what they name: projects, GitIntegration)
		&PreviewSettings{},
		&Preview{},

		// Operations
		&BackupConfig{},
		&RestoreCheck{},
		&RunnerPool{},
		&RunnerJob{},
		&SystemBackupConfig{},
		&NotificationChannel{},
		&NotificationDelivery{},
		&OrgEmailConfig{},

		// Invitations
		&OrgInvitation{},

		// Templates
		&Template{},

		// Metrics history
		&NodeMetricSample{},
		&ServiceMetricSample{},
	); err != nil {
		return fmt.Errorf("automigrate: %w", err)
	}

	if err := applyConstraints(db); err != nil {
		return fmt.Errorf("constraints: %w", err)
	}

	// Run EE migration hooks (no-op in CE builds)
	for _, fn := range eeHooks {
		if err := fn(db); err != nil {
			return fmt.Errorf("ee migration: %w", err)
		}
	}

	return nil
}

// applyConstraints creates DB-level constraints that GORM's AutoMigrate
// cannot express via struct tags alone, and ensures all FK constraints carry
// the correct ON DELETE behavior (idempotent - safe to run on every startup).
func applyConstraints(db *gorm.DB) error {
	stmts := []string{
		// One live connection per principal and client: approving again
		// replaces it rather than stacking a second.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_oauth_grant_live
			ON oauth_grants(principal_id, client_ref, organization_id) WHERE revoked_at IS NULL`,
		// Exactly one owner per organization
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_one_owner_per_org
		 ON organization_members (organization_id)
		 WHERE role = 'owner'`,
		// One membership per person per organization: a role is read from a
		// person's one row. Where there are several, the highest role stays,
		// the oldest of equals.
		`DELETE FROM organization_members WHERE id IN (
		   SELECT id FROM (
		     SELECT id, ROW_NUMBER() OVER (
		       PARTITION BY organization_id, user_id
		       ORDER BY CASE role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, created_at, id
		     ) AS n FROM organization_members
		   ) ranked WHERE n > 1)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_one_membership_per_person
		 ON organization_members (organization_id, user_id)`,
		// User email is unique among humans only. Agents carry an empty email and
		// must not collide with each other, so the full unique index created by the
		// old `uniqueIndex` struct tag is replaced with a partial one. AutoMigrate
		// never drops the retired index itself, so drop it explicitly first.
		`DROP INDEX IF EXISTS idx_users_email`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_unique
		 ON users (email)
		 WHERE email <> ''`,
		// Variable group item keys must be unique within a group
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_variable_group_item_key
		 ON variable_group_items (group_id, key)`,
		// A service can only attach a given group once
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_service_variable_group
		 ON service_variable_groups (service_id, group_id)`,
		// Nor can a job
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_job_variable_group
		 ON job_variable_groups (job_id, group_id)`,
		// A pool's name is its runs-on label, so one per organisation
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_runner_pool_name
		 ON runner_pools (organization_id, name)`,
		// A job's messages arrive more than once; each writes one row. GitHub
		// sends the runner request id as 0, so the job id is the key.
		`DROP INDEX IF EXISTS idx_runner_job_request`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_runner_job_key
		 ON runner_jobs (pool_id, job_id) WHERE job_id <> ''`,
		// A pool's history reads a page at a time, newest finished first
		`CREATE INDEX IF NOT EXISTS idx_runner_job_pool_finished
		 ON runner_jobs (pool_id, finished_at DESC, id DESC)`,
		// A channel's delivery log reads newest first
		`CREATE INDEX IF NOT EXISTS idx_delivery_channel_time
		 ON notification_deliveries (channel_id, created_at DESC)`,
		// Only one system-managed group per service
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_variable_group_service
		 ON variable_groups (service_id)
		 WHERE service_id IS NOT NULL`,
		// Job names must be unique within a project
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_project_name
		 ON jobs (project_id, name)`,
		// One path rule per route
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_route_target_path
		 ON route_targets (route_id, path)`,
		// No duplicate permission grants, per source: a person may hold the
		// same action directly and from another source, and losing one leaves
		// the other.
		`DROP INDEX IF EXISTS idx_resource_permission_grant`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_resource_permission_grant_source
		 ON resource_permissions (organization_id, user_id, resource_type, resource_id, action, source)`,
		// Drop columns moved from routes → route_targets (idempotent cleanup)
		`ALTER TABLE routes DROP COLUMN IF EXISTS service_id`,
		`ALTER TABLE routes DROP COLUMN IF EXISTS target_ip`,
		`ALTER TABLE routes DROP COLUMN IF EXISTS target_port`,

		// Volume status "pending" was renamed to "idle": with a
		// WaitForFirstConsumer provisioner an unmounted volume rests unprovisioned
		// indefinitely, which "pending" wrongly implied was work in progress.
		`UPDATE volumes SET status = 'idle' WHERE status = 'pending'`,
		`ALTER TABLE volumes ALTER COLUMN status SET DEFAULT 'idle'`,

		// A workspace with runner pools has runners on: a feature in use is
		// never off (service.FeatureService).
		`UPDATE organizations SET runners_enabled = true
		 WHERE NOT runners_enabled AND id IN (SELECT organization_id FROM runner_pools)`,

		// Nixpacks was retired for Railpack, which reads the same projects: a
		// service saved with it builds with Railpack from now on.
		`UPDATE build_configs SET builder = 'railpack' WHERE builder = 'nixpacks'`,

		// Backfill stack ownership onto volumes and routes created before the
		// column existed. Without this, a destroy on an existing stack would find
		// no volumes or routes to remove and silently do less than it says.
		//
		// Volumes: stack apply names them "<stack>-<compose volume>", so the name
		// is the record of which stack made it. Scoped to the same project, and
		// only where nothing is claimed yet, so it is idempotent and cannot steal
		// a volume from a stack that already owns it.
		`UPDATE volumes v SET stack_id = st.id
		 FROM stacks st
		 WHERE v.stack_id IS NULL
		   AND st.project_id = v.project_id
		   AND v.name LIKE st.name || '-%'`,
		// Routes: derived from what they point at rather than from a name. A route
		// whose targets all resolve to services of one stack was created for that
		// stack; one spanning several stacks, or mixing stack and standalone
		// services, is deliberately left unclaimed - destroying it would remove a
		// hostname another stack is still serving.
		`UPDATE routes r SET stack_id = sub.stack_id
		 FROM (
		   SELECT rt.route_id, MIN(s.stack_id::text)::uuid AS stack_id
		   FROM route_targets rt
		   LEFT JOIN services s ON s.id = rt.service_id
		   GROUP BY rt.route_id
		   HAVING COUNT(DISTINCT s.stack_id) = 1 AND bool_and(s.stack_id IS NOT NULL)
		 ) sub
		 WHERE r.id = sub.route_id AND r.stack_id IS NULL`,

		// A database's port is internal and not HTTP; one stored as public HTTP
		// makes discovery advertise it as an http:// URL. Only databases are
		// repaired: whether an application's port is meant to be public cannot
		// be told from the row.
		`UPDATE service_ports sp SET is_http = false, is_public = false
		 FROM services s
		 WHERE sp.service_id = s.id AND s.type = 'database'
		   AND (sp.is_http OR sp.is_public)`,

		// Drop old single-port columns from services (idempotent - no-op when already absent)
		`ALTER TABLE services DROP COLUMN IF EXISTS port`,
		`ALTER TABLE services DROP COLUMN IF EXISTS node_port`,

		// Exactly one primary domain per organization. Every base domain routes;
		// primary only decides whose platform subdomains serve and what a new
		// route defaults to, so two of them would leave that undecided.
		// One cluster agent per installation: an API reaches one cluster, so a
		// second agent's identity could only be a mistake or an attempt to
		// take its traffic.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_one_cluster_agent
		 ON nodes ((true))
		 WHERE cluster_agent_cert <> ''`,
		// One personal project per member of an organisation: their first
		// two shares at once must not make two.
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_one_personal_project
		 ON projects (organization_id, personal_of)
		 WHERE personal_of IS NOT NULL`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_one_primary_domain_per_org
		 ON domains (organization_id)
		 WHERE is_primary`,
		// An org with no primary domain gets its oldest one. The NOT EXISTS
		// guard keeps it idempotent and never overrides a primary someone chose.
		`UPDATE domains d SET is_primary = true
		 WHERE d.id IN (
		     SELECT DISTINCT ON (organization_id) id FROM domains
		     ORDER BY organization_id, created_at, id
		   )
		   AND NOT EXISTS (
		     SELECT 1 FROM domains p
		     WHERE p.organization_id = d.organization_id AND p.is_primary
		   )`,
	}

	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}

	// Data migration: backfill service_ports from the old single-port columns.
	// Wrapped in a column-existence check so it is a pure no-op on fresh installs.
	var portColExists bool
	db.Raw(`SELECT EXISTS (
		SELECT 1 FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'services' AND column_name = 'port'
	)`).Scan(&portColExists)
	if portColExists {
		if err := db.Exec(`
			INSERT INTO service_ports (id, created_at, updated_at, service_id, name, port, is_http, is_primary, is_public, node_port)
			SELECT gen_random_uuid(), NOW(), NOW(), id, 'http',
			       COALESCE(NULLIF(port, 0), 3000), true, true, true,
			       COALESCE(NULLIF(node_port, 0), 0)
			FROM services
			WHERE id NOT IN (SELECT service_id FROM service_ports)
		`).Error; err != nil {
			return err
		}
	}

	type fkSpec struct {
		table, column, refTable, onDelete string
	}
	fks := []fkSpec{
		// Agent tokens → the agent's users row CASCADE (delete agent → tokens go)
		{"agent_tokens", "agent_id", "users", "CASCADE"},
		// Organization → children CASCADE
		{"organization_members", "organization_id", "organizations", "CASCADE"},
		{"projects", "organization_id", "organizations", "CASCADE"},
		{"nodes", "organization_id", "organizations", "CASCADE"},
		{"node_registration_tokens", "organization_id", "organizations", "CASCADE"},
		{"storage_integrations", "organization_id", "organizations", "CASCADE"},
		{"registry_integrations", "organization_id", "organizations", "CASCADE"},
		{"git_integrations", "organization_id", "organizations", "CASCADE"},
		{"notification_channels", "organization_id", "organizations", "CASCADE"},
		{"notification_deliveries", "organization_id", "organizations", "CASCADE"},
		{"notification_deliveries", "channel_id", "notification_channels", "CASCADE"},
		{"domains", "organization_id", "organizations", "CASCADE"},
		{"dns_providers", "organization_id", "organizations", "CASCADE"},
		// Removing a provider a domain still uses is refused by the service,
		// naming the domains. SET NULL rather than RESTRICT so deleting the
		// organisation, which cascades to both, is never blocked by the order.
		{"domains", "dns_provider_id", "dns_providers", "SET NULL"},
		// A project with a domain reserved for it cannot be deleted until the
		// domain is (the service says so, naming it), because the domain's
		// records go with it. CASCADE for the organisation's delete, which
		// removes both.
		{"domains", "project_id", "projects", "CASCADE"},
		{"resource_permissions", "organization_id", "organizations", "CASCADE"},
		// The rest of what hangs off an organisation. Left at the default these
		// tables block the delete outright, and an operator removing an
		// organisation gets a foreign-key error rather than an empty install.
		{"routes", "organization_id", "organizations", "CASCADE"},
		{"tcp_routes", "organization_id", "organizations", "CASCADE"},
		{"templates", "organization_id", "organizations", "CASCADE"},
		{"ignored_endpoints", "organization_id", "organizations", "CASCADE"},
		{"node_provisioning_tokens", "organization_id", "organizations", "CASCADE"},
		{"org_email_configs", "organization_id", "organizations", "CASCADE"},
		{"system_backup_configs", "organization_id", "organizations", "CASCADE"},
		{"system_backup_configs", "storage_integration_id", "storage_integrations", "CASCADE"},
		// A membership and a permission grant describe a principal. Deleting
		// one - a person, or an agent, which is a users row too - has to take
		// them with it.
		{"organization_members", "user_id", "users", "CASCADE"},
		{"resource_permissions", "user_id", "users", "CASCADE"},
		// Project → children CASCADE
		{"services", "project_id", "projects", "CASCADE"},
		{"routes", "project_id", "projects", "CASCADE"},
		{"jobs", "project_id", "projects", "CASCADE"},
		// Job → children CASCADE
		{"job_runs", "job_id", "jobs", "CASCADE"},
		// Job → node SET NULL
		{"jobs", "node_id", "nodes", "SET NULL"},
		// Service → children CASCADE
		{"service_ports", "service_id", "services", "CASCADE"},
		{"build_configs", "service_id", "services", "CASCADE"},
		{"database_configs", "service_id", "services", "CASCADE"},
		{"deployments", "service_id", "services", "CASCADE"},
		{"backup_configs", "service_id", "services", "CASCADE"},
		// Join tables and volume mounts also hang off a service. Without these the
		// FK defaults to NO ACTION and deleting a service fails outright - the
		// attachment rows are bookkeeping, not something to preserve past the
		// service they describe.
		{"service_variable_groups", "service_id", "services", "CASCADE"},
		{"volume_mounts", "service_id", "services", "CASCADE"},
		// A system-managed group exists only for its service.
		{"variable_groups", "service_id", "services", "CASCADE"},
		// Variable group → its attachments and items.
		{"service_variable_groups", "group_id", "variable_groups", "CASCADE"},
		{"job_variable_groups", "group_id", "variable_groups", "CASCADE"},
		{"job_variable_groups", "job_id", "jobs", "CASCADE"},
		{"variable_group_items", "group_id", "variable_groups", "CASCADE"},
		// Volume → its mounts; project → its volumes and stacks.
		{"volume_mounts", "volume_id", "volumes", "CASCADE"},
		{"volumes", "project_id", "projects", "CASCADE"},
		{"stacks", "project_id", "projects", "CASCADE"},
		// A volume pinned to a node outlives the node record.
		{"volumes", "node_id", "nodes", "SET NULL"},
		// Stack-created resources outlive their stack. SET NULL, matching
		// services: deleting a stack records that the link is gone, it does not
		// destroy stored data or take a live hostname out of the proxy.
		{"volumes", "stack_id", "stacks", "SET NULL"},
		{"config_files", "project_id", "projects", "CASCADE"},
		// A project's variable groups and TCP routes go with it, like its
		// routes. Without these, deleting any project that ever held a service
		// failed: creating a service creates its system-managed group.
		{"variable_groups", "project_id", "projects", "CASCADE"},
		{"tcp_routes", "project_id", "projects", "CASCADE"},
		// A TCP route outlives what it points at, the way an HTTP route's
		// target does: the gateway port stays, pointing nowhere, rather than
		// disappearing because a service was deleted.
		{"tcp_routes", "service_id", "services", "SET NULL"},
		{"tcp_routes", "node_id", "nodes", "SET NULL"},
		{"config_files", "stack_id", "stacks", "SET NULL"},
		{"service_config_files", "service_id", "services", "CASCADE"},
		{"service_config_files", "config_file_id", "config_files", "CASCADE"},
		{"models", "project_id", "projects", "CASCADE"},
		{"models", "stack_id", "stacks", "SET NULL"},
		{"models", "credential_id", "model_credentials", "SET NULL"},
		{"model_credentials", "organization_id", "organizations", "CASCADE"},
		{"model_credentials", "project_id", "projects", "CASCADE"},
		{"model_files", "model_id", "models", "CASCADE"},
		{"service_models", "service_id", "services", "CASCADE"},
		{"service_models", "model_id", "models", "CASCADE"},
		{"model_copies", "model_id", "models", "CASCADE"},
		{"model_copies", "project_id", "projects", "CASCADE"},
		{"model_copies", "node_id", "nodes", "CASCADE"},
		{"routes", "stack_id", "stacks", "SET NULL"},
		{"services", "stack_id", "stacks", "SET NULL"},
		// RouteTarget → Route CASCADE
		{"route_targets", "route_id", "routes", "CASCADE"},
		// RouteTarget → service/node SET NULL
		{"route_targets", "service_id", "services", "SET NULL"},
		{"route_targets", "node_id", "nodes", "SET NULL"},
		// Sibling connections SET NULL
		{"services", "node_id", "nodes", "SET NULL"},
		{"build_configs", "git_integration_id", "git_integrations", "SET NULL"},
		{"build_configs", "registry_integration_id", "registry_integrations", "SET NULL"},
		{"backup_configs", "storage_integration_id", "storage_integrations", "CASCADE"},
	}

	for _, fk := range fks {
		if err := ensureFK(db, fk.table, fk.column, fk.refTable, fk.onDelete); err != nil {
			return fmt.Errorf("ensureFK %s.%s: %w", fk.table, fk.column, err)
		}
	}

	return nil
}

// ensureFK drops any existing FK constraint on table.column and recreates it
// with the specified ON DELETE behavior. Idempotent across restarts.
func ensureFK(db *gorm.DB, table, column, refTable, onDelete string) error {
	var constraints []string
	db.Raw(`
		SELECT tc.constraint_name
		FROM information_schema.table_constraints tc
		JOIN information_schema.key_column_usage kcu
			ON tc.constraint_name = kcu.constraint_name
			AND tc.table_schema = kcu.table_schema
		WHERE tc.constraint_type = 'FOREIGN KEY'
			AND tc.table_schema = 'public'
			AND tc.table_name = ?
			AND kcu.column_name = ?
	`, table, column).Scan(&constraints)

	for _, c := range constraints {
		if err := db.Exec(fmt.Sprintf(`ALTER TABLE %s DROP CONSTRAINT IF EXISTS "%s"`, table, c)).Error; err != nil {
			return err
		}
	}

	name := fmt.Sprintf("fk_%s_%s", table, column)
	return db.Exec(fmt.Sprintf(
		`ALTER TABLE %s ADD CONSTRAINT "%s" FOREIGN KEY (%s) REFERENCES %s(id) ON DELETE %s`,
		table, name, column, refTable, onDelete,
	)).Error
}
