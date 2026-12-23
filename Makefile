# Requires GNU make (on Windows: Git Bash + `choco install make`, or WSL).
COMPOSE := docker compose -f deploy/compose/docker-compose.yml
SEED ?= 1

.PHONY: up down migrate generate build server worker web demo lint test test-integration cover chaos

up:
	$(COMPOSE) up -d --wait
	$(COMPOSE) exec -T postgres psql -U kairos_migrator -d kairos -c "SELECT extname, extversion FROM pg_extension WHERE extname='vector';"

down:
	$(COMPOSE) down

# DATABASE_URL_MIGRATOR defaults to the Compose database (see .env.example).
DATABASE_URL_MIGRATOR ?= postgres://kairos_migrator:kairos_dev_only@localhost:5432/kairos?sslmode=disable
KAIROS_TEST_DATABASE_URL ?= postgres://kairos_migrator:kairos_dev_only@localhost:5432/postgres?sslmode=disable
export DATABASE_URL_MIGRATOR KAIROS_TEST_DATABASE_URL

migrate:
	go run ./cmd/kairos-migrate up

generate:
	buf lint
	buf generate
	cd sdk/ts && buf generate ../../proto --template buf.gen.yaml
	sqlc generate

build:
	go build -o bin/ ./cmd/...

# Local development: run each in its own terminal after `make up migrate`.
DATABASE_URL_API ?= postgres://kairos_api:kairos_dev_only@localhost:5432/kairos?sslmode=disable
DATABASE_URL_SCHEDULER ?= postgres://kairos_scheduler:kairos_dev_only@localhost:5432/kairos?sslmode=disable
JWT_SIGNING_KEY ?= local-development-signing-key-change-me
export DATABASE_URL_API DATABASE_URL_SCHEDULER JWT_SIGNING_KEY

server:
	INSECURE_COOKIES=true go run ./cmd/kairos-server

# KAIROS_TOKEN must be a worker-scoped API key (Settings → API keys).
worker:
	go run ./cmd/kairos-worker

web:
	pnpm -C apps/web install && pnpm -C apps/web dev

# Seeds a demo tenant (demo@kairos.dev) with queues, workflows, a schedule and
# failing jobs, and runs a worker for 90 s. Needs `make server` running.
demo:
	go run ./cmd/kairos-demo

lint:
	go vet ./...
	golangci-lint run ./...

# -race needs cgo and a 64-bit C compiler.
test:
	go test -race ./...

cover:
	go test -coverprofile=coverage.out ./internal/...
	go tool cover -func=coverage.out | tail -n 1

# Each test creates and drops its own kairos_test_* database.
test-integration:
	go test -race -tags=integration -count=1 ./...

# Seeded fault injection against real processes; writes a report to chaos/results.
chaos: build
	go run ./cmd/chaosctl run -seed $(SEED) -bin bin -pg "$(DATABASE_URL_MIGRATOR)"
