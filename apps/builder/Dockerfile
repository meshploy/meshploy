# Meshploy Builder Image
# Runs as the build container inside K8s Jobs.
# Contains: git, railpack, buildah, buildkitd, buildctl, rootlesskit.
# Started as root (privileged), it builds Dockerfiles with Buildah and Railpack
# with BuildKit. Started as uid 1000 (unprivileged, as a cluster agent runs
# it), it builds both with BuildKit inside its own user namespace.
#
# Build: docker build -t ghcr.io/meshploy/builder:latest -f apps/builder/Dockerfile .
#        (from the repository root, so the image can carry its LICENSE)
# Push:  docker push ghcr.io/meshploy/builder:latest

FROM alpine:3.22

# ── System deps ────────────────────────────────────────────────────────────────
# Alpine's git uses OpenSSL — no GnuTLS issues.
# gcompat + lib64 symlink: allow glibc-linked binaries (e.g. railpack's mise) to
# exec on musl. gcompat provides the shim; lib64 provides the expected path.
RUN apk add --no-cache \
    bash \
    ca-certificates \
    curl \
    git \
    tar \
    buildah \
    netavark \
    aardvark-dns \
    fuse-overlayfs \
    buildkit \
    shadow-uidmap \
    mise \
    gcompat \
    libc6-compat && \
    mkdir -p /lib64 && \
    ln -sf /lib/ld-linux-x86-64.so.2 /lib64/ld-linux-x86-64.so.2

# ── Buildah isolation ─────────────────────────────────────────────────────────
# chroot: build steps run in the build pod's own namespaces, which is already
# the isolation - the setting Buildah's own image ships with. Buildah still
# looks for its network backend, netavark (installed above with its DNS,
# aardvark-dns), whatever the isolation: without it every Dockerfile build
# failed at its first step ("could not find netavark").
ENV BUILDAH_ISOLATION=chroot

# ── Short image names ─────────────────────────────────────────────────────────
# A Dockerfile's FROM golang:1.24-alpine means Docker Hub, as Docker reads it.
# Buildah has no registry for a short name unless told, and refused every
# such FROM ("short-name did not resolve to an alias"), which is most of them.
RUN mkdir -p /etc/containers && \
    printf 'unqualified-search-registries = ["docker.io"]\nshort-name-mode = "permissive"\n' \
    > /etc/containers/registries.conf

# ── Buildah root config ────────────────────────────────────────────────────────
# Running as root: use native overlay. Storage path matches the PVC mount point
# in the K8s Job spec (/var/lib/containers/storage) so layers persist across builds.
RUN mkdir -p /root/.config/containers && \
    printf '[storage]\ndriver = "overlay"\ngraphRoot = "/var/lib/containers/storage"\n' \
    > /root/.config/containers/storage.conf

# ── Rootless ──────────────────────────────────────────────────────────────────
# Started as uid 1000, BuildKit runs inside rootlesskit's user namespace, where
# a build step's root is uid 1000 on the node, and the range below is the ids
# its files may hold. newuidmap and newgidmap (shadow-uidmap) map it; they are
# setuid, so the pod must allow privilege escalation. rootlesskit stays at
# /usr/bin/rootlesskit: Ubuntu, which forbids user namespaces to programs
# without a profile allowing them, ships one for that path.
COPY --from=docker.io/moby/buildkit:v0.23.2-rootless /usr/bin/rootlesskit /usr/bin/rootlesskit
RUN adduser -D -u 1000 -h /home/build build && \
    echo build:100000:65536 > /etc/subuid && \
    echo build:100000:65536 > /etc/subgid && \
    mkdir -p /run/user/1000 && chown build:build /run/user/1000 && chmod 700 /run/user/1000 && \
    rootlesskit --version

# ── buildctl (BuildKit client) ────────────────────────────────────────────────
# Alpine's buildkit apk only ships buildkitd. buildctl is in the same upstream
# release tarball — extract it to match the installed daemon version.
ARG TARGETARCH
RUN BUILDKIT_VERSION="$(buildkitd --version | awk '{print $3}' | sed 's/^v//')" && \
    echo "buildkitd version: ${BUILDKIT_VERSION}" && \
    curl -fsSL \
      "https://github.com/moby/buildkit/releases/download/v${BUILDKIT_VERSION}/buildkit-v${BUILDKIT_VERSION}.linux-${TARGETARCH}.tar.gz" \
    | tar -xz -C /usr/local/bin --strip-components=1 bin/buildctl && \
    buildctl --version

# ── Railpack ──────────────────────────────────────────────────────────────────
# Pinned: left to find "latest" itself, the installer asks GitHub's API, which
# refuses CI runners when they are over its anonymous rate limit and fails the
# build. Raise it on purpose, and check MISE_VERSION below with it.
RUN RAILPACK_VERSION="0.43.1" && export RAILPACK_VERSION && \
    curl -fsSL https://raw.githubusercontent.com/railwayapp/railpack/main/install.sh | bash && \
    railpack --version

# ── Pre-seed railpack's mise cache with the musl binary ───────────────────────
# Railpack downloads a versioned mise binary at runtime. On Alpine (musl) it
# downloads the glibc build which fails. Pre-download the musl build to the
# exact path railpack checks so it skips the download.
# Update MISE_VERSION if the version in the error message changes.
RUN MISE_VERSION="2026.3.17" && \
    mkdir -p /tmp/railpack/mise && \
    curl -fsSL \
      "https://github.com/jdx/mise/releases/download/v${MISE_VERSION}/mise-v${MISE_VERSION}-linux-x64-musl" \
      -o "/tmp/railpack/mise/mise-${MISE_VERSION}" && \
    chmod +x "/tmp/railpack/mise/mise-${MISE_VERSION}"

# ── Build script ──────────────────────────────────────────────────────────────
COPY apps/builder/meshploy-build /usr/local/bin/meshploy-build
RUN chmod +x /usr/local/bin/meshploy-build

# ── Licences ──────────────────────────────────────────────────────────────────
# What this image bundles is Alpine packages and three downloaded tools, so its
# notices are read from the image itself rather than generated from a build
# graph the way the API's are.
COPY LICENSE NOTICE /usr/share/meshploy/
COPY apps/builder/notices.sh /tmp/notices.sh
RUN sh /tmp/notices.sh && rm /tmp/notices.sh && chown -R build:build /tmp/railpack

WORKDIR /root

ENTRYPOINT ["/usr/local/bin/meshploy-build"]
# channel: main/latest
