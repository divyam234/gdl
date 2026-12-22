.PHONY: build build-ui dev-ui test test-e2e bench bench-real bench-large vet clean install

build-ui:
	cd ui && bun install --frozen-lockfile || (cd ui && bun install)
	cd ui && bun run build

dev-ui:
	cd ui && bun run dev

build:
	CGO_ENABLED=0 go build -tags sqlite -trimpath -ldflags="-s -w" -o bin/gdl ./cmd/gdl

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
