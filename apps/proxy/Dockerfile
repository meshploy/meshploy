# Build context: monorepo root (go.work resolves packages/proxy and packages/db)
#
#   docker build -f apps/proxy/Dockerfile -t ghcr.io/meshploy/proxy:latest .
#
FROM golang:1.26.12-alpine AS builder

RUN apk add --no-cache git ca-certificates

WORKDIR /workspace

COPY go.work go.work.sum* ./
COPY apps/api/go.mod apps/api/go.sum* ./apps/api/
COPY apps/proxy/go.mod apps/proxy/go.sum* ./apps/proxy/
COPY packages/proxy/go.mod packages/proxy/go.sum ./packages/proxy/
COPY apps/cli/go.mod apps/cli/go.sum ./apps/cli/
COPY apps/cluster-agent/go.mod apps/cluster-agent/go.sum* ./apps/cluster-agent/
COPY apps/fetcher/go.mod apps/fetcher/go.sum* ./apps/fetcher/
COPY packages/db/go.mod packages/db/go.sum ./packages/db/
# proxy doesn't import these, but go work sync needs every workspace module's
# go.mod. Keep this list in step with the `use (...)` block in go.work —
# adding a module there without adding it here breaks this build.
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
    cd apps/proxy && go mod download && \
    cd /workspace/packages/proxy && go mod download && \
    cd /workspace/packages/db && go mod download

COPY apps/proxy ./apps/proxy
COPY packages/proxy ./packages/proxy
COPY packages/db ./packages/db

WORKDIR /workspace/apps/proxy
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/proxy .

FROM alpine:3.21
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=builder /out/proxy ./proxy
COPY LICENSE NOTICE /usr/share/meshploy/
COPY notices/THIRD-PARTY-NOTICES-proxy.md /usr/share/meshploy/
EXPOSE 8081
ENTRYPOINT ["./proxy"]
# channel: main/latest
