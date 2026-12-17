# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
| v0.9.1 | [docs/roadmap/v0.9.1.md](docs/roadmap/v0.9.1.md) | 10 |
| v0.9.0 | [docs/roadmap/v0.9.0.md](docs/roadmap/v0.9.0.md) | 8 |
| v0.8.1 | [docs/roadmap/v0.8.1.md](docs/roadmap/v0.8.1.md) | 5 |
| v0.8.0 | [docs/roadmap/v0.8.0.md](docs/roadmap/v0.8.0.md) | 14 |
| v0.7.1 | [docs/roadmap/v0.7.1.md](docs/roadmap/v0.7.1.md) | 6 |
| v0.7.0 | [docs/roadmap/v0.7.0.md](docs/roadmap/v0.7.0.md) | 10 |
| v0.6.0 ~ v0.6.2 | [docs/roadmap/v0.6.md](docs/roadmap/v0.6.md) | 4 |
| v0.1.0 ~ v0.5.0 | [docs/roadmap/v0.1.0-v0.5.0.md](docs/roadmap/v0.1.0-v0.5.0.md) | 25 |

## v0.10.0 · 성능 지표 · 서명 쿠키/사내 HTTPS · OMP 19.1.1 & Pi 1.6.0

v0.9.1을 게시한 뒤 4개 Phase PR(#126~#129)로 구현·검증해 `v0.10.0`으로 릴리스하는 항목이다.

- **의존성(Dependabot #123, #124).** Go 모듈은 go-sqlite3 1.14.55와 tailscale 1.106.5, 웹은 lucide-react 1.91.0과 react-resizable-panels 4.27.3이다. 두 PR이 v0.9.1을 게시한 직후에 열려, 한 브랜치에 모아 CI를 한 번 돌리고 병합했다.

### Phase 1 · 성능(속도) 지표 (`usage-performance-v1`)

#### 변경

- **실시간 타이밍 수집과 원장 확장 (`internal/ade/performance.go`, `store_schema.go`, `state.go`, `stream_text.go`, `usage_ledger.go`, `usage_backfill.go`).**
  - Daemon이 실시간 스트림(`session.execution.started`, `session.step.started`, `session.reasoning.delta`, `session.text.delta`, `session.tool.input.started`, `session.tool.called`, `session.tool.success`/`failed`)에서 스텝별 첫 토큰 도착(`first_token_at`), 첫 본문 도착(`first_text_at`), 도구 실행 구간 합집합(`tool_ms`)을 추적한다. 스트림 단절(`liveGap`) 중 시작된 응답은 실측으로 표시하지 않는다.
  - `usage_ledger`에 Additive 컬럼 4개(`first_token_at`, `first_text_at`, `tool_ms`, `timing_source`)를 추가하고 `user_version=6`을 유지해 v0.8.1·v0.9.0·v0.9.1 롤백 호환을 지킨다. 재조회·재시작 시 이미 기록된 `live` 실측 시각은 덮어쓰지 않는다.
  - `text-delta`·`reasoning-delta` SSE 프레임에 선택적 `startedAt`·`firstTokenAt`·`firstTextAt`를 싣고, Daemon IPC 기능에 `usage-performance-v1`을 알린다(Gateway는 요구하지 않는다).
- **대화·사용량 API 및 OTLP 내보내기 (`conversation_parts.go`, `history.go`, `usage_query.go`, `otlp.go`, `telemetry.go`).**
  - `GET /api/sessions/{key}/messages?timeline=1`은 어시스턴트 메시지에 `completed`와 `timing`(TTFT, TTFA, 순수 생성 `tok/s`, 모델/도구 소요시간, `live`/`estimated` 출처)을 함께 내려준다.
  - `GET /api/usage/summary`와 `GET /api/usage/sessions`는 `totals`·`previous`·`buckets`·`breakdowns`(모델·Provider·프로젝트·워크스페이스)·세션별(서브에이전트 합산 포함) `performance`(중앙값·평균 TTFT, 평균 TTFA, 토큰 가중 순수 생성 `tok/s`, 전체 추정 `tok/s`, 모델/도구 시간)를 집계하고 `ttft`·`tokPerSec` 정렬을 지원한다.
  - OTLP `chat {model}` span에 `gen_ai.server.time_to_first_token`(초), `ez_code.performance.ttfa_seconds`, `ez_code.performance.tokens_per_second`, `ez_code.performance.timing_source`, `ez_code.performance.tool_duration_ms` 속성을 내보낸다.
- **웹 UI (`web/src/lib/performance.ts`, `MessageTurn.tsx`, `UsageView.tsx`, `PerformanceSection.tsx`, `UsageSessionTable.tsx`).**
  - 대화창은 스트리밍 중 실시간 TTFT·추정 속도(`~tok/s`)·경과 시간을 표시하고, 완료된 턴 헤더에 클릭 가능한 인라인 성능 요약과 대기(TTFT)/모델 생성/도구 실행 분해 상세 카드를 제공한다.
  - 사용량 화면은 성능 지표 KPI 4타일, 모델/Provider별 속도 비교, 기간별 `tok/s`·`TTFT` 추이, 세션 테이블의 속도 열과 CSV 성능 열을 추가했다.

#### 검증

- **Go.** `gofmt -l internal cmd` 출력 없음. `go vet`(`sqlite_fts5`, 태그 없음, `sqlite_fts5 lockcheck`) 통과. `go test -race -tags sqlite_fts5 ./...`(`cmd/ez-code` 9.4초, `internal/ade` 278.2초), `lockcheck` 및 비-FTS5 스키마 테스트(v0.8.1·v0.9.0·v0.9.1 롤백 스키마 무손실 포함) 통과.
- **웹.** `pnpm lint`(경고 0), Vitest 130개 파일 1,447개 테스트(`performance.test.ts`, `text-size.test.ts`, `usage-model.test.ts` 포함), `pnpm build` 통과.
- **실바이너리·OTel Collector·브라우저.** `ruff check scripts` 통과. `EZ_SKIP_WEBKIT=1 ./scripts/test-stack usage`가 고정 OpenCode 2.2.5·2.4.3·2.5.1, `usage-test.py`, 공식 `otelcol 0.167.0` (`usage-collector-test.py`, 거부 span 0), Playwright 데스크톱(1440×900)·모바일(390×844) `usage-live.pw.ts`에서 모두 통과했다.

#### 결정과 한계

- **결정: 50ms 미만 생성 구간은 `tok/s`를 계산하지 않는다.** 밀리초 반올림으로 비현실적인 속도 스파이크가 나오는 것을 막는다.
- **결정: 병렬 도구 실행 시간은 구간 합집합으로 계산한다.** 같은 스텝 안에서 동시에 실행된 도구 시간을 중복 차감하지 않는다.
- **한계:** 과거·CLI 실행·`liveGap` 중 시작된 응답은 첫 토큰 도착 시각이 없으므로 TTFT/TTFA를 `N/A`로 두고 모델 시간 기준 추정 `tok/s`만 표시한다. 스트리밍 중 표시되는 `~tok/s`는 문자 수 기반 근사치이며 응답 완료 시 Native가 보고한 실제 토큰 수로 교체된다.
- **한계:** 로컬 `test-stack usage`는 `EZ_SKIP_WEBKIT=1`로 실행했으며 WebKit 및 전체 릴리스 왕복 검사는 PR CI에서 확인한다.

### Phase 2 · HMAC-SHA256 서명 쿠키와 사내 HTTPS·리버스 프록시 접속

#### 변경

- **HMAC-SHA256 서명 쿠키와 키 회전 (`internal/ade/signed_cookie.go`, `browser_sessions.go`).**
  - 외부 의존성 없이 Go 표준 라이브러리만으로 Gateway 세션 쿠키(`ez_session`)를 `v1.<base64url-payload>.<hmac-sha256>` 형식으로 서명한다. 서명 키는 `Root()/gateway-signing-keys.json`(권한 `0600`)에 저장하고 회전 시 이전 키 최대 4개를 유지한다.
  - 변조되거나 만료된 `v1.` 쿠키는 SQLite 조회 전에 즉시 401로 차단하고, 유효한 서명 쿠키는 기존 `browser_sessions` 테이블과 대조해 브라우저별 원격 해제·즉시 SSE/WS 차단 기능을 유지한다.
  - 서명 쿠키 길이를 256바이트 미만(약 150바이트)으로 유지하고 `browser_sessions` 스키마를 바꾸지 않아 v0.9.1 불투명 쿠키와의 하위 호환 및 롤백 호환을 모두 지킨다.
- **사내 리버스 프록시·직접 TLS 접속 (`internal/ade/gateway.go`).**
  - `access.json`에 선택 설정 `externalURL`·`trustProxy`·`listen`·`tlsCertFile`·`tlsKeyFile`·`cookieSameSite`를 추가했다.
  - Tailscale 없이 사내 HTTPS 리버스 프록시(사내 SSO 게이트웨이/Nginx/Caddy)나 직접 TLS 리스너로 접속할 때 `Host`·`Origin` 검증과 `X-Forwarded-Proto: https` 기반 쿠키 `Secure` 플래그를 자동 적용하고, 기존 일회용 페어링 흐름을 그대로 사용한다.

#### 검증

- **Go.** `gofmt -l internal cmd`, `staticcheck -tags sqlite_fts5 ./...`, `go vet`(`sqlite_fts5`, 태그 없음, `sqlite_fts5 lockcheck`), `go test -race -tags sqlite_fts5 ./internal/ade -run "TestCookieSigner|TestParseExternalURL|TestGatewaySignedCookie|TestBrowser|TestStore|TestANew|TestOnlyTheStore"` 통과.
- **서명 쿠키·리버스 프록시 시험 (`internal/ade/signed_cookie_test.go`).** `0600` 키 파일 권한, 서명·검증·변조·만료·키 회전(최대 4개 유지 후 퇴출)·256바이트 미만 롤백 호환, `externalURL` 검증, 사내 리버스 프록시 경유 페어링 시 `v1.` 서명 쿠키 및 `Secure`/`SameSite` 발급, 원격 해제 시 활성 스트림 즉시 종료, v0.9.1 불투명 쿠키 하위 호환을 검증했다.

#### 결정과 한계

- **결정: LDAP Bind는 ez-code에 포함하지 않는다.** ez-code Daemon은 OS 사용자 1명 권한으로 실행되는 개인 인스턴스이므로 다중 사용자 권한 관리용 LDAP은 아키텍처와 맞지 않는다. 사내 SSO가 필요한 경우 앞단 리버스 프록시(`externalURL` + `trustProxy`)에서 사내 인증을 처리하고 ez-code는 `127.0.0.1`에서 서명 쿠키와 페어링만 담당하는 편이 더 안전하고 단순하다.
- **결정: 서명 쿠키와 SQLite 세션을 함께 쓰는 하이브리드 검증을 채택했다.** 순수 무상태 쿠키는 분실 브라우저 즉시 차단과 SSE 스트림 종료가 불가능하므로, HMAC 서명으로 DB 조회 전 1차 무결성 검증을 하고 SQLite로 원격 해제를 유지한다.
- **한계:** 사내 리버스 프록시·TLS 리스너의 실제 사내망 연동은 운영 환경 설정에 따라 별도 확인이 필요하며, 자동화 검증은 단위·핸들러 시험과 CI 전체 릴리스 왕복 검사로 수행한다.

### Phase 3 · OMP 19.1.1(ACP) · Pi 1.6.0(RPC) 핵심 어댑터와 다중 Provider 지원 (`multi-provider-v1`)

#### 변경

- **프로세스 내부 V2 호환 어댑터 기반 (`internal/ade/provider_adapter.go`, `pi_jsonl.go`).**
  - 추가 TCP 포트 없이 `inProcessTransport`와 `providerSSEHub`, `pendingAttentionStore`, `startGatedSubprocess`(`native-gate` + `native-processes.json` PID 그룹 추적)를 공유해 OpenCode V2 경로를 건드리지 않고 새 에이전트 프로토콜(`omp-acp`, `pi-rpc`)을 붙였다.
  - `pi_jsonl.go`가 Pi v3·OMP v3 JSONL 세션 파일(`title`, `session`, `model_change`, `thinking_level_change`, `message`, `toolResult`, `compaction`, `id`/`parentId` 트리 활성 분기)과 `models.json`·`models.yml`(`pics/PICS LLM` 등 로컬 서빙 모델 메타데이터)을 읽어 OpenCode V2 메시지·사용량 형식으로 변환한다.
- **OMP 19.1.1 ACP 어댑터 (`internal/ade/provider_omp_acp.go`).**
  - 단일 상주 `omp acp` 자식 프로세스와 JSON-RPC 2.0으로 통신하며 `initialize`, `session/new`, `session/load`, `session/set_config_option`(`model`/`mode`/`thinking`), `session/prompt`, `session/cancel`, `session/fork`, `session/close`를 지원한다.
  - `session/update`(`agent_thought_chunk`, `agent_message_chunk`, `tool_call`, `tool_call_update`, `usage_update`, `session_info_update`)를 ez-code 실시간 SSE와 성능 지표(TTFT·TTFA·`tok/s`)로 중계하고, `session/request_permission`을 Attention 승인함으로 연결한다.
- **Pi 1.6.0 RPC 어댑터 (`internal/ade/provider_pi_rpc.go`).**
  - 세션별 `pi --mode rpc` 워커 풀(15분 유휴 자동 정리, stdin EOF + SIGTERM 종료, 비신뢰 프로젝트 `--no-approve`, 리뷰 모드 `--tools read,grep,find,ls`)을 관리한다.
  - `get_state`, `get_available_models`, `get_available_thinking_levels`, `get_commands`, `prompt`(이미지 첨부·실행 중 `steer`), `set_model`, `set_thinking_level`, `abort`, `compact`, `clone`, `set_session_name`을 구현하고, `extension_ui_request`(`confirm`·`select`·`input`·`editor`)를 ez-code Attention 승인·폼으로 중계한다.
- **Daemon·웹 통합 (`native.go`, `provider_crud.go`, `provider_control.go`, `native_features.go`, `prompt_receipts.go`, `gateway.go`, `ProviderManagerView.tsx`, `SettingsModal.tsx`).**
  - `POST /api/providers`가 `protocol`(`v2`/`omp-acp`/`pi-rpc`)과 `management`(`external` 기존 `~/.omp/agent`·`~/.pi/agent` 프로필 공유 / `managed` 격리 프로필)을 지원하고 `multi-provider-v1` IPC 기능을 선언한다.
  - Provider 관리 화면에서 프로토콜 배지와 등록 폼(프로토콜·프로필 방식 선택)을 제공한다.

#### 검증

- **Go.** `gofmt -l internal cmd`, `staticcheck -tags sqlite_fts5 ./...`, `go vet`(`sqlite_fts5`, 태그 없음, `sqlite_fts5 lockcheck`) 통과.
- **OMP ACP · Pi RPC 단위 및 실바이너리 시험 (`internal/ade/provider_pi_omp_test.go`).**
  - `TestPiJSONLParsingAndV2MessageConversion`: OMP/Pi v3 JSONL 트리 분기, `toolCall`+`toolResult` 병합, 토큰/비용 변환, `models.yml`(`pics/PICS LLM`) 파싱 통과.
  - `TestOMPACPAdapterMockEndToEnd` · `TestPiRPCAdapterMockEndToEnd`: 모의 ACP/RPC 바이너리로 스트리밍 델타, ACP `session/request_permission` 승인, Pi `extension_ui_request` 폼 응답, 이력 재조회까지 race 검출기 통과.
  - `TestRealOMPACPAndPiRPCWithLocalMockLLM`: 로컬 인프로세스 모의 OpenAI SSE 서버와 격리 프로필(`managed`)을 사용해 **실제 설치된 `omp 19.1.1` 및 `pi 1.6.0` 바이너리**의 초기화, 모델 카탈로그, 세션 생성, 프롬프트 스트리밍 완료까지 race 검출기 통과(외부 유료 호출 없음, 사용자 프로필 무변경).
- **웹.** `pnpm lint`(경고 0), Vitest(`ProviderManagerView.test.tsx`, `text-size.test.ts` 포함), `pnpm build` 통과.

#### 결정과 한계

- **결정: 프로세스 내부 V2 호환 HTTP+SSE 어댑터로 통합했다.** OpenCode V2 경로를 건드리지 않으면서도 타임라인, 전문 검색(FTS5), 사용량 원장, 성능 지표(TTFT/`tok/s`), OTLP 내보내기, Attention, 예약, 대기열이 OMP와 Pi에 그대로 적용된다.
- **결정: `external` 프로필을 기본으로 두고 `managed` 격리 프로필을 선택 가능하게 했다.** 사내 사용자가 이미 설정한 `~/.omp/agent`·`~/.pi/agent` 모델·인증·세션을 그대로 공유하면서도 필요 시 완전 격리 프로필을 만들 수 있다.
- **한계:** A2UI Surface MCP 브리지, 읽기 전용 Git 리뷰 최종 연결, Pi/OMP 확장·설정 편집 UI, JSONL 세션 트리 분기 UI는 Phase 4에서 완성한다. CI 러너에는 `omp`/`pi` 바이너리가 없으므로 CI에서는 결정적 모의 ACP/RPC 시험이 돌고, 실제 `omp 19.1.1`·`pi 1.6.0` 바이너리 시험은 설치된 환경에서 실행된다.

### Phase 4 · Pi · OMP 완전 패리티 확장 (`session-tree-v1`)

#### 변경

- **A2UI Surface MCP HTTP/JSON-RPC 브리지 (`internal/ade/surface_mcp_bridge.go`, `native.go`, `provider_omp_acp.go`, `provider_pi_rpc.go`).**
  - `surfaceBroker.startMCPBridge`가 Provider별 일회용 루프백 HTTP MCP 서버(`127.0.0.1:0`, Bearer 토큰 검증)를 열어 `initialize`, `tools/list`, `tools/call`(`ez_surface`, `ez_surface_remove`)를 기존 `surfaceBroker`의 소유권·검증·범위 슬롯(`session`/`workspace`/`project`)·대화형 폼 응답 흐름에 직접 연결한다.
  - OMP(`omp-acp`)는 ACP `session/new`·`session/load`의 `mcpServers`에 이 브리지를 자동 주입하고, Pi(`pi-rpc`)는 `EZ_SURFACE_MCP_URL`·`EZ_SURFACE_MCP_TOKEN` 및 격리 프로필용 관리 확장(`ez-code-surface-ext.mjs`)으로 연결한다.
- **읽기 전용 Git 리뷰 (`internal/ade/read_only_review.go`).**
  - OMP(ACP `plan` 읽기 전용 모드)와 Pi(`--tools read,grep,find,ls` 읽기 전용 도구 제한)에서 `supportsReadOnlyReview()`를 활성화해 ez-code의 읽기 전용 Git 리뷰 흐름을 동일하게 사용할 수 있게 했다.
- **Pi · OMP 설정 파일 편집기 (`internal/ade/provider_config.go`, `ProviderManagerView.tsx`).**
  - `GET/PUT /api/providers/{id}/config?file=...`가 OMP의 `models.yml`·`config.yml`(YAML)과 Pi의 `models.json`·`settings.json`(JSON)을 안전하게 읽고 원자적(`0600`)으로 저장하도록 확장했다. Provider 관리 화면에 각 프로토콜에 맞는 설정 편집 버튼을 제공한다.
- **JSONL 세션 트리 조회 및 분기 (`internal/ade/session_tree.go`, `session_management.go`, `gateway.go`, `SessionTreeModal.tsx`, `ChatPane.tsx`).**
  - `GET /api/sessions/{key}/tree`와 `POST /api/sessions/{key}/branch`를 추가하고 `session-tree-v1` IPC 기능을 선언했다.
  - 원본 `.jsonl`을 손상시키지 않고 선택한 노드의 루트~대상 조상 체인만으로 새 분기 세션 `.jsonl`(`parentSession` 링크 포함)을 생성하며, 대화 헤더의 `트리` 버튼으로 분기 트리를 보고 한 번에 분기할 수 있다.

#### 검증

- **Go.** `gofmt -l internal cmd`, `staticcheck -tags sqlite_fts5 ./...`, `go vet`(`sqlite_fts5`, 태그 없음, `sqlite_fts5 lockcheck`) 통과.
- **패리티 및 게이트 시험 (`internal/ade/provider_parity_test.go`, `config_trust_routes_test.go`).**
  - `TestSurfaceMCPBridgeInitializeListAndCall`: Bearer 토큰 차단(401), MCP `initialize`/`tools/list`, `ez_surface` 세션/워크스페이스 슬롯 저장 및 `ez_surface_remove` 삭제 통과.
  - `TestSessionTreeReadAndBranch`: Pi/OMP JSONL 트리 조회, 중간 노드 분기 후 새 JSONL의 조상 체인·`parentSession` 검증, OpenCode V2 `supported: false` 응답, `supportsReadOnlyReview()` 확인 통과.
  - `TestAgentEditableConfigRoutes`: OMP `models.yml`(YAML) 및 Pi `settings.json`(JSON) 읽기/저장, 경로 이탈 파일명·잘못된 JSON 거부 통과.
  - `TestEveryRouteReachesNativeOnlyThroughTheGate`: 신규 라우트 2개 포함 105개 Daemon 라우트 전수 검사 통과.
- **웹.** `pnpm lint`(경고 0), Vitest(`SessionTreeModal.test.tsx`, `ProviderManagerView.test.tsx`, `text-size.test.ts` 포함), `pnpm build` 통과.

#### 결정과 한계

- **결정: 트리 분기는 원본 JSONL을 변형하지 않고 새 분기 JSONL 파일을 생성한다.** 기존 진행 중인 분기와 이력을 보존하면서 어느 중간 턴에서든 안전하게 다른 접근을 실험할 수 있다.
- **결정: `external` 프로필의 Pi에는 사용자 디렉터리에 확장 파일을 쓰지 않는다.** `AGENTS.md`의 사용자 프로필 무변경 원칙에 따라 관리 확장 파일(`ez-code-surface-ext.mjs`)은 `managed` 격리 프로필에만 자동 설치하고, `external` 프로필에는 환경변수(`EZ_SURFACE_MCP_URL`/`EZ_SURFACE_MCP_TOKEN`)만 전달한다.
- **한계:** `external` Pi에서 A2UI Surface 도구를 쓰려면 사용자가 원할 때 해당 환경변수를 읽는 확장을 등록하면 되며, OMP는 `external`/`managed` 모두 ACP `mcpServers`를 통해 별도 파일 쓰기 없이 A2UI Surface 브리지를 자동 수신한다.
