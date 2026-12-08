.PHONY: test test-shared build-hub build-agent clean

GO ?= go

test:
	$(GO) test ./...

test-shared:
	$(GO) test -v ./shared/...

build-hub:
	$(GO) build -o bin/tokenpulse-hub ./hub

build-agent:
	$(GO) build -o bin/tokenpulse-agent ./agent

clean:
	rm -rf bin/ dist/ coverage.out
