VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: all ui build test run docker

all: ui build

ui:
	cd web && npm ci && npm run build
	touch internal/web/dist/.gitkeep

build:
	CGO_ENABLED=0 go build -ldflags "-s -w -X main.version=$(VERSION)" -o bin/improvearr ./cmd/improvearr

test:
	go vet ./...
	go test ./...

run: build
	./bin/improvearr -config config.yml

docker:
	docker build --build-arg VERSION=$(VERSION) -t improvearr:$(VERSION) .
