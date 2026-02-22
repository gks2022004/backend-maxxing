APP=ordersvc

.PHONY: run deps-up deps-down test fmt lint build token

run:
	go run ./cmd/ordersvc

deps-up:
	docker compose up -d postgres redis

deps-down:
	docker compose down

test:
	go test ./...

fmt:
	gofmt -w $(shell find . -name '*.go' -not -path './vendor/*')

build:
	go build -o bin/$(APP) ./cmd/ordersvc

token:
	@curl -sS http://localhost:8080/v1/auth/token \
		-H 'Content-Type: application/json' \
		-d '{"user_id":"demo-user"}'
