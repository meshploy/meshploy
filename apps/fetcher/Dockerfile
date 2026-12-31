# The fetcher: downloads a model's files into the volume they are served from.
#
# Build: docker build -t ghcr.io/meshploy/fetcher:latest -f apps/fetcher/Dockerfile .
#        (from the repository root, so the image can carry its LICENSE)

FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY apps/fetcher/ .
# It has no dependencies, so the workspace is not needed.
RUN GOWORK=off CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /fetcher .

FROM alpine:3.22 AS certs
RUN apk add --no-cache ca-certificates

FROM scratch
COPY --from=certs /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY LICENSE /LICENSE
COPY --from=build /fetcher /fetcher
USER 65532:65532
ENTRYPOINT ["/fetcher"]
