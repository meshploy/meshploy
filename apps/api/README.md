# apps/api

The Meshploy REST API. Built with Go, Chi router, and [Huma](https://huma.rocks/) for automatic OpenAPI 3.1 spec generation.

---

## Stack

| | |
|---|---|
| Language | Go 1.26+ |
| Router | Chi |
| OpenAPI | Huma v2 (OpenAPI 3.1, automatic schema + docs) |
| Database | GORM + PostgreSQL (via `packages/db`) |
| Auth | JWT (HS256, 24h expiry) + TOTP 2FA; `magt-` agent tokens for automation |

---

## Directory structure

`apps/api/` is a thin entrypoint — its `main.go` just calls `server.Main()`. The actual API core (config, HTTP handlers, business logic) lives in `packages/server`, which `apps/api` imports via a `go.work` replace directive. This split lets the API core be reused (e.g. embedded as the in-gateway `/mcp` server) without depending on the `apps/api` binary.

```
apps/api/
├── main.go        # Calls server.Main() — no business logic here
├── Dockerfile
├── go.mod
└── tools/

packages/server/
├── server.go       # HTTP server setup, route registration
├── entrypoint.go   # Main() — config load, DB connect, server start
├── config/         # Typed env config — Load() from environment
├── middleware/     # Auth() resolves a JWT or magt- agent token; RequireAuth() 401s anything off the public allowlist
├── handler/        # HTTP layer only — thin, delegates to service
│   ├── handler.go          # Handler struct, Register(), RegisterRaw()
│   ├── access.go           # checkAccess(), checkOrgAdminAccess(), checkOrgMemberAccess() helpers
│   ├── auth.go             # /auth/register, /auth/login, /me, TOTP, 2FA
│   ├── reauth.go           # Confirm it's you (POST /me/reauth), and the check of the actions that ask for it
│   ├── agent.go            # Agent principals: create, list, token mint/rotate/revoke, delete
│   ├── mcp.go              # Remote MCP (Streamable HTTP) at /mcp — agent-token authed, permission-scoped
│   ├── org.go              # Org CRUD, member management, invitations
│   ├── project.go          # Project CRUD
│   ├── environment.go      # Environment levels: order, create, rename (hostnames re-derived)
│   ├── promotion.go        # Groups, lineages across levels, promotion, board, own databases
│   ├── environment.go      # Environment levels: list, create above/below, rename
│   ├── promotion.go        # Promotion groups, promote, board, own database, copy down, bring down
│   ├── permission.go       # Per-resource permission grants
│   ├── node.go             # Node CRUD, self-register, self-deregister, metrics
│   ├── workload.go         # Service CRUD, env vars, build/db config, pods
│   ├── stack.go            # Stack CRUD, apply, sync
│   ├── job.go              # Job CRUD, trigger, run history
│   ├── volume.go           # Volume CRUD, mounts, backup config
│   ├── route.go            # Route CRUD, targets, hostname verify
│   ├── domain.go           # Domain CRUD + DNS verification
│   ├── deployment.go       # Deployment list, trigger, rollback, SSE logs
│   ├── backup.go           # Service backups + system backup
│   ├── notification.go     # Notification channels
│   ├── email_config.go     # Org SMTP config
│   ├── variable_group.go   # Variable group CRUD + service attach/detach
│   ├── git_integration.go  # Git provider integrations + OAuth callbacks
│   ├── registry.go         # Registry integration CRUD
│   ├── storage.go          # Storage integration CRUD
│   ├── terminal.go         # WebSocket: node terminal + pod terminal
│   ├── webhook.go          # Inbound webhooks (GitHub push, deploy token)
│   ├── webhook_git.go      # Inbound push webhooks for GitLab, Gitea/Forgejo, Bitbucket
│   ├── template.go         # One-click template catalog
│   ├── config_file.go      # Config file CRUD + attach/detach
│   ├── model.go            # Model CRUD, repository lookup, attach/detach, download, check
│   ├── entitlement.go      # Licence status + activation
│   ├── brand.go            # An org's brand: by host (public, the sign-in page) or by org
│   ├── ondemand_tls.go     # Caddy ask endpoint for on-demand TLS
│   ├── extension.go        # Extension point: extra routes (EE)
│   ├── system.go           # Version, exposure notice, install/uninstall scripts
│   └── health.go           # GET /health
├── service/        # Business logic — one file per domain
│   ├── service.go          # Services aggregate struct + New()
│   ├── auth.go             # Register (user + default org in tx), Login, TOTP
│   ├── reauth.go           # What counts as confirmed, and for how long (ReauthWindow)
│   ├── agent.go            # Agent principals + agent_tokens; ResolveToken() for the auth middleware
│   ├── org.go              # Org CRUD, member management, invitations
│   ├── project.go          # Project CRUD
│   ├── permission.go       # Resource permission grants
│   ├── node.go             # Node CRUD, registration/provisioning tokens, monitor
│   ├── node_exporter.go    # Live metrics scraping from node_exporter
│   ├── workload.go         # Service CRUD, env vars, build/db config
│   ├── stack.go            # Stack parse, apply, sync
│   ├── job.go              # Job CRUD, trigger, reconciler goroutine
│   ├── volume.go           # Volume CRUD, mounts, K8s PVC lifecycle
│   ├── route.go            # Route + target CRUD
│   ├── domain.go           # Domain CRUD + DNS verification
│   ├── deployment.go       # Deployment trigger, rollback, K8s Job lifecycle
│   ├── backup.go           # Backup schedule, trigger, restore, retention
│   ├── backup_executor.go  # Backup/restore K8s Job execution
│   ├── notification.go     # Notification dispatch (Slack, Discord, email, webhook)
│   ├── email_config.go     # Org SMTP config
│   ├── variable_group.go   # Variable group CRUD + service attachment
│   ├── git_integration.go  # Git provider connections + OAuth flows
│   ├── registry.go         # Registry integration CRUD
│   ├── storage.go          # Storage integration CRUD
│   ├── db_explorer.go      # Live DB query + schema via K8s exec
│   ├── system.go           # Version info, install/uninstall script serving
│   ├── template.go         # Template catalog fetch/cache + deploy
│   ├── config_file.go      # Config files projected into workloads via Secrets
│   ├── model.go            # Models: CRUD, attachments, which levels may use one
│   ├── model_copy.go       # A model's copies on machines: download, check, tidy, where a service runs
│   ├── model_serve.go      # Running a chat model as an API: an app of llama.cpp's server
│   ├── model_api.go        # The apps models run as: which, asking one something, changing its key
│   ├── model_hub.go        # Hugging Face: a repository's files at a commit
│   ├── exposure.go         # Host-firewall exposure notice + dismissed notices
│   ├── entitlement.go      # Licence verification + entitlements
│   ├── brand.go            # An org's brand; Meshploy's until an edition registers a source
│   ├── extension.go        # Extension point: per-org quotas (EE)
│   ├── orphans.go          # Cluster workloads that no service owns
│   ├── workload_status.go  # Reconciles stored service status with the cluster
│   ├── volume_status.go    # Reconciles stored volume status with its claim
│   ├── wsticket.go         # Single-use tickets for WebSocket auth
│   └── headscale.go        # Headscale API client (list, get, delete, rename nodes)
├── k8s/            # Kubernetes client helpers
├── templates/      # Built-in template assets
└── version/        # Build/version metadata
```

---

## API routes

Routes are under `/api/v1` unless listed under **Outside /api/v1**. Most need `Authorization: Bearer <token>`, where the token is a user's JWT (24h) or an agent's `magt-` token. The server is fail-closed: a route that is not on its public allowlist returns `401` without a token.

This lists every route registered in `packages/server/handler`. Auth: ✓ needs a bearer token, `public` needs none, otherwise the credential the route checks instead.

An id in a path belongs to the one before it: a service named under a project that is not its own, or a project under another organisation, is a `404`, as an id that exists nowhere. So is an id in a body naming another organisation's domain, node, registry, storage, project or member. A call from outside (a webhook, a node leaving) answers alike for an id that exists and one that does not. Detaching what is not attached is a `204`.

The OpenAPI spec is at `/openapi.json` and Huma's docs page at `/docs`. Both need the same `Authorization` header, so fetch the spec with a token:

```bash
curl -H "Authorization: Bearer <token>" https://api.<your-domain>/openapi.json
```

### Actions that ask to confirm

On top of the role or right each takes, the actions with a lasting impact follow one grid (`packages/server/handler/grid.go`, `GET /access-grid`): who may do them, and when a person must have confirmed it was them.

| Action | Takes | Agent's key | App (OAuth, Meshploy Cloud) | Asks to confirm |
|---|---|---|---|---|
| Erase or overwrite data: delete a database, a volume or a project, reset or restore a database, destroy a stack holding one or with `delete_volumes`, remove an orphan workload with `delete_data` (admin) | delete | below production | below production | in production |
| Write to a database: `db/query` without `read_only` | update | below production | no | in production |
| Change a database's password: `database-password` | update | below production | below production | in production |
| Cut back the backups of a database or a volume: delete a config, lower its `retention_days`, pause one that has run, or add or move one that keeps for less long than another of the same database | update | below production | below production | in production |
| Open a terminal in a service | update | below production | no | in production |
| Add or remove a machine: its tokens, a phone, a cluster agent | admin | yes | no | never |
| Join a computer to the network only: a provisioning token with the `mesh` role | admin | yes | yes | never |
| Open a terminal on a machine | admin | no | no | always |
| Give access: invite or add a member, grant one a right, create a member agent or give it a token or a connection, open the network (a rule, someone's reach, a machine's owner), let previews use production's databases | admin | no | no | never |
| Remove a member, or leave | admin | no | no | always |
| Make, add or invite an admin; create an admin agent, or give it a token or a connection; grant an agent a right | admin | no | no | always |
| Cut back the system's backups, or remove a storage integration | admin | no | no | always |
| Delete the organization | owner | no | no | always |
| Restore the system database, turn the mesh policy on or off, migrate from Dokploy (`credential`, `prepare`), upgrade the cluster's k3s or change its night patches | server's owner | no | no | always |

Production is a project with `env_level` 0; deleting a level below never asks. What an agent or an app may not do is a plain 403. Confirming is `POST /me/reauth` within the last 15 minutes, through the same console session or CLI token. A console session that began within them counts too, one opened by a sign-in link included; a CLI token just approved does not, nor does a session opened by an app linked through Meshploy Cloud. Otherwise the answer is a 403 titled `Reauthentication required`: confirm, then send the request again.

`AGENT_DELETES_PROJECTS` is the one exception: an agent's own key deletes a project in production all the same, for an operator whose program does so for the people it hosts.

### Auth & identity

| Method | Path | Auth | Description |
|---|---|---|---|
| POST | `/auth/login` | public | Login and receive a JWT naming a console session (`sid`), good while that session is live |
| POST | `/auth/logout` | ✓ | End the console session making the request |
| POST | `/auth/recovery` | public | Complete login with a one-time recovery code |
| POST | `/auth/register` | public | Register a new user |
| GET | `/auth/status` | public | Check whether registration is open (no users exist yet) |
| POST | `/auth/totp` | public | Complete login with TOTP code |
| GET | `/me` | ✓ | Get current user |
| POST | `/me/reauth` | ✓ | Confirm it's you: `code` from your authenticator app with two-factor on, else your `password`. The console session or CLI token the request came with then counts as confirmed for 15 minutes. 204; 422 for a wrong one, 429 after too many wrong codes or passwords. See [Actions that ask to confirm](#actions-that-ask-to-confirm) |
| PATCH | `/me/password` | ✓ | Change current user password |
| POST | `/me/recovery-codes/regenerate` | ✓ | Regenerate 2FA recovery codes (requires current TOTP code) |
| DELETE | `/me/totp` | ✓ | Disable 2FA (requires current TOTP code or a recovery code) |
| DELETE | `/me/trusted-devices` | ✓ | Forget every device trusted to skip the 2FA code |
| POST | `/me/totp/enable` | ✓ | Verify TOTP code and enable 2FA |
| POST | `/me/totp/setup` | ✓ | Generate a new TOTP secret, not yet enabled (requires the password) |
| GET | `/me/cli-sessions` | ✓ | Your logged-in CLIs, the most recently used first; `current` marks the one asking |
| DELETE | `/me/cli-sessions/{id}` | ✓ | Log one of your CLIs out |
| GET | `/me/sessions` | ✓ | Where you are signed in to the console: browser, address, last seen; `current` marks the one asking |
| DELETE | `/me/sessions/{id}` | ✓ | Sign one of your console sessions out |
| DELETE | `/me/sessions` | ✓ | Sign out everywhere else: every console session but the one asking |

### CLI login

A CLI logs in through a browser, as OAuth's device flow does: it starts a login and polls; a person signed in to the console sees the same code the terminal shows and approves; the CLI collects an `mcli-` token that acts as them, once. The token lapses after 90 days unused.

| Method | Path | Auth | Description |
|---|---|---|---|
| POST | `/cli/logins` | public | Start a login (`host`, optional `door`: the console to approve at). Returns the device code (the CLI's secret), the user code, the approval link, the API address to save, the polling interval and expiry |
| POST | `/cli/logins/token` | public | Poll with the device code: `pending`, `denied`, `expired`, `approved` with the token once, then `collected` |
| GET | `/cli/logins/{code}` | ✓ | A login waiting for approval, by its user code (any case, dash optional) |
| POST | `/cli/logins/{code}/approve` | ✓ | Approve it. A browser session only: an agent or CLI token is refused |
| POST | `/cli/logins/{code}/deny` | ✓ | Deny it. A browser session only |
| DELETE | `/cli/session` | ✓ | Log out the CLI making the request (an `mcli-` token only) |

### Sign-in links

An installation that sets `SIGN_IN_LINK_KEY` lets whoever holds the key make a one-time link that signs a person in to the console, skipping their password and second factor: an operator opening a console for someone, as Cloud's Open button does for a workspace's owner. The key is as strong as the database, so it lives beside the database's password. The link is the console's `/link`, its `mlnk-` token in the fragment so no server on the way logs it; it is spent once, within five minutes. Unset, making one answers 404.

| Method | Path | Auth | Description |
|---|---|---|---|
| POST | `/system/sign-in-links` | key | Make a link for the person signing in with `email` (an agent has none), landing on `next`, a path on the console. Takes the key in `X-Sign-In-Link-Key`. Returns the `url` and its expiry |
| POST | `/auth/sign-in-link` | public | Spend a link's `token`, starting a console session: returns the session's `token` |

### OAuth for MCP clients

Meshploy is the OAuth authorization server for its own `/mcp`, so a client that can only connect by signing in (Claude on the web and the desktop) can connect. `/mcp` answers a request without a working credential with `401` and `WWW-Authenticate: Bearer resource_metadata=...`; the client reads the metadata, registers itself, sends a person to the console's `/oauth/authorize` page to approve, and trades the code (PKCE S256) for an `moat-` access token (an hour) and an `mort-` refresh token (rotated on every use; a copied one presented again ends the connection). A connection acts as the person who approved it or, chosen by an owner or admin, as one of the organisation's agents. Its access token opens `/mcp` and nothing else: the API accepts it only on `/mcp`'s own calls back to it.

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/.well-known/oauth-protected-resource` | public | RFC 9728 metadata for `/mcp` (also at `.../oauth-protected-resource/mcp`) |
| GET | `/.well-known/oauth-authorization-server` | public | RFC 8414 metadata: endpoints, `S256`, grant types |
| POST | `/oauth/register` | public | RFC 7591 dynamic client registration. Redirect URIs must be `https`, or `http` to loopback |
| POST | `/oauth/token` | public | `authorization_code` with `code_verifier`, or `refresh_token` (form-encoded) |
| GET | `/oauth/authorize` | ✓ | What a client asking to connect is, for the approval page. A browser session only |
| POST | `/oauth/authorize` | ✓ | Approve (in `org_id`, as yourself or as `agent_id`) or deny; answers where to send the browser. A browser session only. As an admin agent, it [asks to confirm](#actions-that-ask-to-confirm) |
| GET | `/orgs/{orgId}/oauth/connections` | ✓ | Your connections; `?user_id=`, `?agent_id=` or `?all=true` for an owner or admin. Disconnected ones stay listed |
| GET | `/orgs/{orgId}/cli-sessions` | ✓ admin | CLIs signed in as the organisation's members (`?user_id=` for one); `elsewhere` marks one whose person also belongs to another organisation |
| DELETE | `/orgs/{orgId}/cli-sessions/{id}` | ✓ admin | Sign out a member's CLI. Refused (409) while they also belong to another organisation, where it acts as them too |
| GET | `/orgs/{orgId}/console-sessions` | ✓ admin | Console sign-ins of the organisation's members (`?user_id=` for one), with `elsewhere` as for CLIs |
| DELETE | `/orgs/{orgId}/console-sessions/{id}` | ✓ admin | Sign a member out of the console. Refused (409) while they also belong to another organisation |
| GET | `/orgs/{orgId}/session-counts` | ✓ admin | Connected sessions per member: assistants connected here, and signed-in CLIs |
| DELETE | `/orgs/{orgId}/oauth/connections/{id}` | ✓ | Disconnect: your own, or any for an owner or admin |

### Orgs, members & invitations

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/invitations/{token}` | invite token | Get invitation info by token (public); `account_exists` says the address already has an account |
| POST | `/invitations/{token}/accept` | invite token | Accept an invitation and create an account (public). 409 when the address already has one |
| POST | `/invitations/{token}/join` | ✓ | Accept an invitation with the account you are signed in as; refused (403) for another address |
| GET | `/orgs` | ✓ | List organizations for the authenticated user |
| POST | `/orgs` | ✓ | Create an organization, only on a server that has none: Community runs one per server (409 otherwise) |
| GET | `/orgs/{orgId}` | ✓ | Get an organization |
| PATCH | `/orgs/{orgId}` | ✓ | Update an organization |
| GET | `/orgs/{orgId}/metrics/settings` | ✓ | How many days metrics are kept (`retention_days`) and the `choices` |
| PUT | `/orgs/{orgId}/metrics/settings` | ✓ admin | `{"retention_days": 7}`, one of 1, 3, 7, 14, 30. Rows past it go at the next hourly cleanup |
| GET | `/orgs/{orgId}/features` | ✓ admin | The features the workspace turns on (`runners`, `previews`): `enabled`, and `used_by`, the runner pools or the projects with previews on. Members read `runners_enabled` and `previews_enabled` on the organization |
| PUT | `/orgs/{orgId}/features/{feature}` | ✓ admin | `{"enabled": true}` turns one on. 409 when turning off one that is in use. While one is off, making a runners App or pool, or turning previews on for a project, is a 409 |
| PUT | `/orgs/{orgId}/network-isolation` | ✓ admin | `{"enabled": true}` closes each of the organization's projects to the rest of the cluster: its pods take traffic only from the project's own pods and levels, from projects that use one of its services' published variables, and from the nodes (the proxy, published ports). Outgoing traffic is unchanged. Off (the default) removes every policy it made. Enforced by k3s's own NetworkPolicy controller |
| GET | `/orgs/{orgId}/sandbox` | ✓ | The nodes prepared to run sandboxed pods (labelled `meshploy.com/sandbox=true` by `meshploy install sandbox`), the sandboxed projects and levels the caller can see, with `required` where a rule makes it so, and `new_projects`: whether a project created now starts sandboxed (`new_projects_required` and `new_projects_why` when a rule makes it so) |
| PUT | `/orgs/{orgId}/sandbox` | ✓ admin | `{"new_projects": true}` starts the organization's new projects sandboxed when their creator does not say; existing projects keep their own. Refused (409) while no node can run sandboxed pods |
| DELETE | `/orgs/{orgId}` | ✓ | Delete an organization (owner only). [Asks to confirm](#actions-that-ask-to-confirm) |
| GET | `/orgs/{orgId}/invitations` | ✓ | List pending invitations. `emailed` says the link was emailed to the invited address, and then `token` is absent |
| POST | `/orgs/{orgId}/invitations` | ✓ | Invite someone. A person only. Emailed to them when the organization has an email configuration (409 when that fails, and nothing is kept), else the answer's `token` makes the link to pass on. As admin, [asks to confirm](#actions-that-ask-to-confirm) |
| POST | `/orgs/{orgId}/invitations/{invitationId}/send` | ✓ admin | Email a pending invitation again, for another seven days. 429 within a minute of the last |
| GET | `/orgs/{orgId}/members` | ✓ | List organization members. Owners and admins also get `totp_enabled`, except for someone who is in another organization too |
| POST | `/orgs/{orgId}/members` | ✓ | Add a member to an organization. 409 for one who is already in it. A person only. As admin, [asks to confirm](#actions-that-ask-to-confirm) |
| PATCH | `/orgs/{orgId}/members/{userId}` | ✓ | Update a member's role. Another admin's: the owner only. To admin: a person only, and it [asks to confirm](#actions-that-ask-to-confirm) |
| DELETE | `/orgs/{orgId}/members/{userId}` | ✓ | Remove a member from an organization, or leave it. Another admin: the owner only; never the owner, nor an agent (422: [delete it](#agents) instead). The optional body, `{"remove_nodes": [], "revoke_agent_tokens": []}`, names by id their machines that leave the mesh and the agent tokens they created that are revoked (422 for one not theirs, and nothing is done). Their phones always leave; the rest of their machines become the organisation's (no owner). Their OAuth connections here are revoked, and with no organisation left, so are their console sessions and CLI tokens. 200 with `{"removed_nodes": [], "revoked_agent_tokens": []}`, what goes with them: a machine is off the mesh within a minute, or once Headscale answers. [Asks to confirm](#actions-that-ask-to-confirm) |
| POST | `/orgs/{orgId}/members/{userId}/reset-totp` | ✓ admin | Turn off the 2FA of a member who lost it, with the caller's own `password` and TOTP `code`, so the caller needs 2FA on (403 otherwise): the owner for anyone else, an admin for a plain member, never an agent. Signs them out of the console. Refused (409) while they also belong to another organisation |

### Permissions

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/access-grid` | ✓ | Who may do the [actions with a lasting impact](#actions-that-ask-to-confirm), as the API applies it: what the console shows |
| GET | `/orgs/{orgId}/jobs/{resourceId}/permissions` | ✓ | List permissions on a job |
| GET | `/orgs/{orgId}/members/{userId}/permissions` | ✓ | List all permission grants for a member |
| POST | `/orgs/{orgId}/members/{userId}/permissions` | ✓ | Grant a permission to a member. `resource_type` `project` covers all its levels; `production`, with the project's ID, that level alone and not the project itself. 404 for a resource of another organisation. A person only; to an agent, it [asks to confirm](#actions-that-ask-to-confirm) |
| DELETE | `/orgs/{orgId}/members/{userId}/permissions` | ✓ | Revoke a permission from a member |
| GET | `/orgs/{orgId}/productions/{resourceId}/permissions` | ✓ | List permissions on a project's production alone |
| GET | `/orgs/{orgId}/projects/{resourceId}/permissions` | ✓ | List permissions on a project |
| GET | `/orgs/{orgId}/services/{resourceId}/permissions` | ✓ | List permissions on a service |
| GET | `/orgs/{orgId}/stacks/{resourceId}/permissions` | ✓ | List permissions on a stack |

### Agents

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/agents` | ✓ | List agent principals in an org, with their tokens' metadata; `created_by` is the person who made each token |
| POST | `/orgs/{orgId}/agents` | ✓ | Create an agent principal and mint its first token. A person only; an admin one [asks to confirm](#actions-that-ask-to-confirm). `expires_at` ends the token; left out, it never ends (the console sends 90 days) |
| DELETE | `/orgs/{orgId}/agents/{agentId}` | ✓ | Delete an agent principal and all its tokens/grants |
| POST | `/orgs/{orgId}/agents/{agentId}/tokens` | ✓ admin | Mint an additional token for an agent (rotation); `expires_at` as above. A person only; for an admin agent, it asks to confirm |
| DELETE | `/orgs/{orgId}/agents/{agentId}/tokens/{tokenId}` | ✓ | Revoke an agent token |

### Licence & entitlements

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/entitlements` | ✓ | Current license entitlements for this install |
| POST | `/entitlements/license` | ✓ | Install a license token |

### Brand

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/brand` | public | The brand of the organisation the request's host belongs to, for the sign-in page; Meshploy's on any other host |
| GET | `/orgs/{orgId}/brand` | ✓ | An organisation's brand (members) |

### Projects

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects` | ✓ | List projects in an organization, each with the levels below production the caller may open |
| POST | `/orgs/{orgId}/projects` | ✓ | Create a project; `sandboxed` (optional) runs its apps and jobs on gVisor, and left out follows the organization's `new_projects`. Refused (409) asking for no sandbox where a rule requires one, or for one no node can run |
| GET | `/orgs/{orgId}/projects/{projectId}` | ✓ | Get a project |
| PATCH | `/orgs/{orgId}/projects/{projectId}` | ✓ | Update a project |
| PUT | `/orgs/{orgId}/projects/{projectId}/network-open` | ✓ admin | `{"open": true}` exempts the project, or the level, from the organization's network isolation: any pod in the cluster may reach it again |
| GET | `/orgs/{orgId}/projects/{projectId}/sandbox` | ✓ | Whether the project's, or the level's, apps and jobs run on gVisor: `on`, and `required` with `why` when a rule makes it so |
| PUT | `/orgs/{orgId}/projects/{projectId}/sandbox` | ✓ admin | `{"on": true}` runs its apps and jobs on gVisor instead of the host's kernel and moves the running ones at once (services roll); its managed databases stay on the host's kernel. Refused (409) while no node can run sandboxed pods, while an app or job is pinned to one that cannot, or, switching off, while it is required. Builds are never sandboxed |
| DELETE | `/orgs/{orgId}/projects/{projectId}` | ✓ | Delete a project. In production, [asks to confirm](#actions-that-ask-to-confirm) |
| DELETE | `/orgs/{orgId}/projects/{projectId}/build-cache` | ✓ | Clear a project's build cache: its claim, every builder's folder in it |

### Environments

A project is its own production level; each level below it is a project of its own (`parent_project_id`), with its own namespace, so every route above works inside a level. `{projectId}` may be any level.

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects/{projectId}/environments` | ✓ | A project's levels, production first. Asked with the project's id, someone granted only some of them gets those; with the id of a level they may view, all of them |
| POST | `/orgs/{orgId}/projects/{projectId}/environments` | ✓ | Add a level above or below an existing one; starts empty |
| PATCH | `/orgs/{orgId}/projects/{projectId}/environment` | ✓ | Rename a level: its hostnames are re-derived, its namespace stays |
| GET | `/orgs/{orgId}/projects/{projectId}/board` | ✓ | Levels, groups, and what each service runs at each level |
| GET | `/orgs/{orgId}/projects/{projectId}/promotion-groups` | ✓ | List promotion groups |
| POST | `/orgs/{orgId}/projects/{projectId}/promotion-groups` | ✓ | Create a group; its services are copied into the level it enters at, the only one that builds |
| PATCH | `/orgs/{orgId}/projects/{projectId}/promotion-groups/{groupId}` | ✓ | Rename a group |
| DELETE | `/orgs/{orgId}/projects/{projectId}/promotion-groups/{groupId}` | ✓ | Delete a group; its services stay where they are |
| POST | `/orgs/{orgId}/projects/{projectId}/promotion-groups/{groupId}/services` | ✓ | Add services, merging away any single-service group they were in |
| DELETE | `/orgs/{orgId}/projects/{projectId}/promotion-groups/{groupId}/services/{lineageId}` | ✓ | Take a service out of a group; its copies keep running |
| POST | `/orgs/{orgId}/projects/{projectId}/promotion-groups/{groupId}/promote` | ✓ | Promote from this level to the next on the group's path, as the same images; needs update on the target level. `?overwrite=true` also replaces a newer image built there (a hotfix) |
| GET | `/orgs/{orgId}/projects/{projectId}/promotion-groups/{groupId}/preflight` | ✓ | Per service: new to the target, own variables it brings, and what would block it (variables from below) |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/copy-to-level` | ✓ | Copy a service into a lower level as a group of its own |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/bring-down` | ✓ | Run a service's current image in a lower level |
| DELETE | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/level-copy` | ✓ | Delete this level's copy of a service and its routes; the level uses the one above, and the service leaves a group that builds here |
| POST | `/orgs/{orgId}/projects/{projectId}/own-database` | ✓ | Give this level its own copy of a database it uses from above, `empty` or `clone` (restores the source's latest backup) |
| GET | `/orgs/{orgId}/projects/{projectId}/preview-settings` | ✓ | How a project previews its pull requests; `enabled` false when it does not. `repos` are the repositories it reads, or would; `production_services` the services in production, databases aside, that previews call; `checked_at` is absent until the settings as they are have been checked |
| PUT | `/orgs/{orgId}/projects/{projectId}/preview-settings` | ✓ | Turn pull request previews on, or change them: `base_level_id` (the level they copy), `max_active` (5), `idle_days` (7), `use_production_database`, which takes an owner or admin in person to turn on, `comments_off` (each preview otherwise keeps one comment on its pull request; `comments_refused` names the connection that may not write one, a GitHub App by its slug, and `comments_refused_by` its provider). On the project itself, not a level (422). A changed base or database rule makes the previews again |
| DELETE | `/orgs/{orgId}/projects/{projectId}/preview-settings` | ✓ | Turn previews off and delete the ones there are |
| GET | `/orgs/{orgId}/projects/{projectId}/previews` | ✓ | Open pull requests and their previews: status (`live`, `waiting`, `idle`, `removed`, `failed`), commit, level, services, hostnames |
| POST | `/orgs/{orgId}/projects/{projectId}/previews/sync` | ✓ | Look at the open pull requests now, in the background; the outcome is `last_error` in the settings. 409 when previews are off |
| DELETE | `/orgs/{orgId}/projects/{projectId}/previews/{previewId}` | ✓ | Delete a preview until its pull request's next push |

### Nodes & cluster

| Method | Path | Auth | Description |
|---|---|---|---|
| DELETE | `/nodes/self-deregister` | node token | Self-deregister a node using its registration token and node ID. Every refusal is one 401, whatever the id names |
| GET | `/edge/snapshot` | edge node secret | The edge's snapshot for a proxy with no database: routes, TCP ports, mesh gate state, page brands, stopped services. Only the node holding the cluster agent, with its `mnode-` secret and `X-Meshploy-Node`, on a `CLUSTER_AGENT` API; 401 otherwise. With `routes` and `mesh` (the versions held) it waits up to `wait` seconds (25 at most) for them to move, and answers 204 when they did not |
| POST | `/edge/tcp-status` | edge node secret | What became of TCP routes on the edge: `{"routes":[{"id","status","last_error"}]}`, status `open`, `paused` or `failed` |
| POST | `/nodes/self-register` | registration token | Self-register a node using a registration token. The node holding the cluster's server on a `CLUSTER_AGENT` API also sends `cluster_agent` (`certificate`, `token`, `port`), only with a provisioning token minted for it: 422 for any other token, 409 when an agent is already registered. The same machine registering again after a revocation keeps its node |
| GET | `/orgs/{orgId}/cluster/headscale-preauth-key` | ✓ | Get the most recent active Headscale preauth key |
| POST | `/orgs/{orgId}/cluster/headscale-preauth-key` | ✓ | Generate a new Headscale preauth key for joining the WireGuard mesh |
| GET | `/orgs/{orgId}/cluster/join-token` | ✓ | Get a token for joining the cluster: the server's own on a gateway; through a cluster agent, one it mints that lasts an hour (`expires_at`) |
| GET | `/orgs/{orgId}/projects/{projectId}/map` | ✓ | Everything a level's map is drawn from, in one read: services, stacks, routes, volumes, troubles, build hints, and which services read another's published variables |
| GET | `/orgs/{orgId}/placement` | ✓ | Org admins. Where every service runs: each node's allocatable room and what its pods request, each service's pods, requests, pinned node and the nodes its volumes' data is bound to |
| GET | `/orgs/{orgId}/placement/nodes/{node}/what-if` | ✓ | Org admins. What would happen if the cluster node went down: per service, keeps running, moves (and where), or stays down and why. Nothing is stopped |
| GET | `/orgs/{orgId}/cluster/mesh-health` | ✓ | Report whether the control plane can reach Headscale |
| GET | `/orgs/{orgId}/cluster/orphans` | ✓ | List cluster workloads that no service owns |
| DELETE | `/orgs/{orgId}/cluster/orphans/{namespace}/{name}` | ✓ | Remove a cluster workload that no service owns. With `delete_data`, in production, [asks to confirm](#actions-that-ask-to-confirm) |
| POST | `/orgs/{orgId}/node-provisioning-tokens` | ✓ | Create a single-use node provisioning token. `cluster_agent: true` mints the one for the node holding the cluster's server, with its cluster agent; only on a `CLUSTER_AGENT` API (422 otherwise), and only while none is registered (409) |
| POST | `/orgs/{orgId}/phone-allowances` | ✓ admin | Let a person (`user_id`) add one phone, until the `expires_at` answered, a day later. Allowing them again extends the same leave |
| GET | `/nodes/join-phone` | ✓ | Whether an admin has allowed the caller a phone they have not added yet (`allowed`) |
| POST | `/nodes/join-phone` | ✓ | Add the caller's own phone. `key` is the one Tailscale's app opened the console with. Only from a console session (403 for a token), and 403 when no admin allowed them one, 422 when the key has expired, 409 when the device is already someone else's machine, 503 when Headscale does not answer |
| POST | `/orgs/{orgId}/projects/{projectId}/join-tokens` | ✓ | A single-use token for the caller to join their own computer to a project they may deploy in (no admin needed). The machine joins the network only (a cluster role is refused with 422, before the token is spent), is the caller's, and belongs to the project itself, a level included (`nodes.project_id`). The project's limits are asked at minting and again at joining |
| GET | `/orgs/{orgId}/node-registration-token` | ✓ | Get the node registration token |
| POST | `/orgs/{orgId}/node-registration-token` | ✓ | Generate (or rotate) the node registration token |
| GET | `/orgs/{orgId}/nodes` | ✓ | List nodes in an organization |
| POST | `/orgs/{orgId}/nodes` | ✓ | Register a new node |
| GET | `/orgs/{orgId}/nodes/{nodeId}` | ✓ | Get a node |
| PATCH | `/orgs/{orgId}/nodes/{nodeId}` | ✓ | Update a node |
| DELETE | `/orgs/{orgId}/nodes/{nodeId}` | ✓ | Remove a node from Headscale, the cluster and Meshploy, in that order. 200 `{"removed": true}` when it is gone; 202 `{"removed": false, "error": ...}` while Headscale has not confirmed the peer is removed, which is retried every minute. Calling it again retries at once |
| POST | `/orgs/{orgId}/nodes/{nodeId}/reviewed` | ✓ | Org admins. Record that a machine that joined by itself (`needs_review`) was looked at: it is no longer marked New, nor on the overview |
| POST | `/orgs/{orgId}/nodes/{nodeId}/cancel-removal` | ✓ | Stop a node removal that is waiting for Headscale; 409 if none is |
| DELETE | `/orgs/{orgId}/nodes/{nodeId}/cluster-agent` | ✓ admin | Revoke the node's cluster agent: the cluster is no longer reached through it, open requests to it are cut, and a new agent may register. 204; 404 if the node carries none |
| GET | `/orgs/{orgId}/nodes/{nodeId}/metrics` | ✓ | Get live resource metrics for a node (requires node_exporter) |
| GET | `/orgs/{orgId}/nodes/{nodeId}/metrics/history` | ✓ | `?range=1h\|6h\|24h\|7d\|30d` (default 24h): the node's stored CPU %, memory, disk and network rates, oldest first. A day or less is one point a minute; longer is one per five minutes, averaged, with `cpu_pct_max` and `mem_used_max` |
| GET | `/orgs/{orgId}/nodes/{nodeId}/containers` | ✓ | List containers running on a node that Meshploy does not manage |
| GET | `/orgs/{orgId}/discovery` | ✓ | List endpoints and containers on this org's nodes that Meshploy does not route |
| POST | `/orgs/{orgId}/discovery/ignores` | ✓ | Record that a discovered endpoint is known and correct as it is. Not called by the console: Discovery is a view of a machine, not a list to clear. Kept for a future "new endpoint appeared" notification, which needs a baseline |
| DELETE | `/orgs/{orgId}/discovery/ignores/{ignoreId}` | ✓ | Remove that record |

### Services

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects/{projectId}/services` | ✓ | List services in a project |
| POST | `/orgs/{orgId}/projects/{projectId}/services` | ✓ | Create a service |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}` | ✓ | Get a service |
| PATCH | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}` | ✓ | Update a service, its ready check (`ready_path`, `ready_port`, `ready_start_secs`, `live_path`) and its request limit (`max_concurrent`, `max_waiting`, `max_wait_secs`) included |
| DELETE | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}` | ✓ | Delete a service. In production, a database [asks to confirm](#actions-that-ask-to-confirm) |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/build-config` | ✓ | Get build config for a service |
| PATCH | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/build-config` | ✓ | Create or update build config for a service |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/build-config/deploy-token` | ✓ | Regenerate the per-service webhook deploy token |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/build-config/env-vars` | ✓ | Get build-time environment variables for a service |
| PUT | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/build-config/env-vars` | ✓ | Set build-time environment variables for a service |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/database-config` | ✓ | Get database config for a database service |
| PATCH | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/database-config` | ✓ | Change a database's network access |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/db/query` | ✓ | Execute a database query. `read_only` takes **view**; without it, **update**, and in production it [asks to confirm](#actions-that-ask-to-confirm) |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/db/schema` | ✓ | Introspect database schema |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/env-vars` | ✓ | Get decrypted env vars for a service |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/pods` | ✓ | List running pods for a service; `runtime_class` is `gvisor` for a sandboxed pod |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/pods/metrics` | ✓ | Live CPU and memory usage per pod (requires metrics-server) |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/metrics/history` | ✓ | `?range=` as for a node: the service's stored CPU (millicores), memory, running pods and restarts, summed over its pods |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/database-password/uses` | ✓ | What a new password for the database would reach: `updated` (services that are redeployed, jobs) and `by_hand` (where the password is written and cannot be changed for you, with why). Takes **update** |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/database-password` | ✓ | Change a database's password (`password`, or generated when left out) inside it and wherever the project writes the old one, restart it and redeploy what connects to it. Answers the deployment that follows it and what it reached, never the password. 409 while it is being deployed, or stopped when its engine keeps the password with the data. Takes **update**. In production, [asks to confirm](#actions-that-ask-to-confirm) |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/reset` | ✓ | Wipe and re-provision a database (destructive). Takes **delete**. In production, [asks to confirm](#actions-that-ask-to-confirm) |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/start` | ✓ | Start a service |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/stop` | ✓ | Stop a service |

### Deployments & logs

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/deployments` | ✓ | List deployments for a service |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/deployments` | ✓ | Trigger a new deployment |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/deployments/{deploymentId}` | ✓ | Get a deployment |
| DELETE | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/deployments/{deploymentId}` | ✓ | Cancel an active deployment |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/deployments/{deploymentId}/logs/stream` | ✓ | Stream a deployment's build log (SSE) |
| DELETE | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/deployments/{deploymentId}/record` | ✓ | Delete a deployment record |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/deployments/{deploymentId}/rollback` | ✓ | Roll back to a previous successful deployment; 409 when its image was removed from the registry |
| GET | `/orgs/{orgId}/projects/{projectId}/image-retention` | ✓ | A level's services made on their own that keep every image they build |
| POST | `/orgs/{orgId}/projects/{projectId}/image-retention` | ✓ | Make them keep their last 3 images, removing the rest now |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/redeploy` | ✓ | Run the current image again, without building; keeps where the image came from |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/source` | ✓ | Upload a folder, a tar.gz as the body, as the service's source (`?name=` its folder name, `?deploy=true` to deploy it). Needs the deploy permission; up to 100 MB; stored in the service's registry, only the latest kept |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/dependents` | ✓ | Services and jobs, at any level, whose variables come from this service today |
| GET | `/orgs/{orgId}/projects/{projectId}/health` | ✓ | Services in a project that are not staying up, and why: out of memory (with the limit), crashing (with the exit code), image pull, cannot start; and each service's suggestions from its last build (`hints`), with their fixes, among them a `security` one when its image has a hole the template catalog names |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/hints/{kind}/dismiss` | ✓ | Set aside one kind of suggestion (`start_command`, `memory`, `port`) for a service, for everyone |
| GET | `/orgs/{orgId}/activity` | ✓ | Recent deployments and job runs across the projects the caller can see, with each deployment's level and where its image came from |
| GET | `/orgs/{orgId}/overview` | ✓ | The workspace overview: what needs attention (failures, offline nodes, missing backups, waiting promotions, hotfixes; domains to admins), each count broken down across every level, and delivery over 14 days (runs per day; deploys a week, change failure rate, time to recover and staging-to-production time, all for production; a deploy sparkline per project) |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/logs` | ✓ | Snapshot of a service's container logs |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/logs/stream` | ✓ | Stream a service's container logs (SSE) |

### Stacks

| Method | Path | Auth | Description |
|---|---|---|---|
| POST | `/orgs/{orgId}/projects/{projectId}/apply` | ✓ | Upsert a stack from an inline compose manifest and reconcile it |
| GET | `/orgs/{orgId}/projects/{projectId}/stacks` | ✓ | List stacks for a project |
| POST | `/orgs/{orgId}/projects/{projectId}/stacks` | ✓ | Create a new stack |
| POST | `/orgs/{orgId}/projects/{projectId}/stacks/meshploy-config` | ✓ | Write out every x-meshploy setting an apply would default |
| GET | `/orgs/{orgId}/projects/{projectId}/stacks/{stackId}` | ✓ | Get a stack |
| PUT | `/orgs/{orgId}/projects/{projectId}/stacks/{stackId}` | ✓ | Update a stack's spec and variables, and the images its built services keep (`rollback_enabled`, `image_retention`), set on them at once |
| DELETE | `/orgs/{orgId}/projects/{projectId}/stacks/{stackId}` | ✓ | Delete a stack |
| POST | `/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/apply` | ✓ | Apply the stack spec - reconcile services. `deploy: false` writes the records and rolls nothing out; `files` carries what the spec names by path when the server cannot read it (a migration sending a git stack's repository files from the old checkout) |
| GET | `/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/runs` | ✓ | The stack's Syncs and Applies, newest first, each with its rollout's state |
| GET | `/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/runs/{runId}` | ✓ | One Sync or Apply: its services by `depends_on` layer, each with its deployment, and what the apply said |
| POST | `/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/destroy` | ✓ | Destroy the services this stack created, keeping the stack. Takes **delete**. In production, one holding a database, or with `delete_volumes`, [asks to confirm](#actions-that-ask-to-confirm) |
| GET | `/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/services` | ✓ | List services belonging to a stack |
| POST | `/orgs/{orgId}/projects/{projectId}/stacks/{stackId}/sync` | ✓ | Fetch spec from git source and re-apply |

### Templates

| Method | Path | Auth | Description |
|---|---|---|---|
| POST | `/orgs/{orgId}/projects/{projectId}/templates/{templateId}/deploy` | ✓ | Deploy a template into a project as a stack |
| GET | `/templates` | ✓ | List one-click templates |
| POST | `/templates/refresh` | ✓ | Re-read the template catalog from its source |
| GET | `/templates/{templateId}` | ✓ | Get a template (manifest + compose) |
| GET | `/templates/{templateId}/icon` | public | Template icon image |

### Jobs

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects/{projectId}/jobs` | ✓ | List jobs in a project |
| POST | `/orgs/{orgId}/projects/{projectId}/jobs` | ✓ | Create a job or cron job |
| GET | `/orgs/{orgId}/projects/{projectId}/jobs/{jobId}` | ✓ | Get a job |
| PATCH | `/orgs/{orgId}/projects/{projectId}/jobs/{jobId}` | ✓ | Update a job |
| DELETE | `/orgs/{orgId}/projects/{projectId}/jobs/{jobId}` | ✓ | Delete a job |
| GET | `/orgs/{orgId}/projects/{projectId}/jobs/{jobId}/runs` | ✓ | List run history for a job |
| DELETE | `/orgs/{orgId}/projects/{projectId}/jobs/{jobId}/runs/{runId}` | ✓ | Delete a job run record |
| POST | `/orgs/{orgId}/projects/{projectId}/jobs/{jobId}/trigger` | ✓ | Manually trigger a job run |

### Volumes

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/mounts` | ✓ | List a service's volume mounts |
| GET | `/orgs/{orgId}/projects/{projectId}/volumes` | ✓ | List volumes |
| POST | `/orgs/{orgId}/projects/{projectId}/volumes` | ✓ | Create a volume |
| GET | `/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}` | ✓ | Get a volume |
| DELETE | `/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}` | ✓ | Delete a volume (must be unattached). In production, [asks to confirm](#actions-that-ask-to-confirm) |
| GET | `/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/backup` | ✓ | Get a volume's backup config |
| PUT | `/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/backup` | ✓ | Set a volume's backup config. In production, a smaller `retention_days`, or pausing one that has run, [asks to confirm](#actions-that-ask-to-confirm) |
| DELETE | `/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/backup` | ✓ | Remove a volume's backup config. In production, [asks to confirm](#actions-that-ask-to-confirm) |
| POST | `/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/mounts` | ✓ | Attach a volume to a service |
| DELETE | `/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/mounts/{mountId}` | ✓ | Detach a volume mount |
| PUT | `/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/node` | ✓ | Pin a volume to a node, or clear the pin to auto-schedule |
| GET | `/orgs/{orgId}/projects/{projectId}/volumes/{volumeId}/placement` | ✓ | Where the volume's claim is actually bound or pinned |

### Variable groups

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/variable-groups` | ✓ | List variable groups attached to service |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/variable-groups` | ✓ | Attach variable group to service: a shared group of the project or its levels, or one a service publishes, which takes view on that service wherever it is (403 otherwise) |
| DELETE | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/variable-groups/{groupId}` | ✓ | Detach variable group from service. 204 whether or not it was attached, whoever's group it names |
| GET | `/orgs/{orgId}/projects/{projectId}/jobs/{jobId}/variable-groups` | ✓ | List variable groups attached to a job |
| POST | `/orgs/{orgId}/projects/{projectId}/jobs/{jobId}/variable-groups` | ✓ | Attach a variable group to a job, on the same terms as a service |
| DELETE | `/orgs/{orgId}/projects/{projectId}/jobs/{jobId}/variable-groups/{groupId}` | ✓ | Detach a variable group from a job. 204 whether or not it was attached, whoever's group it names |
| GET | `/orgs/{orgId}/projects/{projectId}/variable-groups` | ✓ | List variable groups |
| POST | `/orgs/{orgId}/projects/{projectId}/variable-groups` | ✓ | Create variable group |
| GET | `/orgs/{orgId}/projects/{projectId}/variable-groups/{groupId}` | ✓ | Get variable group |
| PATCH | `/orgs/{orgId}/projects/{projectId}/variable-groups/{groupId}` | ✓ | Update variable group |
| DELETE | `/orgs/{orgId}/projects/{projectId}/variable-groups/{groupId}` | ✓ | Delete variable group |
| PUT | `/orgs/{orgId}/projects/{projectId}/variable-groups/{groupId}/items` | ✓ | Upsert variable group item |
| GET | `/orgs/{orgId}/projects/{projectId}/variable-groups/{groupId}/items/{itemId}/value` | ✓ | Reveal one item's value. A list never carries a secret's value, so reading one is its own request, gated on project update rather than view |
| DELETE | `/orgs/{orgId}/projects/{projectId}/variable-groups/{groupId}/items/{itemId}` | ✓ | Delete variable group item |

### Config files

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects/{projectId}/config-files` | ✓ | List the project's config files |
| POST | `/orgs/{orgId}/projects/{projectId}/config-files` | ✓ | Create a config file |
| GET | `/orgs/{orgId}/projects/{projectId}/config-files/{fileId}` | ✓ | Get a config file and the services mounting it |
| PATCH | `/orgs/{orgId}/projects/{projectId}/config-files/{fileId}` | ✓ | Replace a config file's content, re-applying every service using it |
| DELETE | `/orgs/{orgId}/projects/{projectId}/config-files/{fileId}` | ✓ | Delete a config file that no service mounts |
| POST | `/orgs/{orgId}/projects/{projectId}/config-files/{fileId}/attach/{serviceId}` | ✓ | Mount a config file into a service |
| DELETE | `/orgs/{orgId}/projects/{projectId}/config-files/{fileId}/attach/{serviceId}` | ✓ | Unmount a config file from a service |

### Models

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects/{projectId}/models` | ✓ | List the models the project may use, with where each is downloaded and which services use it |
| POST | `/orgs/{orgId}/projects/{projectId}/models/lookup` | ✓ | List the files of a Hugging Face repository at a commit, with sizes, checksums and license |
| POST | `/orgs/{orgId}/projects/{projectId}/models` | ✓ | Add a model from Hugging Face or from https addresses |
| GET | `/orgs/{orgId}/projects/{projectId}/models/{modelId}` | ✓ | Get a model |
| PATCH | `/orgs/{orgId}/projects/{projectId}/models/{modelId}` | ✓ | Replace a model's files, which services take at their next deploy |
| DELETE | `/orgs/{orgId}/projects/{projectId}/models/{modelId}` | ✓ | Delete a model no service uses, with its files on every machine |
| POST | `/orgs/{orgId}/projects/{projectId}/models/{modelId}/download` | ✓ | Download it to a machine ahead of a deploy (`node_id` optional) |
| POST | `/orgs/{orgId}/projects/{projectId}/models/{modelId}/run` | ✓ | Run a chat model as an API: an app that answers like OpenAI's, inside the cluster (`name`, `file` optional) |
| GET | `/orgs/{orgId}/projects/{projectId}/models/{modelId}/run` | ✓ | What running it takes, and whether a machine has the memory (`file` optional) |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/ask-model` | ✓ | Send one message to a model a service runs as an API |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/model-key/callers` | ✓ | List what has the key of a model a service runs |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/model-key` | ✓ | Give it a new key, and restart what calls it (confirms in production) |
| POST | `/orgs/{orgId}/projects/{projectId}/models/{modelId}/check` | ✓ | Check every downloaded copy against its checksums |
| GET | `/orgs/{orgId}/projects/{projectId}/model-tokens` | ✓ | List the Hugging Face tokens the project's models may use, without the tokens |
| POST | `/orgs/{orgId}/projects/{projectId}/model-tokens` | ✓ | Save a token for the project, or for every project (`every_project`, admins) |
| PUT | `/orgs/{orgId}/projects/{projectId}/model-tokens/{tokenId}` | ✓ | Replace a saved token |
| DELETE | `/orgs/{orgId}/projects/{projectId}/model-tokens/{tokenId}` | ✓ | Delete a saved token no model uses |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/deploy-check` | ✓ | What to know before deploying: whether a machine has the memory it asks for |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/models` | ✓ | List a service's models, and what its running deployment has |
| PUT | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/models/{modelId}` | ✓ | Attach a model, or change its folder (`mount_path` optional) |
| DELETE | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/models/{modelId}` | ✓ | Detach a model |

### Routes

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects/{projectId}/routes` | ✓ | List routes in a project |
| POST | `/orgs/{orgId}/projects/{projectId}/routes` | ✓ | Create a route. Its domain is the organisation's; a target leading to another project's service takes update on that service (403 otherwise) |
| GET | `/orgs/{orgId}/projects/{projectId}/routes/{routeId}` | ✓ | Get a route |
| DELETE | `/orgs/{orgId}/projects/{projectId}/routes/{routeId}` | ✓ | Delete a route |
| POST | `/orgs/{orgId}/projects/{projectId}/routes/{routeId}/targets` | ✓ | Add a path target to a route, on the same terms as creating one |
| PATCH | `/orgs/{orgId}/projects/{projectId}/routes/{routeId}/targets/{targetId}` | ✓ | Update a route target, on the same terms as creating one |
| DELETE | `/orgs/{orgId}/projects/{projectId}/routes/{routeId}/targets/{targetId}` | ✓ | Delete a route target |
| POST | `/orgs/{orgId}/projects/{projectId}/routes/{routeId}/move` | ✓ | Move a route to another base domain, keeping its subdomain, zone and targets; `keep_redirect` leaves the old hostname answering with a 301 |
| POST | `/orgs/{orgId}/projects/{projectId}/routes/{routeId}/verify-hostname` | ✓ | Verify DNS ownership of a custom-domain route via TXT record |
| POST | `/orgs/{orgId}/projects/{projectId}/routes/{routeId}/publish` | ✓ | Serve a paused route again. A target leading to a service of another project takes update on that service |
| POST | `/orgs/{orgId}/projects/{projectId}/routes/{routeId}/pause` | ✓ | Keep a route, answer 404 and issue no certificate. Create one paused with `published: false` |
| GET | `/orgs/{orgId}/routes` | ✓ | List all routes in an organization |
| GET | `/orgs/{orgId}/mesh/mine` | ✓ | What the caller may connect to from their own machines: databases (engine, version, database name and user, never the password) and other services on a port of their own, each with its mesh endpoints (a TCP route on the gateway first, then NodePorts) and why. Every database for an owner or admin; for a member, what they were granted and switched on for their machines. `enforced` says whether the mesh obeys it yet |
| GET | `/orgs/{orgId}/port-shares` | ✓ | The caller's shares (`meshploy share`); `?all=true` every share in the organisation, for owners and admins; `?with_me=true` the shares other people made with the caller |
| POST | `/orgs/{orgId}/port-shares` | ✓ | Share a port of one of the caller's own machines: `node` (ID or name), `port`, `with` (member emails), `public`, `name`, `for` (`30m`, `8h`, `7d`; a day when empty, 30 days at most) or `until_stopped`. A route in the caller's personal project at a derived address, or, from a computer joined to a project, in that project on its reserved domain (a public one counted by the project's limit); 403 for another person's machine, or `public` from a member where neither the project's nor (outside a pool) the organization's `members_share_publicly` is on |
| PUT | `/orgs/{orgId}/projects/{projectId}/share-publicly` | ✓ | Owner or admin: `on` lets the members who join their own computers to the project share them on the internet. A project only, not a level |
| GET | `/orgs/{orgId}/port-shares/{shareId}` | ✓ | One share: the owner's, or any for an owner or admin |
| POST | `/orgs/{orgId}/port-shares/{shareId}/extend` | ✓ | A new end, from now (`for`), or none (`until_stopped`) |
| DELETE | `/orgs/{orgId}/port-shares/{shareId}` | ✓ | Stop a share: its route and the grants it gave go. Expired shares are stopped every minute |
| GET | `/orgs/{orgId}/tcp-routes` | ✓ | List every published TCP port in an organization, with the gateway's own |
| GET | `/orgs/{orgId}/projects/{projectId}/tcp-routes` | ✓ | List TCP routes in a project |
| POST | `/orgs/{orgId}/projects/{projectId}/tcp-routes` | ✓ | Publish a TCP port on the gateway. Another project's service takes update on it; another organisation's service or node is a 404 |
| GET | `/orgs/{orgId}/projects/{projectId}/tcp-routes/{routeId}` | ✓ | Get a TCP route |
| POST | `/orgs/{orgId}/projects/{projectId}/tcp-routes/{routeId}/publish` | ✓ | Open a paused TCP route's port again. Leading to a service of another project takes update on that service |
| POST | `/orgs/{orgId}/projects/{projectId}/tcp-routes/{routeId}/pause` | ✓ | Close a TCP route's port and keep the route |
| PATCH | `/orgs/{orgId}/projects/{projectId}/tcp-routes/{routeId}` | ✓ | Change a TCP route's port or who may connect |
| DELETE | `/orgs/{orgId}/projects/{projectId}/tcp-routes/{routeId}` | ✓ | Stop publishing a TCP port |
| GET | `/orgs/{orgId}/edge-fallback` | ✓ | Where the proxy sends hostnames it has no route for during a migration whose edge was taken first; null when nothing. An admin of the server's own organisation only |
| PUT | `/orgs/{orgId}/edge-fallback` | ✓ | An admin, a person or an agent, of the server's own organisation only: send the listed hostnames to the old platform's edge on its side port while no route serves them |
| DELETE | `/orgs/{orgId}/edge-fallback` | ✓ | An admin, a person or an agent, of the server's own organisation only: stop sending anything to the old platform's edge |

### Domains & TLS

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/internal/domain-check` | public (Caddy) | Caddy ask endpoint for On-Demand TLS |
| GET | `/internal/ondemand-tls-check` | public (Caddy) | Caddy ask endpoint for On-Demand TLS (self-managed DNS mode) |
| GET | `/orgs/{orgId}/domains` | ✓ | List domains for an organization (primary first) |
| POST | `/orgs/{orgId}/domains` | ✓ | Add a base domain; with `dns_provider_id`, an on-demand one whose records the provider writes, verified at once; with `project_id`, reserved for that project |
| PUT | `/orgs/{orgId}/domains/{domainId}/project` | ✓ | Reserve a domain for one project and its levels, or give it back to every project (`project_id` empty) |
| GET | `/orgs/{orgId}/domains/{domainId}` | ✓ | Get a domain |
| POST | `/orgs/{orgId}/domains/{domainId}/verify` | ✓ | Check the ownership TXT record for a domain |
| GET | `/orgs/{orgId}/domains/{domainId}/routes` | ✓ | Hostnames served under a base domain, across every project |
| POST | `/orgs/{orgId}/domains/{domainId}/retire` | ✓ | Start retiring a base domain: no new routes, everything already on it keeps serving |
| DELETE | `/orgs/{orgId}/domains/{domainId}/retire` | ✓ | Stop retiring a base domain |
| POST | `/orgs/{orgId}/domains/{domainId}/make-primary` | ✓ | Move the primary here. The old primary keeps serving its console, api and headscale names until it is removed |
| GET | `/orgs/{orgId}/domains/{domainId}/nodes` | ✓ | Nodes whose control connection goes through this domain's headscale name - what stops a former primary being removed |
| POST | `/orgs/{orgId}/nodes/{nodeId}/control-moved` | ✓ | Record that a node now reaches Headscale through the primary. Records what the operator did on the machine; it does not move it |
| GET | `/orgs/{orgId}/domains/{domainId}/integrations` | ✓ | Git provider registrations - a GitHub App's URLs, an OAuth redirect, repository push hooks - still pointing at this domain |
| POST | `/orgs/{orgId}/git-integrations/{id}/move-hooks` | ✓ | Move an integration's repository push hooks to the primary's API address through the provider's API, per repository |
| POST | `/orgs/{orgId}/git-integrations/{id}/registration-updated` | ✓ | Record that a registration was changed at the provider by hand. For an OAuth redirect, Meshploy starts sending the new URI |
| GET | `/orgs/{orgId}/domains/{domainId}/deploy-hooks` | ✓ | Services whose CI deploy webhook was last called through this domain, as observed from where calls arrive |
| DELETE | `/orgs/{orgId}/services/{serviceId}/deploy-hook-call` | ✓ | Forget a deploy webhook's last caller, for a CI job that no longer exists. A later call records it again |
| GET | `/orgs/{orgId}/custom-domains` | ✓ | Hostnames that belong to a route rather than a base domain |
| PATCH | `/orgs/{orgId}/domains/{domainId}/dns-mode` | ✓ | Change how a domain's DNS is arranged |
| PUT | `/orgs/{orgId}/domains/{domainId}/dns-provider` | ✓ | Choose who keeps an on-demand domain's records: a connected DNS provider (written and read back, verifying the domain) or by hand (Meshploy's records removed) |
| DELETE | `/orgs/{orgId}/domains/{domainId}` | ✓ | Remove a base domain. A verified one must be retiring and hold no routes; no node may still reach the mesh through it, no git provider may still call it, and no CI job may still deploy through it. An unverified one can go at once |

Verifying a domain, changing its DNS mode or removing one records the new domain set in the host agent's inbox and asks it to regenerate Caddy and CoreDNS. The API writes no configuration itself and reloads nothing: it has no root on the host and no Docker socket.

### Backups

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups` | ✓ | List backup configs for a service |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups` | ✓ | Add a backup config for a service. In production, one that keeps for less long than another of the same database [asks to confirm](#actions-that-ask-to-confirm) |
| PATCH | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}` | ✓ | Update a backup config. `restore_checks` (`daily`, `weekly` or `off`) is how often its newest backup is restore-checked. A smaller `retention_days` deletes the older backups: in production, it [asks to confirm](#actions-that-ask-to-confirm), and so do pausing one that has run and another `path_prefix` when another of the service's configs keeps for longer |
| DELETE | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}` | ✓ | Delete a backup config; its backups stay. In production, [asks to confirm](#actions-that-ask-to-confirm) |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}/objects` | ✓ | List restore points for a backup config |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}/restore` | ✓ | Restore a database from a backup object. Takes **delete**. In production, [asks to confirm](#actions-that-ask-to-confirm) |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}/check` | ✓ | Restore the newest backup into a scratch copy and count it, without touching the database (409 while one runs) |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/restore-checks` | ✓ | A database's restore checks, newest first |
| POST | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/backups/{id}/trigger` | ✓ | Manually trigger a backup |
| GET | `/orgs/{orgId}/system-backup` | ✓ | Get system backup config for an org |
| PUT | `/orgs/{orgId}/system-backup` | ✓ | Create or update system backup config. A smaller `retention_days`, or pausing one that has run, [asks to confirm](#actions-that-ask-to-confirm) |
| DELETE | `/orgs/{orgId}/system-backup` | ✓ | Delete system backup config; its backups stay. It [asks to confirm](#actions-that-ask-to-confirm) |
| GET | `/orgs/{orgId}/system-backup/objects` | ✓ | List restore points for the system backup |
| POST | `/orgs/{orgId}/system-backup/restore` | ✓ | Restore system database from a backup object (the server's owner). [Asks to confirm](#actions-that-ask-to-confirm) |
| POST | `/orgs/{orgId}/system-backup/trigger` | ✓ | Manually trigger the system backup |

### Runners

CI jobs on the workspace's machines. A runners GitHub App (Self-hosted runners only, no code access) registers each pool with GitHub as a runner scale set; the pool's listener long-polls GitHub (outbound only), keeps each job in the pool's history, and starts as many runners as GitHub has jobs assigned to the pool, up to its maximum. Each runner is a Job in `meshploy-runners`, registered by a single-use config, gone after its one job. A runner that fails holds back new ones for two minutes, with the reason on the pool (`last_error`); one GitHub gives no job within 15 minutes is removed, from GitHub too. The runner image is pulled ahead, hourly, on every machine a pool may use.

| Method | Path | Auth | Description |
|---|---|---|---|
| POST | `/orgs/{orgId}/runners/github-app` | ✓ admin | Start the runners GitHub App (manifest flow); GitHub's redirects return to `/runners` |
| GET | `/orgs/{orgId}/runners/github-apps` | ✓ | The runners Apps, installed or not |
| GET | `/orgs/{orgId}/runner-pools` | ✓ | Pools, with GitHub's assigned and running counts, the runners in the cluster now and where (`placement`), and how many each machine has room for at once (`fits`, `capacity`) |
| POST | `/orgs/{orgId}/runner-pools` | ✓ admin | Make a pool: `name` (its `runs-on` label), `git_integration_id`, optional `repo`, `max_concurrent`, `nodes` (any in the cluster; none is every machine that builds), `size` (`small` 1 CPU 2 GB, `standard` 2 CPU 4 GB, `large` 4 CPU 8 GB), `sandboxed` |
| PATCH | `/orgs/{orgId}/runner-pools/{poolId}` | ✓ admin | Change `max_concurrent`, `nodes`, `size`, `sandboxed`, or pause it with `enabled` |
| GET | `/orgs/{orgId}/runner-pools/{poolId}` | ✓ | One pool, with its state now |
| DELETE | `/orgs/{orgId}/runner-pools/{poolId}` | ✓ admin | Remove a pool, its scale set on GitHub, its runners and its history |
| GET | `/orgs/{orgId}/runner-pools/{poolId}/jobs` | ✓ | `state=open`: jobs waiting or running. Otherwise finished jobs, newest first, `limit` a page (default 50, at most 200), `before` the previous page's `next`, `after` only those finished since a time, filtered by `repo`, `result`, `node`. Kept 30 days |
| GET | `/orgs/{orgId}/runner-pools/{poolId}/summary` | ✓ | The last 24 hours, counted on the server (jobs, failed, median wait and run, run minutes, jobs per machine), and the history's repositories, results and machines to filter by |
| POST | `/orgs/{orgId}/runner-pools/{poolId}/runners` | ✓ admin | Start one runner now, beside those the pool starts itself; it takes the pool's next job, then exits |

### Notifications & email

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/email-config` | ✓ | Get the org SMTP configuration |
| PUT | `/orgs/{orgId}/email-config` | ✓ | Create or update the org SMTP configuration |
| DELETE | `/orgs/{orgId}/email-config` | ✓ | Remove the org SMTP configuration |
| POST | `/orgs/{orgId}/email-config/test` | ✓ | Send a test email to one address; a failed send returns `success: false` and the error |
| GET | `/notification-events` | ✓ | List the events a notification channel can subscribe to |
| GET | `/orgs/{orgId}/notification-channels` | ✓ | List notification channels |
| POST | `/orgs/{orgId}/notification-channels` | ✓ | Create a notification channel |
| PUT | `/orgs/{orgId}/notification-channels/{id}` | ✓ | Update a notification channel |
| DELETE | `/orgs/{orgId}/notification-channels/{id}` | ✓ | Delete a notification channel |
| POST | `/orgs/{orgId}/notification-channels/{id}/test` | ✓ | Send a test notification and record the attempt |
| GET | `/orgs/{orgId}/notification-channels/{id}/deliveries` | ✓ | A channel's delivery attempts, newest first (`?status=failed`, `?limit=`, `?before=<timestamp>` to page back) |
| POST | `/orgs/{orgId}/notification-deliveries/{id}/retry` | ✓ | Send a recorded attempt again |

### Integrations

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/gitea/callback` | OAuth state | Gitea OAuth callback |
| GET | `/github/app-callback` | OAuth state | GitHub App installation callback |
| GET | `/github/callback` | OAuth state | GitHub OAuth callback |
| GET | `/gitlab/callback` | OAuth state | GitLab OAuth callback |
| GET | `/orgs/{orgId}/git-integrations` | ✓ | List git integrations |
| POST | `/orgs/{orgId}/git-integrations` | ✓ | Create a GitLab, Gitea or Bitbucket integration from a token |
| POST | `/orgs/{orgId}/git-integrations/github` | ✓ | Start a GitHub App integration (manifest flow) |
| POST | `/orgs/{orgId}/git-integrations/oauth` | ✓ | Start a GitLab, Gitea or Bitbucket OAuth App connection |
| DELETE | `/orgs/{orgId}/git-integrations/{id}` | ✓ | Delete a git integration |
| GET | `/orgs/{orgId}/git-integrations/{id}/branches` | ✓ | List branches for a repository |
| POST | `/orgs/{orgId}/detect-stack` | ✓ | Look at a repository's branch (shallow clone of its tree and small files) and suggest a builder, port, start command and memory limit for a new service |
| GET | `/orgs/{orgId}/git-integrations/{id}/install-url` | ✓ | Get GitHub App install URL for a specific integration |
| GET | `/orgs/{orgId}/git-integrations/{id}/oauth-reconnect` | ✓ | Re-generate OAuth authorization URL for a pending integration |
| GET | `/orgs/{orgId}/git-integrations/{id}/push-hook` | ✓ | Where the provider should deliver pushes, and the secret to sign them with (org admin) |
| GET | `/orgs/{orgId}/git-integrations/{id}/repos` | ✓ | List repositories for a git integration |
| GET | `/orgs/{orgId}/registry-integrations` | ✓ | List container registry integrations |
| POST | `/orgs/{orgId}/registry-integrations` | ✓ | Add a container registry integration |
| DELETE | `/orgs/{orgId}/registry-integrations/{id}` | ✓ | Remove a container registry integration |
| GET | `/orgs/{orgId}/storage-integrations` | ✓ | List object storage integrations |
| POST | `/orgs/{orgId}/storage-integrations` | ✓ | Add an object storage integration |
| DELETE | `/orgs/{orgId}/storage-integrations/{id}` | ✓ | Remove an object storage integration. [Asks to confirm](#actions-that-ask-to-confirm) |
| GET | `/orgs/{orgId}/dns-providers` | ✓ | List connected DNS providers |
| POST | `/orgs/{orgId}/dns-providers` | ✓ | Connect a DNS provider; the token must be able to write records in at least one zone |
| POST | `/orgs/{orgId}/dns-providers/{id}/check` | ✓ | Check its token again and keep the zones it may write in |
| DELETE | `/orgs/{orgId}/dns-providers/{id}` | ✓ | Disconnect a DNS provider; refused while a domain uses it |

### Terminals

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/orgs/{orgId}/nodes/{nodeId}/terminal` | ticket | WebSocket: shell on a node |
| GET | `/orgs/{orgId}/projects/{projectId}/services/{serviceId}/pods/{podName}/terminal` | ticket | WebSocket: shell in a pod |
| POST | `/terminal/ticket` | ✓ | Mint a single-use ticket for a terminal WebSocket, for what the body names alone: a service's `project_id`, or a `node_id`. In production, or on a node, it [asks to confirm](#actions-that-ask-to-confirm) |

### Webhooks

| Method | Path | Auth | Description |
|---|---|---|---|
| POST | `/webhooks/deploy/{serviceId}` | deploy token | Inbound deploy webhook. An unknown service and a wrong token are the same 401 |
| POST | `/webhooks/github/{integrationId}` | HMAC | Inbound GitHub push webhook. An unknown id is a 401 as a wrong signature |
| POST | `/webhooks/git/{provider}/{integrationId}` | HMAC / token | Inbound push webhook for GitLab, Gitea/Forgejo and Bitbucket. An unknown id, or another provider's, is a 401 as a wrong signature |

### System

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/system/login-info` | public | The console, API and mesh control (Headscale) addresses for a CLI or app finding this server, on the domain it was reached through when that domain serves the platform, else the primary's; and the version |
| GET | `/system/edge` | ✓ | The gateway's edge name (`edge.<primary domain>`), which a custom hostname points at with a CNAME, its public address, and whether the name resolves there now |
| GET | `/system/exposure` | ✓ | Report whether this gateway runs without a host firewall |
| POST | `/system/notices/{key}/dismiss` | ✓ | Dismiss a console advisory for the current user |
| GET | `/system/channels` | ✓ | Describe the stable and edge channels, where this server is, and whether it may switch |
| GET | `/system/upgrade` | ✓ | Report whether this server can be upgraded from the console, and the last upgrade |
| POST | `/system/upgrade` | ✓ | Queue an upgrade of this server to the latest build on its channel, a switch to the other channel (`{"channel": "edge"}`), or a switch to the Enterprise images the active licence grants (`{"edition": "enterprise"}`). Instance owner only |
| GET | `/system/k3s` | ✓ | The cluster's k3s: its release, the next validated one, the machines to restart, the last upgrade, and with `?request=` how a request went. The machines and the upgrade's steps are the server owner's only |
| POST | `/system/k3s/upgrade` | ✓ | `{"release": "v1.37.4+k3s1"}`, as `next` gives it: queue the upgrade to it, refused when the server would move to another by then. 202 with the request id; 409 while one runs. The server's owner only, having confirmed it is them. While it runs, changes under `/orgs/{orgId}` answer 503 |
| PUT | `/system/k3s/settings` | ✓ | `{"auto": true, "hour": 3}`: take validated patches at that hour, on the server's clock. The server's owner only, having confirmed it is them |
| GET | `/system/edge-upgrade` | ✓ | Through a cluster agent, the edge's upgrade: a request still waiting, the one named by `?request=`, and the updater's last run as the edge reports it. The server's owner only |
| POST | `/system/edge-upgrade` | ✓ | Asks the edge to upgrade itself and its cluster agent (`channel`: `stable` or `edge`, else its own), as Meshploy does release by release; its updater runs it. 202 with the request id. The server's owner only |
| GET | `/system/version` | ✓ | Get current and latest platform version |
| GET | `/system/fleet` | ✓ | This server's link to Meshploy Cloud (server owner) |
| POST | `/system/fleet` | ✓ | Link this server with an `mflt-` link token (server owner) |
| PATCH | `/system/fleet` | ✓ | Turn reporting, or agent apps through Meshploy accounts, on or off (server owner) |
| DELETE | `/system/fleet` | ✓ | Unlink this server from Meshploy Cloud (server owner) |
| GET | `/me/meshploy-account` | ✓ | Whether your Meshploy account may act as you here |
| POST | `/me/meshploy-account` | ✓ | Start linking your Meshploy account: returns where to approve it |
| DELETE | `/me/meshploy-account` | ✓ | Stop agent apps acting as you here |
| GET | `/me/meshploy-account/calls` | ✓ | What agent apps did here acting as you |
| GET | `/system/migrate/dokploy` | ✓ | Instance owner: the host agent's latest Dokploy detection and plan, and the state of each request |
| POST | `/system/migrate/dokploy/{kind}` | ✓ | Instance owner: run a stage of the migration. `detect` and `plan` are read-only on the host. `credential` mints the migration agent's token and leaves it in the inbox for the agent to take once. `prepare` is stage 1 - the Meshploy side, services stopped and routes paused, Dokploy untouched. `move` is stage 2 for one group (body: `group`) and is the first kind that stops anything. `cutover` is stage 3, handing over ports 80 and 443; with `edge_first` it runs before every group has moved, and the old edge keeps serving them from a side port. `rollback` undoes one group, or everything when no group is given; 409 when the agent is not reporting. `credential` and `prepare` ask to [confirm](#actions-that-ask-to-confirm) |
| GET | `/system/host-agent` | ✓ | Whether the gateway's host agent is reporting, its version and the firewall it found |
| POST | `/system/check-updates` | ✓ | Ask GitHub for the newest release or build now, past the caches; at most one real check every 30 seconds |

### Outside /api/v1

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/health` | public | Health check; `holds_for_k3s` says this API holds changes back during an upgrade of k3s |
| GET | `/install.sh` | public | Install script, with this gateway's address filled in |
| GET | `/join/macos.sh` | public | Join a Mac as a mesh-only node |
| GET | `/join/windows.ps1` | public | Join a Windows machine as a mesh-only node |
| GET/POST | `/mcp` | agent token | Remote MCP (Streamable HTTP), permission-scoped |
| GET | `/uninstall.sh` | ✓ | Uninstall script |

---

## Node enrichment

`GET /orgs/{orgId}/nodes` enriches each node with live Headscale peer data (online status, last seen, FQDN). When a node has a stored `headscale_id` the lookup is O(1). Nodes without an ID fall back to an IP scan and store the ID as a side-effect for future calls.

## Self-register / self-deregister

Worker nodes authenticate with a registration or provisioning token rather than a user JWT:

- **Self-register** — called by `install.sh`. Accepts either a `mreg-<hex>` registration token (reusable, org-wide) or a `mprov-<hex>` provisioning token (single-use, with expiry). Creates the node record and returns the node ID. A cluster node also gets its k3s join token there; when none can be had the node is registered anyway, with its secret, and `k3s_join_error` says why, since the single-use token it spent cannot register it again.
- **Provision** (`POST /nodes/provision`): the public call before the mesh, made with a provisioning token. It answers the mesh credentials, the API's own mesh address (`api_mesh_url`, on `API_PORT`), and `cluster_agent: true` for a token minted for the cluster's server, which `install.sh` installs as an edge.
- **Self-deregister** — called by `uninstall.sh`. Removes the node from Headscale, the k3s cluster, and the database.

---

## Environment variables

| Variable | Required | Description |
|---|---|---|
| `DATABASE_URL` | Yes | PostgreSQL DSN |
| `JWT_SECRET` | Yes | Secret for signing JWTs |
| `ENCRYPTION_KEY` | Yes | Exactly 32 characters: AES-256-GCM field encryption |
| `API_PORT` | No | Listen port (default: `4000`) |
| `API_BASE_URL` | No | Public base URL of the API (default: `http://localhost:4000`) |
| `FRONTEND_URL` | No | Console URL (default: `http://localhost:5173`) |
| `SETUP_TOKEN` | No | Gates the first registration; set by install.sh. Empty disables the check |
| `SIGN_IN_LINK_KEY` | No | Lets whoever holds it make one-time console sign-in links (`POST /system/sign-in-links`). Empty (the default) turns them off |
| `HEADSCALE_URL` | No | Headscale API URL |
| `HEADSCALE_API_KEY` | No | Headscale API key |
| `HEADSCALE_USER` | No | Headscale user pre-auth keys are created under (default: `meshploy`) |
| `KUBECONFIG` | No | Path to kubeconfig; empty = in-cluster |
| `K3S_SERVER_URL` | No | Override the k3s API URL (needed when the API runs in Docker) |
| `K3S_TLS_SERVER_NAME` | No | Name the cluster certificate is verified against when `K3S_SERVER_URL` rewrites the address |
| `K3S_SKIP_TLS_VERIFY` | No | Escape hatch: disables authentication of the cluster connection. Leave unset |
| `K3S_TOKEN` | No | Node token for workers joining the cluster |
| `BUILDER_IMAGE` | No | Override the builder container image |
| `FETCHER_IMAGE` | No | Override the image that downloads models |
| `DOMAIN` | No | Base domain; seeds the org domain record |
| `MESH_IP` | No | Gateway's WireGuard mesh IP; seeds the gateway node |
| `GATEWAY_HOSTNAME` | No | Gateway hostname, used for gateway node seeding |
| `PUBLIC_IP` | No | Gateway public IP, backfilled on the gateway node record |
| `HOST_GATEWAY_IP` | No | Docker bridge IP, used when the API runs in Docker to reach the gateway's node_exporter |
| `FIREWALL_STATE` | No | What install.sh saw on the host: `none`, `ufw` or `firewalld`. Drives the console's exposure notice |
| `NODEPORT_ADDRESSES` | No | The CIDR kube-proxy binds published ports to, e.g. `100.64.0.0/10` for the mesh. Empty means every interface, which the console warns about when a database is published |
| `FIREWALL_CHECKED_AT` | No | When install.sh checked the firewall (RFC3339) |
| `MESH_RELAY` | No | The mesh's relays. Empty (the default) is Tailscale's public ones, `own` the gateway's with Tailscale's as a fallback, `own-only` the gateway's alone. Any other value stops the API at start. Carried in the edge snapshot and shown on the Mesh page |
| `BUILTIN_REGISTRY_ENDPOINT` | No | Seed a built-in registry row per org (`<host>:<port>`) |
| `TEMPLATE_DIR` | No | Local template catalog directory; overrides the remote repo |
| `TEMPLATE_REPO` | No | GitHub `owner/repo` the catalog is fetched from (default: `meshploy/meshploy-templates`) |
| `TEMPLATE_REPO_REF` | No | Git ref for the catalog repo (default: `main`) |
| `TEMPLATE_REFRESH_INTERVAL` | No | How often the catalog cache refreshes (default: `1h`) |

---

## Running locally

```bash
cd apps/api
go run main.go
```

API at `http://localhost:4000`. The OpenAPI spec is at `/openapi.json` and needs a bearer token, like every non-public route.

Database migrations run automatically on startup via `db.Migrate()`.
