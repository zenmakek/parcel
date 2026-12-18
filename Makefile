.PHONY: build build-server test release clean run-server run-client tidy

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
EXE := $(shell go env GOEXE)

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/parcel$(EXE) ./client

build-server:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/parcel-server$(EXE) ./server

test:
	go vet ./...
	go test ./...

release:
	VERSION=$(VERSION) ./scripts/build-all.sh

clean:
	rm -rf bin/ dist/

run-server:
	go run ./server

run-client:
	go run ./client

tidy:
	go mod tidy
