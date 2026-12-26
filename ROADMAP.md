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
