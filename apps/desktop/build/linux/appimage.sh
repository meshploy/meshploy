#!/bin/sh
# Packs the app as an AppImage in build/dist, carrying its own GTK and
# WebKitGTK, for systems the .deb and .rpm do not reach.
#
#   build/linux/appimage.sh [version]
#
# Run from apps/desktop inside the build container (build/linux/Containerfile,
# Ubuntu 22.04), after package.sh has built build/bin/package/meshploy-desktop:
# everything bundled comes from that system, so the AppImage runs where its
# glibc (2.35) or newer is. Like every AppImage it leaves out the desktop's
# own base (X11 and xcb, OpenGL, fontconfig, FreeType, HarfBuzz, FriBidi,
# expat, the Wayland client), which any graphical desktop has and which must
# match the system's graphics drivers.
#
# WebKitGTK starts helper processes from a path compiled into it
# (/usr/lib/<triplet>/webkit2gtk-4.1). The copy bundled here has "/usr"
# replaced by "././" in that path, and AppRun starts the app from the
# AppImage's own usr/, so the helpers are found inside it.
set -eu

cd "$(dirname "$0")/../.."
VERSION="${1:-$(cat ../../VERSION)}"
TRIPLET="$(gcc -dumpmachine)"
case "$TRIPLET" in
  x86_64-*) LD_ARCH=x86_64 ;;
  aarch64-*) LD_ARCH=aarch64 ;;
  *) echo "unsupported machine: $TRIPLET" >&2; exit 1 ;;
esac
BIN=build/bin/package/meshploy-desktop
[ -x "$BIN" ] || { echo "build $BIN first (build/linux/package.sh)" >&2; exit 1; }

TOOLS=build/bin/appimage-tools
mkdir -p "$TOOLS" build/dist
fetch() { [ -x "$TOOLS/$1" ] || { curl -fsSL -o "$TOOLS/$1" "$2"; chmod +x "$TOOLS/$1"; }; }
fetch linuxdeploy "https://github.com/linuxdeploy/linuxdeploy/releases/download/continuous/linuxdeploy-$LD_ARCH.AppImage"
fetch linuxdeploy-plugin-gtk.sh "https://raw.githubusercontent.com/linuxdeploy/linuxdeploy-plugin-gtk/master/linuxdeploy-plugin-gtk.sh"
fetch linuxdeploy-plugin-appimage "https://github.com/linuxdeploy/linuxdeploy-plugin-appimage/releases/download/continuous/linuxdeploy-plugin-appimage-$LD_ARCH.AppImage"

APPDIR=build/bin/AppDir
rm -rf "$APPDIR"
mkdir -p "$APPDIR/usr/bin" "$APPDIR/usr/lib"
cp "$BIN" "$APPDIR/usr/bin/meshploy-desktop"
DOC="$APPDIR/usr/share/doc/meshploy-desktop"
mkdir -p "$DOC"
cp ../../LICENSE ../../TRADEMARK.md build/bin/package/THIRD-PARTY-NOTICES.md "$DOC/"

# WebKit's helper processes and its injected bundle, which no library links.
WK="/usr/lib/$TRIPLET/webkit2gtk-4.1"
mkdir -p "$APPDIR/usr/lib/$TRIPLET"
cp -r "$WK" "$APPDIR/usr/lib/$TRIPLET/"
rm -f "$APPDIR/usr/lib/$TRIPLET/webkit2gtk-4.1/MiniBrowser"

export PATH="$PWD/$TOOLS:$PATH" DEPLOY_GTK_VERSION=3 LDAI_OUTPUT="build/dist/meshploy-desktop-$VERSION-$LD_ARCH.AppImage" \
  ARCH="$LD_ARCH"
linuxdeploy --appdir "$APPDIR" \
  --executable "$APPDIR/usr/bin/meshploy-desktop" \
  --desktop-file build/linux/com.meshploy.desktop.desktop \
  --icon-file build/linux/icons/meshploy-desktop-256.png --icon-filename com.meshploy.desktop \
  --deploy-deps-only "$APPDIR/usr/lib/$TRIPLET/webkit2gtk-4.1" \
  --deploy-deps-only "$APPDIR/usr/lib/$TRIPLET/webkit2gtk-4.1/injected-bundle" \
  --plugin gtk

# The helpers' path, made relative to the directory AppRun starts in.
for lib in "$APPDIR"/usr/lib/libwebkit2gtk-4.1.so*; do
  [ -L "$lib" ] || sed -i -e "s|/usr/lib/$TRIPLET/webkit2gtk-4.1|././/lib/$TRIPLET/webkit2gtk-4.1|g" "$lib"
done
# AppRun hook: start from usr/, where that relative path leads.
mkdir -p "$APPDIR/apprun-hooks"
cat > "$APPDIR/apprun-hooks/zz-meshploy-cwd.sh" <<'EOF'
cd "$APPDIR/usr"
EOF

# The bundled libraries' notices: versions, source, licence texts.
python3 build/linux/appimage-notices.py "$APPDIR" "$DOC/THIRD-PARTY-NOTICES-libraries.md"
cp "$DOC/THIRD-PARTY-NOTICES-libraries.md" build/bin/package/THIRD-PARTY-NOTICES-appimage-libraries.md

linuxdeploy --appdir "$APPDIR" --output appimage
ls -l build/dist
