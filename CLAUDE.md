# Meshploy — Monorepo Rules & Architecture

Internal Developer Platform. Go Workspaces monorepo + Vite/React frontend deployed via Docker Compose.

---

## Repository layout

```
meshploy/
├── apps/
│   ├── api/          # Chi + Huma REST API (Go, OpenAPI 3.1)
│   ├── proxy/        # Edge reverse proxy — "Ask & Resolve" L7 routing
│   ├── cluster-agent/ # meshploy-cluster-agent: holds a cluster's credential for an API elsewhere, checks its requests
│   ├── cli/          # Static Go binary — node & cluster management CLI
│   ├── web/          # Vite + React 19 + TanStack Router frontend
│   ├── builder/      # Builder image (meshploy-build): git clone + Railpack / Dockerfile
│   ├── fetcher/      # Fetcher image: downloads a model's files onto a machine and checks them, no dependencies
│   └── docs/         # Astro Starlight docs site, generated from the repo's READMEs by sync-docs.mjs
├── packages/
│   ├── db/           # Shared GORM + PostgreSQL models (imported by api and proxy)
│   ├── client/       # Typed Go REST client for the API (imported by cli and mcpserver)
│   ├── mcpserver/    # MCP tool definitions (imported by cli for stdio, api for remote /mcp)
│   ├── proxy/        # The edge proxy's code: route cache, handler, TCP routes (apps/proxy is its one-call main)
│   ├── license/      # Enterprise licence verification: claims, keys, features
│   ├── fleet/        # Contract between an install and the account plane it links to: link token, enrolment, signed connection, reports
│   ├── hostagent/    # Contract between the gateway's host agent (CLI) and the API: reports, firewall parsing, port verdicts; dnsprovider/ writes DNS records through a provider's API (Cloudflare), for both
│   ├── help/         # Meshploy explaining itself: topics/*.md, read by the console's help drawer, the docs' Concepts and (later) MCP
│   └── server/       # API core — config, service, handler, middleware, k8s (imported by apps/api)
├── deploy/           # Headscale, CoreDNS, Docker Compose infra
├── go.work           # Go Workspaces: ties apps/* + packages/*
└── .env              # Local secrets (never committed)
```

---

## Architecture overview

- **apps/api** — Thin CE entrypoint: `main.go` calls `server.Main()`. The API itself lives in `packages/server` — business logic in `service/`, HTTP concerns in `handler/`, config in `config/`.
- **apps/proxy** — Minimal L7 reverse proxy, its code in `packages/proxy` (`apps/proxy/main.go` calls `proxy.Main()`, as the API calls `server.Main()`), so an edition can build its own proxy on it. Reads the `Host` header → in-memory route cache (backed by PostgreSQL, reloaded within a second of a change through `edge_versions`, and every 30s regardless, and saved to `PROXY_STATE_DIR` so a proxy that starts while Postgres is down serves the last copy, `packages/proxy/saved`; on an edge whose API is elsewhere, from the API's snapshot instead, `PROXY_API_URL`) → streams over WireGuard mesh to target node. Listens on port 8081. Once the mesh policy is enforced, an internal route answers only the machines whose owners may use what it leads to (`packages/proxy/meshgate`).
- **apps/cli** — Static Go binary (`/usr/local/bin/meshploy`). Wraps API calls and shells out to `install.sh` / `uninstall.sh` for node operations. Built with Cobra.
- **packages/db** — Shared GORM models backed by **PostgreSQL**. `AutoMigrate` + supplementary partial unique indexes run on API startup via `db.Migrate()`. Exports an Extensible Migration Registry (`RegisterMigration`) for the EE open-core pattern. Imported by both `apps/api` and `apps/proxy`.
- **packages/client** — Typed Go REST client for the Meshploy API. Imported by `apps/cli` (every command) and by `packages/mcpserver`. Lives in `packages/` so no app depends on another app.
- **packages/mcpserver** — The MCP tool definitions (~100 tools) built on `packages/client`. Imported by `apps/cli` for the local stdio server (`meshploy mcp`) and by `packages/server` for the gateway-served remote `/mcp` endpoint.
- **apps/web** — Vite + React 19 + TanStack Router frontend. Light and dark themes (forest and paper, bone accent by default), Tailwind CSS v4 (CSS-first via `@tailwindcss/vite`, no config file), shadcn/ui Nova preset, `@base-ui/react` primitives.
- **deploy/** — Headscale (WireGuard mesh), CoreDNS, Docker Compose. The gateway node is the only public-internet-facing machine; all workers are dark.

### Help is one text

`packages/help/topics/*.md` is the only place a feature is explained to users. The console bundles it (the `virtual:help-topics` Vite plugin; the web image gets the folder as a second build context, `--build-context help=packages/help`) for its help drawer (a page's "?" or the `?` key), the ⓘ beside a term, and empty states; `apps/docs/sync-docs.mjs` publishes it as the docs' **Concepts**; the MCP server can serve it. A topic is a header (`id`, `title`, `summary`, `pages`), sections `## Title {#id}`, and a `## Terms {#terms}` glossary of `- **Label** {#term -> section}: text` that the console's tooltips show. `packages/help`'s test fails a term pointing at a missing section, or an em-dash. `CONCEPTS.md` is the architecture's design decisions, not this.

### Edge configuration is generated

`caddy/Caddyfile`, `coredns/Corefile`, the zone files and `headscale/config/config.yaml` are **output**, rendered by `meshploy domain apply` from an edge snapshot at `$HOST_DIR/state/edge.json`. Headscale's is generated because its split DNS must name every base domain's internal zone and its `server_url` follows the primary. They are not shipped in the deploy tarball and editing them is pointless - the next apply overwrites them. An operator's own Caddy configuration goes in `caddy/conf.d/*.caddy`, which the generated file imports and nothing writes.

An edge whose API, console and Headscale run on another machine (an API reaching its cluster through a cluster agent) gets `platform_elsewhere` in its snapshot and serves the apps alone: no Headscale configuration (Headscale is rendered where it runs), none of the platform's names, and no public zone for a delegated domain, which is kept where the platform runs; only its challenge zones are delegated to the edge. Its Caddy asks the API over the mesh before issuing a certificate on demand (`platform_api`, the API's `MESH_IP`). Its public and mesh addresses are those of the node holding the cluster agent, not the API's.

Templates live in `apps/cli/internal/edgeconfig/templates/`, with golden fixtures in its `testdata/`. A change to a template is therefore a change to a checked-in file a reviewer can read, and it reaches servers through `server-upgrade`, which re-renders. `install.sh` seeds the first snapshot with `--from-env`.

Two snapshots, separated by who writes them: `inbox/edge.json` is what the API wants served (the one place the API can write, and leaving one there changes nothing by itself), and `state/edge.json` is what is actually installed. A `domain.apply` host-agent request is what puts the first into service and writes the second, so "the database changed" and "the gateway's edge changed" stay two visible events.

The primary is a pointer. Moving it (`make-primary`) starts the platform's names on the new domain and keeps them serving on the old one, marked `former_primary`, until that domain is removed - the console in use and every worker's control URL depend on them. MagicDNS's `mesh.<domain>` stays pinned to the install domain so a switch renames no node. The platform's public URLs (the Headscale URL handed to a joining machine, the API base in the install script) come from the primary via `DomainService.PlatformURL`, never from `HEADSCALE_URL`, which is the API's in-network address for Headscale. Each node records the control URL it joined through (`nodes.control_url`), and each git integration the API address it gave its provider (`git_integrations.registered_api_base`); a former primary cannot be removed while nodes still use it or a provider still calls it. A service's CI deploy webhook is pasted into someone's CI where Meshploy cannot see it, so the webhook handler records the `Host` each authenticated call arrived through (`build_configs.deploy_hook_host`); calls still arriving through a former primary hold it too, and clear themselves once the job is updated. The console gives that URL on the primary's API, not `window.location.origin`. Repository push hooks are identified by path (`/api/v1/webhooks/git/<provider>/<id>`), not full URL, so a hook made under an earlier primary is recognised rather than duplicated. Links in notifications and the browser's return after an OAuth callback follow the primary too; the callback return honours the request's `Host` only for a domain that serves the platform.

Each base domain carries its own DNS mode, so one gateway can serve a delegated domain and an on-demand one at once. A delegated domain gets its public zone plus two ACME challenge zones; an on-demand domain gets only its mesh zone, because nothing delegates here for it. **The `_acme-challenge.*` zones are seeded once and then never rewritten** - Caddy's DNS module writes challenge records straight into them.

An on-demand domain can name a connected DNS provider (`domains.dns_provider_id`, Cloudflare first). Meshploy writes its `*.<domain>` record (and `<domain>`, when that has none) through the provider, each commented `meshploy:<domain id>`, and reads them back to verify it: no TXT record. Removing the domain or switching it to manual removes only records carrying that comment (`service/domain_records.go`). A base domain can be reserved for one project (`domains.project_id`, `service/domain_project.go`): only that project and its levels may route on it, a whole hostname under it included, and the console offers it nowhere else - which is what keeps spaces sharing a pool's organization off each other's addresses. The edge serves an edition's console names (its doors, `apps.` in Enterprise) on a reserved domain too, for that project alone (`EdgeDomain.Project`); the platform's own names stay on the primary. Its wildcards are then obtained up front by DNS-01 through the provider's API, as a delegated domain's are. The snapshot carries the provider's kind and ID, never its token: the API leaves the tokens in `inbox/dns-credentials.json`, and the `domain.apply` that takes them writes each to `caddy/secrets/<provider id>` (root only), which the Caddyfile names through `{file.*}`. A changed token reloads Caddy on its own, and a token no domain names is removed once the new edge serves. The terminal install can connect Cloudflare before there is a console: `meshploy domain connect-dns` (hidden, the token on stdin) writes the records and leaves `inbox/dns-setup.json` with the token and the IDs it minted for the provider and the domain; `domain apply --from-env` renders from it, and `DomainService.SeedFromInstall` creates both rows under those IDs with the first account, then removes the file.

### Mesh routing

```
Internet → Caddy (TLS) → apps/proxy (:8081) → WireGuard mesh → K3s worker node
                              ↑
                        reads Host header
                        cache: hostname → (mesh_ip, port)
```

`apps/proxy` reads the `Host` header → route cache lookup → `httputil.ReverseProxy` to `http://<mesh_ip>:<port>`. Caddy's `handle /api/*` block routes API traffic to port 4000; `*.internal.<domain>` goes to port 8081.

### K3s cluster
Single K3s cluster spanning all mesh nodes. Control plane on gateway (`k3s_role=server`), workers join as agents. Builds run as ephemeral K8s Jobs with `meshploy.com/role=builder` node selector. The gateway is a build node by default (`mesh_role` defaults to `workload_builder` when unset); turning "Act as build node" off stores `workload`, which is kept. A deploy fails at once when no online node can build, and after a few minutes when the scheduler cannot place the pod.

### Environment levels
A project is its own **production** level. Each level below it (staging, dev, ...) is a **project row of its own** pointing at it through `parent_project_id`, with its own namespace (`<project slug>-<level>`), so everything that scopes by project works inside a level unchanged. `env_level` orders them: 0 is production. The projects list shows projects only; a grant on a project covers its levels, and one on `production` (`db.ResourceProduction`, the project's ID) what is in that level alone: a handler asks `checkInside` for what is in a level, `ResourceProject` for the project itself; a project cannot be deleted while it has levels.

A level holds only what has been put in it. Across levels a service is one **lineage** and several rows (`services.lineage_id`). **Promotion groups** move services up together along a path of their own: only the lowest level on the path builds (auto-deploy is off above it), and promotion deploys the image the level below last ran, as it is, for each service whose image there is newer than the level above's (the rest are skipped with a reason) (`DeploymentService.DeployImage`, shared with rollback). A service copied down with **Copy to** is a single-service group (`single`), which a named group absorbs when the service joins it. Removing a level's copy (`PromotionService.RemoveFromLevel`) deletes it and the level's routes to it, and takes it out of a group that builds in that level. Image cleanup keeps any image another service has deployed, so staging never deletes what production was promoted to. Each deployment records where its image came from (`deployments.source`, branch, commit and subject; `from_level` and `from_deployment_id` for one moved between levels), which the board cards and the service page show. A build reads its commit from the builder's `Commit:` log line, falling back to the clone line an older builder image prints, which has the hash only.

Whatever a level does not have it **borrows** from the nearest level above: a service's published variable group is resolved at every deploy to the nearest copy at or above the consumer's level (`VariableGroupService.nearestCopies`). Databases are never promoted; a level either borrows the one above (writes reach its data, which the console says) or gets its own copy, empty or cloned from the source's latest backup (`PromotionService.OwnDatabase`, `BackupService.RestoreInto`). A level never uses anything from **below** it: a shared group belonging to a lower level, or a published one whose service has no running copy at or above, is refused with `ErrBorrowFromBelow` - at deploy, and by Promote, which skips the service (`from_below`) and says in the dialog what the target needs first (`PromotionService.Preflight`). A service leaving a group, or a group deleted, hands the copies above its entry back the entry's auto-deploy (`releaseLineages`). Promote orders images by when they were **built** (`DeploymentService.ImageOrigin`, following `from_deployment_id` through redeploys, rollbacks and promotions), so a rollback or redeploy above makes nothing newer. A level above a group's entry that runs something built there (a hotfix: `arrival` build or image on the board) is replaced only by an explicit Overwrite (`?overwrite=true`); Deploy there asks first, offering a plain redeploy (`POST .../redeploy`) instead of a build. Deleting a project or a level takes its workloads and namespace out of the cluster before its rows (`PromotionService.DeleteProject`/`DeleteLevel`). A service's delete confirmation lists who reads its published variables at any level (`VariableGroupService.Dependents`), and a job whose variables cannot be read fails its run instead of running without them. A route in a level derives its hostname (`app` in staging is `app-staging`); a subdomain ending in a level's name is refused; renaming a level re-derives its hostnames but not its namespace.

A **pull request preview** (`service/preview.go`) is a project row like a level, with `projects.preview_of` naming the level it copies and `env_level` 1000. It is not in the chain: `Levels` leaves it out, and it cannot be promoted, renamed, copied into or built below (`ErrIsPreview`). `PreviewService.Sync` lists the open pull requests of the services' repositories (every three minutes, and after a push or pull request webhook) and is the only thing that makes and deletes previews; a list that could not be read closes nothing. A fork's pull request gets none. Each keeps one comment on its pull request, edited as what it says changes (`service/preview_comment.go`); our own edit does not count as activity. A preview borrows from the level it copies and up, but never a production database unless `preview_settings.use_production_database` says so: it gets an empty one, and `nearestCopies` and `checkTypedDatabases` refuse a deploy that would reach production's. What it copies of a service (`service/preview_copy.go`) includes its config files, and empty volumes for its volumes. `previews.copies` holds a hash of what each copy was made from: at a push, a copy whose original has changed since takes the change, and one whose watched paths the push did not touch is not built. `PreviewService.ProductionServices` names what else of production previews call, which the settings warn of. Deleting the project deletes the comments too (`PreviewService.forget`). GitHub Apps, GitLab and Gitea/Forgejo (`service/git_pulls.go`); not Bitbucket. Outside GitHub, comments are written as the token's owner. A Gitea pull request without a branch (pushed to `refs/for`, which anyone who can read may do) counts as a fork's.

### Models
A **model** (`service/model.go`) is a set of files an app reads, from Hugging Face at a pinned commit or from https addresses, attached to apps and mounted read-only (`/models/<name>` by default). The files are on a machine's own disk: a **copy** (`model_copies`, one per model content, namespace and node) is a volume the fetcher's Job fills and checks by SHA-256, so an app with models runs on one machine that has them (`ModelService.chooseNode`: its pin, its volumes' node, one with the files, the most free memory). A deploy waits for the copy with the running version left up, and an attachment or a change of files takes effect at the next deploy. A copy unused for a week is removed. **Run as an API** (`Services.ServeModel`) makes an ordinary app of llama.cpp's server for a GGUF model, set through its environment variables, with a key, no public port, and a variable group for the apps that call it. The image is pinned by digest and runs without root and with a read-only disk (`services.restricted`, for that image only). `model_apis` remembers the app and its group: asking it one message from inside its pod, a new key (its callers in the same level restart once it answers with it, `ModelService.tellCallers`), and the group going with the app (`service/model_api.go`). A file's web address is encrypted and shown whole only to whoever may change the model. A level uses its own models and those above it; promotion moves the image only.

### Request limit
A service can take a set number of requests at a time (`services.max_concurrent`, 0 for any), with a line of `max_waiting` that each wait `max_wait_secs`; past that the proxy answers 503 with `Retry-After` (`packages/proxy/limit.go`). It counts what comes through routes, for the service as a whole, and changes without a deploy.

### Security notices
A template's `security:` list (`templates.Advisory`) names holes in earlier versions of its app by image and the first safe version of each release line. `WorkloadService.Hints` sets them against the image each app last deployed, however it was installed; the notice ends when a safe version runs.

### k3s upgrades
Servers are offered only the k3s releases in `deploy/k3s/versions.json`, read from `main` each day. `.github/workflows/k3s-check.yml` tries each new one on a whole Meshploy (`scripts/k3s-check`) and opens the pull request that adds it; merging it is what offers it. The upgrade itself is `meshploy k3s upgrade` (`apps/cli/internal/k3s`), run on the gateway: the k3s program is swapped on the server, then on each machine through a short privileged pod, and everything goes back when a check fails. A machine goes back by itself when nobody confirms it within 11 minutes. The host agent (`apps/cli/cmd/k3s_host.go`) starts the ones the console asks for and the nightly patches, catches up machines that were off, and takes back a run that died (`meshploy k3s rollback` does it by hand). State is in the host folder (`state/k3s.json`, `state/k3s-run.json`), never in the database. While a run is live, `middleware.HoldChanges` refuses changes with a 503 (also after a failed one whose server is still on another minor, `stranded`, where only backups and CI runners go on), and deployments, backups, restore checks, CI runners, models and previews wait (`service.K3sHold`). `GET /health` says so (`holds_for_k3s`), and the CLI starts no upgrade beside an API that does not. The other way round, the API says in `inbox/backup.json` that a backup or a restore runs, which the cluster does not show, and no upgrade starts meanwhile.

### Node lifecycle
Workers self-register via `POST /api/v1/nodes/self-register` using an `mreg-<hex>` registration token or a single-use `mprov-<hex>` provisioning token. The node ID is saved to `/etc/meshploy/node.conf`, with the per-node secret (`mnode-`) a provisioning-token registration hands back; the spent `mprov-` token proves nothing later. Registration also hands a cluster node the k3s release the server runs (`k3s_version`, read from the cluster by `NodeService.ClusterVersion`), which `install.sh` installs as `INSTALL_K3S_VERSION`: left to itself `get.k3s.io` installs the day's stable, and a worker must never run a newer Kubernetes than its control plane. It hands the k3s join token too (`NodeService.ClusterJoin`): on a gateway the server's own, and through a cluster agent one the agent mints for that join with `k3s token create`, lasting an hour, with the edge as the server; the API never holds the server's own token there. The edge's public address and node-port binding reach its node row from its host agent's `state/facts.json` (`NodeService.SyncEdgeFacts`). On uninstall, `DELETE /api/v1/nodes/self-deregister` removes the node from Headscale, the k3s cluster, and the database. The cluster step goes through the driver (`Driver.RemoveNode`): through a cluster agent, the agent removes a worker and never the server.

A Mac or a Windows machine joins as a **mesh-only** node through `deploy/join/macos.sh` or `deploy/join/windows.ps1`, served anonymously at `/join/macos.sh` and `/join/windows.ps1` with the gateway's address filled in, like `install.sh`. `nodes.os` records `linux`, `darwin`, `windows` or `phone` (absent means Linux), and registration refuses any cluster role for a non-Linux machine before the token is spent. Metrics are read from `node_exporter` on Linux and macOS; Windows reports none yet.

A **phone** runs no script (`service/node_phone.go`). An admin allows a person one (`POST /orgs/{orgId}/phone-allowances`: a `node_provisioning_tokens` row with `phone` set, whose token nobody is shown). Tailscale's app, pointed at Headscale, opens `headscale.<domain>/register/<key>`, which the generated Caddyfile redirects to the console's public `/join-phone`; the person signs in there and confirms, and `POST /nodes/join-phone` registers the key with Headscale as their mesh-only node. The confirming click is required: a link carrying someone else's key would add their device as the victim's. A phone raises no offline alert.

---

## Go workspace

`go.work` uses `replace` so local modules resolve from the filesystem. When adding new local modules, add them to `go.work` — do **not** use pseudo-versions.

Adding a module to `go.work` also means adding a `COPY <module>/go.mod` line to every Dockerfile that runs `go work sync` (`apps/api`, `apps/proxy`), because that command reads the manifest of **every** workspace module — including ones the image never builds. `go build`/`go vet`/`go test` resolve from the filesystem and stay green, so the omission only shows up in a Docker build. `scripts/check-workspace-dockerfiles.sh` enforces this and runs in CI.

```
# apps/api/go.mod
replace github.com/meshploy/packages/db => ../../packages/db
```

---

## Dev commands

```bash
# Start PostgreSQL (only infra needed for local dev)
docker compose -f deploy/docker-compose.dev.yml up -d

# API
cd apps/api && go run main.go

# Proxy
cd apps/proxy && go run main.go

# CLI
cd apps/cli && go build -o meshploy .

# Web (Vite dev server + auto-generates TanStack Router route tree)
cd apps/web && npm run dev
```

Database migrations run automatically when the API starts. Headscale, K3s, CoreDNS, and Caddy are optional for local dev — the API and frontend work without them (mesh/node features are no-ops).

---

## Environment variables

Required in `.env` at the monorepo root:

**Required:**

| Variable | Description |
|---|---|
| `DATABASE_URL` | `postgres://user:pass@host:5432/db?sslmode=disable` |
| `JWT_SECRET` | Long random string for JWT signing |
| `ENCRYPTION_KEY` | Exactly 32 characters — used for AES-256-GCM at-rest encryption |

**Optional (infrastructure — set by `install.sh` on gateway):**

| Variable | Description |
|---|---|
| `API_PORT` | API listen port (default: `4000`) |
| `PROXY_PORT` | Proxy listen port (default: `8081`) |
| `PROXY_BIND` | Addresses the proxy listens on, comma-separated (default: `127.0.0.1`). It also listens on `MESH_IP`, so a container on the host - a migration's old edge - can reach it |
| `PROXY_STATE_DIR` | Where the proxy saves the last routes, mesh grants and TCP ports it loaded, which it serves when it starts while Postgres is down (compose: `/var/lib/meshploy/proxy` on the `proxy_state` volume). Unset, it saves nothing |
| `PROXY_API_URL` | Set, the proxy has no database: it takes the edge's snapshot from this API as the node holding the cluster agent (`PROXY_NODE_ID`, its secret in `PROXY_NODE_SECRET_FILE`), and serves its saved copy while the API is away (`packages/proxy/edge`) |
| `HEADSCALE_URL` | The API's own address for Headscale, inside the compose network (`http://headscale:8080`). Never hand it to a machine outside the gateway - the public URL comes from the primary domain |
| `HEADSCALE_API_KEY` | Headscale API key |
| `KUBECONFIG` | Path to kubeconfig file (empty = in-cluster) |
| `K3S_SERVER_URL` | Override K3s API server URL (needed when API runs in Docker) |
| `K3S_TLS_SERVER_NAME` | Name the cluster certificate is verified against when `K3S_SERVER_URL` rewrites the address (default: `kubernetes.default.svc.cluster.local`) |
| `K3S_SKIP_TLS_VERIFY` | Escape hatch — disables authentication of the cluster connection. Leave unset |
| `CLUSTER_AGENT` | `true` when the API reaches its cluster only through a cluster agent (`apps/cluster-agent`) on the cluster's server: no kubeconfig, the agent registers with a token minted for it, and cluster work waits until it has. Unset, the API never accepts an agent |
| `K3S_TOKEN` | Node token for workers joining the cluster |
| `PLATFORM_URLS` | The platform's addresses when they are not names on the primary domain: `console=https://...,api=https://...,headscale=https://...`. Each one set is used whatever the primary is (`DomainService.PlatformURL` and its siblings); a name not set follows the primary. For an API run apart from its cluster under its operator's names, as a Cloud workspace's |
| `DOMAIN` | Base domain — seeds the org domain record |
| `MESH_IP` | WireGuard IP of the gateway node. Through a cluster agent (`CLUSTER_AGENT`) it is the API's own machine, which is no node: the mesh policy names it `meshploy-api`, open to every machine on the API port and reaching every machine, while the gateway (the edge) keeps DNS only |
| `PUBLIC_IP` | Public internet IP — backfilled on the gateway node record |
| `GATEWAY_HOSTNAME` | Gateway server hostname |
| `HOST_GATEWAY_IP` | Docker bridge gateway IP — used to reach node_exporter from inside the API container |
| `FIREWALL_STATE` | What `install.sh` saw on the host: `none`, `ufw` or `firewalld`. Read-only record — the API container cannot inspect the host firewall itself. Drives the console's exposure notice. Through a cluster agent the notice is the edge's: its install's record, in the facts its host agent reports, with the ports an edge publishes (k3s's) |
| `FIREWALL_CHECKED_AT` | RFC3339 UTC timestamp of that check, so the notice never reads as live state |
| `DNS_MODE` | `delegation` (the gateway runs authoritative DNS and holds a wildcard), `ondemand` (DNS stays with the operator's provider), or `local` (an install with no domain, on its own network: every name signed by Caddy's own CA, served on the LAN entry and the mesh only). Seeds the **primary** domain's mode in the edge snapshot; every base domain carries its own from then on. An internal route on an `ondemand` domain is served with a certificate from Caddy's own CA, which the console says on the route form |
| `LAN_IP`, `LAN_NAME`, `LAN_HEADSCALE_PORT` | A local install's LAN entry: its address on the network, the `.local` name it announces, and Headscale's port there (default `8443`). The edge serves them while any domain is `local`; the API and `domain apply --from-env` read them alike (`hostagent.EdgeLANFrom`) |
| `MESH_RELAY` | The mesh's relays: empty (default) for Tailscale's public ones, `own` for Headscale's embedded relay on the gateway (`derp.server.verify_clients`, so only machines Headscale knows) with Tailscale's as a fallback, `own-only` for the gateway's alone. Read by the API and by `meshploy domain apply` alike (`hostagent.EdgeRelayFrom`), carried in the edge snapshot (`EdgeSnapshot.Relay`) and shown on the Mesh page; any other value is refused. The relay rides on `headscale.<domain>:443` through Caddy's existing site. A local install relays through itself on its LAN address whatever this says |
| `STUN_BIND` | Where Headscale's STUN port (3478/udp) is published: `0.0.0.0` for `own`/`own-only`, a local install's `LAN_IP`, otherwise unset (the loopback). Written by `install.sh` and kept by `meshploy domain apply`, which brings Headscale up again when it changes. One variable rather than a nested compose default, which podman-compose before 1.6 misreads |
| `ACME_EMAIL` | Read by `meshploy domain apply` on the host, not by the API. Set, certificates are tried at Let's Encrypt and then ZeroSSL, which needs an address for its account; empty, Let's Encrypt alone |
| `NODEPORT_ADDRESSES` | The CIDR kube-proxy binds published ports to, e.g. `100.64.0.0/10` for the mesh. Empty means every interface, which the console warns about when a database is published |
| `BUILTIN_REGISTRY_ENDPOINT` | Seeds a built-in registry row per org (format: `<host>:<port>`). Through a cluster agent the built-in registry is the edge's, `<edge mesh address>:5000`, set and moved with the edge whatever this says (`RegistryService.SyncEdgeBuiltin`) |
| `TEMPLATE_DIR` | Local one-click template catalog dir (`<dir>/<id>/...`). Set = offline/air-gapped source; overrides the remote repo |
| `TEMPLATE_REPO` | GitHub `owner/repo` the catalog is fetched from when `TEMPLATE_DIR` is unset (default: `meshploy/meshploy-templates`) |
| `TEMPLATE_REPO_REF` | Git ref for the catalog repo (default: `main`) |
| `TEMPLATE_REFRESH_INTERVAL` | How often the in-memory catalog cache refreshes (Go duration, default: `1h`) |
| `SETUP_TOKEN` | Gates the first registration; set by `install.sh`. Empty disables the check |
| `SIGN_IN_LINK_KEY` | Lets whoever holds it make one-time links that sign a person in to the console without their password or second factor (`SignInLinkService`, the console's `/link`): an operator opening a console for someone, as Cloud's Open does for a workspace. Empty (the default) turns them off |
| `FLEET_TOKEN` | A link token (`mflt-`) the install redeems by itself at start while it is not linked: how an operator that runs installs for people (Meshploy Cloud) links each as it is made. The account plane answers a link it made this way as **managed**: agent apps are on from enrolment, its reports name the addresses of the people in its organisations, and a call names its person by verified email, run as the user here with that address, with no one linking an account |
| `MACHINE_LIMIT`, `PEOPLE_LIMIT` | Each organisation's most machines that run apps (a machine that only joins the network is not counted) and most people, its owner and waiting invitations included, agents not. For an operator who runs installs for other people and sells them by size. Unset or `0` is no limit |
| `MESH_POOL` | `true` on an install hosting many people's projects side by side, people who do not trust each other. The mesh policy keeps connected machines apart: the gateway reaches one only on the ports its live shares forward to, the cluster's machines reach none, a connected machine reaches the gateway's DNS, API and web ports alone (an owner's or admin's reaches the cluster too), and network rules and members' grants open nothing (`MeshInputs.Pool`). Every Meshploy namespace's pods are kept off the mesh but for the cluster's own nodes, whatever its organization's isolation switch (`k8s.MeshEgressPolicy`), since a pod's traffic to the mesh leaves as its node; of those nodes it reaches the web, the API and published ports only. Builds run rootless (`k8s.RootlessBuilds`), as through a cluster agent, and push to the built-in registry through the API at `/v2/` (`registryguard`), each with a signed pass for its own image tag and uploaded folder; nodes pull from the registry itself. An app, database or job may name an image there only if its project, at any level, built it (`k8s.CheckImagesIn`). A share made or stopped then counts as a mesh change. Unset is off, and the policy is unchanged |
| `AGENT_DELETES_PROJECTS` | `true` lets an agent's own key delete a project in production, which otherwise takes a person who confirmed it is them. For an operator whose program makes and deletes projects for the people it hosts. An application connected as an agent is still refused, and so is anything else that asks to confirm. Unset is off |
| `API_BASE_URL` | Public base URL of the API (default: `http://localhost:4000`) |
| `FRONTEND_URL` | Console URL (default: `http://localhost:5173`) |
| `HEADSCALE_USER` | Headscale user pre-auth keys are created under (default: `meshploy`) |
| `BUILD_CACHE_LIMIT_GB` | Each project's build cache is trimmed back under this after every build (default: `5`; `0` = no cap). The builder applies it, so it needs a builder image that knows `CACHE_LIMIT_MB` |
| `BUILDER_IMAGE` | Override the builder container image (default: `ghcr.io/meshploy/builder:latest`, or `:main` on an edge API) |
| `FETCHER_IMAGE` | Override the image that downloads models (default: `ghcr.io/meshploy/fetcher`, same tags as the builder) |
| `HOST_DIR` | Where the host agent (`meshploy host serve`, run by `meshployd.service` on the gateway) reports (default: `/var/lib/meshploy/host`). docker-compose mounts its `state/` read-only and its `inbox/` read-write for requests (Dokploy detect and plan, domain apply, the registry's weekly garbage collection); missing or stale reports make firewall verdicts `unknown`. Through a cluster agent (`CLUSTER_AGENT`) the folder is on the agent's machine and reached through the agent, which carries `domain.apply`, `registry.gc`, `server.upgrade`, `cluster.upgrade` and `cluster.settings` only (`hostagent.Folder`) |
| `MESHPLOY_INSTALL` | `edge` on the edge of a cluster whose platform runs elsewhere (`install.sh` with a provisioning token minted for the cluster agent). Its `.env` also names `COMPOSE_FILE=docker-compose.edge.yml`, which the CLI's compose calls pass on. `server-upgrade` there upgrades the edge's own stack and its cluster agent, and refuses `--ee`. The platform asks for it with a `server.upgrade` host request through the agent (`POST /api/v1/system/edge-upgrade`), which the edge's updater runs; its progress comes back as `state/upgrade.json` |
| `UPGRADE_DIR` | Where the console and the host-side updater meet (default: `/var/lib/meshploy/upgrade`). docker-compose mounts its `inbox/` read-write and `state/` read-only, so the API can queue an upgrade but never run one |

---

## packages/db — schema (78 CE tables)

Full schema documented in `packages/db/README.md`. Key groups:

| Group | Tables |
|---|---|
| Identity & Access | `users`, `trusted_devices`, `recovery_codes`, `dismissed_notices`, `agent_tokens`, `cli_logins`, `cli_tokens`, `sign_in_links`, `console_sessions`, `oauth_clients`, `oauth_grants`, `oauth_codes`, `oauth_tokens`, `installed_licenses`, `organizations`, `organization_members`, `resource_permissions`, `mesh_reach`, `mesh_policy_state`, `mesh_rules`, `org_invitations` |
| Projects & Infra | `projects`, `nodes`, `node_registration_tokens`, `node_provisioning_tokens`, `domains` |
| Environments | `promotion_groups`, `promotion_group_members`, `preview_settings`, `previews` |
| Workloads | `stacks`, `stack_runs`, `services`, `service_ports`, `build_configs`, `database_configs`, `volumes`, `volume_mounts`, `volume_backup_configs` |
| Variable Groups | `variable_groups`, `variable_group_items`, `service_variable_groups`, `job_variable_groups` |
| Config Files | `config_files`, `service_config_files` |
| Models | `models`, `model_credentials`, `model_files`, `service_models`, `model_copies`, `model_apis` |
| Traffic | `routes`, `route_targets`, `tcp_routes`, `edge_fallbacks`, `edge_versions` |
| Discovery | `ignored_endpoints` |
| History | `deployments`, `jobs`, `job_runs` |
| Integrations | `storage_integrations`, `registry_integrations`, `git_integrations`, `dns_providers` |
| Operations | `backup_configs`, `restore_checks`, `runner_pools`, `runner_jobs`, `system_backup_configs`, `fleet_links`, `fleet_people`, `fleet_calls`, `notification_channels`, `notification_deliveries`, `org_email_configs` |
| Templates | `templates` |
| Metrics | `node_metric_samples`, `service_metric_samples` |

**Partial unique indexes** (in `applyConstraints`):
- `idx_one_owner_per_org` — exactly one owner per org
- `idx_variable_group_service`: `variable_groups(service_id) WHERE service_id IS NOT NULL`, at most one system-managed group per service
- `idx_one_primary_domain_per_org` — `domains(organization_id) WHERE is_primary` — every base domain routes; primary only decides whose platform subdomains serve and what a new route defaults to
- `idx_users_email_unique` — `users(email) WHERE email <> ''` — email unique among humans only; agents (`users.kind = 'agent'`) carry an empty email so many can coexist

`applyConstraints` also creates plain unique indexes (one membership per person per org, variable group item keys, job names per project, route target paths, permission grants per source) and runs idempotent data migrations.

**Derived grants**: `resource_permissions.source` is empty for a direct grant, else `<kind>:<id>` for a grant an edition derives from something it manages and writes out, one row per person, so every reader (permission checks, project visibility, the mesh policy, the proxy's internal-route gate, MCP) treats it like any other grant with no change. The console's grant and revoke touch only direct rows; `service.RegisterGrantSource` names a kind for the console ("via …", where it is managed), and `RegisterResourceForgetHook` / `RegisterMemberForgetHook` run where grants are removed with their resource or person (`forgetResourceGrants`, `forgetMemberGrants`). Domain names are unique across all orgs through the `uniqueIndex` tag on `domains.base_domain`, so one org cannot claim another's domain.

**Agent principals**: an agent is a `users` row with `kind = 'agent'` (empty email, no password/TOTP) that reuses `organization_members` + `resource_permissions` unchanged — it differs from a human only in auth (a `magt-` token in `agent_tokens`, SHA-256 hashed, shown once), and in that it gives no agent power: only a person makes anyone admin, creates an agent or its keys, or gives anyone rights, so a leaked key cannot make an admin, or an agent with rights, that outlives it; nor can a person's assistant connected through MCP (an `oauth` credential). Who may do what has a lasting impact is **the grid** (`handler/grid.go`): one `GridRule` per kind of action (the right or role it takes, whether an agent or an application through OAuth may, when a person confirms it's them), applied by `Handler.allow` after the handler's own role or right check, terminals included (their ticket asks, and opens only what it was made for), shown by the console from `GET /access-grid`, and checked cell by cell in `TestTheGrid`. An action that asks to confirm is a person's alone. A new sensitive route calls `allow` with a rule of the grid rather than a check of its own. `requireUser`/`checkAccess` treat it as any member. `CheckAccess` finds a resource only in the project it is named under, and that project only in the organization (a 404 otherwise, whatever the role). Remote MCP is served at `/mcp` (Streamable HTTP) under an agent token, or a client connected through OAuth (`moat-`, `OAuthService`: Meshploy is its own authorization server; a connection acts as the person who approved it on the console's `/oauth/authorize` page or as an agent an owner or admin chose, and its token opens only `/mcp`, through `middleware.MCPHopHeader`), and is permission-scoped by construction; operator tools (node registration token, system backups, member/permission enumeration, `db_query`/`db_schema`) are stripped from the remote surface. The MCP tool code lives in `packages/{client,mcpserver}` — shared modules imported by both `apps/cli` (stdio) and `packages/server` (remote `/mcp`), so no app depends on another app.

**Encryption**: `EncryptedString` GORM type uses AES-256-GCM. Call `db.SetEncryptionKey()` before any DB operation. Never stored as plaintext.

**Open-core CE/EE boundary**: `db.RegisterMigration(fn)` is called from the EE module's `init()`. The CE binary never imports the EE module so `eeHooks` stays empty in CE builds.

---

## packages/server — directory structure

```
packages/server/
├── server.go     # Router assembly, middleware chain, Huma config
├── entrypoint.go # Main() — shared by the CE and EE binaries
├── config/       # Config struct + Load() from env
├── middleware/   # Auth() — soft principal middleware: resolves a JWT (human, good while its console session is live) OR a magt- agent token to the same user-id in ctx; RequireAuth() is fail-closed and 401s anything off the publicRules allowlist; HoldChanges() refuses changes with a 503 while k3s is upgraded
├── handler/      # HTTP layer only — thin, delegates to service layer
│   ├── handler.go          # Handler struct + Register() + RegisterRaw()
│   ├── access.go           # checkAccess(), checkOrgAdminAccess(), checkOrgMemberAccess()
│   ├── scope.go            # The check in front of every route: an id in the URL that is not its parent's is a 404
│   ├── auth.go             # /auth/*, /me, TOTP, 2FA
│   ├── grid.go             # The grid: who may do what has a lasting impact, and allow(), which applies it
│   ├── reauth.go           # Confirm it's you (POST /me/reauth)
│   ├── console_session.go  # Console sign-ins: your own, a member's (admins), logout
│   ├── agent.go            # Agent principals: create, list, token mint/rotate/revoke, delete
│   ├── mcp.go              # Remote MCP (Streamable HTTP) at /mcp — agent token or OAuth connection, permission-scoped
│   ├── oauth.go            # OAuth for MCP clients: discovery, registration, token, approval, connections
│   ├── org.go              # Org CRUD, members, invitations
│   ├── project.go          # Project CRUD
│   ├── environment.go      # Environment levels: list, create above/below, rename
│   ├── promotion.go        # Promotion groups, promote, board, own database, copy down, bring down
│   ├── preview.go          # Pull request previews: settings, list, sync now, delete
│   ├── feature.go          # Workspace features: list, turn on and off
│   ├── permission.go       # Per-resource permission grants
│   ├── node.go             # Node CRUD, self-register, self-deregister, metrics
│   ├── workload.go         # Service CRUD, env vars, build/db config, pods
│   ├── stack.go            # Stack CRUD, apply, sync
│   ├── job.go              # Job CRUD, trigger, run history
│   ├── volume.go           # Volume CRUD, mounts, backup config
│   ├── route.go            # Route CRUD, targets, hostname verify
│   ├── deployment.go       # List, trigger, rollback, SSE log streams
│   ├── backup.go           # Service backups + system backup
│   ├── runner.go           # CI runners: the runners GitHub App, pools, job history, a runner started by hand
│   ├── notification.go     # Notification channels
│   ├── email_config.go     # Org SMTP config
│   ├── variable_group.go   # Variable group CRUD + service attach/detach
│   ├── git_integration.go  # Git provider integrations + OAuth callbacks
│   ├── registry.go         # Registry integration CRUD
│   ├── storage.go          # Storage integration CRUD
│   ├── dns_provider.go     # DNS providers: connect (token checked first), check again, disconnect
│   ├── terminal.go         # WebSocket: node terminal + pod terminal
│   ├── metrics_history.go  # Node and service metrics history, retention setting
│   ├── webhook.go          # Inbound webhooks (GitHub push, deploy token)
│   ├── domain.go           # Domain CRUD + DNS verification
│   ├── system.go           # Version, exposure notice, upgrade requests, install/uninstall scripts
│   ├── config_file.go      # Config file CRUD + attach/detach
│   ├── model.go            # Models: CRUD, repository lookup, attach/detach, download, check
│   ├── model_token.go      # Saved Hugging Face tokens: list, add, replace, delete
│   ├── template.go         # One-click template catalog + deploy
│   ├── entitlement.go      # Licence status + activation
│   ├── brand.go            # An org's brand: by host (public, the sign-in page) or by org
│   ├── ondemand_tls.go     # Caddy ask endpoint for on-demand TLS
│   ├── extension.go        # Extension point: extra routes (EE)
│   └── health.go           # GET /health
├── service/      # Business logic
│   ├── service.go          # Services aggregate struct + New()
│   ├── auth.go             # Register (user + default org in tx), Login, TOTP
│   ├── reauth.go           # What counts as confirmed, and for how long (ReauthWindow)
│   ├── console_session.go  # One row per console sign-in; Resolve() for the auth middleware
│   ├── agent.go            # Agent principals + agent_tokens; ResolveToken() for the auth middleware
│   ├── oauth.go            # OAuth authorization server for /mcp: clients, grants, codes, rotating tokens
│   ├── org.go              # Org CRUD, members, invitations
│   ├── project.go          # Project CRUD
│   ├── environment.go      # Environment levels: order, create, rename (hostnames re-derived)
│   ├── promotion.go        # Groups, lineages across levels, promotion, board, own databases
│   ├── preview.go          # Pull request previews: sync with the open pull requests, databases kept off production
│   ├── preview_copy.go     # What a preview copies of a service, and how the copy follows the original
│   ├── preview_comment.go  # The comment each preview keeps on its pull request
│   ├── feature.go          # Workspace features (runners, previews): off until turned on, never off while in use
│   ├── permission.go       # Resource permission grants
│   ├── scope.go            # Which row ties a URL's ids to each other (CheckPath); an id in a body checked against the org
│   ├── node.go             # Node CRUD, registration/provisioning tokens, offline monitor
│   ├── node_exporter.go    # Live metrics scraping from node_exporter
│   ├── builder_keep.go     # The builder kept downloaded and pinned on every build node, hourly
│   ├── metrics_history.go  # Metrics history: once-a-minute sampler, five-minute rollup, retention, reads
│   ├── workload.go         # Service CRUD, env vars, build/db config
│   ├── stack.go            # Stack parse, apply, sync
│   ├── job.go              # Job CRUD, trigger, K8s Job reconciler goroutine
│   ├── volume.go           # Volume CRUD, mounts, K8s PVC lifecycle
│   ├── route.go            # Route + target CRUD
│   ├── domain.go           # Domain CRUD + DNS verification
│   ├── deployment.go       # Deployment trigger, rollback, K8s Job lifecycle
│   ├── backup.go           # Backup schedule, trigger, restore, retention reaper
│   ├── backup_executor.go  # Backup/restore K8s Job execution
│   ├── restore_check.go    # Restore checks: the newest backup restored into a scratch copy and counted
│   ├── runner.go           # CI runner pools: a listener per pool on GitHub's runner scale set, job history, runners started by single-use config
│   ├── notification.go     # Dispatch: Slack, Discord, email, HMAC webhook
│   ├── email_config.go     # Org SMTP config
│   ├── variable_group.go   # Variable group CRUD + service attachment
│   ├── git_integration.go  # Git provider connections + OAuth flows
│   ├── registry.go         # Registry integration CRUD
│   ├── storage.go          # Storage integration CRUD
│   ├── dns_provider.go     # DNS providers: the token checked and stored, the zones it may write in
│   ├── db_explorer.go      # Live DB query + schema via K8s exec
│   ├── system.go           # Version info, install/uninstall script serving
│   ├── exposure.go         # Host-firewall exposure notice + dismissed notices
│   ├── upgrade.go          # Console upgrades: queue a request, read the host updater's progress
│   ├── config_file.go      # Config files projected into workloads via Secrets
│   ├── model.go            # Models: CRUD, attachments, which levels may use one
│   ├── stack_models.go     # Models, ready checks and request limits written in a stack's file
│   ├── model_copy.go       # A model's copies on machines: download, check, tidy, the node a service runs on
│   ├── model_serve.go      # Running a chat model as an API: an app of llama.cpp's server
│   ├── model_api.go        # The apps models run as: which, asking one something, changing its key
│   ├── model_hub.go        # Hugging Face: a repository's files at a commit
│   ├── model_token.go      # Saved Hugging Face tokens, a project's or the organization's
│   ├── memory_check.go     # Whether a machine has the memory a service's next deploy asks for
│   ├── template.go         # One-click template deploy: resolve, stack, routes
│   ├── entitlement.go      # Licence verification + entitlements
│   ├── brand.go            # An org's brand; Meshploy's until an edition registers a source
│   ├── extension.go        # Extension points: per-org and per-project quotas, forget hooks (EE)
│   ├── orphans.go          # Cluster workloads that no service owns
│   ├── workload_status.go  # Reconciles stored service status with the cluster
│   ├── volume_status.go    # Reconciles stored volume status with its claim
│   ├── k3s.go              # k3s upgrades: asked for, followed, told; K3sHold holds changes back meanwhile
│   ├── wsticket.go         # Single-use tickets for WebSocket auth
│   └── headscale.go        # Headscale API client: list, get, delete, rename nodes
├── registryguard/ # A pool's builds push to the built-in registry through this, with a pass each
├── scaleset/     # GitHub's runner scale set protocol (ported in part from actions/scaleset, MIT)
├── k8s/          # Kubernetes client, exec, terminal helpers
├── templates/    # One-click template catalog (embedded + remote)
└── version/      # Current — overridden at build time via -ldflags
```

Full API route reference: `apps/api/README.md`.

---

## Coding standards

### Go
- Go 1.22+ syntax.
- **Never write business logic in HTTP handlers** — handler calls service, returns result.
- Use `github.com/google/uuid` for all PKs.
- Use `huma.Error4xx()` helpers for error responses — do not write raw JSON.
- `requireUser(ctx)` in handlers to enforce authentication on protected routes.

### TypeScript / React (Vite + TanStack Router)
- File-based routing in `src/routes/`. Every route file exports `Route = createFileRoute(...)`.
- All components are client-side React — no Server Components, no `'use client'` directives needed.
- Tailwind v4 via `@tailwindcss/vite` plugin — **no tailwind.config file**. Tokens in `src/index.css`.
- shadcn/ui components use `@base-ui/react` (not Radix UI). See `apps/web/AGENTS.md` for breaking changes.
- Shared types in `src/types/index.ts`. Mock data in `src/lib/mock-data.ts`.
- Global state (org switching) via Zustand in `src/store/`.
- API base URL is `""` in production (relative paths). Dev falls back to `http://localhost:4000`. Use `??` not `||` when checking the config value.

---

## Safety guardrails

- **NEVER** modify or delete files inside `deploy/headscale/data/`.
- **NEVER** commit `.db`, `.db-shm`, `.db-wal`, or `.env` files.
- **NEVER** write raw SQL in application code — use GORM or `applyConstraints()` in `packages/db/db.go`.
- **NEVER** store secrets as plaintext — use `EncryptedString` GORM type.
- **NEVER** delete a gateway node (`k3s_role=server`) via the API or UI — block at handler level.
- **NEVER** expose worker container ports to public interfaces — all traffic flows over the WireGuard mesh.
