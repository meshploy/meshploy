# Meshploy CLI

The `meshploy` CLI manages your Meshploy installation from the terminal — nodes, services, deployments, stacks, volumes, secrets, integrations, and more.

Commands are grouped by what they act on:

| Group | Commands |
|---|---|
| [First-time setup](#first-time-setup) | `auth`, `link`, `member` |
| [Server management](#server-management) | `node install`, `node uninstall`, `node status`, `server-upgrade`, `k3s upgrade`, `k3s rollback`, `updater`, `domain apply`, `setup serve`, `setup-token`, `reset-2fa`, `install node-exporter`, `install sandbox`, `install cluster-agent`, `license` |
| [Cluster and nodes](#cluster-and-nodes) | `node list`, `node add`, `node init`, `node remove`, `node delete`, `node token` |
| [Projects and workloads](#projects-and-workloads) | `project`, `preview`, `service`, `stack`, `apply`, `job`, `secret`, `volume`, `route` |
| [Integrations](#integrations) | `integration git`, `integration registry`, `integration storage` |
| [The CLI itself](#the-cli-itself) | `version`, `update`, `alias` |
| [AI agents](#ai-agents) | `mcp` |

---

## Installation

```bash
sudo bash -c "$(curl -fsSL https://meshploy.com/install.sh)"
```

To install or update the CLI only (skips node setup):

```bash
sudo bash -c "$(curl -fsSL https://meshploy.com/install.sh)" _ --cli-only
```

To install the edge build from `main` rather than the latest stable release:

```bash
sudo bash -c "$(curl -fsSL https://meshploy.com/install.sh)" _ --cli-only --edge
```

The binary is installed to `/usr/local/bin/meshploy`. Once installed, `meshploy update` and `meshploy update --edge` switch between the two channels.

---

## First-time setup

Log in once, then link the directories you work in to a project.

### `meshploy auth`

```bash
meshploy auth login
```

Prints a link and a code. Open the link in any browser (it need not be on this machine: over SSH, use your laptop's), sign in there with two-factor if you use it, check the code matches what the terminal shows, and approve. The CLI is then logged in as you, with your permissions, until you log it out or it goes 90 days unused. Your password is never typed into the terminal. Saved to `~/.meshploy/config.json` with the organisation, so no `--org` flag is needed on later commands.

The server is found, in this order, from `--url`, the gateway's `/opt/meshploy/.env` (readable by root), a worker's `/etc/meshploy/node.conf`, or the last login, and otherwise the CLI asks for your domain. When it did not come from `--url` or the prompt, the CLI says which server it chose, so someone with two servers does not approve on the wrong one. `--url` takes a domain (`example.com`) or a console, Apps or API address.

Every CLI signed in as you is listed in the console under **Account → CLI sessions**, where each can be logged out.

| Command | Description |
|---|---|
| `auth login [--url <domain>]` | Log in by approving in a browser. Without `--url` (or `--api-url`), the server `MESHPLOY_URL` names |
| `auth login --password` | Log in by typing email, password and two-factor code here, for a machine that cannot reach a browser. Saves the console's 24-hour session |
| `auth login --no-browser` | Print the link without trying to open a browser |
| `auth login --org <slug\|id>` | The organisation to act on, when you belong to several (or set `MESHPLOY_ORG`). With none named, the CLI takes the first and says so. One you do not belong to is refused. A login that fails here or cannot be saved is ended on the server too |
| `auth logout` | End this login on the server, a password login's session too, and remove saved credentials |
| `auth whoami` | Print the server, token preview and organisation commands use, the environment's included |
| `auth confirm` | Confirm it's you with a code from your authenticator app, or your password without two-factor. The actions that ask again then go through for 15 minutes, from this CLI and from `meshploy mcp` |

Apart from [`member remove`](#meshploy-member), commands that the API asks to confirm, such as `project delete` or deleting a production database, do not ask by themselves: they stop and say to run `meshploy auth confirm`, then try again.

With `--password`, an account with two-factor is asked for its 6-digit code after the password; a recovery code works instead if you have lost your authenticator app.

### `meshploy member`

```bash
meshploy member remove bob@example.com --remove-machine bob-laptop --revoke-agent-token lovable-prod
```

Removes someone from the organisation: they lose every project here and their grants, and their AI assistant connections here are disconnected. Their phones leave the network with them. Their other machines on the mesh and the agent tokens they created go only when named, by exact name, display name or id, with `--remove-machine` and `--revoke-agent-token` (repeat each); in a terminal, with neither, each is offered in turn, and Enter keeps it. It then asks before removing them; `--yes` skips these questions, and is needed outside a terminal. A name that is not theirs is refused with the list of what they have. One that fits several is refused too, with the full name and id of each: give the full name, such as `"deploy (ci-bot)"` for a token and its agent, or the id. A machine named exactly `mac` is the one `mac` means, even beside a `mac (Work Mac)`. A machine is off the mesh within a minute, or once Headscale answers, and a TCP port forwarded to it is paused. A terminal they already have open stays open until it is closed. An email names whose it is, even when someone else's username is spelled like it.

What did not go with them is named at the end, whether you left it out or the server is too old to take it, for example `Removed bob from the organisation. Still on the mesh: laptop. An admin can remove them on the Nodes page.`

Naming yourself leaves the organisation, and the CLI no longer acts on it. A plain member is offered only their own machines, since only owners and admins see agent tokens, and is told that any they created still work. With no organisation left, they are signed out of the console and the CLI everywhere.

It asks for a code from your authenticator app, or your password if you do not use two-factor, unless you confirmed in the last 15 minutes; approving a login does not count. Outside a terminal it cannot ask, and says to run `meshploy auth confirm` first.

### `meshploy link`

Commands that operate on a project accept `-p <id|slug>`. To avoid passing it every time, link your working directory once:

```bash
cd ~/myapp
meshploy link myproject     # writes .meshploy in the current directory
meshploy link --unlink      # removes it
```

A level is linked by its slug (`meshploy link shop-staging`). After that, all commands in that directory pick up the project automatically.

---

## Server management

These install, upgrade and recover Meshploy on the machine you run them on, so run them there, as root. Most only make sense on the **gateway server**; `node install`, `node uninstall`, `node status`, `install node-exporter` and `install sandbox` apply to a worker too. `license` is the exception: it goes through the API, so it works from any machine you are logged in on.

### `meshploy node` on this machine

| Command | Description |
|---|---|
| `node install` | Run `install.sh` on this machine — requires root |
| `node uninstall` | Run `uninstall.sh` on this machine — requires root |
| `node status` | Show this machine's node identity (`/etc/meshploy/node.conf`) |

To add, remove or list nodes across the cluster, see [Cluster and nodes](#cluster-and-nodes).

---

### `meshploy server-upgrade`

```bash
sudo meshploy server-upgrade           # stable — latest release configs + images
sudo meshploy server-upgrade --edge    # edge — main branch configs + images
```

Downloads the `deploy/` configuration for the release from GitHub and pulls its container images, then installs the configuration, restarts the services, and checks that the API, console, proxy and Caddy answer.

Nothing on the server changes until the download and the pull have both succeeded, so a failure there leaves it as it was. If the restart or the check fails, the previous configuration and images are put back and the services restarted on them; `--no-rollback` leaves the failed state in place for inspection instead. The files an upgrade replaces are kept in `/opt/meshploy/.upgrade-previous` until the next one. Database migrations the new version already ran are not undone.

Must be run as root on the **gateway server**.

Protected files are never overwritten: `.env`, DNS zone files, and Headscale config keep their runtime-rendered values. `coredns/Corefile` is replaced and re-rendered from `.env`. On a gateway using self-managed DNS (`DNS_MODE=ondemand`), the on-demand Caddyfile is put back after the sync, and Caddy is recreated whenever its configuration changed.

`--ee` switches the install to the Enterprise images, API, console and proxy, named by the activated licence (it sets `MESHPLOY_API_IMAGE`, `MESHPLOY_WEB_IMAGE` and `MESHPLOY_PROXY_IMAGE` in `.env`). An upgrade of an Enterprise install that is missing the console or proxy image sets the one paired with its API. The Enterprise images are built from each release shortly after it; until the ones for the release being installed are published, an Enterprise upgrade or switch stops after the pull with nothing changed.

The upgrade runs with the CLI you have installed, so run `sudo meshploy update` (or `update --edge`) first.

On the **edge of a cluster whose platform runs elsewhere** (`MESHPLOY_INSTALL=edge`), it upgrades what runs there, from its own compose file: Caddy, CoreDNS, the proxy and the registry, checking that the proxy and Caddy answer. Its cluster agent is upgraded too, once they do, from the same release (or the bundle's `meshploy-cluster-agent` with `--from`), and restarted when it changed. `--ee` is refused there: Enterprise is chosen where the platform runs.

| Flag | Description |
|---|---|
| `--edge` | Sync from the `main` branch and pull edge images instead of the latest stable release |
| `--no-rollback` | On failure, leave the server as it is for inspection instead of putting the previous version back |
| `--ee` | Switch to the Enterprise images, API, console and proxy, named by the activated licence |
| `--ee-image <image>` | The Enterprise API image to switch to, instead of the licence's (`ghcr.io/meshploy/api-ee` or a vendor build of it). The console and proxy images pair with it by name: `api-ee-acme` with `web-ee-acme` and `proxy-ee-acme` |
| `--token <pat>` | GitHub personal access token (or set `GITHUB_PAT`), required if the repo is private. With `--ee`, also used to log in to `ghcr.io` when the gateway cannot pull the Enterprise images yet (needs `read:packages`) |

---

### `meshploy migrate dokploy`

Plans moving a server that runs Dokploy into Meshploy. It only reads: Docker, Dokploy's database (through `docker exec`), the Traefik folder and the listening ports. Secrets are read only in memory and never printed or written. Run it on the Dokploy server, as root.

| Command | Description |
|---|---|
| `sudo meshploy migrate dokploy detect` | Whether Dokploy runs here, its version and schema level, what holds ports 80 and 443, resources, and how a move would run |
| `sudo meshploy migrate dokploy fixture` | Write a scrubbed reading of this server: every name, host, path, id and secret replaced, the structure kept. For adding a real server's shape to the repository's test fixtures without carrying anyone's data |
| `sudo meshploy migrate dokploy plan` | What each project, environment, application, compose app, database, domain and integration becomes in Meshploy: moves, needs you (with the choices and a default where one is safe), or not moved; plus containers Dokploy does not manage |

| Flag (`plan`) | Description |
|---|---|
| `--json` | Print the plan as JSON |
| `--out <file>` | Also write the plan as JSON, readable by root only |

The plan also lists **groups**: what moves together so no data lives in two places. A database groups with every application and compose app that names it by its Dokploy hostname (in its env, its environment's or project's variables, or its compose file), and apps that bind-mount the same host folder group together and copy it once into a shared volume. Each group shows its members, the data to copy (database volumes, compose and named volumes, bind-mounted folders), a downtime estimate, and whether it can move now; groups that can move and carry no data come first.

Supported: Dokploy schema levels 133 to 229 (v0.26.1 to v0.32.1); anything else is refused with the reason. What Dokploy keeps encrypted is read with the key its own container holds, in memory. A compose app brings the variables its last deploy ran with. Regex redirects that send one of an app's hostnames to another are worked out into route redirects. A bind mount another container also uses has no default choice, since copying it into one volume would split what was shared.

---

### `meshploy host`

The host agent: a systemd service on the gateway, `meshployd.service`, that reports what the API, in its container, cannot see. It listens on nothing; the API reads its reports from `/var/lib/meshploy/host/state`, mounted read-only. It reports the host firewall, so a TCP route can say whether the gateway blocks its port; reports the containers running on the machine, read through the container runtime's own API, and what is listening on its TCP ports, read from `ss` - one endpoint per port, with the container named where the port belongs to one, so the console can show what this server runs that Meshploy does not route; starts the upgrades the console asks for; upgrades k3s by itself on two occasions, a patch at night when the console's switch is on and a machine that comes back on an earlier release ([`meshploy k3s upgrade`](#meshploy-k3s-upgrade)); and runs requests the API drops into `/var/lib/meshploy/host/inbox` - a Dokploy `detect`, `plan`, `prepare`, `move`, `cutover` or `rollback`, and the migration's `credential`, which it takes once and keeps where only root can read it - writing the result under its state directory. It only reads containers - anything that would change one is a named request, and none exist yet. `install.sh` and `server-upgrade` start it. Follow it with `journalctl -u meshployd`. Gateways installed before it had that name ran it as `meshploy-host.service`, which the next `server-upgrade` stops and removes before starting `meshployd`.

| Command | Description |
|---|---|
| `sudo meshploy host start` | Install the service and start it; running it again refreshes the unit |
| `sudo meshploy host stop` | Stop the service; firewall verdicts turn unknown |
| `meshploy host status` | Whether it runs, its last report, and the firewall it found |

---

### `meshploy k3s upgrade`

```bash
sudo meshploy k3s upgrade --check   # run the checks, change nothing
sudo meshploy k3s upgrade           # move the cluster to the next validated k3s
sudo meshploy k3s upgrade --patch   # only to a patch of the same Kubernetes minor
sudo meshploy k3s upgrade --catch-up worker-1   # bring one machine to the gateway's release
sudo meshploy k3s rollback          # finish taking back an upgrade that failed or was cut short
```

Moves the cluster to the next k3s release Meshploy has validated (`deploy/k3s/versions.json` on `main`), one minor at a time: the gateway first, then each machine that is on, one by one. Apps keep running. It does not start while a build, a job, a backup, a restore, a deployment, a Dokploy migration, the registry's cleanup or a `server-upgrade` is under way, when a test pod does not run, or when it could not go back, which takes room for the cluster's database twice. The API has to be recent enough to hold changes back meanwhile, so after `meshploy update` run `server-upgrade` first. A k3s more than one minor older than every validated release cannot be moved, and is said so: bring it closer by hand first, one minor at a time ([k3s documentation](https://docs.k3s.io/upgrades/manual)). A release that needs a newer Meshploy waits, and a patch this one can take is offered meanwhile.

Before the gateway moves, its k3s program and database are copied to `/var/lib/meshploy/k3s/previous`, readable by root only. If the gateway, a machine or an app does not come back as it was, every machine returns to the release it had. Going back a minor also restores the database, so what changed in the cluster during the upgrade is lost; going back a patch keeps it. An upgrade cut short, by a restart for instance, is taken back by the host agent, and `server-upgrade` refuses to start until then. Without a host agent, or when something could not go back, `sudo meshploy k3s rollback` does it, and no other upgrade starts before, nor does a machine that was off catch up. While the gateway itself is still on another minor, the API refuses changes, which going back would lose. Like an upgrade, it refuses to start during a backup or a build: cancel the build in the console or, while changes are refused, wait for its end, an hour at most. It never undoes an upgrade that succeeded. A machine that is gone for good keeps it from finishing: once the gateway is back, remove it from the cluster and run it again.

A machine that was off keeps its earlier release until it is back; the host agent then upgrades it alone, and tries again each day if that fails. `--catch-up` does it now, for that machine or any other older than the gateway. The host agent also takes validated patches at night when the console's **Take patches at night** is on, and runs the upgrades the console asks for; all of this needs the updater on (`meshploy updater start`). When the upgrade names machines to restart, restart them: until then their kernel applies the security rules the earlier k3s loaded.

---

### `meshploy updater`

```bash
sudo meshploy updater start     # let the console start upgrades; makes sure the host agent runs
sudo meshploy updater stop      # stop taking requests; an upgrade already running finishes
meshploy updater status         # whether it is on, and the last upgrade with its log
sudo meshploy updater run       # upgrade now: update, server-upgrade, health check
```

Upgrades the server on request from the console. The same switch covers k3s: with the updater off, the console cannot upgrade it, no patch is taken at night, and a machine that missed an upgrade is left as it is; `sudo meshploy k3s upgrade` still works. The API cannot touch the host, so it only queues a request; the host agent (`meshploy host`) notices it and runs `meshploy updater run` as root, as a transient systemd unit, so restarting or replacing the agent never interrupts a run. Servers that ran upgrades through the older `meshploy-upgrade.path` unit have it removed by their next `server-upgrade`. That updates the CLI, runs `server-upgrade` with the new binary, and waits for the API to answer healthy. Progress and the log are kept in `/var/lib/meshploy/upgrade/state`, where the console and `updater status` read them.

`updater run` also works by hand, as a one-command upgrade. It stays on the channel the server is on now; pass `--edge` or `--stable` to switch. Unlike `server-upgrade`, leaving out `--edge` does not move an edge server to stable. The console's **Settings → Server** switches channels through the same runner, and only forward: it offers edge to stable once a release includes the running build. By hand, `--stable` does not check that. A switch to Enterprise from the licence section runs through it too: the API names the image from the verified licence, and the runner checks it is one of Meshploy's Enterprise API images before passing it to `server-upgrade --ee`.

Run it on the **gateway server**. `start`, `stop` and `run` need root. New installs turn the updater on; on a server installed before it existed, run `sudo meshploy updater start` once, after the upgrade that brings it. In the console, **Update available** in the sidebar then opens an **Upgrade now** button for the server's owner.

| Flag (`run`) | Description |
|---|---|
| `--edge` | Upgrade to the edge channel (builds from `main`) |
| `--stable` | Upgrade to the latest stable release |

---

### `meshploy domain apply`

```bash
sudo meshploy domain apply                # from the edge snapshot
sudo meshploy domain apply --from-env     # from DOMAIN and DNS_MODE in .env
sudo meshploy domain apply --dry-run      # show what would change, write nothing
```

Generates this gateway's Caddyfile, CoreDNS Corefile and zone files from the set
of base domains it serves, and installs them when they differ from what is
already there.

The configuration is **output, not a file to edit**. It is rendered again
whenever a base domain is added, removed, verified, or has its DNS mode changed,
so an edit to `caddy/Caddyfile` or `coredns/Corefile` is lost. Put your own
configuration in `caddy/conf.d/*.caddy`, which is imported and never written.

Certificates come from Let's Encrypt. Set `ACME_EMAIL` in `.env` and run this
again to add **ZeroSSL** as a second issuer, tried when Let's Encrypt fails or
rate-limits: ZeroSSL makes its account for an address, so it cannot be used
without one. The address is sent to both authorities.

`MESH_RELAY` in `.env` chooses the mesh's relays, which this renders into
Headscale's configuration. Empty (the default) keeps Tailscale's public relays.
`own` runs Headscale's embedded relay on this gateway, open only to machines
Headscale knows, with Tailscale's kept as a fallback, and `own-only` runs it
alone. The relay is served on `headscale.<domain>:443` through the Caddy site
already there, so it needs no new name or certificate. Its STUN port, 3478/udp,
is published on `STUN_BIND`, which this keeps in `.env`, bringing Headscale up
again when it changes. That is every address for `own` and `own-only`, a local
install's LAN address, and the loopback otherwise. A local install relays
through itself on its LAN address, whatever `MESH_RELAY` says.

An apply that finds nothing to do does nothing - the edge is not reloaded - so
it is safe to run on every start and after every upgrade. When there is
something to do, Caddy is asked to accept the new configuration **before**
anything is written, and if the edge does not come up afterwards the previous
configuration is put back and reloaded. A gateway that cannot serve is one
nobody can reach to fix, including whoever ran the command.

Each base domain carries its own DNS mode, so one gateway can serve a delegated
domain and an on-demand one at the same time. A delegated domain gets its public
zone and two ACME challenge zones; an on-demand domain gets only its mesh zone,
because nothing delegates to this server for it and answering anyway would make
the gateway authoritative for a name it does not hold.

| Flag | Description |
|---|---|
| `--from-env` | Build the snapshot from `DOMAIN`, `DNS_MODE`, `PUBLIC_IP` and `MESH_IP` in `.env` and write it first. The install-time path, when there is one domain and no database to have recorded a second |
| `--dry-run` | List the changes and write nothing |
| `--force` | Write and reload even when nothing differs |
| `--no-reload` | Write the files and leave the edge alone, for a caller that starts or restarts it itself. `install.sh` uses it |

---

### `meshploy setup serve`

```bash
sudo meshploy setup serve
```

Serves the browser installer: a page on port 9000 that collects the domain and DNS mode, offers to migrate another platform already on the machine, runs the installer, and streams its output. `install.sh` starts it for you when you choose to continue setup in a browser. Run it yourself to reopen setup; it starts from the current configuration in `.env`. Requires root, and access is gated on the setup token from `/opt/meshploy/.env`. It serves plain HTTP, because no certificate exists yet.

Closing the browser leaves a running install going. Stopping `setup serve` (Ctrl+C, or the service it runs as) stops the install with it, and the page offers a retry the next time it is opened.

Re-running it is safe: the database password, the JWT and encryption keys and the setup token are read back from `.env` rather than regenerated, keys the installer does not own are left alone, and the CoreDNS and Headscale configs are rendered from saved templates so a second run does not keep the first one's domain.

**Changing the domain this way is not yet complete.** It rewrites the platform's own configuration, but a worker joined the mesh with `--login-server=https://headscale.<old domain>` and keeps pointing there, and routes keep the hostnames they were created with. Re-point each worker yourself afterwards with `tailscale up --login-server=https://headscale.<new domain> --force-reauth`, and expect to recreate routes on the new name.

| Flag | Description |
|---|---|
| `--addr` | Address to serve on (default: `0.0.0.0:9000`) |
| `--public-ip` | Public IP to pre-fill and to check DNS against (default: `PUBLIC_IP` from `.env`) |

When another platform is on the machine, setup adds a **Migrate** step: it detects it, reads what moving it would take, and records what you decide. Nothing on the other platform is changed - the move itself runs later, from the console. Today that means Dokploy; see [`meshploy migrate dokploy`](#meshploy-migrate-dokploy).

---

### `meshploy setup-token`

```bash
sudo meshploy setup-token show      # print the token for creating the first account
sudo meshploy setup-token rotate    # issue a new one, invalidating the old
```

The first account registered on a Meshploy server owns it, so until that account exists, registration asks for a one-time setup token. The installer prints it once; these commands recover it. Both must be run as root on the **gateway server**, where the token is stored in `/opt/meshploy/.env`.

| Subcommand | Description |
|---|---|
| `show` | Prints the current token while the instance has no owner. Once an owner exists, registration is closed and the token is no longer accepted, so it says that instead of printing it. |
| `rotate` | Issues a new token and invalidates the previous one, for when it may have been seen by someone else. Restart the API afterwards: `cd /opt/meshploy && docker compose up -d api`. |

---

### `meshploy reset-2fa`

```bash
sudo meshploy reset-2fa ada@example.com
```

Turns off two-factor sign-in for someone who lost both their phone and their recovery codes, the owner included. Run it as root on the server the API runs on; `--yes` skips the confirmation. Their password does not change and is still asked for. They are signed out of the console everywhere, and their organization's notification channels are told. The owner and admins can do the same for members from the console, on the person's page under Users.

---

### `meshploy install`

| Command | Description |
|---|---|
| `install node-exporter` | Install Prometheus node_exporter as a systemd service |
| `install sandbox` | Install gVisor and label the node `meshploy.com/sandbox=true`, so sandboxed projects can run on it. Restarts k3s (pods keep running), so it does not start while k3s or Meshploy is being upgraded. `install.sh --sandbox` does the same during an install |
| `install cluster-agent` | Put `meshploy-cluster-agent` in `/usr/local/bin`, from this CLI's release, checked against its `SHA256SUMS` (`--from <file>` installs a file instead). The edge install runs it; see `apps/cluster-agent` |

---

### `meshploy license`

| Command | Description |
|---|---|
| `license status` | Show the licence status and entitlements of this install |
| `license activate <token>` | Install a licence token. The server verifies its signature, expiry and domain binding before storing it |

A Community install can activate a licence before switching. Its features take effect once the server runs the Enterprise image (`sudo meshploy server-upgrade --ee`), and `license status` says so until then. On a build too old to verify a licence, `activate` reports what to run instead.

---

## Cluster and nodes

Adding and removing worker machines. These go through the API, so they work from any machine you are logged in on; `init`, `add` and `remove` also reach the target machine over SSH.

### `meshploy node`

| Command | Description |
|---|---|
| `node list` | List all nodes in the cluster |
| `node init <host>` | Prepare a remote machine over SSH (installs prerequisites) |
| `node add <host>` | Bootstrap a remote machine as a worker node over SSH |
| `node remove <host>` | Cleanly uninstall a remote node over SSH |
| `node delete <id>` | Remove a node from Headscale, k3s, and the DB. If Headscale cannot be reached, the node waits and is removed once it can, retried every minute. Software on the machine stays; `node remove` uninstalls it over SSH |
| `node token get` | Print the current node registration token |
| `node token rotate` | Generate a new registration token (invalidates the old one) |

SSH commands (`remove`, `init`, `add`) accept `--identity-file` and `--port`.

`init` accepts `--role`: `workload_builder` (the default), `workload`, `builder`, or `mesh`. A **mesh** node joins the mesh but not the cluster: nothing is scheduled on it, routes can reach its ports through a **Node + port** target, and it is not sent the k3s token. Moving a node into or out of `mesh` means installing or removing K3s on the machine.

For `install`, `uninstall` and `status`, which act on the machine you run them on, see [Server management](#server-management).

---

## Projects and workloads

These act on a project, or on one of its environment levels: pass its slug or ID with `-p` (or `--project`), as in `-p shop-staging` for the staging level of `shop`, or [link the directory](#meshploy-link) once.

### `meshploy project`

| Command | Description |
|---|---|
| `project list` | List all projects in the org, each followed by its environment levels, with their slugs |
| `project create <name>` | Create a new project |
| `project delete <name\|id>` | Delete a project |

---

### `meshploy preview`

Runs each open pull request in a temporary copy of the project. An owner or admin first turns previews on for the workspace, on the console's Features page.

| Command | Description |
|---|---|
| `preview list` | The open pull requests, how each preview is doing, its address, and which of production's services previews call |
| `preview on` | Turn previews on, copying the project's lowest level, or change them: `--level`, `--max` (5), `--idle-days` (7), `--comments=false`, `--production-databases`. A setting not named stays as it is |
| `preview off` | Turn previews off and delete the ones there are |
| `preview check` | Look at the pull requests now, rather than in a few minutes |
| `preview delete <number>` | Delete one preview until its pull request's next push; `--repo` when two repositories have that number |

`on`, when it would make the previews again or open production's databases to them, `off` and `delete` ask first; `--yes` skips the question. A running preview is a project to every other command, by its slug: `meshploy service logs web -p shop-pr-12`.

---

### `meshploy deploy`

```bash
meshploy deploy ./my-app                 # the service is the folder's name, made if missing
meshploy deploy . --service api --port 8080
```

Packs a folder on this machine, uploads it as a service's source, deploys it and follows the deployment until it succeeds or fails, waiting about two minutes for a server that stops answering; a refusal (401, 403, 404) ends it at once. Never sent: `.git`, installed dependencies (`node_modules`, `.venv`), `.env` files (an `.env.example` is kept), what the folder's `.meshployignore` names, and what each `.gitignore` in it names for its own folder; up to 100 MB packed. The same files pack to the same archive, so sending an unchanged folder stores nothing new. `--upload-only` stores it without deploying, `--no-wait` returns once the deploy has started, and `--port` is the port a service made now listens on (3000).

---

### `meshploy service`

All service commands accept `-p <project>` or use the linked project from `.meshploy`.

**Lifecycle**

| Command | Description |
|---|---|
| `service list` | List services in the project |
| `service create` | Interactive wizard — generates a `meshploy.toml` manifest |
| `service deploy <name\|id>` | Trigger a new deployment. `--wait` follows it to its end and fails if it does, for CI, waiting about two minutes for a server that stops answering; a refusal (401, 403, 404) ends it at once |
| `service start <name\|id>` | Start a stopped service |
| `service stop <name\|id>` | Stop a running service |
| `service logs <name\|id>` | Stream live container logs |
| `service delete <name\|id>` | Delete a service |

`service logs` flags: `--tail <n>`, `--since <1h\|6h\|24h\|7d>`, `--follow` (default true).

**Deployments**

| Command | Description |
|---|---|
| `service deployments <name\|id>` | List deployment history |
| `service password <name\|id>` | Give a database a new password, and give it to what connects to it. `--stdin` reads one instead of generating it, `--yes` skips the question |
| `service rollback <name\|id>` | Roll back to the previous successful deployment |
| `service rollback <name\|id> --to <deploy-id>` | Roll back to a specific deployment |
| `service cancel <name\|id>` | Cancel the active deployment |
| `service retry <name\|id>` | Retry the latest failed deployment |
| `service retry <name\|id> <deploy-id>` | Retry a specific deployment |

---

### `meshploy stack`

| Command | Description |
|---|---|
| `stack list` | List stacks in the project |
| `stack get <name\|id>` | Show stack details and spec |
| `stack services <name\|id>` | List services managed by a stack |
| `stack apply <name\|id>` | Apply the stack spec — create or update services |
| `stack delete <name\|id>` | Delete a stack |

---

### `meshploy apply`

```bash
meshploy apply -f compose.yml --project my-project
```

Applies a Docker Compose manifest, with `x-meshploy` extensions, to a project in one call: it is upserted as a stack and reconciled into live services. Idempotent: run it again to converge on the same spec.

Compose substitutes `${VAR}` from the stack's variables when the stack is applied. `--env-file` sends those values with the manifest, so a file that needs a password is one command rather than a visit to the console; they are stored on the stack, so a later apply without the flag keeps them. A service's env can also reference another variable at deploy time, such as a managed database's connection URL from an attached group; write that one as `$${PRIMARY_PG_DB_URL}` in the manifest, so it reaches the service as `${PRIMARY_PG_DB_URL}` and is resolved when it deploys.

Each compose service becomes a Meshploy service, read the way compose reads it:

- **Ports follow compose.** A port under `ports:` is published, so it is public: it gets a NodePort and a route can target it. One bound to a loopback address (`127.0.0.1:6379:6379`) is internal, and so is a port under `expose:`; an internal port is reachable from other services by name, not from outside. `x-meshploy.deploy.port` names the primary port, and is public when compose does not list it. A service that declares no port gets an internal port 3000.
- **HTTP or not.** A route can only target an HTTP port. Every port counts as HTTP except well-known non-HTTP ones (Postgres, pgbouncer, MySQL, Redis, MongoDB, SMTP, AMQP, Kafka and similar); the long syntax's `app_protocol` decides it explicitly, `http` or `ws` for HTTP and anything else for plain TCP.
- **TCP only.** UDP ports are left out, with a warning in the apply result.
- **`entrypoint:` and `command:`** replace the image's ENTRYPOINT and CMD, and reach the container exactly as written.
- **Files go in through `configs:` and `secrets:`.** A config lands at its `target`, `/<name>` by default, and a secret at `/run/secrets/<name>`; both are stored encrypted. `content:` and `environment:` work however the stack is applied. `file:` is read relative to the compose file: `meshploy apply` sends it along, a git stack reads it from the repository, and an apply that cannot read it keeps the copy an earlier one stored. Bind mounts, `extra_hosts` and values pointing at `host.docker.internal` are left out, with a warning.
- **Re-applying rolls out what it changes.** A changed image, command, environment, resource limit, port, config file or mount is deployed to the services that carry it, and the result lists them under `Rolled out`. A stopped service is never started, and a managed database is not re-provisioned; both are named in the warnings instead. `--no-deploy` writes the records and rolls nothing out. An apply that cannot roll a service out, because a deploy was already running, still owes it: the next apply rolls it out, rather than seeing a record that already matches and doing nothing. Ports are updated only when the compose definition declares some, so ports edited in the console are otherwise kept, and a public port that stays keeps its NodePort.
- **Routes come from the file.** `x-meshploy.route` (`subdomain:`, optionally `domain:`, `port:`, `zone:`, `published:`, or a list of them) gives a service its address. Apply makes each route, paused until the service has run once if it has not yet, removes one the file stops naming, and lists both in its result. Routes the file does not declare are left alone.
- **Settings are written out.** The stack is stored with every `x-meshploy` setting an apply would otherwise default written into each service: its primary port, replicas and resources, or a managed database's version and storage. The console then shows what runs. Your local file is not changed, and applying it again stores the same result.

| Flag | Description |
|---|---|
| `-f, --file` | Path to the compose manifest (required) |
| `--name` | Stack name (default: the manifest file's base name) |
| `--project` | Project or level, by ID or slug |
| `--env-file` | File of `KEY=VALUE` lines the manifest interpolates as `${KEY}` |
| `--no-deploy` | Update the records without rolling anything out |

---

### `meshploy job`

| Command | Description |
|---|---|
| `job list` | List jobs in the project |
| `job get <name\|id>` | Show job details |
| `job create --image <img>` | Create a job (`--command`, `--schedule`, `--concurrency`, `--history-limit`) |
| `job update <name\|id>` | Update job settings |
| `job run <name\|id>` | Trigger a job run immediately |
| `job delete <name\|id>` | Delete a job |
| `job runs list <name\|id>` | List run history |
| `job runs delete <job> <run-id>` | Delete a specific run record |

---

### `meshploy secret`

| Command | Description |
|---|---|
| `secret list` | List secret names in the project |
| `secret set <key> <value>` | Create or update a secret |
| `secret set <key>` | Create or update — reads value from stdin |
| `secret delete <key>` | Delete a secret |

---

### `meshploy volume`

| Command | Description |
|---|---|
| `volume list` | List volumes in the project |
| `volume get <name\|id>` | Show volume details |
| `volume create <name> --size <gb>` | Create a persistent volume |
| `volume attach <vol> --service <svc> --mount <path>` | Attach to a service |
| `volume detach <vol> --mount <mount-id>` | Detach from its service |
| `volume delete <name\|id>` | Delete a volume — must be unattached |

---

### `meshploy model`

Model files an app reads, downloaded once to the machine it runs on. `-p` names the project or level.

| Command | Description |
|---|---|
| `model list` | List the models the project may use |
| `model files <repository>` | List a Hugging Face repository's files, with sizes and license (`--revision`) |
| `model add <name> --repo <owner/name> --file <path>` | Add a model from Hugging Face; repeat `--file` for more |
| `model add <name> --file <path>=<https address>` | Add a model from web addresses; end one with `#sha256:<checksum>` to have it checked |
| `model attach <model> --service <svc>` | Mount it read-only in an app from its next deploy (`--mount`, default `/models/<name>`) |
| `model detach <model> --service <svc>` | Take it out of an app from its next deploy |
| `model download <model>` | Download it ahead of a deploy (`--node`) |
| `model run <model>` | Run a chat model (GGUF) as an API your other apps can call (`--name`, `--file`) |
| `model ask <app> "<message>"` | Send one message to a model that runs as an API, to try it out |
| `model new-key <app>` | Give it a new key, and restart what calls it (`-y`) |
| `model rm <model>` | Delete a model no app uses |
| `model token list` | List the saved Hugging Face tokens the project may use |
| `model token add <name>` | Save a token, which is asked for (`--every-project` for the whole organization, admins). Use it with `--use-token <name>` on `model add` and `model files` |
| `model token replace <name>` / `model token rm <name>` | Replace or delete a saved token |

---

### `meshploy route`

| Command | Description |
|---|---|
| `route list` | List HTTP routes in the project |
| `route create --hostname <host> --service <svc>` | Map a hostname to a service. Prints the DNS records that prove you own it |
| `route verify <route-id\|hostname>` | Look for the TXT record proving you own a custom hostname, so it gets a certificate |
| `route pause <route-id>` | Stop serving a route and keep it: visitors get a 404, no certificate is issued |
| `route publish <route-id>` | Serve a paused route again |
| `route delete <route-id>` | Remove a route |
| `route tcp list` | List the TCP ports the gateway publishes |
| `route tcp create --service <svc> --port <n>` | Publish a port on the gateway and forward it over the mesh |
| `route tcp pause <route-id>` | Close a port and keep the route |
| `route tcp publish <route-id>` | Open a paused port again |
| `route tcp delete <route-id>` | Stop publishing a port |

A route made with `--hostname` is a custom hostname: it is not a subdomain of a base domain that was proved once for the whole zone, so it is proved on its own. `route create` prints two records to add at the hostname's DNS provider - a TXT record at `_meshploy-verify.<hostname>` and an A record pointing at the gateway - and `route verify` checks for the first. **Until it is found no certificate is issued**, so requests fail the TLS handshake even once DNS points at the gateway. `route list` shows each route's ownership state. The MCP server has the same step as `verify_route_hostname`, and every route it returns carries `ownership_verified` and, while unproved, the records to add.

A route carries a hostname through Caddy, with TLS, for anything that speaks HTTP. What does not - Postgres, Redis, SSH - takes a TCP route instead: the gateway listens on a port of its own and forwards it over the mesh. `--allow` restricts who may connect, by address or range, and an empty allow-list means anyone who can reach the gateway. The host firewall, and a cloud security group where there is one, must allow the port too: the gateway listens on it, but neither of those knows that. A managed database has to have mesh access before it can be published.

### `meshploy share`

| Command | Description |
|---|---|
| `share <port>` | Share a port of this machine at `<port>-<you>.internal.<domain>`, for you on the mesh |
| `share <port> --with priya@acme.com` | And for the members named (repeat `--with`, or separate with commas) |
| `share <port> --public --name demo` | On the internet at `demo-<you>.<domain>`, where the organisation lets members do so |
| `share <port> --for 8h` / `--until-stopped` | How long it lasts: a day unless you say, at most 30 days, or until stopped |
| `share list` | Your shares: address, machine, port, who can open it, when it ends (`--all`: everyone's, for owners and admins) |
| `share extend <share> --for 7d` | A new end, from now (or `--until-stopped`) |
| `share stop <share>` | Stop it, by its ID or address |

The machine is one you joined to the mesh yourself, with a token you made: `share` uses this machine (its node ID from `/etc/meshploy/node.conf`, or its hostname), `--node` another of yours. A share is a route to that machine and port in your personal project (or, for a computer joined to a project, in that project, on its own domain), so the proxy, the mesh gate and grants treat it as any route; it stops by itself when it runs out, and a visitor reaching it while the machine is asleep is told whose machine it is. The MCP server has the same as `share_port`, `list_port_shares`, `extend_port_share` and `stop_port_share`; `share_app`, which shares a service's app with people by email, is a different thing.

---

## Integrations

Credentials the organisation shares across projects: git providers to build from, registries to push to and pull from, and S3-compatible storage for backups.

### `meshploy integration`

**Git**

| Command | Description |
|---|---|
| `integration git list` | List git integrations |
| `integration git add` | Interactive wizard (GitHub App, GitLab, Gitea) |
| `integration git delete <name\|id>` | Remove a git integration |

**Registry**

| Command | Description |
|---|---|
| `integration registry list` | List registry integrations |
| `integration registry add` | Interactive wizard (GHCR, DockerHub, ECR, GCR, custom) |
| `integration registry delete <name\|id>` | Remove a registry integration |

**Storage**

| Command | Description |
|---|---|
| `integration storage list` | List storage integrations |
| `integration storage add` | Interactive wizard (S3, Cloudflare R2, MinIO, Backblaze B2) |
| `integration storage delete <name\|id>` | Remove a storage integration |

---

## The CLI itself

### `meshploy version`

```bash
meshploy version
# meshploy 0.9.0          ← stable build
# meshploy 0.9.0+abc1234 (edge)  ← edge build
```

---

### `meshploy update`

```bash
meshploy update           # latest stable binary
meshploy update --edge    # edge build from main
```

Downloads the latest CLI binary from GitHub and replaces the running binary in-place. Defaults to the latest stable release. Pass `--token <pat>` or set `GITHUB_PAT` if the repo is private.

The download is checked against the release's `SHA256SUMS` before it replaces anything, and a mismatch leaves the installed CLI as it was. A release published before checksums existed is installed with a warning.

On a machine that runs Meshploy's mesh, `sudo meshploy update` brings the mesh to the release's build too, checked against the same `SHA256SUMS`, and restarts it only when the build changed. `server-upgrade` does the same from the release it installs.

On the gateway, run it before [`server-upgrade`](#meshploy-server-upgrade), which upgrades the server with whichever CLI is installed.

---

### `meshploy alias`

| Command | Description |
|---|---|
| `alias install` | Create a shell alias symlink for the meshploy binary |
| `alias remove` | Remove alias symlinks |

---

## AI agents

### `meshploy mcp`

```bash
meshploy mcp
```

Starts an MCP (Model Context Protocol) server over stdio, exposing Meshploy operations as tools for Claude Code or any MCP-compatible agent. It uses the credentials saved by `meshploy auth login`, or the [environment's](#in-ci), and acts as that user or agent.

Deploying an app is one call: `apply_manifest` takes the compose, the values it interpolates as `${NAME}` and the contents of the files its `configs:` name. `list_templates`, `get_template` and `deploy_template` do the same from the one-click catalog, and `create_stack` can point a stack at a git repository for `sync_stack` to reconcile. Variables and prompt values are write-only: no tool reads them back, so a password an agent sets does not return through a transcript.

`remove_org_member` removes someone as `meshploy member remove` does, taking by name or id what goes with them in `remove_machines` and `revoke_agent_tokens`, comma-separated. When the API asks to confirm it's you, this tool, like any other, says to run `meshploy auth confirm` in a terminal and try again; none asks for a code itself.

An app the agent just wrote is two calls. `deploy_folder` does what `meshploy deploy` does from a folder on this machine: packs it, makes the service when it is missing, builds it and answers once it is up, with its link, or with the end of the build's log. `share_app` shares it with people by email, each getting a sign-in link; sharing is part of Enterprise and Meshploy Cloud, and on Community the tool answers with where to get it, for the agent to pass on.

**Claude Code setup**: add it to the project's `.mcp.json`:

```json
{
  "mcpServers": {
    "meshploy": {
      "command": "meshploy",
      "args": ["mcp"]
    }
  }
}
```

The gateway also serves MCP remotely at `https://console.<your-domain>/mcp`: a client that signs in (Claude, Cursor, VS Code) connects there as you after you approve it in the console, with no CLI. For an agent that shouldn't act as you, use that endpoint with an agent's key instead; create a key in the dashboard under **Connectors**, which shows the configuration for each client. The remote endpoint has every tool but the operator ones and `deploy_folder`: a path there would be on the gateway, not the agent's machine.

---

## Config file

Credentials are stored at `~/.meshploy/config.json` (mode `0600`):

```json
{
  "api_url": "https://api.your-domain.com",
  "token": "<jwt>",
  "org_id": "<uuid>"
}
```

Run `meshploy auth logout` or delete the file to clear credentials. The `--api-url` flag on any command names another server without modifying the file; the saved login is never sent to it, so it needs `MESHPLOY_TOKEN` too.

### In CI

The environment takes the place of the file. `MESHPLOY_TOKEN` alone replaces the saved login and keeps its address. A saved login is never sent to a `MESHPLOY_URL` other than its own server: the command is refused unless `MESHPLOY_TOKEN` is set too.

| Variable | Description |
|---|---|
| `MESHPLOY_URL` | The API's full address, with `https://`: `https://api.<your-domain>`. A bare domain is refused |
| `MESHPLOY_TOKEN` | An agent's key (`magt-`) or a CLI token (`mcli-`). Set, it is used even empty, so a missing secret fails rather than act as the saved login. A node's registration token (`mreg-`, `mprov-`), which its install keeps under the same name, is ignored |
| `MESHPLOY_ORG` | The organisation to act on, by id or slug. Needed only with a `MESHPLOY_TOKEN` that belongs to several: the CLI then lists them and stops rather than pick one. An agent belongs to one |

An agent is a service account, no AI needed: make one on the console's **Connectors** page, under **Keys**, and grant it **view** and **deploy** on the project, which covers all its levels, production included, or on one level alone, production or another, or on the service alone from its **Access** tab. It cannot confirm it's you, so it is refused the actions that ask to. A CLI token (`mcli-`) is refused them too, until someone runs `meshploy auth confirm` with it.

```yaml
# .github/workflows/deploy.yml
on:
  push:
    branches: [main]
jobs:
  deploy:
    runs-on: ubuntu-latest
    env:
      MESHPLOY_URL: https://api.example.com
      MESHPLOY_TOKEN: ${{ secrets.MESHPLOY_TOKEN }}
    steps:
      - run: sudo bash -c "$(curl -fsSL https://meshploy.com/install.sh)" _ --cli-only
      - run: meshploy service deploy api --project shop-staging --wait
```

`--project` takes a project's slug, or a level's: `shop-staging` is the staging level of `shop`. So do `link` and the MCP tools `deploy_folder`, `share_app`, `get_resource`, `get_sandbox` and `set_sandbox`. `project delete` takes a project only. If the service already deploys on every push, turn its auto-deploy off, or each push deploys twice.

---

## Building from source

```bash
cd apps/cli
go build -o meshploy .
```

No runtime dependencies (`CGO_ENABLED=0`). Locally built binaries report `meshploy dev` — CI injects the version at build time via `-ldflags`.
