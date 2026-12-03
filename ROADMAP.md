# 로드맵

## main에 병합된 범위

### PR #1 (`7e4fc6b`) · Phase 0–1 · 개발 환경과 통합 세션

- WSL2 x86_64에서 공식 OpenCode 1.19.6 및 2.4.3 아카이브의 SHA-256을 검증했다. 기존 OpenCode 실행 파일의 경로와 해시를 유지하고 두 foreground serve가 별도의 프로필 DB와 로그를 사용하는 것을 확인했다.
- Go Daemon·Gateway 분리, Unix 소켓 권한, IPC 버전 협상, 독립 프로세스 그룹을 구현했다. 두 Provider의 독립 인증, Native 프로젝트 조회, 데모 세션 CRUD, 목록 격리, 모델·모드 조회, 메시지 이력, SSE와 중단을 검증했다.
- 실제 V1·V2 이벤트를 정제한 replay fixture를 보관했다. V1은 busy/idle과 메시지 파트를, V2는 실행 결과와 텍스트 이벤트를 사용한다. 세션 상태는 A2UI 1.0, 공식 React Renderer와 Web Core 0.17.0으로 표시한다.
- 두 Provider가 각각 로컬 결정적 모델을 호출하는 동안 Gateway를 SIGKILL했다. 연결이 끊긴 동안 이벤트가 증가했고, Daemon·Provider PID와 epoch가 유지됐으며, 응답 복원과 모델 요청 1회를 확인했다. Chromium 데스크톱·모바일에서 세션 생성, 모드 선택, 스트리밍, 재접속, 본문·상태 복원과 새로고침을 확인했다.
- Tailscale 인터페이스에 직접 바인딩해 기존 Serve 항목 12개를 유지했다. WSL에서 MagicDNS HTTPS와 본인 계정의 API 응답을 확인했다. Go 테스트·race detector, TypeScript·Vite 빌드, Vitest, Playwright를 실행했다.

### PR #2 (`f1c5698`) · 프로젝트 등록과 세션 탐색

- 일반 로컬 폴더 등록, GitHub 복제, SQLite 프로젝트 목록, 프로젝트·상태·검색의 동시 적용, 프로젝트별·상태별 세션 목록을 구현했다. 서로 다른 두 프로젝트에서 실제 V1·V2 세션을 생성하고 Daemon 재시작 후 등록과 세션 목록 복원을 확인했다.
- `make smoke`는 임시 프로필·DB·포트·소켓·브라우저 저장소와 자체 빌드를 사용한다. 격리 인스턴스에서 두 Provider의 세션 CRUD, Gateway 강제 종료와 브라우저 재접속, 실제 공개 GitHub 복제와 프로젝트 필터를 검증했다. 테스트 도중 개인 인스턴스의 Daemon과 실행 세대를 유지했다.

| 기존 검증의 경계 | 결과와 남은 범위 |
|---|---|
| 모델 | 로컬 결정적 모델을 통한 호출과 복구를 검증했다. 외부 모델 계정, 유료 추론, 실제 외부 모델의 도구 실행은 미검증이다. |
| 모바일 | Chromium 모바일 뷰포트 자동화와 사용자의 Tailscale 주소 접속을 확인했다. 기종별 브라우저 조작은 추가 검증 대상이다. |
| 프런트엔드 | 당시 프로덕션 JS는 gzip 약 102 kB, 지연 로딩 A2UI 청크는 gzip 약 140 kB였다. A2UI 청크에 Vite 기본 크기 경고가 있었으며 모바일 장시간 성능은 후속 측정 대상이다. |
| 복구 | Gateway 장애 중 실행 유지를 검증했다. Provider 프로세스 종료나 Daemon 교체 중 실행 중인 작업의 승계는 후속 범위다. |

## 다중 프로젝트·다중 세션 Vertical Slice

여러 프로젝트를 등록하면 같은 호스트와 OS 사용자의 Daemon 하나에서 찾고 실행할 수 있다. 각 Provider는 Native serve 하나를 사용하고 요청 경로로 Workspace를 구분한다. Daemon이 등록·세션·실행 상태·Native 이벤트·A2UI Surface 수명을 소유하며 Gateway는 로컬 정적 번들과 브라우저 연결을 제공한다. 운영 중 Gateway만 교체해도 Daemon과 Provider의 작업은 이어져야 한다.

- **등록과 작업 경로** — Project는 작업 경로와 세션을 묶는 논리적 단위이고 Workspace는 실제 실행 경로다. Git에서 확인한 공통 디렉터리를 공유하는 Worktree는 자동으로 같은 Project의 Workspace가 된다. 별도 clone은 원격 URL이 같아도 독립 Project이며, Git 저장소가 아닌 폴더도 독립 Project다. 기존 등록을 마이그레이션하고 기존 Workspace의 Native 세션 이력을 다시 열 수 있어야 한다.
- **전체 프로젝트 탐색** — 전체 프로젝트에서 Provider 상태와 실행 중·응답 필요·실패 세션을 확인하고 해당 세션을 연다. 사이드바에서 여러 프로젝트를 동시에 펼치고 기존 검색·필터와 목록 보기를 사용한다. 새 브라우저는 전체 프로젝트에서 시작한다. 기존 브라우저는 접근할 수 있는 마지막 세션 또는 Project를 복원하고, 경로를 복원할 수 없으면 전체 프로젝트 화면을 연다. 어느 화면에서나 한 번의 조작으로 전체 프로젝트로 돌아갈 수 있다.
- **등록 해제** — 실행 중인 작업이나 승인·질문 대기가 있으면 해제를 막고 해당 작업과 이유를 함께 보여준다. Provider 상태를 확인할 수 없으면 확인이 가능할 때까지 해제를 보류한다. 해제는 목록과 연결 정보를 제거하고 파일, Git 저장소, Native 세션과 대화 이력을 보존한다.
- **Surface와 작업 범위** — 앱이 정의한 전체 상태와 세션 상태를 A2UI로 표시하고 Daemon이 소유 범위를 유지한다. 프로젝트와 세션을 바꿀 때 이전 소유자의 Surface 데이터와 구독을 정리한다. 여러 프로젝트의 개인 작업을 탐색하는 화면을 제공하며, Agent 간 프로젝트 경계를 넘는 위임과 데이터 공유는 사용자가 명시적으로 허용한 경우에만 제공한다. 파일·Git·터미널·편집기는 이후 해당 프로젝트와 세션 맥락에서 추가한다.

### 실제 검증 결과

- [x] 독립 프로젝트 3개(일반 폴더 포함)에 실제 V1/V2 세션을 각각 생성했다. 두 Worktree와 별도 clone의 Git 공통 디렉터리·호스트·실제 경로를 대조했다.
- [x] 세 세션에서 두 Native 엔진이 로컬 결정적 모델의 응답을 동시에 스트리밍했다. 브라우저가 전체 개요·프로젝트·대화를 전환해도 작업이 지속됐다. 표시 중인 세션의 본문과 프로젝트별 A2UI Surface를 확인했다.
- [x] Gateway SIGKILL 후 접속 포트가 닫힌 동안 이벤트 순번이 증가하고 세 응답이 완료됐다. Daemon·두 Provider의 PID와 epoch 유지, 모델 요청 증가량 3회, 재접속 후 전역/프로젝트/세션 상태 복원을 확인했다.
- [x] 실제 실행 중 등록 해제 거절과 완료 후 해제·재등록을 확인했다. 파일·Git 커밋·Native 세션 ID와 본문이 보존됐다. 승인·질문 대기 및 상태 조회 실패/응답 형식 오류는 Native 형식의 제어된 테스트 응답으로 검증한다.
- [x] 이전 프로젝트 DB 마이그레이션, 호스트 바인딩, 빈 등록 목록 재시작, 최초 전체 개요·이전 화면 복원, 전체 개요로 한 번에 돌아가기를 테스트했다.

`make test`는 Go race와 Vitest를 실행한다. `make smoke`는 두 공식 바이너리와 전용 프로필로 데스크톱·모바일 및 동시 실행 Playwright 시나리오를 실행한다. PR의 CI에서 같은 검증을 통과한 커밋을 main에 병합한다. 외부 유료 모델의 자연스러운 도구 호출, 비공개 저장소 실계정 복제, 휴대폰 기종별 장시간 부하는 별도 검증 대상으로 남아 있다.

## 후속 Phase

### 실행 상태, Provider 관리와 대기 요청

- [ ] Native Adapter를 확장해 Provider 프로세스·API·SSE, 세션 실행, Run 결과, Step, Tool, Job, 하위 세션을 구분한다. 각 상태에 근거 이벤트나 REST 관측과 epoch를 연결한다. V1 idle은 성공의 단독 근거로 사용하지 않는다.
- [ ] Provider별 시작·중지·재시작과 상태·오류를 제공한다. 활성 작업을 확인해 중단 영향을 표시하고, 한 Provider의 기동 실패 중에도 다른 Provider가 사용 가능한지 검증한다. 프로세스 교체 후 새 epoch와 복구 가능한 이력을 확인한다.
- [ ] 승인·질문 대기함에서 상세 요청, 승인·거부·답변, 취소·만료를 제공한다. V1 permission/question과 V2 세션별 permission/form을 실제 요청으로 검증한다. V2 experimental job은 선택 기능으로 두고 Job·Tool 상태는 Native 증거가 있는 경우 표시한다. 동시 응답과 Gateway 재시작 시 중복 답변을 막는다. [V1 공식 스키마](https://github.com/anomalyco/opencode/blob/v1.19.6/packages/sdk/openapi.json) · [V2 공식 스키마](https://github.com/anomalyco/opencode/blob/v2.4.3/packages/protocol/openapi.json)
- [ ] REST 상세와 SSE의 revision을 맞추고 늦은 응답, 중복 이벤트, replay 범위 초과, 느린 소비자와 SSE 단절을 시험한다. 재접속 시 실행·대기 상태를 다시 확인하고 프롬프트 재전송은 0회여야 한다.

### 프로젝트 설정, 세션 화면과 맥락 도구

- [ ] Project 이름, Workspace 관리, 기본 Provider·모델·모드, 기존 프로젝트·세션 가져오기와 GitHub 저장소 검색을 추가한다. 현재 등록과 선택을 마이그레이션하고 기본 모델·모드는 Native 조회로 확인한 값으로 제한한다.
- [ ] 여러 프로젝트의 세션을 탭과 분할 화면에 열고 모바일에서는 패널을 전환한다. 탭별 선택·초안·스크롤 복원, 세션 기록 페이지 나누기, Command Palette, 상세 구독 정리를 추가한다. 동시 스트리밍 중 입력·본문·중단 대상이 섞이지 않아야 한다.
- [ ] 등록 Workspace의 파일 트리·제한된 읽기·Git 상태·diff·지연 로딩 CodeMirror 6을 추가한다. GitHub PR·이슈 조회는 사용자가 선택한 읽기 권한과 연결한다. 심볼릭 링크를 포함한 등록 경로 밖의 접근을 차단한다.
- [ ] 등록 Workspace의 PTY를 Daemon에서 관리하고 xterm.js에서 연다. 재연결과 명시적 종료를 구분하고 출력 재생 한도를 둔다. 탭 닫기나 Gateway 재기동 후 복원과 종료 후 자원 정리를 검증한다.
- [ ] 앱이 생성하는 A2UI를 Provider·Tool·Todo·Git·성능·협업 상태로 확장한다. Native Tool·Plugin·MCP의 버전별 지원을 검증한 뒤 Agent가 생성하는 표·리뷰·폼을 추가한다. 스키마·카탈로그·크기·깊이·소유권을 검증하고 Action은 승인된 동작으로 연결한다. 하나의 세션에서 만든 Surface가 다른 세션 상태를 변경할 수 없어야 한다. [A2UI 1.0 규격](https://github.com/a2ui-project/a2ui/tree/main/specification/v1_0)

### 다중 Agent 협업

- [ ] Handoff와 순차 위임에서 Workflow·Task·Run·Session을 저장하고 목표, 파일 참조, 요약, 결과의 전달과 중복 방지를 검증한다. 같은 프로젝트 안에서 시작하며, 다른 프로젝트를 사용하는 위임은 사용자가 대상 프로젝트와 전달 범위를 명시적으로 허용할 때만 진행한다.
- [ ] 병렬 읽기 분석과 교차 리뷰 결과를 추적한다. 동일 프로젝트 쓰기는 직렬화하고 독립 Worktree 쓰기는 생성·충돌 확인·회수를 검증한 뒤 제공한다. 동시 실행·깊이·횟수 제한과 취소 전파를 다루고 한쪽 실패에도 성공 결과를 보존한다.

### 성능, 안정성, 배포

- [ ] 같은 WSL·브라우저·fixture에서 세션 100개, 메시지 1만 개, 활성 스트림 2개, 큰 파일 트리와 느린 소비자를 측정한다. Provider 추론, Daemon 지연·RSS, Gateway 중계, 브라우저 입력·렌더링을 각각 측정하고 가상화와 렌더링 최적화 전후를 기록한다.
- [ ] 격리 환경에서 장시간 스트리밍·재접속, Gateway 반복 재시작, Provider 장애, 버퍼 초과와 저장 공간 부족을 재현한다. Go race, FD·메모리 추이, Tailscale·localhost 접근제어, Origin, 세션·파일·터미널·Surface 권한, 로그 노출을 확인한다.
- [ ] 버전과 체크섬이 있는 실행 파일과 정적 번들로 Gateway 단독 업데이트·롤백을 검증한다. Daemon은 새 작업 접수를 멈추고 활성 작업이 없을 때 교체한다. 메타데이터 백업·마이그레이션·복원, Gateway–Daemon 버전 호환, 새 루트에서 설치와 복구를 검증한다.

## 검증과 병합

각 Phase는 앞 PR이 병합된 최신 main에서 시작한다. 구현과 테스트 및 이 문서의 검증 기록을 한 PR에서 검토한다. 단위 테스트, Go race와 웹 빌드, 격리된 실제 V1·V2 통합, 데스크톱·모바일 Playwright를 실행한다. 프로토콜이나 스트리밍이 바뀌면 정제한 fixture와 고정 버전의 두 바이너리를 검증한다. 명령·커밋·결과·미검증 범위를 기록하고 추가 커밋이 생기면 CI를 다시 확인한다. 실모델 인증·비용이나 사용자 프로필이 필요한 검증은 허락을 받은 뒤 진행한다.

## 다중 프로젝트 UX 벤치마크

| 사용자 흐름 | 참고 구현에서 확인한 동작 | ez-code에 적용 |
|---|---|---|
| 세션 탐색 | devin-web은 검색과 대기 요청 필터를 먼저 적용한다. 프로젝트 그룹은 이름순을 유지하고 같은 그룹의 세션을 최근 활동순으로 정렬한다. [SessionSidebar](https://github.com/jihoon22-lee/devin-web/blob/c34abc1b71e7c6ff587ebb3fbc1c3ed62d66df36/components/SessionSidebar.tsx) | 프로젝트·상태·검색을 조합해 같은 결과를 프로젝트별 또는 상태별로 묶는다. 각 세션에 Provider 버전을 표시한다. |
| 프로젝트 추가 | Paseo는 기존 폴더 열기와 GitHub 복제를 구분한다. 복제 목적지를 먼저 보여주고 서버의 성공 응답으로 프로젝트를 선택한다. [등록 흐름](https://github.com/getpaseo/paseo/blob/bcab3c785029aa2fe7e3b742d44d1f8df6f1ac5b/packages/app/src/add-project-flow/use-add-project-actions.ts) · [복제 화면](https://github.com/getpaseo/paseo/blob/bcab3c785029aa2fe7e3b742d44d1f8df6f1ac5b/packages/app/src/add-project-flow/clone-tab.tsx) | 로컬 경로 입력과 GitHub 복제를 제공한다. 저장소 이름이나 HTTPS URL로 복제 위치를 보여주고, 정규화한 등록 경로가 중복되면 기존 프로젝트를 반환한다. |
| 검증 | Paseo는 실제 GitHub 복제 흐름을 브라우저 테스트로 검증한다. [실제 복제 테스트](https://github.com/getpaseo/paseo/blob/bcab3c785029aa2fe7e3b742d44d1f8df6f1ac5b/packages/app/e2e/browser/add-project-github.real.spec.ts) | 격리 인스턴스에서 공개 저장소 복제와 등록·필터·재시작 복원을 검증한다. 이번 단계에서는 다중 프로젝트 동시 실행과 Gateway 장애를 추가한다. |
