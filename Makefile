.PHONY: build build-ui dev-ui build-ext zip-ext test test-e2e bench bench-real bench-large vet clean install

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//' || echo dev)

build-ui:
	cd ui && bun install --frozen-lockfile || (cd ui && bun install)
	cd ui && bun run build

dev-ui:
	cd ui && bun run dev

build-ext:
	cd extension && bun install --frozen-lockfile || (cd extension && bun install)
	cd extension && bun run build:all

zip-ext:
	cd extension && bun install --frozen-lockfile || (cd extension && bun install)
	cd extension && bun run zip:all

build:
	CGO_ENABLED=0 go build -tags sqlite -trimpath -ldflags="-s -w -X main.Version=$(VERSION)" -o bin/gdl ./cmd/gdl

test:
	go test -v -race ./...
	go test -v -tags sqlite -race ./...

test-e2e: build
	nix develop path:. --command sh -c 'cd ui && bun run test:e2e'

vet:
	go vet ./...
	go vet -tags sqlite ./...

bench: build
	go run ./bench

bench-real: build
	go run ./bench/real

bench-large: build
	go run ./bench/large

install: build
	install -Dm755 bin/gdl $(HOME)/.local/bin/gdl

clean:
	rm -rf bin/
