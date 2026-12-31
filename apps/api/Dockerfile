# ── Build stage ────────────────────────────────────────────────────────────────
# Build context must be the monorepo root so the Go workspace can resolve
# the packages/db replace directive.
#
#   docker build -f apps/api/Dockerfile -t ghcr.io/meshploy/api:latest .
#
FROM golang:1.26.12-alpine AS builder

RUN apk add --no-cache git ca-certificates tzdata

WORKDIR /workspace

# Copy workspace and module manifests first for layer caching.
COPY go.work go.work.sum* ./
COPY apps/api/go.mod apps/api/go.sum ./apps/api/
COPY apps/proxy/go.mod apps/proxy/go.sum* ./apps/proxy/
COPY packages/proxy/go.mod packages/proxy/go.sum* ./packages/proxy/
COPY apps/cli/go.mod apps/cli/go.sum ./apps/cli/
COPY apps/cluster-agent/go.mod apps/cluster-agent/go.sum* ./apps/cluster-agent/
COPY apps/fetcher/go.mod apps/fetcher/go.sum* ./apps/fetcher/
COPY packages/db/go.mod packages/db/go.sum ./packages/db/
COPY packages/client/go.mod packages/client/go.sum* ./packages/client/
COPY packages/mcpserver/go.mod packages/mcpserver/go.sum* ./packages/mcpserver/
COPY packages/license/go.mod packages/license/go.sum* ./packages/license/
COPY packages/hostagent/go.mod packages/hostagent/go.sum* ./packages/hostagent/
COPY packages/help/go.mod packages/help/go.sum* ./packages/help/
COPY packages/fleet/go.mod packages/fleet/go.sum* ./packages/fleet/
COPY packages/server/go.mod packages/server/go.sum* ./packages/server/

# go work sync requires all modules in go.work to be present.
# Only download deps for the modules we actually build here.
RUN go work sync && \
    cd apps/api && go mod download && \
    cd /workspace/packages/db && go mod download && \
    cd /workspace/packages/server && go mod download

# Copy full source. apps/api imports packages/client + packages/mcpserver (the
# remote MCP surface), so their source must be present for the workspace build.
COPY apps/api ./apps/api
COPY packages/db ./packages/db
COPY packages/client ./packages/client
COPY packages/mcpserver ./packages/mcpserver
COPY packages/license ./packages/license
COPY packages/hostagent ./packages/hostagent
COPY packages/fleet ./packages/fleet
COPY packages/server ./packages/server
COPY packages/proxy ./packages/proxy

# Build a fully static binary.
WORKDIR /workspace/apps/api
ARG VERSION=dev
ARG CHANNEL=dev
# The licence signing public keys (comma-separated, current first). Public by
# definition: with them the Community image can verify a licence before the
# switch to Enterprise, and a licence stored here still unlocks nothing, since
# no Enterprise feature is compiled in. Empty makes a build that trusts no key.
ARG LICENSE_PUBLIC_KEYS=""
RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags="-s -w -X github.com/meshploy/packages/server/version.Current=${VERSION} -X github.com/meshploy/packages/server/version.Channel=${CHANNEL} -X github.com/meshploy/packages/server/service.LicensePublicKeys=${LICENSE_PUBLIC_KEYS}" \
    -o /out/api \
    .

# ── Runtime stage ──────────────────────────────────────────────────────────────
FROM alpine:3.21

# git: a stack read from a whole repository, and the look at a repository
# that fills in a new service, clone it.
RUN apk add --no-cache ca-certificates tzdata postgresql-client git

WORKDIR /app
COPY --from=builder /out/api ./api
COPY LICENSE NOTICE /usr/share/meshploy/
COPY notices/THIRD-PARTY-NOTICES-api.md /usr/share/meshploy/

EXPOSE 4000

ENTRYPOINT ["./api"]
# channel: main/latest
