.PHONY: test test-shared build-web build-hub build-agent clean

GO ?= go
NPM ?= npm
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

test:
	$(GO) test -race -count=1 ./shared/... ./hub/... ./agent/...

test-shared:
	$(GO) test -v ./shared/...

build-web:
	cd web && ([ -d node_modules ] || $(NPM) ci) && $(NPM) run build

build-hub: build-web
	rm -rf hub/dist && cp -r web/dist hub/dist
	$(GO) build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -tags embed_web -o bin/tokenpulse-hub ./hub

build-agent:
	$(GO) build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/tokenpulse-agent ./agent

clean:
	rm -rf bin/ dist/ hub/dist/ web/dist/ coverage.out
