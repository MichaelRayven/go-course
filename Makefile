# Local addresses from `tripgoctl environment start`; ignored if missing.
-include .env
export

.PHONY: migrate generate test test-integration run lint fmt

migrate:
	go tool goose -dir ./migrations postgres "$$DATABASE_URL" up

generate:
	PROTOC_GEN_GO=$$(go tool -n google.golang.org/protobuf/cmd/protoc-gen-go) && \
	PROTOC_GEN_GO_GRPC=$$(go tool -n google.golang.org/grpc/cmd/protoc-gen-go-grpc) && \
	protoc \
		--plugin=protoc-gen-go=$$PROTOC_GEN_GO \
		--plugin=protoc-gen-go-grpc=$$PROTOC_GEN_GO_GRPC \
		--go_out=internal/generated --go_opt=paths=source_relative \
		--go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
		--go_opt=Mpush/v1/push.proto=github.com/MichaelRayven/go-course/internal/generated/push/v1\;pushv1 \
		--go-grpc_opt=Mpush/v1/push.proto=github.com/MichaelRayven/go-course/internal/generated/push/v1\;pushv1 \
		-I contracts/proto \
		contracts/proto/trip/v1/trip_service.proto \
		contracts/proto/push/v1/push.proto
	go tool oapi-codegen \
		-generate types,chi-server \
		-package api \
		-o internal/generated/api.gen.go \
		contracts/openapi/trip-service.openapi.yaml
	go generate ./...

lint:
	golangci-lint run ./...

fmt:
	golangci-lint fmt ./...

COVERPKG := ./internal/domain/...,./internal/usecase/...

test:
	go test -race -count=1 -coverpkg=$(COVERPKG) -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out | tail -n 1

test-integration:
	go test -race -count=1 -tags integration ./internal/repository/... ./internal/consumer/...

run:
	go run ./cmd/trip-service $(ARGS)