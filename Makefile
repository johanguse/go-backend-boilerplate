VXC ?= $(shell command -v vxc 2>/dev/null || echo "$(shell go env GOPATH)/bin/vxc")

.PHONY: dev build test test-affected lint fmt fmt-check vet check migrate

dev:
	go run ./cmd/server

build:
	go build -o bin/server ./cmd/server

test:
	go test -race -v ./...

test-affected:
	$(VXC) test -race ./...

lint:
	$(VXC) lint ./...

fmt:
	$(VXC) fmt -w .

fmt-check:
	$(VXC) fmt -check .

vet:
	go vet ./...

check: fmt-check lint vet test

migrate:
	go run ./cmd/server -migrate-only
