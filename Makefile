.PHONY: up down logs build emit run-api test test-race test-integration vet migrate admin-shell sdk-test

up:
	@test -f .env || cp .env.example .env
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f nginx api db

build:
	docker compose build api emitter

emit:
	docker compose --profile tools run --rm emitter

run-api:
	cd server && go run ./cmd/traced

test:
	cd server && go test ./...

test-race:
	cd server && go test -race ./...

# Requires TRACED_TEST_DATABASE_URL to point at a disposable PostgreSQL database.
test-integration:
	cd server && go test -race ./internal/adapters/postgres/...

vet:
	cd server && go vet ./...

migrate:
	docker compose run --rm api migrate

admin-shell:
	docker compose run --rm api admin help

sdk-test:
	cd sdk/python && python3 -m unittest discover -s tests -v
