.PHONY: build test lint lint-docs clean

VERSION ?= dev
GOVERNANCE := node scripts/governance

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o dist/local/or-arbiter ./cmd/or-arbiter

# go test -race 在 Linux 上要求 cgo（"go: -race requires cgo"），在 macOS 上不要求。
RACE_CGO := $(if $(filter Darwin,$(shell uname -s)),0,1)

test:
	go vet ./...
	CGO_ENABLED=$(RACE_CGO) go test -race ./...

lint: lint-docs
	go mod tidy -diff
	go vet ./...

lint-docs:
	$(GOVERNANCE)/verify-doc-budgets.mjs
	$(GOVERNANCE)/verify-agent-notes.mjs
	$(GOVERNANCE)/verify-md-links.mjs --exclude '.claude/skills/**' --exclude '.agents/skills/**'
	$(GOVERNANCE)/docs-context.mjs --check
	$(GOVERNANCE)/ratchet-baseline.mjs

clean:
	rm -rf dist
