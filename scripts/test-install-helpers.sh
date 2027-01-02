#!/usr/bin/env bash
# Exercises the parts of deploy/install.sh that decide what a *re-run* does to
# a server that is already installed.
#
# This is not a style check. Re-running the installer used to mint a new
# POSTGRES_PASSWORD, ENCRYPTION_KEY and JWT_SECRET and rewrite .env from a fixed
# list, which leaves the API unable to log in to its own database, every stored
# credential unreadable, and an Enterprise server back on the Community images.
# None of that is visible from reading the script, and the only other way to
# find it is on a real server, so the behaviour is pinned here.
#
# The helpers are sourced out of install.sh rather than copied, so a change to
# them is a change to what this tests.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# Everything from read_env down to the next section of the installer.
awk '/^# read_env <key>/, /^# port_in_use <port>/' "$ROOT/deploy/install.sh" \
  | sed '$d' > "$WORK/helpers.sh"
grep -q 'set_env()' "$WORK/helpers.sh" || { echo "could not extract the helpers from install.sh"; exit 1; }

cd "$WORK"
# shellcheck disable=SC1091
source ./helpers.sh

fail=0
check() {
  if [[ "$2" == "$3" ]]; then
    echo "  ok   $1"
  else
    echo "  FAIL $1: got [$2] want [$3]"
    fail=1
  fi
}

# An installed Enterprise server, pinned to the edge channel, with a Headscale
# API key someone filled in by hand.
cat > .env <<'ENV'
DOMAIN=old.example.com
POSTGRES_PASSWORD=keepme-pg
JWT_SECRET=keepme-jwt
ENCRYPTION_KEY=keepme-enc
SETUP_TOKEN=ms_abc
MESHPLOY_CHANNEL=main
MESHPLOY_API_IMAGE=ghcr.io/meshploy/api-ee:latest
MESHPLOY_WEB_IMAGE=ghcr.io/meshploy/web-ee:latest
GHCR_USER=someone
HEADSCALE_API_KEY=filled-in-by-hand
ENV

echo "the installer reads the secrets back instead of generating new ones"
check "postgres password" "$(read_env POSTGRES_PASSWORD)" "keepme-pg"
check "encryption key"    "$(read_env ENCRYPTION_KEY)"    "keepme-enc"
check "a missing key is empty, not an error" "$(read_env NOPE)" ""

echo "a re-run updates what it owns and leaves the rest"
set_env DOMAIN "new.example.com"
set_env K3S_TOKEN "K10abc::server:sec/ret+with|delimiters"
set_env FIREWALL_STATE "ufw"
grep -q '^HEADSCALE_API_KEY=' .env || set_env HEADSCALE_API_KEY ""

check "domain updated"                "$(read_env DOMAIN)"             "new.example.com"
check "a value with delimiters survives" "$(read_env K3S_TOKEN)"       "K10abc::server:sec/ret+with|delimiters"
check "an absent key is appended"     "$(read_env FIREWALL_STATE)"     "ufw"
check "Enterprise api image kept"     "$(read_env MESHPLOY_API_IMAGE)" "ghcr.io/meshploy/api-ee:latest"
check "Enterprise web image kept"     "$(read_env MESHPLOY_WEB_IMAGE)" "ghcr.io/meshploy/web-ee:latest"
check "registry user kept"            "$(read_env GHCR_USER)"          "someone"
check "edge channel not reset"        "$(read_env MESHPLOY_CHANNEL)"   "main"
check "secrets untouched"             "$(read_env JWT_SECRET)"         "keepme-jwt"
check "hand-filled key not blanked"   "$(read_env HEADSCALE_API_KEY)"  "filled-in-by-hand"
check ".env stays readable by root alone" "$(stat -c %a .env)"         "600"
check "no temporary copy left behind" "$(ls .env.?????? 2>/dev/null | wc -l)" "0"

echo "a setting whose absence is the default can be taken out"
set_env STUN_BIND "0.0.0.0"
unset_env STUN_BIND
check "the key is gone"               "$(grep -c '^STUN_BIND=' .env)"  "0"
check "the rest is kept"              "$(read_env JWT_SECRET)"         "keepme-jwt"
unset_env NEVER_SET
check "taking out an absent key changes nothing" "$(read_env DOMAIN)"  "new.example.com"
check ".env still readable by root alone" "$(stat -c %a .env)"         "600"

# A first run interrupted while it installed Docker leaves it without Compose, or
# stopped. Either way the installer stops and shows the commands that finish it.
awk '/^# ── Container runtime detection/, /^cd "\$SCRIPT_DIR"/' "$ROOT/deploy/install.sh" \
  | sed '$d' > "$WORK/runtime.sh"
grep -q 'HOST_GATEWAY_IP=' "$WORK/runtime.sh" || { echo "could not extract the runtime section from install.sh"; exit 1; }

# fixes_for <a docker command that fails> - the commands shown, "|" between them
fixes_for() {
  (
    die() { echo "$*"; exit 1; }
    success() { :; }
    docker() { [[ "$*" != "$broken"* ]] && echo "ok"; }
    broken="$1"
    # shellcheck disable=SC1091
    source "$WORK/runtime.sh"
    echo "sudo systemctl: the install went on"
  ) | grep -oE '(sudo (dpkg|systemctl)|curl ).*' | paste -sd'|' -
}

echo "an interrupted Docker install says how to finish it"
check "Compose missing" "$(fixes_for "compose version")" \
  "sudo dpkg --configure -a    # Debian and Ubuntu only|curl -fsSL https://get.docker.com | sudo sh|sudo systemctl enable --now docker"
check "Docker stopped"  "$(fixes_for "network inspect")" "sudo systemctl enable --now docker"

# pod_network <cni0's MTU, or none> - beside a mesh interface of 1280
pod_network() {
  rm -rf net; mkdir -p net/cni0 net/mesh0; echo 1280 > net/mesh0/mtu
  [[ "$1" == none ]] || echo "$1" > net/cni0/mtu
  MESH_IFACE=mesh0 pods_fit_mesh net && echo "kept" || echo "redone"
}
echo "a k3s left half bound to the mesh is bound again"
check "pods that fit the mesh"       "$(pod_network 1230)" "kept"
check "pods sized for the host"      "$(pod_network 1450)" "redone"
check "no pod network yet"           "$(pod_network none)" "redone"

# port_check [container]... - with those of Meshploy's edge up, and every port taken
awk '/^  # ── Port availability/, /^  # ── Open required/' "$ROOT/deploy/install.sh" > "$WORK/ports.sh"
grep -q 'port_in_use' "$WORK/ports.sh" || { echo "could not extract the port check from install.sh"; exit 1; }
port_check() {
  (
    up=("$@") REINSTALL=false LOCAL_INSTALL=false EDGE_DEFERRED=false CONTAINER_RUNTIME=runtime
    runtime() { for _ in "${up[@]}"; do echo id; done; }
    port_in_use() { true; }
    existing_edge_detected() { false; }
    ask_yn() { false; }
    warn() { :; }
    die() { echo "refused"; exit 1; }
    # shellcheck disable=SC1091
    source "$WORK/ports.sh"
    echo "goes on"
  ) || true
}
echo "Meshploy's own edge does not stop a re-run, anything else on its ports does"
check "its own edge is running"      "$(port_check caddy coredns)" "goes on"
check "its Caddy is not"             "$(port_check coredns)"       "refused"
check "nothing of it is"             "$(port_check)"               "refused"

# The DNS question, from the domain to DNS_MODE, with public DNS and the CLI
# stood in for. dns_question <ns answers> <what is typed>...: the mode chosen,
# and the token kept for later if Cloudflare was connected.
awk '/^    # ── DNS mode: NS delegation/, /^  ask MESH_IP/' "$ROOT/deploy/install.sh" | sed '$d' | sed '$d' | sed '$d' > "$WORK/dns.sh"
awk '/^on_cloudflare\(\)/, /^# caddy_cert_stage/' "$ROOT/deploy/install.sh" > "$WORK/cloudflare.sh"
awk '/^ask_yn\(\)/, /^}/' "$ROOT/deploy/install.sh" > "$WORK/ask.sh"
grep -q 'Select DNS mode' "$WORK/dns.sh" && grep -q 'connect_cloudflare()' "$WORK/cloudflare.sh" \
  || { echo "could not extract the DNS question from install.sh"; exit 1; }
cat > "$WORK/cli" <<'CLI'
#!/usr/bin/env bash
# Refuses to be given the token as an argument, and accepts only "good".
[[ "$*" == *good* ]] && { echo "error: the token is an argument"; exit 1; }
[[ "$(cat)" == good ]] && { echo "The token can edit example.com."; exit 0; }
echo "error: the provider rejected the token"; exit 1
CLI
chmod +x "$WORK/cli"
dns_question() {
  local answers="$1"; shift
  rm -rf dns && mkdir dns && (
    cd dns
    BOLD="" CYAN="" RESET="" AUTO_MODE=false DNS_MODE_FLAG="" EDGE_DEFERRED="${DEFERRED:-false}"
    DOMAIN="${ASKED:-mesh.example.com}" PUBLIC_IP=203.0.113.10 MESHPLOY_CLI="$WORK/cli"
    info() { :; }; success() { :; }; warn() { :; }
    # "<name>=<nameserver>" pairs
    ns_lookup() { local p; for p in $answers; do [[ "${p%%=*}" == "$1" ]] && echo "${p#*=}"; done; true; }
    source "$WORK/ask.sh"; source "$WORK/cloudflare.sh"; source "$WORK/dns.sh"
    echo "RESULT $DNS_MODE${CF_TOKEN:+ token=$CF_TOKEN}"
  ) < <(printf '%s\n' "$@") | sed -n 's/^.*RESULT //p'
}
CF="example.com=ana.ns.cloudflare.com"
echo "a domain on Cloudflare can be connected, and nothing else is taken for one"
check "connected"                        "$(dns_question "$CF" "" good)"           "ondemand token=good"
check "a refused token is asked again"   "$(dns_question "$CF" y wrong good)"      "ondemand token=good"
check "going back leaves the usual two"  "$(dns_question "$CF" y "" 2)"            "ondemand"
check "declined, keeping delegation"     "$(dns_question "$CF" n 1)"               "delegation"
check "chosen from the list"             "$(dns_question "" 3 good)"               "ondemand token=good"
check "chosen, then gone back on"        "$(dns_question "" 3 "" 1)"               "delegation"
check "a whole zone on Cloudflare is not delegated here" \
  "$(ASKED=example.com dns_question "$CF" n 2)" "ondemand"
check "a delegated subdomain of one is"  "$(dns_question "$CF mesh.example.com=ns1.mesh.example.com")" "delegation"
check "a lookalike nameserver is not Cloudflare's" \
  "$(dns_question "example.com=ns.cloudflare.com.evil.test" 1)" "delegation"
check "not offered beside another edge"  "$(DEFERRED=true dns_question "$CF" 3 2)" "ondemand"

echo "a new server installs the newest validated k3s, never the day's stable"
mkdir -p k3s
echo '[{"k3s": "v1.36.8+k3s1"}, {"k3s": "v1.37.10+k3s1"}, {"k3s": "v1.37.4+k3s1"}]' > k3s/versions.json
# shellcheck disable=SC2329
curl() { return 22; }
check "offline, the copy shipped with it" "$(validated_k3s)" "v1.37.10+k3s1"
# shellcheck disable=SC2329
curl() { echo '[{"k3s": "v1.38.1+k3s1"}, {"k3s": "v1.37.10+k3s1"}]'; }
check "online, the published list"        "$(validated_k3s)" "v1.38.1+k3s1"
# shellcheck disable=SC2329
curl() { echo '<html>not the list</html>'; }
check "an answer that is not the list"    "$(validated_k3s)" "v1.37.10+k3s1"
# shellcheck disable=SC2329
k3s() { echo "k3s version v1.36.2+k3s1 (0123abcd)"; echo "go version go1.26"; }
check "a server that has k3s keeps its own" "$(validated_k3s)" "v1.36.2+k3s1"
check "the operator's own choice wins"    "$(K3S_VERSION=v1.36.8+k3s1 validated_k3s)" "v1.36.8+k3s1"
# shellcheck disable=SC2329
check "a channel is not followed, and it is said" "$(warn() { echo "$*"; }; INSTALL_K3S_CHANNEL=latest validated_k3s 2>&1 | grep -cE 'INSTALL_K3S_CHANNEL is not used|^v1[.]36[.]2[+]k3s1$')" "2"
check "so does the k3s installer's own"   "$(INSTALL_K3S_VERSION=v1.36.8+k3s1 validated_k3s)" "v1.36.8+k3s1"
unset -f curl k3s

# uninstall.sh tells a worker from a gateway by what joining leaves behind, not
# by the deploy files, which every machine has.
awk '/^is_worker\(\) \{/, /^\}/' "$ROOT/deploy/uninstall.sh" > "$WORK/is-worker.sh"
# shellcheck disable=SC1091
source ./is-worker.sh
# role <file>... - what uninstall.sh takes a machine with these files for.
role() {
  rm -rf "$WORK/host"; mkdir -p "$WORK/host/opt"
  touch "$WORK/host/opt/docker-compose.yml"
  for f in "$@"; do touch "$WORK/host/$f"; done
  MESHPLOY_DIR="$WORK/host/opt" NODE_CONF="$WORK/host/node.conf" \
    K3S_AGENT_UNIT="$WORK/host/k3s-agent.service" is_worker && echo worker || echo gateway
}
check "a worker, whose deploy files are there too" "$(role node.conf k3s-agent.service)" "worker"
check "a worker whose node.conf is gone"  "$(role k3s-agent.service)" "worker"
check "a machine on the mesh alone"       "$(role node.conf)" "worker"
check "a gateway"                         "$(role opt/.env)" "gateway"
check "an edge, which registered as a node" "$(role opt/.env node.conf)" "gateway"

# The CoreDNS and Headscale configs used to be rendered here, from templates
# substituted with DOMAIN. They are generated by `meshploy domain apply` now,
# and tested with its golden files in apps/cli/internal/edgeconfig.

if [[ $fail -eq 0 ]]; then
  echo "install.sh re-run behaviour: ok"
else
  echo "install.sh re-run behaviour: FAILURES"
  exit 1
fi
