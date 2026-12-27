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
