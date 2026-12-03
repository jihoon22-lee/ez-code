.PHONY: setup build test start restart stop stop-all smoke
setup:
	./scripts/setup-dev-providers.py $(if $(PROVIDERS),--providers "$(PROVIDERS)")
	pnpm -C web install --frozen-lockfile
build:
	go build -o bin/ez-code ./cmd/ez-code
	pnpm -C web build
test:
	go test -race ./...
	pnpm -C web test
start: build
	./scripts/dev start
restart:
	./scripts/dev restart
stop:
	./scripts/dev stop
stop-all:
	./scripts/dev stop-all
smoke:
	./scripts/test-stack
