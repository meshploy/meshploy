# Meshploy desktop app

The spaces this computer uses: local installs found on its network, installs
added by address, and a Meshploy account (Meshploy Cloud) with the workspaces
it reaches. For each install, signing in through the browser, the apps the
person can open, and joining this computer to its mesh as a mesh-only node.

Plan: `internal-docs/plans/upcoming/desktop-app.md`.

## How it is put together

- `main.go`, `app.go`: the [Wails v3](https://v3.wails.io) shell and the
  methods the window calls (`main.App.<Method>`, through `@wailsio/runtime`).
  One instance runs at a time: launching the app again shows its window.
- `tray.go`: the app lives in the system tray. Closing the window hides it;
  the tray's menu lists each space with what opens there (an install's
  apps, an account's workspaces), rebuilt when the list or a sign-in changes
  and every five minutes. A click on the icon opens the window (on a Mac it
  opens the menu). Icons are `build/tray.png` and, for the Mac menu bar,
  `build/tray-template.png`.
- `internal/spaces`: the list, in the user's config folder (`Meshploy/`), with
  tokens kept apart in a file only the user can read; a client per space that
  trusts the space's own certificate authority when it has one.
- `internal/discover`: local installs announce themselves over mDNS as
  `_meshploy._tcp` (written by `deploy/install.sh` on a local install), with
  their addresses and their authority's SHA-256.
- `internal/trust`: fetches an install's authority from `/meshploy-ca.crt`
  and accepts it only when it matches the announced fingerprint.
- `internal/signin`: the CLI's browser sign-in (`packages/client`).
- `internal/account`: signing in to a Meshploy account as an OAuth app:
  registered as a public client, approved in the browser, the answer taken on
  a loopback address with PKCE (RFC 8252). The client and its port are kept,
  so a later sign-in reuses them. Workspaces come from the account's `/mcp`
  (`list_workspaces`), and so do its spaces on shared servers
  (`list_spaces`). Joining one of those asks the account for a token
  (`join_space`): the account plane has the pool mint it for the person, so
  the computer is theirs there, on the network only, and counts toward the
  space's computers.
- `internal/update`: once a day, whether a newer version is released; the
  tray's menu then offers its page. Nothing installs itself.
- `internal/join`: the console's per-system join script, run with
  administrator rights after the person asks (pkexec, the macOS
  administrator prompt, UAC); the token travels in a private file, never on a
  command line.
- `frontend/`: React with the console's dark palette and fonts. In a plain
  browser (`npm run dev`) a stand-in answers for the Go side, so the window
  can be looked at without building the app.

## Building

The app is its own module and **not in `go.work`**: the API's and proxy's
images run `go work sync` over every workspace module, which would fetch
Wails and its tree. Build and test with `GOWORK=off`:

```bash
cd apps/desktop
GOWORK=off go test ./...
# Live tests, against a local install and a running account plane:
#   MESHPLOY_DISCOVER_LIVE=1, MESHPLOY_LIVE_CONSOLE/EMAIL/PASSWORD,
#   MESHPLOY_ACCOUNT_LIVE=http://127.0.0.1:4210 (open sign-up, insecure cookies)
(cd frontend && npm ci && npm run build)
GOWORK=off go build -tags gtk3,production -trimpath -ldflags="-s -w" -o build/bin/meshploy-desktop .
```

No Wails CLI is needed: the window is embedded from `frontend/dist`. On
Linux, `gtk3` builds against GTK 3 and webkit2gtk-4.1 (Ubuntu 22.04 and
later); without it Wails v3 wants GTK 4 and webkitgtk-6.0. `production`
leaves out the developer tools. Run it on a virtual display with
`env -u WAYLAND_DISPLAY GDK_BACKEND=x11 xvfb-run ...`, or GTK opens it on the
desktop's own Wayland session.

Live tests run against a real local install when asked:

```bash
MESHPLOY_DISCOVER_LIVE=https://<LAN address> GOWORK=off go test -run Live ./internal/discover/
MESHPLOY_LIVE_CONSOLE=https://<LAN address> MESHPLOY_LIVE_EMAIL=... MESHPLOY_LIVE_PASSWORD=... \
  GOWORK=off go test -run TestFlowLive .
```

## Linux packages

`build/linux/package.sh [version]` builds the window and the binary and packs
them, with [nfpm](https://nfpm.goreleaser.com), as a `.deb` and an `.rpm` in
`build/dist/`. Both depend on the distribution's GTK 3 and WebKitGTK 4.1
(`libwebkit2gtk-4.1-0`, `webkit2gtk4.1`) instead of carrying their own, so
the web engine gets the distribution's security fixes. They install the
binary, a menu entry, the icons in `hicolor`, the licence and the
[trademark policy](../../TRADEMARK.md), which says what a build of your own
must change before you distribute it (its name, icon and app ID). Build them on
the oldest system supported (Ubuntu 22.04) and on each architecture; the
script packs the machine's own.

The app turns on starting at login the first time it runs
(`~/.config/autostart/meshploy-desktop.desktop`, started `--hidden`, in the
tray alone); "Start at login" in the tray's menu turns it off.

Proved by installing each package in a clean container and starting the app
on a virtual display: Ubuntu 22.04 and 24.04, Fedora 41 and 43. Without a
session bus (no desktop) it still starts, without the single-instance lock.

### AppImage

`build/linux/appimage.sh` packs the binary `package.sh` built as
`build/dist/meshploy-desktop-<version>-<arch>.AppImage` (about 84 MB), carrying GTK 3
and WebKitGTK for systems the packages do not reach (Arch, immutable
systems, anyone not installing a package). Build both in the Ubuntu 22.04
container, `build/linux/Containerfile`, whose header gives the commands.

- WebKitGTK starts its helper processes from a path compiled into it; the
  bundled copy has that path made relative, and the AppImage starts the app
  from its own `usr/`.
- Like every AppImage it uses the desktop's own base: X11 and xcb, OpenGL
  with EGL and GLES (`libGLESv2`, which WebKit opens at run time), fontconfig,
  FreeType, HarfBuzz, FriBidi, expat and the Wayland client. Any graphical
  desktop has them, and they must match its graphics drivers.
- GTK runs through XWayland on a Wayland desktop (the bundled GTK's
  setting).
- Programs the app starts (the browser, the administrator prompt for
  joining) get the system's environment, not the AppImage's
  (`internal/hostenv`).
- Its libraries are other people's works, most under the LGPL.
  `build/linux/appimage-notices.py` traces each bundled file to the Ubuntu
  package it came from and writes `THIRD-PARTY-NOTICES-libraries.md` into the
  AppImage: each package's version and source package (on Launchpad), a
  written offer of the source for three years, how to replace a library,
  the change made to WebKitGTK's helper path, and the licence texts the
  packages' copyright files refer to, which it copies in too. It fails on a
  file it cannot trace, so nothing ships unaccounted for.
- Starting at login names the `.AppImage` file, not the mount it runs from.
- Run from an AppImage, the app adds itself to the app launcher
  (`~/.local/share/applications/com.meshploy.desktop.desktop` and its icon),
  and points the entry at wherever the file is now each time it starts.
  Installed from the `.deb` or `.rpm`, it leaves that to the package.

## Windows installer

```sh
build/windows/package.sh [version]
```

builds the app for Windows (amd64) on Linux, with no C compiler, and packs it
with NSIS (`makensis`; Ubuntu's `nsis`, Fedora's `mingw32-nsis`) in
`build/dist/meshploy-desktop-<version>-windows-amd64-setup.exe`. The icon, a
high-DPI manifest and the version go into the exe through `go-winres`.

The installer (`build/windows/installer.nsi`) installs for the person running
it, in `%LOCALAPPDATA%\Programs\Meshploy`, with no administrator: joining the
mesh asks for that when it is done. It adds a Start menu entry and an entry in
Installed apps, closes a running copy before upgrading it, and gets
Microsoft's WebView2, which draws the window, when it is missing. Uninstalling removes the app and
its start-at-login entry, and keeps the spaces signed in to.

## Releases

`.github/workflows/desktop.yml` builds the `.deb`, the `.rpm` and the
AppImage in the build container on an amd64 and an arm64 machine, and the
Windows installer, for every
change to the app on `main`, and keeps them as the run's artifacts. A
release-please commit builds the release's version and attaches them to its
GitHub release, with `SHA256SUMS-desktop` and the app's notices
(`THIRD-PARTY-NOTICES-desktop.md`); the AppImage's library notices are inside
the AppImage. Run by hand on `main` with **release** ticked
(`gh workflow run desktop.yml -f release=true`), it does the same for the
release of the version in `VERSION`, which must already exist: how a release
made before a change to the app gets its packages.

The notices are written by `package.sh` (`scripts/gen-notices.py --desktop`),
from the modules recorded in the binary, the window's bundle and the fonts'
OFL, and ship in each package. They are not committed: building the binary
needs GTK and WebKitGTK's development files, which CI's checks do not have.

## Before macOS and Windows releases

- Signing: an Apple Developer ID with notarisation, a Windows code-signing
  certificate. Until the installer is signed, Windows SmartScreen warns
  before running it.
- Not yet run on a real Mac. On Windows 11 (amd64) it is tested in a virtual
  machine; finding servers on the network has not been tried there.
- Windows on Arm runs the amd64 build through emulation; there is no arm64
  one yet.
