# The UI and the Go binary are built on the build machine's own platform and
# cross-compiled for the target (amd64, arm64, arm/v7), so multi-platform
# builds don't run Node or the Go compiler under emulation. Base images are
# pinned by digest; Dependabot keeps them up to date.
FROM --platform=$BUILDPLATFORM node:22-alpine@sha256:1314fb30ec37592d5845e5a160d522c0e680972aa534549940b8d73bde88481a AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine@sha256:ecb67f987aa1a57794c91d19ade7ae0209f2f0f5496aaef9e6ae85ddf92d02ab AS build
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
RUN GOARM=${TARGETVARIANT#v} go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /improvearr ./cmd/improvearr

# The image's user and its /config folder are made on the build platform too,
# so no step runs under emulation. The base image already has the CA
# certificates, and the time zone data is built into the binary.
FROM --platform=$BUILDPLATFORM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS rootfs
RUN addgroup -g 1000 improvearr \
 && adduser -D -H -u 1000 -G improvearr -h /config improvearr \
 && mkdir /config

FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf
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
