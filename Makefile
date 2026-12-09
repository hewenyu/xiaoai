.PHONY: build web test test-web lint lint-docs lint-web clean

VERSION ?= dev
NSH ?= nsh
GOVERNANCE := node scripts/governance

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o dist/local/or-arbiter ./cmd/or-arbiter

web:
	rm -rf internal/webui/dist/admin
	cd web && $(NSH) check && $(NSH) package --target web --name admin -o ../internal/webui/dist
	find internal/webui/dist/admin \( -name '*.gz' -o -name '*.br' \) -delete

# go test -race 在 Linux 上要求 cgo（"go: -race requires cgo"），在 macOS 上不要求。
RACE_CGO := $(if $(filter Darwin,$(shell uname -s)),0,1)

test:
	go vet ./...
	CGO_ENABLED=$(RACE_CGO) go test -race ./...
	$(MAKE) test-web

test-web:
	cd web && $(NSH) test

lint:
	$(MAKE) lint-docs
	go mod tidy -diff
	go vet ./...
	$(MAKE) lint-web

lint-docs:
	$(GOVERNANCE)/verify-doc-budgets.mjs
	$(GOVERNANCE)/verify-agent-notes.mjs
	$(GOVERNANCE)/verify-md-links.mjs --exclude '.claude/skills/**' --exclude '.agents/skills/**'
	$(GOVERNANCE)/docs-context.mjs --check
	$(GOVERNANCE)/ratchet-baseline.mjs

lint-web:
	cd web && $(NSH) check

clean:
	rm -rf dist internal/webui/dist/admin web/.nsh/out
