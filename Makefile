.PHONY: test test-shared fmt-check check-go check-web check-scripts check build-web build-hub build-agent clean

GO ?= go
GOFMT ?= gofmt
NPM ?= npm
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

test:
	$(GO) test -race -count=1 ./shared/... ./hub/... ./agent/...

test-shared:
	$(GO) test -v ./shared/...

fmt-check:
	@set -e; unformatted=$$($(GOFMT) -l ./shared ./hub ./agent); \
	if [ -n "$$unformatted" ]; then \
		echo "Unformatted Go files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

check-go: fmt-check
	$(GO) vet ./...
	$(GO) test -race -count=1 ./shared/... ./hub/... ./agent/...

check-web:
	cd web && ([ -d node_modules ] || $(NPM) ci) && $(NPM) run typecheck && $(NPM) test && $(NPM) run build && $(NPM) run build:demo

check-scripts:
	bash -n scripts/install.sh
	@if command -v shellcheck >/dev/null 2>&1; then \
		shellcheck -S warning scripts/install.sh; \
	fi

check: check-go check-web check-scripts

build-web:
	cd web && ([ -d node_modules ] || $(NPM) ci) && $(NPM) run build

build-hub: build-web
	rm -rf hub/dist && cp -r web/dist hub/dist
	$(GO) build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -tags embed_web -o bin/tokenpulse-hub ./hub

build-agent:
	$(GO) build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/tokenpulse-agent ./agent

clean:
	rm -rf bin/ dist/ hub/dist/ web/dist/ web/dist-demo/ web/.tmp-test/ coverage.out
