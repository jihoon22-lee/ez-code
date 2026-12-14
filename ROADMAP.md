# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
| v0.9.0 | [docs/roadmap/v0.9.0.md](docs/roadmap/v0.9.0.md) | 8 |
| v0.8.1 | [docs/roadmap/v0.8.1.md](docs/roadmap/v0.8.1.md) | 5 |
| v0.8.0 | [docs/roadmap/v0.8.0.md](docs/roadmap/v0.8.0.md) | 14 |
| v0.7.1 | [docs/roadmap/v0.7.1.md](docs/roadmap/v0.7.1.md) | 6 |
| v0.7.0 | [docs/roadmap/v0.7.0.md](docs/roadmap/v0.7.0.md) | 10 |
| v0.6.0 ~ v0.6.2 | [docs/roadmap/v0.6.md](docs/roadmap/v0.6.md) | 4 |
| v0.1.0 ~ v0.5.0 | [docs/roadmap/v0.1.0-v0.5.0.md](docs/roadmap/v0.1.0-v0.5.0.md) | 25 |

## v0.9.1 · 계획

v0.9.0을 닫으며 릴리스 기록의 열린 한계를 이슈 18개([#92](https://github.com/jihoon22-lee/ez-code/issues/92)~[#109](https://github.com/jihoon22-lee/ez-code/issues/109), 105줄)로 옮겼다. v0.9.1은 이 105줄을 모두 처리한다. 줄마다 고치거나, 시험과 실제 실행으로 확인하거나, 하지 않기로 정하고 그 이유를 이 문서의 '결정'과 이슈 댓글에 남긴다. 하지 않기로 한 한계는 새 이슈로 옮기지 않고 이 문서의 '한계'와 '결정'에 둔다.

사용자가 정한 것(2026-12-14):

- 모든 작업을 v0.9.1 한 번으로 게시한다. 버전 확인 수정(#113)도 여기에 들어간다.
- 기능 여섯 가지를 넣는다.
  - 다른 Project로 넘길 때 허락을 받고, 서버가 Project 범위를 강제한다(#95).
  - 운영 중에 받은 Native 이벤트를 집계한다(#107).
  - 대상이 사라진 예약을 미리 알린다(#99).
  - A2UI Surface에 앱·Project·Workspace 범위를 더한다(#108).
  - 터미널 스크롤을 256 KiB보다 오래된 것까지 복원한다(#103).
  - CLI로 외부 등록한 Provider도 실행 파일이 바뀐 뒤 다시 확인한다(#108).
- v0.7.1에서 바로 올리는 경로의 지원은 이 릴리스에서 끝낸다. v0.7.1은 v0.9.0을 거쳐 올린다.
- 사내 인스턴스의 호스트를 다른 OS 사용자는 쓰지 않는다.
- 격리 여정은 승인한 실제 모델로 한 번 실행한다. 화면 검토는 기다리지 않고, Firefox 검증은 더하지 않는다.
- 태그하기 직전에 문서 전체를 읽기 좋게 정리한다(사실은 바꾸지 않는다).
- 열린 Dependabot PR 가운데 통과한 네 개(Go 묶음, Actions 묶음, vite 8, shiki 4)는 Phase 1에서, 실패한 세 개(TypeScript 6, lucide-react 1, web 묶음)는 Phase 4에서 반영한다.

전체 규칙은 v0.9.0과 같다. Phase마다 최신 main에서 브랜치를 만들고 PR 하나로 검토한다. main은 최신 main 위의 커밋에서 필수 검사 세 개가 통과해야 병합된다(ruleset의 strict 설정). 결함은 실패하는 시험으로 먼저 재현한 뒤 고친다. v0.9.0 ↔ v0.9.1 왕복 시험을 유지하고, 병합을 위해 시험을 느슨하게 하지 않는다. 고치기 전의 신뢰 경계 항목은 재현 절차를 이 문서에 적지 않는다.

| Phase | 범위(이슈 줄 수) | 완료 기준 |
|---|---|---|
| 1 Provider 시작·응답과 검증 범위 | #97 6, #105 3, #106 4, #107 5, #108 2. 시작에 실패한 Provider의 재시도, 응답 없는 Provider 앞의 409, 기록하기 전의 강제 종료, 일이 멈춘 Daemon의 감지, 한가한 serve가 보내는 이벤트, 2.5.1에서 모든 묶음 실행, 스키마 비교 기준에 v0.9.0 추가, 조용히 건너뛰는 단계 전수 조사, Provider 환경 변수 정리. 기능: 운영 중 Native 이벤트 집계, CLI 외부 등록 재확인. 통과한 Dependabot 네 개, v0.9.0 기록 이동 | 시작에 한 번 실패하는 Provider로도 Daemon이 사용자 조작 없이 준비된다. 모든 묶음이 세 고정 버전에서 돈다. |
| 2 전송·대기열·예약 실행 | #98 4, #99 9, #106 1. 기능: 대상이 사라진 예약 미리 알림 | 잃은 프롬프트를 두 탭에서 다시 보내도 한 번만 전달된다. 예약 편집의 브라우저 단계가 멈춘 Provider로 실제로 저장한다. |
| 3 웹 데이터·탭 상태·Gateway | #103 10, #96 3, #93 2, #106 1. 기능: 터미널 스크롤 복원 | 네트워크를 끊었다 이은 재연결 시험이 통과한다. |
| 4 모바일·접근성·브라우저 범위 | #102 7, #104 10, #108 1. 실패한 Dependabot 세 개 | 휴대폰의 서랍과 시트가 포커스를 가둔다. 여정이 WebKit에서도 돈다. |
| 5 Project 등록·Git 작업·협업 범위 | #92 11, #94 4, #95 2, #101 1. 기능: 다른 Project로 넘길 때 허락받기 | 고친 신뢰 경계 항목마다, 수정을 되돌리면 실패하는 시험이 있다. |
| 6 사용량 내보내기·A2A·A2UI | #100 8, #108 1. 기능: A2UI 앱·Project·Workspace 범위 | 공식 OpenTelemetry Collector와 A2A SDK 클라이언트를 붙인 격리 실행이 통과한다. |
| 7 릴리스 경로·운영과 릴리스 | #105 5, #107 2, #109 2, #106 1. v0.7.1 지원 종료, 전체 재검증, 태그 직전 문서 가독성 정리(문서만 바꾸는 PR), 태그와 게시, 운영 교체, CI 기준 갱신 | 태그하는 커밋의 push CI, 취약점 워크플로, 게시 없는 릴리스 워크플로가 성공했다. |

계획 단계에서 확인한 사실:

- OpenCode의 최신 정식 릴리스는 여전히 2.5.1(2026-12-09)이라 고정 버전은 바꾸지 않는다. 같은 저장소의 다른 릴리스 계열은 읽지 않았다.
- 열린 Dependabot PR 일곱 개의 마지막 CI(그때의 main 기준): Go 묶음, Actions 묶음, vite 8.4.2, shiki 4.6.1은 모든 검사를 통과했다. TypeScript 6.0.3과 lucide-react 1.89.0은 웹 빌드에서 실패했다. web 묶음(네 개)은 첫 실행에서 시험 단계가 모두 통과하고 Native 묶음 세 개의 화면 사본 보관 단계만 실패했다. GitHub에는 그 실행의 로그가 남지 않았고, 실패한 작업만 다시 실행하자 모두 통과하고 사본 9개가 올라갔다(run 49184152110, 두 번째 시도). 업데이트 자체가 깨뜨리는 것은 확인되지 않았다.

## v0.9.1 · 버전 확인에 쓰는 홈 폴더

v0.9.0을 게시한 뒤 작업을 정리하다가 이 호스트의 `/tmp`에서 `.local`·`.config`·`.cache`를 찾았다. 안에는 OpenCode 2.4.3을 `--version`으로 실행한 로그만 있었다. Daemon은 Provider를 버전 없이 등록하거나 실행 파일을 바꿀 때 `--version`으로 버전을 확인한다(`detectOpenCodeVersion`). 이때 홈과 임시 폴더를 모든 사용자가 함께 쓰는 임시 디렉터리로 주었다. OpenCode는 `--version`만 실행해도 홈 아래에 폴더를 만들어 로그를 쓰고, 임시 폴더에는 Bun의 네이티브 라이브러리를 푼다. 그래서 확인할 때마다 그 흔적이 공용 임시 디렉터리에 쌓였다. 이 호스트에 남은 것은 지웠다.

- **바꾼 것.** 확인할 때마다 권한 700인 전용 폴더를 새로 만들어 홈과 임시 폴더로 주고, 끝나면 지운다. 실행 중인 `opencode serve`는 원래 Provider 프로필 안의 홈과 임시 폴더를 쓰므로 이번 변경과 관계없다(운영 인스턴스의 두 serve에서 확인).
- **새 시험.** `TestVersionProbeUsesAPrivateHomeAndLeavesNothingBehind`는 임시 디렉터리를 시험 폴더로 바꾼 뒤, 홈 아래에 로그를 쓰는 가짜 실행 파일로 버전을 확인한다. 고치기 전 코드에서는 실패했고(홈이 공용 임시 디렉터리, 권한 755, `.local`이 남음) 고친 뒤 통과한다.
- **실제 바이너리.** 운영 인스턴스에 설치된 고정 2.2.5·2.4.3 실행 파일로 같은 확인을 로컬에서 돌렸다(커밋하지 않은 일회성 시험). 고치기 전에는 임시 디렉터리에 `.local`, `.config`, `.cache`, `opencode`와 Bun 라이브러리가 남았다. 고친 뒤에는 두 버전을 그대로 읽었고 아무것도 남지 않았다.
- **전체 시험.** 로컬에서 `go test -race -tags sqlite_fts5 ./...`(3분 15초)와 `go vet`이 통과했다.

한계: 2.5.1 바이너리로는 실행하지 않았다(바뀐 것은 실행 환경뿐이다). 실행 파일이 남긴 자식 프로세스가 확인이 끝난 뒤에도 그 폴더에 쓰고 있으면 지우기가 실패할 수 있다. 그때 남는 폴더는 Daemon을 실행한 사용자만 열 수 있다.

## v0.9.1 · Provider 시작·응답과 검증 범위

Phase 1은 세 갈래로 나눠 작업했다(Provider 수명주기, Native 이벤트와 등록, 검증 범위). 이슈 줄: #97 여섯 줄, #105의 1·7·8, #106의 1·2·3·6, #107의 1·2·3·4·7, #108의 2·4. 계획에 더한 줄(시험 스크립트의 `--version`이 `/tmp`에 Bun 라이브러리를 푸는 것)과 통과한 Dependabot 네 개도 여기서 처리했다.

Provider 시작과 응답(#97):

- **시작에 실패한 Provider를 다시 시작한다(#97 줄 1).** Daemon이 시작할 때 Provider의 시작이 실패하면 지금까지는 '실패'로 남았고, 사용자가 다시 시작해야 했다. 이제 예상하지 못한 종료처럼 재시작 간격(1–16초)을 두고 다시 시도한다. 10분에 5번까지다. 다시 시도하는 동안 Provider는 '재시작 중'이고 이유가 오류로 보인다. 진단 사건은 전과 같고, daemon.log에 "provider X did not start: <이유>" 줄이 더해진다. 한도에 닿으면 이유와 함께 '실패'로 남는다. 등록 자체가 잘못된 경우는 다시 시도하지 않는다(`provider_control.go`). 시험: `TestAProviderWhoseFirstStartFailsIsStartedAgain`, `TestAProviderThatNeverStartsIsLeftFailedAtTheLimit`. 고치기 전에는 "the failed first start was not followed by another attempt"로 실패했다. 실제 바이너리에서는 `recovery` 묶음의 실행 파일이 없는 경우가 재시작 다섯 번을 거쳐 약 31초 만에 '실패'가 되고, 전처럼 API로 고친다.
- **릴리스 준비 대기는 다시 시작하는 Provider를 기다린다(#97 줄 2).** v0.9.0 기록의 두 실패는 모두 Daemon이 준비를 알린 직후 Provider 하나의 시작이 실패했고 그 Provider를 아무도 다시 시작하지 않아 65초 대기가 끝난 것이다. 이제 Daemon이 다시 시작하고, `scripts/release.py`의 준비 대기는 '재시작 중'인 Provider가 있는 동안 마지막으로 본 때부터 65초, 모두 합쳐 600초까지 기다리며 이유를 한 번씩 출력한다. `release-recover-test.py`에 대역 경우 세 가지를 더했다(고치기 전 "Candidate Daemon did not become ready: … restarting (could not start …)"). 시작이 처음에 왜 실패했는지는 여전히 남은 로그가 없어 모른다. CI의 릴리스 작업은 게시된 v0.9.0으로 롤백하는데 그 Daemon은 다시 시도하지 않으므로, 그 구간은 CI 기준이 v0.9.1이 될 때까지 전과 같다.
- **전달 중인 프롬프트의 보류에 상한이 있다(#97 줄 3).** 보류는 전달하거나 Native가 그 세션을 마지막으로 일하는 중이라고 보인 때부터 4분 뒤에 풀린다. 답 없는 프롬프트를 아직 읽을 수 있는 180초보다 길어, 두 번째 프롬프트가 첫 턴에 합쳐지지 않는다. 풀리는 것은 '보내는 중' 표시뿐이고, 접수 기록은 '불확실'로 남아 계속 확인하며 같은 ID의 재전송은 두 번째 POST 없이 '불확실'로 답한다. 풀림은 진단 사건 `prompt.released`와 daemon.log 줄로 남는다(`prompt_receipts.go`). 시험: `TestASilentNativeHoldsTheSessionForABoundedTime`, `TestAHoldLastsWhileNativeReportsTheSessionAtWork`, `TestTheHoldOfAnUnidentifiedPromptIsBounded`.
- **Native 프로세스는 기록된 뒤에야 서버가 된다(#97 줄 4).** Daemon은 `/proc/self/exe native-gate <서버> <인자>`를 띄워 그 프로세스를 `native-processes.json`에 적고, 그다음에 서버로 넘어가게 한다. 넘어가기 전에 Daemon이 강제 종료되면 gate는 아무것도 띄우지 않고 끝나고, 기록한 뒤라면 다음 Daemon이 기록된 프로세스를 끝낸다. 기록을 쓰지 못하면 시작을 거절한다("could not record the Native process: …"). 전에는 기록 없이 실행됐다. `native-gate`는 `main`에서 umask를 정하기 전에 처리해, 서버가 받는 환경과 umask는 전과 같다. 실행 실패는 여전히 `*os.PathError`로 돌아와 `provider.start.missing`이 그대로 맞는다. 시험: `TestADaemonKilledWhileStartingANativeLeavesNothingRunning`(시작·기록·해제 각 지점에서 종료), `TestANativeProcessThatCannotBeRecordedDoesNotStart`, `TestANativeServerThatCannotBeExecutedFailsTheStartWithTheReason`. 고치기 전 코드에서는 다음 Daemon이 시작한 뒤에도 그 Native가 남아 서버로 답했다.
- **일이 멈춘 Daemon을 감시가 다시 시작한다(#97 줄 5).** Daemon은 자기 반복 작업의 단계를 잰다: Provider 새로 읽기(작업 경로 하나 읽기에 10분), Provider 이벤트 하나 처리(5분), 대기열 한 바퀴와 한 행(10분). 일을 기다리는 시간과 프로세스가 멈춰 있던 시간은 세지 않는다. 잠금을 읽지 않는 `GET /ipc/liveness`가 멈춘 일을 알리고, 지켜보는 쪽이 30초 넘게 보지 않았으면 그것도 알린다. 처음 멈추면 진단 사건 `daemon.stalled`와 goroutine 덤프가 daemon.log에 남는다. Daemon은 `liveness-v1`을 알린다(Gateway는 요구하지 않는다). 감시(`scripts/dev`)는 PID가 맞고 `liveness-v1`을 알리는 Daemon에만 묻고, 세 번 이어서 멈춤을 들으면 끝내고(SIGTERM 뒤 SIGKILL) 다시 시작하며, 이 재시작은 재시작 횟수 제한에 들어간다. 지금 재시작할 수 없으면 Daemon을 그대로 두고 이유를 말한다. 이전 Daemon이나 답하지 않는 Daemon은 알리기만 한다. 작업 경로를 여럿 차례로 읽는 새로 읽기가 합쳐서 한도를 넘는 오탐을 찾아, 작업 경로 하나를 읽을 때마다 시계를 다시 맞추게 고쳤다. 시험 모델 전용 `POST /ipc/test-model/stall-work`로 `recovery` 묶음이 "Daemon that answered but said its work stopped was ended and restarted by the supervisor; the Gateway kept running"을 확인한다.
- **한가한 serve의 이벤트(#97 줄 6).** 세 고정 버전을 각각 200초 동안 지켜보니 연결할 때 `server.connected` 하나를 보내고 그 뒤로는 15초마다 `: heartbeat` 주석 줄만 보낸다. Daemon의 생존 판정은 데이터 이벤트만 세므로 한가할 때의 heartbeat가 멈춘 API를 정상으로 보이게 하지 않는다. 바꾼 것은 없다.

Native 이벤트와 등록(#107, #108 줄 4):

- **Provider 환경 변수(#107 줄 1).** Daemon이 주던 `OPENCODE_DISABLE_SHARE`, `OPENCODE_DISABLE_DEFAULT_PLUGINS`, `OPENCODE_DISABLE_LSP_DOWNLOAD`를 지웠다. 세 고정 바이너리 어디에도 없는 이름이다. OpenCode 1.x의 것이었고(1.19.6에서 `DISABLE_LSP_DOWNLOAD`는 언어 서버 자동 설치를 막았다), 2.x는 같은 일을 설정(`share`, `lsp`, `plugins`)으로 한다. Daemon이 쓰는 설정은 이미 `share: "disabled"`이다. 각 고정 바이너리에 들어 있는 이름을 `internal/ade/testdata/native-env.json`에 적고, `TestProviderEnvironmentNamesArePinned`가 실제 시작 경로로 띄운 Provider가 받은 환경의 `OPENCODE_` 이름이 모두 그 목록에 있는지 본다(고치기 전: 세 이름으로 실패). `contract` 묶음이 공식 바이너리에서 목록을 다시 읽고, `dual-v2`가 외부 등록 프로세스의 실제 환경을 같은 목록과 비교한다.
- **쓰이지 않던 파일과 접두사(#107 줄 2·3·4).** `TestNativeEventReplay`는 `events-v2.json`을 이름으로 읽고(전에는 문자열을 이어 경로를 만들어 검색에 걸리지 않았다), 1.x 이벤트인 `events-v1.json`은 지웠다. 어떤 묶음도 돌리지 않던 `scripts/measure-provider-baseline.py`를 지웠다. 주의 필요 이벤트는 `permission.*`과 `form.*`만 따지고, 고정 스키마 어디에도 없는 1.x의 `question.*`은 더 다루지 않는다(`TestAttentionEventsAreTheContractedOnes`).
- **운영 중 Native 이벤트 집계(#107 줄 7, 기능).** Daemon은 Provider마다 이벤트 종류별 개수와 처음·마지막 시각을 메모리에 센다. 이벤트에서 읽는 것은 종류뿐이다. 종류 이름은 소문자 낱말을 점으로 이은 64자 이하만 이름으로 세고, 그 밖은 `untyped`, Provider당 256종을 넘으면 `overflow`, 데이터가 JSON 객체가 아닌 프레임은 `unparsable`로 센다. Daemon이 시작할 때 비우고 Provider를 지우면 버린다. 종류마다 Daemon이 하는 일을 붙인다: 처리함(계약의 이벤트), 받기만 함(고정 스키마가 선언했거나 스트림 자체가 보내는 `server.connected`·`global.disposed`), 모르는 종류. `GET /api/diagnostics`의 `nativeEvents`에 실리고, Daemon은 `native-event-counts-v1`을 알린다(Gateway는 요구하지 않는다). 진단 화면에는 최근 문제와 저장소 사이에 'Native 이벤트' 영역이 생겼다: Provider마다 "N건 · 종류 M개", 모르는 종류 수, 전체/모르는 종류 필터, 넓은 화면의 표(종류·처리·개수·처음·마지막)와 좁은 화면의 한 줄 목록. `scripts/dev diagnose` 묶음은 이 집계의 Provider ID를 구조로 가명 처리한다(종류 이름 안의 낱말은 바꾸지 않는다). 실제 바이너리에서 고정 2.2.5·2.4.3·2.5.1이 `faults` 묶음 동안 213·238·228건, 29·31·31종을 보냈고 이름 없는 것과 모르는 종류는 없었다. 실제 바이너리로 처음 돌렸을 때 모든 Provider가 '모르는 종류' 하나(`server.connected`)를 보여 계약에 스트림 이벤트 목록을 더했다.
- **CLI 외부 등록도 실행 파일이 바뀐 뒤 다시 확인한다(#108 줄 4, 기능).** Daemon은 `executableSHA256`을 더 읽지 않고, 시작할 때마다 지금의 파일을 그 버전의 고정 해시와 비교한다. 등록 방식과 관계없다. 제자리에서 바꾼 파일이 공식 파일이 아니면 공식 파일 전용 기능과 읽기 전용 리뷰가 꺼진 채 시작하고 카드가 이유를 보인다. `setup-dev-providers.py`는 그 키를 쓰지 않고 비교할 때도 무시한다. v0.9.0이 쓴 행으로 다시 실행해도 `providers.json`이 바이트 그대로다. 시험: `TestCLIRegistrationSurvivesAnInPlaceReplacement`(고치기 전 "registered executable hash changed"로 시작하지 못함), `contract` 묶음이 `--external` 파일을 공식 2.5.1로 바꿨다가(확인됨, 기능 켜짐) 공식이 아닌 파일로 바꾼다(확인 안 됨, 기능 꺼짐, 이유 표시).
- **`setup-dev-providers.py`가 Daemon이 저장한 레지스트리를 읽는다.** 이 스크립트는 소문자 키(`id`, `profile`)만 읽어, Daemon이 한 번 저장한 레지스트리(`ID`, `Profile`)에서는 실행할 때마다 `KeyError`로 실패했다. 인자 없이 실행하면 아무것도 새로 하지 않고 조용히 끝났다. 두 표기를 모두 읽고, 있던 행은 그대로 쓰며, Daemon이 비워 두는 빈 값(빈 `allowEnv` 포함)은 비교에서 뺀다. `dual-v2` 묶음이 실제 Daemon에 레지스트리를 저장하게 한 뒤 같은 명령을 다시 실행해 파일이 바이트 그대로인지 본다.

검증 범위(#105, #106, #108 줄 2):

- **모든 묶음이 세 고정 버전에서 돈다(#105 줄 1).** 두 바이너리로만 돌던 묶음도 2.5.1을 더해 돌고, `v2`는 2.4.3, 새 `v2-251`은 2.5.1로 돈다. 고정 버전이 등록되지 않으면 묶음이 실패해, 다음 고정 버전이 조용히 빠지지 않는다. 세 버전 사이의 실제 차이는 하나였다: 답을 붙잡아 둔 동안 2.5.1의 메시지 사본에는 이미 스트리밍된 글(15자)이 있고 2.2.5·2.4.3은 비어 있다. 이력 확인이 둘 다 받는다. CI의 Native 묶음은 셋에서 네 조각(a·b·c·d)이 되었고, 필수 검사 'Go and native providers'가 행렬 전체의 결과를 읽는다.
- **Provider마다 Native serve 하나(#108 줄 2).** `dual-v2`는 시작할 때, 세션 뒤, 재시작마다, 설정 변경(같은 프로세스)과 그 재시작 뒤, Gateway 재시작 뒤에 프로세스 목록을 Daemon이 알린 PID와 맞춰 Provider마다 serve가 하나인지 본다. `recovery`는 강제 종료마다, 멈춤 확인 뒤, Daemon 강제 종료 뒤에 본다.
- **고정하지 않은 버전(#105 줄 7).** `scripts/native-version-proxy.py`는 2.5.1을 실행하면서 버전을 2.99.0으로 알린다. `contract` 묶음은 이 Provider의 기능이 모두 꺼지고, API를 2.5.1과 비교해 빠진 것이 없으며, 카드가 2.99.0과 '확인하지 않은 버전'과 그 설명을 보이는지 본다. `contract` 묶음의 Provider는 일곱이 되었다.
- **스키마 비교 기준에 v0.9.0(#105 줄 8).** 게시된 v0.9.0이 만든 스키마를 `store-schema-v0.9.0.json`으로 더해, 이 트리가 v0.8.1과 v0.9.0이 선언한 것을 모두 잃지 않는지 본다.
- **조용히 건너뛰던 단계(#106 줄 6).** Python 묶음을 모두 읽어 건너뛸 수 있던 단계를 실패하게 바꿨다. 여정·Native·예약·계약 묶음의 브라우저 단계 끄기 스위치 네 개를 지웠다. `test-stack`은 CI에서 `EZ_SKIP_WEBKIT`과 개발자의 여정 모델을 거절하고, 자기 검사가 없는 묶음 이름에 실패한다. `check-dev-providers`는 멈추거나 실패한 Provider에서 검사를 건너뛰지 않고 실패한다. 이벤트 종류 확인은 실행 중인 Provider만이 아니라 모든 Provider를 읽는다. 푸시 재시작 확인은 아무것도 확인하지 않고 있었다(어느 버전도 재시작 너머로 요청을 지키지 않는다). 버전별로 그 사실을 단언하고 정리 실패를 메모가 아닌 실패로 바꿨다. `release-recover`·`extensions`·`a2a`는 찾는 실패나 로그가 없으면 통과하지 않는다. 12월 7일 뒤로 돌지 않던 `smoke-test.py`가 `dual-v2`에서 다시 돈다.
- **Native가 알린 세션 삭제(#106 줄 1).** 세 버전 각각의 API로 지운 세션은 Native가 404로 답할 때까지 행이 남고, Daemon의 확인이 한 번만 가는지 5초 붙잡아 본다. 아직 있는 세션에 그 버전의 실제 `session.deleted`(세 버전 모두 `data.sessionID`만 싣는다)를 다시 넣는 시험 전용 경로 `POST /ipc/test-model/native-event-replay`로, 행이 남고 세션이 목록에 돌아오는지 본다. 이 확인에서 결함을 찾았다: Native에 세션이 아직 있으면 그 세션은 다음 유휴 목록 읽기(최대 1분)까지 목록에서 빠져 있었다. 이제 그 작업 경로를 바로 다시 읽는다.
- **응답 중 긴 한도(#106 줄 2).** 시험 전용 변수 `EZ_CODE_TEST_PROVIDER_HANG_BUSY_SECONDS`(31–600초, 시험 모델 인스턴스에서만)로 3분 한도를 줄여, 모델이 110초 멈춘 동안 프로세스가 답하면 아무것도 끝내지 않고, Provider를 모두 얼리면 응답 중인 것은 105초, 한가한 것은 65초 뒤에 끝나 그 세션이 '중단됨'이 되는 것을 실제 바이너리로 본다.
- **도구 호출 실패의 형태(#106 줄 3).** 세 버전 모두 `session.tool.failed`가 `{sessionID, assistantMessageID, id, error:{type:"tool.execution", message}, executed:false}`를 싣고 도구 이름과 입력은 없다. 종료 코드 3으로 끝난 셸 명령은 성공한 호출이고 결과에 "Exit code: 3"(2.2.5는 "Exited with code 3")이 있다. 이 확인에서 결함을 찾았다: Daemon이 실패한 호출을 이름과 오류 없이 보였다. 이름은 호출 시작 이벤트에서, 오류는 `error.message`에서 가져온다. 정제한 fixture와 Go 시험을 더했다.
- **시험의 임시 폴더.** `contract`와 `read-only` 묶음의 `--version` 확인이 OpenCode의 홈과 임시 폴더를 인스턴스 루트 안에 둔다. 다른 묶음은 이미 그랬다.

의존성(Dependabot #81·#82·#85·#86): Go 모듈(websocket 1.8.16, x/sys 0.51.0, tailscale 1.106.4), 워크플로 액션(checkout 7.0.1, setup-go 7.1.0, setup-node 7.2.0, upload-artifact 7.0.2, download-artifact 8.0.2), Shiki 4.6.1, Vite 8.4.2. 릴리스 묶음은 파일 202개 18.01 MB에서 207개 18.07 MB가 되었다(Rolldown이 조각을 나누는 방식이 바뀌었다). 웹 라이선스 목록에서 `@radix-ui/react-arrow`와 `detect-node-es`가 빠지고 `@shikijs/primitive`가 더해졌다.

기록: v0.9.0의 절을 `docs/roadmap/v0.9.0.md`로 옮겼다(본문은 그대로). README의 v0.9.0 링크도 그 파일을 가리킨다.

검증:

- 합친 트리(세 갈래를 병합하고 계약 묶음의 Provider 수를 맞춘 `9b7e139`): `gofmt -l internal cmd` 출력 없음, `go vet`(`sqlite_fts5`, 태그 없음, `sqlite_fts5 lockcheck`) 종료 코드 0, `go test -race -tags sqlite_fts5 ./...`(internal/ade 185초)와 `go test -tags "sqlite_fts5 lockcheck" ./internal/ade`(153초) 통과. 웹 `pnpm lint` 오류 0·경고 14, Vitest 109개 파일 1,226개 시험 통과, `pnpm build` 통과, `ruff check scripts` 통과. 실제 바이너리 묶음 `contract`와 `dual-v2`가 통과했다(`EZ_SKIP_WEBKIT=1`). `contract`는 처음 두 번 병합 때문에 실패했다: 두 갈래가 각각 Provider 하나를 더해 브라우저 단계의 "OpenCode 6/6 실행 중"과 계약 확인의 행 수(공식 외 4개)가 맞지 않았다. 7/7과 5개로 고친 뒤 "no uncontracted request on 8 Providers"와 "native contract: passed".
- `dual-v2`의 이벤트 집계: 2.4.3 253건·31종, 2.2.5 245건·29종, 2.5.1 236건·31종을 Daemon이 모두 셌고(이름 없음 0, 읽지 못함 0) 모르는 종류가 없다. Daemon이 저장한 레지스트리에 같은 등록 명령을 다시 실행해도 파일이 바이트 그대로였다.
- 갈래별(병합 전, 각 갈래의 마지막 커밋): 수명주기 갈래는 `recovery`, `faults`, `release-smoke --providers dual-v2`(설치·업데이트·롤백·강제 종료 복구)와 Go 세 가지(race, 태그 없음, `lockcheck`)가 통과했다. 이벤트·등록 갈래는 `contract`(단계 8 포함), `faults`, `trust`, `dual-v2`, `native`, `diagnose-test.py`, staticcheck 2026.2.2가 통과했다. 검증 범위 갈래는 22개 묶음 모두를 2.2.5·2.4.3·2.5.1에서 무거운 시험 칸 하나씩 돌려 통과했고(WebKit은 로컬에서 빼고 CI에서), actionlint와 묶음 조각 검사(22개 묶음, 4조각)가 통과했다.
- 새 시험과 고친 결함은 고치기 전 코드나 고친 것을 되돌린 임시 사본에서 실패하는 것을 확인했다(위 각 항목의 실패 문장). 엄격해진 감사 단언 일부는 예외다(한계).
- CI의 네 조각 예상 시간(로컬 시간 기준): a 18–19분(WebKit 포함), b 약 14분, c 약 17분, d 약 15분. main의 세 조각은 17·17·20분이었다.

결정:

- **운영자 설정의 `share`와 `lsp`는 건드리지 않는다.** 지운 환경 변수의 일은 2.x에서 설정이 한다. Daemon이 쓰는 설정은 공유를 끄고, 운영자가 자기 설정을 쓰는 외부 등록은 그 설정을 따른다. `lsp: false`는 쓰지 않는다(2.x 고정 바이너리에 언어 서버 자동 설치 문자열이 없다).
- **Native 프로세스를 기록하지 못하면 시작하지 않는다.** 기록 없이 띄운 프로세스는 Daemon이 강제 종료되면 끝낼 수 없게 남는다.
- **보류 상한은 4분.** 답 없는 프롬프트를 읽을 수 있는 180초보다 길게 두어, 같은 세션의 다음 프롬프트가 앞 턴에 합쳐지지 않게 했다.
- **CLI 외부 등록은 등록할 때의 해시를 기억하지 않는다.** 시작할 때마다 파일을 고정 해시와 비교하므로 제자리 교체 뒤 다시 등록할 필요가 없다.

한계:

- **릴리스 준비 대기 실패의 처음 원인은 모른다.** 이번 수정은 실패한 시작을 다시 시도하고 그 동안 기다리는 것이다. CI의 릴리스 작업이 롤백하는 게시된 v0.9.0은 다시 시도하지 않으므로, 그 구간에서는 같은 실패가 다시 나올 수 있다. 나오면 v0.9.0이 출력하는 Provider별 이유와 로그를 남긴다.
- **멈춤 감지는 세 반복 작업만 본다.** 다른 요청 처리기에서 멈춘 것은 감지하지 않는다. 상태 잠금을 쥔 채 멈춘 것은 이전부터 있던 잠금 감시가 본다.
- **진단 묶음의 이벤트 종류 이름은 Provider가 보낸 그대로다.** 이름 모양은 확인하지만, 모양이 맞는 이름 안에 계정 같은 낱말이 들어오면 묶음에 남는다.
- **v0.9.0으로 롤백하면 제자리 교체한 CLI 외부 등록은 다시 등록해야 한다.** v0.9.0이 쓴 행의 해시는 Daemon이 `providers.json`을 다시 쓸 때(Provider 추가·수정·삭제)까지 남고, v0.9.0은 그 해시로 시작을 거절한다.
- **더 엄격해진 감사 단언 일부는 실패하는 것을 보이지 못했다.** 예를 들어 푸시 재시작 표는 재시작 너머로 요청을 지키는 Native가 있어야 반대 경우를 만든다.
- **강제 종료된 Daemon은 `/tmp/ez-surface-*`를 남긴다.** Surface 중개자의 소켓 폴더다. Phase 6에서 고친다.

## v0.9.1 · 전송·대기열·예약 실행

이슈 줄: #98 네 줄, #99 아홉 줄, #106 줄 4. 기능: 대상이 사라진 예약을 미리 알린다(#99 줄 3).

전송과 대기열(#98):

- **대기열이 전달한 첫 프롬프트도 세션 이름을 정한다(#98 줄 1).** 직접 보낸 첫 프롬프트만 세션 이름을 정하고, 대기열이 전달한 첫 프롬프트는 이름 없는 세션을 남겼다. 이제 같은 규칙으로 이름을 정한다. 시험은 고치기 전 "Native renames [], want one rename"으로 실패했다.
- **Native가 받지 않은 프롬프트는 무엇을 실었든 '거절됨'으로 닫는다(#98 줄 2).** 세 고정 버전 모두 `POST …/prompt`는 메시지 ID(`id`)를 받으므로, 첨부(글·이미지)·파일/스킬/에이전트 참조·steer·읽기 전용 리뷰의 프롬프트도 Native의 이력을 읽어 받았는지 확인할 수 있다. 전에는 일반 글만 확인하고 나머지는 '확인 불가'로 남겼다. 이제 '명령이 아니면 닫을 수 있다'가 규칙이라, 새 종류의 전송도 기본으로 닫힌다. 재시작 뒤 정리도 리뷰 세션에 남은 프롬프트를 닫는다(리뷰의 기록 행은 글의 요약값만 가지므로 명령일 수 없다). `POST …/command`는 ID를 받지 않고 본문 없이 204로 답해 나중에 찾을 수 없다. 명령은 늘 확인할 수 없고, 화면은 "명령이 실행됐는지 확인할 수 없습니다 · 대화 기록을 확인하세요"를 보이고 더 묻지 않는다. Daemon은 `prompt-receipt-unresolved-v1`을 알린다. `faults` 묶음이 세 버전에서 프롬프트 종류마다 받지 않은 것은 `{"status":"rejected","held":false}`, 받은 것은 `{"status":"accepted","held":true,"equal":true}`, 명령은 `{"status":"uncertain","unresolved":true}`임을 확인한다. 고치기 전 여섯 종류가 "receipt uncertain"으로 실패했고, 명령을 닫거나 Native가 가진 메시지를 없는 것으로 보게 바꾼 변형은 각각 실패한다.
- **두 탭이 잃은 첫 프롬프트를 다시 보내도 한 번만 간다(#98 줄 3).** 프롬프트를 가진 탭마다 요청 ID를 막은 뒤 새 임의 ID로 다시 보내 둘 다 Native에 닿았다. 이제 재전송은 막은 ID에서 만든 ID(SHA-256; HTTP로 연 페이지에는 `crypto.subtle`이 없어 코드로 계산)를 쓰고, Daemon은 같은 요청 ID를 Native에 한 번만 넘긴다(두 번째 POST가 첫 번째가 Native에 가 있는 동안 와도). 파생 ID로 보낸 첫 POST가 거절돼도 그 ID로 저장된 것이 없다고 단정하지 않고 접수 기록을 읽는다. 실행 중인 세션을 보고 대기열에 넣는 탭도 같은 다음 ID로 넣는다. Go 시험과 웹 시험이 고치기 전 두 번 전달로 실패했다.
- **결과를 모르는 대기열 추가로 입력창에 되돌린 글은 이 기기에만 남는다(#98 줄 4).** 되돌린 글이 기기 간 초안 동기화로 다른 기기에 옮겨 가 두 번 보낼 위험이 있었다. 웹 시험이 고치기 전 실패했다. 브라우저 단계는 없다.

예약(#99):

- **새 세션을 여는 동안 릴리스 승인 잠금을 쥐지 않는다(#99 줄 1).** Native가 세션을 만드는 동안(최대 45초) 승인 읽기 잠금을 쥐어 그동안 시작한 릴리스 전환이 실패할 수 있었다. 시험은 고치기 전 "a release could not freeze the Daemon while Native opened a scheduled session"으로 실패했다.
- **느린 회차가 뒤의 예약을 막지 않는다(#99 줄 2).** 예약을 한도 있는 동시 실행으로 처리하고, 예약 하나의 회차 순서와 잠금 순서 규칙(`lockcheck`)은 지킨다. 느린 회차 시험이 고치기 전 시간 초과로 실패했다.
- **대상 세션이나 작업 경로가 사라진 예약을 미리 알린다(#99 줄 3, 기능).** 전에는 다음 실행 때 꺼지고 이유가 남을 뿐이었다. 이제 대상이 사라지면 그 예약이 '응답 필요', 전체 프로젝트 화면과 예약 카드에 알림으로 보이고, 예약이 다른 세션을 가리키면 사라진다. Daemon은 `schedule-attention-v1`을 알린다. Go·웹 시험(변형으로 실패 확인)과 `schedule` 묶음의 브라우저 단계(세션을 지운 뒤 세 곳의 알림, 대상을 바꾼 뒤 사라짐)가 확인한다.
- **기다리는 회차가 실행 칸을 돌아가며 쓴다.** 세 버전으로 `schedule` 묶음을 돌리자 업데이트 보류 확인이 실패했다. 계속 기한이 지난 상태로 남는 회차(보류·Provider 준비 대기·세션 목록 대기)는 5초마다 다시 시작되는데, 단계마다 네 개의 실행 칸을 기한 순서로 나눠 주어 같은 네 예약이 매번 칸을 차지했다. 다섯 번째부터는 시도조차 되지 않아 기다리는 이유가 남지 않았고, 10분 뒤 포기에도 닿지 못했다(#99 줄 2의 한도 있는 동시 실행이 만든 결함으로, 두 버전 네 회차에서는 드러나지 않았다). 이제 아직 시작하지 않은 회차에 먼저, 그다음 가장 오래전에 시작한 회차에 칸을 주고(같으면 기한 순서), 더는 기한이 아닌 회차는 잊는다. `TestScheduleRunsThatWaitTakeTheSlotsInTurn`은 보류 중에 여섯 회차를 기한으로 만든다. 고치기 전에는 두 단계 뒤에도 두 회차의 상태가 비어 있어 실패했다.
- **보관된 세션과 하위 에이전트 세션은 서버가 예약 대상에서 거절한다(#99 줄 4).** 전에는 화면의 선택지만 그것들을 뺐다.
- **예약 이름은 새 세션 이름 한도와 같은 기준으로 받는다(#99 줄 5).** 새 세션 이름은 240바이트에서 잘리는데 예약 이름은 240자까지 받아 다바이트 이름이 말없이 잘렸다. 이제 바이트로 재어 넘으면 거절하고 이유를 말한다(80음절이 넘는 한국어 이름이 201로 받아들여지던 것이 시험에서 실패했다).
- **새 세션을 연 뒤 기록을 쓰기 전에 예약을 편집·삭제해도 빈 세션이 남지 않는다(#99 줄 6).** 시험은 고치기 전 "the session the run opened: deleted [], still listed true"로 실패했다. 같은 경로에서 오래된 행이 새 세션을 지우던 경우도 고쳤다("the older row opened 1 sessions, deleted [ses_new1]").
- **예약 편집에서 지금 고를 수 없는 Provider도 이름으로 보인다(#99 줄 7).** 대화상자가 "<Provider 이름> (지금 사용할 수 없음)"을 보인다(브라우저 단계).
- **연기·대기·한도 경우를 실제 실행으로 확인한다(#99 줄 8).** `schedule` 묶음: 대기열이 가득 찬 세션의 회차는 "대기열 한도에 도달했습니다."로 실패하고 아무것도 보내지 않는다. 레지스트리가 대기열 행을 거절한 새 세션 회차는 세션을 한 번만 열고 그 세션에서 한 번 실행된다. Provider가 다시 시작하는 동안 온 회차는 "Provider가 준비되기를 기다리고 있습니다."로 기다렸다가 한 번 실행된다. 업데이트가 Daemon을 잡고 있는 동안 온 회차(세 버전에서 여섯)는 기다린다는 이유를 남기고, 풀린 뒤 각각 한 번 실행된다. 10분 뒤 포기는 Go 시험이다.
- **예약 편집의 브라우저 단계가 실제로 멈춘 Provider로 저장한다(#99 줄 9).** 실제 Provider를 멈추고 예약을 편집해 저장한 뒤, `finally`에서 Provider를 다시 시작해 정상이 될 때까지 기다린다.

시험(#106 줄 4):

- **구독 변경 때 미리보기 순서를 지키는 시험이 이전 결함을 매번 잡는다.** 끼어드는 순서를 시험이 정해, 이전 결함이 있는 코드는 50번 모두 "pushed text went back in revision order"로 실패한다.

검증:

- 합친 트리(Phase 1이 병합된 main 위의 이 Phase, `4d80008`): `go test -race -tags sqlite_fts5 ./...`(internal/ade 183초)와 `lockcheck` 시험(158초)이 통과했다. 그 앞 커밋(`85f7dcc`)에서 `gofmt`·`go vet`(세 태그 조합), 웹 `pnpm lint` 오류 0·경고 14, Vitest 114개 파일 1,254개 시험, `pnpm build`, `ruff check scripts`가 통과했고, 실제 바이너리 묶음 `faults`와 `experience`가 세 버전에서 통과했다. `schedule`은 같은 트리에서 위의 칸 나눔 결함으로 실패했고, 고친 `4d80008`에서 세 버전 모두 통과했다("update hold: 6 due runs waited …; after the thaw each ran once", 브라우저 단계, "Daemon restart: 3 runs due after the stop ran once each after the start").
- 갈래(병합 전, 두 버전): `go test -race`, `lockcheck`, 웹 1,244개 시험, `faults`·`experience`·`schedule` 묶음이 통과했다. 실패 확인은 항목마다 위에 적은 대로다.
- 앞 Phase의 병합 전 CI: PR #114의 마지막 커밋 `adffad4`의 실행 49242300379에서 아홉 작업이 모두 성공했다(Go race 13.3분, Native (a) 18.2분·(b) 14.2분·(c) 16.7분·(d) 16.0분, 로컬 릴리스 설치·업데이트·롤백 8.2분, v0.7.1 업그레이드 4.2분, 웹 0.7분). 네 조각과 WebKit 반복이 CI에서 처음 돌았다.

결정:

- **명령 전송은 확인하지 않는다.** Native의 명령 API가 요청을 식별할 수 없게 답하므로, 확인할 수 없다는 사실을 화면에 그대로 보인다.
- **예약 이름은 바이트로 잰다.** 새 세션 이름이 바이트 한도에서 잘리므로 같은 기준으로 받는다.

한계:

- **Native가 다시 시작된 뒤 남은 첨부·참조·steer의 불확실한 기록은 닫지 못한다.** 기록 행이 전송의 종류를 갖지 않아서다. 종류 열을 더하면 고칠 수 있다.
- **전송에 답이 아예 없는 경우(연결이 끊기거나 시간이 다 된 경우)는 새 종류들에 대해 실제 바이너리로 확인하지 않았다.** 큰 본문, 한 턴에 steer 여럿, Native 재시작을 넘는 리뷰 프롬프트도 Go 시험까지다.
- **'확인할 수 없음' 말풍선과 되돌린 글이 기기에 남는 것은 브라우저 단계와 화면 사본이 없다.**
