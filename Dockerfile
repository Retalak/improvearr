FROM node:22-alpine AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS build
ENV CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
# Compile the dependencies (mostly modernc.org/sqlite) in their own layer, so
# it is reused until go.mod or go.sum change. A package missing from this list
# is only compiled in the step below, never left out.
RUN go build modernc.org/sqlite golang.org/x/crypto/bcrypt gopkg.in/yaml.v3
ARG VERSION=dev
COPY . .
COPY --from=ui /src/internal/web/dist/app ./internal/web/dist/app
RUN go build -ldflags "-s -w -X main.version=${VERSION}" -o /improvearr ./cmd/improvearr

FROM alpine:3.22
# improvearr runs as user and group 1000, not root. /config must be writable
# by it: a new named volume takes this directory's owner; for a bind mount,
# chown the host folder to 1000:1000 (or run with --user/user: as its owner).
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -g 1000 improvearr \
 && adduser -D -H -u 1000 -G improvearr -h /config improvearr \
 && mkdir /config && chown 1000:1000 /config
COPY --from=build /improvearr /usr/local/bin/improvearr
ENV IMPROVEARR_CONFIG=/config/config.yml
VOLUME /config
WORKDIR /config
EXPOSE 7979
# Numeric, so Kubernetes' runAsNonRoot can check it.
USER 1000:1000
ENTRYPOINT ["/usr/local/bin/improvearr"]
