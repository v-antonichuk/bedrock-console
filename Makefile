.PHONY: test lint build release-dist clean
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//')
DIST := dist/bedrock-console-$(VERSION).linux-amd64

test:
	go test -race -count=1 ./...

lint:
	test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	go vet ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/bedrock-console ./cmd/bedrock-console

# Same layout as Prometheus releases, so the bedrock Ansible role installs it the same way.
release-dist:
	rm -rf dist && mkdir -p $(DIST)
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" \
		-o $(DIST)/bedrock-console ./cmd/bedrock-console
	cp README.md CHANGELOG.md $(DIST)/
	tar -C dist -czf $(DIST).tar.gz $(notdir $(DIST))
	cd dist && sha256sum $(notdir $(DIST)).tar.gz > sha256sums.txt

clean:
	rm -rf bin dist
