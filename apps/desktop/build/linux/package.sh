#!/bin/sh
# Builds the app for Linux and packs it as a .deb and an .rpm in build/dist.
#
#   build/linux/package.sh [version]
#
# Run from apps/desktop on the oldest system the packages support (Ubuntu
# 22.04, glibc 2.35): the binary links the system's GTK and WebKitGTK and
# needs a glibc at least as new as the one it was built against. It builds
# for the machine it runs on (amd64 or arm64); the other is built on a
# machine of that kind.
set -eu

cd "$(dirname "$0")/../.."
VERSION="${1:-$(cat ../../VERSION)}"
case "$(uname -m)" in
  x86_64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) echo "unsupported machine: $(uname -m)" >&2; exit 1 ;;
esac
NFPM="github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.0"

(cd frontend && npm ci --no-audit --no-fund && npm run build)

BIN="build/bin/linux-$ARCH/meshploy-desktop"
mkdir -p "$(dirname "$BIN")" build/dist
GOWORK=off CGO_ENABLED=1 go build -tags gtk3,production -trimpath \
  -ldflags="-s -w -X main.version=$VERSION" -o "$BIN" .

# The packages take the binary from one place, whichever machine built it,
# and the notices for what it bundles beside it.
mkdir -p build/bin/package
cp "$BIN" build/bin/package/meshploy-desktop
python3 ../../scripts/gen-notices.py --desktop "$BIN" build/bin/package/THIRD-PARTY-NOTICES.md

export VERSION ARCH
for pkg in deb rpm; do
  GOWORK=off go run "$NFPM" package --config build/linux/nfpm.yaml \
    --packager "$pkg" --target build/dist/
done
ls -l build/dist
