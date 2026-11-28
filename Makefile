.PHONY: build test vet fmt tidy run-api run-worker migrate-list check

GO ?= go
BIN ?= bin

build:
	$(GO) build -trimpath -o $(BIN)/erp-api ./cmd/erp-api
	$(GO) build -trimpath -o $(BIN)/erp-worker ./cmd/erp-worker
	$(GO) build -trimpath -o $(BIN)/erp-migrate ./cmd/erp-migrate

test:
	$(GO) test -race ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -w .

tidy:
	$(GO) mod tidy

run-api:
	$(GO) run ./cmd/erp-api

run-worker:
	$(GO) run ./cmd/erp-worker

migrate-list:
	$(GO) run ./cmd/erp-migrate -list

check: vet test
