.PHONY: build test vet fmt tidy run-api run-worker migrate-list migrate-up check rules specs verify test-integration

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

migrate-up:
	$(GO) run ./cmd/erp-migrate -apply

check: vet test

specs:
	./scripts/tla.sh

# Requires a migrated database and ERP_TEST_DSN; see README.md.
test-integration:
	$(GO) test -tags integration -race -count=1 ./internal/modules/... ./internal/platform/...

rules:
	$(GO) run ./cmd/check-rules ./...
	./scripts/tla.sh

verify:
	$(GO) build ./...
	$(GO) vet ./...
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt: these files are not formatted:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi
	$(GO) test -race ./...
	$(GO) run ./cmd/check-rules ./...
	./scripts/tla.sh
