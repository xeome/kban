.PHONY: build ui lint test e2e web-deps

build:
	go build -o ./bin/kban ./cmd/kban

web-deps:
	cd web && bun install --frozen-lockfile

ui: web-deps
	cd web && bun build.js

lint:
	go vet ./...
	go tool golangci-lint run --max-issues-per-linter=0 --max-same-issues=0

test: web-deps
	go test ./...
	cd web && bun test

e2e: build
	bun web/e2e/check.mjs "$(CURDIR)/bin/kban" $(STEP)
