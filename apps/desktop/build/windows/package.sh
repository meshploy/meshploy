#!/bin/sh
# Builds the app for Windows (amd64) and packs it in an installer in
# build/dist, on Linux: the Windows build needs no C compiler, and makensis
# runs anywhere.
#
#   build/windows/package.sh [version]
#
# Needs Go, Node, python3 and makensis (Ubuntu: nsis; Fedora: mingw32-nsis).
set -eu

cd "$(dirname "$0")/../.."
VERSION="${1:-$(cat ../../VERSION)}"
# Windows' version fields are four numbers: 0.30.0+abc1234 is 0.30.0.0.
VERSION4="$(echo "$VERSION" | sed 's/[^0-9.].*//').0"
OUT="build/bin/windows-amd64"
WINRES="github.com/tc-hib/go-winres@v0.3.3"

(cd frontend && npm ci --no-audit --no-fund && npm run build)

# The icon, the manifest (high-DPI aware, current controls) and the version
# shown in the file's properties go into the exe as a resource Go links in.
rm -f rsrc_windows_*.syso
GOWORK=off go run "$WINRES" simply --arch amd64 --icon build/windows/icon.ico --manifest gui \
  --product-name Meshploy --file-description "Meshploy" --copyright "Meshploy" \
  --product-version "$VERSION4" --file-version "$VERSION4" --original-filename meshploy-desktop.exe
trap 'rm -f rsrc_windows_*.syso' EXIT

mkdir -p "$OUT" build/dist
GOWORK=off GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -tags production -trimpath \
  -ldflags="-s -w -H windowsgui" -o "$OUT/meshploy-desktop.exe" .

cp ../../LICENSE "$OUT/LICENSE.txt"
cp ../../TRADEMARK.md "$OUT/TRADEMARK.md"
python3 ../../scripts/gen-notices.py --desktop "$OUT/meshploy-desktop.exe" "$OUT/THIRD-PARTY-NOTICES.md"

makensis -V2 -DVERSION="$VERSION" -DVERSION4="$VERSION4" -DSRC="$PWD/$OUT" \
  -DOUTFILE="$PWD/build/dist/meshploy-desktop-$VERSION-windows-amd64-setup.exe" \
  build/windows/installer.nsi
ls -l build/dist/*.exe
