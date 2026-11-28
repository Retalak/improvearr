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
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /improvearr /usr/local/bin/improvearr
ENV IMPROVEARR_CONFIG=/config/config.yml
VOLUME /config
WORKDIR /config
EXPOSE 7979
ENTRYPOINT ["/usr/local/bin/improvearr"]
