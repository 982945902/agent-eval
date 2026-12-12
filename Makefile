GO ?= go
.PHONY: build check install
build:
	mkdir -p bin
	$(GO) build -trimpath -o bin/agent-eval ./cmd/agent-eval

check:
	$(GO) test -race ./internal/journal ./internal/assessment ./internal/report ./internal/web ./cmd/agent-eval
	$(GO) vet ./cmd/agent-eval ./internal/...
	bash -n scripts/install-macos.sh

install: build
	bash scripts/install-macos.sh
