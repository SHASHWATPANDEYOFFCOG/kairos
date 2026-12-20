# Requires GNU make (on Windows: Git Bash + `choco install make`, or WSL).
COMPOSE := docker compose -f deploy/compose/docker-compose.yml
SEED ?= 1

.PHONY: up down migrate generate lint test test-integration cover eval chaos bench demo

up:
	$(COMPOSE) up -d --wait
	$(COMPOSE) exec -T postgres psql -U kairos_migrator -d kairos -c "SELECT extname, extversion FROM pg_extension WHERE extname='vector';"

down:
	$(COMPOSE) down

migrate:
	@echo "migrations arrive in Phase 1 (goose)"; exit 1

generate:
	@echo "buf + sqlc codegen arrives in Phase 1"; exit 1

lint:
	go vet ./...
	golangci-lint run ./...

test:
	go test -race ./...

cover:
	go test -coverprofile=coverage.out ./internal/...
	go tool cover -func=coverage.out | tail -n 1

test-integration:
	go test -race -tags=integration ./...

eval chaos bench demo:
	@echo "$@ is not implemented yet (see docs/PROGRESS.md)"; exit 1
