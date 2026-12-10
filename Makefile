-include .env
export

.PHONY: generate migrate migrate-down run test test-integration lint build

GO ?= go
PROTOC ?= protoc
GOLANGCI_LINT ?= golangci-lint
COVERAGE_FILE ?= /tmp/trip-service-coverage.out

generate:
	@set -e; plugins=$$(mktemp -d); trap 'rm -rf "$$plugins"' EXIT; \
		GOBIN="$$plugins" $(GO) install google.golang.org/protobuf/cmd/protoc-gen-go google.golang.org/grpc/cmd/protoc-gen-go-grpc; \
		mkdir -p internal/generated; \
		PATH="$$plugins:$$PATH" $(PROTOC) -I contracts/proto \
			--go_out=internal/generated --go_opt=paths=source_relative \
			--go_opt=Mpush/v1/push.proto=github.com/gmlazutin/avito-go-template/internal/generated/push/v1 \
			--go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
			--go-grpc_opt=Mpush/v1/push.proto=github.com/gmlazutin/avito-go-template/internal/generated/push/v1 \
			contracts/proto/trip/v1/trip_service.proto contracts/proto/push/v1/push.proto
	$(GO) generate ./...

migrate:
	$(GO) tool goose -dir migrations postgres "$$DATABASE_URL" up

migrate-down:
	$(GO) tool goose -dir migrations postgres "$$DATABASE_URL" down-to 0

run:
	$(GO) run ./cmd/trip-service

test:
	$(GO) test -race -count=2 -coverprofile="$(COVERAGE_FILE)" ./...
	$(GO) tool cover -func="$(COVERAGE_FILE)" | tail -n 1

test-integration:
	$(GO) test -race -count=2 -tags=integration ./internal/repository/... ./internal/container/...

lint:
	$(GOLANGCI_LINT) run ./...

build:
	mkdir -p dist
	$(GO) build -o dist/trip-service ./cmd/trip-service
