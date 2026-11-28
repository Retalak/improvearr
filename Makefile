# The nearest tag without its "v": 0.1.0 on a release tag, 0.1.0-3-gabc1234
# three commits after it, dev without git.
VERSION ?= $(patsubst v%,%,$(shell git describe --tags --always --dirty 2>/dev/null || echo dev))

.PHONY: all ui build test run docker

all: ui build

ui:
	cd web && npm ci && npm run build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/improvearr ./cmd/improvearr

test:
	go vet ./...
	go test ./...

run: build
	./bin/improvearr -config config.yml

docker:
	docker build --build-arg VERSION=$(VERSION) -t improvearr:$(VERSION) .
