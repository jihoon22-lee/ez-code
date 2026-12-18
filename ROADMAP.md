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
