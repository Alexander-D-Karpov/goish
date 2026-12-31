GO ?= go
SQLC_VERSION := v1.32.0
LINT_VERSION := v2.16.0
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null)
DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
export VERSION COMMIT DATE
TEST_DATABASE ?= postgres://goish:goish@localhost:5433/goish?sslmode=disable
DEV_ENV := GOISH_DEV=1 GOISH_URL=http://localhost:8080 GOISH_DATABASE_URL='$(TEST_DATABASE)' GOISH_SECRET_KEY=only-for-local-work-only-for-local-work

.PHONY: help build test race vet lint js generate check vendor db db-stop dev worker seed docker up down backup clean

help: ## show this list
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | sed 's/:.*##/\t/' | expand -t 14

build: ## build bin/goish
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-s -w -X go.akarpov.ru/goish/internal/buildinfo.Version=$(VERSION) -X go.akarpov.ru/goish/internal/buildinfo.Commit=$(COMMIT) -X go.akarpov.ru/goish/internal/buildinfo.Date=$(DATE)" -o bin/goish ./cmd/goish

test: ## run tests, needs make db
	GOISH_TEST_DATABASE='$(TEST_DATABASE)' $(GO) test ./...
	cd client && GOWORK=off $(GO) test ./...

race: ## run tests with the race detector
	GOISH_TEST_DATABASE='$(TEST_DATABASE)' $(GO) test -race ./...

vet: ## go vet for both modules
	$(GO) vet ./...
	cd client && GOWORK=off $(GO) vet ./...

lint: ## golangci-lint
	$(GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(LINT_VERSION) run

js: ## check browser modules for syntax errors
	@for f in internal/web/static/js/*.js; do node --check --input-type=module < $$f || exit 1; done

generate: ## rebuild SQL code, the REST contract and client types
	$(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION) generate
	$(GO) run ./internal/tools/gen
	gofmt -w client/types.go

check: vet js test ## everything CI checks except lint

vendor: ## refresh vendor/
	GOWORK=off $(GO) mod tidy
	GOWORK=off $(GO) mod vendor

db: ## start PostgreSQL for tests and local work
	docker run -d --rm --name goish-dev-db -e POSTGRES_USER=goish -e POSTGRES_PASSWORD=goish -e POSTGRES_DB=goish -p 127.0.0.1:5433:5432 postgres:18

db-stop: ## stop it and drop its data
	docker stop goish-dev-db

seed: ## fill the local database with demo data and print a session
	$(DEV_ENV) $(GO) run ./cmd/goish migrate up
	$(DEV_ENV) $(GO) run ./cmd/goish seed

dev: ## run the web server on :8080
	$(DEV_ENV) $(GO) run ./cmd/goish serve

worker: ## run background jobs
	$(DEV_ENV) GOISH_METRICS_LISTEN=:9091 $(GO) run ./cmd/goish worker

docker: ## build both images
	docker compose build

up: ## start or update everything
	docker compose up -d --build --remove-orphans

down: ## stop containers, data stays
	docker compose down

backup: ## dump the database and files to backups/
	./scripts/backup.sh

clean: ## remove local builds
	rm -rf bin dist
