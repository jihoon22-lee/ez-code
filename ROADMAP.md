# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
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

## v0.10.4 · 툴콜 그룹핑, A2UI 확장과 OTel Weaver

### Phase 1 · 툴콜 그룹핑과 타임라인 UX 개편

- 텍스트(Markdown) 사이에 연속으로 나오는 툴콜과 생각 과정을 스트리밍 중에도 구간별(`ToolClusterCard`)로 실시간 묶고, 그룹 헤더 → 개별 1줄 행 → 세부 인자·출력·Diff의 2단계 펼침 UX를 적용했다(`web/src/lib/tool-grouping.ts`, `web/src/components/MessageTurn.tsx`).
- OpenCode·Pi·OMP 및 네임스페이스 MCP 툴명(`read_file`, `grep_search`, `apply_patch`, `exec_command`, `web_search`, `browser_*`, `invoke_subagent` 등)을 카테고리별로 정규화해 그룹 요약(`생각`, `읽기`, `수정`, `명령`, `웹`, `하위 작업`, `도구`), 누적 Diff(`+A/-D`), 총 소요 시간과 실행 중 미리보기를 표시한다.
- 생각 과정과 수정(Diff)·완료 툴은 그룹 안에 수납하고, 실행 중인 셸(라이브 출력·백그라운드 이동 버튼), 오류 툴, 중단/미완료 단계와 `AttentionCard`·A2UI `RichCard`·`SurfaceChip`은 항상 그룹 밖에 노출한다. 단독 1건 단계는 불필요한 외곽 그룹 없이 단일 카드로 유지한다.
- 웹 ESLint(`--max-warnings 0`), TypeScript, Vite 빌드, 단위 테스트 149개 파일 1,563건(Istanbul 실행문 64.72%, 분기 57.77%), `stream-render.pw.ts`(2,000턴 이벤트당 1턴 렌더, 2.73ms), `mobile-a11y.pw.ts`(7/7)와 Chromium 1440×900·390×844 격리 렌더링에서 2단계 펼침과 가로 넘침 0px를 확인했다.
- **한계** 이번 Phase는 프런트엔드 타임라인 표시 개편에 한정하며, 실제 유료 모델이나 운영 인스턴스를 변경하지 않았다.

### Phase 2 · A2UI 20종 블록 완성 및 인라인 `a2ui`·`mermaid` 렌더링

- 백엔드 A2UI 스키마(`internal/ade/surface_blocks.go`, `internal/ade/generated_surface_document.go`)에 `tone`, `severity`, `line`, `fix`, 인라인 `code`/`language`, 구조화 `workflow.steps`, `mermaid`, 중첩 깊이 2 제한의 `tabs`·`details`·`grid` 블록과 `panel.layout: "grid"`를 하위 호환 방식으로 확장했다.
- `web/src/components/RichCard.tsx`와 `web/src/components/A2UICharts.tsx`에서 기존 미구현 블록(`markdown`, `card`, `finding`, `workflow`, `tool`, 인라인 `code`/`diff` 미리보기, 로컬 SVG `bar`/`line`/`pie`/`series`/`comparison` 차트)과 정렬·필터 가능 테이블, `tabs`·`details`·`grid` 레이아웃을 모두 구현해 세션 카드와 `SurfacesPanel`에 공용 적용했다.
- `web/src/lib/inline-ui.ts`와 지연 로딩 `web/src/components/MermaidDiagram.tsx`를 `MessageTurn.tsx`에 연결해 일반 채팅 응답의 ```` ```a2ui ````·```` ```mermaid ```` 펜스를 안전하게 인라인 렌더링하고, 스트리밍 중 미완성 블록은 스켈레톤, 구문 오류는 원본 보기 폴백으로 처리한다. 일반 텍스트에는 빠른 경로를 유지해 초기 번들·스크립트 비용을 늘리지 않는다.
- Go `surface_blocks_test.go` 포함 race·lockcheck 검사, 웹 ESLint(`--max-warnings 0`)·TypeScript·Vite 빌드, 단위 테스트 151개 파일 1,569건(Istanbul 실행문 64.27%, 분기 57.16%), `pnpm -C web audit --prod --audit-level high`(취약점 0건), `stream-render.pw.ts`(2.28ms/event), Chromium 1440×900·390×844 시각 검증(Mermaid·Finding·SVG 차트·Tabs·가로 넘침 0px)을 통과했다.
- **한계** 인라인 카드의 클라이언트 리액티브 상태(`$state`)와 액션 버튼 전송, 3개 Provider 스키마·리치 UI 가이드 토글은 Phase 3에서 추가한다.

### Phase 3 · A2UI 리액티브 상태(`$state`), 인터랙션과 3개 Provider 가이드

- CSP(`script-src 'self'`)를 준수하는 무-`eval` 재귀 하강 수식 평가기(`web/src/lib/a2ui-expr.ts`)를 구현해 카드 로컬 `$state`(`@path`) 바인딩과 `round`/`fmt`/`sum`/`count`/`clamp`·삼항·비교·템플릿(`{{...}}`) 실시간 계산을 지원한다.
- 백엔드(`internal/ade/surface_blocks.go`, `internal/ade/generated_surface_document.go`)와 프런트엔드(`web/src/components/A2UIInteractiveBlocks.tsx`, `web/src/components/RichCard.tsx`, `web/src/lib/inline-ui.ts`)에 티어 B 컴포넌트(`slider`, `choice`, `toggle`, `editable_table`, `plan` 단계별 코멘트·승인, `decision` 가중치 슬라이더·순위 계산, `actions`, 확장 폼 `textarea`/`multiselect`/`slider`/선택 필드)와 액션 분기(`send` 즉시 전송·실행 중 대기열 정책 준수, `queue` 카드 내 누적 일괄 전송, `prefill` 입력창 채우기)를 구현했다.
- IPC 기능 토큰 `a2ui-rich-v2`(`internal/ade/gateway.go`)와 Daemon 런타임 토글 API(`GET`/`PUT /api/ui-guide`, `internal/ade/surface_guide.go`)를 추가하고, OpenCode V2(`internal/ade/native_surface/server.mjs`), OMP ACP(`surface_mcp_bridge.go` MCP `initialize.instructions`·완전 스키마), Pi RPC(`ez-code-surface-ext.mjs` `before_agent_start`·완전 스키마)에 통합 A2UI 스키마·가이드를 제공했다. 사용자 전역 프로필 파일은 수정하지 않는다.
- 전역 설정 기본값(ON, `SettingsModal.tsx`·탭 간 공유)과 세션별 입력창 툴바 `A2UI` 빠른 토글(`Composer.tsx`)을 추가하고 UI 스토어 심 테스트(`web/src/store/ui/seams.test.ts`)에 반영했다.
- Go `surface_guide_test.go`·`config_trust_routes_test.go` 포함 race·lockcheck 검사, 웹 ESLint(`--max-warnings 0`)·TypeScript·Vite 빌드, 단위 테스트 153개 파일 1,577건(Istanbul 실행문 63.73%, 분기 56.47%), `mobile-a11y.pw.ts`(7/7), Chromium 1440×900·390×844 시각 검증(실시간 계산기·가중치 결정 매트릭스·선택 누적·`A2UI` 토글·가로 넘침 0px)을 통과했다.
- **한계** 실제 유료 모델의 인라인 UI 출력 빈도와 품질은 모델별 차이를 따르며, OpenTelemetry Weaver 스키마·코드젠·CI 검증은 Phase 4에서 추가한다.

### Phase 4 · OpenTelemetry Weaver 레지스트리·코드젠·CI 검증 및 v0.10.4 릴리스 준비

- Daemon이 OTLP/HTTP JSON으로 내보내는 3종 Span(`invoke_agent`, `chat`, `execute_tool`)과 21개 속성(`service.*`, `error.type`, `gen_ai.*`, `ez_code.performance.*`)을 `telemetry/registry/`(`manifest.yaml`, `attributes.yaml`, `spans.yaml`, `definition_manifest/2.0`)로 단일화했다.
- `telemetry/templates/registry/`(Go·Markdown 템플릿)와 SHA-256 고정 `weaver v0.30.0`(`scripts/weaver-check.py`, 런타임 미포함)으로 `internal/ade/telemetry_semconv_gen.go`와 `docs/telemetry-schema.md`를 생성하고, `internal/ade/telemetry.go`·`otlp.go`·`performance.go`의 문자열 키를 생성 상수로 치환했다.
- `internal/ade/telemetry_weaver_test.go`(`TestTelemetryWeaverLiveCheckSamples`)가 실제 `turnSpan`·`usageSpan`·`toolSpan`·`encodeTraces` 출력을 Weaver `live-check` JSON으로 내보내고, `scripts/weaver-check.py`가 `registry check --future`, Go·Markdown 코드젠 일치, `live-check`(21개 속성 100% 커버리지, 미선언 속성 0건, 위반 0건)를 `.github/workflows/ci.yml`의 `go` 잡에서 검증한다.
- 웹 버전(`web/package.json`), OMP ACP 클라이언트 버전(`internal/ade/provider_omp_acp.go`), `README.md` 설치·업데이트 안내, `release-notes/v0.10.4.md`를 v0.10.4로 맞췄다.
- **한계** `weaver` 바이너리는 개발·CI 전용 도구로 릴리스 배포 번들에 포함하지 않으며, 런타임 OTLP 내보내기 동작은 기존 `usage-collector-test.py`(공식 Collector) 검증 경로를 그대로 유지한다.
