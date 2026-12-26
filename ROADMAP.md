# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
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

## v0.13.0 · 계획

OpenCode V2, Pi, OMP의 버전을 몇 개 고정 핀으로만 끊어서 지원하는 대신, 지원 Semver 범위 안에서 시작 시 기능별 계약·프로브를 자동으로 확인해 연속적으로 지원한다. 버전별로 어떤 ez-code 기능이 켜지고 어느 버전에서 달라졌는지를 단일 호환성 매니페스트에서 런타임, UI, CLI, 문서가 같은 값으로 보여 준다. 공통 모델은 Codex, Claude Code, Antigravity, 일반 ACP도 편입할 수 있게 설계한다.

| Phase | 검증할 일 |
|---|---|
| 0 | 단일 호환성 매니페스트와 순수 판정·문서 생성 패키지(`internal/compat`)를 만들고 기존 OpenCode 계약·앵커와 100% 일치시킨다. |
| 1 | OpenCode의 `/openapi.json`을 기능별 계약으로 분해해 비고정 버전도 통과 기능을 자동 활성화하고, 보안 경계(읽기 전용 리뷰·프로젝트 경계)의 명시적 신뢰 옵트인과 `provider-compatibility-v1` IPC·API를 추가한다. |
| 2 | Pi와 OMP의 `upstream` 고정 및 OpenCode 핀 혼입 오류를 고치고, 시작 시 RPC/ACP 프로브와 버전 메타데이터 혼합 판정 및 `scripts/dev` 호환성 조회를 추가한다. |
| 3 | 프런트 버전 분기(`isOpenCode263Provider`)와 `treatAs` UI를 제거하고, Provider 카드 상태 배지·호환성 상세 모달(기능 상태·도입 버전·버전별 타임라인)·진단 화면·보안 경계 신뢰 스위치를 구현한다. |
| 4 | 단일 매니페스트에서 `docs/compatibility.md`를 자동 생성·CI 강제하고, 신규 설치 프리셋을 단순화하며, 주간 업스트림 카나리 워크플로와 v0.12.1 업그레이드·원복을 검증한다. |

### 결정

- **지원 등급**: 같은 메이저 내 `[최소 지원 ~ 최신 검증]`은 검증 구간(`verified_range`), 공식 검증 앵커는 공식 검증됨(`verified_anchor`), 최신 검증 초과는 호환 확인(`compatible_newer`)으로 계약 통과 기능을 자동 활성화하고, 최소 미만·다음 메이저는 범위 밖(`outside_range`) 경고와 보수적 동작(핵심 계약 실패 시 시작 거부)을 적용한다.
- **보안 경계 정책**: OpenCode 공식 SHA-256 앵커는 읽기 전용 리뷰·프로젝트 경계를 자동 신뢰한다. 비고정 OpenCode는 기본 미검증으로 두고, Provider 설정에서 사용자가 신뢰를 명시적으로 켜고 권한 계약이 통과할 때 활성화한다. 같은 지원 메이저 내 패치·마이너 제자리 업데이트에서는 신뢰를 유지하고, 메이저 변경 또는 계약 불일치 시 자동 해제한다.
- **하위 호환**: 기존 `treatAs` 저장·API와 설치 프리셋(`dual-v2`~`penta-v2`)은 업그레이드·원복 호환을 위해 유지한다.

## v0.13.0 · Phase 0 · 단일 호환성 매니페스트와 판정 패키지

**변경**

- 게시한 v0.12.1의 로드맵 기록을 [docs/roadmap/v0.12.1.md](docs/roadmap/v0.12.1.md)로 옮기고 v0.13.0의 계획을 적었다.
- I/O와 `internal/ade` 의존성이 없는 순수 패키지 `internal/compat`을 추가했다.
  - `internal/compat/manifest.json`: OpenCode V2(`>= 2.2.5, < 3.0.0`, 앵커 5개), Pi(`>= 1.10.0, < 2.0.0`, 앵커 2개), OMP(`>= 19.8.0, < 20.0.0`, 앵커 2개)와 확장 대상 Provider(`codex-app-server`, `claude-code`, `antigravity-acp`, `acp`)의 지원 범위, 검증 앵커, 기능별 계약·판별 방식, 버전별 변화 타임라인을 한곳에 정의했다.
  - `internal/compat/semver.go`, `eval.go`: Semver 파싱·비교, 4단계 지원 등급 분류, OpenCode 기능별 OpenAPI 계약 평가, 보안 경계 신뢰 유지·자동 해제 규칙, Pi·OMP의 프로브·버전 메타데이터 혼합 평가를 구현했다.
  - `internal/compat/docgen.go`: 매니페스트에서 지원 범위 요약·버전별 변화 타임라인·기능×버전 매트릭스 Markdown 문서를 결정적으로 생성하는 렌더러와 `-update-compat-doc` 드리프트 검사를 구현했다.
- `internal/ade/native_versions_test.go`에 `TestCompatManifestMatchesNativeReleasesAndContract`를 추가해 `manifest.json`의 OpenCode 앵커 5개, 연산 58개, 이벤트 46개, 각 앵커별 `sinceVersion`과 기록된 `testdata/native-schema-v*.json` 5종, 그리고 `verifiedCLIs`의 100% 일치를 강제했다.

**검증**

- `go test -race -tags sqlite_fts5 ./internal/compat` 통과(문장 커버리지 90.2%), `internal/ade`의 `TestCompatManifestMatchesNativeReleasesAndContract`·계약·버전 `-race` 테스트 통과.
- `go test ./internal/compat` (non-FTS5), `go test -tags "sqlite_fts5 lockcheck"` 관련 테스트, `gofmt`, `go vet`, `staticcheck@2026.2.2`, `ruff check .`, `python3 scripts/check-release-docs.py`(로컬 링크 83개) 모두 통과.

**한계**

- Phase 0에서는 런타임 동작과 와이어·UI·문서를 아직 변경하지 않았다. 실제 OpenCode·Pi·OMP 런타임 판정 전환은 Phase 1~2, UI 개편은 Phase 3, `docs/compatibility.md` 게시와 주간 카나리 워크플로는 Phase 4에서 반영한다.

## v0.13.0 · Phase 1 · OpenCode 기능별 자동 계약 프로브와 보안 경계 옵트인

**변경**

- OpenCode V2의 `/openapi.json` 검증을 단일 핀 묶음(`nativePins` · `mediaContracts`)에서 기능 단위(`core`, `permissions`, `compaction`, `backgroundTools`, `jobs`, `firstToken`, `contextUsage`, `automations`, `sessionAssets`, `audioGeneration`)로 분해했다(`native_media_contract.go`, `native_contract.go`, `native_versions.go`).
  - 공식 SHA-256 앵커 바이너리는 기존처럼 추가 스키마 조회 없이 앵커 정보를 적용하고 `jobs`·`contextUsage` 초기 상태를 채운다.
  - 비고정(중간·신규·사내) OpenCode는 시작 시 `/openapi.json`을 한 번 읽어 계약이 통과한 일반 기능을 수동 `treatAs` 없이 자동으로 켠다. 지원 범위 밖(`< 2.2.5`, `>= 3.0.0`)에서 핵심 계약(`core`·`permissions`)이 실패하거나 스키마를 읽지 못하면 시작을 거부한다.
  - `jobs`·`contextUsage`는 시작 시 스키마 기준으로 1차 판정하고 런타임 404/405 폴백이 기능 비활성화를 안전하게 반영하게 했다.
- 비고정 OpenCode용 보안 경계 신뢰 옵트인(`trustSecurityBoundaries` · `trustSecurityMajor`)을 `Config`와 `POST/PATCH /api/providers`에 추가했다.
  - 공식 SHA-256 앵커는 읽기 전용 Git 리뷰와 프로젝트 경계 검증 상태를 자동으로 확인한다.
  - 비고정 OpenCode는 기본 미검증이며, 사용자가 신뢰 옵트인을 켜고 같은 지원 메이저 안에서 권한 계약이 유지될 때 활성화한다. 다음 메이저 진입 또는 권한 계약 불일치 시 자동 해제하고 `providers.json`에서 비운다.
- `providerView`에 하위 호환(additive) 필드 `trustSecurityBoundaries`, `compatibility`와 `capabilities`의 `automations`, `sessionAssets`, `audioGeneration`을 추가하고 `web/src/lib/wire.gen.ts`를 재생성했다. `GET /api/compatibility`, 진단 응답의 `protocol`·`compatibility`, IPC 토큰 `provider-compatibility-v1`(`daemonFeatures`)을 추가했다. 기존 `treatAs` 저장·API와 `distribution` 필드는 구버전 Gateway·업그레이드 호환을 위해 유지했다.

**검증**

- `go test -race -tags sqlite_fts5 ./internal/compat ./internal/ade` 관련 계약·치환·보안 신뢰·경계·진단·와이어 타입 테스트 및 전체 `go test -tags sqlite_fts5 ./...` 통과.
- `lockcheck` 빌드, `gofmt`, `go vet`, `staticcheck@2026.2.2`, `ruff check .`, `python3 scripts/check-release-docs.py`, 웹 타입 검사·린트 통과.
- `scripts/native-contract-test.py`를 기능별 자동 활성화와 `trustSecurityBoundaries` 옵트인 검증으로 갱신했다(CI의 `contract` 샤드에서 고정 OpenCode 5종·래퍼·버전 프록시로 실행).

**한계**

- Pi·OMP의 시작 프로브 보강과 `upstream` 고정 해제·`scripts/dev` 호환성 조회는 Phase 2에서, 앱 UI의 새 상태 배지·호환성 상세 모달·`isOpenCode263Provider`·`treatAs` UI 제거와 `gatewayFeatures` 선언은 Phase 3에서 반영한다.

## v0.13.0 · Phase 2 · Pi · OMP 연속 범위 판정, 시작 프로브와 CLI 조회

**변경**

- Pi(`pi-rpc`)와 OMP(`omp-acp`)가 버전에 관계없이 `upstream: true`를 고정하고 `distribution.pins`에 OpenCode 고정 버전 목록을 내보내던 문제를 고쳤다(`provider_pi_rpc.go`, `provider_acp.go`, `native_versions.go`). 이제 모든 Provider의 `distribution.pins`와 `upstream` 판정이 `internal/compat/manifest.json`을 따른다.
- **Pi 시작 프로브 정식화**: `get_state`·`get_available_models`·`get_commands`·ez-code 확장(`--extension`, `pluginPolicy`) 로드 결과를 `rpc_probe` 관측치로 기록하고, 지원 범위 밖(`< 1.10.0`, `>= 2.0.0`)에서 `get_state` 핵심 핸드셰이크가 실패하면 시작을 거부한다. 프로브 불가능한 런타임 특성(`steering`, `compaction`, `sessionFork`, `extensionSignals`, `readOnlyGitReview`)은 `version_metadata`로 구분 표시한다.
- **OMP 시작 프로브 정식화**: ACP `initialize`·카탈로그(`models`, `plan` 모드→읽기 전용 리뷰)·`ezTools`에 더해, `startACPProvider`에서 호출당 1초 제한으로 `_omp/extensions`와 `_omp/usage`를 순차 프로브해 `acp_probe` 결과로 기록한다. 프로브 불가능한 버전 차이(`19.8.11+` 서브에이전트 완료 안내 `subagentCompletionNotice`)는 `version_metadata`로 구분 표시한다.
- Codex·Claude Code·Antigravity·일반 ACP도 시작 관측치를 채워 `compatibility` 응답 구조를 통일했다.
- `scripts/dev provider compat [ID] [--json]` 명령을 추가하고 `scripts/dev provider list`에 호환성 등급·기능 요약을 함께 표시한다.

**검증**

- `TestPiContinuousRangeAndStartupProbes`(Pi `1.9.0`·`1.10.0`·`1.10.5`·`1.11.0`·`1.12.0`·`2.0.0` 및 핵심 프로브 실패 거절), `TestOMPContinuousRangeAndStartupProbes`(OMP `19.7.0`·`19.8.0`·`19.8.5`·`19.8.11`·`19.9.0`·`20.0.0` 및 `_omp/*`·`plan`·`19.8.11+` 분기), 기존 Pi·OMP·ACP·Codex·Claude·UX·경계 `-race` 및 `lockcheck` 테스트 통과.
- `gofmt`, `go vet`, `staticcheck`, `ruff check .`, `python3 scripts/check-release-docs.py` 통과(CI의 Go 작업에서 실제 Pi `1.10.0`/`1.11.0`, OMP `19.8.0`/`19.8.11` 바이너리로 추가 검증).

**한계**

- 앱 UI의 새 호환성 배지·상세 모달·버전별 타임라인·보안 경계 신뢰 스위치와 프런트 `isOpenCode263Provider`·`treatAs` 제거는 Phase 3에서 반영한다.

## v0.13.0 · Phase 3 · 웹 UI 호환성 개편, 상세 모달·타임라인과 보안 신뢰 옵트인

**변경**

- 프런트엔드의 하드코딩된 버전 분기(`web/src/lib/provider-version.ts` 및 `isOpenCode263Provider`)를 제거하고, `RightSidebar`(세션 자산), `SchedulesView`(네이티브 자동화), `session-audio`(오디오 생성·전사)가 모두 Daemon의 `capabilities`를 단일 진실 원천으로 읽도록 전환했다.
- `web/src/lib/provider-distribution.ts`를 v0.13.0 공통 `compatibility` 리포트 기준으로 개편해 5단계 상태 배지(`공식 검증됨`, `지원됨 · 검증 구간`, `호환 확인 · 최신`, `일부 기능 제한`, `지원 범위 밖`)와 압축 기능 요약(`기능 X/Y · Z개 제한`), 라벨·범위·보안 신뢰 요약 헬퍼를 제공한다(구버전 Daemon 응답을 위한 레거시 `distribution` 폴백 유지).
- 지연 로딩되는 호환성 상세 모달(`web/src/components/modals/ProviderCompatibilityModal.tsx`)을 추가해 Provider 관리 카드와 진단 화면(`DiagnosticsView`) 모두에서 열 수 있게 했다. **현재 기능 상태** 탭은 기능별 상태·판정 출처·도입 버전(`sinceVersion`)·제한 사유·누락 계약·보안 경계 신뢰 상태를 보여 주고, **버전별 변경 이력** 탭은 `GET /api/compatibility` 기준표를 불러와 연속 지원 범위, CI 검증 기준 버전, 현재 버전 대비 포함/업그레이드 추가 기능을 표시한다.
- `ProviderForm`에서 레거시 `#provider-treat-as` 선택 UI를 제거하고, 공식 해시가 확인되지 않은 OpenCode V2에 한해 **보안 경계 기능 신뢰 (읽기 전용 리뷰 · 프로젝트 경계)** 옵트인 스위치와 자동 해제 경고 배너를 추가했다.
- `gatewayFeatures`와 `ipc_test.go`에 `provider-compatibility-v1`을 선언해 구버전 Daemon과 새 Gateway의 불일치를 IPC 핸드셰이크 단계에서 차단한다.
- `web/tests/contract-live.pw.ts`를 새 호환성 배지·상세 모달(기능 상태/버전 타임라인)·보안 신뢰 옵트인 스위치 검증(데스크톱 1440×900, 모바일 390×844)으로 갱신했다.

**검증**

- `tsc --noEmit`, `eslint .`, `vite build`, `node tests/entry-size.mjs`(첫 화면 엔트리 `gzip 242KB / zstd 210KB`, 예산 `300KB / 270KB` 이내 — 모달 지연 로딩 청크 분리 확인).
- 전체 Vitest 커버리지 스위트 241개 파일(2,209개 테스트) 통과(Statements 85.10%, Branches 77.52%, Functions 81.44%, 최소 12px 텍스트 크기 검사 포함).
- `go test -race -tags sqlite_fts5 ./internal/ade -run '^Test(Gateway|CompatibilityRouteAndIPCFeature|WebTypes)'`, `gofmt`, `staticcheck`, `python3 scripts/check-release-docs.py`, `ruff check .` 통과.
- 격리된 로컬 번들에서 데스크톱(1440×900)·모바일(390×844) 스크린샷 8장(Provider 관리, 호환성 상세 기능/타임라인 탭, 보안 신뢰 편집 폼)을 캡처·육안 확인했고 가로 넘침 없음을 검증했다(CI `contract` 샤드에서 실제 OpenCode 5종·래퍼·2.99.0 프록시로 브라우저 E2E 추가 검증).

**한계**

- 매니페스트 기반 `docs/compatibility.md` 자동 생성 및 드리프트 CI 검사, `README.md`·`latest` 프리셋 정리, 주간 업스트림 카나리 워크플로는 Phase 4에서 반영한다.

## v0.13.0 · Phase 4 · 자동 생성 호환성 문서, 드리프트 CI, 프리셋 정리와 주간 카나리

**변경**

- `internal/compat/manifest.json`에서 [Provider 버전 호환성 매트릭스](docs/compatibility.md)를 자동 생성하고, `TestCompatibilityDocUpToDate`가 파일 누락이나 드리프트를 CI에서 즉시 실패시키도록 강화했다(`internal/compat/eval_test.go`).
- 릴리스 아카이브 패키징(`scripts/package-release.py`)과 문서 검증(`scripts/check-release-docs.py`)에 `docs/compatibility.md`를 포함시켜 오프라인 릴리스 번들에서도 로컬 링크와 호환성 기준표가 함께 제공·검증되도록 했다.
- 신규 설치 안내를 단순화하기 위해 `scripts/provider_registry.py`에 최신 검증 버전 프리셋 `latest`(`v2-267`)를 추가하고 `scripts/release-smoke` 프리셋 설치 검증에 포함했다. 기존 설치와 업그레이드·롤백 호환을 위해 `dual-v2`..`penta-v2`는 변경 없이 유지하며, `README.md`에 `docs/compatibility.md` 링크·`latest`/`external` 권장 안내·연속 지원 정책·보안 경계 신뢰 옵트인·`scripts/dev provider compat` CLI 사용법을 반영했다.
- 주간(`0 2 * * 1`) + 수동(`workflow_dispatch`) 업스트림 카나리 워크플로(`.github/workflows/provider-canary.yml`)와 격리된 OpenCode 카나리 테스트(`internal/ade/native_canary_test.go`)를 추가했다. 사용자 인증이나 유료 모델 없이 최신 업스트림 OpenCode(`/openapi.json` 계약 검증), Pi·OMP(로컬 목 모델 `TestReal(OMP|Pi)` 검증)를 정기 점검하고 GitHub Step Summary로 보고한다.

**검증**

- `go test -race -tags sqlite_fts5 ./internal/compat ./internal/ade -run 'Test(CompatibilityDocUpToDate|RenderMarkdown|CanaryOpenCode|CompatManifest)'`, `go test ./...`, `lockcheck`, `gofmt`, `go vet`, `staticcheck`, `python3 scripts/check-release-docs.py`, `ruff check .` 통과.
- `README.md`·`ROADMAP.md`·`docs/compatibility.md` 35개 문서 86개 로컬 링크와 11개 프리셋 검사 통과(CI `Release packages`에서 `latest` 포함 전 프리셋 설치와 v0.12.1 업그레이드·롤백 추가 검증).
- `main` 병합 후 `.github/workflows/provider-canary.yml`을 `workflow_dispatch`로 수동 실행해 최신 업스트림 OpenCode·Pi·OMP 카나리 엔드투엔드 동작을 확인한다.

**한계**

- 현재 지원 하한(`OpenCode 2.2.5`, `Pi 1.10.0`, `OMP 19.8.0`)은 기존 설치 호환성을 위해 유지했으며, Codex(`0.180.0`)·Claude Code(`2.1.357`)·Antigravity(`1.6.3`)는 공통 매니페스트에 단일 앵커로 편입된 상태이고 추후 같은 모델로 연속 범위 지원으로 확장할 수 있다.

## v0.13.0 · 후속 · Pi 1.12.0 · OMP 19.8.14 최신 검증 앵커 승격

**변경**

- 업스트림 카나리 실행(`51959562447`)에서 로컬 목 모델 테스트 전체 통과가 확인된 **Pi `1.12.0`**(`sha256:993e539e…0966`)과 **OMP `19.8.14`**(`sha256:91383cac…725a`)를 최신 검증 앵커로 승격했다(`internal/compat/manifest.json`, `.github/workflows/ci.yml`, `docs/compatibility.md`).
- OMP `19.8.11`은 `subagentCompletionNotice` 도입 분기(`milestone`, fixture)로 유지하고, PR CI는 최소 하한(`1.10.0`/`19.8.0`)과 최신 앵커(`1.12.0`/`19.8.14`) 2쌍을 실제 바이너리 해시 검증으로 실행한다.

**검증**

- `go test -race -tags sqlite_fts5 ./internal/compat ./internal/ade -run 'Test(PiContinuousRange|OMPContinuousRange|CompatManifest)'`, `TestCompatibilityDocUpToDate`, `python3 scripts/check-release-docs.py`, 워크플로 YAML 검증 통과(PR CI `Go race tests`에서 실제 Pi `1.10.0`/`1.12.0` 및 OMP `19.8.0`/`19.8.14` 바이너리로 추가 검증).

**한계**

- Pi `1.10.0`과 OMP `19.8.0` 하한은 기존 설치 호환을 위해 유지한다.

## v0.13.0 · 후속 · Codex · Claude Code 연속 지원 범위 확장 및 Codex 카나리

**변경**

- **Codex(`codex-app-server`)**와 **Claude Code(`claude-code`)**를 단일 앵커에서 공통 연속 Semver 범위 지원 모델(`Codex >= 0.180.0, < 1.0.0`, `Claude Code >= 2.1.357, < 3.0.0`)로 편입하고 `docs/compatibility.md`와 `README.md`를 갱신했다(`internal/compat/manifest.json`, `provider_codex.go`, `provider_claude.go`).
- **Codex 시작 프로브 관측치 연동**: `initialize`·`config/read`·`model/list`·`collaborationMode/list`·`configRequirements/read`·MCP 브리지 결과를 `core`, `modelSelection`, `modeSelection`, `ezTools` (`rpc_probe`)로 기록하고, `steering`·`compaction`·`sessionFork`·`quota`는 `version_metadata`로 구분 표시한다.
- **Claude Code 시작 프로브 관측치 연동**: `stream-json` `initialize`·필수 제어 요청·`set_model`/`set_permission_mode`·`get_context_usage`·`commands`·MCP 브리지 결과를 `rpc_probe`로 기록하고, `projectScope`는 검증 앵커(`2.1.357`)에서만 자동 적용 확인(`enabled`), 지원 범위 내 최신 버전에서는 미검증 안내(`opt_in_required`)로 안전하게 구분한다.
- `.github/workflows/provider-canary.yml`에 `codex-canary` 작업을 추가해 최신 업스트림 `openai/codex` 릴리스를 로컬 모의 Responses API(`TestRealCodex`)로 주간·수동 검증한다(사용자 인증·유료 API 미사용).

**검증**

- `TestCodexContinuousRangeAndStartupProbes`(`0.179.0`/`0.180.0`/`0.181.0`/`1.0.0` 및 조직 모드 제한 분기), `TestClaudeContinuousRangeAndStartupProbes`(`2.1.356`/`2.1.357`/`2.1.358`/`2.2.0`/`3.0.0` 및 `projectScope` 앵커/최신 구분), `internal/compat` 드리프트 검사, `gofmt`, `go vet`, `staticcheck`, `check-release-docs.py`, `ruff`, 워크플로 YAML 검증 통과.
- `main` 병합 후 `.github/workflows/provider-canary.yml`을 수동 실행해 OpenCode·Pi·OMP·Codex 4개 업스트림 카나리를 일괄 확인한다.

**한계**

- Claude Code 공식 바이너리는 사용자 인증 없이 로컬 모의 모델로 구동하는 무인증 배포 경로가 없어 자동 카나리 대상에서 제외하며, 정제된 실제 트래픽 fixture와 시작 제어 요청 프로브로 호환성을 검증한다. Antigravity CLI(`1.6.3`)는 단일 앵커를 유지한다.

## v0.13.0 · 릴리스 준비

**변경**

- 릴리스 버전을 `0.13.0`으로 올리고(`internal/ade/version.go`, `web/package.json`, `telemetry/registry/manifest.yaml`, `telemetry/registry/attributes.yaml`), [v0.13.0 릴리스 노트](release-notes/v0.13.0.md)와 `README.md`의 설치·업데이트·호환성 안내를 정리했다.
- `.github/workflows/ci.yml`의 게시된 업그레이드·원복 기준선에 `v0.12.1`(`sha256:760f3f1d…04bd`)을 추가해 9개 기준선을 3개 샤드(`upgrade-a`/`upgrade-b`/`upgrade-c`)로 검증하도록 확장했다.

**검증**

- `main`(`59ccfa0`)에서 `.github/workflows/provider-canary.yml`을 수동 실행(`run #51981903231`, 2m30s)해 최신 업스트림 OpenCode `v2.6.7`, Pi `v1.12.0`, OMP `v19.8.14`, Codex `rust-v0.180.0` 4종 카나리가 모두 통과함을 확인했다.
- `python3 scripts/check-release-docs.py`, `gofmt`, `go vet`, `go test -race -tags sqlite_fts5 ./internal/compat ./internal/ade`, OpenTelemetry Weaver 스키마·코드젠 검증, `ruff check .`, `pnpm -C web lint && pnpm -C web build && pnpm -C web test`, CI 기준선 샤드 매핑 검사를 실행했다.

**한계**

- v0.13.0의 기능별·Provider별 한계는 위 Phase별 기록과 [v0.13.0 릴리스 노트](release-notes/v0.13.0.md)에 적힌 범위를 유지한다.
