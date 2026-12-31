# packages/db

Shared GORM models and database utilities. Imported by `apps/api` and `apps/proxy` via the Go workspace `replace` directive.

---

## Contents

| File | Purpose |
|---|---|
| `db.go` | `Open()`, `Migrate()`, `FromEnv()`, `RegisterMigration()` |
| `models.go` | All 44 CE table definitions |
| `types.go` | Custom JSONB types: `EnvVarsMap`, `JSONObject`, `StringArray` |
| `crypto.go` | `EncryptedString` — AES-256-GCM GORM type |

---

## Schema

### Identity & Access

| Table | Purpose |
|---|---|
| `users` | Identity |
| `trusted_devices` | Remembered devices — skips 2FA prompt on re-login |
| `recovery_codes` | One-time 2FA recovery codes (hashed) |
| `dismissed_notices` | Console advisories a user has dismissed — per-user, keyed by a stable slug |
| `agent_tokens` | `magt-` tokens for agent principals (SHA-256 hashed, shown once) |
| `cli_logins` | A CLI waiting for someone to approve it in a browser (device flow): the user code both sides show, the device code's hash, its state |
| `cli_tokens` | `mcli-` tokens a CLI holds after an approved login, acting as the person who approved it (SHA-256 hashed, shown once). `reauth_at` is when its person last confirmed it was them through it |
| `sign_in_links` | One-time links into the console, made with the installation's sign-in link key (`SIGN_IN_LINK_KEY`) for one person: the `mlnk-` token's hash, its expiry (five minutes), when it was spent. Spent and lapsed ones are removed after a day |
| `console_sessions` | One row per sign-in to the console: browser, address, last seen, expiry. The console's token names its row (`sid`) and is good only while the row is live, so a sign-in can be ended; a password change or two-factor turned off ends all but the current one. `reauth_at` is when the person last confirmed it was them on it: the actions that ask to confirm go through for 15 minutes after that, or after signing in |
| `oauth_clients` | MCP clients that registered themselves (OAuth dynamic registration): name, redirect URIs, and a client secret's hash for one that asked for a secret |
| `oauth_grants` | Approved connections: who approved, the principal it acts as (them, or an agent), the organisation, the client's name as approved, last use, `revoked_at`. One live per principal, client and organisation (`idx_oauth_grant_live`) |
| `oauth_codes` | Authorization codes: single use, five minutes, with the redirect URI and PKCE challenge they were issued for |
| `oauth_tokens` | `moat-` access and `mort-` refresh tokens under a grant, SHA-256 hashed; a refresh token is marked when traded |
| `installed_licenses` | Enterprise licence tokens activated on this install |
| `fleet_links` | This install's link to an account plane (Meshploy Cloud): its connector address, its own key, the account plane's key, and the owner's reporting and agent apps switches. At most one row |
| `fleet_people` | People here who linked their own Meshploy account, so the agent apps they approved there act as them: the local user and the account plane's account id |
| `fleet_calls` | Every call an agent app made here through the account plane: the app, the person it acted as, the method and path, and how it was answered or why it was refused. Kept 90 days |
| `organizations` | Tenancy root. `network_isolation` closes each of its projects to the rest of the cluster; `members_share_publicly` lets members share a port on the internet (owners and admins always may); `metric_retention_days` is how long its metrics history is kept (0 is the default, 7); `runners_enabled` and `previews_enabled` are the features it has turned on, and one in use is always on |
| `organization_members` | User ↔ Org join (roles: owner / admin / member) |
| `mesh_reach` | Whether a member's machines may reach a granted service, stack or project on the mesh, once someone chose; without a row, databases are off and everything else on |
| `mesh_rules` | Network rules: a machine, and ports on it, that a person's machines, one machine or every machine of the organisation may reach; for what is not a Meshploy resource. Added to the generated mesh policy, no console permission |
| `mesh_policy_state` | One row: whether the mesh obeys its generated access policy, who switched it, and when Headscale was last given a policy (or why that failed) |
| `resource_permissions` | Per-resource ACL grants (service, stack, job, project, route, or `production`: a project's own level alone, by the project's ID). `source` is empty for a grant given directly, else `<kind>:<id>` for one an edition derives and writes out per person; every check reads both, and the console gives and removes only direct ones. Unique per source (`idx_resource_permission_grant_source`) |
| `org_invitations` | Email invitations to join an org |

### Projects & Infrastructure

| Table | Purpose |
|---|---|
| `projects` | K8s namespace: slug becomes the namespace name. `personal_of` marks a member's personal project, holding their shares, with no namespace and listed to them alone (`idx_one_personal_project`: one per member and organisation). A row with `parent_project_id` is an environment level of that project (`env_name`, `env_level`: 0 is production, each level below counts up), with a namespace of its own, `<project slug>-<level>`. `network_open` exempts it from its organization's network isolation; `sandboxed` runs its pods on gVisor; `members_share_publicly` lets the members who join their computers to it share them on the internet |
| `promotion_groups` | Services that move up a project's levels together, along their own `path` of level IDs, from the one that builds to production. `single` marks one made by copying one service down |
| `promotion_group_members` | A service lineage in a group; at most one group per lineage per project |
| `preview_settings` | Pull request previews of a project, one row while they are on: the level they copy (`base_level_id`), how many run at once, days kept without activity, whether they may use production's databases, whether they comment on the pull requests (`comments_off`) and the connection refused doing so (`comments_refused`, `comments_refused_by`), and the last check's error |
| `previews` | One per open pull request (project, `repo`, `number`): its branch and newest commit, the commit last sent to build, `status`, the services it copied with a hash of what each was made from and the commit each last built (`copies`), the comment kept on it (`comment_id`, what it last said and when), and the level that runs it (a `projects` row with `preview_of` set) |
| `nodes` | Mesh worker nodes + K3s + Headscale metadata. `os` is `linux`, `darwin` or `windows`; anything but Linux is always mesh only. `needs_review` marks a machine that joined by itself and that no admin has looked at yet. `project_id` is the project a member's computer was joined to with a token minted for it, cleared when the project is deleted. `cluster_agent_cert`, `cluster_agent_token` (encrypted) and `cluster_agent_port` are the cluster agent's identity on the node holding the cluster's server, for an API that reaches its cluster through one; at most one node carries them (`idx_one_cluster_agent`) |
| `node_registration_tokens` | `mreg-<hex>` tokens for legacy worker self-registration |
| `node_provisioning_tokens` | `mprov-<hex>` single-use provisioning tokens (hashed, with expiry). `cluster_agent` marks the one that registers the node holding the cluster's server with its agent, and nothing else. `project_id` marks a member's token for their own computer: it joins the network only, and the machine belongs to that project. `phone` marks an admin's leave for `created_by` to add one phone by signing in on it; nobody is shown its token |
| `domains` | Base domains an org routes on. Each carries its own `dns_mode` (`delegation` or `ondemand`); `is_primary` marks the one whose platform subdomains serve and that new routes default to; `retiring_at` stops new routes attaching while everything already on it keeps serving; `dns_provider_id`, on an on-demand domain only, names the DNS provider that writes its records; `project_id` reserves it for one project and its levels, whose routes alone may use it (a project with one cannot be deleted until it goes) |

### Workloads

| Table | Purpose |
|---|---|
| `stacks` | Docker Compose stacks — parsed spec + services, and the images their built services keep for rollback (`rollback_enabled`, `image_retention`) |
| `stack_runs` | One Sync or Apply of a stack and its rollout: the services in `depends_on` layers, each with its deployment and state, and what the apply said. The request answers with the first layer; the rest are followed here |
| `services` | Polymorphic workload: application or database. `slug` is the Kubernetes object name, fixed at creation and suffixed when the plain name is taken in the project; empty on pre-slug rows, which fall back to the display name. `lineage_id` ties the copies of one service across environment levels (a service's lineage is `COALESCE(lineage_id, id)`) |
| `service_ports` | Exposed ports per service |
| `build_configs` | Git source or an uploaded folder (`upload_*`: its digest, name and size, kept as a blob in the service's registry; built while `git_repo` is empty), builder type, registry target, and how many images it keeps for rollback: `rollback_enabled` on keeps the last `image_retention` (3 for a service made on its own), off keeps every one (1:1 with service) |
| `database_configs` | Engine, version, storage size (1:1 with service) |
| `volumes` | Persistent volumes |
| `volume_mounts` | Volume ↔ Service mount (path + read-only flag) |
| `volume_backup_configs` | Backup schedule for individual volumes |

### Variable Groups

| Table | Purpose |
|---|---|
| `variable_groups` | Named collections of key/value variables (project-scoped) |
| `variable_group_items` | Individual variable items within a group |
| `service_variable_groups` | Service ↔ VariableGroup join |
| `job_variable_groups` | Job ↔ VariableGroup join |
| `config_files` | Files projected into a workload at an absolute path; body is `EncryptedString` and never read back out (project-scoped) |
| `service_config_files` | Service ↔ ConfigFile join |
| `models` | Model files named once in a project: a Hugging Face repository at a commit, or https addresses |
| `model_credentials` | Saved Hugging Face tokens (`EncryptedString`), of one project and its levels or of every project |
| `model_files` | A model's files, each with its size and SHA-256 and how that checksum is known |
| `service_models` | Service ↔ Model join, with the read-only mount path |
| `model_copies` | A model's files on one machine for one project or level: size, status, progress, last use |
| `model_apis` | An app made to run a model as an API, with the variable group its callers attach |

### Traffic

| Table | Purpose |
|---|---|
| `routes` | Hostname → service routing rule. In an environment level the hostname carries the level's name (`app-staging`) while `subdomain` stays the service's own; `awaiting_deploy` marks a route copied into a level with its service, published by that service's first deploy there. `share_owner_id` marks a share (`meshploy share`): a route to a port of its owner's machine, with `share_expires_at` (nil: kept until stopped) and `shared_from` naming whose machine it is for the proxy's page when it does not answer |
| `ignored_endpoints` | Discovered endpoints recorded as known and correct (org-scoped: node + address + port). Written by the API, not yet by the console |
| `route_targets` | Target per route: a service, a node port, an address (with `target_tls` when it speaks HTTPS), or a redirect |
| `tcp_routes` | A port the gateway publishes and forwards over the mesh |
| `edge_versions` | One counter per thing the edge proxy keeps in memory (`routes` here; an edition adds its own), moved by every GORM write to the tables watched for it, in the write's transaction. The proxy reads it each second and reloads only when it moved |
| `edge_fallbacks` | During a migration whose edge was taken first: the old platform's edge on its side port, and the hostnames the proxy hands it while it has no route of its own. One row for the gateway, removed at Finish |

### Deployment History

| Table | Purpose |
|---|---|
| `deployments` | Deployment history + K8s artefacts + build log, and where the image came from: `source` (`build`, `promotion`, `bring_down`, `rollback`, `image`), branch, commit and its subject, and for an image moved between levels the level and deployment it came from; `image_removed_at` once its image was removed from the registry, when it can no longer be rolled back to |

### Jobs & Cron

| Table | Purpose |
|---|---|
| `jobs` | Job definition (image, command, schedule, concurrency) |
| `job_runs` | Individual run records (status, logs, started/finished at) |

### Integrations

| Table | Purpose |
|---|---|
| `storage_integrations` | S3-compatible storage credentials (org-scoped) |
| `registry_integrations` | Container registry credentials (org-scoped) |
| `dns_providers` | Connected DNS hosts (Cloudflare): the API token encrypted, and the zones it may write records in as of its last check (org-scoped). A domain still using one keeps it from being removed |
| `git_integrations` | Git provider connections (GitHub App; GitLab, Gitea/Forgejo and Bitbucket by token or OAuth). `purpose` is empty for reading repositories to build from, or `runners` for a GitHub App that only registers CI runners and is never offered to build from |

### Operations

| Table | Purpose |
|---|---|
| `backup_configs` | Scheduled DB backup config (service-scoped), with how often its backups are restore-checked |
| `restore_checks` | A database's newest backup restored into a scratch copy and counted, after a scheduled backup at most once a day or when asked: the backup, how long it took, what came back or why it did not. The newest 60 per backup config are kept |
| `runner_pools` | CI runner pools: up to `max_concurrent` ephemeral GitHub Actions runners for a GitHub organisation (or one repository), known to GitHub as a runner scale set named `name`, which workflows ask for with `runs-on`. `last_error` is why its listener last failed |
| `runner_jobs` | A pool's history: each CI job GitHub gave it, from the scale set's messages, one row per runner request, filled in as it is assigned, starts and finishes |
| `system_backup_configs` | Org-wide system backup config |
| `notification_channels` | Slack / Discord / webhook / email event routing |
| `notification_deliveries` | One row per attempt to send an event to a channel (success, error, test, retry); pruned after 30 days |
| `org_email_configs` | SMTP credentials per org |

### Templates

| Table | Purpose |
|---|---|
| `templates` | 1-click deployment blueprints (official + user-created) |

### Metrics history

| Table | Purpose |
|---|---|
| `node_metric_samples` | A node's node_exporter reading each minute (`resolution` `1m`), rates worked out at write time; after a day, five minutes of them averaged into one `5m` row with the highest CPU and memory kept. Deleted past the organization's `metric_retention_days` (default 7), or once the node is gone. No foreign key |
| `service_metric_samples` | The same for a service, summed over its running pods: CPU millicores, memory, pods, restarts (cumulative) |

---

## Migrations

`db.Migrate()` runs GORM `AutoMigrate` for all models, then `applyConstraints()`, which creates the unique indexes GORM cannot express as struct tags and runs a few idempotent data migrations (column cleanups and backfills):

| Index | Constraint |
|---|---|
| `idx_one_owner_per_org` | Exactly one owner per organisation (partial: `WHERE role = 'owner'`) |
| `idx_one_membership_per_person` | One membership per person per organisation; duplicates are removed first, the highest role kept |
| `idx_users_email_unique` | Email unique among humans only (partial: `WHERE email <> ''`); agents carry an empty email |
| `idx_variable_group_service` | At most one system-managed variable group per service (partial) |
| `idx_variable_group_item_key` | Item keys unique within a variable group |
| `idx_service_variable_group` | A service attaches a given group at most once |
| `idx_jobs_project_name` | Job names unique within a project |
| `idx_route_target_path` | One path rule per route |
| `idx_resource_permission_grant` | No duplicate permission grants |

Domain names are unique across all organisations through the `uniqueIndex` tag on `domains.base_domain`, so one org cannot claim another's domain.

`idx_one_primary_domain_per_org` is a partial unique index on `domains(organization_id) WHERE is_primary`: every base domain routes, and primary only decides whose platform subdomains serve, so two of them would leave that undecided.

Migrations run automatically on API startup; no migration CLI is needed.

---

## Encryption

`EncryptedString` is a custom GORM type that transparently encrypts on write and decrypts on read using AES-256-GCM. Call `db.SetEncryptionKey(key)` before any DB operation — the key must be exactly 32 characters.

Fields using this type (registry credentials, storage keys, git tokens) are stored as base64-encoded ciphertext and are never readable as plaintext in the database.

---

## Extension Registry

`db.RegisterMigration(fn)` registers additional schema migrations that run after `AutoMigrate` and `applyConstraints`. Call it from any package's `init()` to extend the schema without modifying `packages/db` directly.

---

## Usage

```go
import dbpkg "github.com/meshploy/packages/db"

// Open from DATABASE_URL env var
db, err := dbpkg.FromEnv()

// Or explicit DSN
db, err := dbpkg.Open(dsn)

// Run migrations
dbpkg.Migrate(db)

// Set encryption key before any encrypted field access
dbpkg.SetEncryptionKey(os.Getenv("ENCRYPTION_KEY"))
```
