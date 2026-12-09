.PHONY: test lint build

test:
	go test ./... -coverprofile=coverage.out

lint:
	go vet ./...

build:
	go build -o bin/connector-check ./cmd/connector-check
