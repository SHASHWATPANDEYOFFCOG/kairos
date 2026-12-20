# Requires GNU make (on Windows: Git Bash + `choco install make`, or WSL).
COMPOSE := docker compose -f deploy/compose/docker-compose.yml
SEED ?= 1

.PHONY: up down migrate generate lint test test-integration cover eval chaos bench demo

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
	@echo "(sqlc arrives with the first migrations)"

lint:
	go vet ./...
	golangci-lint run ./...

# -race needs cgo + a 64-bit gcc whose install path has no spaces
# (on this Windows machine: C:\kdev\mingw64\bin first on PATH).
test:
	go test -race ./...

cover:
	go test -coverprofile=coverage.out ./internal/...
	go tool cover -func=coverage.out | tail -n 1

# Each test creates and drops its own kairos_test_* database.
test-integration:
	go test -race -tags=integration -count=1 ./...

eval chaos bench demo:
	@echo "$@ is not implemented yet (see docs/PROGRESS.md)"; exit 1
