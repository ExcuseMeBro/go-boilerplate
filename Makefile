# Common tasks. Integration tests need PostgreSQL and Redis: `make deps-up` starts them.
TEST_DATABASE_URL ?= postgres://postgres:postgres@127.0.0.1:55432/postgres?sslmode=disable
TEST_REDIS_URL    ?= redis://127.0.0.1:56379/15

.PHONY: up down logs build fmt vet test test-integration deps-up deps-down

up: ## Start the whole stack (gateway on :8080)
	docker compose up --build -d

down: ## Stop the stack
	docker compose down

logs: ## Follow service logs
	docker compose logs -f auth notes gateway

build: ## Build every binary into ./bin
	CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/...

fmt: ## Format code
	gofmt -w .

vet: ## Static checks
	go vet ./...

test: ## Unit tests (integration tests skip without databases)
	go test -race ./...

deps-up: ## Throwaway PostgreSQL + Redis for integration tests
	docker run -d --rm --name gob-test-pg -e POSTGRES_PASSWORD=postgres -p 127.0.0.1:55432:5432 --tmpfs /var/lib/postgresql/data postgres:17.12-alpine
	docker run -d --rm --name gob-test-redis -p 127.0.0.1:56379:6379 redis:8.10.3-alpine
	@until docker exec gob-test-pg pg_isready -U postgres >/dev/null 2>&1; do sleep 1; done

deps-down:
	-docker rm -f gob-test-pg gob-test-redis

test-integration: ## All tests against real PostgreSQL and Redis
	TEST_DATABASE_URL="$(TEST_DATABASE_URL)" TEST_REDIS_URL="$(TEST_REDIS_URL)" go test -race -count=1 ./...
