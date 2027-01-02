# apps/proxy

The Meshploy Edge Proxy. A minimal L7 reverse proxy that implements the "Ask & Resolve" routing pattern — reads the `Host` header, looks up the route in an in-memory cache backed by the database, and streams the request over the WireGuard mesh to the target node.

---

## How it works

```
Caddy (TLS) → Proxy (:8081) → WireGuard mesh → K3s worker node
                  ↑
            reads Host header
            cache lookup: hostname → (target_ip, target_port)
            reverse_proxy to http://<mesh-ip>:<port>
```

1. Caddy terminates TLS and forwards workload traffic to the proxy: app hostnames under `*.<domain>`, `*.internal.<domain>` hostnames reachable over the mesh, and verified custom domains
2. The proxy strips the port from the `Host` header and looks up the route
3. On a cache hit, it creates a `httputil.ReverseProxy` targeting `http://<target_ip>:<target_port>`
4. The original `Host` is preserved as `X-Forwarded-Host` for host-aware upstreams
5. A hostname missing from the cache is looked up in the database once and cached, while the database answers; if there is still no route it returns `404`. Upstream errors return `502`
6. Headers naming who the visitor is signed in as (`X-Meshploy-User-*`, `X-Meshploy-Email`) are dropped from every request before anything else, so an app never receives ones the visitor wrote. Only a gate an edition registers sets them, for a visitor it lets through; with none, an app trusting them gets no identity and can refuse the request

---

## Directory structure

The proxy's code is the `packages/proxy` module, so an edition can build its
own proxy on it; this app is the image's entrypoint, one call to `proxy.Main()`.

```
apps/proxy/
└── main.go             # proxy.Main()

packages/proxy/
├── main.go             # Main: route cache, TCP routes, HTTP listeners
├── handler.go          # ServeHTTP: Host lookup + reverse proxy
├── cache/
│   └── cache.go        # In-memory route table, reloaded within a second of a change
├── meshgate/
│   └── meshgate.go     # Who on the mesh may open an internal route
├── edge/               # The edge's whole state as one snapshot, read from the API when there is no database
├── saved/
│   └── saved.go        # The last good state on disk, served without the database
└── tcp/
    └── forwarder.go    # Published TCP ports, one listener each
```

---

## Route cache

The cache maps each hostname to a list of `TargetEntry` values (mesh IP, port and path prefix), sorted longest path first so a service mounted at a sub-path wins over one at `/`. Lookups try the exact hostname, then a wildcard (`*.parent`), then the database. It reloads within a second of any change to the routes (the `routes` count in `edge_versions`, which every write to a route table moves) and every 30 seconds regardless. All reads use a `sync.RWMutex` so hot-path lookups never block on refresh.

---

## Serving without the database

The edge never needs the database to serve a request it already knows. Each
part of it (the route table, the mesh gate's grants, the TCP ports) saves
what it loaded to `PROXY_STATE_DIR` (`/var/lib/meshploy/proxy`, on the
`proxy_state` volume) after every load that succeeds, and only when it
changed. A proxy that starts while Postgres is down, or restarts during an
outage, serves that copy and keeps trying; the first load that succeeds
replaces it, within a second of Postgres answering again. A reload that fails
keeps what is already served.

While the last load failed, a hostname missing from the table is not looked
up in the database, so unknown hostnames never wait on one that is not
answering. The copy is the database's, never a second source: nothing in it is
written back, and a copy in a format another version wrote is ignored. With no
copy, the proxy serves no routes and the mesh gate opens internal routes only
to the cluster's machines, as before any load.

What still needs the database: the edge's own pages (the brand they show, and
whether a service that does not answer was stopped) fall back to Meshploy's
brand and "not answering"; a TCP port's status in the console is not updated;
and Caddy's on-demand TLS asks the API before issuing a certificate for a
**new** hostname, while certificates already issued keep serving.

---

## Without a database: the snapshot from the API

On an edge whose API and database are elsewhere (a cluster reached through
its cluster agent), the proxy has no `DATABASE_URL` and no `ENCRYPTION_KEY`.
With `PROXY_API_URL` set it asks the API for the edge's snapshot
(`GET /api/v1/edge/snapshot`, `edge/`): the routes and the migration fallback,
the TCP ports, the mesh gate's state, and what its own pages need (the brands,
which domain is whose, the stopped services). Nothing in it is a secret.

It asks as the node holding the cluster agent, with the secret that node
registered with (`PROXY_NODE_ID`, `PROXY_NODE_SECRET_FILE`); any other caller,
or an API that holds its own cluster, gets 401. The API holds the request until
the `routes` or `mesh` count moves past the versions the proxy sends, so a
change arrives within a second or two, and the whole snapshot is asked for
every 30 seconds regardless. A TCP port's status goes back as a report
(`POST /api/v1/edge/tcp-status`), sent again until a snapshot shows it.

Each part saves what it serves to `PROXY_STATE_DIR` as before, the pages
included, so a proxy that starts while the API is away serves the last
snapshot, and one that loses the API keeps what it serves.

---

## Internal routes

An internal route is reached over the mesh, and every internal route shares the gateway's 443, so the mesh policy cannot tell them apart; the proxy does (`meshgate/`). Caddy hands it the caller's mesh address, which is a machine, which has an owner, who has grants. While the mesh policy is enforced, an internal route answers:

- the gateway itself and the cluster's machines;
- a machine whose owner is an owner or admin of the route's organisation;
- a member's machine when the member is granted what the route leads to (the route, its service, the service's stack, or its project or the project above its level) and has not switched off reaching it from their machines; a database is off until switched on;
- a machine a network rule opens the gateway's port 443 to.

Anyone else gets a 403 "Not shared with you". It follows the `mesh` count, so a grant or a new owner takes effect within a second. Until the policy is enforced, every machine on the mesh passes. A caller from outside the mesh is refused either way.

---

## Environment variables

| Variable | Required | Description |
|---|---|---|
| `DATABASE_URL` | Unless `PROXY_API_URL` | PostgreSQL DSN, the same as the API's |
| `ENCRYPTION_KEY` | With `DATABASE_URL` | The API's key: the node rows the mesh gate reads hold encrypted columns |
| `PROXY_API_URL` | No | The API to take the edge's snapshot from instead of a database, e.g. `http://100.64.0.1:4000` |
| `PROXY_NODE_ID` | With `PROXY_API_URL` | The node the edge runs on: the one holding the cluster agent |
| `PROXY_NODE_SECRET_FILE` | With `PROXY_API_URL` | A file holding that node's secret (`mnode-`), from its registration |
| `PROXY_STATE_DIR` | No | Where the last state served is saved, and served from at a start without its source |
| `PROXY_PORT` | No | Listen port (default: `8081`) |
| `PROXY_BIND` | No | Comma-separated addresses to listen on (default: `127.0.0.1`, where Caddy reaches it). Empty means every interface |
| `MESH_IP` | No | The node's mesh address. The proxy listens there as well, so callers outside this host's network namespace - a container, which during a migration is the edge still holding 443 - can reach it |

---

## Running locally

```bash
cd apps/proxy
go run main.go
```

Proxy at `http://localhost:8081`. Requires a running PostgreSQL instance with at least one row in the `routes` table to test routing.
