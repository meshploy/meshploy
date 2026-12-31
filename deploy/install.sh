#!/usr/bin/env bash
# =============================================================================
#  Meshploy Installation Script
#  https://github.com/meshploy/meshploy
#
#  Can be run directly:
#    curl -fsSL https://raw.githubusercontent.com/meshploy/meshploy/main/get.sh \
#      -o /tmp/get.sh && sudo bash /tmp/get.sh
#
#  If config files are not found alongside the script (e.g. running from /tmp),
#  the repo is cloned to /opt/meshploy and the script re-execs from there.
# =============================================================================
set -euo pipefail

REINSTALL=false
WIPE_DATA=false
AUTO_MODE=false
# Installed by get.sh before this script runs. Absent when install.sh is invoked
# directly, in which case the browser path is simply not offered.
MESHPLOY_CLI="${MESHPLOY_CLI:-/usr/local/bin/meshploy}"
# Empty = decide interactively. --dns-mode is the only way to reach the
# self-managed path under --auto, where nothing can be asked.
DNS_MODE_FLAG=""
# --domain=<name> is a server install with that domain; --local (or
# --dns-mode=local) is an install with no domain, on this machine's network.
# Either answers the one question asked otherwise, so an unattended install
# never depends on what this machine looks like.
DOMAIN_FLAG=""
# Empty = ask, on a worker. Set by `meshploy node install --role`; node init and
# the console's install command set MESHPLOY_NODE_ROLE instead.
NODE_ROLE_FLAG=""
# A provisioning token (mprov-) turns the whole worker install into one command:
# the gateway is asked for everything the machine would otherwise be asked for.
PROVISION_TOKEN=""
# Where to ask. The gateway substitutes its own address here when it serves this
# script at GET /install.sh, so the one-liner carries nothing but a token. The
# line below is matched literally by ServeInstallScript - keep it that way.
MESHPLOY_API_BASE="${MESHPLOY_API_BASE:-}"
for arg in "$@"; do
  case "$arg" in
    --reinstall) REINSTALL=true ;;
    --token=*)   PROVISION_TOKEN="${arg#*=}" ;;
    --api=*)     MESHPLOY_API_BASE="${arg#*=}" ;;
    --wipe-data) WIPE_DATA=true ;;
    --auto)      AUTO_MODE=true ;;
    # Install beside the platform this server is migrating from: it keeps 80
    # and 443, and Meshploy's edge starts at cutover.
    --beside-edge) EDGE_DEFERRED=true ;;
    --role=*)    NODE_ROLE_FLAG="${arg#*=}" ;;
    # Prepare this node for sandboxed projects (gVisor) once it is in the cluster.
    --sandbox)   MESHPLOY_SANDBOX=true ;;
    --local)     DNS_MODE_FLAG="local" ;;
    --domain=*)  DOMAIN_FLAG="${arg#*=}" ;;
    --dns-mode=*)
      DNS_MODE_FLAG="${arg#*=}"
      case "$DNS_MODE_FLAG" in
        delegation|ondemand|local) ;;
        *) echo "install.sh: --dns-mode must be 'delegation', 'ondemand' or 'local', got '${DNS_MODE_FLAG}'" >&2
           exit 1 ;;
      esac
      ;;
  esac
done

# MESH_RELAY, given to this run, chooses the mesh's relays: empty for
# Tailscale's public ones, own for this gateway's with Tailscale's as a
# fallback, own-only for this gateway's alone. Checked here, before anything is
# installed, so a mistyped mode stops the run rather than leaving the mesh on
# relays nobody asked for.
case "${MESH_RELAY-}" in
  ""|own|own-only) ;;
  *) echo "install.sh: MESH_RELAY must be empty, 'own' or 'own-only', got '${MESH_RELAY}'" >&2
     exit 1 ;;
esac

# A provisioning token answers both of the questions that come before any
# others: what this machine is, and whether anyone is watching.
if [[ -n "$PROVISION_TOKEN" ]]; then
  NODE_TYPE="worker"
  AUTO_MODE=true
fi

# A Mac joins with its own script, as a mesh-only node. Said here, before
# anything below that macOS's bash 3.2 or its missing systemd would trip on.
if [[ "$(uname -s)" == "Darwin" ]]; then
  echo "install.sh runs on Linux. To join this Mac to the mesh as a mesh-only node, run:" >&2
  echo "  curl -fsSL ${MESHPLOY_API_BASE:-https://api.<your-domain>}/join/macos.sh | sudo bash -s -- --token=${PROVISION_TOKEN:-<token from the console>}" >&2
  exit 1
fi

# registry_needs_login reports whether the Meshploy images require credentials.
#
# Answered by asking the registry, not by a flag: the images are public now, so
# the common case must ask the operator nothing, while a private Enterprise or
# forked image set still gets the prompt. Cached because it is called twice.
#
# Anything other than a clear "yes, anonymous pull works" counts as needing
# login. A probe that cannot reach the registry should surface as a credentials
# question the operator can answer, not as a silent skip followed by an
# image-pull failure several minutes later.
_REGISTRY_LOGIN_NEEDED=""
registry_needs_login() {
  if [[ -n "$_REGISTRY_LOGIN_NEEDED" ]]; then
    [[ "$_REGISTRY_LOGIN_NEEDED" == "yes" ]]
    return
  fi

  local image="${MESHPLOY_API_IMAGE:-ghcr.io/meshploy/api}"
  local tag="${MESHPLOY_CHANNEL:-latest}"

  # An image already on this machine needs no credentials to pull, because
  # nothing will pull it. That is how an air-gapped install works, and how a
  # build loaded with `docker load` is meant to be used; without this the
  # installer asks for a registry password to fetch something already here.
  if $CONTAINER_RUNTIME image inspect "${image}:${tag}" &>/dev/null; then
    _REGISTRY_LOGIN_NEEDED="no"
    [[ "$_REGISTRY_LOGIN_NEEDED" == "yes" ]]
    return
  fi

  # Only ghcr.io can be probed this way. Any other registry falls through to
  # asking, which is the safe direction.
  if [[ "$image" == ghcr.io/* ]]; then
    local repo="${image#ghcr.io/}" token code
    token="$(curl -sf --max-time 10 \
      "https://ghcr.io/token?scope=repository:${repo}:pull&service=ghcr.io" 2>/dev/null \
      | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')"
    if [[ -n "$token" ]]; then
      code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 \
        -H "Authorization: Bearer ${token}" \
        -H "Accept: application/vnd.oci.image.index.v1+json,application/vnd.docker.distribution.manifest.list.v2+json,application/vnd.oci.image.manifest.v1+json" \
        "https://ghcr.io/v2/${repo}/manifests/${tag}" 2>/dev/null)"
      if [[ "$code" == "200" ]]; then
        _REGISTRY_LOGIN_NEEDED="no"
        [[ "$_REGISTRY_LOGIN_NEEDED" == "yes" ]]
        return
      fi
    fi
  fi

  # Already authenticated to this registry from an earlier run? Then nothing to ask.
  if [[ -n "${GHCR_USER:-}" ]]; then
    _REGISTRY_LOGIN_NEEDED="no"
    [[ "$_REGISTRY_LOGIN_NEEDED" == "yes" ]]
    return
  fi

  _REGISTRY_LOGIN_NEEDED="yes"
  return 0
}

# ── Self-bootstrap ────────────────────────────────────────────────────────────
# The deploy files (docker-compose.yml and what it mounts) are only needed for
# the master path. Worker installs piped via 'meshploy node add' run without
# them. Not the Corefile: that is rendered by `meshploy domain apply` further
# down, and a fresh deploy directory has none.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]:-}")" && pwd)"
if [[ ! -f "$SCRIPT_DIR/docker-compose.yml" ]]; then
  if ! ($AUTO_MODE && [[ "${NODE_TYPE:-}" =~ ^(2|worker|Worker)$ ]]); then
    echo "Config files not found. Please run via get.sh:"
    echo "  curl -fsSL https://raw.githubusercontent.com/meshploy/meshploy/main/get.sh -o /tmp/get.sh && sudo bash /tmp/get.sh"
    exit 1
  fi
fi

# ── Colours ───────────────────────────────────────────────────────────────────
RED='\033[0;31m';  GREEN='\033[0;32m'; YELLOW='\033[1;33m'
BLUE='\033[0;34m'; CYAN='\033[0;36m';  BOLD='\033[1m';  RESET='\033[0m'; DIM='\033[2m'

info()    { echo -e "${CYAN}  →${RESET}  $*"; }
success() { echo -e "${GREEN}  ✔${RESET}  $*"; }
warn()    { echo -e "${YELLOW}  ⚠${RESET}  $*"; }
error()   { echo -e "${RED}  ✘${RESET}  $*" >&2; }
die()     { error "$*"; exit 1; }
header()  { echo -e "\n${BOLD}${BLUE}▸ $*${RESET}"; }

# Progress inside a wait loop. A terminal keeps the dots or the redrawn counter
# it always had. Anything reading through a pipe -- the browser installer, a CI
# log, `| tee` -- gets a whole line every few seconds instead: output with no
# newline only reaches a line-reading consumer when the wait ends, so the
# browser installer sat silent through the TLS wait (up to 60s on-demand, 300s
# delegation) and looked hung.
if [[ -t 1 ]]; then IS_TTY=true; else IS_TTY=false; fi
wait_dot() {  # wait_dot <label> <seconds waited>
  if $IS_TTY; then printf "."
  elif (( $2 > 0 && $2 % 10 == 0 )); then info "$1 (${2}s)"
  fi
}

# ns_lookup <domain>: the NS hosts public DNS returns for <domain>, one per
# line, lowercased and without the trailing dot; nothing when there is none.
# Asks a public resolver, so the answer is what Let's Encrypt will see.
ns_lookup() {
  local out=""
  if command -v dig &>/dev/null; then
    out="$(dig +short NS "$1" @8.8.8.8 2>/dev/null || true)"
  elif command -v host &>/dev/null; then
    out="$(host -t NS "$1" 8.8.8.8 2>/dev/null | awk '/name server/{print $NF}' || true)"
  else
    out="$(curl -sfL "https://dns.google/resolve?name=$1&type=NS" 2>/dev/null \
      | python3 -c "import sys,json; [print(a['data']) for a in json.load(sys.stdin).get('Answer',[]) if a.get('type')==2]" 2>/dev/null || true)"
  fi
  printf '%s\n' "$out" | tr 'A-Z' 'a-z' | sed 's/\.$//' | sed '/^$/d'
}

# a_lookup <name>: the IPv4 addresses public DNS returns for <name>.
a_lookup() {
  if command -v dig &>/dev/null; then
    dig +short A "$1" @8.8.8.8 2>/dev/null | grep -E '^[0-9.]+$' || true
  elif command -v host &>/dev/null; then
    host -t A "$1" 8.8.8.8 2>/dev/null | awk '/has address/{print $NF}' || true
  else
    curl -sfL "https://dns.google/resolve?name=$1&type=A" 2>/dev/null \
      | python3 -c "import sys,json; [print(a['data']) for a in json.load(sys.stdin).get('Answer',[]) if a.get('type')==1]" 2>/dev/null || true
  fi
}

# ns_points_here <domain> <ip>: whether public DNS delegates <domain> to a
# nameserver at <ip>. Sets TLS_NS_SEEN to the NS hosts it found, for messages.
# Checks where the NS hosts resolve rather than what they are called: a
# delegation to a differently named nameserver on this IP still works, and an
# apex domain still pointing at its registrar's nameservers does not.
ns_points_here() {
  local ns ip
  TLS_NS_SEEN="$(ns_lookup "$1" | tr '\n' ' ' | sed 's/ $//')"
  for ns in $TLS_NS_SEEN; do
    for ip in $(a_lookup "$ns"); do
      [[ "$ip" == "$2" ]] && return 0
    done
  done
  return 1
}

# on_cloudflare <domain>: whether the zone holding <domain> is on Cloudflare.
# The closest name with nameservers of its own is the zone: a domain is often a
# subdomain with none.
on_cloudflare() {
  local name="$1" ns
  while [[ "$name" == *.* ]]; do
    ns="$(ns_lookup "$name")"
    if [[ -n "$ns" ]]; then
      grep -q '\.ns\.cloudflare\.com$' <<<"$ns"
      return
    fi
    name="${name#*.}"
  done
  return 1
}

# connect_cloudflare: asks for a Cloudflare token until one can edit the zone
# holding $DOMAIN, and leaves it in CF_TOKEN. Enter alone goes back, with a
# status of 1. Nothing is written yet: that waits for the summary to be
# confirmed. The token goes to the CLI on stdin, so it is in no process list.
connect_cloudflare() {
  local out
  echo
  echo -e "  Create a token in Cloudflare under ${BOLD}My Profile → API Tokens → Create Token${RESET}"
  echo -e "  → ${BOLD}Create Custom Token${RESET}, for the zone holding ${CYAN}${DOMAIN}${RESET}, with:"
  echo -e "       ${CYAN}Zone · DNS · Edit${RESET}"
  echo -e "       ${CYAN}Zone · Zone · Read${RESET}"
  echo -e "  If you limit it by IP address, include ${CYAN}${PUBLIC_IP}${RESET}."
  echo -e "  It is kept on this server, and in the console under Integrations."
  echo
  while true; do
    printf "  ${BOLD}Cloudflare API token${RESET} (hidden, or press Enter to go back): "
    CF_TOKEN=""
    read -rs CF_TOKEN || true
    echo
    [[ -n "$CF_TOKEN" ]] || return 1
    info "Checking the token…"
    if out="$(printf '%s' "$CF_TOKEN" | "$MESHPLOY_CLI" domain connect-dns --check --domain "$DOMAIN" --public-ip "$PUBLIC_IP" 2>&1)"; then
      success "$out"
      return 0
    fi
    warn "${out#error: }"
  done
}

# dns_provider_here: the ID of the DNS provider this server already gets
# $DOMAIN's certificates through; a status of 1 when there is none.
dns_provider_here() {
  [[ "$DNS_MODE" == "ondemand" && -x "$MESHPLOY_CLI" ]] || return 1
  "$MESHPLOY_CLI" domain connect-dns --connected --domain "$DOMAIN" 2>/dev/null
}

# keep_dns_provider: before a wipe takes the database that holds the provider,
# its token goes back to CF_TOKEN, to be connected again as on a first install.
keep_dns_provider() {
  local id
  [[ -z "${CF_TOKEN:-}" ]] || return 0
  id="$(dns_provider_here)" || return 0
  CF_TOKEN="$(cat "caddy/secrets/${id}" 2>/dev/null || true)"
}

# caddy_cert_stage <identifier>: two lines, the stage Caddy has reached for that
# certificate and the error from its latest failed attempt (empty if none).
# Matches the exact "identifier" field and a fixed set of issuance messages:
# Caddy also logs a steady stream of renewal-info (ARI) retries and errors that
# have nothing to do with issuance, and "show the last error" would surface
# those as the problem.
caddy_cert_stage() {
  local line stage="" err=""
  while IFS= read -r line; do
    case "$line" in
      *'"msg":"obtaining certificate"'*|*'"msg":"renewing certificate"'*)
        stage="requesting certificate"; err="" ;;
      *'"msg":"trying to solve challenge"'*)
        stage="solving DNS challenge"; err="" ;;
      *'"msg":"validations succeeded; finalizing order"'*|*'"msg":"authorization finalized"'*)
        stage="challenge passed, finalizing" ;;
      *'"msg":"certificate obtained successfully"'*|*'"msg":"certificate renewed successfully"'*|*'"msg":"certificate already exists in storage"'*)
        stage="certificate issued"; err="" ;;
      *'"level":"error"'*)
        stage="attempt failed, Caddy will retry"
        err="$(grep -oE '"error":"([^"\\]|\\.)*' <<<"$line" | head -1 | cut -c10- | cut -c1-200 || true)" ;;
    esac
  done < <($COMPOSE_CMD logs caddy 2>/dev/null | grep -F "\"identifier\":\"$1\"" || true)
  printf '%s\n%s\n' "$stage" "$err"
}
hr()      { echo -e "${BLUE}────────────────────────────────────────────────────────${RESET}"; }

ask() {
  # ask <variable_name> <prompt> [default]
  local var="$1" prompt="$2" default="${3:-}"
  if $AUTO_MODE; then
    local existing="${!var:-}"
    [[ -z "$existing" ]] && existing="$default"
    if [[ -n "$existing" ]]; then
      info "Auto: $prompt → $existing"
      printf -v "$var" '%s' "$existing"
      return
    fi
    die "Auto mode: $var is required but not set. Export it before running, or remove --auto."
  fi
  local display_default=""
  [[ -n "$default" ]] && display_default=" ${BLUE}[${default}]${RESET}"
  while true; do
    printf "  ${BOLD}%s${RESET}%b: " "$prompt" "$display_default"
    read -r input
    input="${input:-$default}"
    if [[ -n "$input" ]]; then
      printf -v "$var" '%s' "$input"
      return
    fi
    warn "This field is required."
  done
}

ask_optional() {
  # ask_optional <variable_name> <prompt> [default]
  # Like ask but allows empty input (caller handles the empty case).
  local var="$1" prompt="$2" default="${3:-}"
  if $AUTO_MODE; then
    local existing="${!var:-}"
    [[ -z "$existing" ]] && existing="$default"
    printf -v "$var" '%s' "$existing"
    return
  fi
  local display_default=""
  [[ -n "$default" ]] && display_default=" ${BLUE}[${default}]${RESET}"
  printf "  ${BOLD}%s${RESET}%b: " "$prompt" "$display_default"
  read -r input
  printf -v "$var" '%s' "${input:-$default}"
}

ask_secret() {
  local var="$1" prompt="$2"
  if $AUTO_MODE; then
    local existing="${!var:-}"
    if [[ -n "$existing" ]]; then
      info "Auto: $prompt → (set from environment)"
      printf -v "$var" '%s' "$existing"
      return
    fi
    die "Auto mode: $var is required but not set. Export it before running, or remove --auto."
  fi
  while true; do
    printf "  ${BOLD}%s${RESET} (hidden): " "$prompt"
    read -rs input; echo
    if [[ -n "$input" ]]; then
      printf -v "$var" '%s' "$input"
      return
    fi
    warn "This field is required."
  done
}

ask_yn() {
  # ask_yn <prompt> [Y/n]
  local prompt="$1" default="${2:-y}"
  local hint="[Y/n]"; [[ "$default" == "n" ]] && hint="[y/N]"
  if $AUTO_MODE; then
    info "Auto: $prompt → $default"
    [[ "$default" =~ ^[Yy]$ ]]
    return
  fi
  printf "  ${BOLD}%s${RESET} %s: " "$prompt" "$hint"
  read -r yn
  yn="${yn:-$default}"
  [[ "$yn" =~ ^[Yy]$ ]]
}

# read_env <key> — one value from an existing .env in the current directory, or
# empty. Last occurrence wins, matching how a shell would read the file.
read_env() {
  [[ -f .env ]] || return 0
  # A key not there yet is an empty answer, not a failure: under pipefail grep's
  # "no match" would end the script, and the browser setup's .env holds only the
  # setup token when it gets here.
  grep -E "^$1=" .env 2>/dev/null | tail -1 | cut -d= -f2- || true
}

# validated_k3s: the k3s release a server installs. One that already has k3s,
# stopped, keeps its own: its database may not open in another. A new server
# gets the newest that passed Meshploy's own test (deploy/k3s/versions.json).
# The published list is read first, so a fix needs no Meshploy release, then the
# copy shipped here.
validated_k3s() {
  local list release="${K3S_VERSION:-${INSTALL_K3S_VERSION:-}}"
  [[ -n "$release" ]] && { echo "$release"; return; }
  [[ -n "${INSTALL_K3S_CHANNEL:-}" ]] && warn "INSTALL_K3S_CHANNEL is not used: Meshploy installs a k3s it has validated. Set K3S_VERSION to choose another." >&2
  if command -v k3s &>/dev/null; then
    release="$(k3s --version 2>/dev/null | awk 'NR==1{print $3}' || true)"
    [[ "$release" == v*+k3s* ]] && { echo "$release"; return; }
  fi
  for list in "$(curl -fsSL --max-time 15 https://raw.githubusercontent.com/meshploy/meshploy/main/deploy/k3s/versions.json 2>/dev/null || true)" \
              "$(cat k3s/versions.json 2>/dev/null || true)"; do
    release="$(grep -oE 'v[0-9]+\.[0-9]+\.[0-9]+\+k3s[0-9]+' <<<"$list" | sort -V | tail -1 || true)"
    [[ -n "$release" ]] && { echo "$release"; return; }
  done
  die "No validated k3s release found. Set K3S_VERSION to choose one."
}

# set_env <key> <value> — rewrite KEY=value in .env, appending it when absent.
#
# The counterpart of the CLI's setEnvVar, and the reason this installer no
# longer writes .env wholesale on a server that already has one. A `cat > .env`
# keeps only the keys listed here and drops every other one: MESHPLOY_API_IMAGE
# and MESHPLOY_WEB_IMAGE on an Enterprise server, which then quietly goes back
# to the Community images on its next start, GHCR_USER, and a channel pinned to
# edge.
#
# Values are handed to awk through the environment rather than interpolated,
# because a k3s token or a generated password may contain anything a pattern
# would treat as syntax.
set_env() {
  local key="$1" value="$2" tmp
  touch .env
  tmp="$(mktemp .env.XXXXXX)"
  chmod 600 "$tmp"
  if grep -q "^${key}=" .env 2>/dev/null; then
    MP_KEY="$key" MP_VALUE="$value" awk '
      BEGIN { k = ENVIRON["MP_KEY"]; v = ENVIRON["MP_VALUE"] }
      index($0, k "=") == 1 { print k "=" v; next }
      { print }
    ' .env > "$tmp"
  else
    cat .env > "$tmp"
    printf '%s=%s\n' "$key" "$value" >> "$tmp"
  fi
  mv -f "$tmp" .env
  chmod 600 .env
}

# unset_env <key> - remove KEY= from .env, for a setting whose absence is what
# the compose file's default means.
unset_env() {
  local key="$1" tmp
  [[ -f .env ]] || return 0
  tmp="$(mktemp .env.XXXXXX)"
  chmod 600 "$tmp"
  MP_KEY="$key" awk 'index($0, ENVIRON["MP_KEY"] "=") != 1' .env > "$tmp"
  mv -f "$tmp" .env
  chmod 600 .env
}

# ── Local ports ─────────────────────────────────────────────────────────────
# The gateway's own services listen on a few loopback ports: Headscale (8085)
# and its metrics (9090), the proxy (8081), Postgres (5433). A server being
# migrated often has one of them taken already - PowerInsight holds 8081 and
# 8085 on tcm-hg - so each is chosen rather than assumed, and recorded in .env,
# which the compose file, the edge config and the CLI read.

# local_port_free <port>: nothing listens on it on loopback or every address.
local_port_free() {
  ! ss -Hltn 2>/dev/null | awk '{print $4}' \
    | grep -qE "^(127\.0\.0\.1|0\.0\.0\.0|\[::\]|\[::1\]|\*):$1\$"
}

# choose_local_port <VAR> <default>: an earlier choice in .env stays; an install
# from before the choice existed keeps the default its own service holds; a
# new one takes the default when free, else the first free port 10000 above it.
choose_local_port() {
  local var="$1" def="$2" have p
  have="$(grep -E "^${var}=" .env 2>/dev/null | tail -1 | cut -d= -f2 || true)"
  if [[ -n "$have" ]]; then
    printf -v "$var" '%s' "$have"; return 0
  fi
  if [[ -f .env ]] && grep -q '^JWT_SECRET=' .env; then
    printf -v "$var" '%s' "$def"; return 0
  fi
  p="$def"
  if ! local_port_free "$p"; then
    for p in $(seq $((def + 10000)) $((def + 10100))); do
      local_port_free "$p" && break
    done
    warn "Port ${def} is taken on this machine; ${var} uses ${p} instead."
  fi
  printf -v "$var" '%s' "$p"
}

# pods_fit_mesh - whether the pod network's packets fit in the mesh's. They do
# not until flannel is bound to the mesh and the pods started before it replaced.
pods_fit_mesh() {
  local net="${1:-/sys/class/net}"
  [[ "$(cat "$net/cni0/mtu" 2>/dev/null || echo 65535)" -lt "$(cat "$net/$MESH_IFACE/mtu")" ]]
}

# own_edge_running - whether Meshploy's own Caddy and CoreDNS are up, and so are
# what holds 80, 443 and 53.
own_edge_running() {
  [[ "$($CONTAINER_RUNTIME ps -q --filter "name=meshploy[-_](caddy|coredns)" --filter status=running | wc -l)" -eq 2 ]]
}

# port_in_use <port> — returns 0 (true) if the port is bound on any non-loopback address.
# Ignores 127.x.x.x (e.g. systemd-resolved on 127.0.0.53) since Docker can still
# bind the same port on 0.0.0.0 without conflict.
# configure_pod_dns writes the upstream resolver file kubelet hands to pods.
#
# Two problems are solved here, and the second is the one that bites hardest.
#
# On systemd-resolved hosts /etc/resolv.conf names 127.0.0.53, a loopback stub
# that is unreachable from inside a pod network namespace.
#
# More seriously, the host's resolv.conf carries the mesh SEARCH DOMAINS that
# tailscale registers (mesh.<domain>, internal.<domain>). Pods inherit them, and
# with the cluster's ndots:5 every external hostname shorter than five dots is
# tried against those domains FIRST. They answer with a wildcard pointing at the
# gateway, so "binaries.prisma.sh" resolves to the gateway's public address, the
# request lands on the edge proxy, and the caller gets an unrelated page or a
# certificate error instead of a DNS failure. Any workload that fetches anything
# at runtime breaks, silently and confusingly.
#
# So the file is written with nameservers only: no search list to inherit.
# A gateway's disk is for what it runs: a tenth of a small disk goes to journald
# otherwise. One already here is the operator's, and stays. Upgrades do the same.
cap_journal() {
  local conf=/etc/systemd/journald.conf.d/50-meshploy.conf
  [[ -d /etc/systemd && ! -e "$conf" ]] || return 0
  mkdir -p "$(dirname "$conf")"
  printf '# Written by Meshploy: a gateway'"'"'s disk is for what it runs.\n[Journal]\nSystemMaxUse=500M\n' > "$conf"
  systemctl restart systemd-journald 2>/dev/null || true
}

configure_pod_dns() {
  # The gateway path runs as root; a worker joins unprivileged and escalates per
  # command, so writes go through tee rather than a redirect either way.
  local SUDO=""
  [[ ${EUID:-$(id -u)} -ne 0 ]] && SUDO="sudo"

  local src=/etc/resolv.conf
  [[ -f /run/systemd/resolve/resolv.conf ]] && src=/run/systemd/resolve/resolv.conf

  local ns
  ns="$(grep -E '^nameserver' "$src" 2>/dev/null | grep -v '127\.0\.0\.53' || true)"
  [[ -z "$ns" ]] && ns=$'nameserver 8.8.8.8\nnameserver 1.1.1.1'

  $SUDO mkdir -p /etc/rancher/k3s
  printf '%s\noptions ndots:2\n' "$ns" | $SUDO tee /etc/k3s-resolv.conf > /dev/null

  if ! $SUDO grep -q 'resolv-conf' /etc/rancher/k3s/config.yaml 2>/dev/null; then
    printf 'kubelet-arg:\n  - "resolv-conf=/etc/k3s-resolv.conf"\n' \
      | $SUDO tee -a /etc/rancher/k3s/config.yaml > /dev/null
  fi
  success "Pod DNS upstream written to /etc/k3s-resolv.conf (no inherited search domains)"
}

# configure_image_cleanup has kubelet remove, daily, the images no container
# has used for IMAGE_CLEANUP_AFTER (default 24h; "off" leaves kubelet's own
# rule alone). Left alone, a node keeps every image it has ever run until its
# disk is 85% full: each deploy leaves one behind. A running app keeps its
# image, and the registry keeps the last few for a rollback to pull again.
# It also starts kubelet's own cleanup at 80% full rather than 85.
#
# Sets IMAGE_CLEANUP_CHANGED=1 when a file changed, so a running k3s is
# restarted to read it. The thresholds are kubelet flags, in a k3s drop-in.
# The age is a field of kubelet's configuration with no flag (kubelet refuses
# to start when given one as a flag), so it is a kubelet configuration file in
# the directory k3s has kubelet read. It needs Kubernetes 1.30: an earlier
# kubelet refuses the field, so an older release gets the thresholds alone.
IMAGE_CLEANUP_CHANGED=0
configure_image_cleanup() {
  local SUDO=""
  [[ ${EUID:-$(id -u)} -ne 0 ]] && SUDO="sudo"
  local dropin=/etc/rancher/k3s/config.yaml.d/30-image-cleanup.yaml
  local ageconf=/var/lib/rancher/k3s/agent/etc/kubelet.conf.d/30-meshploy-image-cleanup.conf
  local after="${IMAGE_CLEANUP_AFTER:-24h}"

  if [[ "$after" == "off" || "$after" == "0" ]]; then
    local f
    for f in "$dropin" "$ageconf"; do
      if $SUDO test -f "$f"; then
        $SUDO rm -f "$f"
        IMAGE_CLEANUP_CHANGED=1
      fi
    done
    return 0
  fi
  if ! [[ "$after" =~ ^[0-9]+(h|m)$ ]]; then
    warn "IMAGE_CLEANUP_AFTER=${after} is not a duration like 24h; using 24h"
    after=24h
  fi

  # The release this node runs or is about to: the gateway's for a worker.
  local release="${K3S_VERSION:-}"
  [[ -z "$release" ]] && command -v k3s >/dev/null 2>&1 && release="$(k3s --version 2>/dev/null | awk 'NR==1{print $3}')"
  local minor=99
  [[ "$release" =~ ^v1\.([0-9]+)\. ]] && minor="${BASH_REMATCH[1]}"

  keep_file "$dropin" $'kubelet-arg+:\n  - "image-gc-high-threshold=80"\n  - "image-gc-low-threshold=70"\n'
  if [[ "$minor" -ge 30 ]]; then
    keep_file "$ageconf" $'apiVersion: kubelet.config.k8s.io/v1beta1\nkind: KubeletConfiguration\nimageMaximumGCAge: '"${after}"$'\n'
    success "Images no app uses are removed after ${after}"
  else
    if $SUDO test -f "$ageconf"; then
      $SUDO rm -f "$ageconf"
      IMAGE_CLEANUP_CHANGED=1
    fi
    warn "k3s ${release} is older than 1.30: images are cleaned from 80% full, not by age"
  fi
}

# keep_file writes want to path when it holds anything else, and marks the
# image cleanup changed. $SUDO is the caller's.
keep_file() {
  local path="$1" want="$2"
  if [[ "$($SUDO cat "$path" 2>/dev/null)"$'\n' != "$want" ]]; then
    $SUDO mkdir -p "$(dirname "$path")"
    printf '%s' "$want" | $SUDO tee "$path" > /dev/null
    IMAGE_CLEANUP_CHANGED=1
  fi
}

# EDGE_DEFERRED means another platform holds 80 and 443 and keeps them until
# cutover. Set by --beside-edge, or found by existing_edge_detected below.
EDGE_DEFERRED="${EDGE_DEFERRED:-false}"

# existing_edge_detected is true when what holds 80 and 443 is a platform this
# server is being migrated from. Dokploy's Traefik is the one we know by name;
# anything else is a conflict the operator has to decide about.
existing_edge_detected() {
  [[ -d /etc/dokploy ]] || return 1
  docker ps --format '{{.Names}}' 2>/dev/null | grep -q '^dokploy-traefik$' && return 0
  docker service ls --format '{{.Name}}' 2>/dev/null | grep -q 'dokploy-traefik' && return 0
  return 1
}

# lan_ip is this machine's address on its local network: the source of its
# default route, else its first private address on a real interface. Nothing
# when it has neither.
lan_ip() {
  local a
  a="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for (i = 1; i < NF; i++) if ($i == "src") { print $(i + 1); exit }}')"
  if [[ -z "$a" ]]; then
    a="$(ip -4 -o addr show scope global 2>/dev/null \
      | awk '$2 !~ /^(docker|br-|cni|flannel|veth|meshploy|tailscale|podman|virbr)/ { split($4, x, "/"); print x[1]; exit }')"
  fi
  printf '%s' "$a"
}

# public_iface_ip is a public IPv4 address on one of this machine's own
# interfaces, or nothing. A cloud VM behind 1:1 NAT has none, which is why the
# metadata endpoint is asked as well.
public_iface_ip() {
  local a
  for a in $(ip -4 -o addr show scope global 2>/dev/null | awk '{ split($4, x, "/"); print x[1] }'); do
    case "$a" in
      10.*|192.168.*|172.1[6-9].*|172.2[0-9].*|172.3[01].*|169.254.*) ;;
      100.6[4-9].*|100.[7-9][0-9].*|100.1[01][0-9].*|100.12[0-7].*) ;;
      *) printf '%s' "$a"; return ;;
    esac
  done
}

# cloud_metadata_answers reports whether a cloud provider's metadata service
# answers, as it does on every major cloud's VMs and on no home network.
cloud_metadata_answers() {
  curl -s -o /dev/null --max-time 1 http://169.254.169.254/ 2>/dev/null
}

port_in_use() {
  local port="$1"
  if command -v ss &>/dev/null; then
    ss -tlnp 2>/dev/null | grep -v "127\." | grep -q ":${port}[[:space:]]" && return 0
    ss -ulnp 2>/dev/null | grep -v "127\." | grep -q ":${port}[[:space:]]" && return 0
  elif command -v netstat &>/dev/null; then
    netstat -tlnp 2>/dev/null | grep -v "127\." | grep -q ":${port}[[:space:]]" && return 0
  fi
  return 1
}

# ── The mesh ────────────────────────────────────────────────────────────────
# Meshploy runs its mesh on a tailscaled of its own - interface meshploy0, its
# own state, socket and port - built from Tailscale with a small patch so it
# cannot collide with a Tailscale the machine already has, or gets later:
# tailscale0 and the `tailscale` command stay the machine's own
# (apps/cli/internal/mesh, deploy/tailscale). `meshploy mesh ...` drives it.
#
# A machine that joined before this, on the stock tailscale0, keeps it: moving
# a running node to another interface is a step of its own, not an install.
MESH_IFACE="meshploy0"
MESH_CMD=("$MESHPLOY_CLI" mesh)
# Kube-proxy binds published ports to these, so they answer on the mesh and
# nowhere else. Narrower than Tailscale's whole range: a machine's own tailnet
# shares 100.64.0.0/10 and fd7a:115c:a1e0::/48, and its addresses must not get
# the cluster's ports. Headscale hands out addresses from the start of both.
NODEPORT_CIDRS="100.64.0.0/16,fd7a:115c:a1e0::/96"

mesh_detect_legacy() {
  if grep -qs "flannel-iface: tailscale0" /etc/rancher/k3s/config.yaml.d/10-flannel-iface.yaml \
     || grep -qs -- "--flannel-iface=tailscale0" /etc/systemd/system/k3s-agent.service; then
    MESH_IFACE="tailscale0"
    MESH_CMD=(tailscale)
    NODEPORT_CIDRS="100.64.0.0/10,fd7a:115c:a1e0::/48"
    info "This machine joined the mesh on tailscale0 before Meshploy had its own; it stays there."
  fi
}

# ensure_cli fetches the meshploy CLI on a machine that has none - a worker
# installed with curl from the gateway - on the gateway's channel.
ensure_cli() {
  [[ -x "$MESHPLOY_CLI" ]] && return 0
  info "Downloading the meshploy CLI, which installs the mesh…"
  local get="/tmp/meshploy-get.sh"
  curl -fsSL --connect-timeout 15 https://raw.githubusercontent.com/meshploy/meshploy/main/get.sh -o "$get" \
    || die "Could not download get.sh. Check this machine's connection to GitHub and retry."
  if [[ "${MESHPLOY_CHANNEL:-latest}" == "main" ]]; then
    bash "$get" --cli-only --edge || die "The meshploy CLI could not be installed."
  else
    bash "$get" --cli-only || die "The meshploy CLI could not be installed."
  fi
  rm -f "$get"
}

# prepare_sandbox installs gVisor and labels this node for sandboxed projects,
# when asked for with --sandbox. A failure leaves the node as it was, so the
# install goes on and says how to retry.
prepare_sandbox() {
  [[ "${MESHPLOY_SANDBOX:-}" == "true" ]] || return 0
  header "Preparing for sandboxed projects"
  ensure_cli
  if sudo "$MESHPLOY_CLI" install sandbox; then
    success "This node can run sandboxed projects"
  else
    warn "gVisor could not be set up. Retry with: sudo meshploy install sandbox"
  fi
}

# mesh_install puts the mesh daemon in place and starts it, and has k3s start
# after it at boot: flannel binds the mesh interface, which the daemon creates.
mesh_install() {
  if [[ "$MESH_IFACE" == "tailscale0" ]]; then
    if ! command -v tailscale &>/dev/null; then
      info "Downloading and installing Tailscale…"
      curl -fsSL https://tailscale.com/install.sh | sh
    fi
    success "Tailscale: $(tailscale version | head -1)"
    return 0
  fi
  ensure_cli
  "$MESHPLOY_CLI" mesh install ${MESH_FROM:+--from "$MESH_FROM"} \
    || die "Meshploy's mesh could not be installed. Check: journalctl -u meshploy-tailscaled"
  local unit
  for unit in k3s k3s-agent; do
    mkdir -p "/etc/systemd/system/${unit}.service.d"
    printf '[Unit]\nWants=meshploy-tailscaled.service\nAfter=meshploy-tailscaled.service\n' \
      > "/etc/systemd/system/${unit}.service.d/10-meshploy-mesh.conf"
  done
  systemctl daemon-reload
  success "Meshploy's mesh runs on ${MESH_IFACE}, beside any Tailscale of this machine's own"
}

# mesh_ip is this machine's IPv4 address on the mesh, or nothing yet.
mesh_ip() { "${MESH_CMD[@]}" ip -4 2>/dev/null | head -1 || true; }
mesh_detect_legacy

# install_node_exporter_on_mesh <mesh ip> runs node_exporter on this machine's
# mesh address only, where the platform scrapes it: never the public one.
install_node_exporter_on_mesh() {
  header "Installing node_exporter"
  if systemctl is-active --quiet node_exporter 2>/dev/null; then
    success "node_exporter already running — skipping"
  else
    _NE_VERSION="1.8.2"
    _NE_ARCH="$(uname -m)"
    case "$_NE_ARCH" in
      x86_64)  _NE_ARCH="amd64" ;;
      aarch64) _NE_ARCH="arm64" ;;
      *) warn "Unsupported arch '$_NE_ARCH' — skipping node_exporter install"; _NE_ARCH="" ;;
    esac

    if [[ -n "$_NE_ARCH" ]]; then
      _NE_TARBALL="node_exporter-${_NE_VERSION}.linux-${_NE_ARCH}.tar.gz"
      _NE_URL="https://github.com/prometheus/node_exporter/releases/download/v${_NE_VERSION}/${_NE_TARBALL}"
      info "Downloading node_exporter ${_NE_VERSION} (${_NE_ARCH})…"
      curl -fsSL "$_NE_URL" -o "/tmp/${_NE_TARBALL}"
      tar xzf "/tmp/${_NE_TARBALL}" -C /tmp
      sudo install -m 755 "/tmp/node_exporter-${_NE_VERSION}.linux-${_NE_ARCH}/node_exporter" /usr/local/bin/node_exporter
      rm -rf "/tmp/node_exporter-${_NE_VERSION}.linux-${_NE_ARCH}" "/tmp/${_NE_TARBALL}"

      sudo tee /etc/systemd/system/node_exporter.service > /dev/null <<NEUNIT
[Unit]
Description=Prometheus node_exporter
After=network.target

[Service]
Type=simple
ExecStart=/usr/local/bin/node_exporter --web.listen-address=${1}:9100
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
NEUNIT

      sudo systemctl daemon-reload
      sudo systemctl enable --now node_exporter
      success "node_exporter running on ${1}:9100"
    fi
  fi
}

# ── Banner ────────────────────────────────────────────────────────────────────
# Tolerated: `clear` fails when there is no terminal to clear - an install run
# over ssh without a tty, or from a script - and under `set -e` that ended the
# installer before it had printed a single line.
clear 2>/dev/null || true
echo -e "${BOLD}${BLUE}"
cat <<'EOF'
  __  __           _     ____  _
 |  \/  | ___  ___| |__ |  _ \| | ___  _   _
 | |\/| |/ _ \/ __| '_ \| |_) | |/ _ \| | | |
 | |  | |  __/\__ \ | | |  __/| | (_) | |_| |
 |_|  |_|\___||___/_| |_|_|   |_|\___/ \__, |
                                         |___/
EOF
echo -e "${RESET}"
echo -e "  ${BOLD}One mesh. Any server. PaaS simplicity.${RESET}"
echo -e "  Installation script — version $(cat /opt/meshploy/VERSION 2>/dev/null || echo "0.1")"
hr

# ── Prerequisites ─────────────────────────────────────────────────────────────
header "Checking prerequisites"

OS="$(uname -s)"
[[ "$OS" != "Linux" ]] && die "This script requires Linux."

# systemd
if ! command -v systemctl &>/dev/null || ! systemctl status &>/dev/null 2>&1; then
  die "systemd is required. Alpine and other non-systemd distros are not supported."
fi
success "systemd is running"

# Disk space (5 GB minimum on /)
_DISK_AVAIL_GB=$(df --output=avail -BG / 2>/dev/null | tail -1 | tr -d 'G ')
if [[ -n "$_DISK_AVAIL_GB" && "$_DISK_AVAIL_GB" -lt 5 ]]; then
  die "Insufficient disk space: ${_DISK_AVAIL_GB} GB free on /. At least 5 GB is required (images + k3s + data)."
fi
success "Disk space: ${_DISK_AVAIL_GB:-?} GB free on /"

# ── Container runtime detection ──────────────────────────────────────────────
# Supports Docker (preferred) and Podman. CRI-O is a k8s-level runtime and is
# not applicable here — the platform services run via Compose, not k8s.
CONTAINER_RUNTIME=""
COMPOSE_CMD=""

if command -v docker &>/dev/null && ! docker --version 2>/dev/null | grep -qi "podman"; then
  # Real Docker (not podman-docker shim)
  if ! docker compose version &>/dev/null 2>&1; then
    die "Docker found but Compose v2 plugin missing. Meshploy needs Docker Engine ≥ 24 with it.
     If an earlier run was interrupted while installing Docker, finish that and re-run:
       sudo dpkg --configure -a    # Debian and Ubuntu only
       curl -fsSL https://get.docker.com | sudo sh
       sudo systemctl enable --now docker
     If Docker came from your distribution, add its Compose v2 package instead."
  fi
  CONTAINER_RUNTIME="docker"
  COMPOSE_CMD="docker compose"
  success "Docker $(docker --version | awk '{print $3}' | tr -d ',') + Compose $(docker compose version --short)"

elif command -v podman &>/dev/null; then
  # Podman — must be rootful (running as root/sudo) for host-gateway and port binding
  if ! podman compose version &>/dev/null 2>&1; then
    warn "Podman found but 'podman compose' is not available."
    warn "Install podman-compose: pip3 install podman-compose  OR  dnf/apt install podman-compose"
    if ! ask_yn "Continue anyway? (compose commands will fail until podman-compose is installed)"; then
      die "Aborted."
    fi
  fi
  CONTAINER_RUNTIME="podman"
  COMPOSE_CMD="podman compose"
  success "Podman $(podman --version | awk '{print $3}')"

else
  warn "Neither Docker nor Podman found."
  echo -e "  ${CYAN}1)${RESET} Install Docker (recommended)"
  echo -e "  ${CYAN}2)${RESET} Install Podman"
  RUNTIME_CHOICE="1"
  ask RUNTIME_CHOICE "Choose runtime [1/2]" "1"

  if [[ "$RUNTIME_CHOICE" == "1" ]]; then
    info "Installing Docker…"
    curl -fsSL https://get.docker.com | sh
    systemctl enable --now docker
    CONTAINER_RUNTIME="docker"
    COMPOSE_CMD="docker compose"
    success "Docker installed"
  elif [[ "$RUNTIME_CHOICE" == "2" ]]; then
    info "Installing Podman…"
    if command -v dnf &>/dev/null;       then dnf install -y podman podman-compose
    elif command -v apt-get &>/dev/null; then apt-get install -y podman podman-compose
    elif command -v zypper &>/dev/null;  then zypper install -y podman python3-podman-compose
    elif command -v pacman &>/dev/null;  then pacman -Sy --noconfirm podman python-podman-compose
    else die "Cannot auto-install Podman — package manager not recognised. Install manually then re-run."; fi
    CONTAINER_RUNTIME="podman"
    COMPOSE_CMD="podman compose"
    success "Podman installed"
  else
    die "Invalid selection '${RUNTIME_CHOICE}'. Enter 1 (Docker) or 2 (Podman)."
  fi
fi

# ── Host gateway IP detection ────────────────────────────────────────────────
# Maps host.meshploy.internal inside containers → host's bridge gateway IP so
# the API container can reach k3s on port 6443.
#
# Docker: bridge gateway from the docker0 network (typically 172.17.0.1)
# Podman: bridge gateway from the default podman network (typically 10.88.0.1)
#
# NOTE: ip route show default gives the internet-facing gateway — that is
# deliberately NOT used here.
HOST_GATEWAY_IP=""
if [[ "$CONTAINER_RUNTIME" == "docker" ]]; then
  # Pulling a tiny image forces Docker to initialise the bridge network on a
  # fresh install before we inspect it.
  docker pull hello-world &>/dev/null || true
  HOST_GATEWAY_IP=$(docker network inspect bridge \
    --format '{{range .IPAM.Config}}{{.Gateway}}{{end}}' 2>/dev/null || true)
elif [[ "$CONTAINER_RUNTIME" == "podman" ]]; then
  # Force Podman to initialise its default network on a fresh install.
  podman pull hello-world &>/dev/null || true
  HOST_GATEWAY_IP=$(podman network inspect podman \
    --format '{{range .Subnets}}{{.Gateway}}{{end}}' 2>/dev/null || true)
else
  die "Unsupported container runtime: '${CONTAINER_RUNTIME}'. Expected 'docker' or 'podman'."
fi
[[ -z "$HOST_GATEWAY_IP" ]] && die "Could not detect container bridge gateway IP. Start ${CONTAINER_RUNTIME} first, then retry. For Docker: sudo systemctl enable --now docker"
success "Host gateway IP (${CONTAINER_RUNTIME} bridge): ${BOLD}${HOST_GATEWAY_IP}${RESET}"

cd "$SCRIPT_DIR"

# join_mesh joins this machine to the platform's Headscale (HEADSCALE_URL,
# PREAUTH_KEY) as NODE_HOSTNAME and waits for its address, MESH_IP_ASSIGNED.
join_mesh() {
  header "Joining the Meshploy mesh"
  # A rerun on the mesh its token provisioned stays on it: the key that
  # joined it is spent, and the token does not mint another.
  # The mesh install may have just restarted the daemon, so its address can
  # take a moment to come back.
  if [[ -n "${MESH_JOINED:-}" ]]; then
    MESH_IP_ASSIGNED=""
    for _i in $(seq 1 30); do
      MESH_IP_ASSIGNED="$(mesh_ip)"
      [[ -n "$MESH_IP_ASSIGNED" ]] && break
      sleep 1
    done
    [[ -n "$MESH_IP_ASSIGNED" ]] || die "This machine left the mesh its token provisioned. Mint a new token and run again."
    success "Already on the mesh as '${NODE_HOSTNAME}' — mesh IP: ${BOLD}${MESH_IP_ASSIGNED}${RESET}"
    return
  fi
  info "Connecting to ${HEADSCALE_URL}…"

  # Warn if already connected to a *different* login server so the user can decide
  # whether to switch. --force-reauth is always passed unconditionally below because
  # tailscale refuses to re-authenticate with an authkey without it, even when the
  # login server hasn't changed.
  # Only the stock tailscale0 can be on another network already: Meshploy's own
  # daemon is this mesh's alone, and a Tailscale of the machine's own is left
  # where it is.
  EXISTING_URL=""
  if [[ "$MESH_IFACE" == "tailscale0" ]]; then
    EXISTING_URL="$(tailscale status --json 2>/dev/null | grep -m1 '"LoginServerURL"' | cut -d'"' -f4 || true)"
  fi
  if [[ -n "$EXISTING_URL" && "$EXISTING_URL" != "$HEADSCALE_URL" ]]; then
    warn "This node is connected to a different network: ${EXISTING_URL}"
    warn "Switching to ${HEADSCALE_URL} — it will disconnect from the current network."
    warn "To rejoin it later: tailscale up --login-server=${EXISTING_URL} --force-reauth"
    echo
    if ! ask_yn "Switch networks and join the Meshploy mesh?"; then
      die "Aborted — node not joined to mesh."
    fi
  fi

  # --force-reauth re-authenticates silently with the authkey (no browser).
  # --reset clears any pre-existing non-default settings (e.g. exit-node,
  # shields-up) that would cause tailscale to reject the up command.
  sudo "${MESH_CMD[@]}" up \
    --login-server="$HEADSCALE_URL" \
    --authkey="$PREAUTH_KEY" \
    --hostname="$NODE_HOSTNAME" \
    --accept-routes \
    --force-reauth \
    --reset \
    || die "Joining the mesh failed. Check: sudo ${MESH_CMD[*]} status"

  # Wait up to 15 s for the WireGuard IP to be assigned.
  MESH_IP_ASSIGNED=""
  for _i in $(seq 1 15); do
    MESH_IP_ASSIGNED="$(mesh_ip)"
    [[ -n "$MESH_IP_ASSIGNED" ]] && break
    sleep 1
  done
  if [[ -z "$MESH_IP_ASSIGNED" ]]; then
    die "No mesh IP assigned after 15 s. Check: sudo ${MESH_CMD[*]} status"
  fi
  success "Joined mesh as '${NODE_HOSTNAME}' — mesh IP: ${BOLD}${MESH_IP_ASSIGNED}${RESET}"
}

# provision_with_token asks the platform, with the provisioning token, for what
# this machine needs to reach the mesh, and what it is: a token minted for the
# cluster's server and its agent makes it the edge, any other a worker.
#
# Only the mesh credentials come back here. The k3s join token is asked for
# later, from inside the mesh, where this machine has had to prove it got
# there - so a token that leaks costs an unknown peer on the mesh and not the
# cluster's own key.
#
# The platform answers a token once, so the answer is kept, without its mesh
# key, in PROVISION_STATE (root only). A rerun with the same token on a machine
# that reached the mesh with it carries on from the kept answer: registration
# is what spends the token, and it may be the step that failed.
PROVISION_STATE=/var/lib/meshploy/provisioned.json
provision_with_token() {
  [[ -n "$MESHPLOY_API_BASE" ]] || die "A provisioning token needs the gateway's address: pass --api=https://api.<your-domain>"
  _TOKEN_SUM="$(printf '%s' "$PROVISION_TOKEN" | sha256sum | cut -d' ' -f1)"
  _PROV=""
  MESH_JOINED=""
  if sudo test -f "$PROVISION_STATE"; then
    _SAVED="$(sudo cat "$PROVISION_STATE")"
    _SAVED_SUM="$(echo "$_SAVED" | python3 -c "import sys,json; print(json.load(sys.stdin).get('token_sha256',''))" 2>/dev/null || true)"
    _SAVED_API="$(echo "$_SAVED" | python3 -c "import sys,json; print(json.load(sys.stdin).get('api_mesh_url',''))" 2>/dev/null || true)"
    # On the mesh it was given, the platform's API answers at its mesh address.
    if [[ "$_SAVED_SUM" == "$_TOKEN_SUM" && -n "$_SAVED_API" && -n "$(mesh_ip)" ]] \
      && curl -s --max-time 5 -o /dev/null "${_SAVED_API}/health"; then
      _PROV="$_SAVED"
      MESH_JOINED=1
      info "This machine is on the mesh this token provisioned: carrying on from there"
    fi
  fi
  if [[ -z "$_PROV" ]]; then
    info "Asking ${MESHPLOY_API_BASE} for this machine's mesh credentials…"
    _PROV="$(curl -s --max-time 20 \
      -X POST "${MESHPLOY_API_BASE}/api/v1/nodes/provision" \
      -H "Content-Type: application/json" \
      -d "{\"token\":\"${PROVISION_TOKEN}\"}" 2>&1 || true)"
  fi

  HEADSCALE_URL="$(echo "$_PROV" | python3 -c "import sys,json; print(json.load(sys.stdin).get('headscale_url',''))" 2>/dev/null || true)"
  PREAUTH_KEY="$(echo "$_PROV" | python3 -c "import sys,json; print(json.load(sys.stdin).get('preauth_key',''))" 2>/dev/null || true)"
  _PROV_API="$(echo "$_PROV" | python3 -c "import sys,json; print(json.load(sys.stdin).get('api_mesh_url',''))" 2>/dev/null || true)"
  _PROV_ROLE="$(echo "$_PROV" | python3 -c "import sys,json; print(json.load(sys.stdin).get('mesh_role',''))" 2>/dev/null || true)"

  if [[ -z "$HEADSCALE_URL" || ( -z "$PREAUTH_KEY" && -z "$MESH_JOINED" ) ]]; then
    # The API answers the same 401 for every bad token on purpose, so there is
    # nothing more specific to report than what it said.
    die "The gateway refused this provisioning token. Response: ${_PROV:-<no response>}"
  fi
  if [[ -z "$MESH_JOINED" ]]; then
    sudo mkdir -p "$(dirname "$PROVISION_STATE")"
    echo "$_PROV" | _TOKEN_SUM="$_TOKEN_SUM" python3 -c "import sys,json,os; d=json.load(sys.stdin); d.pop('preauth_key',None); d['token_sha256']=os.environ['_TOKEN_SUM']; print(json.dumps(d))" \
      | sudo sh -c "umask 077; cat > '$PROVISION_STATE'"
  fi
  MESHPLOY_TOKEN="$PROVISION_TOKEN"
  [[ -n "$_PROV_API" ]]  && MESHPLOY_API_URL="$_PROV_API"
  [[ -n "$_PROV_ROLE" ]] && NODE_ROLE_FLAG="${NODE_ROLE_FLAG:-$_PROV_ROLE}"
  _PROV_EDGE="$(echo "$_PROV" | python3 -c "import sys,json; print('yes' if json.load(sys.stdin).get('cluster_agent') else '')" 2>/dev/null || true)"
  if [[ -n "$_PROV_EDGE" ]]; then
    NODE_TYPE="edge"
    success "Provisioned: mesh at ${HEADSCALE_URL}, installing as the cluster's edge"
  else
    success "Provisioned: mesh at ${HEADSCALE_URL}, joining as ${_PROV_ROLE:-workload_builder}"
  fi
}

[[ -n "$PROVISION_TOKEN" ]] && provision_with_token

# ── Node type ─────────────────────────────────────────────────────────────────
header "Node type"
echo
echo -e "  ${BOLD}1)${RESET} Master  — runs the Meshploy control plane, DNS, proxy, and Headscale"
echo -e "  ${BOLD}2)${RESET} Worker  — joins an existing Meshploy mesh as a compute node"
echo
if $AUTO_MODE && [[ -n "${NODE_TYPE:-}" ]]; then
  case "$NODE_TYPE" in
    1|master|Master) NODE_TYPE="master" ;;
    2|worker|Worker) NODE_TYPE="worker" ;;
    edge) [[ -n "$PROVISION_TOKEN" ]] || die "An edge installs with a provisioning token made for it: pass --token=mprov-..."
          NODE_TYPE="edge" ;;
    *) die "Auto mode: NODE_TYPE must be 'master' or 'worker', got: '$NODE_TYPE'" ;;
  esac
  info "Auto: node type → $NODE_TYPE"
else
  printf "  ${BOLD}Select node type${RESET} [1/2]: "
  read -r NODE_TYPE
  case "$NODE_TYPE" in
    1|master|Master) NODE_TYPE="master" ;;
    2|worker|Worker) NODE_TYPE="worker" ;;
    *) die "Invalid selection. Enter 1 (master) or 2 (worker)." ;;
  esac
fi
success "Node type: ${BOLD}$NODE_TYPE${RESET}"

# =============================================================================
#  MASTER
# =============================================================================
if [[ "$NODE_TYPE" == "master" ]]; then

  header "Master configuration"

  # ── With a domain, or on this network only? ────────────────────────────────
  # Flags decide first, then what a previous install recorded; only an
  # interactive install with neither is asked. What the machine looks like
  # picks the default answer, never the answer: a cloud VM can have only a
  # private interface address, and a server with no domain may want local.
  LOCAL_INSTALL=false
  _PREV_MODE="$(read_env DNS_MODE)"
  if [[ "$DNS_MODE_FLAG" == "local" ]]; then
    LOCAL_INSTALL=true
  elif [[ -n "$DOMAIN_FLAG" || -n "$DNS_MODE_FLAG" ]]; then
    LOCAL_INSTALL=false
  elif [[ -n "$_PREV_MODE" ]]; then
    [[ "$_PREV_MODE" == "local" ]] && LOCAL_INSTALL=true
  elif ! $AUTO_MODE; then
    _SEEN_PUBLIC="$(public_iface_ip)"
    _SEEN_LAN="$(lan_ip)"
    _HAS_DOMAIN_DEFAULT="n"
    if [[ -n "$_SEEN_PUBLIC" ]]; then
      _SEEN="a public address on this machine (${_SEEN_PUBLIC}), as a server has"
      _HAS_DOMAIN_DEFAULT="y"
    elif cloud_metadata_answers; then
      _SEEN="a cloud provider's metadata service, so this looks like a cloud server"
      _HAS_DOMAIN_DEFAULT="y"
    else
      _SEEN="only private addresses (${_SEEN_LAN:-none}), as a computer at home or in an office has"
    fi
    echo
    echo -e "  Meshploy runs either with a ${BOLD}domain${RESET} you own, reachable from the internet,"
    echo -e "  or on ${BOLD}this network only${RESET}, at this machine's address, with no domain."
    echo -e "  A domain can be added later either way."
    info "Seen: ${_SEEN}."
    if ask_yn "Do you have a domain to use for this?" "$_HAS_DOMAIN_DEFAULT"; then
      LOCAL_INSTALL=false
    else
      LOCAL_INSTALL=true
    fi
  fi

  if $LOCAL_INSTALL; then
    DNS_MODE="local"
    PUBLIC_IP=""
    # Looked up on every run, not kept from the last: a machine whose address
    # changed (a new DHCP lease, another network) is served where it is now.
    _WAS_LAN_IP="$(read_env LAN_IP)"
    LAN_IP="${LAN_IP:-$(lan_ip)}"
    LAN_IP="${LAN_IP:-$_WAS_LAN_IP}"
    if [[ -n "$_WAS_LAN_IP" && "$_WAS_LAN_IP" != "$LAN_IP" ]]; then
      warn "This machine's network address changed from ${_WAS_LAN_IP} to ${LAN_IP}."
      warn "Machines that joined through the old address rejoin through the new one."
    fi
    [[ -n "$LAN_IP" ]] || die "No address on a local network was found. Set LAN_IP to this machine's address and re-run."
    _HOST="$(hostname -s 2>/dev/null | tr '[:upper:]' '[:lower:]' | tr -c 'a-z0-9-' '-' | sed 's/^-*//; s/-*$//')"
    _HOST="${_HOST:-meshploy}"
    LAN_NAME="${LAN_NAME:-$(read_env LAN_NAME)}"
    LAN_NAME="${LAN_NAME:-${_HOST}.local}"
    LAN_HEADSCALE_PORT="${LAN_HEADSCALE_PORT:-$(read_env LAN_HEADSCALE_PORT)}"
    LAN_HEADSCALE_PORT="${LAN_HEADSCALE_PORT:-8443}"
    # The local domain names the platform and apps on the mesh. .internal is
    # reserved for private use, so it never collides with a real one.
    DOMAIN="$(read_env DOMAIN)"
    [[ "$_PREV_MODE" == "local" && -n "$DOMAIN" ]] || DOMAIN="${_HOST}.internal"
    success "Installing on this network only: ${BOLD}https://${LAN_IP}${RESET} (also ${LAN_NAME})"
    _ALSO_PUBLIC="$(public_iface_ip)"
    if [[ -n "$_ALSO_PUBLIC" ]]; then
      warn "This machine also has a public address (${_ALSO_PUBLIC}). A local install"
      warn "listens on ${LAN_IP} and the mesh only, never there."
    fi
  elif [[ -n "$DOMAIN_FLAG" ]]; then
    DOMAIN="$DOMAIN_FLAG"
  fi

  # ── Port availability ────────────────────────────────────────────────────────
  # On reinstall our own containers may already hold these ports — skip the check.
  if ! $REINSTALL && ! own_edge_running; then
    _PORT_OK=true
    _PORTS="80 443 53"
    # A local install answers DNS on the mesh only, so a resolver on 53 is no
    # conflict; Headscale takes a port of its own on the LAN.
    $LOCAL_INSTALL && _PORTS="80 443 ${LAN_HEADSCALE_PORT}"
    for _port in $_PORTS; do
      if port_in_use "$_port"; then
        _holder=$(ss -tlnp 2>/dev/null | grep -v "127\." | grep ":${_port}[[:space:]]" \
          | grep -oP '"[^"]+"' | head -1 || echo "unknown process")
        warn "Port ${_port} is already in use by ${_holder}."
        [[ "$_port" == "53" ]] && warn "  Tip: if this is systemd-resolved, run: systemctl stop systemd-resolved && systemctl disable systemd-resolved"
        _PORT_OK=false
      else
        success "Port ${_port}: free"
      fi
    done
    if ! $_PORT_OK; then
      # A server being migrated is the one case where this is expected: the
      # platform being replaced still holds 80 and 443, and has to keep them
      # until cutover. Meshploy installs beside it and starts its own edge
      # later, so the conflict is the plan rather than a mistake.
      if [[ "$EDGE_DEFERRED" == "true" ]] || existing_edge_detected; then
        EDGE_DEFERRED=true
        info "Another platform holds 80 and 443. Installing beside it: Meshploy's edge stays down until cutover."
      else
        ask_yn "Ports are in use — continue anyway?" "n" || die "Free the conflicting ports and re-run."
      fi
    fi
  fi

  # ── Open required public firewall ports ──────────────────────────────────────
  # What is found here is also recorded into .env as FIREWALL_STATE, because the
  # API container mounts four read-only files and has no Docker socket -- it
  # cannot look at the host firewall itself. This is the only point in the system
  # that can observe it, and the console's exposure notice depends on the answer.
  #
  # Managing the operator's firewall is deliberately out of scope: a cloud
  # security group or an upstream appliance is invisible from here, so the
  # console reports what was seen and lets the operator dismiss it.
  if command -v ufw &>/dev/null && ufw status 2>/dev/null | grep -q "Status: active"; then
    _FW_PORTS="80/tcp 443/tcp 53/tcp 53/udp 3478/udp"
    # A local install also answers mDNS, for its .local name and its announcement.
    $LOCAL_INSTALL && _FW_PORTS="80/tcp 443/tcp ${LAN_HEADSCALE_PORT}/tcp 3478/udp 5353/udp"
    for _p in $_FW_PORTS; do
      ufw status | grep -q "^${_p%%/*}[[:space:]]\|^${_p}[[:space:]]" || \
        ufw allow "$_p" comment "Meshploy" >/dev/null 2>&1
    done
    FIREWALL_STATE="ufw"
    success "UFW: ${_FW_PORTS// /, } opened"
  elif command -v firewall-cmd &>/dev/null && firewall-cmd --state 2>/dev/null | grep -q "running"; then
    firewall-cmd --permanent --add-service=http  >/dev/null 2>&1 || true
    firewall-cmd --permanent --add-service=https >/dev/null 2>&1 || true
    firewall-cmd --permanent --add-service=dns   >/dev/null 2>&1 || true
    firewall-cmd --permanent --add-port=3478/udp >/dev/null 2>&1 || true
    if $LOCAL_INSTALL; then
      firewall-cmd --permanent --add-port="${LAN_HEADSCALE_PORT}/tcp" >/dev/null 2>&1 || true
      firewall-cmd --permanent --add-service=mdns >/dev/null 2>&1 || true
    fi
    firewall-cmd --reload >/dev/null 2>&1
    FIREWALL_STATE="firewalld"
    success "firewalld: http, https, dns, 3478/udp opened"
  else
    FIREWALL_STATE="none"
    info "No active firewall detected — skipping public port rules."
    info "Meshploy will show what this leaves reachable in the dashboard."
  fi
  FIREWALL_CHECKED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

  # A local install has no domain to ask for, no public address and no DNS
  # to arrange: everything below is for a server with a domain.
  if ! $LOCAL_INSTALL; then
    # Auto-detect public IP
    DETECTED_IP="$(curl -4 -fsSL https://ifconfig.me 2>/dev/null || echo "")"

    # ── Terminal, or browser? ───────────────────────────────────────────────────
    # The two questions that follow are the ones most often answered wrongly, and
    # a terminal cannot tell you that you got them wrong -- it finds out minutes
    # later, after the answers are already baked into generated config.
    #
    # `meshploy setup serve` asks the same questions on a page that can check DNS
    # live and re-check after a fix, then re-enters this script with --auto. So
    # both paths run the same installer; only the asking differs.
    #
    # Defaults to staying here: pressing Enter must behave as it always has.
    if ! $AUTO_MODE && [[ -z "$DOMAIN_FLAG" && -x "$MESHPLOY_CLI" ]]; then
      echo
      echo -e "  ${BOLD}Where would you like to answer the setup questions?${RESET}"
      echo -e "    • ${BOLD}Here${RESET} — the prompts you already know."
      echo -e "    • ${BOLD}In a browser${RESET} — same questions, but it checks your DNS as"
      echo -e "      you go and shows the exact records to add. Needs port"
      echo -e "      ${CYAN}9000${RESET} reachable from wherever your browser is."
      echo
      if ask_yn "Continue setup in a browser?" "n"; then
        # The token gates the installer page. Reuse an existing one so an operator
        # part-way through setup is not handed a second token that invalidates the
        # first. Appended, never written over: .env may already hold a previous
        # install's configuration. Created private: it holds the setup token now
        # and every secret of the install later.
        touch .env && chmod 600 .env
        if [[ -f .env ]] && grep -q '^SETUP_TOKEN=' .env; then
          SETUP_TOKEN="$(grep -E '^SETUP_TOKEN=' .env | tail -1 | cut -d= -f2-)"
        else
          SETUP_TOKEN="ms_$(openssl rand -hex 16)"
          printf 'SETUP_TOKEN=%s\n' "$SETUP_TOKEN" >> .env
        fi
        grep -q '^PUBLIC_IP=' .env 2>/dev/null || printf 'PUBLIC_IP=%s\n' "$DETECTED_IP" >> .env

        echo
        hr
        echo -e "  ${BOLD}Setup token${RESET} — needed to open the page:"
        echo -e "       ${BOLD}${CYAN}${SETUP_TOKEN}${RESET}"
        hr
        # exec, not call: the page re-runs this script with --auto once it has the
        # answers, and two installers in one process tree would be one too many.
        exec "$MESHPLOY_CLI" setup serve --public-ip "$DETECTED_IP"
      fi
    fi

    [[ -n "$DOMAIN_FLAG" ]] || ask DOMAIN "Base domain (e.g. meshploy.example.com)"
    ask PUBLIC_IP    "Public IP of this server" "$DETECTED_IP"

    # ── DNS mode: NS delegation (wildcard DNS-01) vs self-managed (on-demand TLS) ─
    # Default path delegates ${DOMAIN} to the built-in CoreDNS via an NS record,
    # yielding one wildcard cert for *.${DOMAIN} through DNS-01. Some providers
    # (e.g. Hostinger) can't delegate a subdomain by NS at all — for them we offer
    # on-demand TLS: the user adds a wildcard A record and Caddy issues a cert per
    # hostname on first request. DNS_MODE flows into .env and the Caddy config.
    # Precedence: --dns-mode, then the mode recorded by a previous install, then
    # probe and (interactively) offer the choice.
    #
    # Honouring the recorded mode matters: a re-run of a working self-managed
    # install would otherwise find no NS delegation, fall into the prompt, and on
    # a bare Enter take the default and restore the delegation Caddyfile --
    # breaking TLS on a gateway that was serving fine.
    CF_TOKEN=""
    DNS_MODE_PREV=""
    if [[ -f .env ]]; then
      DNS_MODE_PREV="$(grep -E '^DNS_MODE=' .env 2>/dev/null | tail -1 | cut -d= -f2- || true)"
    fi
    DNS_MODE="${DNS_MODE_FLAG:-${DNS_MODE_PREV:-${DNS_MODE:-delegation}}}"

    if [[ -n "$DNS_MODE_FLAG" ]]; then
      info "DNS mode set by --dns-mode: ${BOLD}${DNS_MODE}${RESET}"
    elif [[ -n "$DNS_MODE_PREV" ]]; then
      info "Keeping the DNS mode this server was installed with: ${BOLD}${DNS_MODE}${RESET}"
      info "Override with ${BOLD}--dns-mode=delegation${RESET} or ${BOLD}--dns-mode=ondemand${RESET}."
    elif ! $AUTO_MODE; then
      info "Checking NS delegation for ${DOMAIN}…"
      _NS_RESULT=""
      _NS_RESULT="$(ns_lookup "${DOMAIN}" | head -1 || true)"

      # Not offered beside another platform's edge: it still serves this
      # server's names, and the wildcard would send it every other one too.
      _CF_OFFERED=false
      if [[ -x "$MESHPLOY_CLI" && "$EDGE_DEFERRED" != "true" ]]; then _CF_OFFERED=true; fi
      _ON_CLOUDFLARE=false
      if on_cloudflare "$DOMAIN"; then
        _ON_CLOUDFLARE=true
        # Cloudflare's own nameservers, when the domain is a whole zone there:
        # no delegation to this server.
        _NS_RESULT=""
      fi
      if $_ON_CLOUDFLARE && $_CF_OFFERED; then
        success "${DOMAIN} is on Cloudflare."
        echo -e "  With an API token, Meshploy adds the DNS records itself and gets one"
        echo -e "  certificate for ${CYAN}*.${DOMAIN}${RESET}."
        if ask_yn "Connect Cloudflare?" && connect_cloudflare; then
          DNS_MODE="ondemand"
        fi
      fi

      if [[ -n "$CF_TOKEN" ]]; then
        : # connected above
      elif [[ -n "$_NS_RESULT" ]]; then
        success "NS delegation found for ${DOMAIN} → ${_NS_RESULT}"
        DNS_MODE="delegation"
      else
        $_ON_CLOUDFLARE || warn "NS delegation for '${DOMAIN}' isn't visible at 8.8.8.8 yet."
        echo
        echo -e "  Your registrar may not have propagated the NS record — or may not"
        echo -e "  support delegating a subdomain by NS at all (e.g. Hostinger)."
        echo -e "  Choose how Meshploy should obtain TLS certificates:"
        echo
        echo -e "  ${BOLD}1) Keep NS delegation${RESET}  (recommended where your provider supports it)"
        echo -e "       • One wildcard certificate for ${CYAN}*.${DOMAIN}${RESET} via DNS-01."
        echo -e "       • Add ${BOLD}two records${RESET} where ${BOLD}${DOMAIN}${RESET}'s parent zone is hosted:"
        echo -e "             ${CYAN}ns1.${DOMAIN}${RESET}   A    ${CYAN}${PUBLIC_IP}${RESET}"
        echo -e "             ${CYAN}${DOMAIN}${RESET}       NS   ${CYAN}ns1.${DOMAIN}${RESET}"
        echo -e "         The A record first: an NS record names a nameserver, so that"
        echo -e "         name has to resolve before the delegation means anything."
        echo -e "       • Certificates complete automatically once NS propagates"
        echo -e "         (minutes to a few hours)."
        echo
        echo -e "  ${BOLD}2) Manage your own DNS${RESET}  (works on any provider, including Hostinger)"
        echo -e "       • No NS delegation. Caddy issues a certificate ${BOLD}per hostname${RESET}"
        echo -e "         on first request (on-demand TLS)."
        echo -e "       • Add a ${BOLD}wildcard A record${RESET} at your DNS provider:"
        echo -e "             ${CYAN}*.${DOMAIN}${RESET}   A   ${PUBLIC_IP}"
        echo -e "             ${CYAN}${DOMAIN}${RESET}     A   ${PUBLIC_IP}"
        echo -e "       • Trade-off: a cert per subdomain instead of a single wildcard."
        echo
        _DNS_CHOICES="2"
        if $_CF_OFFERED; then
          _DNS_CHOICES="2/3"
          echo -e "  ${BOLD}3) Connect Cloudflare${RESET}  (for a domain whose DNS is on Cloudflare)"
          echo -e "       • Meshploy adds the records itself, with an API token you create."
          echo -e "       • One wildcard certificate for ${CYAN}*.${DOMAIN}${RESET}."
          echo
        fi
        while true; do
          printf "  ${BOLD}Select DNS mode${RESET} [${BOLD}1${RESET}/${_DNS_CHOICES}]: "
          read -r _DNS_CHOICE
          case "${_DNS_CHOICE:-1}" in
            1) DNS_MODE="delegation"
               warn "Keeping NS delegation — TLS completes once the NS record propagates."
               break ;;
            2) DNS_MODE="ondemand"
               success "On-demand TLS selected. Ensure the wildcard A record above is in place."
               break ;;
            3) if ! $_CF_OFFERED; then
                 warn "Please enter 1 or 2."
               elif connect_cloudflare; then
                 DNS_MODE="ondemand"
                 break
               fi ;;
            *) warn "Please enter one of 1/${_DNS_CHOICES}." ;;
          esac
        done
      fi
    fi
  fi

  ask MESH_IP      "WireGuard mesh IP for this node" "100.64.0.1"
  # Secrets already in .env are kept. Only what is missing is generated.
  #
  # Minting new ones on a re-run is not a fresh start, it is a broken server,
  # and every one of these breaks it differently:
  #
  #   POSTGRES_PASSWORD — the Postgres volume still holds the old one, so the
  #     API can no longer log in to its own database.
  #   ENCRYPTION_KEY    — every EncryptedString becomes unreadable: git tokens,
  #     registry and storage credentials, the Headscale pre-auth key.
  #   JWT_SECRET        — everyone is signed out. Mild beside the other two.
  #
  # This path is reached on purpose, not only by accident: `meshploy setup
  # serve` re-enters this script with --auto to change a domain.
  POSTGRES_PASSWORD="$(read_env POSTGRES_PASSWORD)"
  JWT_SECRET="$(read_env JWT_SECRET)"
  ENCRYPTION_KEY="$(read_env ENCRYPTION_KEY)"

  if [[ -n "$POSTGRES_PASSWORD" ]]; then
    info "Keeping the Postgres password already in .env"
  else
    ask_optional POSTGRES_PASSWORD "Postgres password (or press enter to auto-generate)"
    if [[ -z "$POSTGRES_PASSWORD" ]]; then
      POSTGRES_PASSWORD="$(openssl rand -hex 16)"
      info "Generated the Postgres password (saved in ${SCRIPT_DIR}/.env)"
    fi
  fi

  [[ -n "$JWT_SECRET" ]]     || JWT_SECRET="$(openssl rand -hex 32)"
  # 32 hex chars = 16 bytes, stored as a 32 character string
  [[ -n "$ENCRYPTION_KEY" ]] || ENCRYPTION_KEY="$(openssl rand -hex 16)"
  # The first account registered on a server becomes its owner, so claiming one
  # has to require something only whoever ran this installer has seen. Reused on
  # a re-install so an operator midway through setup is not handed a new token.
  if [[ -f .env ]] && grep -q '^SETUP_TOKEN=' .env; then
    SETUP_TOKEN="$(grep -E '^SETUP_TOKEN=' .env | tail -1 | cut -d= -f2-)"
  else
    SETUP_TOKEN="ms_$(openssl rand -hex 16)"
  fi
  if [[ -n "$(read_env JWT_SECRET)" ]]; then
    info "Keeping the JWT and encryption keys already in .env."
  else
    info "Auto-generated JWT_SECRET and ENCRYPTION_KEY."
  fi

  # Where the platform is reached. A local install has one address, its LAN
  # one, with the API under /api and Headscale on a port of its own; the
  # names on its local domain answer on the mesh only.
  if $LOCAL_INSTALL; then
    CONSOLE_URL="https://${LAN_IP}"
    API_URL="https://${LAN_IP}"
    HEADSCALE_PUBLIC_URL="https://${LAN_IP}:${LAN_HEADSCALE_PORT}"
  else
    CONSOLE_URL="https://console.${DOMAIN}"
    API_URL="https://api.${DOMAIN}"
    HEADSCALE_PUBLIC_URL="https://headscale.${DOMAIN}"
  fi

  echo
  hr
  echo -e "  ${BOLD}Summary${RESET}"
  hr
  echo -e "  Domain         ${CYAN}${DOMAIN}${RESET}"
  if $LOCAL_INSTALL; then
    echo -e "  DNS mode       ${CYAN}local${RESET} (this network only, certificates from this machine's own authority)"
    echo -e "  LAN address    ${CYAN}${LAN_IP}${RESET} (also ${LAN_NAME})"
  elif [[ -n "${CF_TOKEN:-}" ]]; then
    echo -e "  DNS mode       ${CYAN}Cloudflare${RESET} (Meshploy adds *.${DOMAIN} → ${PUBLIC_IP}, wildcard DNS-01)"
  elif dns_provider_here >/dev/null; then
    echo -e "  DNS mode       ${CYAN}DNS provider${RESET} (*.${DOMAIN} → ${PUBLIC_IP}, wildcard DNS-01)"
  elif [[ "$DNS_MODE" == "ondemand" ]]; then
    echo -e "  DNS mode       ${CYAN}on-demand TLS${RESET} (wildcard A record: *.${DOMAIN} → ${PUBLIC_IP})"
  else
    echo -e "  DNS mode       ${CYAN}NS delegation${RESET} (wildcard DNS-01)"
  fi
  $LOCAL_INSTALL || echo -e "  Public IP      ${CYAN}${PUBLIC_IP}${RESET}"
  echo -e "  Mesh IP        ${CYAN}${MESH_IP}${RESET}"
  echo -e "  Headscale URL  ${CYAN}${HEADSCALE_PUBLIC_URL}${RESET}"
  echo -e "  API URL        ${CYAN}${API_URL}${RESET}"
  echo -e "  Dashboard URL  ${CYAN}${CONSOLE_URL}${RESET}"
  hr
  echo
  if ! ask_yn "Proceed with this configuration?"; then
    die "Aborted."
  fi

  # ── Migrate existing .env if it's missing HOST_GATEWAY_IP ───────────────────
  # Servers installed before runtime-aware bridge detection was added won't have
  # this variable. The compose file needs it for the extra_hosts entry.
  if [[ -f ".env" ]] && ! grep -q "^HOST_GATEWAY_IP=" .env; then
    echo "HOST_GATEWAY_IP=${HOST_GATEWAY_IP}" >> .env
    success ".env upgraded: added HOST_GATEWAY_IP=${HOST_GATEWAY_IP}"
  fi

  # ── Handle existing installation ───────────────────────────────────────────
  CADDY_VOLUME="meshploy_caddy_data"
  if $CONTAINER_RUNTIME volume inspect "$CADDY_VOLUME" &>/dev/null; then
    if $WIPE_DATA; then
      info "Wiping existing data volumes…"
      keep_dns_provider
      $COMPOSE_CMD down --remove-orphans 2>/dev/null || true
      $CONTAINER_RUNTIME volume rm meshploy_caddy_data meshploy_caddy_config meshploy_postgres_data 2>/dev/null || true
      success "Volumes wiped — starting fresh"
    elif $REINSTALL; then
      info "Existing installation detected — updating images and preserving data."
      $COMPOSE_CMD down --remove-orphans 2>/dev/null || true
    else
      # Fresh install with existing volume — ask user
      echo
      warn "Existing Meshploy data detected (TLS certs + database)."
      if ask_yn "Wipe existing data for a clean install?" "n"; then
        keep_dns_provider
        $COMPOSE_CMD down --remove-orphans 2>/dev/null || true
        $CONTAINER_RUNTIME volume rm meshploy_caddy_data meshploy_caddy_config meshploy_postgres_data 2>/dev/null || true
        success "Volumes wiped — starting fresh"
      else
        info "Preserving existing data — continuing install."
        $COMPOSE_CMD down --remove-orphans 2>/dev/null || true
      fi
    fi
  fi

  # ── Install k3s server (control plane) ─────────────────────────────────────
  # Must happen before writing .env so K3S_TOKEN is available.
  header "Installing k3s"

  # k3s wants 6443 for its API server, and on a server that already runs
  # something this is the port most likely to be taken: a custom edge moved onto
  # it (pnath-6-rt publishes Traefik there; sh-hg does the same). k3s would
  # install and then fail to start, which reads like a broken machine rather
  # than a port clash -- so refuse first, and name what is holding it.
  if ! command -v k3s &>/dev/null || ! systemctl is-active --quiet k3s 2>/dev/null; then
    if port_in_use 6443; then
      PORT_HOLDER="$(ss -Hltnp "( sport = :6443 )" 2>/dev/null | sed -n 's/.*users:((\"\([^\"]*\)\".*/\1/p' | head -1)"
      die "Port 6443 is already in use${PORT_HOLDER:+ by ${PORT_HOLDER}} and k3s needs it for its API server.
     Free the port and re-run, or move whatever holds it. If that is a reverse
     proxy, publishing it on another port is usually a one-line change."
    fi
  fi

  # Let services bind an address the host does not have yet.
  #
  # Caddy binds MESH_IP for the internal zone and CoreDNS binds it for the mesh
  # zone, but that address only exists once this node has joined the mesh -- and
  # joining needs Headscale, which is served through Caddy. After a reboot that
  # is a deadlock: Caddy exits with "cannot assign requested address", the mesh
  # never comes up, and nothing on the machine can break the cycle. Observed on
  # pnath-6-rt, 2026-09-19. This setting lets Caddy start first and the rest
  # converge behind it.
  if [[ "$(sysctl -n net.ipv4.ip_nonlocal_bind 2>/dev/null || echo 0)" != "1" ]]; then
    echo "net.ipv4.ip_nonlocal_bind = 1" > /etc/sysctl.d/99-meshploy-nonlocal-bind.conf
    sysctl -q -w net.ipv4.ip_nonlocal_bind=1 || true
    success "Allowed binding the mesh address before it exists (ip_nonlocal_bind)"
  fi

  if command -v k3s &>/dev/null && systemctl is-active --quiet k3s 2>/dev/null; then
    success "k3s server already running: $(k3s --version | head -1)"
  else
    info "Installing k3s server…"
    # --flannel-iface pins the pod network to the mesh interface.
    #
    # Without it flannel sizes its MTU from the default-route interface (1500 ->
    # 1450) while pod traffic actually rides WireGuard, whose MTU is 1280. A
    # 1450-byte packet then cannot cross the mesh, and because TCP sets DF with
    # no ICMP fragmentation-needed coming back it is a silent blackhole: small
    # requests succeed, and anything larger -- a TLS handshake carrying a
    # certificate chain, an image layer, a package download -- hangs or resets.
    # Binding flannel to the mesh interface derives the MTU from it instead.
    # --secrets-encryption asks the API server to encrypt Secrets at rest rather
    # than storing them base64-encoded in the datastore. Meshploy projects config
    # files -- htpasswd credentials, TLS material -- through Secrets, and encrypts
    # its own copy already; this stops the Kubernetes copy being the weaker one.
    #
    # On some k3s versions the flag alone leaves "identity" as the write provider
    # and the switch has to be flipped with `k3s secrets-encrypt enable`, which is
    # worth checking on an existing cluster: `k3s secrets-encrypt status`.
    #
    # --flannel-iface is deliberately NOT passed here, even though the MTU
    # reasoning above is why it exists. tailscale0 does not exist yet and cannot:
    # k3s has to run before phase 1, because the API container bind-mounts
    # k3s.yaml and the node token; phase 1 has to run before the mesh join,
    # because it brings up the Headscale that issues the pre-auth key. Passing it
    # here makes k3s exit with "unable to find interface tailscale0" and the whole
    # install stops. It is set once the mesh is up, further down.
    _K3S_RELEASE="$(validated_k3s)" || exit 1
    curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION="$_K3S_RELEASE" INSTALL_K3S_EXEC="--disable=traefik --disable=servicelb --node-ip=${MESH_IP} --secrets-encryption" sh -
    success "k3s server installed and started"
  fi

  cap_journal
  configure_pod_dns
  configure_image_cleanup

  # ── Configure containerd to trust the built-in registry (HTTP) ─────────────
  # registry:2 runs on the gateway at MESH_IP:5000 inside the WireGuard mesh.
  # K3s containerd needs an explicit mirror entry so it pulls over HTTP without TLS.
  info "Configuring containerd registry mirror for built-in registry…"
  mkdir -p /etc/rancher/k3s
  cat > /etc/rancher/k3s/registries.yaml <<REGEOF
mirrors:
  "${MESH_IP}:5000":
    endpoint:
      - "http://${MESH_IP}:5000"
REGEOF
  success "Wrote /etc/rancher/k3s/registries.yaml (mirror: ${MESH_IP}:5000)"

  # ── Allow container bridge networks to reach k3s API (port 6443) ────────────
  # The Meshploy API container connects to k3s at host.meshploy.internal:6443.
  # Traffic originates from the container bridge subnet — UFW and firewalld
  # block this by default.
  #   Docker bridge: 172.16.0.0/12  (172.17.x.x – 172.31.x.x)
  #   Podman bridge: 10.88.0.0/16
  if command -v ufw &>/dev/null && ufw status | grep -q "Status: active"; then
    if ! ufw status | grep -q "6443"; then
      ufw allow from 172.16.0.0/12 to any port 6443 comment "k3s API — Docker bridge" >/dev/null
      ufw allow from 10.88.0.0/16  to any port 6443 comment "k3s API — Podman bridge" >/dev/null
      success "UFW: allowed container bridge networks → port 6443"
    else
      success "UFW: port 6443 already allowed"
    fi
  elif command -v firewall-cmd &>/dev/null && firewall-cmd --state 2>/dev/null | grep -q "running"; then
    if ! firewall-cmd --list-rich-rules | grep -q "6443"; then
      firewall-cmd --permanent --add-rich-rule='rule family="ipv4" source address="172.16.0.0/12" port port="6443" protocol="tcp" accept'
      firewall-cmd --permanent --add-rich-rule='rule family="ipv4" source address="10.88.0.0/16" port port="6443" protocol="tcp" accept'
      firewall-cmd --reload >/dev/null
      success "firewalld: allowed container bridge networks → port 6443"
    else
      success "firewalld: port 6443 already allowed"
    fi
  fi

  # Read the node token (written by k3s on first start)
  K3S_TOKEN_FILE="/var/lib/rancher/k3s/server/node-token"
  MAX_K3S_WAIT=30; K3S_WAITED=0
  until [[ -f "$K3S_TOKEN_FILE" ]]; do
    sleep 2; K3S_WAITED=$((K3S_WAITED+2))
    [[ $K3S_WAITED -ge $MAX_K3S_WAIT ]] && die "k3s node token not found after ${MAX_K3S_WAIT}s. Check: journalctl -u k3s"
    wait_dot "Waiting for the k3s node token" "$K3S_WAITED"
  done
  K3S_TOKEN="$(cat "$K3S_TOKEN_FILE")"
  success "k3s node token retrieved"

  # ── Write config files ──────────────────────────────────────────────────────
  header "Writing configuration files"

  choose_local_port HEADSCALE_HOST_PORT    8085
  choose_local_port HEADSCALE_METRICS_PORT 9090
  choose_local_port PROXY_PORT             8081
  choose_local_port POSTGRES_HOST_PORT     5433

  GATEWAY_HOSTNAME=$(hostname)

  # .env
  #
  # An installed server is updated key by key, so everything this installer does
  # not own survives -- see set_env. A server without one has it written whole,
  # which keeps the comments below where a reader will find them.
  if [[ -f .env ]] && grep -q '^JWT_SECRET=' .env; then
    set_env DOMAIN              "${DOMAIN}"
    set_env DNS_MODE            "${DNS_MODE}"
    set_env EDGE_DEFERRED       "${EDGE_DEFERRED}"
    set_env PUBLIC_IP           "${PUBLIC_IP}"
    set_env MESH_IP             "${MESH_IP}"
    set_env GATEWAY_HOSTNAME    "${GATEWAY_HOSTNAME}"
    set_env POSTGRES_PASSWORD   "${POSTGRES_PASSWORD}"
    set_env POSTGRES_DB         "meshploy"
    set_env POSTGRES_USER       "meshploy"
    set_env JWT_SECRET          "${JWT_SECRET}"
    set_env ENCRYPTION_KEY      "${ENCRYPTION_KEY}"
    set_env SETUP_TOKEN         "${SETUP_TOKEN}"
    set_env API_BASE_URL        "${API_URL}"
    set_env FRONTEND_URL        "${CONSOLE_URL}"
    set_env K3S_TOKEN           "${K3S_TOKEN}"
    set_env CONTAINER_RUNTIME   "${CONTAINER_RUNTIME}"
    set_env HOST_GATEWAY_IP     "${HOST_GATEWAY_IP}"
    set_env FIREWALL_STATE      "${FIREWALL_STATE:-unknown}"
    set_env FIREWALL_CHECKED_AT "${FIREWALL_CHECKED_AT}"
    set_env NODEPORT_ADDRESSES  "${NODEPORT_CIDRS}"
    set_env HEADSCALE_HOST_PORT    "${HEADSCALE_HOST_PORT}"
    set_env HEADSCALE_METRICS_PORT "${HEADSCALE_METRICS_PORT}"
    set_env PROXY_PORT             "${PROXY_PORT}"
    set_env POSTGRES_HOST_PORT     "${POSTGRES_HOST_PORT}"
    # Only written when this run was told which channel to be on. An edge server
    # re-running the installer must not be moved back to stable by a default.
    if [[ -n "${MESHPLOY_CHANNEL:-}" ]]; then
      set_env MESHPLOY_CHANNEL "${MESHPLOY_CHANNEL}"
    else
      grep -q '^MESHPLOY_CHANNEL=' .env || set_env MESHPLOY_CHANNEL "latest"
    fi
    # Added, never overwritten: it is filled in by hand after the first start.
    grep -q '^HEADSCALE_API_KEY=' .env || set_env HEADSCALE_API_KEY ""
    if $LOCAL_INSTALL; then
      set_env LAN_IP             "${LAN_IP}"
      set_env LAN_NAME           "${LAN_NAME}"
      set_env LAN_HEADSCALE_PORT "${LAN_HEADSCALE_PORT}"
      set_env PLATFORM_URLS      "console=${CONSOLE_URL},api=${API_URL},headscale=${HEADSCALE_PUBLIC_URL}"
    fi
    chmod 600 .env
    success ".env updated (keys this installer does not set were left alone)"
  else
  cat > .env <<ENVEOF
DOMAIN=${DOMAIN}
DNS_MODE=${DNS_MODE}
# EDGE_DEFERRED: another platform holds 80 and 443 until cutover, so Meshploy's
# Caddy is not started. Cutover starts it; nothing else reads this.
EDGE_DEFERRED=${EDGE_DEFERRED}
PUBLIC_IP=${PUBLIC_IP}
MESH_IP=${MESH_IP}
GATEWAY_HOSTNAME=${GATEWAY_HOSTNAME}
POSTGRES_PASSWORD=${POSTGRES_PASSWORD}
POSTGRES_DB=meshploy
POSTGRES_USER=meshploy
JWT_SECRET=${JWT_SECRET}
ENCRYPTION_KEY=${ENCRYPTION_KEY}
SETUP_TOKEN=${SETUP_TOKEN}
API_BASE_URL=${API_URL}
FRONTEND_URL=${CONSOLE_URL}
K3S_TOKEN=${K3S_TOKEN}
CONTAINER_RUNTIME=${CONTAINER_RUNTIME}
HOST_GATEWAY_IP=${HOST_GATEWAY_IP}
MESHPLOY_CHANNEL=${MESHPLOY_CHANNEL:-latest}
FIREWALL_STATE=${FIREWALL_STATE:-unknown}
FIREWALL_CHECKED_AT=${FIREWALL_CHECKED_AT}
# What kube-proxy binds published ports to, written when the drop-in below is.
# The console reads it to know whether an exposed port really is mesh-only.
NODEPORT_ADDRESSES=${NODEPORT_CIDRS}
# The gateway's own loopback ports, chosen at install where a default was taken.
HEADSCALE_HOST_PORT=${HEADSCALE_HOST_PORT}
HEADSCALE_METRICS_PORT=${HEADSCALE_METRICS_PORT}
PROXY_PORT=${PROXY_PORT}
POSTGRES_HOST_PORT=${POSTGRES_HOST_PORT}
# Fill in after first start: $COMPOSE_CMD exec headscale headscale apikeys create
HEADSCALE_API_KEY=
ENVEOF
  if $LOCAL_INSTALL; then
    # A local install is reached at its LAN address: the console there, the API
    # under /api, Headscale on a port of its own. The edge serves them while a
    # domain is local; PLATFORM_URLS hands them to machines that join.
    cat >> .env <<ENVEOF
LAN_IP=${LAN_IP}
LAN_NAME=${LAN_NAME}
LAN_HEADSCALE_PORT=${LAN_HEADSCALE_PORT}
PLATFORM_URLS=console=${CONSOLE_URL},api=${API_URL},headscale=${HEADSCALE_PUBLIC_URL}
ENVEOF
  fi
  # Every secret of the install is in here: the database password, the JWT
  # and encryption keys, the setup token. Readable by root alone.
  chmod 600 .env
  success ".env written"
  fi

  # The mesh's relays. MESH_RELAY given to this run sets them, an empty one
  # going back to Tailscale's; not given, this server keeps what it has.
  if [[ -n "${MESH_RELAY+set}" ]]; then
    if [[ -n "$MESH_RELAY" ]]; then set_env MESH_RELAY "$MESH_RELAY"; else unset_env MESH_RELAY; fi
  fi
  # STUN_BIND is where Headscale's STUN port is published: every address
  # while this gateway runs its own relay on its public address, the LAN
  # address a local install's relay answers on, and otherwise nothing, which
  # the compose file takes as the loopback. One setting rather than a default
  # nested in another in the compose file, which podman-compose before 1.6
  # reads wrongly. `domain apply` below keeps it the same way.
  _STUN_BIND="$(read_env LAN_IP)"
  if [[ "$DNS_MODE" != "local" && -n "$(read_env MESH_RELAY)" ]]; then
    _STUN_BIND="0.0.0.0"
  fi
  if [[ -n "$_STUN_BIND" ]]; then set_env STUN_BIND "$_STUN_BIND"; else unset_env STUN_BIND; fi

  # Caddy and CoreDNS are generated, not shipped.
  #
  # `meshploy domain apply` renders the Caddyfile, the Corefile and one set of
  # zone files per base domain from the edge snapshot, seeded here from DOMAIN
  # and DNS_MODE. It replaces a scheme that could hold only one DNS mode for the
  # whole server: caddy/Caddyfile was both the delegation template and the live
  # file, so selecting the on-demand variant destroyed the template and a backup
  # copy existed to put it back.
  #
  # --from-env merges .env's domain in as the primary and keeps any others the
  # snapshot already had, so re-running this installer on a gateway that has
  # since added base domains does not stop serving them.
  #
  # --no-reload because nothing is running yet on a first install; the compose
  # up further down starts the containers with these files already in place.
  if [[ ! -x "$MESHPLOY_CLI" ]]; then
    die "The meshploy CLI is needed to generate the Caddy, CoreDNS and Headscale configuration and is not at ${MESHPLOY_CLI}.
     Install through get.sh, which installs it first:
       sudo bash -c \"\$(curl -fsSL https://meshploy.com/install.sh)\""
  fi
  # Before the configuration is generated, which names the provider. A failure
  # here leaves an on-demand domain with records to add by hand.
  if [[ -n "${CF_TOKEN:-}" ]]; then
    if _CF_OUT="$(printf '%s' "$CF_TOKEN" | "$MESHPLOY_CLI" domain connect-dns --domain "$DOMAIN" --public-ip "$PUBLIC_IP" 2>&1)"; then
      success "Cloudflare: ${_CF_OUT}"
    else
      warn "Cloudflare could not be connected: ${_CF_OUT#error: }"
      warn "Going on without it. The records to add by hand are shown at the end."
    fi
    CF_TOKEN=""
  fi
  # Headscale's configuration is generated with the rest: its split DNS has to
  # name every base domain's internal zone, and its server_url follows the
  # primary domain, so it cannot be a template substituted once from DOMAIN.
  if ! "$MESHPLOY_CLI" domain apply --from-env --no-reload; then
    die "Could not generate the Caddy, CoreDNS and Headscale configuration. Nothing was changed."
  fi
  success "Caddy, CoreDNS and Headscale configuration generated"
  # Asked of what was generated, so a re-run knows it too.
  DNS_CONNECTED=false
  if dns_provider_here >/dev/null; then DNS_CONNECTED=true; fi



  # ── Private registry login ──────────────────────────────────────────────────
  header "Container registry"
  # Meshploy's images are public, so this normally asks nothing.
  #
  # The prompt is kept rather than deleted because it is still the path for a
  # private registry -- an Enterprise image set via MESHPLOY_API_IMAGE, or a
  # fork publishing privately -- and `server-upgrade --ee` reads GHCR_USER back
  # out of .env to re-authenticate later. Probing first means neither case needs
  # a flag anyone has to know about: public images skip it, private ones ask.
  if registry_needs_login; then
    echo -e "  The Meshploy images could not be pulled anonymously, so this"
    echo -e "  registry needs credentials."
    echo -e "  For ghcr.io, use a GitHub Personal Access Token with ${BOLD}read:packages${RESET}."
    echo -e "  Create one at: https://github.com/settings/tokens/new?scopes=read:packages"
    echo
  else
    success "Images are publicly pullable — no registry login needed"
  fi
  if registry_needs_login && ask_yn "Log in to the registry now?"; then
    ask GHCR_USER "GitHub username"
    ask_secret GHCR_TOKEN "GitHub PAT (read:packages)"
    echo "$GHCR_TOKEN" | $CONTAINER_RUNTIME login ghcr.io --username "$GHCR_USER" --password-stdin \
      && success "Logged in to ghcr.io as ${BOLD}${GHCR_USER}${RESET}" \
      || die "$CONTAINER_RUNTIME login failed — check the token's read:packages scope."
    # Recorded so `server-upgrade --ee` can re-authenticate later without asking
    # again. It reads this from .env rather than the environment because that
    # command runs under sudo, which resets the environment by default.
    #
    # The username only; the token stays out of .env deliberately — the runtime
    # already keeps its own credential store, and a token in a config file is a
    # token that outlives its usefulness.
    echo "GHCR_USER=${GHCR_USER}" >> .env
    unset GHCR_TOKEN
  elif registry_needs_login; then
    warn "Skipping registry login. '$COMPOSE_CMD pull' will fail while the images are private."
  fi

  # ── Phase 1: Start core services (no mesh IP needed yet) ────────────────────
  # CoreDNS and Caddy bind to the WireGuard mesh IP (100.64.x.x) which doesn't
  # exist until Tailscale joins the mesh. Start them in phase 2.
  header "Starting core services"
  info "Pulling images…"
  # --ignore-pull-failures: an image already loaded onto this machine has no
  # registry to be pulled from, and an air-gapped install has none at all. A
  # genuinely missing image still stops the install a moment later, at `up`,
  # with a clearer message than a pull manifest error.
  $COMPOSE_CMD pull --ignore-pull-failures
  # The API mounts these for upgrades from the console and the host agent's
  # reports, and podman will not start a container whose bind-mount source is
  # missing.
  sudo mkdir -p /var/lib/meshploy/upgrade/inbox /var/lib/meshploy/upgrade/state /var/lib/meshploy/host/state /var/lib/meshploy/host/inbox
  info "Starting postgres, headscale, api, web, proxy…"
  DOMAIN="$DOMAIN" $COMPOSE_CMD up -d postgres headscale api web proxy
  success "Core services started"

  # ── Wait for Headscale ──────────────────────────────────────────────────────
  header "Waiting for Headscale to be ready"
  MAX_WAIT=60; WAITED=0
  until $COMPOSE_CMD exec -T headscale headscale version &>/dev/null; do
    sleep 2; WAITED=$((WAITED+2))
    [[ $WAITED -ge $MAX_WAIT ]] && die "Headscale did not start within ${MAX_WAIT}s. Check: $COMPOSE_CMD logs headscale"
    wait_dot "Waiting for Headscale" "$WAITED"
  done
  echo; success "Headscale is ready"

  # ── Create Headscale user + pre-auth key ────────────────────────────────────
  header "Setting up Headscale"
  HEADSCALE_USER="meshploy"

  if ! $COMPOSE_CMD exec -T headscale headscale users list 2>/dev/null | grep -q "$HEADSCALE_USER"; then
    $COMPOSE_CMD exec -T headscale headscale users create "$HEADSCALE_USER" &>/dev/null
    success "Headscale user '${HEADSCALE_USER}' created"
  else
    success "Headscale user '${HEADSCALE_USER}' already exists"
  fi

  # v0.28+ --user flag requires numeric ID, not a username string
  HEADSCALE_USER_ID="$($COMPOSE_CMD exec -T headscale \
    headscale users list -o json 2>/dev/null \
    | python3 -c "
import sys, json
for u in json.load(sys.stdin):
    if u['name'] == '$HEADSCALE_USER':
        print(u['id']); break
" || true)"
  [[ -z "$HEADSCALE_USER_ID" ]] && die "Could not resolve Headscale user ID for '${HEADSCALE_USER}'"

  # This key joins the gateway itself and nothing else: single use, short-lived,
  # expired once the gateway has joined, and never printed. A worker gets its own
  # key from the API when it registers (console: Nodes, Connect a node).
  _PREAUTH_RAW="$($COMPOSE_CMD exec -T headscale \
    headscale preauthkeys create --user "$HEADSCALE_USER_ID" --expiration 10m -o json \
    2>&1 || true)"
  PREAUTH_KEY="$(echo "$_PREAUTH_RAW" | grep -oE 'hskey-auth-[A-Za-z0-9_-]+' | head -1 || true)"
  PREAUTH_KEY_ID="$(echo "$_PREAUTH_RAW" | python3 -c "import sys,json; print(json.load(sys.stdin).get('id',''))" 2>/dev/null || true)"
  if [[ -z "$PREAUTH_KEY" ]]; then
    # The output names no key, so it holds none to leak.
    error "headscale preauthkeys output was:"
    echo "$_PREAUTH_RAW" >&2
    die "Failed to generate pre-auth key. Check: $COMPOSE_CMD logs headscale"
  fi
  success "Pre-auth key generated for this machine's join (single use, 10 minutes)"

  # Long expiry on purpose: this is a machine-to-machine key held by the API on
  # the same host as the Headscale server it authenticates to, so rotation buys
  # nothing. Headscale defaults to 90d, and an expired key fails silently --
  # node liveness freezes and new nodes never get their headscale_id stored.
  _APIKEY_RAW="$($COMPOSE_CMD exec -T headscale headscale apikeys create -e 3650d 2>&1 || true)"
  HEADSCALE_API_KEY="$(echo "$_APIKEY_RAW" | grep -oE '[A-Za-z0-9_-]{40,}' | head -1 || true)"
  if [[ -z "$HEADSCALE_API_KEY" ]]; then
    error "headscale apikeys output was:"
    echo "$_APIKEY_RAW" >&2
    die "Failed to generate API key. Check: $COMPOSE_CMD logs headscale"
  fi
  sed -i "s|HEADSCALE_API_KEY=|HEADSCALE_API_KEY=${HEADSCALE_API_KEY}|" .env
  success "Headscale API key written to .env"

  # The API container started before the key was generated — recreate it so it
  # picks up the updated HEADSCALE_API_KEY from .env.
  info "Restarting API with Headscale credentials…"
  $COMPOSE_CMD up -d --force-recreate api
  success "API restarted"

  # ── Install the mesh ────────────────────────────────────────────────────────
  header "Installing the mesh"
  mesh_install

  # ── Join this machine to the mesh ───────────────────────────────────────────
  # Joining creates the WireGuard interface with the mesh IP (e.g. 100.64.0.1).
  # CoreDNS and Caddy must start AFTER this so they can bind to that IP.
  header "Joining this node to the Headscale mesh"
  # Use localhost directly — Caddy/DNS not running yet (Phase 2 starts after this).
  # Headscale is already reachable on its loopback port.
  info "Connecting to http://127.0.0.1:${HEADSCALE_HOST_PORT} (direct, pre-DNS)…"
  "${MESH_CMD[@]}" up \
    --login-server="http://127.0.0.1:${HEADSCALE_HOST_PORT}" \
    --authkey="$PREAUTH_KEY" \
    --hostname="gateway" \
    --accept-routes \
    || warn "joining the mesh returned non-zero; it may already be joined, check: ${MESH_CMD[*]} status"
  success "This node joined the mesh as 'gateway'"
  # Spent by the join; expired as well, so a failed join leaves no live key.
  if [[ -n "$PREAUTH_KEY_ID" ]]; then
    $COMPOSE_CMD exec -T headscale headscale preauthkeys expire --id "$PREAUTH_KEY_ID" --force &>/dev/null || true
  fi
  unset PREAUTH_KEY

  # ── Keep published ports on the mesh ────────────────────────────────────────
  # Without this kube-proxy binds every published port on every address of the
  # node, so a port meant for the mesh also answers on the gateway's public IP.
  # The ranges are Headscale's (its generated config.yaml); a route on
  # the gateway is how something is published to the internet deliberately.
  #
  # Written beside the flannel drop-in and applied by the same restart below.
  NODEPORT_DROPIN="/etc/rancher/k3s/config.yaml.d/20-nodeport-addresses.yaml"
  NODEPORT_CHANGED=0
  if ! grep -qs "nodeport-addresses=${NODEPORT_CIDRS}" "$NODEPORT_DROPIN"; then
    mkdir -p "$(dirname "$NODEPORT_DROPIN")"
    cat > "$NODEPORT_DROPIN" <<NPEOF
kube-proxy-arg+:
  - "nodeport-addresses=${NODEPORT_CIDRS}"
NPEOF
    NODEPORT_CHANGED=1
  fi

  # ── Pin flannel to the mesh interface ───────────────────────────────────────
  # Deferred from the k3s install above, where the mesh interface could not
  # exist. A drop-in rather than config.yaml so an operator's own config is
  # left intact.
  FLANNEL_DROPIN="/etc/rancher/k3s/config.yaml.d/10-flannel-iface.yaml"
  if ! grep -qs "flannel-iface: ${MESH_IFACE}" "$FLANNEL_DROPIN" || [[ "$NODEPORT_CHANGED" -eq 1 ]] || [[ "$IMAGE_CLEANUP_CHANGED" -eq 1 ]] || ! pods_fit_mesh; then
    info "Binding flannel and published ports to the mesh interface…"
    mkdir -p "$(dirname "$FLANNEL_DROPIN")"
    printf 'flannel-iface: %s\n' "$MESH_IFACE" > "$FLANNEL_DROPIN"
    systemctl restart k3s

    # Wait for the API server before touching pods; a restart takes a few seconds.
    FLANNEL_WAITED=0
    until k3s kubectl get --raw='/readyz' &>/dev/null; do
      sleep 3; FLANNEL_WAITED=$((FLANNEL_WAITED+3))
      if [[ $FLANNEL_WAITED -ge 90 ]]; then
        warn "k3s did not come back within 90s after the flannel change."
        warn "Check: journalctl -xeu k3s.service"
        break
      fi
    done

    # Pods that started while flannel sized its MTU from the default route carry
    # a 1450-byte veth, which silently blackholes once traffic crosses the
    # 1280-byte mesh. Recreate them so they pick up the corrected MTU. Safe here:
    # only k3s's own system pods exist this early in an install.
    if k3s kubectl get --raw='/readyz' &>/dev/null; then
      k3s kubectl delete pods --all -n kube-system --wait=false &>/dev/null || true
      success "flannel bound to ${MESH_IFACE} (mesh MTU); published ports bound to the mesh"
    fi
  else
    success "flannel and published ports already bound to the mesh"
  fi

  # ── Phase 2: Start mesh-IP-dependent services ────────────────────────────────
  # CoreDNS binds to PUBLIC_IP:53 and MESH_IP:53.
  # Caddy binds to PUBLIC_IP:80/443 and MESH_IP:80/443.
  # Both require the WireGuard interface to exist before starting.
  header "Starting DNS and proxy services"
  # Ensure external caddy volumes exist before compose up (suppresses the
  # "volume already exists but was not created by Docker Compose" warning).
  $CONTAINER_RUNTIME volume create meshploy_caddy_data  &>/dev/null || true
  $CONTAINER_RUNTIME volume create meshploy_caddy_config &>/dev/null || true
  # --force-recreate: a running Caddy or CoreDNS keeps the config it loaded, and
  # `up -d` only recreates a container whose compose definition changed, never
  # one whose mounted Caddyfile or Corefile did. So on a re-run a new DNS mode or
  # domain was written to disk and never served. On a first install neither is
  # running and this is a plain start.
  if [[ "$EDGE_DEFERRED" == "true" ]]; then
    # Starting Caddy here would only crash-loop against the ports another
    # platform holds. Cutover starts it, once that platform has let go.
    DOMAIN="$DOMAIN" $COMPOSE_CMD up -d --force-recreate coredns
    success "CoreDNS started; Meshploy's edge waits for cutover"
    warn "Ports 80 and 443 still belong to the platform being migrated."
    warn "Until cutover, reach the console through an SSH tunnel:"
    warn "  ssh -L 5173:127.0.0.1:5173 -L 4000:127.0.0.1:4000 root@${PUBLIC_IP}"
    warn "  then open http://localhost:5173"
  else
    DOMAIN="$DOMAIN" $COMPOSE_CMD up -d --force-recreate coredns caddy
    success "CoreDNS and Caddy started"
  fi

  # ── This machine trusts its own certificate authority ─────────────────────────
  # A local install's certificates come from Caddy's own authority, and the
  # mesh's relay (DERP) always checks TLS against the system store: without
  # this the gateway's own mesh daemon cannot use the relay it serves. The
  # authority is also kept beside the install, where the console and the join
  # scripts hand it to other machines.
  if $LOCAL_INSTALL && [[ "$EDGE_DEFERRED" != "true" ]]; then
    _CA=""
    for _i in $(seq 1 30); do
      _CA="$($COMPOSE_CMD exec -T caddy cat /data/caddy/pki/authorities/local/root.crt 2>/dev/null || true)"
      [[ "$_CA" == *"BEGIN CERTIFICATE"* ]] && break
      _CA=""
      sleep 1
    done
    if [[ -z "$_CA" ]]; then
      warn "Caddy's certificate authority was not ready, so this machine does not trust it yet."
      warn "Re-run the installer, or trust caddy's root.crt by hand."
    else
      printf '%s\n' "$_CA" > local-ca.crt
      chmod 644 local-ca.crt
      if [[ -d /usr/local/share/ca-certificates ]] && command -v update-ca-certificates &>/dev/null; then
        cp local-ca.crt /usr/local/share/ca-certificates/meshploy-local.crt
        update-ca-certificates >/dev/null 2>&1 || true
      elif [[ -d /etc/pki/ca-trust/source/anchors ]] && command -v update-ca-trust &>/dev/null; then
        cp local-ca.crt /etc/pki/ca-trust/source/anchors/meshploy-local.crt
        update-ca-trust >/dev/null 2>&1 || true
      else
        warn "No system certificate store found to add Meshploy's authority to."
      fi
      # A mesh daemon reads the store once, when it starts.
      if systemctl is-active --quiet meshploy-tailscaled 2>/dev/null; then
        systemctl restart meshploy-tailscaled
      elif systemctl is-active --quiet tailscaled 2>/dev/null; then
        systemctl restart tailscaled
      fi
      success "This machine trusts its own certificate authority ($(pwd)/local-ca.crt)"
    fi

    # ── Announced on the network ──────────────────────────────────────────────
    # avahi answers ${LAN_NAME} and announces the install as _meshploy._tcp, so
    # the desktop app finds it with nobody typing an address. The announcement
    # carries the authority's fingerprint: a device fetches the authority from
    # /meshploy-ca.crt and trusts it only when the two match.
    if ! command -v avahi-daemon &>/dev/null; then
      if command -v apt-get &>/dev/null; then
        DEBIAN_FRONTEND=noninteractive apt-get install -y -qq avahi-daemon >/dev/null 2>&1 || true
      elif command -v dnf &>/dev/null; then
        dnf install -y -q avahi >/dev/null 2>&1 || true
      fi
    fi
    if command -v avahi-daemon &>/dev/null && [[ -f local-ca.crt ]]; then
      _CA_FP="$(openssl x509 -in local-ca.crt -noout -fingerprint -sha256 2>/dev/null | cut -d= -f2 | tr -d ':' | tr '[:upper:]' '[:lower:]')"
      mkdir -p /etc/avahi/services
      cat > /etc/avahi/services/meshploy.service <<AVAHIEOF
<?xml version="1.0" standalone='no'?>
<!DOCTYPE service-group SYSTEM "avahi-service.dtd">
<!-- Written by Meshploy's installer: this machine's local install. -->
<service-group>
  <name replace-wildcards="yes">Meshploy on %h</name>
  <service>
    <type>_meshploy._tcp</type>
    <port>443</port>
    <txt-record>v=1</txt-record>
    <txt-record>console=${CONSOLE_URL}</txt-record>
    <txt-record>api=${API_URL}</txt-record>
    <txt-record>headscale=${HEADSCALE_PUBLIC_URL}</txt-record>
    <txt-record>ca=sha256:${_CA_FP}</txt-record>
  </service>
</service-group>
AVAHIEOF
      systemctl enable --now avahi-daemon >/dev/null 2>&1 || true
      systemctl reload avahi-daemon >/dev/null 2>&1 || systemctl restart avahi-daemon >/dev/null 2>&1 || true
      success "Announced on this network as ${LAN_NAME} (_meshploy._tcp)"
    else
      warn "avahi is not available, so ${LAN_NAME} does not resolve and the desktop app"
      warn "will not find this install by itself: add it by its address, ${CONSOLE_URL}."
    fi
  fi

  # ── Upgrades from the console ───────────────────────────────────────────────
  # Lets the console upgrade the server: the API only ever queues the request,
  # and the host agent, which this also starts, runs it. Idempotent.
  header "Enabling upgrades from the console"
  if [[ -x "$MESHPLOY_CLI" ]] && "$MESHPLOY_CLI" updater --help &>/dev/null; then
    if sudo "$MESHPLOY_CLI" updater start >/dev/null; then
      success "The console can upgrade this server (turn it off with: sudo meshploy updater stop)"
    else
      warn "Could not enable upgrades from the console; retry with: sudo meshploy updater start"
    fi
  else
    info "This meshploy CLI predates console upgrades. Run 'sudo meshploy update', then 'sudo meshploy updater start'."
  fi

  # ── Host agent ──────────────────────────────────────────────────────────────
  # Reports what the API cannot see from its container, starting with whether
  # the host firewall blocks a published port. Idempotent: a re-run refreshes it.
  header "Starting the host agent"
  if [[ -x "$MESHPLOY_CLI" ]] && "$MESHPLOY_CLI" host --help &>/dev/null; then
    if sudo "$MESHPLOY_CLI" host start >/dev/null; then
      success "Host agent running (check on it with: meshploy host status)"
    else
      warn "Could not start the host agent; retry with: sudo meshploy host start"
    fi
  else
    info "This meshploy CLI predates the host agent. Run 'sudo meshploy update', then 'sudo meshploy host start'."
  fi

  # ── Install node_exporter (metrics) ─────────────────────────────────────────
  header "Installing node_exporter"
  if systemctl is-active --quiet node_exporter 2>/dev/null; then
    success "node_exporter already running — skipping"
  else
    _NE_VERSION="1.8.2"
    _NE_ARCH="$(uname -m)"
    case "$_NE_ARCH" in
      x86_64)  _NE_ARCH="amd64" ;;
      aarch64) _NE_ARCH="arm64" ;;
      *) warn "Unsupported arch '$_NE_ARCH' — skipping node_exporter install"; _NE_ARCH="" ;;
    esac

    if [[ -n "$_NE_ARCH" ]]; then
      _NE_TARBALL="node_exporter-${_NE_VERSION}.linux-${_NE_ARCH}.tar.gz"
      _NE_URL="https://github.com/prometheus/node_exporter/releases/download/v${_NE_VERSION}/${_NE_TARBALL}"
      info "Downloading node_exporter ${_NE_VERSION} (${_NE_ARCH})…"
      curl -fsSL "$_NE_URL" -o "/tmp/${_NE_TARBALL}"
      tar xzf "/tmp/${_NE_TARBALL}" -C /tmp
      sudo install -m 755 "/tmp/node_exporter-${_NE_VERSION}.linux-${_NE_ARCH}/node_exporter" /usr/local/bin/node_exporter
      rm -rf "/tmp/node_exporter-${_NE_VERSION}.linux-${_NE_ARCH}" "/tmp/${_NE_TARBALL}"

      sudo tee /etc/systemd/system/node_exporter.service > /dev/null <<NEUNIT
[Unit]
Description=Prometheus node_exporter
After=network.target

[Service]
Type=simple
ExecStart=/usr/local/bin/node_exporter --web.listen-address=0.0.0.0:9100
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
NEUNIT

      sudo systemctl daemon-reload
      sudo systemctl enable --now node_exporter

      # Allow container bridge networks to reach node_exporter (port 9100).
      # The API container scrapes metrics over the compose bridge network.
      if command -v ufw &>/dev/null && ufw status | grep -q "Status: active"; then
        if ! ufw status | grep -q "9100"; then
          ufw allow from 172.16.0.0/12 to any port 9100 comment "node_exporter — Docker bridge" >/dev/null
          ufw allow from 10.88.0.0/16  to any port 9100 comment "node_exporter — Podman bridge" >/dev/null
        fi
      elif command -v firewall-cmd &>/dev/null && firewall-cmd --state 2>/dev/null | grep -q "running"; then
        if ! firewall-cmd --list-rich-rules | grep -q "9100"; then
          firewall-cmd --permanent --add-rich-rule='rule family="ipv4" source address="172.16.0.0/12" port port="9100" protocol="tcp" accept'
          firewall-cmd --permanent --add-rich-rule='rule family="ipv4" source address="10.88.0.0/16" port port="9100" protocol="tcp" accept'
          firewall-cmd --reload >/dev/null
        fi
      else
        iptables -C INPUT -p tcp --dport 9100 -s 172.16.0.0/12 -j ACCEPT 2>/dev/null || \
          iptables -I INPUT -p tcp --dport 9100 -s 172.16.0.0/12 -j ACCEPT
        iptables -C INPUT -p tcp --dport 9100 -s 10.88.0.0/16  -j ACCEPT 2>/dev/null || \
          iptables -I INPUT -p tcp --dport 9100 -s 10.88.0.0/16  -j ACCEPT
        if command -v netfilter-persistent &>/dev/null; then
          netfilter-persistent save >/dev/null 2>&1 || true
        fi
      fi

      success "node_exporter running on 0.0.0.0:9100"
    fi
  fi

  prepare_sandbox

  # ── Final summary ────────────────────────────────────────────────────────────
  echo
  hr
  echo -e "  ${BOLD}${GREEN}✔  Meshploy master node is ready!${RESET}"
  hr
  if [[ "$EDGE_DEFERRED" == "true" ]]; then
    # Those URLs belong to the platform being migrated until cutover, so
    # printing them as Meshploy's would send the operator to the wrong console.
    echo -e "  ${BOLD}Reaching the console before cutover${RESET}"
    echo -e "    Ports 80 and 443 still belong to the platform being migrated."
    echo -e "    ${BOLD}ssh -L 5173:127.0.0.1:5173 -L 4000:127.0.0.1:4000 root@${PUBLIC_IP}${RESET}"
    echo -e "    then open ${CYAN}http://localhost:5173${RESET}"
    echo -e "    After cutover these become Meshploy's:"
    echo -e "      ${CYAN}https://console.${DOMAIN}${RESET}  ${CYAN}https://api.${DOMAIN}${RESET}  ${CYAN}https://headscale.${DOMAIN}${RESET}"
  else
    echo -e "  ${BOLD}Service URLs${RESET}"
    echo -e "    Dashboard   ${CYAN}${CONSOLE_URL}${RESET}"
    $LOCAL_INSTALL && echo -e "                (also ${CYAN}https://${LAN_NAME}${RESET}, where this network resolves .local names)"
    echo -e "    API         ${CYAN}${API_URL}${RESET}"
    echo -e "    Headscale   ${CYAN}${HEADSCALE_PUBLIC_URL}${RESET}"
  fi
  # A local install's authority, for a person to compare with the fingerprint
  # the Meshploy app shows before it trusts this machine. Anyone on the
  # network can announce an install, so this is what tells this one apart.
  if $LOCAL_INSTALL && [[ -f local-ca.crt ]]; then
    _CA_FP_SHOWN="$(openssl x509 -in local-ca.crt -noout -fingerprint -sha256 2>/dev/null | cut -d= -f2 | tr -d ':' | tr '[:upper:]' '[:lower:]' | sed 's/..../& /g; s/ $//')"
    if [[ -n "$_CA_FP_SHOWN" ]]; then
      echo
      echo -e "  ${BOLD}Certificate fingerprint${RESET}"
      echo -e "    The Meshploy app shows this before it trusts this machine. Check the two match."
      echo -e "    ${CYAN}${_CA_FP_SHOWN}${RESET}"
      echo -e "    The console shows it too, under Domains."
    fi
  fi
  echo
  # Shown once, and only while the server has no owner. The first account to
  # register owns the instance, so this is the credential that decides who that
  # is -- printed here rather than stored anywhere the UI can read it back.
  echo -e "  ${BOLD}First-time setup${RESET}"
  echo -e "    Creating the owner account needs this one-time token:"
  echo -e "       ${BOLD}${CYAN}${SETUP_TOKEN}${RESET}"
  # The same token in a link that opens the form filled in. It rides in the
  # fragment, which a browser never sends, so it reaches no server log.
  _REGISTER_AT="${CONSOLE_URL}"
  $EDGE_DEFERRED && _REGISTER_AT="http://localhost:5173"
  echo -e "    Or open the form with it filled in:"
  echo -e "       ${CYAN}${_REGISTER_AT}/register#setup_token=${SETUP_TOKEN}${RESET}"
  echo -e "    ${YELLOW}Keep it until you have registered. It is only accepted${RESET}"
  echo -e "    ${YELLOW}while the instance has no owner.${RESET}"
  echo -e "    Lost it?  ${BOLD}sudo meshploy setup-token show${RESET}  on this server."
  echo
  # No join secret is printed: the console hands each machine a one-use
  # command, and registration gives it its mesh key and cluster token.
  echo -e "  ${BOLD}To add a machine${RESET}"
  echo -e "    In the console, open ${BOLD}Nodes${RESET} and press ${BOLD}Connect a node${RESET}."
  echo -e "    It gives a one-time command to run on that machine."
  echo
  echo -e "  ${BOLD}Next steps${RESET}"
  # Mode-aware: telling a self-managed-DNS operator to add an NS record is the
  # one instruction they already said they cannot follow, and querying this
  # server for the zone only proves anything when the zone is delegated to it.
  # And where another platform still holds the ports, DNS and TLS checks are
  # answered by that platform - the next steps are the migration's own.
  if [[ "$EDGE_DEFERRED" == "true" ]]; then
    echo -e "    1. Read the migration plan:   ${BOLD}sudo meshploy migrate dokploy plan${RESET}"
    echo -e "       and confirm it:            ${BOLD}sudo meshploy migrate dokploy plan --confirm${RESET}"
    echo -e "    2. Register, then press ${BOLD}Prepare${RESET} on the console's Migration page."
    echo -e "    3. Move a group when ready:   ${BOLD}sudo meshploy migrate dokploy move <group>${RESET}"
    echo -e "       Its domains keep answering through the old edge, served by Meshploy."
    echo -e "    4. Hand over the ports:       ${BOLD}sudo meshploy migrate dokploy cutover${RESET}"
    echo -e "       or take them before the groups move: ${BOLD}cutover --edge-first${RESET}"
    echo -e "    Anything can be put back:     ${BOLD}sudo meshploy migrate dokploy rollback${RESET}"
  elif $LOCAL_INSTALL; then
    echo -e "    1. Open ${CYAN}${CONSOLE_URL}${RESET} from a machine on this network. It warns about"
    echo -e "       the certificate until that machine trusts this one's authority:"
    echo -e "         ${BOLD}$(pwd)/local-ca.crt${RESET}"
    echo -e "    2. This install is reached on this network only. To reach it from"
    echo -e "       anywhere, add a domain you own in the console, or link it to a"
    echo -e "       Meshploy account."
    echo -e "    3. Check mesh:  meshploy mesh status"
  elif $DNS_CONNECTED; then
    echo -e "    1. Verify DNS:  dig +short console.${DOMAIN} A     ${YELLOW}# expect ${PUBLIC_IP}${RESET}"
    echo -e "    2. Check TLS:   curl -I https://api.${DOMAIN}"
    echo -e "    3. Check mesh:  meshploy mesh status"
  elif [[ "$DNS_MODE" == "ondemand" ]]; then
    echo -e "    1. Add these records at your DNS provider:"
    echo -e "         ${CYAN}*.${DOMAIN}${RESET}   A   ${PUBLIC_IP}"
    echo -e "         ${CYAN}${DOMAIN}${RESET}     A   ${PUBLIC_IP}"
    echo -e "    2. Verify DNS:  dig +short console.${DOMAIN} A     ${YELLOW}# expect ${PUBLIC_IP}${RESET}"
    echo -e "    3. Check TLS:   curl -I https://api.${DOMAIN}"
    echo -e "    4. Check mesh:  meshploy mesh status"
  else
    echo -e "    1. Delegate ${DOMAIN} at your DNS provider, if you have not yet:"
    echo -e "         ${CYAN}ns1.${DOMAIN}${RESET}   A    ${CYAN}${PUBLIC_IP}${RESET}"
    echo -e "         ${CYAN}${DOMAIN}${RESET}       NS   ${CYAN}ns1.${DOMAIN}${RESET}"
    echo -e "    2. Verify DNS:  dig @${PUBLIC_IP} ${DOMAIN} A"
    echo -e "    3. Check TLS:   curl -I https://api.${DOMAIN}"
    echo -e "    4. Check mesh:  meshploy mesh status"
  fi
  hr

  # ── Wait for TLS certificates ─────────────────────────────────────────────────
  # Shown after the summary so keys are always visible even if you Ctrl+C.
  # The wait differs by DNS mode:
  #   delegation — DNS-01 wildcard cert; needs the NS delegation to point here.
  #   connected  — the same wildcard, through the DNS provider's API.
  #   ondemand   — no propagation to wait on; Caddy issues a cert per hostname
  #                on first request, so the probe itself warms console's cert.
  echo
  TLS_OK=0
  TLS_SKIPPED=0
  TLS_LAST_ERR=""
  if $LOCAL_INSTALL; then
    # Caddy signs these itself, at once; there is no authority to wait on.
    TLS_SKIPPED=1
  elif [[ "$EDGE_DEFERRED" == "true" ]]; then
    # Nothing to wait for: Meshploy's Caddy is not running, and every
    # certificate on this server still belongs to the platform holding the
    # ports. Cutover carries them across.
    info "Certificates stay with the platform being migrated until cutover."
    TLS_SKIPPED=1
  elif [[ "$DNS_MODE" == "ondemand" ]] && ! $DNS_CONNECTED; then
    echo -e "  ${YELLOW}On-demand TLS: Caddy issues a certificate per hostname on first request.${RESET}"
    echo -e "  ${YELLOW}Make sure the wildcard A record is live:  *.${DOMAIN} → ${PUBLIC_IP}${RESET}"
    echo
    TLS_MAX_WAIT=60    # no propagation delay — the first request triggers issuance
    TLS_INTERVAL=5
    TLS_WAITED=0
    while [[ $TLS_WAITED -lt $TLS_MAX_WAIT ]]; do
      # A strict (cert-validating) request both probes readiness and triggers
      # issuance for console.${DOMAIN}.
      if curl -sf --max-time 5 "https://console.${DOMAIN}" -o /dev/null 2>/dev/null; then
        TLS_OK=1
        break
      fi
      sleep $TLS_INTERVAL
      TLS_WAITED=$((TLS_WAITED + TLS_INTERVAL))
      MINS=$((TLS_WAITED / 60)); SECS=$((TLS_WAITED % 60))
      if $IS_TTY; then
        printf "\r  ${CYAN}→${RESET}  Waiting for TLS… %02d:%02d elapsed" "$MINS" "$SECS"
      elif (( TLS_WAITED % 15 == 0 )); then
        info "$(printf 'Waiting for TLS… %02d:%02d elapsed' "$MINS" "$SECS")"
      fi
    done
    echo
  else
    # DNS-01 only succeeds once Let's Encrypt can reach the challenge record,
    # so the NS delegation has to point at this server first. When it did not,
    # the old five-minute wait could only fail, and the browser installer runs
    # with --auto, which skips the pre-install NS check, so nothing had checked
    # it. Check it here and skip the wait when it is not in place: Caddy keeps
    # retrying on its own, so the certificate still arrives once DNS catches up.
    # A connected provider answers the challenge itself, with nothing to wait on.
    if $DNS_CONNECTED || ns_points_here "$DOMAIN" "$PUBLIC_IP"; then
      $DNS_CONNECTED || info "NS delegation for ${DOMAIN} points here."
      info "Requesting the wildcard certificate (usually about a minute)."
      info "Press Ctrl+C to skip; the certificate finishes in the background."
      TLS_MAX_WAIT=300
      TLS_INTERVAL=5
      TLS_WAITED=0
      TLS_STAGE=""
      TLS_BEAT=0
      while [[ $TLS_WAITED -lt $TLS_MAX_WAIT ]]; do
        if curl -sf --max-time 5 "https://console.${DOMAIN}" -o /dev/null 2>/dev/null; then
          TLS_OK=1
          break
        fi
        # Caddy's actual progress on the wildcard rather than a counter: where
        # it is in the ACME exchange, and its error if an attempt fails. A
        # failure does not end the wait; Caddy retries, and with the delegation
        # confirmed above a failed attempt is usually propagation catching up.
        mapfile -t TLS_EV < <(caddy_cert_stage "*.${DOMAIN}")
        if [[ -n "${TLS_EV[0]:-}" && "${TLS_EV[0]}" != "$TLS_STAGE" ]]; then
          TLS_STAGE="${TLS_EV[0]}"
          TLS_BEAT=$TLS_WAITED
          info "*.${DOMAIN}: ${TLS_STAGE}"
        fi
        if [[ -n "${TLS_EV[1]:-}" && "${TLS_EV[1]}" != "$TLS_LAST_ERR" ]]; then
          TLS_LAST_ERR="${TLS_EV[1]}"
          warn "Caddy: ${TLS_LAST_ERR}"
        fi
        if (( TLS_WAITED - TLS_BEAT >= 30 )); then
          TLS_BEAT=$TLS_WAITED
          info "still ${TLS_STAGE:-waiting for Caddy to start the request} ($(printf '%02d:%02d' $((TLS_WAITED / 60)) $((TLS_WAITED % 60))) elapsed)"
        fi
        sleep "$TLS_INTERVAL"
        TLS_WAITED=$((TLS_WAITED + TLS_INTERVAL))
      done
    else
      TLS_SKIPPED=1
      warn "The NS delegation for ${DOMAIN} does not point at this server yet, so its"
      warn "certificate cannot be issued. Public DNS returns: ${TLS_NS_SEEN:-no NS records}"
      warn "Add these where the parent zone of ${DOMAIN} is hosted, the A record first:"
      echo -e "         ${CYAN}ns1.${DOMAIN}${RESET}   A    ${CYAN}${PUBLIC_IP}${RESET}"
      echo -e "         ${CYAN}${DOMAIN}${RESET}       NS   ${CYAN}ns1.${DOMAIN}${RESET}"
      warn "Caddy keeps retrying, so the certificate is issued once they propagate."
    fi
  fi

  if [[ $TLS_OK -eq 1 ]]; then
    success "TLS certificate issued — ${CYAN}https://console.${DOMAIN}${RESET} is live!"
  elif [[ "$DNS_MODE" == "ondemand" ]] && ! $DNS_CONNECTED; then
    warn "Certificate not confirmed yet — it will be issued on first visit once the"
    warn "wildcard A record (*.${DOMAIN} → ${PUBLIC_IP}) has propagated."
    warn "Monitor: $COMPOSE_CMD logs -f caddy"
  elif [[ "$EDGE_DEFERRED" == "true" ]]; then
    : # already said, and Caddy is not running to have logs worth watching
  elif $LOCAL_INSTALL; then
    : # certificates from this machine's own authority, issued at start
  elif [[ $TLS_SKIPPED -eq 1 ]]; then
    warn "Skipped the certificate wait. Monitor: $COMPOSE_CMD logs -f caddy"
  else
    warn "TLS not confirmed after ${TLS_MAX_WAIT}s — still provisioning in background."
    if [[ -n "$TLS_LAST_ERR" ]]; then
      warn "Caddy's last error for *.${DOMAIN}: ${TLS_LAST_ERR}"
    fi
    warn "Monitor: $COMPOSE_CMD logs -f caddy"
  fi

# =============================================================================
#  WORKER
# =============================================================================
elif [[ "$NODE_TYPE" == "edge" ]]; then
  # ===========================================================================
  #  EDGE: the cluster's server, for a platform that runs on another machine
  # ===========================================================================
  # The platform (API, console, Postgres, Headscale) runs elsewhere and reaches
  # this cluster only through the cluster agent installed here, over the mesh.
  # This server keeps what visitors and the cluster need from it: Caddy,
  # CoreDNS, the proxy and the registry, and the k3s server.
  header "Edge configuration"
  [[ -f "$SCRIPT_DIR/docker-compose.edge.yml" ]] \
    || die "The edge's compose file is missing: run the install through get.sh, which fetches it."
  [[ -n "${MESHPLOY_API_URL:-}" ]] || die "The platform did not say where its API answers on the mesh."
  # Its address on the mesh, the only caller the cluster agent answers.
  PLATFORM_MESH_IP="$(echo "$MESHPLOY_API_URL" | sed -E 's|^https?://||; s|[:/].*$||')"

  # A re-run finds its own k3s, Caddy and CoreDNS on these ports.
  if ! $REINSTALL && [[ "$(read_env MESHPLOY_INSTALL)" != "edge" ]]; then
    for _port in 80 443 53 6443; do
      if port_in_use "$_port"; then
        die "Port ${_port} is already in use on this server, and the edge needs it. Free it and re-run."
      fi
    done
    success "Ports 80, 443, 53 and 6443 are free"
  fi

  # The public ports, and what the firewall was found to be (FIREWALL_STATE).
  if command -v ufw &>/dev/null && ufw status 2>/dev/null | grep -q "Status: active"; then
    for _p in 80/tcp 443/tcp 53/tcp 53/udp; do
      ufw allow "$_p" comment "Meshploy" >/dev/null 2>&1 || true
    done
    FIREWALL_STATE="ufw"
    success "UFW: 80/tcp, 443/tcp, 53 (TCP+UDP) opened"
  elif command -v firewall-cmd &>/dev/null && firewall-cmd --state 2>/dev/null | grep -q "running"; then
    firewall-cmd --permanent --add-service=http  >/dev/null 2>&1 || true
    firewall-cmd --permanent --add-service=https >/dev/null 2>&1 || true
    firewall-cmd --permanent --add-service=dns   >/dev/null 2>&1 || true
    firewall-cmd --reload >/dev/null 2>&1
    FIREWALL_STATE="firewalld"
    success "firewalld: http, https, dns opened"
  else
    FIREWALL_STATE="none"
    info "No active firewall detected: skipping public port rules."
  fi
  FIREWALL_CHECKED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

  PUBLIC_IP="${PUBLIC_IP:-$(curl -4 -fsSL --max-time 10 https://ifconfig.me 2>/dev/null || true)}"
  [[ -n "$PUBLIC_IP" ]] || die "This server's public address could not be found: set PUBLIC_IP and re-run."
  success "Public address: ${BOLD}${PUBLIC_IP}${RESET}"

  # ── The mesh ────────────────────────────────────────────────────────────────
  header "Installing the mesh"
  mesh_install
  NODE_HOSTNAME="$(hostname -s | tr '[:upper:]' '[:lower:]' | tr '_' '-')"
  join_mesh
  MESH_IP="$MESH_IP_ASSIGNED"

  # Caddy and CoreDNS bind the mesh address, which after a reboot exists only
  # once the mesh is up again.
  if [[ "$(sysctl -n net.ipv4.ip_nonlocal_bind 2>/dev/null || echo 0)" != "1" ]]; then
    echo "net.ipv4.ip_nonlocal_bind = 1" > /etc/sysctl.d/99-meshploy-nonlocal-bind.conf
    sysctl -q -w net.ipv4.ip_nonlocal_bind=1 || true
  fi

  # ── k3s server ──────────────────────────────────────────────────────────────
  # The mesh is up already, so the pod network and published ports are pinned
  # to it from the first start (a gateway has to do this afterwards).
  header "Installing k3s"
  cap_journal
  configure_pod_dns
  configure_image_cleanup
  mkdir -p /etc/rancher/k3s
  printf 'mirrors:\n  "%s:5000":\n    endpoint:\n      - "http://%s:5000"\n' "$MESH_IP" "$MESH_IP" \
    > /etc/rancher/k3s/registries.yaml
  if command -v k3s &>/dev/null && systemctl is-active --quiet k3s 2>/dev/null; then
    success "k3s server already running: $(k3s --version | head -1)"
  else
    _K3S_RELEASE="$(validated_k3s)" || exit 1
    curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION="$_K3S_RELEASE" INSTALL_K3S_EXEC="--disable=traefik --disable=servicelb --node-ip=${MESH_IP} --flannel-iface=${MESH_IFACE} --tls-san=${MESH_IP} --secrets-encryption --kube-proxy-arg=nodeport-addresses=${NODEPORT_CIDRS}" sh - \
      || die "k3s did not install. Check: journalctl -u k3s"
    success "k3s server installed and started"
  fi
  _K3S_WAITED=0
  until k3s kubectl get --raw='/readyz' &>/dev/null; do
    sleep 3; _K3S_WAITED=$((_K3S_WAITED+3))
    [[ $_K3S_WAITED -ge 120 ]] && die "k3s is not ready after 120s. Check: journalctl -u k3s"
    wait_dot "Waiting for k3s" "$_K3S_WAITED"
  done
  success "k3s is ready"

  # ── .env ────────────────────────────────────────────────────────────────────
  # What the host agent reports to the platform (facts.json) and what the
  # edge's compose file reads.
  header "Writing configuration files"
  choose_local_port PROXY_PORT 8081
  set_env MESHPLOY_INSTALL     "edge"
  set_env COMPOSE_FILE         "docker-compose.edge.yml"
  set_env PUBLIC_IP            "${PUBLIC_IP}"
  set_env MESH_IP              "${MESH_IP}"
  set_env GATEWAY_HOSTNAME     "$(hostname)"
  set_env MESHPLOY_API_URL     "${MESHPLOY_API_URL}"
  set_env CONTAINER_RUNTIME    "${CONTAINER_RUNTIME}"
  set_env FIREWALL_STATE       "${FIREWALL_STATE}"
  set_env FIREWALL_CHECKED_AT  "${FIREWALL_CHECKED_AT}"
  set_env NODEPORT_ADDRESSES   "${NODEPORT_CIDRS}"
  set_env PROXY_PORT           "${PROXY_PORT}"
  set_env MESHPLOY_CHANNEL     "${MESHPLOY_CHANNEL:-latest}"
  success "Wrote $(pwd)/.env"

  # ── The registry and the host agent ─────────────────────────────────────────
  # Up before registering: the platform reads the host agent's report the
  # moment the agent is set, and hands it the domains to serve.
  header "Starting the registry and the host agent"
  $COMPOSE_CMD -f docker-compose.edge.yml up -d registry || die "The registry did not start."
  ensure_cli
  "$MESHPLOY_CLI" host start >/dev/null || die "The host agent did not start. Check: journalctl -u meshployd"
  success "Registry and host agent running"

  # ── The cluster agent ───────────────────────────────────────────────────────
  # Holds this cluster's credential and answers the platform's API alone, over
  # the mesh. Its key never leaves this machine.
  header "Starting the cluster agent"
  "$MESHPLOY_CLI" install cluster-agent ${MESHPLOY_CLUSTER_AGENT_FROM:+--from "$MESHPLOY_CLUSTER_AGENT_FROM"} \
    || die "The cluster agent could not be installed."
  /usr/local/bin/meshploy-cluster-agent init >/dev/null || die "The cluster agent's identity could not be made."
  cat > /etc/systemd/system/meshploy-cluster-agent.service <<AGENTUNIT
[Unit]
Description=Meshploy cluster agent: the platform's API reaches this cluster through it
Wants=meshploy-tailscaled.service k3s.service
After=meshploy-tailscaled.service k3s.service

[Service]
ExecStart=/usr/local/bin/meshploy-cluster-agent serve -listen ${MESH_IP}:7443 -api ${PLATFORM_MESH_IP}
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
AGENTUNIT
  systemctl daemon-reload
  systemctl enable meshploy-cluster-agent >/dev/null 2>&1
  systemctl restart meshploy-cluster-agent
  success "Cluster agent serving the platform at ${MESH_IP}:7443"

  # ── Registration ────────────────────────────────────────────────────────────
  header "Registering with the platform"
  _REG_WAITED=0
  until curl -s --max-time 4 -o /dev/null "${MESHPLOY_API_URL}/health"; do
    sleep 5; _REG_WAITED=$((_REG_WAITED+5))
    [[ $_REG_WAITED -ge 60 ]] && die "The platform's API is not reachable at ${MESHPLOY_API_URL} over the mesh."
  done
  # Registered already, by a run that failed after it: the token is spent, and
  # the node and its secret are this machine's.
  NODE_ID="$(sed -n 's/^NODE_ID=//p' /etc/meshploy/node.conf 2>/dev/null || true)"
  if [[ -n "$NODE_ID" && -s /var/lib/meshploy/cluster-agent/node-secret ]]; then
    info "Already registered as node ${NODE_ID}"
  else
    _AGENT_OUT="$(/usr/local/bin/meshploy-cluster-agent register -api-url "$MESHPLOY_API_URL" \
      -token "$PROVISION_TOKEN" -name "$NODE_HOSTNAME" -mesh-ip "$MESH_IP" 2>&1)" \
      || die "Registration was refused: ${_AGENT_OUT}"
    NODE_ID="$(echo "$_AGENT_OUT" | sed -n 's/^registered as node \([0-9a-f-]*\);.*/\1/p')"
    [[ -n "$NODE_ID" ]] || die "Registration did not say which node this is: ${_AGENT_OUT}"
  fi
  set_env NODE_ID "$NODE_ID"
  mkdir -p /etc/meshploy
  printf 'NODE_ID=%s\nNODE_NAME=%s\nMESHPLOY_API_URL=%s\nNODE_SECRET=%s\n' \
    "$NODE_ID" "$NODE_HOSTNAME" "$MESHPLOY_API_URL" "$(cat /var/lib/meshploy/cluster-agent/node-secret)" \
    > /etc/meshploy/node.conf
  chmod 600 /etc/meshploy/node.conf
  success "Registered as node ${NODE_ID}; the platform reaches this cluster through the agent"

  # ── The edge ────────────────────────────────────────────────────────────────
  header "Starting the edge"
  $COMPOSE_CMD -f docker-compose.edge.yml up -d proxy || die "The proxy did not start."
  success "Proxy running, taking its routes from the platform"
  # Caddy and CoreDNS start once the platform has handed this edge its domains:
  # their configuration is rendered from them, by the host agent.
  info "Waiting for the platform to hand this edge its domains…"
  _EDGE_WAITED=0
  until [[ -f /var/lib/meshploy/host/state/edge.json ]] && [[ -n "$($COMPOSE_CMD -f docker-compose.edge.yml ps -q caddy 2>/dev/null)" ]]; do
    sleep 5; _EDGE_WAITED=$((_EDGE_WAITED+5))
    if [[ $_EDGE_WAITED -ge 180 ]]; then
      warn "No domains have arrived yet. The edge starts serving once the platform has a verified domain;"
      warn "nothing here needs re-running. Check: meshploy host status"
      break
    fi
    wait_dot "Waiting for the edge's domains" "$_EDGE_WAITED"
  done
  [[ -f /var/lib/meshploy/host/state/edge.json ]] && success "The edge serves the platform's domains"

  install_node_exporter_on_mesh "$MESH_IP"

  # The platform upgrades this edge release by release: it queues the request
  # through the cluster agent, and the updater runs it here.
  if "$MESHPLOY_CLI" updater start >/dev/null; then
    success "The platform can upgrade this edge"
  else
    warn "Could not let the platform upgrade this edge; retry with: sudo meshploy updater start"
  fi

  echo
  hr
  echo -e "  ${BOLD}${GREEN}✔  The edge is ready${RESET}"
  hr
  echo -e "  ${BOLD}Node${RESET}       ${CYAN}${NODE_HOSTNAME}${RESET}"
  echo -e "  ${BOLD}Mesh IP${RESET}    ${CYAN}${MESH_IP}${RESET}"
  echo -e "  ${BOLD}Public IP${RESET}  ${CYAN}${PUBLIC_IP}${RESET}"
  echo -e "  ${BOLD}Platform${RESET}   ${CYAN}${MESHPLOY_API_URL}${RESET}"
  hr

elif [[ "$NODE_TYPE" == "worker" ]]; then

  header "Worker configuration"

  # ── One command, no questions ───────────────────────────────────────────────
  # With a provisioning token, provision_with_token has already answered
  # everything below that would otherwise be typed.
  if [[ -n "$PROVISION_TOKEN" ]]; then
    : # provisioned before the node type was chosen
  else
    ask HEADSCALE_URL  "Master's Headscale URL (e.g. https://headscale.meshploy.example.com)"
    ask_secret PREAUTH_KEY "Pre-auth key (generated on the master node)"

    echo
    hr
    echo -e "  ${BOLD}Summary${RESET}"
    hr
    echo -e "  Headscale URL  ${CYAN}${HEADSCALE_URL}${RESET}"
    echo -e "  Pre-auth key   ${CYAN}${PREAUTH_KEY:0:8}…${RESET} (truncated for display)"
    hr
    echo
    if ! ask_yn "Proceed?"; then
      die "Aborted."
    fi
  fi

  # ── Install the mesh ────────────────────────────────────────────────────────
  header "Installing the mesh"
  mesh_install

  # ── Derive a hostname from the machine's hostname ───────────────────────────
  NODE_HOSTNAME="$(hostname -s | tr '[:upper:]' '[:lower:]' | tr '_' '-')"
  if [[ -z "$PROVISION_TOKEN" ]]; then
    ask NODE_HOSTNAME "Hostname for this node in the mesh" "$NODE_HOSTNAME"

    # ── Node registration token ───────────────────────────────────────────────
    # After joining the mesh, the worker can reach the master API directly over
    # WireGuard (100.64.0.1:4000) without going through the public internet.
    # The registration token is generated in the Meshploy dashboard → Cluster.
    echo
    echo -e "  ${BOLD}Node registration token${RESET}"
    echo -e "  Find it in the Meshploy dashboard under ${CYAN}Cluster → Add a node${RESET}."
    echo
    ask_secret MESHPLOY_TOKEN "Node registration token (mreg-...)"

    MESHPLOY_API_URL="${MESHPLOY_API_URL:-http://100.64.0.1:4000}"
    ask MESHPLOY_API_URL "Meshploy API URL (mesh)" "$MESHPLOY_API_URL"
  else
    # The machine names itself, and the gateway said where its API answers.
    MESHPLOY_API_URL="${MESHPLOY_API_URL:-http://100.64.0.1:4000}"
    info "Node name: ${BOLD}${NODE_HOSTNAME}${RESET} (this machine's hostname)"
  fi

  # ── Join the mesh ───────────────────────────────────────────────────────────
  join_mesh

  # ── Node role selection ──────────────────────────────────────────────────────
  echo
  # Preset by --role=<role> or MESHPLOY_NODE_ROLE, as the console's install
  # command and `meshploy node init --role` do; asked otherwise.
  NODE_ROLE_PRESET="${NODE_ROLE_FLAG:-${MESHPLOY_NODE_ROLE:-}}"
  if [[ -n "$NODE_ROLE_PRESET" ]]; then
    NODE_ROLE_CHOICE="$NODE_ROLE_PRESET"
  else
    echo -e "  ${BOLD}Node role${RESET}"
    echo -e "  ${CYAN}1)${RESET} workload_builder ${DIM}(default)${RESET}: runs customer workloads AND build jobs"
    echo -e "  ${CYAN}2)${RESET} workload:         customer workloads only"
    echo -e "  ${CYAN}3)${RESET} builder:          build jobs only (tainted, workloads won't land here)"
    echo -e "  ${CYAN}4)${RESET} mesh:             joins the mesh only, not the cluster; routes can reach its ports"
    echo
    ask NODE_ROLE_CHOICE "Choose role [1/2/3/4]" "1"
  fi
  case "$NODE_ROLE_CHOICE" in
    1|workload_builder) NODE_MESH_ROLE="workload_builder" ;;
    2|workload)         NODE_MESH_ROLE="workload" ;;
    3|builder)          NODE_MESH_ROLE="builder" ;;
    4|mesh)             NODE_MESH_ROLE="mesh" ;;
    *)
      # A preset is a script's intent, so a typo stops it; a typed answer falls
      # back to the default, as it always has.
      if [[ -n "$NODE_ROLE_PRESET" ]]; then
        die "Unknown node role '${NODE_ROLE_PRESET}': use workload_builder, workload, builder or mesh"
      fi
      NODE_MESH_ROLE="workload_builder" ;;
  esac
  info "Node role: ${BOLD}${NODE_MESH_ROLE}${RESET}"

  # ── Self-register with the Meshploy API ─────────────────────────────────────
  # Now on the mesh, so we can reach the master's API at its WireGuard IP.
  header "Registering node with Meshploy"

  # Wait for the API to be reachable over the WireGuard mesh.
  # After tailscale up, kernel routes may take a few seconds to propagate.
  _API_READY=0
  for _i in $(seq 1 12); do
    if curl -s --max-time 4 "${MESHPLOY_API_URL}/api/v1/auth/login" -o /dev/null 2>/dev/null; then
      _API_READY=1
      break
    fi
    [[ $_i -eq 1 ]] && info "Waiting for API to be reachable at ${MESHPLOY_API_URL}…"
    sleep 5
  done

  if [[ $_API_READY -eq 0 ]]; then
    warn "Cannot reach ${MESHPLOY_API_URL} after 60 s."
    warn "Diagnostics:"
    warn "  mesh status:       $("${MESH_CMD[@]}" status --json 2>/dev/null | python3 -c "import sys,json; s=json.load(sys.stdin); print('connected' if s.get('BackendState')=='Running' else s.get('BackendState','unknown'))" 2>/dev/null || echo 'unknown')"
    warn "  ping gateway:      $(ping -c1 -W2 100.64.0.1 &>/dev/null && echo 'ok' || echo 'FAILED')"
    warn "Auto-registration skipped. Register this node manually from the dashboard."
  else
    # Note: -f is intentionally omitted so HTTP error bodies (e.g. 401 invalid token)
    # are captured in _REG_RESPONSE and shown to the user instead of silently discarded.
    _REG_RESPONSE="$(curl -s \
      --max-time 15 \
      -X POST "${MESHPLOY_API_URL}/api/v1/nodes/self-register" \
      -H "Content-Type: application/json" \
      -d "{\"token\":\"${MESHPLOY_TOKEN}\",\"name\":\"${NODE_HOSTNAME}\",\"tailscale_ip\":\"${MESH_IP_ASSIGNED}\",\"mesh_role\":\"${NODE_MESH_ROLE}\"}" \
      2>&1 || true)"

    _NODE_ID="$(echo "$_REG_RESPONSE" | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('id',''))" 2>/dev/null || true)"
    if [[ -n "$_NODE_ID" ]]; then
      success "Node '${NODE_HOSTNAME}' registered in Meshploy (role: ${NODE_MESH_ROLE})"
      # Save node identity so uninstall.sh can self-deregister via the API.
      # A provisioning token is spent by the registration it just made, so it
      # can never prove anything again: what proves this node later is the
      # per-node secret that registration hands back, once.
      _NODE_SECRET="$(echo "$_REG_RESPONSE" | python3 -c "import sys,json; print(json.load(sys.stdin).get('node_secret',''))" 2>/dev/null || true)"
      sudo mkdir -p /etc/meshploy
      printf 'NODE_ID=%s\nNODE_NAME=%s\nMESHPLOY_API_URL=%s\nMESHPLOY_TOKEN=%s\nNODE_SECRET=%s\n' \
        "${_NODE_ID}" "${NODE_HOSTNAME}" "${MESHPLOY_API_URL}" "${MESHPLOY_TOKEN}" "${_NODE_SECRET}" \
        | sudo tee /etc/meshploy/node.conf > /dev/null
      sudo chmod 600 /etc/meshploy/node.conf
      success "Node identity saved to /etc/meshploy/node.conf"

      # Registration is the moment this machine has proved it is on the mesh,
      # so it is where the cluster's join token is handed over. Without this a
      # one-command install got the node onto the mesh and then stopped at the
      # k3s step with nothing to answer it with.
      K3S_JOIN_TOKEN="${K3S_JOIN_TOKEN:-$(echo "$_REG_RESPONSE" | python3 -c "import sys,json; print(json.load(sys.stdin).get('k3s_token',''))" 2>/dev/null || true)}"
      _REG_K3S_URL="$(echo "$_REG_RESPONSE" | python3 -c "import sys,json; print(json.load(sys.stdin).get('k3s_server_url',''))" 2>/dev/null || true)"
      [[ -n "$_REG_K3S_URL" ]] && K3S_SERVER_URL="${K3S_SERVER_URL:-$_REG_K3S_URL}"
      # The release the gateway's server runs. Left to itself get.k3s.io
      # installs the day's stable, and a worker joining months later ran a
      # newer Kubernetes than its control plane, which is not supported.
      K3S_VERSION="${K3S_VERSION:-$(echo "$_REG_RESPONSE" | python3 -c "import sys,json; print(json.load(sys.stdin).get('k3s_version',''))" 2>/dev/null || true)}"
      _REG_K3S_ERR="$(echo "$_REG_RESPONSE" | python3 -c "import sys,json; print(json.load(sys.stdin).get('k3s_join_error',''))" 2>/dev/null || true)"
    else
      warn "Auto-registration failed. You can register manually in the dashboard."
      warn "API response: ${_REG_RESPONSE:-<no response>}"
    fi
  fi

  # ── Optionally join k3s cluster ─────────────────────────────────────────────
  echo
  if [[ "$NODE_MESH_ROLE" == "mesh" ]]; then
    info "Mesh-only node: not joining the k3s cluster. Routes can reach its ports over the mesh."
  elif [[ -n "$PROVISION_TOKEN" && -z "${K3S_JOIN_TOKEN:-}" ]]; then
    # Provisioned, but registration did not hand a join token back: the gateway
    # has no cluster, or could not read its token. Saying so beats dying on a
    # prompt nobody is there to answer.
    warn "No k3s join token came back from the gateway, so this node stays on the mesh only."
    [[ -n "${_REG_K3S_ERR:-}" ]] && warn "The gateway said: ${_REG_K3S_ERR}"
    warn "Join it later from the dashboard → Cluster, or re-run without --token."
  elif ask_yn "Join this node to the k3s cluster now?"; then
    ask_secret K3S_JOIN_TOKEN "k3s node token (from master summary or dashboard → Cluster)"
    K3S_SERVER_URL="${K3S_SERVER_URL:-https://100.64.0.1:6443}"
    ask K3S_SERVER_URL "k3s server URL" "$K3S_SERVER_URL"

    # Extract host+port from the server URL to test reachability before installing.
    _K3S_HOST="$(echo "$K3S_SERVER_URL" | sed 's|https\?://||' | cut -d/ -f1 | cut -d: -f1)"
    _K3S_PORT="$(echo "$K3S_SERVER_URL" | sed 's|https\?://||' | cut -d/ -f1 | cut -s -d: -f2)"
    _K3S_PORT="${_K3S_PORT:-6443}"

    if ! (echo >/dev/tcp/"$_K3S_HOST"/"$_K3S_PORT") 2>/dev/null; then
      warn "Cannot reach k3s server at ${_K3S_HOST}:${_K3S_PORT} over the mesh."
      warn "Diagnostics:"
      warn "  ping gateway: $(ping -c1 -W2 "$_K3S_HOST" &>/dev/null && echo 'ok' || echo 'FAILED')"
      warn "  If ping fails, the WireGuard route to the master is not yet active."
      warn "  Try: sudo ${MESH_CMD[*]} status   and   sudo ${MESH_CMD[*]} ping ${_K3S_HOST}"
      if ! ask_yn "Proceed anyway?"; then
        info "Skipped. Re-run the script or join manually later."
      else
        _do_k3s_join=1
      fi
    else
      _do_k3s_join=1
    fi

    if [[ "${_do_k3s_join:-0}" -eq 1 ]]; then
      header "Joining k3s cluster"
      # Before the agent starts, so its kubelet picks the file up on first boot.
      # A worker needs this at least as much as the server: its pods are the ones
      # that inherit the mesh search domains and resolve the whole internet to
      # the gateway.
      configure_pod_dns
      configure_image_cleanup
      if [[ -n "${K3S_VERSION:-}" ]]; then
        info "Installing k3s agent ${K3S_VERSION}, the gateway's release, and joining ${K3S_SERVER_URL}…"
      else
        warn "The gateway did not say which k3s it runs: installing today's stable release, which may be newer than the gateway's."
        info "Installing k3s agent and joining ${K3S_SERVER_URL}…"
      fi
      if ! curl -sfL https://get.k3s.io | \
          sudo INSTALL_K3S_VERSION="${K3S_VERSION:-}" \
          K3S_URL="$K3S_SERVER_URL" \
          K3S_TOKEN="$K3S_JOIN_TOKEN" \
          K3S_NODE_NAME="$NODE_HOSTNAME" \
          sh -s - agent \
            --node-ip="${MESH_IP_ASSIGNED}" \
            --flannel-iface="$MESH_IFACE" \
            --kube-proxy-arg=nodeport-addresses="$NODEPORT_CIDRS"; then
        error "k3s agent install failed."
        warn "Last log lines:"
        journalctl -u k3s-agent --no-pager -n 20 2>/dev/null || true
        die "Fix the error above and re-run: curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=\"${K3S_VERSION:-}\" K3S_URL=\"${K3S_SERVER_URL}\" K3S_TOKEN=\"<token>\" sh -s - agent"
      fi

      # Wait for the agent to come up
      MAX_K3S_WAIT=30; K3S_WAITED=0
      until sudo systemctl is-active --quiet k3s-agent 2>/dev/null; do
        sleep 2; K3S_WAITED=$((K3S_WAITED+2))
        [[ $K3S_WAITED -ge $MAX_K3S_WAIT ]] && { warn "k3s-agent not active yet — check: journalctl -u k3s-agent"; break; }
        wait_dot "Waiting for the k3s agent" "$K3S_WAITED"
      done
      echo
      sudo systemctl is-active --quiet k3s-agent \
        && success "k3s agent is running — node joined the cluster" \
        || warn "k3s agent may still be starting. Check: systemctl status k3s-agent"

      # ── Configure containerd to trust the built-in registry (HTTP) ───────────
      # _K3S_HOST is the gateway mesh IP extracted from K3S_SERVER_URL above.
      info "Configuring containerd registry mirror for built-in registry…"
      sudo mkdir -p /etc/rancher/k3s
      printf 'mirrors:\n  "%s:5000":\n    endpoint:\n      - "http://%s:5000"\n' \
        "${_K3S_HOST}" "${_K3S_HOST}" | sudo tee /etc/rancher/k3s/registries.yaml > /dev/null
      success "Wrote /etc/rancher/k3s/registries.yaml (mirror: ${_K3S_HOST}:5000)"
      sudo systemctl restart k3s-agent
      success "k3s-agent restarted to pick up registry config"
    fi
  else
    info "Skipped. You can join the cluster later from the Meshploy dashboard → Cluster."
  fi

  # ── Install node_exporter (metrics) ─────────────────────────────────────────
  install_node_exporter_on_mesh "$MESH_IP_ASSIGNED"

  if [[ "$NODE_MESH_ROLE" != "mesh" ]] && systemctl is-active --quiet k3s-agent 2>/dev/null; then
    prepare_sandbox
  fi

  echo
  hr
  if [[ "$NODE_MESH_ROLE" == "mesh" ]]; then
    echo -e "  ${BOLD}${GREEN}✔  Mesh-only node is ready!${RESET}"
  else
    echo -e "  ${BOLD}${GREEN}✔  Worker node is ready!${RESET}"
  fi
  hr
  echo -e "  ${BOLD}Node${RESET}       ${CYAN}${NODE_HOSTNAME}${RESET}"
  echo -e "  ${BOLD}Mesh IP${RESET}    ${CYAN}${MESH_IP_ASSIGNED}${RESET}"
  echo
  echo -e "  ${BOLD}Next steps${RESET}"
  echo -e "    1. Check connectivity from master:  meshploy mesh ping ${NODE_HOSTNAME}"
  echo -e "    2. View node in dashboard:          ${CYAN}Nodes → ${NODE_HOSTNAME}${RESET}"
  if [[ "$NODE_MESH_ROLE" == "mesh" ]]; then
    echo -e "    3. Route to a port on it:           ${CYAN}Project → Routes → New route → Node + port${RESET}"
  fi
  hr

fi
