.PHONY: setup build test lint start restart stop stop-all smoke
setup:
	./scripts/setup-dev-providers.py $(if $(PROVIDERS),--providers "$(PROVIDERS)")
	pnpm -C web install --frozen-lockfile
build:
	go build -tags sqlite_fts5 -o bin/ez-code ./cmd/ez-code
	pnpm -C web build
test:
	go test -race -timeout 25m -tags sqlite_fts5 ./...
	go test ./...
	pnpm -C web test
# CI also runs staticcheck and ruff at the versions pinned in .github/workflows/ci.yml.
lint:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	go vet -tags sqlite_fts5 ./...
	pnpm -C web lint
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

.PHONY: perf-native perf-soak perf-check
perf-check:
	go test -tags sqlite_fts5 -run '^$$' -bench . -benchtime=1x ./internal/...
	pnpm -C web build
	cd web && node tests/entry-size.mjs
	EZ_CODE_CPU_BENCH=1 EZ_CODE_LIST_BENCH=1 EZ_CODE_LIST_BENCH_SECONDS=5 EZ_CODE_LIST_BENCH_TASKS=650 EZ_CODE_TEST_RENDER=1 EZ_CODE_MEMORY_BENCH=1 EZ_CODE_MEMORY_BENCH_CYCLES=40 pnpm -C web exec playwright test cpu-rendering.pw.ts session-list.pw.ts stream-render.pw.ts memory-soak.pw.ts
perf-native:
	python3 scripts/native-soak.py --duration 110 --browser-checkout . --browser-soak --bounded
perf-soak:
	python3 scripts/native-soak.py --duration 3600 --native-reconnect --browser-checkout . --browser-soak --bounded

.PHONY: perf-stream
perf-stream:
	python3 scripts/native-soak.py --duration 52 --pace .5 --outage-seconds 3 --sessions 4 --messages 12 --files 20 --browser-checkout . --browser-soak --browser-soak-only --native-reconnect --output-bytes 131072

.PHONY: perf-dual-v2
perf-dual-v2:
	python3 scripts/native-soak.py --providers dual-v2 --duration 3600 --native-reconnect --browser-checkout . --browser-soak --bounded
