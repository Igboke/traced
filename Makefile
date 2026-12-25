.PHONY: up down logs build emit run-api test test-race vet

up:
	@test -f .env || cp .env.example .env
	docker compose up -d --build

down:
	docker compose down

logs:
	docker compose logs -f nginx api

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

vet:
	cd server && go vet ./...
