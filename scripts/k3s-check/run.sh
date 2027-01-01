#!/usr/bin/env bash
# Installs Meshploy from this checkout on a machine to throw away, with one k3s
# release, then tries the next one on it (check.py). The images are the
# ghcr.io/meshploy/*:local ones already in this machine's Docker.
#
# Usage: sudo run.sh <meshploy CLI> <k3s release> <versions.json to try> [git app]
set -euo pipefail

CLI="$1" FROM="$2" NEXT="$3" GIT="${4:-}"
HERE="$(cd "$(dirname "$0")" && pwd)"

install -m 755 "$CLI" /usr/local/bin/meshploy
mkdir -p /opt/meshploy
cp -R "$HERE/../../deploy/." /opt/meshploy/
cd /opt/meshploy

# The installer reads standard input when there is one.
MESHPLOY_CHANNEL=local K3S_VERSION="$FROM" NODE_TYPE=master bash install.sh --local --auto </dev/null

# Build pods pull the builder from the gateway's registry, as after ship.sh.
docker tag ghcr.io/meshploy/builder:local 127.0.0.1:5000/meshploy/builder:local
docker push -q 127.0.0.1:5000/meshploy/builder:local
echo "BUILDER_IMAGE=100.64.0.1:5000/meshploy/builder:local" >> .env
docker compose up -d api

exec "$HERE/check.py" --from "$FROM" --releases "$NEXT" --git "$GIT" ${GITHUB_PAT:+--join-env "GITHUB_PAT=$GITHUB_PAT"}
