.PHONY: run build test test-integration cover swagger fmt fmt-check vet comment-guard check db-up db-down migrate-down up

TEST_DATABASE_URL ?= postgres://orders:orders@localhost:5432/orders_test?sslmode=disable
GOOSE = go run github.com/pressly/goose/v3/cmd/goose@v3.24.1

run:
	if [ -f .env ]; then set -a; . ./.env; set +a; fi; go run ./cmd/api

build:
	go build ./...

test:
	go test -race ./...

test-integration:
	TEST_DATABASE_URL="$(TEST_DATABASE_URL)" go test -race -count=1 ./tests/integration/...

cover:
	go test ./internal/... -coverprofile=coverage.out
	go tool cover -func=coverage.out

swagger:
	swag init -g cmd/api/main.go -o docs --parseInternal

fmt:
	gofmt -w cmd internal migrations tests

fmt-check:
	@test -z "$$(gofmt -l cmd internal migrations tests)" || (gofmt -l cmd internal migrations tests; exit 1)

vet:
	go vet ./...

comment-guard:
	@! grep -rnE --include='*.go' '^[[:space:]]*//|[[:space:]]//[[:space:]]' cmd internal migrations tests | grep -vE '//[[:space:]]*@|//go:'

check: fmt-check comment-guard vet test build

db-up:
	docker compose up -d --wait db

db-down:
	docker compose down

migrate-down:
	if [ -f .env ]; then set -a; . ./.env; set +a; fi; $(GOOSE) -dir migrations postgres "$$DATABASE_URL" down

up:
	docker compose --profile app up -d --build --wait
