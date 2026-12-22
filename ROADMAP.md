# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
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

## v0.10.5 · 전 영역 코드 점검·정확도·CPU 렌더링·성능 최적화

### Phase 1 · 벤치마크 하네스 자산화 및 Critical·High 결함 수정

- Go 마이크로벤치마크 8종(`internal/ade/perf_benchmarks_test.go`)과 GPU 비활성(`--disable-gpu --disable-gpu-compositing --disable-webgl`) CPU-only Playwright 벤치마크(`web/tests/cpu-rendering.pw.ts`)를 저장소에 추가했다.
- **보안·경계·기능 파손(Critical 4건)**: OMP/Pi MCP 브리지(`internal/ade/surface_mcp_bridge.go`)에 `X-Ez-Session`/`X-Ez-Directory` 세션·워크스페이스 바인딩, 엄격 JSON 검증(`DisallowUnknownFields`·깊이 검사)과 고정 메시지 ID 레이트리밋을 적용하고, `ExtensionsPanel.tsx` OMP 확장 토글 이중 `JSON.stringify`, `surface-form.ts` A2UI `multiselect` 2번째 선택 초기화, `MediaAssetsPanel.tsx` 동일 출처 `<iframe>` `sandbox=""` 및 `Escape` 닫기를 수정했다.
- **동시성·누수·정합성(High)**: `Provider.NativeConfig`/`ctrl.config` 데이터 레이스(`provider_config.go`, `provider_ux.go`), 외부 OMP/Pi 고아 프로세스 식별(`EZ_CODE_PROVIDER_PROFILE`, `provider_paths.go`, `native_orphans.go`), Pi RPC 중복 워커 누수 및 워커 종료 시 `extension_ui_request` 고루틴·주의 항목 정리(`provider_pi_rpc.go`), `providerSSEHub` 버퍼 초과 시 무음 유실 대신 재동기화 종료(`provider_adapter.go`), Pi/OMP 툴 `v2ExecutionTool` 30초 무한 재시도 폭주(`execution_rest.go`, `pi_jsonl.go`), Git 변경 API 배타 락 전환(`workspace_git_ops.go`, `workspace_git.go`, `workspace_github.go`), 일시 미노출 시 `pin` 삭제 방지(`shared_state.go`), 교차 프로젝트 다중 참조 원자적 승인·정착 이력 용량 분리(`boundary_transfers.go`), SQLite URI 특수문자 이스케이프(`sqlite_config.go`, `store_health.go`), A2A 저장소 스코프·임포트 필터(`a2a.go`), MCP stdio 회수 후 `-pgid` 시그널 방지(`mcp_client.go`)를 수정했다.
- **웹 스트리밍·UI 정합성**: `ChatPane.tsx` 동시 메시지 ID별 델타 버퍼 분리, `conversation-state.ts` `withLive()` 정본 파트 필드 보존, `follow-bottom.ts` rAF 취소 시 `autoScrolling` 해제, `FilesPanel.tsx` 비활성 탭 `Ctrl+S` 가로채기 차단, `app-store.ts` SSE 구독 전환 병합, `Composer.tsx` 대기열 변경 `sessionStore` 전달을 수정했다.
- **검증** Go `vet`·`race`·`lockcheck`·비-FTS5 테스트, 웹 ESLint(`--max-warnings 0`)·TypeScript·Vitest·Vite 빌드, `scripts/check-release-docs.py` 통과.
- **한계** 파싱·성능지표·검색 정확도(Phase 2), CPU 절약 모드 렌더링·번들 최적화(Phase 3), Go 백엔드·SQLite·Git 속도 최적화(Phase 4), 운영 스크립트·CI 안정화 및 `v0.10.5` 릴리스·전/후 실모델 비교(Phase 5)는 후속 Phase에서 이어간다.

### Phase 2 · 전 영역 정확도 정상화 (성능 지표·파싱·검색·Git·A2UI·스케줄)

- **성능 지표·실행 정확도(Go 66.7% → 100%)**: OpenCode V2 툴 파트 타임스탬프(`part.time.{created, ran, completed}`)를 `extractNativeToolMs`(`performance.go`)와 `conversationMessage`(`conversation_parts.go`)에 반영해 기존에 0ms로 기록되던 V2 툴 소요 시간과 `ModelMs`/`EstTokPerSec`를 정상화했다. 다단계 턴 2번째 스텝 이후 `StartedAt`이 1단계 `runStart`에 고정되던 문제, Pi/OMP SSE `timestamp` 키 누락, OMP/Pi 실패 툴 문자열 오류 누락(`stream_text.go`), Pi JSONL 끝단 부분 기록 내성(`pi_jsonl.go`)과 OMP ACP 툴명 정제(`provider_omp_acp.go`)를 함께 수정했다.
- **웹 파싱·분류·수식 정확도(38~70% → 100%)**: `tool-grouping.ts`에 `mcp__*__*`/점/접두사 네임스페이스 정규화와 Unified Diff Hunk 상태 기반 라인 집계(`----`·`+++count;`·CRLF·형제 폴더 접두사 충돌 방지)를 적용했다. `inline-ui.ts`의 CRLF 전면 실패·대소문자(`A2UI`/`Mermaid`)·공백·외부 코드블록 오탐·혼합 닫기를 해결하고, `a2ui-expr.ts`에 공백 없는 뺄셈(`$a-3`)·`===`/`!==`·`**`·`.5`/`1e3`·이스케이프·값 반환 `||`/`&&`·`hasOwnProperty` 프로토타입 차단·따옴표 인식 `{{...}}` 보간을 구현했다. `markdown.ts` 한글 볼드 플러그인의 중첩 인라인 코드(``**`state.go`**에서``)와 닫는 문장부호 확장, `extractFencedLangs` 틸드·들여쓰기 지원을 추가했다.
- **검색·Git·Scoped Surface·스케줄 정확도**: `search_fts.go`가 백필 시각 대신 메시지 생성 시각으로 `updated`를 저장해 최신순 역전을 해소하고, 다단어 한글 복합어/기호 서브스트링 매칭 및 `seen` 중복 보정·다단어 발췌 중심화를 적용했다. `workspace_git_ops.go` `gitCommitMessage`에서 `"MODIFIED"`가 `"D"` 포함으로 삭제 건수로 오집계되던 결함을 수정하고, `scoped_surface.go` `project` 스코프 중첩 블록 재귀 검사·`surfaceJSONDepth=16` 상향·`slider`/`required` 폼 검증·`server.mjs` 스코프 액션 정규화·`schedules.go` 절전 놓친 실행 판정 및 NTP 역행 가드를 반영했다.
- **검증** `TestPhase2AccuracyCorpusGo` 및 `accuracy-corpus.test.ts`를 포함한 Go `vet`·`race`·`lockcheck`·비-FTS5 테스트, 웹 ESLint(`--max-warnings 0`)·TypeScript·전체 Vitest·Vite 빌드, `scripts/check-release-docs.py` 통과.
- **한계** CPU 절약 모드 렌더링·번들 최적화는 Phase 3, Go SQLite/Git/SSE 처리 속도와 모듈화는 Phase 4, 운영 스크립트·CI 및 `v0.10.5` 릴리스·전/후 실모델 비교는 Phase 5에서 수행한다.

### Phase 3 · CPU 절약 모드 극대화 및 웹 렌더링·번들 최적화

- **CSS 스타일 재계산 역전 해소 (`theme.css`)**: `:root[data-motion="reduced"] *` 전체 선택자와 `box-shadow: none !important`를 정확한 클래스 선택자(`.transition*`, `.shadow*`, `.animate-*`, `.ez-tab-scroller`)로 대체해 CPU 절약 모드에서 스타일 재계산이 일반 모드보다 +30.4% 악화되던 역전 현상과 Tailwind v4 `ring-*` 포커스·선택 표시 손실을 해소했다. `.ez-living-dot`은 `::after` `transform/opacity` 컴포지터 애니메이션으로 전환해 기본 모드 시각 효과를 그대로 유지하면서 60Hz `box-shadow` 리페인트를 없앴고, `.ez-code-block`·`[data-rich-card]`·`[data-mermaid-diagram]`·`[data-transcript-row]`에 `contain: layout style`을 적용했다.
- **Mermaid·Markdown·A2UI·스트리밍·가상화 최적화**: `MermaidDiagram.tsx`에 `(theme, source)` 기반 LRU SVG 캐시(96개), 공유 테마 구독(`useUI`), 동적 임포트 실패 시 캐시 복구 및 `React.memo`를 적용했다. `markdown.ts`에 렌더링 HTML LRU 캐시(256개), Shiki 바이트 예산(2MB), `tsx` 통합 문법(TS/JS/JSX/TSX 중복 번들 ~520KB 제거), CPU 절약 모드 대형 코드블록 하이라이트 상한(`16KB`)과 `requestIdleCallback` 지연 적용을 추가했다. `inline-ui.ts` 비스트리밍 세그먼트 LRU 캐시(128개), `MessageTurn.tsx` 인라인 A2UI 포함 시 스트리밍 분할·엔트리 안정화·`LiveElapsedBadge` 1Hz 완화·첨부 이미지 지연 디코딩, `RichCard.tsx` `React.memo`, `ChatPane.tsx` 선택자 범위 축소·CPU 절약 모드 델타 병합 `50ms→130ms`·테일 `overscan 8→2`를 반영했다.
- **입력·터미널·구독·번들 최적화**: `ui-store.ts` 영속화 직전 얕은 비교로 키 입력마다 발생하던 `JSON.stringify`를 제거하고, `shared-state.ts` `rawBooks` 메모리 캐시와 `storage` 이벤트 무효화, `Composer.tsx` `rAF` 높이 조절, `TerminalPanel.tsx` `document.fonts` `loadingdone` JetBrains Mono 필터링(Pretendard 92개 서브셋 재측정 폭주 제거)·`rAF` 리사이즈·속성 diff·CPU 절약 모드 초기 `scrollback 5000→1500`, `AttentionCard.tsx` 인라인 세션 배지 분리, `ProjectBoundary.tsx` 닫힌 `ReferencePicker` 구독 제거, `UsageLoadPanel.tsx`/`ContextUsageSection.tsx`/`use-usage-data.ts` 비활성 탭 폴링 중단, `DiffReviewModal.tsx` 커밋 입력바 분리, `use-scroll-edges.ts` CPU 절약 모드 스크롤 리스너 생략을 적용했다. `vite.config.ts` 청크 분할 정리 및 비권장 `esbuild` 옵션 제거, JetBrains Mono `latin`/`latin-ext` 서브셋만 번들링해 JS 청크 수를 `325 → 84`(-74.2%), 전체 JS 크기를 `6,523KB → 5,945KB`(-578KB), WOFF2를 `97 → 94`개로 축소했다.
- **검증(GPU 비활성 4× CPU 스로틀)**
  - `plain-stream-2000t-desktop-4x`: CPU 절약 모드 `recalcStyleMsPerEvent 0.30ms`(일반 `5.98ms` 대비 -95.0%), `taskMsPerEvent 43.45ms`(일반 `79.43ms` 대비 -45.3%), `domNodes 583`(일반 `742` 대비 -21.4%), `droppedFramesOver33ms 0`, `longTasks 0`.
  - `scroll-remount-rich-desktop-4x`: CPU 절약 모드 `recalcStyleTotalMs 455ms(v0.10.4) → 262.2ms`(-42.4%, 일반 `260.5ms`와 동등), `scriptTotalMs 1,151ms → 723.3ms`(-37.2%, 일반 `743.0ms`보다 빠름).
  - `split-typing-under-stream-desktop-4x`: CPU 절약 모드 `typingP95Ms 83.0ms(v0.10.4) → 45.9ms`(-44.7%, 일반 `72.0ms` 대비 -36.3%), `droppedFramesOver33ms 39(일반) → 8`(-79.5%), `longTasks 4(일반) → 0`(-100%).
  - 데스크톱(`1440×900`)·모바일(`390×844`) 일반/CPU 절약 모드 격리 스크린샷 4종에서 가로 넘침 `0px` 및 Mermaid·A2UI·Shiki·도구 클러스터 정상 렌더링 확인. 웹 ESLint(`--max-warnings 0`)·TypeScript·Vitest(154개 파일)·`stream-render.pw.ts`·Vite 빌드·`scripts/check-release-docs.py` 통과.
- **한계** Go 백엔드 SQLite/Git/SSE 처리 속도와 모듈화는 Phase 4, 운영 스크립트·CI 안정화 및 `v0.10.5` 릴리스·실모델(`OpenCode` · `pics/PICS LLM`) 전/후 비교는 Phase 5에서 진행한다.

### Phase 4 · Go 백엔드·SQLite·Git·터미널 성능 및 락 경합 최적화

- **SQLite 가산적 인덱스 및 배치 쓰기 (`store_schema.go`, `testdata/store-schema.json`, `search_fts.go`, `push.go`, `usage_backfill.go`)**: `user_version=6`과 이전 릴리스(`v0.8.1`~`v0.9.1`) 롤백 호환성을 유지하면서 4개 가산적 인덱스(`idx_shared_values_revision`, `idx_shared_values_session`, `idx_session_messages_order`, `idx_push_sent_at`)를 추가해 `writeShared`의 `max(revision)` 풀스캔을 O(1) 인덱스 조회로 전환했다. `search_fts.go:writeMessages`에 `tx.Prepare` 사전 컴파일 스테이트먼트를 도입하고, `push.go`에 24시간 주기 `push_sent` 만료 정리, `usage_backfill.go` 유휴 시 `1s→5s` 지수 백오프를 적용했다.
- **락 경합·서브프로세스·시스템콜 절감 (`browser_sessions.go`, `workspace_git.go`, `workspace_git_diff.go`, `workspace_git_ops.go`, `workspace_files.go`, `workspace_watcher.go`, `terminal_registry.go`)**: `browserSessions.authorize`/`revoke`의 SQLite I/O를 `b.mu` 밖으로 분리하고 `revokeGen` 세대 카운터로 철회-캐시 경합을 차단했다. `gitWorkspace`에 요청 단위 `git config --show-scope` 및 `core.filemode` 캐싱과 `rev-parse --is-inside-work-tree --show-prefix` 병합을 도입하고(변경·서브모듈 명령은 매번 신선 계산 유지, `newGitCommand` 단일 감사 진입점 유지), `workspaceGitBranchCached` 중복 고루틴 방지(singleflight), `workspaceTreePage` 핀 고정 `fd` 직접 `unix.Fstatat`, `workspaceWatcher` Git Worktree `commondir` `refs/heads` 감시·타이머 포인터 신원 확인·삭제 디렉터리 감시 해제, `terminalReadChunk` `8 KiB → 64 KiB` 상향을 적용했다.
- **메모리 할당 절감 (`performance.go`, `pi_jsonl.go`)**: `performanceAggregate.addRow`를 스택 값 구조체(`stepTimingValue`) 기반으로 전환해 1만 턴 집계 시 힙 할당을 `40,026 → 26 allocs/op`(-99.94%)로 축소했다. `pi_jsonl.go:readJSONLFile`에 `summaryOnly` 경량 타입 디코더(`jsonlSummaryLine`)와 1줄 선읽기 스트리밍 파싱을 도입해 전체 파일 `[]string` 버퍼링을 제거했다.
- **검증** Go `vet`·`race`·`lockcheck`·비-FTS5·`TestGitIsStartedOnlyWhereItsProgramsAreTakenAway`·`TestANewStoreDeclaresTheRecordedSchema`·`TestAStoreOfAPreviousReleaseOpensWithoutLosses` 통과. 벤치마크 측정 결과 `BenchmarkCoreSharedWriteDraft1000Rows` `3.56ms → 0.068ms`(-98.1%, 52.4×), `BenchmarkCorePerformanceAggregate10k` `2.22ms / 40,026 allocs → 0.56ms / 26 allocs`(-74.8%, 할당 -99.94%), `BenchmarkCoreWorkspaceGitStatus` `12.68ms → 6.62ms`(-47.8%), `BenchmarkCoreFTSWrite500` `23.55ms / 24,065 allocs → 13.30ms / 10,067 allocs`(-43.5%, 할당 -58.2%).
- **한계** 운영 스크립트(`scripts/dev`, `scripts/release.py`)·CI 안정화, `v0.10.5` 버전 범프·릴리스 노트, 실모델(`OpenCode` · `pics/PICS LLM`) 전/후 비교 측정은 Phase 5에서 진행한다.

### Phase 5 · 운영 스크립트·CI 안정화, 실모델 전/후 비교 및 v0.10.5 릴리스 준비

- **운영 스크립트·CI 안정화 (`scripts/dev`, `scripts/release.py`, `scripts/weaver-check.py`, `scripts/check-release-docs.py`, `scripts/native-soak.py`, `.github/workflows/ci.yml`)**: `supervise` 라운드별 `os.waitpid(-1, WNOHANG)` 루프로 종료 자식 좀비(`<defunct>`) 누수를 제거하고 `identity`/`process_start`에서 `Z`/`X` 상태를 거부했다. `await_role`과 `observe_gateway`를 프록시 우회 루프백 `http.client.HTTPConnection`(keep-alive·단조 60초 데드라인)으로 교체하고, `recover_switch` 체크포인트 비교를 키별 검사로 완화했으며, `unit_text`의 `inputs["home"]` 검증, `weaver-check.py --help`, `check-release-docs.py` 4-백틱 펜스·`--root` 버전 해석, `native-soak.py` 동적 `Barrier`를 반영했다. CI 릴리스 업그레이드·롤백 검증에 게시된 `v0.10.3`과 `v0.10.4` 번들(SHA-256 고정)을 추가했다.
- **v0.10.5 버전 갱신 및 Weaver 검증**: `web/package.json`, `provider_omp_acp.go`, `surface_mcp_bridge.go`, `telemetry_weaver_test.go`, `telemetry/registry/{manifest,attributes}.yaml`, `README.md`, `release-notes/v0.10.5.md`를 `v0.10.5`로 갱신하고 `scripts/weaver-check.py`(21개 속성 100% 커버리지, 위반 0건)·`scripts/check-release-docs.py`·`ruff check .` 통과를 확인했다.
- **실모델 전/후 비교 검증 (`OpenCode 2.6.3` · `pics/PICS LLM`, 격리 인스턴스, GPU 비활성 4× CPU 스로틀, 6개 프롬프트)**:
  - **V2 툴 소요 시간 정확도(`partDurationMsReported`)**: `v0.10.4` `0ms`(8회 호출 전량 누락) → `v0.10.5` `171ms`(11회 호출 전량 보고), `persistedSurfaces=1`, `inlineA2UIErrors=0`.
  - **일반 모드 실세션 스크롤**: `scrollScriptMs` `897.9ms → 183.9ms`(-79.5%), `scrollRecalcStyleMs` `74.7ms → 53.5ms`(-28.4%), `scrollTaskMs` `1,418.7ms → 498.7ms`(-64.8%), `frameP95Ms` `50.0ms → 16.8ms`(-66.4%), `droppedOver33ms` `11 → 2`(-81.8%), `longTaskTotalMs` `204ms → 61ms`(-70.1%).
  - **CPU 절약 모드 실세션 스크롤**: `scrollScriptMs` `260.5ms → 134.0ms`(-48.6%), `scrollLayoutMs` `63.7ms → 32.3ms`(-49.3%), `scrollRecalcStyleMs` `103.1ms(+38.0% 역전) → 49.0ms`(-52.5%, 일반 모드 `53.5ms`보다 빠름), `scrollTaskMs` `739.3ms → 391.7ms`(-47.0%), `jsHeapMB` `22.15MB → 16.52MB`(-25.4%), `domNodes` `1,271 → 817`(-35.7%), `frameP95Ms` `33.3ms → 16.8ms`(-49.5%), `droppedOver33ms` `6 → 2`(-66.7%), `longTaskTotalMs` `219ms → 75ms`(-65.8%).
- **한계** 실모델 응답 시간(TTFT·토큰 생성) 자체는 외부 LLM 서버 부하에 따라 변동하므로 전/후 비교의 핵심 지표는 ez-code 내부 정확도(V2 툴 소요 시간, A2UI/Mermaid/Surface 렌더링)와 동일 실세션의 브라우저 CPU/렌더링·Go 백엔드 처리 성능으로 한정한다.
