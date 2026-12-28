# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
| v0.13.0 | [docs/roadmap/v0.13.0.md](docs/roadmap/v0.13.0.md) | 9 |
| v0.12.1 | [docs/roadmap/v0.12.1.md](docs/roadmap/v0.12.1.md) | 10 |
| v0.12.0 | [docs/roadmap/v0.12.0.md](docs/roadmap/v0.12.0.md) | 14 |
| v0.11.0 | [docs/roadmap/v0.11.0.md](docs/roadmap/v0.11.0.md) | 5 |
| v0.10.5 | [docs/roadmap/v0.10.5.md](docs/roadmap/v0.10.5.md) | 5 |
| v0.10.4 | [docs/roadmap/v0.10.4.md](docs/roadmap/v0.10.4.md) | 4 |
| v0.10.3 | [docs/roadmap/v0.10.3.md](docs/roadmap/v0.10.3.md) | 7 |
| v0.10.2 | [docs/roadmap/v0.10.2.md](docs/roadmap/v0.10.2.md) | 1 |
| v0.10.1 | [docs/roadmap/v0.10.1.md](docs/roadmap/v0.10.1.md) | 4 |
| v0.10.0 | [docs/roadmap/v0.10.0.md](docs/roadmap/v0.10.0.md) | 4 |
| v0.9.1 | [docs/roadmap/v0.9.1.md](docs/roadmap/v0.9.1.md) | 10 |
| v0.9.0 | [docs/roadmap/v0.9.0.md](docs/roadmap/v0.9.0.md) | 8 |
| v0.8.1 | [docs/roadmap/v0.8.1.md](docs/roadmap/v0.8.1.md) | 5 |
| v0.8.0 | [docs/roadmap/v0.8.0.md](docs/roadmap/v0.8.0.md) | 14 |
| v0.7.1 | [docs/roadmap/v0.7.1.md](docs/roadmap/v0.7.1.md) | 6 |
| v0.7.0 | [docs/roadmap/v0.7.0.md](docs/roadmap/v0.7.0.md) | 10 |
| v0.6.0 ~ v0.6.2 | [docs/roadmap/v0.6.md](docs/roadmap/v0.6.md) | 4 |
| v0.1.0 ~ v0.5.0 | [docs/roadmap/v0.1.0-v0.5.0.md](docs/roadmap/v0.1.0-v0.5.0.md) | 25 |

## v0.14.0 · 계획

개인 및 오픈소스 사용자가 매일 쾌적하고 믿고 쓸 수 있는 상용급 완성도(성능 · 안정성 · 기능 · 품질)를 확보한다. 엔터프라이즈 보안·거버넌스, 멀티 OS, 멀티 호스트, 다중 Forge, 내장 LSP 등 과설계 항목은 제외하고, 실사용 체감 병목과 일상 워크플로의 마지막 10% 마감에 집중한다.

| Phase | 검증할 일 |
|---|---|
| 0 | v0.13.0 로드맵 이관, 게시된 v0.13.0 스키마·업그레이드 CI 기준선(10번째) 편입, 브라우저 메모리·지연 측정 하네스(`memory-soak.pw.ts`, `make perf-check`) 구축. |
| 1 | 브라우저 렌더러 메모리 상한(세션 캐시 16 MiB/50턴·비활성 터미널 5분 해제/재수화)과 Web Worker 기반 Markdown/Shiki 오프로딩·`Composer` 격리로 INP·Long Task를 개선한다. |
| 2 | 긴 대화 이력 인덱스(JSONL 오프셋·OpenCode 확정 페이지 LRU), `fsnotify` 증분 파일 트리, 4,000자 제한 해제 청크 FTS5 검색·점프, `/` 경량 프롬프트 스니펫을 추가한다. |
| 3 | Detached PTY(`pty-host`) 무중단 Daemon 교체, 업데이트 Drain 모드, 경량 리소스 제한(`systemd-run`/`setrlimit` 폴백)·전 Provider 10분 유휴 워커 정리, 자동 검증 백업과 모바일 망 전환 복원력을 구현한다. |
| 4 | Git 실전 마감(Hunk 부분 스테이징/되돌리기·3-Way 병합 충돌 해결+에이전트 위임·브랜치/커밋 로그)과 멀티 탭 파일 뷰어·외부 에디터(`VS Code`/`Cursor`/`Zed`) 열기를 추가한다. |
| 5 | 설치된 CLI 자동 감지 온보딩, `scripts/dev open`·모바일 QR 페어링, 설정 내 앱 업데이터, 로컬 단가표 기반 비용 추정과 개인 지출 경고를 추가한다. |
| 6 | 기존 `Ez-Error` 기반 에러 코드 확대, 영문/한국어(`en`/`ko`) 동적 분할 경량 i18n, 원인+1클릭 해결 에러 안내, 5분 퀵스타트 README와 `docs/guides/` 문서 정리를 완료한다. |
| 7 | Playwright CI Firefox 편입, 전 화면 WCAG 2.1 AA + 고대비 테마 + `?` 단축키 치트시트, JSONL·ACP·SSE·Diff Go 파서 퍼징, 장기 Soak·전체 스크린샷 일괄 검토 후 v0.14.0을 릴리스한다. |

### 결정

- **범위(개인·오픈소스 집중)**: SSO/RBAC/감사/컨테이너 샌드박스, 멀티 OS(macOS/ARM64), 멀티 호스트, 다중 Forge(GHES/GitLab), 내장 LSP, 대규모 배치 엔진, 오프라인 CRDT, Prometheus/Grafana는 v0.14.0에서 의도적으로 제외한다.
- **스크린샷 검토**: v0.12.0과 마찬가지로 Phase 0~6의 PR/CI 병합을 연속 진행하고, Phase 7에서 전체 데스크톱(`1440×900`)·모바일(`390×844`) 화면(한국어·영어·고대비 포함)을 일괄 검토한다.
- **i18n · 예산 기본값**: 언어는 브라우저 언어 자동 감지(`ko`/`en`) + 설정 수동 전환을 기본으로 하고, 개인 지출 예산 100% 도달 시에는 예약 실행·검사 자동 재시도만 일시 중지하며 수동 프롬프트는 경고 확인 후 허용한다.
- **하위 호환**: 모든 SQLite 변경은 `user_version = 6`을 유지하는 추가(`registrySteps`) 단계로만 구성하고, 새 Gateway 요구 기능은 IPC 계약에 선언해 v0.9.1~v0.13.0 업그레이드·원복 호환을 유지한다.

### 목표 기준 (v0.13.0 실측 대비)

- **브라우저 메모리**: 24h 연속 사용 `<= 250 MiB`, 탭 1,000회 전환 정상상태 증가 `< 2%` (v0.13.0 8h `381.3 MiB` · 탭1K `+19.7%`).
- **체감 응답성**: 일반 타이핑 `p95 <= 50ms`, 3x 감속+이중 스트리밍 `p95 <= 80ms`, 목록 Long Task(`>50ms`) `0건`, 5,000턴 이력 페이징 `p95 <= 200ms`, 10,000파일 트리 `p95 <= 100ms`, 초기 JS `<= 250KB gzip / <= 220KB zstd`.
- **안정성·품질**: Detached PTY로 터미널 유지 Daemon 교체, 모바일 재연결 `<= 800ms`, Crash-free `>= 99.9%`, 3대 브라우저(Chromium·WebKit·Firefox) + 전 화면 WCAG 2.1 AA + `en`/`ko` i18n + 파서 퍼징.

## v0.14.0 · Phase 0 · 기준선 잠금, v0.13.0 업그레이드 편입과 메모리·지연 측정 하네스

**변경**

- 게시한 v0.13.0의 로드맵 기록을 [docs/roadmap/v0.13.0.md](docs/roadmap/v0.13.0.md)로 옮기고 v0.14.0의 8개 Phase 계획과 목표 기준을 적었다.
- GitHub에 게시된 v0.13.0 아카이브(`sha256:6925e0f7…58a0`)의 실제 Daemon이 생성한 DB 스키마를 `internal/ade/testdata/store-schema-v0.13.0.json`에 기록하고 `previousStoreReleases`와 `.github/workflows/ci.yml`의 `upgrade-c` 샤드(총 10개 기준선)에 추가했다.
- 장기 탭 전환·다중 터미널 메모리 회귀 하네스 `web/tests/memory-soak.pw.ts`를 추가하고 CI `frontend` 작업과 `Makefile`의 `make perf-check`에 연결했다.
- `scripts/progress-latency.py`가 `page_row`·`created_received`와 함께 관측 기준 `daemon_row_observed` 분위를 함께 보고하도록 보강했다.

**검증**

- `gofmt`, `go vet -tags sqlite_fts5 ./...`, `go test -race -tags sqlite_fts5 ./internal/ade -run '^Test(TheStoreKeepsWhatThePreviousReleasesDeclare|ANewStoreDeclaresTheRecordedSchema|AStoreOfAPreviousReleaseOpensWithoutLosses|OnlyTheStoreSchemaDeclaresSchema|OnlyTheV090RecordGuardsWhatV090Added)'`, 비-FTS5 및 `lockcheck` 스키마 테스트 모두 통과(`0.8.1`·`0.9.0`·`0.9.1`·`0.11.0`·`0.12.0`·`0.13.0` 전체 손실 없음).
- `python3 scripts/check-release-docs.py`(37개 문서 94개 로컬 링크, 11개 프리셋), `ruff check .`, CI 10개 기준선 샤드 매핑 검증, `pnpm -C web lint && pnpm -C web build`, `node web/tests/entry-size.mjs`(초기 JS `raw 764,663B / gzip 242,001B / zstd 209,625B`) 통과.
- `EZ_CODE_MEMORY_BENCH=1 EZ_CODE_MEMORY_BENCH_CYCLES=40 pnpm -C web exec playwright test memory-soak.pw.ts` 기준선 측정(v0.13.0):
  - 36세션(각 60턴) 18회 예열 후 40회 전환: JS 힙 `16.63 → 19.39 MB (+16.6%)`, DOM 노드 `1,910 → 2,038`, 이벤트 리스너 `450 → 490`.
  - 터미널 탭 4개(각 1,200줄 출력) 추가 후: JS 힙 `23.95 MB`, DOM 노드 `3,055`, 리스너 `676`, 마운트된 `.xterm` 화면 `4개` 유지(Phase 1 비활성 해제 개선 대상).

**한계**

- Phase 0은 기준선 고정과 측정 하네스 구축 단계이며 런타임 동작·와이어·UI는 변경하지 않았다. 브라우저 메모리 상한과 Web Worker 렌더링·INP 개선은 Phase 1에서 반영한다.

## v0.14.0 · Phase 1 · 브라우저 렌더러 메모리 상한과 Web Worker·입력 우선 렌더링

**변경**

- **바이트 상한 세션 캐시**: `web/src/store/app-store.ts`와 `web/src/lib/conversation-state.ts`에 총 16 MiB 바이트 LRU 상한과 비활성 세션 100메시지(50턴) 꼬리 절단을 도입했다. 절단된 캐시를 다시 열면 `applyHistoryHead`가 최신 페이지와 실제 `olderCursor`로 매끄럽게 교체한다.
- **비활성 터미널 자동 해제·재수화**: `web/src/components/tools/TerminalPanel.tsx`에서 5분 이상 숨겨진 탭의 xterm.js 인스턴스와 WebSocket을 자동 해제하고, 탭을 다시 선택하면 Daemon 4 MiB 링 버퍼(`/history`)에서 손실 없이 재수화한다. 비활성 탭의 출력 인용도 `/history` 폴백으로 동작한다.
- **Web Worker 기반 Markdown/Shiki 오프로딩**: `web/src/lib/markdown-shiki.ts`·`markdown-worker.ts`·`markdown-worker-client.ts`를 분리하고 `vite.config.ts`에 `worker: { format: "es" }`를 설정해 비스트리밍 코드 펜스·장문(`>= 6,000자`) Markdown 강조를 로컬 정적 ES 모듈 워커(`106 KB`, CSP `'self'`, CDN 0건)로 오프로딩했다.
- **입력 우선 렌더링과 zero-alloc 진행률 비교**: `web/src/lib/input-priority.ts`로 `Composer` 타이핑 중 스트리밍 플러시를 95ms+rAF로 양보하고, `ChatPane.tsx`의 `Composer` props/콜백을 안정화했으며, `web/src/store/progress.ts`의 `JSON.stringify` 비교를 필드 직접 비교(`sameSummary`)로 교체했다.

**검증**

- `pnpm -C web lint && pnpm -C web build && (cd web && node tests/entry-size.mjs) && pnpm -C web test:coverage`: 244개 파일 2,218개 테스트 통과(Statements 84.79%, Branches 77.36%, Functions 81.39%, Lines 87.04%). 초기 JS `raw 766,933B / gzip 242,636B (<=250KB) / zstd 210,109B (<=220KB)`, 별도 워커 청크 `106 KB`.
- `EZ_CODE_MEMORY_BENCH=1 EZ_CODE_MEMORY_BENCH_CYCLES=40 pnpm -C web exec playwright test memory-soak.pw.ts` (v0.13.0 기준선 → Phase 1):
  - 예열 후 JS 힙: `16.63 → 12.75 MB (-23.3%)`, 40회 세션 전환 후 JS 힙: `19.39 → 14.86 MB (-23.4%, 증가 +16.55%)`.
  - 터미널 탭 4개(각 1,200줄) 후: JS 힙 `23.95 → 17.58 MB (-26.6%)`, DOM 노드 `3,055 → 2,427 (-20.6%)`, 리스너 `676 → 567 (-16.1%)`, 활성 `.xterm` 화면 `4 → 1개 (-75%)`, 첫 탭 재활성화 시 출력 손실 없음 확인.
- `EZ_CODE_CPU_BENCH=1 EZ_CODE_LIST_BENCH=1 EZ_CODE_LIST_BENCH_SECONDS=5 EZ_CODE_LIST_BENCH_TASKS=650 EZ_CODE_TEST_RENDER=1 pnpm -C web exec playwright test cpu-rendering.pw.ts session-list.pw.ts stream-render.pw.ts`: 8/8 통과.
  - 2,000턴 스트림 렌더링: `turnRendersPerEvent 1.0`, `paneRendersPerEvent 1.025`, `scriptMsPerEvent 2.3ms`.
  - 200세션·20실행·650작업 목록(4x CPU 감속): 데스크톱 `overview p50 5.3ms / p95 48.9ms`, 모바일 `p50 4.3ms / p95 53.4ms`, Long Task `0건`.
  - 4x CPU 감속 분할 타이핑: 일반 모드 `p50 38.5ms / p95 72.8ms`, CPU 절약 모드 `p50 29.5ms / p95 45.2ms (Long Task 0건)`.
- `go test -race ./internal/ade -run "TestGatewayServes|TestWebTypes"`, `python3 scripts/check-release-docs.py`, `ruff check .` 통과.

**한계**

- 24시간 장기 연속 메모리 Soak은 Phase 7 종합 Soak에서 최종 검증한다. 서버 측 긴 대화 JSONL 페이징·파일 트리 캐시·본문 전체 청크 검색은 Phase 2에서 구현한다.

## v0.14.0 · Phase 2 · 긴 대화 이력 인덱스, 증분 파일 트리, 전체 본문 청크 검색과 프롬프트 스니펫

**변경**

- **JSONL 바이트 오프셋 인덱스와 OpenCode 확정 페이지 캐시**: `internal/ade/history_index.go`, `agent_sessions.go`, `provider_pi_rpc.go`, `provider_omp_acp.go`, `provider_acp.go`, `history.go`에 추가 테이블 `agent_history_offsets`와 `ReadAt` 기반 `O(page_size)` JSONL 페이지 읽기(추가 전용 증분 인덱싱·파일 변경 즉시 검증·`toolResult` 결합 포함) 및 OpenCode V2 확정 과거 페이지 32 MiB LRU 캐시(빈 EOF 페이지 비캐시·압축/복원/삭제 시 무효화)를 추가했다.
- **`fsnotify` 무효화 증분 파일 트리 캐시**: `internal/ade/workspace_tree_cache.go`, `workspace_files.go`, `workspace_file_write.go`, `workspace_search.go`, `workspace_watcher.go`에 최대 64,000 엔트리 디렉터리·평면 파일 목록 캐시를 도입했다. `openat2` 커널 경로 검증과 디렉터리 스탬프(`dev/ino/mtime/ctime`) 이중 검사를 유지하면서 `workspaceWatcher` 변경 경로와 쓰기·체크포인트 복원 시 해당 경로만 선택적으로 무효화한다.
- **128 KiB 청크 FTS5 전체 본문 검색과 필터·점프 (`search-v2`)**: `store_schema.go`에 롤백 호환 테이블(`session_messages_index` 4,000자)을 그대로 둔 채 4,000자 초과 본문을 64자 겹침 청크로 최대 128 KiB까지 색인하는 `session_message_chunks`·`message_chunks_fts`·`message_chunks_backend`를 추가하고 `session_purge.go`에 연결했다. `GET /api/search`에 `project`/`provider`/`from`/`to` 필터와 `messageId` 반환을 추가했고, `CommandPalette.tsx`의 필터 바 및 `ChatPane.tsx`의 자동 이전 페이지 로드(최대 20페이지)·스크롤·3초 강조 점프를 구현했다.
- **경량 프롬프트 스니펫 (`snippets-v1`)**: `internal/ade/snippets.go`(`prompt_snippets` 테이블, 최대 100개, 단축 이름 대소문자 무시 고유, 16 KB 본문, 낙관적 동시성 `revision`, SSE `snippets` 이벤트)와 `Composer.tsx` `/` 자동완성 지연 로드 즉시 삽입, 지연 로드 `SnippetManagerModal.tsx`를 추가했다.
- `internal/ade/testdata/store-schema.json`과 IPC 계약(`search-v2`, `snippets-v1`)을 갱신했다.

**검증**

- `go test -v -race -tags sqlite_fts5 ./internal/ade -run '^Test(JSONLOffsetIndex|HistoryPageCache|WorkspaceTreeCache|PromptSnippets|SearchV2)'`:
  - **5,000메시지 JSONL 인덱스 페이징(`-race`)**: 25페이지 연속 조회 `p50 17.1ms / p95 21.4ms / max 21.4ms` (목표 `<= 200ms`).
  - **10,000파일 워크스페이스 트리 캐시(`-race`)**: 콜드 `78.8ms`, 웜 `3.08ms` (목표 `<= 100ms`).
  - 128 KiB 경계·4,000자 걸침 구문 FTS5 및 비-FTS5 부분 문자열 검색, `project`/`provider`/`from`/`to` 필터, 스니펫 CRUD·100개 한도 검증 통과.
- 스키마 호환성(`0.8.1`~`0.13.0` 손실 0건), 비-FTS5 빌드, `lockcheck`, `session_purge`, `config_trust_routes`, `ipc_test`, `TestWebTypes`, `go vet -tags sqlite_fts5 ./...` 모두 통과.
- `pnpm -C web lint && pnpm -C web build && (cd web && node tests/entry-size.mjs) && pnpm -C web test:coverage`: 246개 파일 2,223개 테스트 통과(Statements 84.7%, Branches 77.3%, Functions 81.35%, Lines 86.96%). 초기 JS `raw 767,661B / gzip 242,790B / zstd 210,248B`.
- `python3 scripts/check-release-docs.py`, `ruff check .` 통과.

**한계**

- v0.13.0 이전에 색인이 완료된 기존 세션의 4,000자 초과 구간은 해당 세션에 새 턴이 추가되거나 재색인될 때 청크 테이블에 채워진다. Detached PTY 무중단 교체·Drain·자원 제한·자동 백업은 Phase 3에서 구현한다.

## v0.14.0 · Phase 3 · Detached PTY 무중단 교체, Drain 모드, 자원 제한, 자동 백업과 모바일 복구

**변경**

- **Detached PTY (`pty-host`, `detached-pty-v1`)**: `cmd/ez-code/main.go`와 `internal/ade/pty_host_linux.go`, `terminal_registry.go`, `server.go`, `update_readiness.go`에 독립 세션(`Setsid`)으로 PTY와 4 MiB 링 버퍼를 소유하고 `<instance-root>/ptys/<id>.sock`(`0700`/`0600`)으로 통신하는 `pty-host`를 구현했다. 새 Daemon 기동 시 같은 부팅 ID·UID·PID 시작 시각이 검증된 `pty-host`를 자동 재접속(`adoptDetached`)해 Daemon 교체 중에도 셸과 버퍼가 유지되며, `scripts/release.py`는 양쪽 릴리스가 모두 `detached-pty-v1`을 선언할 때(`--strict-terminals` 미지정 시) 열린 Detached 터미널을 업데이트 차단에서 제외한다. `scripts/dev stop-all`은 모든 `pty-host`도 함께 정리한다.
- **업데이트 Drain 모드 (`update-drain-v1`)**: `internal/ade/update_admission.go`, `error_codes.go`, `server.go`, `scripts/release.py`에 `GET/POST /ipc/update/drain`과 `--drain`/`--drain-timeout` 옵션을 추가했다. Drain 중에는 신규 턴·세션·대기열·명령·예약 시작만 `503 (Ez-Error: update-draining)`으로 거절하고, 조회·스트리밍·진행 중 작업 완료·권한/질문 응답·중단은 정상 허용한다.
- **경량 자원 제한과 통합 10분 유휴 워커 정리**: `internal/ade/resource_limits_linux.go`, `command_process_linux.go`, `diagnostics_api.go`에서 `systemd-run --user --scope`(cgroup v2) 가용 여부를 감지하고 미지원 환경(비-systemd WSL2 등)에서는 `setrlimit(RLIMIT_AS)` 폴백을 적용하며 `GET /api/diagnostics`에 `resources` 상태를 노출한다. Pi(`provider_pi_rpc.go`)와 ACP(`provider_acp.go`)의 유휴 정리 주기를 Claude Code와 동일한 기본 10분(`EZ_CODE_WORKER_IDLE_SECONDS`)으로 통합했다.
- **자동 검증 SQLite 백업과 유지보수**: `internal/ade/store_health.go`의 보관 개수를 7개로 늘리고 `upkeepStore` 일일 유지보수에 `PRAGMA wal_checkpoint(PASSIVE)`·`PRAGMA incremental_vacuum(64)`와 24시간 주기 자동 검증 백업(`VACUUM INTO` + `integrity_check`, `EZ_CODE_AUTO_BACKUP_HOURS`)을 추가했다.
- **모바일 망 전환 즉시 복구와 중복 토스트 억제**: `web/src/lib/stream-supervisor.ts`와 `app-store.ts`에 `online`·`visibilitychange`·`navigator.connection.change` 이벤트 시 잔여 백오프를 건너뛰거나 반열림(half-open) 소켓을 즉시 프로브·재연결하는 `nudge()`를 추가하고, `toast-store.ts`에서 동일 오류 토스트 연쇄를 1건으로 병합했다.

**검증**

- `go test -v -race -tags sqlite_fts5 ./internal/ade -run '^Test(DetachedPTY|StoreAutoBackup|UpdateDrain|ResourceLimiter|ACPReapIdle|StoreBackups|Terminal|UpdateReadiness|UpdateAdmission|ProcessUmask|EveryRouteReachesNative|GatewayRequires|GatewayNegotiates|WebTypes)'` 및 `lockcheck` 태그 테스트 모두 통과:
  - 실제 `pty-host` 프로세스 기동 → 명령 실행 → Daemon 1 종료(`shutdownForExit`) → Daemon 2 `adoptDetached` → 4 MiB 링 버퍼 출력(`detached-before-15`) 재수화 → 리사이즈·후속 입력(`detached-after-27`) → `?allowDetachedTerminals=1` 비차단 확인 → 명시적 `dismiss` 및 소켓/메타 정리 전 과정 통과(`0.65s`).
  - Drain 모드 신규 요청 `503 (update-draining)` 거절 및 중단·권한 응답·조회 허용, 자동 검증 백업 7개 보관·중복 방지, cgroup v2 / `rlimit-fallback` 정책 래핑, ACP 유휴 세션 캐시 정리 검증 통과.
- `pnpm -C web lint && pnpm -C web build && (cd web && node tests/entry-size.mjs) && pnpm -C web test:coverage`: 246개 파일 2,224개 테스트 통과(Statements 84.68%, Branches 77.3%, Functions 81.35%, Lines 86.95%). 초기 JS `raw 768,363B / gzip 242,982B / zstd 210,427B`.
- `python3 scripts/check-release-docs.py`, `ruff check .` 통과.

**한계**

- v0.13.0 이하 이전 릴리스로의 롤백 시에는 이전 바이너리가 `detached-pty-v1`을 알지 못하므로 안전을 위해 기존처럼 열린 터미널이 있으면 롤백을 차단한다. Git Hunk 부분 스테이징·3-Way 충돌 해결·멀티 탭 파일 뷰어·외부 에디터 열기는 Phase 4에서 구현한다.

## v0.14.0 · Phase 4 · Git 실전 마감, 멀티 탭 파일 뷰어와 외부 에디터 열기

**변경**

- **Git 고급 API (`git-advanced-v1`)**: `internal/ade/workspace_git_advanced.go`, `workspace_git.go`, `gateway.go`, `ipc_test.go`에 3-Way 병합 충돌 조회·해결(`GET /git/conflicts`, `GET /git/conflicts/file` `:1:`/`:2:`/`:3:` + 작업 트리 ETag, `POST /git/conflicts/resolve` 원자적 저장·스테이징), 브랜치 목록·생성·안전/강제 삭제(`GET/POST/DELETE /git/branches`), 확장 커밋 이력 페이징(`GET /git/log?limit=60&skip=...`)을 추가하고 `GET /git` 응답에 `conflicts` 목록을 포함했다.
- **Git 패널 실전 마감**: `web/src/components/tools/git-diff.ts`, `GitConflictResolver.tsx`, `GitPanel.tsx`에 Unified/Split Diff 뷰어 블록별 `이 블록 스테이징`·`이 블록 해제`·`이 블록 되돌리기`(기존 `/git/hunk` 연동), 충돌 배너 및 3-Way 충돌 해결기(블록별 `현재(Ours)`/`상대(Theirs)`/`둘 다`/`직접 편집`, 3-Way 원본 비교, 1클릭 `에이전트에게 맡기기` 프롬프트 삽입), 브랜치 생성·삭제 패널과 60건 이상 커밋 이력 확장 보기를 추가했다.
- **멀티 탭 파일 뷰어, 파일 내 검색과 추가 문법 강조**: `web/src/store/editor-buffers.ts`, `EditorTabs.tsx`, `editor-search.ts`, `editor-languages.ts`, `FilesPanel.tsx`에 워크스페이스당 최대 12개 멀티 탭(미저장 버퍼·스크롤·커서 위치 독립 보존, 미저장 탭 닫기 확인, 중클릭/버튼/`Alt+W` 닫기), CodeMirror 6 기반 파일 내 검색(`Ctrl/Cmd+F`, 대소문자 구분, 일치 강조·이전/다음 이동)과 지연 로드 추가 언어 하이라이팅(Shell, SQL, TOML, C/C++, Dockerfile — 신규 npm 의존성 0개)을 추가했다.
- **외부 에디터에서 열기**: `web/src/lib/external-editor.ts`, `ui-persist.ts`, `shared-preferences.ts`, `SettingsModal.tsx`, `file-menus.tsx`, `FilesPanel.tsx`에 `VS Code`(`vscode://`), `Cursor`(`cursor://`), `Zed`(`zed://`) 및 사용자 지정 URI 템플릿(위험 스킴 차단) 설정과 파일 헤더(현재 줄 번호 포함)·파일 트리 메뉴 1클릭 실행 버튼을 추가했다.

**검증**

- `go vet -tags sqlite_fts5 ./...`, `go test -race -tags sqlite_fts5 -run 'TestGit|TestWorkspaceGit|TestEveryRoute|TestGatewayRequires|TestIPC' ./internal/ade/...` 및 비-FTS5 테스트 통과:
  - 실제 Git 병합 충돌 생성 → `GET /git` `conflicts` → `GET /git/conflicts/file`(`:1:`/`:2:`/`:3:`+ETag) → 오래된 ETag `409`/`.git` 경로 `400` 거절 → `POST /git/conflicts/resolve` 원자적 저장·스테이징 및 충돌 해제 검증.
  - 슬래시 포함 브랜치 생성·전환·현재/미병합 브랜치 삭제 거절(`409`)·강제 삭제(`204`) 및 커밋 이력 페이징(`limit`/`skip`/`hasMore`) 검증.
  - `TestEveryRouteReachesNativeOnlyThroughTheGate`(179개 라우트), `TestGatewayRequiresTheFeaturesTheWebDoesNotCheck`(`git-advanced-v1`) 통과.
- `pnpm -C web run build && pnpm -C web run lint && pnpm -C web test && (cd web && node tests/entry-size.mjs)`: 250개 파일 2,237개 테스트 통과(ESLint 경고 0건). 초기 JS `raw 771,262B / gzip 243,917B (<=250KB) / zstd 211,275B (<=220KB)`.
- `python3 scripts/check-release-docs.py` 통과.

**한계**

- 멀티 탭의 코드 편집기 상태는 페이지 새로고침 시까지 브라우저 메모리에 유지된다(디스크 임시 자동 저장은 하지 않으며, 이탈 시 `beforeunload` 경고를 유지한다). 설치된 CLI 자동 감지 온보딩, `scripts/dev open`·QR 페어링, 앱 내 업데이터, 로컬 단가표·예산 경고는 Phase 5에서 구현한다.

## v0.14.0 · Phase 5 · 1분 온보딩, QR 모바일 페어링, 앱 내 업데이터와 개인 지출 예산

**변경**

- **읽기 전용 CLI 자동 감지 온보딩 (`onboarding-v1`)**: `internal/ade/onboarding.go`, `web/src/components/modals/OnboardingWizard.tsx`, `DashboardView.tsx`에 설치된 공식 Agent CLI(`opencode`, `claude`, `codex`, `pi`, `omp`, `agy`, `gemini`)의 PATH 탐색·`--version` 조회(2초 타임아웃, 인증 파일 무접근)와 `EZ_CODE_LAUNCH_CWD` Git 저장소 제안(`GET /api/onboarding/detect`), 비차단 온보딩 배너 및 지연 로드 3단계 마법사(Provider 등록 → 프로젝트 등록 → 첫 세션 시작)를 추가했다.
- **1-Click 로컬 접속 & 로컬 SVG QR 모바일 페어링**: `internal/ade/browser_sessions.go`, `gateway.go`, `scripts/dev`, `web/src/lib/qr-svg.ts`, `PairingGate.tsx`, `QrPairSection.tsx`, `SettingsModal.tsx`에 60초 단발 `open-token` 자동 인증(`./scripts/dev open`, `GET /auth/open?token=...`)과 10분 일회용 페어링 코드·접속 URL 발급(`POST /auth/pair-code`), 무의존성 로컬 ISO/IEC 18004 SVG QR 코드 렌더링 및 `/#pair=<code>` 해시 즉시 제거·자동 페어링을 추가했다.
- **앱 내 업데이터 상태 · Drain 모드 (`updater-v1`)**: `internal/ade/updater_routes.go`, `update_admission.go`, `web/src/components/settings/UpdateSection.tsx`, `SettingsModal.tsx`에 현재 버전·로컬 staged 릴리스·교체 준비 상태·Detached 터미널 유지 수 조회(`GET /api/system/updates`), 명시적 opt-in 원격 최신 릴리스 확인(`?checkRemote=1`), 릴리스 스테이징 검증(`POST /api/system/updates/stage`), Drain 모드 전환(`POST /api/system/updates/drain`) 및 교체 명령 복사 UI를 추가했다.
- **로컬 모델 단가표 & 개인 지출 예산 경고 (`budget-v1`)**: `internal/ade/store_schema.go`(additive `model_pricing`, `usage_budgets`, `user_version=6` 유지), `internal/ade/pricing_budgets.go`, `schedules.go`, `check_rounds.go`, `web/src/components/usage/BudgetPricingSection.tsx`, `UsageView.tsx`, `Composer.tsx`에 Provider 보고 비용과 미보고 턴 로컬 추정 비용 분리 집계, 일/월 개인 지출 예산(경고 임계치 기본 80%, 100% 도달 시 자동 예약 실행 및 자동 검사 재시도만 일시 중지하고 수동 프롬프트는 비차단 경고 표시 후 계속 허용), 편집 가능한 로컬 모델 단가표를 추가했다.

**검증**

- `go vet -tags sqlite_fts5 ./...`, `go test -race -tags sqlite_fts5 -run 'TestOnboardingDetect|TestUpdaterRoutes|TestPricingAndPersonalBudget|TestGatewayOpenToken|TestANewStoreDeclares|TestTheStoreKeeps|TestAStoreOfAPreviousRelease|TestOnlyTheStoreSchema|TestOnlyTheV090Record|TestEveryRouteReachesNative|TestGatewayRequiresTheFeatures|TestSessionPurge|TestWebTypes' ./internal/ade/...` 및 비-FTS5 스키마·예산 테스트 통과:
  - 가짜 CLI 바이너리·Git 디렉터리 기반 `detectOnboarding`, opt-in 원격 릴리스 확인·Drain 모드 토글·스테이징 검증, `usage_ledger` Provider 보고/로컬 추정 분리 집계·80% 경고·100% 자동 실행 일시 중지, `open-token` 단발 소비(재사용 `401`)·`POST /auth/pair-code` 검증.
  - `store-schema.json` 갱신 및 이전 6개 릴리스(`0.8.1`~`0.13.0`) 무손실 업그레이드·롤백 호환 검증, `TestEveryRouteReachesNativeOnlyThroughTheGate`(189개 라우트), `TestGatewayRequiresTheFeaturesTheWebDoesNotCheck`(`onboarding-v1`, `updater-v1`, `budget-v1`), `TestWebTypes` 통과.
- `pnpm -C web run build && pnpm -C web run lint && (cd web && node tests/entry-size.mjs)` 및 `Phase5Features.test.tsx`, `qr-svg.test.ts`, `UsageView.test.tsx`, `Composer.test.tsx`, `DashboardView.test.tsx`, `text-size.test.ts`, `pane-terms.test.tsx`, `seams.test.ts` 통과(ESLint 경고 0건). 초기 JS `raw 772,650B / gzip 244,421B (<=250KB) / zstd 211,605B (<=220KB)`.
- `ruff check scripts/`, `python3 scripts/check-release-docs.py` 통과.

**한계**

- 앱 내 업데이터는 원격 바이너리를 자동 다운로드·실행하지 않고 opt-in 최신 버전 확인, 로컬 staged 릴리스 검증, Drain 모드 전환 및 교체 CLI 명령 안내까지 담당한다. 경량 `en`/`ko` i18n, 구조화 에러 코드, 5분 Quickstart 문서는 Phase 6에서 구현한다.

## v0.14.0 · Phase 6 · 경량 `en`/`ko` i18n, 구조화 에러 코드와 5분 Quickstart 문서

**변경**

- **구조화 에러 코드 · 파라미터 계약 (`i18n-codes-v1`)**: `internal/ade/error_codes.go`, `gateway.go`(롤백 호환을 위해 `daemonFeatures`에만 선언), `provider_control.go`, `browser_sessions.go`, `workspace_git_advanced.go`에 `Ez-Error-Params` JSON 헤더와 `refuseWithCodeParams` 헬퍼, 신규 코드(`provider-offline`, `budget-auto-paused`, `git-conflict`, `git-dirty`, `project-delete-active`, `invalid-open-token`, `invalid-pair-code`)를 추가했다. 기존 HTTP 상태 코드와 한국어 본문은 변경하지 않아 구버전 클라이언트 호환을 유지한다.
- **무의존성 경량 `en`/`ko` i18n & 브라우저 언어 자동 감지**: `web/src/lib/i18n/`(`ko.ts`, 지연 로드 `en.ts`, `index.ts`, `error-codes.ts`), `web/src/lib/use-t.ts`, `web/src/lib/api.ts`, `ui-persist.ts`, `shared-preferences.ts`, `ui-store.ts`, `seams.test.ts`에 `locale` 공유 설정(`auto` 기본값 = 브라우저 언어 자동 감지, `ko`/`en` 수동 전환, `<html lang>` 동기화), `Intl` 날짜·숫자·통화 포매터, `Ez-Error`+`Ez-Error-Params` 기반 1클릭 해결 액션 매퍼(`describeApiError`, `toastApiError`)를 추가했다. `AppShell`, `DashboardView`, `SettingsModal`, `Composer`, `PairingGate`의 주요 UI와 설정 언어 선택기를 연결했고, 기존 한국어 테스트 안정성을 위해 `web/vitest.config.ts`·`vitest.coverage.ts`·`playwright.config.ts`의 기본 테스트 브라우저 로케일을 `ko-KR`로 고정했다.
- **영문·한국어 5분 Quickstart & 가이드 문서**: `README.en.md`, `docs/compatibility.en.md`, `docs/guides/`(`getting-started.md`, `providers.md`, `mobile-tailscale.md`, `troubleshooting.md`)를 작성하고 `README.md` 상단 링크, `scripts/package-release.py`(오프라인 배포 아카이브 포함), `scripts/check-release-docs.py`(43개 문서 119개 로컬 링크 검증)를 갱신했다.

**검증**

- `gofmt -l .`, `go vet -tags sqlite_fts5 ./...`, `go test -race -tags sqlite_fts5 -run 'TestI18nErrorCodes|TestAdmitOfflineProvider|TestRedeemInvalidOpenToken|TestTheDaemonAnnouncesErrorCodes|TestPromptRefusals' ./internal/ade/...` 통과.
- `ruff check .`, `python3 scripts/check-release-docs.py` 통과(43개 문서 119개 로컬 링크·11개 프리셋 검증).
- `pnpm -C web run build && pnpm -C web run lint && (cd web && node tests/entry-size.mjs)` 통과(ESLint 경고 0건, 초기 JS `raw 779,576B / gzip 247,448B (<=250KB) / zstd 213,807B (<=220KB)`).
- `vitest run` (`i18n.test.tsx`, `seams.test.ts`, `text-size.test.ts`, `pane-terms.test.tsx`, `DashboardView.test.tsx`, `AppShell.test.tsx`, `Phase5Features.test.tsx` — 7개 파일 117개 테스트 통과: `ko`/`en` 100% 키·플레이스홀더 대칭, 자동 감지·수동 전환·실시간 재렌더, `Ez-Error` 액션 토스트 검증).

**한계**

- 상세 도구 패널(Git·진단·작업 보드 등)의 일부 보조 레이블은 한국어 폴백을 유지하며 핵심 내비게이션·개요·설정·페어링·예산·구조화 에러 중심으로 `en`/`ko` 전환을 우선 적용했다. Firefox 3-브라우저 CI, WCAG 2.1 AA 전 화면 접근성·고대비 테마·단축키 치트시트, Go 파서 퍼징, 일괄 스크린샷 검토와 `v0.14.0` 릴리스 마무리는 Phase 7에서 진행한다.

## v0.14.0 · Phase 7 · Firefox 3-엔진 CI, WCAG 2.1 AA·고대비·단축키, Go 파서 퍼징과 `v0.14.0` 릴리스

**변경**

- **WCAG AAA 고대비 테마, 접근성 수정 & `?` 단축키 치트시트**: `web/src/theme.css`, `ui-persist.ts`, `shared-preferences.ts`, `dialogs.ts`, `seams.test.ts`, `SettingsModal.tsx`, `ShortcutsModal.tsx`(지연 로드), `AppShell.tsx`에 고대비 테마(`high-contrast`, 본문 대비 `>= 10:1`·2px 포커스 링), 입력창/터미널 외부에서 `?`로 여는 키보드 단축키 치트시트 모달을 추가했다. 전 화면 접근성 감사에서 발견한 `Switch`(`role="switch"`) 버튼의 누락된 `aria-label={label}`을 `web/src/ui/primitives.tsx`에서 수정했다.
- **전 화면 WCAG 2.1 AA 감사 & Firefox 3-브라우저 CI**: `web/tests/a11y-full.pw.ts`(개요·단축키·설정·QR/업데이터·사용량/예산·세션/편집기·Git/3-Way 충돌 해결기 — 데스크톱 `1440×900` 및 모바일 `390×844`, 한국어·영어·고대비 전 구간 검증 + 일괄 스크린샷 캡처), `web/playwright.config.ts`(`firefox` 엔진 허용) 및 `.github/workflows/ci.yml`(`frontend` 잡에서 Chromium + Firefox로 `a11y-full.pw.ts`, `mobile-a11y.pw.ts` 실행 — 기존 WebKit과 합쳐 3-엔진 CI 완성)을 구성했다.
- **Go 파서 퍼징**: `internal/acp/fuzz_test.go`(`FuzzACPConnRead`)와 `internal/ade/fuzz_parsers_test.go`(`FuzzParseJSONLIndexLine`, `FuzzGitParsers`, `FuzzSplitMessageForIndex`, `FuzzSemverAndPricingMatch`)를 추가해 외부 CLI JSON-RPC·JSONL·Git·UTF-8 청킹·Semver/단가 파서의 패닉·무한루프·UTF-8 손상 없음을 검증했다.
- **`v0.14.0` 버전 갱신 & 릴리스 노트**: `internal/ade/version.go`, `web/package.json`, `README.md`, `release-notes/v0.14.0.md`를 `v0.14.0`으로 갱신했다.

**검증**

- **Go 퍼징 · 정적 검사**: `gofmt -l .`, `go vet -tags sqlite_fts5 ./...`, `ruff check .`, `python3 scripts/check-release-docs.py`(v0.14.0 설치·11개 프리셋·44개 문서 118개 로컬 링크 통과) 및 5개 Go 퍼저 각 5초 실행 전원 패닉 0건:
  - `FuzzACPConnRead`: 126,859회 실행(신규 130건) · `FuzzParseJSONLIndexLine`: 6,421회 · `FuzzGitParsers`: 5,169회 · `FuzzSplitMessageForIndex`: 8,633회 · `FuzzSemverAndPricingMatch`: 7,430회.
- **`make perf-check` 최종 v0.14.0 지표**:
  - 초기 JS 번들: `raw 780,561B / gzip 247,896B (<=250KB) / zstd 214,314B (<=220KB)`(CDN 0건).
  - `memory-soak.pw.ts`(36세션×60턴, 40회 전환, 4터미널×1,200줄): 워밍업 후 `12.92 MB` → 세션 전환 후 `14.99 MB`(+16.02% 상한 내) → 터미널 후 `17.75 MB`, 활성 xterm `1`개(`problems: []`).
  - `session-list.pw.ts`(200세션·20실행·650작업, 4× CPU 스로틀): 데스크톱 `receivedToOverview p50 2.6 ms / p95 12.7 ms`, 모바일 `p50 2.3 ms / p95 10.7 ms`, 유휴 Long Task `0`건.
  - Go 벤치마크: `BenchmarkCoreSSEBrokerPublish` `0 B/op · 0 allocs/op`, `BenchmarkSearchDistribution(1000)` `19.6~30.9 ms`.
- **접근성 · UI · 테스트**: `Phase7Polish.test.tsx`, `i18n.test.tsx`, `seams.test.ts`, `text-size.test.ts`, `pane-terms.test.tsx`(5개 스위트 104개 테스트) 및 `a11y-full.pw.ts`(데스크톱 `1440×900` + 모바일 `390×844` 12장 스크린샷 캡처, 미레이블 버튼 0개, 가로 넘침 0px, 고대비 `>= 10:1`, 콘솔 오류 0건) 통과.

**한계**

- 로컬 WSL/Linux 개발 환경에 Playwright Firefox 바이너리가 사전 설치되지 않아 Firefox 3-엔진 실행은 CI(`Web build and tests`)에서 검증한다. `v0.14.0` 배포 태그는 사용자의 일괄 스크린샷 검토 및 최종 PR 병합 승인 후 생성한다.
