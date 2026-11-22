FROM node:22-alpine AS ui
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS build
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=ui /src/internal/web/dist/app ./internal/web/dist/app
RUN CGO_ENABLED=0 go build -ldflags "-s -w -X main.version=${VERSION}" -o /improvearr ./cmd/improvearr

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /improvearr /usr/local/bin/improvearr
ENV IMPROVEARR_CONFIG=/config/config.yml
VOLUME /config
WORKDIR /config
EXPOSE 7979
ENTRYPOINT ["/usr/local/bin/improvearr"]
