#!/usr/bin/env bash
# Tries a k3s release on another system than Ubuntu: two virtual machines, a
# k3s server and a worker, without the rest of Meshploy. The server
# loses its power while the worker moves, and the host agent must take
# everything back; then the upgrade runs for real.
#
# Usage: system.sh <lima template, as rocky-9> <meshploy CLI> <k3s release> <versions.json to try>
set -euo pipefail

SYSTEM="$1" CLI="$2" FROM="$3" NEXT="$4"
SERVER="$SYSTEM-server" WORKER="$SYSTEM-worker"
TO=$(jq -r '.[0].k3s' "$NEXT")

on() { limactl shell --workdir=/ "$1" sudo env PATH=/usr/local/bin:/usr/bin:/usr/sbin:/bin bash -euo pipefail -c "$2" </dev/null; }

# until_true <what> <seconds> <machine> <command>
until_true() {
  local end=$((SECONDS + $2))
  until on "$3" "$4" >/dev/null 2>&1; do
    [ $SECONDS -lt $end ] || { echo "✘ $1: not after $2s"; return 1; }
    sleep 3
  done
  echo "✔ $1"
}

both_on() {
  until_true "both machines run $1" 420 "$SERVER" "[ \$(k3s kubectl get nodes --no-headers | grep ' Ready ' | grep -cF '$1') = 2 ]"
  until_true "the app runs" 120 "$SERVER" "k3s kubectl rollout status deploy/web --timeout=5s"
}

finish() {
  local code=$?
  if [ $code != 0 ]; then
    on "$SERVER" "cat /var/lib/meshploy/host/state/k3s-run.json; k3s kubectl get nodes,pods -A; journalctl -u k3s -u host-agent -n 60 --no-pager" || true
    on "$WORKER" "journalctl -u k3s-agent -n 60 --no-pager" || true
  fi
  limactl delete -f "$SERVER" "$WORKER" >/dev/null 2>&1 || true
  exit $code
}
trap finish EXIT

for vm in "$SERVER" "$WORKER"; do
  limactl start --name="$vm" --tty=false --cpus=2 --memory=3 --disk=15 --containerd=none --mount-none --network=lima:user-v2 "template:$SYSTEM" 2>&1 | grep -E 'level=(error|fatal)' &
done
wait
limactl copy "$CLI" "$SERVER:/tmp/meshploy"
limactl copy "$NEXT" "$SERVER:/tmp/next.json"
# The list goes to /root: the restart below may empty /tmp.
# shellcheck disable=SC2016 # expanded on the machine
on "$SERVER" '. /etc/os-release; echo "$PRETTY_NAME, kernel $(uname -r), SELinux $(getenforce 2>/dev/null || echo none)"; install -m 755 /tmp/meshploy /usr/local/bin/meshploy; cp /tmp/next.json /root/'

ip_of() { on "$1" "ip -4 -o addr" | grep -o '192\.168\.104\.[0-9]*' | head -1; }
server_ip=$(ip_of "$SERVER") worker_ip=$(ip_of "$WORKER")
for vm in "$SERVER" "$WORKER"; do on "$vm" "systemctl disable --now firewalld 2>/dev/null || true"; done
install="curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=$FROM K3S_TOKEN=check"
on "$SERVER" "$install INSTALL_K3S_EXEC='--disable=traefik --disable=servicelb --node-ip=$server_ip' sh - >/tmp/install.log 2>&1"
on "$WORKER" "$install K3S_URL=https://$server_ip:6443 INSTALL_K3S_EXEC='--node-ip=$worker_ip' sh - >/tmp/install.log 2>&1"
until_true "k3s is up" 180 "$SERVER" "[ \$(k3s kubectl -n kube-system get deploy --no-headers | awk '\$2 == \"1/1\"' | wc -l) = 3 ]"
on "$SERVER" "k3s kubectl create deploy web --image=nginx:1.29-alpine --replicas=2"
both_on "$FROM"

echo "▸ The server loses its power while the worker moves"
on "$SERVER" "systemd-run --quiet --unit=k3s-try meshploy k3s upgrade --releases /root/next.json"
until_true "the worker moves" 300 "$SERVER" "grep -q '\"step\": *\"Updating .*$WORKER' /var/lib/meshploy/host/state/k3s-run.json"
sleep 5
limactl stop -f "$SERVER" 2>/dev/null
limactl start --tty=false "$SERVER" 2>&1 | grep -E 'level=(error|fatal)' || true
on "$SERVER" "systemd-run --quiet --unit=host-agent meshploy host serve"
until_true "the host agent took it back" 600 "$SERVER" "grep -q '\"rolled_back\": *true' /var/lib/meshploy/host/state/k3s-run.json"
both_on "$FROM"

echo "▸ The upgrade to $TO"
# k3s redeploys its own components after it moved, which is waited for.
until_true "nothing stands in the way" 300 "$SERVER" "meshploy k3s upgrade --check --releases /root/next.json"
on "$SERVER" "meshploy k3s upgrade --releases /root/next.json"
both_on "$TO"
