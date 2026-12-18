# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
| v0.10.0 | [docs/roadmap/v0.10.0.md](docs/roadmap/v0.10.0.md) | 4 |
| v0.9.1 | [docs/roadmap/v0.9.1.md](docs/roadmap/v0.9.1.md) | 10 |
| v0.9.0 | [docs/roadmap/v0.9.0.md](docs/roadmap/v0.9.0.md) | 8 |
| v0.8.1 | [docs/roadmap/v0.8.1.md](docs/roadmap/v0.8.1.md) | 5 |
| v0.8.0 | [docs/roadmap/v0.8.0.md](docs/roadmap/v0.8.0.md) | 14 |
| v0.7.1 | [docs/roadmap/v0.7.1.md](docs/roadmap/v0.7.1.md) | 6 |
| v0.7.0 | [docs/roadmap/v0.7.0.md](docs/roadmap/v0.7.0.md) | 10 |
| v0.6.0 ~ v0.6.2 | [docs/roadmap/v0.6.md](docs/roadmap/v0.6.md) | 4 |
| v0.1.0 ~ v0.5.0 | [docs/roadmap/v0.1.0-v0.5.0.md](docs/roadmap/v0.1.0-v0.5.0.md) | 25 |

## v0.10.1 · 최신 프로바이더 지원(OpenCode 2.6.3 · Pi 1.10.0 · OMP 19.8.0) 및 확장 기능

v0.10.0을 게시한 뒤 3개 기능 Phase PR과 릴리스 PR로 구현·검증해 `v0.10.1`로 릴리스하는 항목이다.

### Phase 1 · 최신 3종 프로바이더 완전 호환 및 OpenCode 2.6.3 공식 핀 등록

#### 변경

- **OpenCode `2.6.3` 공식 핀 및 4종 전체 CI 매트릭스 (`native_releases.json`, `native_versions.go`, `native_contract.json`, `testdata/*-v2.6.3.json`, `testdata/native-env.json`, `scripts/*`, `.github/workflows/ci.yml`).**
  - 공식 `v2.6.3` 리눅스 x64 아카이브·바이너리 SHA-256과 `/openapi.json` 스키마 요약(217개 연산, 105개 구독 이벤트), `OPENCODE_` 환경변수 62종을 고정 등록해 `readOnlyReview`를 포함한 전체 네이티브 기능을 활성화했다.
  - `quad-v2`(`2.2.5 / 2.4.3 / 2.5.1 / 2.6.3`)와 `v2-263` 프리셋을 추가하고 CI `Native providers` 샤드를 5개로 재분배해 4개 고정 버전을 모두 검증한다.
- **OMP `19.8.0` ACP 핵심 호환 (`internal/ade/provider_omp_acp.go`).**
  - `initialize`에 `clientCapabilities: { elicitation: { form: {} } }`를 선언하고 `elicitation/create` 서버 요청을 ez-code V2 `form` 어텐션(`form.created`/`form.replied`/`form.cancelled`)으로 브리지해 OMP 19.4+의 Plan Mode 승인·Ask 질문 카드·`searchSelect`를 정상 지원한다.
  - `_omp/retry/{start,end}` 및 `_omp/compaction/{start,end}` 알림을 V2 `session.retry.scheduled`·`session.compaction.*` 이벤트로 중계한다.
  - ACP 권한 요청 SSE 이벤트를 표준 `permission.asked`로 통일해 Daemon 즉시 갱신이 동작하게 했다.
- **Pi `1.10.0` RPC · JSONL 호환 (`internal/ade/provider_pi_rpc.go`, `pi_jsonl.go`, `usage_ledger.go`).**
  - `extension_ui_request`의 `blockedKind == "permission"`(v1.6.1+) 요청을 일반 폼 대신 승인 카드(`permission.asked`)로 라우팅하고 `select` 옵션 허용/거부 매핑을 추가했다.
  - `tool_execution_end` 및 JSONL `toolResult`의 `details.fullOutputError`를 도구 출력에 보존했다.
  - JSONL `type: "usage"`(`pi.appendUsage()`, v1.8.0+)와 `compaction`/`branch_summary`의 선택적 `usage`를 `nativeUsageRecords`에서 합산하되, `type: "usage"`는 대화 타임라인에서 숨긴다.

#### 검증

- **Go.** `gofmt -l .` 출력 없음, `go vet -tags sqlite_fts5 ./...` 통과.
- **단위·레이스·실바이너리 시험 (`internal/ade/provider_pi_omp_test.go`, `native_*_test.go`).**
  - `TestContractHoldsOnEveryPinnedSchema`, `TestContractRestrictionsMatchTheSchemas`, `TestProviderEnvironmentNamesArePinned`, `TestV2UnknownEventDoesNotInterruptOutput`(2.2.5/2.4.3/2.5.1/2.6.3), `TestEveryRouteReachesNativeOnlyThroughTheGate` 통과.
  - `TestOMPACPElicitationAndLifecycleNotifications`(ACP `elicitation.form`, `elicitation/create` 타입 변환·응답, `_omp/retry/*`, `_omp/compaction/*`) 통과.
  - `TestPiBlockedKindPermissionAndUsageEntryJSONL`(`UsageEntry` + `compaction.usage` 합산, 타임라인 숨김, `fullOutputError`, `blockedKind` 권한 분기) 통과.
  - `TestRealOMPACPAndPiRPCWithLocalMockLLM`: 실제 설치된 **`omp/19.8.0`** 과 **`pi 1.10.0`** 바이너리 + 격리 프로필로 초기화·카탈로그·세션 생성·스트리밍 완료까지 race 검출기 통과.
- **스크립트·CI 샤드 검사.** `24 suites in 5 shards`, `quad-v2` 4종 일치, Python `py_compile` 통과.

#### 결정과 한계

- **결정: `triple-v2` 프리셋은 하위 호환을 위해 보존하고 4종 전체를 `quad-v2`로 추가했다.** 기존 릴리스 스크립트나 외부 호출이 `triple-v2`를 지정해도 깨지지 않는다.
- **한계:** OpenCode 2.6.3의 신규 미디어 에셋 패널, 음성 STT/TTS, 자동화 인라인 편집과 OMP `_omp/extensions`·`_omp/usage`·`_meta.intent`·오디오 첨부는 Phase 2·3에서 구현한다.

### Phase 2 · 고효용 UX 확장 (`provider-ux-v101`)

#### 변경

- **OMP 확장·쿼터·도구 의도 및 편집 줄 점프 (`provider_omp_acp.go`, `provider_ux.go`, `conversation_parts.go`, `pi_jsonl.go`, `MessageTurn.tsx`, `ExtensionsPanel.tsx`, `UsageView.tsx`).**
  - OMP ACP `tool_call`/`tool_call_update`의 `_meta.intent`와 `locations[].line`(및 JSONL `details.firstChangedLine`)을 `conversationPart.intent`·`locations`로 보존해, 타임라인 도구 카드에서 실행 의도와 클릭 가능한 `파일:줄` 점프 칩(`jumpToFile(..., { line })`)을 제공한다.
  - ACP `_omp/extensions`·`_omp/extensions/toggle`·`_omp/usage`를 에이전트 전용 어댑터 헬퍼(`requestAgentAdapter`)와 Daemon 라우트(`GET/PATCH /api/providers/{id}/agent-extensions`, `GET /api/providers/{id}/quota`)로 연결해 `ExtensionsPanel`의 실시간 토글 스위치와 `UsageView`의 프로바이더 쿼터 카드를 추가했다.
- **Pi `mcp.json` 편집기 및 모델별 추론 강도 연동 (`provider_config.go`, `provider_pi_rpc.go`, `ProviderManagerView.tsx`).**
  - `resolveAgentEditableConfig`에 Pi `mcp.json`(공식 `$schema: https://pi.dev/schemas/mcp.schema.json` 기본 템플릿)을 추가하고 Provider 관리 화면에 `mcp.json` 편집 버튼을 연결했다.
  - `provider_pi_rpc.go`의 `discoverCatalog`가 모델별 `thinkingLevels`(llama.cpp 채팅 템플릿 추론 강도 등) 및 `reasoning` 여부를 반영해 서버에서 확인된 모델별 추론 레벨만 노출하도록 개선했다.
- **OpenCode `2.6.3` 세션 미디어/에셋 패널 (`provider_ux.go`, `session_management.go`, `state.go`, `native_contract.json`, `gateway.go`, `MediaAssetsPanel.tsx`, `RightSidebar.tsx`).**
  - `GET /api/sessions/{key}/assets`와 안전한 MIME 허용 목록(`image/*`, `video/mp4`, `video/webm`, `audio/*`, `application/pdf`, `X-Content-Type-Options: nosniff`) 기반 `GET /api/sessions/{key}/assets/{hash}/content`를 추가하고, `session.asset.{added,updated,removed}` SSE를 `session-asset` 이벤트로 중계한다.
  - IPC 계약에 `provider-ux-v101`을 선언하고 OpenCode `2.6.3+` 세션의 우측 도구 패널에 **미디어** 탭(카테고리 필터·렌더 진행률·라이트박스 미리보기·다운로드)을 제공한다.

#### 검증

- **Go.** `gofmt -l .` 출력 없음, `go vet -tags sqlite_fts5 ./...` 통과.
- **단위·레이스·라우트 게이트 시험 (`internal/ade/provider_ux_test.go`, `config_trust_routes_test.go`, `native_contract_test.go`).**
  - `TestProviderUXOMPExtensionsQuotaAndToolLocations`: OMP `_omp/extensions` 조회·토글, `_omp/usage` 쿼터, `_meta.intent`·`locations[].line` SSE 및 `conversationMessage` 추출 통과.
  - `TestProviderUXPiMCPConfigAndSessionAssets`: Pi `mcp.json` 기본 템플릿·저장, OpenCode 2.6.3 미디어 에셋 목록·PNG 스트리밍·잘못된 해시 400 차단, 2.5.1 `supported: false` 폴백, `session.asset.added` SSE 중계 통과.
  - `TestEveryRouteReachesNativeOnlyThroughTheGate`: 신규 5개 라우트 포함 110개 Daemon 라우트 전수 검사 통과, 미계약 OpenCode 요청 0건.
- **웹.** `pnpm -C web lint`(경고 0), `pnpm -C web build`, Vitest 133개 파일 1,451개 테스트(`MediaAssetsPanel.test.tsx`, `text-size.test.ts` 포함) 전부 통과.

#### 결정과 한계

- **결정: 미디어 탭은 OpenCode `2.6.3+` 세션에서만 표시한다.** 이전 버전(2.2.5/2.4.3/2.5.1) 및 Pi/OMP에서는 서버가 지원하지 않는 탭을 숨겨 화면 일관성과 기존 레이아웃 계약을 지킨다.
- **한계:** OpenCode 네이티브 STT/TTS, 자동화 인라인 편집, OMP WAV/MP3 오디오 첨부 및 `/fast`·`/ultrafast` 속도 티어는 Phase 3에서 구현한다.
