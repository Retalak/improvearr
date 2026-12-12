# The UI and the Go binary are built on the build machine's own platform and
# cross-compiled for the target (amd64, arm64, arm/v7), so multi-platform
# builds don't run Node or the Go compiler under emulation. Base images are
# pinned by digest; Dependabot keeps them up to date.
FROM --platform=$BUILDPLATFORM node:26-alpine@sha256:6bd9ab43c0ec0190ca7b2d193906cb8b7edf6e7f4afa43ddeccd6452710bffb5 AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
ARG TARGETOS TARGETARCH TARGETVARIANT
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
# Compile the dependencies (mostly modernc.org/sqlite) in their own layer, so
# it is reused until go.mod or go.sum change. A package missing from this list
# is only compiled in the step below, never left out.
RUN GOARM=${TARGETVARIANT#v} go build modernc.org/sqlite golang.org/x/crypto/bcrypt gopkg.in/yaml.v3
ARG VERSION=dev
COPY . .
COPY --from=ui /src/internal/web/dist/app ./internal/web/dist/app
RUN GOARM=${TARGETVARIANT#v} go build -trimpath -ldflags "-s -w -X main.version=${VERSION} -X main.distribution=docker" -o /improvearr ./cmd/improvearr

# The image's user and its /config folder are made on the build platform too,
# so no step runs under emulation. The base image already has the CA
# certificates, and the time zone data is built into the binary.
FROM --platform=$BUILDPLATFORM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc AS rootfs
RUN addgroup -g 1000 improvearr \
 && adduser -D -H -u 1000 -G improvearr -h /config improvearr \
 && mkdir /config

FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc
LABEL org.opencontainers.image.title="improvearr" \
      org.opencontainers.image.description="Selective upgrades for Sonarr and Radarr" \
      org.opencontainers.image.source="https://github.com/Retalak/improvearr" \
      org.opencontainers.image.licenses="GPL-3.0-only"
# improvearr runs as user and group 1000, not root. /config must be writable
# by it: a new named volume takes this directory's owner; for a bind mount,
# chown the host folder to 1000:1000 (or run with --user/user: as its owner).
COPY --from=rootfs /etc/passwd /etc/group /etc/
COPY --from=rootfs --chown=1000:1000 /config /config
COPY --from=build /improvearr /usr/local/bin/improvearr
ENV IMPROVEARR_CONFIG=/config/config.yml
VOLUME /config
WORKDIR /config
EXPOSE 7979
# Numeric, so Kubernetes' runAsNonRoot can check it.
USER 1000:1000
ENTRYPOINT ["/usr/local/bin/improvearr"]
