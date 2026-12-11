# ez-code

ez-code는 PC와 모바일(Tailscale)에서 여러 프로젝트와 여러 **OpenCode V2** 바이너리를 한 화면에서 운용하는 **다중 프로젝트 AI 코딩 콕핏**입니다. Daemon이 부서·환경별 OpenCode V2 바이너리(2.2.5, 2.4.3, 사용자/사내 커스텀 바이너리)와 각자의 `opencode.json`·모델을 독립적으로 실행하고 세션·터미널·워크트리 생애주기를 관리합니다.

## v0.8.1 주요 변화

v0.8.0을 다시 검토해 찾은 결함과 쓰임새를 해치던 판단을 고쳤습니다. 새 기능은 없습니다.

- **검색** · 커밋된 번들(`dist`, `vendor`, `node_modules` 등)이 큰 저장소에서 결과가 "일부만 표시"로 잘리던 문제를 고쳤습니다.
- **Diff 리뷰의 hunk** · Git LFS 같은 필터가 있는 저장소에서도 필터를 거치지 않는 파일의 hunk는 스테이징·되돌리기를 할 수 있습니다. 하위 폴더 Workspace에서 성공 알림만 뜨고 아무것도 바꾸지 않던 hunk 스테이징·해제·되돌리기도 고쳤습니다.
- **응답하지 않는 Provider 판단** · 이벤트를 계속 보내는 Provider는 끝내지 않고, 응답 중에는 30초 대신 3분을 줍니다.
- **사용량 내보내기 (실험, 기본 꺼짐)** · 응답 도중 Native가 끝난 턴도 세션이 쉬는 것을 확인하면 내보냅니다.
- **Native 활동 표시** · 재시도·압축 표시, 실행 중인 셸 출력, MCP 상태 알림은 확인한 OpenCode 2.2.5와 2.4.3에서만 반영합니다.
- **진단** · `scripts/dev diagnose` 묶음의 최근 사건 500건을 Daemon과 Gateway를 합쳐 시각순으로 고릅니다.
- **예약 편집** · "새 세션" 예약을 편집할 때 저장된 Provider·모델·Agent를 말없이 바꾸지 않습니다. 지금 고를 수 없는 값은 **(지금 사용할 수 없음)**으로 표시하며, Provider가 멈춰 있어도 시각만 고칠 수 있습니다.

각 항목의 검증 결과와 한계는 [로드맵](ROADMAP.md)의 [v0.8.1 · Daemon과 운영 도구](ROADMAP.md#v081--daemon과-운영-도구)·[v0.8.1 · 웹과 검증 보강](ROADMAP.md#v081--웹과-검증-보강) 절에, 업데이트할 때 달라지는 점은 [릴리스 노트](release-notes/v0.8.1.md)에 있습니다.

### v0.8.0에서 바뀐 것

v0.7.1 전체 검토에서 나온 결함을 고치고, 자가 복구·진단·푸시 알림과 예약 실행을 더했습니다.

- **프롬프트 전송과 대기열** · 답 없이 끝난 전송을 Daemon이 스스로 확인해 닫아 세션이 "전송 중"으로 잠기지 않습니다. 자동으로 다시 보내지 않으며, 답하지 않는 Provider 하나가 다른 세션의 대기열을 세우지 않습니다.
- **Git 안전과 체크포인트** · ez-code가 실행하는 Git 명령은 저장소 설정이 지정한 프로그램(필터, 훅, 서명 등)을 실행하지 않고, 필요한 작업은 이유와 함께 거절합니다. 다른 worktree의 `git gc --prune=now` 뒤에도 체크포인트가 남고, 만들거나 복원하지 못한 경우는 이유를 보여 줍니다.
- **입력과 화면 상태** · 큰 붙여넣기, 실패한 전송 뒤의 초안, 새 세션 화면의 글을 잃지 않고 한글 조합 중의 Enter는 전송하지 않습니다. 한 패널의 오류가 앱 전체를 오류 화면으로 바꾸지 않습니다.
- **자동 재시작과 자가 점검** · 끝나거나 응답하지 않는 Provider를 Daemon이 간격을 늘려 다시 시작합니다. panic이나 상태 잠금 정체에서 Daemon은 스택을 남기고 스스로 끝나며, `scripts/dev supervise`로 선택해 다시 띄울 수 있습니다.
- **업데이트 복구와 시작** · `release recover`가 Provider가 준비되지 않았거나 전환 중 강제 종료된 경우에도 이전 버전을 되돌립니다. `scripts/dev start`는 포트나 잠금이 사용 중이면 이유를 알립니다.
- **진단** · 사이드바의 **진단** 화면에서 Daemon·Provider 상태, 진행 중인 작업, 최근 문제를 봅니다. `scripts/dev diagnose`는 Daemon이 꺼져 있어도 프롬프트·키·계정명·경로를 뺀 묶음을 만듭니다.
- **사용량 내보내기 (실험, 기본 꺼짐)** · 진단 화면에서 켜면 끝난 실행을 질문 하나당 trace 하나의 OpenTelemetry span(OTLP/HTTP JSON)으로 지정한 수신기에 보냅니다. 프롬프트·응답 내용과 도구 입력·출력은 보내지 않습니다.
- **푸시 알림 (기본 꺼짐)** · 설정에서 기기별로 켜면 화면을 닫아 두어도 응답 필요, 작업 완료·실패, Provider 중단 알림이 옵니다. 알림을 누르면 그 세션이 열립니다.
- **재시도·실행 중 출력·백그라운드 전환·대화 압축** · 재시도를 기다리는 동안 남은 시간을 보여 주고, 실행 중인 셸 도구의 출력 끝부분을 갱신하며, **백그라운드로 전환**과 **대화 압축**을 제공합니다. 백그라운드 전환과 대화 압축은 ez-code가 관리하는 OpenCode 2.2.5와 2.4.3 Provider에서만 쓸 수 있습니다.
- **예약 실행** · 사이드바의 **예약** 화면에서 정한 시각(한 번·매일·평일·매주)에 세션으로 보낼 프롬프트를 예약합니다. Daemon이 예약을 소유하고 시각이 되면 프롬프트를 그 세션의 대기열에 넣으며, 놓친 실행과 연기된 실행은 이유와 함께 목록에 남습니다.
- **A2A 조회 (실험, 기본 꺼짐)** · 다른 Agent가 A2A 프로토콜 v1.0.1의 JSON-RPC로 한 Project의 세션 상태를 읽습니다. 화면에서는 켤 수 없고 Project마다 `./scripts/dev a2a enable`로만 켜며, 메시지 본문·파일·경로는 내주지 않습니다.

각 항목의 검증 결과와 한계는 [로드맵](ROADMAP.md)의 v0.8.0 절에, 업데이트할 때 달라지는 점은 [릴리스 노트](release-notes/v0.8.0.md)에 있습니다.

### v0.7.1에서 고친 것

v0.7.0 전체 코드 리뷰에서 찾은 결함을 고쳤습니다.

- **체크포인트** · 등록 해제한 경로를 다시 등록해도 **이전으로 복원**이 남습니다. 복원은 바꾸기 전 상태를 먼저 저장하고 알림의 **복원 취소**로 되돌립니다.
- **파일 권한** · ez-code가 실행한 Git 명령, 복원, 에이전트가 만든 파일이 `scripts/dev`를 실행한 셸의 umask를 따릅니다. 인스턴스 폴더는 계속 소유자 전용입니다.
- **프롬프트 대기열** · 보내는 중에 멈춘 항목을 지울 수 있고, 없어진 세션의 항목이 등록 해제와 업데이트를 막지 않습니다. 막는 경우에는 세션 이름을 알려줍니다.
- **터미널** · Gateway 재시작 뒤 계속 다시 연결하고, 실패하면 **연결 끊김**과 **다시 연결**을 표시합니다. 실행 중인 탭은 닫기 전에 확인합니다.
- **Git** · Git 패널의 스태시·상태가 다른 작업 경로로 넘어가지 않습니다. 브랜치 전환은 실제 브랜치 이름만 받고, Pull·Push는 저장소 자체 설정의 훅·SSH 명령·인증 도우미를 실행하지 않습니다.
- **대화** · **다시 시도**는 한 번만 보냅니다. 직접 중단한 응답은 **중단됨**으로 표시합니다. 이름 없이 시작한 세션은 첫 프롬프트로 이름을 정합니다.
- **등록과 삭제** · 등록된 경로의 위·아래 폴더는 따로 등록할 수 없습니다. 세션을 영구 삭제하면 그 세션의 체크포인트·검색 색인·대기열도 지웁니다.
- **릴리스** · GitHub Actions가 태그에서 아카이브를 빌드하고 빌드 출처 증명을 남깁니다. CI는 공개된 이전 릴리스에서 올리고 되돌리는 경로를 매번 실행합니다.

자세한 내용은 [릴리스 노트](release-notes/v0.7.1.md)에 있습니다.

### v0.7.0에서 도입한 기능

- **대화 렌더링 안정화** · 보낸 프롬프트를 바로 말풍선으로 그리고 Native가 돌려준 메시지 ID로 실제 메시지에 이어 붙입니다. 실행이 끝나거나 스트림이 끊겼다 이어져도 이미 보이던 내용을 지우지 않습니다.
- **터미널** · 셸에서 `exit` 하거나 닫기 버튼을 누르면 탭이 바로 닫힙니다. 비정상 종료한 터미널은 종료 코드와 함께 남아 다시 시작할 수 있습니다. 글자 사이가 벌어져 보이던 문제를 고쳤습니다.
- **화면 정리와 패널별 탭** · 같은 일을 하는 버튼을 한 곳으로 모았습니다. 분할 보기에서는 패널마다 자기 탭 줄을 가지며, 탭을 반대 패널로 옮기거나 분할을 해제해도 탭이 유지됩니다.
- **서브에이전트 트리** · 서브에이전트 세션은 사이드바에서 메인 세션 아래에 접힌 채로 묶이고, 대화 상단의 서브에이전트 목록에서 메인과 서브에이전트를 오갑니다.
- **컨텍스트 메뉴** · 사이드바의 세션·프로젝트·작업 경로, 탭, 파일, Git 변경, 터미널 탭, 전체 프로젝트 화면의 카드에서 우클릭·길게 누르기·Shift+F10으로 메뉴를 엽니다. 할 수 없는 동작은 이유와 함께 비활성화합니다.
- **대화 복사와 내보내기** · 항상 보이는 메시지 복사 버튼, 질문과 함께 복사, 여러 메시지 선택, 대화 전체 복사와 Markdown·JSON 파일 내보내기를 제공합니다.
- **사용량** · 새 **사용량** 화면에서 기간별 프로젝트·모델 토큰 차트, 캐시 적중률, 세션별 상세 토큰 표를 봅니다.
- **확장 관리** · ez-code가 관리하는 Provider에서 MCP 서버와 스킬을 추가·편집·삭제하고 MCP 서버의 도구 목록을 확인합니다.
- **복구와 데이터 손실 방지** · 저장하지 않은 편집, 대기 중인 후속 요청, 끊긴 실시간 연결을 보존하고 알립니다. **항상 허용**은 저장 범위를 한 번 더 확인합니다.

### v0.6.2에서 도입한 기능

- 파일을 빠르게 전환하거나 저장 중에 계속 입력해도 선택한 파일과 초안을 보존합니다. 여러 탭이 같은 버전을 저장하면 충돌을 알립니다.
- 세션별 최신 Git 체크포인트 50개를 Git GC 이후에도 유지합니다. 구버전 Worktree의 원본 브랜치는 운영자가 확인한 뒤 복구할 수 있습니다.
- 명령 팔레트에서 아직 열지 않은 이전 대화도 검색할 수 있습니다. 유휴 세션부터 백그라운드에서 색인을 채우며 검색창에 진행 상황과 메시지당 4,000자 범위를 표시합니다.
- 새 Git 리뷰 세션에서 Daemon이 현재 Workspace의 diff를 전달하고 두 공식 Native 버전이 셸·파일 쓰기를 포함한 도구 실행을 차단합니다. 열린 폴더에서 발생한 외부 편집은 트리와 편집기에 반영합니다.

### v0.6.1에서 도입한 기능

- **안정성·검색·보안 패치 (v0.6.1)** · `importState` 커서 처리(`sealCursor`/`readCursor`)의 `sync.Mutex` 값 복사 제거(`go vet` 통과), `⌘K` 명령 팔레트에서 세션 키 직접 검색 지원, Dual-V2(2.2.5 + 2.4.3) 전체 CI 스모크 스위트 정렬, Dependabot 보안 알림 및 `pnpm audit` 취약점 0건 확인을 완료했습니다.
- **Paseo 스타일 에이전트-퍼스트 콕핏 & 디자인 시스템** · Deep Obsidian(다크)과 Warm Alabaster(라이트) 톤 팔레트, 로컬 번들 폰트(`Pretendard` + `JetBrains Mono`, CDN 0), `40px` 슬림 헤더, 기본 접힘 우측 보조 드로어, **즉시 프롬프트 초안 세션**(`+ 새 세션` 클릭 즉시 입력), 대시보드 인라인 승인·키보드 트리아지(`Y`/`A`/`N`), 모바일 엄지 하단 내비게이션 바(`세션·대화·변경·터미널·응답 필요`)와 오프라인 재연결 배너를 적용했습니다.
- **중앙 타임라인 · 분할 Diff 리뷰 · Git 턴 체크포인트** · 연속된 에이전트 단계를 단일 턴으로 통합(접이식 작업 과정 요약, 합산 토큰, 실시간 경과 타이머, 인라인 파일 경로 링크·셸 코드 실행 버튼)하고, 입력창 위 **Agent Change Set 바**에서 넓은 **중앙 분할/통합 Diff 리뷰 시트**(Hunk 단위 스테이지·해제·되돌리기, AI 커밋 메시지 생성, 에이전트 수정 요청)를 제공합니다. 각 사용자 턴 직전 워크스페이스 상태를 실제 Git 인덱스를 건드리지 않고 스냅샷해 **이 턴 이전으로 복원**을 지원합니다.
- **실시간 컴패니언 엔진 & 대화 전문 검색** · `fsnotify` 기반 워크스페이스 실시간 감시(`workspace-changed` SSE)로 Git·파일·Change Set 바가 자동 갱신됩니다. Git 원격(`fetch`/`pull`/`push`)·스태시·Ahead/Behind, GitHub PR 체크아웃·생성, **영속 멀티 터미널 탭**(스크롤백 보존·WebSocket 오프셋 재연결·출력 대화 인용·`` Ctrl+` `` 토글), 경량 항상-편집 파일 뷰어(최근 파일 스위처·선택 줄 범위 `@path:L12-L28` 인용), SQLite FTS5 대화 전문 검색(`⌘K` 통합 검색)을 추가했습니다.
- **백엔드·프런트엔드 아키텍처 & 보안 강화** · 세션별 Scoped SSE Pub/Sub 브로커(`PUT /api/events/subscription` 동적 전환), Go 데이터 레이스 3건·락 경합·레거시 OpenCode V1 분기 83건+ 제거, `/auth/pair` 속도 제한, 격리 `--version` 프로브, `rg --no-config --no-follow` 스트리밍 검색, CSP `connect-src 'self'`, 프런트엔드 정규화 스토어·SWR 캐시·`ErrorBoundary`·통합 가상화를 완료했습니다. [검증 기록과 지원 범위](ROADMAP.md)

## v0.8.1 설치 및 운영

배포 대상은 x86_64 Linux이며 Ubuntu WSL2에서 검증합니다. 배포 바이너리에는 Daemon, Gateway와 로컬 정적 웹 앱(CDN 의존성 0)이 들어 있습니다. 설치에는 Python 3.12 이상, Git, curl, tar 및 sha256sum이 필요합니다. Tailscale은 모바일 HTTPS 접속을 사용할 때 추가합니다.

```sh
# 릴리스 아카이브 검증 및 압축 해제
sha256sum -c SHA256SUMS && tar -xzf ez-code-v0.8.1-linux-amd64.tar.gz
cd ez-code-v0.8.1-linux-amd64
```

**처음 설치할 때**는 인스턴스 경로를 지정하고 `dual-v2`(OpenCode 2.2.5 + 2.4.3) 또는 `v2`(2.4.3 단독) / `external`(사내·커스텀 바이너리 전용) 프리셋을 선택합니다.

```sh
export EZ_CODE_INSTANCE_ROOT="$HOME/.local/share/ez-code-dev"
./scripts/dev release install ./app --providers dual-v2
./scripts/dev start
./scripts/dev status
./scripts/dev pair
```

**v0.8.0 또는 그 이전 버전에서 업데이트할 때**는 활성 작업을 확인한 뒤 Daemon, Gateway 순으로 교체합니다. v0.8.0에서 v0.8.1로 올릴 때는 Daemon·Gateway 사이의 계약(`ipcVersion` 1), 레지스트리 스키마, 기능 토큰이 같아 교체 순서에 새 제약이 없고, v0.8.0으로 롤백할 때 옮기거나 복원할 데이터가 없습니다(검증한 순서는 Daemon, Gateway입니다). systemd 사용자 유닛을 등록해 쓴다면 새 릴리스에서 `scripts/dev supervisor-unit`을 다시 실행하고 유닛을 다시 시작하세요. v0.8.0과 v0.8.1은 v0.7.0·v0.7.1과 Daemon·Gateway 사이의 계약이 같아(`ipcVersion`은 그대로 1) Gateway가 새로 요구하는 Daemon 기능이 없습니다. 예약, 재시도·압축·백그라운드 전환, 알림 설정 같은 새 화면은 실행 중인 Daemon이 그 기능을 알릴 때만 나타나므로, 이전 Daemon 위의 새 Gateway에서는 이 화면들이 보이지 않을 뿐입니다. v0.6.x에서 올릴 때는 새 Gateway가 Daemon의 확장 관리 기능을 확인하므로 Daemon을 먼저 교체하지 않으면 활성화를 거부합니다. 롤백은 Gateway를 먼저 되돌리고 Daemon을 되돌립니다. Daemon 롤백에는 업데이트 이후 사용자의 새 작업이 없어야 합니다. v0.7.1로 되돌리면 v0.8.0부터 쓰는 데이터(예약, 알림 기기, 내보내기 기록, A2A 토큰)는 쓰이지 않은 채 남고, v0.8.0 이후 버전을 다시 활성화하면 이어서 쓰입니다.

```sh
./scripts/dev check-idle
./scripts/dev release stage ./app
./scripts/dev release activate daemon v0.8.1
./scripts/dev release activate gateway v0.8.1
./scripts/dev status
```

파일 권한 수정은 v0.7.1의 `scripts/dev`로 Daemon을 시작한 뒤부터 적용되며, 이미 소유자 전용(0600)으로 바뀐 파일은 필요하면 `chmod`로 되돌립니다. 사용량, 확장 관리, 대화 전체 내보내기, 폴더에서 터미널 열기는 v0.7.0 이상의 Daemon이 제공합니다. Daemon만 새 버전으로 바꾼 동안에는 이전 Gateway의 화면이 그대로 동작합니다. 브라우저의 화면 상태는 v0.7.0 화면이 처음 한 번 이전 저장 키에서 가져오며 이전 키는 수정하지 않습니다. Gateway를 이전 버전으로 되돌리면 업데이트 전의 탭·분할·테마가 다시 보입니다. 사용량 화면은 Native가 토큰을 기록한 응답만 집계하므로 토큰 기록이 없는 이전 대화는 표에 나타나지 않습니다.

> 기존 `providers.json`에 남아 있는 레거시 OpenCode V1(`protocol: "v1"`) 항목은 부팅을 중단시키지 않고 안전하게 정지(deprecated) 상태로 표시됩니다.

### 다중 OpenCode V2 및 사내 바이너리

웹 UI **설정 → OpenCode Provider 관리 → + Provider 추가** 또는 CLI로 N개의 OpenCode V2 바이너리를 독립 프로필과 함께 등록할 수 있습니다.

```sh
./scripts/setup-dev-providers.py --external team-agent --name "Team Agent" \
  --executable /opt/team/bin/opencode --native-version 2.4.3 --protocol v2 \
  --config /opt/team/config/opencode.json --startup auto --allow-env TEAM_API_KEY
./scripts/dev provider start team-agent
```

## 프로젝트와 작업 경로

- **Project**는 등록한 작업 경로와 세션을 묶는 논리적 단위입니다. **Workspace**는 세션을 실제로 실행하는 경로입니다. Git Worktree도 Workspace로 등록할 수 있습니다. Worktree의 Git 공통 디렉터리가 같다고 확인되면 한 Project로 묶고, 별도 복제본과 Git 저장소가 아닌 폴더는 독립 Project로 유지합니다.
- **전체 프로젝트** 화면에서 실행 중인 세션과 응답이 필요한 세션을 열고, 사이드바에서 여러 프로젝트를 함께 펼칠 수 있습니다. 새 브라우저는 전체 프로젝트 화면에서 시작하고, 기존 브라우저는 마지막 세션 또는 프로젝트를 복원합니다. 전체 프로젝트로는 한 번의 조작으로 돌아갑니다.
- 등록된 경로의 위나 아래에 있는 폴더는 따로 등록할 수 없습니다. 같은 파일이 두 Project에 속하지 않게 하기 위해서이며, 한 저장소의 Worktree 루트끼리는 등록할 수 있습니다.
- 프로젝트에 실행 중인 작업이나 응답 대기 요청이 있으면 등록 해제를 차단하고 이유를 표시합니다. 해제해도 파일, Git 저장소, OpenCode 세션과 대화 이력을 보존합니다.
- Agent 협업의 기본 범위는 등록한 프로젝트입니다. 다른 프로젝트에 접근하거나 세션 맥락, 파일 참조 또는 결과를 넘기는 작업에는 사용자의 명시적 허락이 필요합니다.

## 작업 경로 도구

프로젝트에서 여러 Worktree를 등록했다면 도구 상단에서 경로를 바꿀 수 있습니다. 대화에서 열면 해당 세션의 경로가 먼저 선택됩니다.

- **파일**에서 폴더를 펼치거나 **파일 검색**에서 경로 또는 파일 내용으로 찾아 결과를 엽니다. 검색 범위는 선택한 Workspace입니다. 긴 파일은 앞부분을 표시하고 바이너리·크기 제한·심볼릭 링크는 목록에서 구분합니다. 앞부분만 불러온 파일은 읽기 전용으로 열리고 이유를 표시합니다.
- **Git 변경**에서 파일의 스테이징된 변경과 아직 스테이징하지 않은 변경을 각각 열어 diff를 확인합니다. Git 필터가 설정된 파일은 작업 트리의 실제 바이트를 기준으로 비교합니다. Pull·Push·Fetch는 사용자 전역 Git 설정만 따르고 저장소 자체 설정의 훅, SSH 명령, 인증 도우미는 실행하지 않습니다. 실행 가능한 `pre-push` 훅이 있는 저장소(Git LFS 등)의 Push는 거부하므로 터미널에서 `git push`를 실행하세요.
- **GitHub PR**과 **GitHub 이슈**는 선택한 경로의 GitHub origin을 사용합니다. 공개 저장소는 로그인 없이 조회하고 비공개 저장소는 해당 화면에서 호스트 GitHub CLI 로그인 사용을 선택해 조회합니다.

**터미널**에서 새 셸을 열면 선택한 Workspace에서 Daemon 사용자의 로그인 셸(`$SHELL`)이 대화형으로 시작됩니다. `$SHELL`을 실행할 수 없으면 초기화 파일을 읽지 않고 히스토리를 디스크에 쓰지 않는 Bash를 사용합니다. 파일 메뉴의 **이 폴더에서 터미널 열기**는 그 폴더에서 새 셸을 시작합니다. 브라우저 창을 닫거나 프로젝트를 이동해도 셸은 계속 실행됩니다. 같은 작업 경로에서 다시 열면 최근 256 KiB의 출력과 종료 코드를 확인할 수 있습니다. 보관 범위를 넘어간 출력은 화면에 표시합니다. 터미널은 로그인한 WSL 사용자 권한으로 명령을 실행합니다.

셸에서 `exit`를 입력하면 탭이 닫힙니다. 실행 중인 터미널의 닫기 버튼은 어떤 터미널을 끝내는지 확인한 뒤 닫고, 이미 끝난 터미널은 바로 닫습니다. Gateway를 재시작해 연결이 끊기면 터미널은 받은 위치부터 다시 연결하며, 여러 번 실패하면 **연결 끊김**과 **다시 연결** 버튼을 표시합니다. 0이 아닌 코드로 끝난 터미널은 종료 코드와 함께 남고 다시 시작하거나 닫을 수 있습니다. 터미널은 우측 도구에 두거나 하단에 도킹할 수 있습니다. Daemon을 업데이트하기 전에는 `./scripts/dev check-idle`로 진행 중인 작업·응답 대기·열린 터미널을 확인하세요. Gateway만 재시작할 때는 `make restart`를 사용합니다.

파일 목록이 길어지면 현재 보이는 행만 렌더링합니다. 펼친 하위 폴더와 선택한 파일은 스크롤 후에도 유지됩니다.

## 구조화된 응답과 작업 계획

대화에는 Agent가 생성한 표·차트·체크리스트·리뷰·입력 양식이 해당 호출과 함께 표시됩니다. 실패한 도구 단계와 오류로 끝난 응답은 사유를 함께 보여줍니다. 대화 상단의 **작업 계획**에서 계획을 직접 추가하거나 완료 처리할 수 있고, 다른 브라우저에서 먼저 수정했으면 새 버전을 확인한 뒤 저장합니다.

두 OpenCode 전용 프로필에 등록하는 `ez_surface` 도구는 모델이 구조화된 결과나 입력 양식을 대화에 보낼 때 사용합니다. 양식의 **보내기**는 해당 도구를 실행한 세션으로 답합니다. Gateway를 재시작한 뒤에도 대기 중인 양식에 답할 수 있습니다. Daemon이나 Provider가 재시작되어 원래 도구 호출이 끝난 양식은 읽기 전용으로 표시합니다. 일반 텍스트와 코드 블록은 Markdown으로 읽을 수 있습니다.

## 재시도, 실행 중 출력, 백그라운드 전환, 대화 압축

공식 배포 OpenCode 2.2.5와 2.4.3에서 Native가 알려 주는 실행 상태를 대화에 보여 줍니다.

- **다시 시도 예정.** 모델 요청이 요청 제한(429)이나 서버 오류로 실패해 Native가 다시 시도하려고 기다리면, 대화 아래에 몇 번째 시도인지와 남은 시간, 이유를 표시합니다. 시도가 시작되면 사라집니다.
- **실행 중인 명령의 출력.** 셸 도구가 도는 동안 그 카드에 출력의 끝부분(최근 2,048자)을 약 1초마다 갱신합니다. 명령이 끝나면 결과로 바뀝니다. 스트림이 끊기면 갱신을 멈추고 대화 기록의 결과를 보여 줍니다.
- **백그라운드로 전환.** 실행 중인 셸 도구 카드의 **백그라운드로 전환**을 누르면 Native가 그 명령을 백그라운드로 옮기고 실행을 이어 갑니다. 명령이 끝나면 결과로 세션이 한 번 더 실행됩니다. 백그라운드에서 도는 명령도 작업으로 보아, 끝날 때까지 `check-idle`·Daemon 교체와 그 Project의 등록 해제를 막고 Provider 중지·재시작 확인에 "명령 N개 실행 중"으로 나옵니다.
- **대화 압축.** 세션 메뉴와 탭 메뉴의 **대화 압축**은 확인을 받은 뒤 지금까지의 대화를 요약해 다음 요청부터 그 요약을 쓰게 합니다. 대화 기록은 그대로 남습니다. 실행 중이거나 이미 압축 중이면 이유와 함께 비활성화합니다. 진행·완료·실패(Native의 사유)를 대화 아래에 표시하고, 압축만 한 실행은 작업 완료 알림을 보내지 않습니다.
- **MCP 변경.** Provider가 MCP 서버의 상태나 리소스가 바뀌었다고 알리면 열려 있는 **확장** 탭의 목록을 다시 읽습니다.

다른 버전과 외부 관리 Provider에서는 대화 압축과 백그라운드 전환을 제공하지 않습니다. 재시도와 압축 표시는 Daemon의 메모리에만 있어 Daemon을 다시 시작하면 사라집니다.

## 세션 탭, 분할 보기, 서브에이전트

- 연 세션은 탭으로 남습니다. **분할 보기**에서는 패널마다 자기 탭 줄과 활성 탭을 가지며 한 세션은 한 패널에만 열립니다. 다른 패널에 이미 열린 세션을 열면 그 패널로 초점이 옮겨갑니다.
- Ctrl/⌘+클릭이나 가운데 클릭은 세션을 옆 분할에서 엽니다. 탭 메뉴와 명령 팔레트에서 탭을 반대 패널로 옮기거나 분할을 해제합니다. 분할을 해제해도 탭은 남습니다. 패널의 마지막 탭을 닫으면 분할이 끝나고, 모든 탭을 닫으면 전체 프로젝트 화면으로 돌아갑니다.
- 탭 줄은 화살표·Home·End·Delete로 조작합니다. 패널당 탭은 24개까지이며 넘으면 가장 오래 쓰지 않은 탭부터 닫습니다. 모바일은 분할 없이 한 화면에서 모든 탭을 보여줍니다.
- 서브에이전트 세션은 사이드바에서 메인 세션 아래에 접혀 있고 펼침 버튼으로 엽니다. 접힌 메인 세션은 실행 중인 서브에이전트 수와 응답이 필요한 요청을 대신 표시합니다. 대화 상단의 서브에이전트 목록에서 **메인**과 서브에이전트를 오가며, 서브에이전트는 메인 세션의 탭 안에서 열립니다.

## 메뉴와 대화 복사

- 사이드바의 세션·서브에이전트·프로젝트·작업 경로, 패널 탭, 파일, Git 변경, 터미널 탭, 전체 프로젝트 화면의 세션 카드와 응답 필요 행에서 우클릭, 터치 길게 누르기, Shift+F10으로 메뉴를 엽니다. 같은 항목이 각 행의 **…** 버튼에도 있습니다. 입력란·터미널·편집기 안과 Shift+우클릭은 브라우저 기본 메뉴를 사용합니다.
- 실행 중이거나 응답 대기 요청이 있는 세션의 이름 변경·분기·보관·삭제와 프로젝트 등록 해제는 이유와 함께 비활성화합니다. 삭제, 등록 해제, 변경 되돌리기는 확인을 받습니다.
- 메시지의 복사 버튼은 Markdown으로 복사합니다. 메시지 메뉴에서 텍스트로 복사, 도구 단계 포함해 복사, 질문과 함께 복사, 여기부터 끝까지 복사, 메시지 선택을 고릅니다. 선택 모드에서는 여러 메시지를 고르거나 Shift로 범위를 잡아 복사하거나 파일로 저장합니다.
- **대화 복사·내보내기**는 대화 상단과 세션·탭 메뉴에 있습니다. 대화 전체를 Markdown으로 복사하거나 Markdown·JSON 파일로 내보냅니다. 열려 있지 않은 세션도 내보낼 수 있습니다. 내보내기는 메시지 5,000개와 64 MiB까지 담고, 넘으면 최신 쪽을 남기고 생략을 표시합니다. 추론 내용은 내보내지 않습니다.

## 사용량

사이드바의 **사용량** 화면은 Daemon이 기록한 사용량 원장을 읽습니다. 기간(오늘·7일·30일·90일·직접 지정), 프로젝트, 분류(프로젝트·모델·Provider·Workspace), 지표(전체·입력·출력·캐시·비용)를 고르면 요약 타일, 기간별 누적 막대 차트, 모델 구성, 프로젝트 비중과 세션별 표가 함께 바뀝니다.

- 세션별 표는 턴, 입력, 출력, 추론, 캐시 읽기·쓰기, 합계, 비용, 컨텍스트, 최근 활동을 보여주고 정렬·검색·CSV 내보내기를 지원합니다. 서브에이전트는 상위 세션 아래에 붙고 상위 행에 합산됩니다. 행을 누르면 세션이 열립니다.
- 분기한 세션은 분기 이후의 응답만 셉니다. Native에서 삭제된 세션의 기록은 **삭제된 세션**으로 남습니다.
- 비용은 Provider가 보고한 값만 표시합니다. 비용 보고가 없는 응답은 **가격 미보고**로 구분합니다.
- 우측 도구의 **사용량** 탭은 7일 합계, 현재 세션의 구성·캐시 적중률·컨텍스트 사용, Daemon·Provider 부하를 보여줍니다.

## 진단

사이드바의 **진단** 화면(명령 팔레트의 **진단 열기**)은 Daemon 상태, Provider별 수명주기·상태 확인·최근 10분의 자동 재시작과 다음 재시작 시각, 진행 중인 작업 수, 최근 문제, 이전 실행의 비정상 종료 기록을 보여 주고 열려 있는 동안 5초마다 갱신합니다. 최근 문제에는 Provider 종료와 재시작, Native 요청 실패, 확인하지 못한 프롬프트 전달, 막힌 대기열 항목, 체크포인트 실패, 사용량을 읽지 못한 세션, 내보내기 실패가 이유와 함께 나옵니다. 같은 사건은 `daemon.log`에 `event` 키가 있는 JSON 줄로도 남습니다.

진단 화면과 진단 묶음은 ez-code가 만든 문장, 코드, HTTP 상태, ID와 개수만 씁니다. Native 오류 본문, Provider 출력, Git 오류 문구, 프롬프트와 세션 제목처럼 바깥에서 온 텍스트는 넣지 않습니다. 그런 내용이 필요하면 Provider 관리 화면의 오류와 로그를 봅니다.

### 사용량 내보내기 (실험)

진단 화면에서 켜면, 켠 뒤에 끝난 실행을 OpenTelemetry span으로 지정한 수신기(OTLP/HTTP JSON, 예: `http://127.0.0.1:4318`)에 보냅니다. 기본으로 꺼져 있습니다. 프롬프트와 응답 내용, 도구 입력·출력·오류 문구, 세션 제목, 파일 경로는 보내지 않습니다. span은 OpenTelemetry GenAI 시맨틱 규약 v0.1.0을 따르고, 사용자 질문 하나(턴)가 trace 하나입니다.

- **턴** (`invoke_agent <에이전트>`, 종류 INTERNAL, trace의 뿌리): 첫 응답의 시작부터 마지막 응답의 끝까지. 속성은 `gen_ai.operation.name`(`invoke_agent`), `gen_ai.conversation.id`(Native 세션 ID)와, 턴의 모든 응답이 같은 에이전트를 적었을 때만 `gen_ai.agent.name`입니다(그렇지 않으면 이름이 `invoke_agent`). 턴의 응답이 모두 끝나고 30초 동안 새로 끝난 응답이 없을 때 한 번 보냅니다.
- **응답** (`chat <모델>`, 종류 CLIENT, 턴의 자식): 완료된 응답마다. 속성은 `gen_ai.operation.name`, `gen_ai.provider.name`, `gen_ai.request.model`, `gen_ai.conversation.id`, `gen_ai.usage.input_tokens`(캐시 포함), `gen_ai.usage.output_tokens`(추론 포함), `gen_ai.request.stream`(항상 참)과 0이 아닐 때의 추론·캐시 읽기·캐시 쓰기 토큰뿐입니다.
- **도구 호출** (`execute_tool <도구>`, 종류 INTERNAL, 턴의 자식): Daemon이 호출을 처음 본 때부터 끝난 때까지, 턴을 보낸 뒤에 보냅니다. 속성은 `gen_ai.operation.name`(`execute_tool`), `gen_ai.tool.name`, `gen_ai.tool.call.id`(Native가 알려 준 호출 ID)이고, 실패한 호출은 상태 ERROR와 `error.type`(`tool_error`)을 더합니다.

span ID는 세션과 메시지·호출 ID에서 만들어 같은 span을 다시 보내도 ID가 같습니다. 각 span은 한 번만 보내며 Daemon을 다시 시작해도 다시 보내지 않습니다. 턴을 보낸 뒤 같은 턴에 응답이 더 생기면(OpenCode 2.4.3에서 하위 에이전트의 결과가 실행을 한 번 더 시작할 때) 그 응답과 도구 호출은 이미 보낸 턴 아래에 들어가고 턴은 다시 보내지 않습니다.

- 인증 헤더는 최대 8개까지 지정합니다. 값은 `<인스턴스 루트>/telemetry.json`(소유자만 읽기)에만 저장되고 내보내기 설정 칸에는 이름만 나옵니다. 진단 응답·진단 묶음·로그에는 주소와 헤더 이름 없이 주소를 정했는지와 헤더 개수만 들어갑니다. 주소의 호스트·포트·스킴을 바꾸면 저장된 값을 다시 입력해야 합니다. 주소에는 사용자 정보, 쿼리, `#`을 넣을 수 없습니다.
- 수신기가 잠시 받을 수 없다고 답하거나(408·429·502·503·504) 연결되지 않으면 1초부터 두 배씩 최대 5분 간격으로 다시 보내고 `Retry-After`를 따릅니다. 그 밖의 거절은 다시 보내지 않습니다. 리디렉션은 따르지 않습니다. 실패는 진단 화면에 ez-code의 문장으로 나오며 수신기가 보낸 문구는 옮기지 않습니다.
- 프록시는 Daemon 환경의 `HTTP_PROXY`·`HTTPS_PROXY`·`NO_PROXY`를 따릅니다.

## 알림

설정의 **푸시 알림 (이 기기)**을 켜면 ez-code 화면을 닫아 두어도 그 브라우저로 알림이 옵니다. 기본으로 꺼져 있고 켠 브라우저에만 보냅니다.

- 알림 종류는 **응답 필요**(권한 승인·질문), **작업 완료**, **작업 실패**, **Provider 중단**(예기치 않게 끝난 Provider를 10분 안에 5번 다시 시작해도 계속 끝나 자동 재시작을 멈춘 때)이며 기기마다 고릅니다. 기기 이름을 바꾸거나 등록을 지울 수 있고 **시험 알림 보내기**로 확인합니다. 하위 에이전트 세션의 실행과 사용자가 중단한 실행은 알리지 않습니다. 알림을 누르면 그 세션이 열립니다(Provider 중단은 ez-code를 엽니다).
- HTTPS(Tailscale 주소)나 이 컴퓨터의 `localhost` 주소에서만 켤 수 있습니다. iPhone·iPad에서는 Safari의 **홈 화면에 추가**로 설치한 앱에서 켭니다.
- Daemon이 브라우저의 푸시 서비스(Google, Mozilla, Apple 등)로 그 브라우저만 풀 수 있게 암호화한 알림을 보냅니다(RFC 8291, VAPID). 푸시 서비스는 내용을 읽지 못하고 크기·보관 시간·긴급도만 봅니다. 알림 내용에는 세션 제목과 요청 제목이 들어갑니다.
- 서명 키는 `<인스턴스 루트>/push.json`(소유자만 읽기)에, 등록한 브라우저는 `projects.sqlite`에 둡니다. 진단에는 기기 수, 보낸·실패한 수와 마지막 실패만 나오고 주소·키·기기 이름은 나오지 않습니다.
- 연락처(선택)는 푸시 서비스가 보낸 쪽에 연락할 때 쓰는 `mailto:` 또는 `https:` 주소이며 기본으로 비어 있습니다. Safari·iOS의 푸시 서비스는 연락처가 없거나 형식이 맞지 않으면 거절할 수 있습니다.
- 푸시 서비스가 구독이 끝났다고 답하면(404·410) 그 기기를 지웁니다. 바쁘다고 답하거나(429·5xx) 연결되지 않으면 두 번 더 보내고 `Retry-After`를 1분까지 따릅니다. 리디렉션은 따르지 않습니다.
- 같은 요청은 Daemon을 다시 시작해도 한 번만 알립니다(보내지 못했어도 다시 보내지 않습니다). Daemon이 꺼져 있던 동안 시작한 실행의 종료는 알리지 않습니다.
- 켤 때 나오는 알림 권한 요청에 1분 동안 답하지 않으면 켜기를 멈추고 이유를 보여 줍니다. 이 기기의 등록이 Daemon에서 없어졌으면(다른 기기에서 지움, 푸시 서비스의 구독 종료, 롤백 복원) 설정을 열 때 꺼졌다고 알려 주며 다시 켜야 합니다.
- 화면이 백그라운드 탭일 때 쓰던 **데스크톱 알림**도 그대로입니다. 등록된 서비스 워커로 보여 주므로 같은 일에 대한 푸시 알림과 하나로 합쳐지고, 누르면 그 세션이 열립니다. 서비스 워커가 없으면 브라우저 기본 알림으로 보이며, Android Chrome처럼 그것을 막는 브라우저에서는 보이지 않습니다.

## 예약 실행

사이드바의 **예약** 화면(명령 팔레트의 **예약 열기**)에서 정한 시각에 세션으로 보낼 프롬프트를 예약합니다. 세션 메뉴의 **예약 만들기**는 그 세션을 대상으로 한 예약을 바로 엽니다. Daemon이 예약을 소유하므로 브라우저를 닫아 두어도 실행됩니다.

- 대상은 **기존 세션** 하나이거나, 실행할 때마다 고른 작업 경로에 **새 세션**을 엽니다. 새 세션의 Provider·모델·Agent 모드는 실행 중인 Provider가 알려 준 것만 고를 수 있고, 이름을 비워 두면 메시지 첫 줄이 세션 이름이 됩니다.
- 반복은 **한 번**(날짜와 시각), **매일**, **평일**(월~금), **매주**(요일을 하나 이상)입니다. 시각은 Daemon이 실행되는 컴퓨터의 시간대 기준이며 화면 위쪽에 그 시간대가 나옵니다. 목록의 다음 실행 시각은 이 브라우저의 시간으로 보이고, 두 시간대가 다르면 Daemon 시간을 함께 보여 줍니다. 서머타임으로 시각이 없어지거나 두 번 생기는 날에도 하루 한 번만 실행합니다.
- 실행 시각이 되면 프롬프트를 그 세션의 **대기열**에 넣습니다. 그다음은 직접 대기열에 넣은 프롬프트와 같습니다. 세션이 실행 중이거나 응답을 기다리는 요청이 있으면 끝난 뒤에 보내고, 보내기 전에 체크포인트와 전송 기록을 남깁니다. 같은 실행 시각은 Daemon을 다시 시작해도 한 번만 대기열에 들어갑니다.
- 목록에는 마지막 결과가 **실행 대기열에 넣음**, **연기됨**, **놓침**, **실패**와 이유로 나옵니다. **지금 실행**은 다음 실행 시각을 바꾸지 않고 한 번 더 대기열에 넣습니다. 켜기·끄기, 편집, 삭제(확인을 받음)도 목록에서 합니다.
- Daemon이 꺼져 있는 동안 지난 실행 시각은 Daemon이 켜질 때 2분 넘게 지났으면 실행하지 않고 **놓침**으로 남긴 뒤 다음 실행 시각으로 넘어갑니다(한 번 예약은 꺼짐). Daemon 업데이트가 진행 중이면 실행을 **연기됨**으로 두었다가 업데이트가 끝나면 실행합니다(업데이트로 Daemon이 바뀌는 동안 지난 시각도 위의 2분 규칙을 따릅니다). Provider가 시작 중이거나 세션 목록을 아직 읽지 못했으면 기다리되 10분이 지나면 그 회차를 놓침으로 남깁니다. Provider가 중지돼 있거나 대기열이 가득 차면(세션당 32개, 전체 512개) 그 회차는 **실패**입니다.
- 대상 세션이 삭제됐거나, 작업 경로나 Provider의 등록이 해제됐으면 예약을 끄고 이유를 남깁니다. 예약이 남아 있는 프로젝트와 작업 경로는 등록을 해제할 수 없으며, 예약을 지운 뒤 해제합니다.
- 예약은 64개, 메시지는 48,000바이트, 이름은 240자까지입니다. 예약은 `projects.sqlite`의 새 표에 저장되며 v0.7.1로 되돌리면 실행되지 않고, 다시 올리면 그대로 남아 있습니다(그동안 지난 시각은 놓침). 진단에는 `schedule.fired`·`schedule.missed`·`schedule.failed` 사건이 예약 ID와 함께 남고 프롬프트 내용은 들어가지 않습니다.

## A2A (실험적, 읽기 전용)

다른 Agent가 [A2A 프로토콜 v1.0.1](https://github.com/a2aproject/A2A/tree/v1.0.1)의 JSON-RPC로 한 Project의 세션 상태를 조회할 수 있습니다. 기본으로 꺼져 있고, Project마다 운영 명령으로만 켭니다(화면에서는 켤 수 없습니다). A2A 표준에는 읽기 전용 프로필이 없어 엄밀한 준수는 아닙니다.

```sh
./scripts/dev a2a enable <Project ID>    # 켜거나 토큰을 새로 발급하고 토큰과 주소를 한 번 출력
./scripts/dev a2a disable <Project ID>   # 끄기, 토큰이 바로 무효가 됨
./scripts/dev a2a status                 # 켜진 Project의 ID, 이름, 켠 시각(토큰은 보여 주지 않음)
```

- 토큰은 켤 때 **한 번만** 출력합니다. Daemon은 SHA-256 값만 `projects.sqlite`에 저장하므로 다시 볼 수 없고, 잃어버리면 `enable`을 다시 실행해 새로 받습니다(이전 토큰은 그 즉시 무효). 토큰은 로그, 진단, 화면 상태에 남지 않습니다.
- 클라이언트는 `Authorization: Bearer <토큰>`과 `A2A-Version: 1.0`을 보냅니다. Agent Card는 `/a2a/<Project ID>/.well-known/agent-card.json`, JSON-RPC 주소는 `/a2a/<Project ID>`입니다. 한 호스트가 여러 Project를 제공하므로 Card는 도메인 루트(`/.well-known/agent-card.json`)가 아니라 Project 경로 아래에 있습니다. Card도 토큰이 있어야 읽을 수 있습니다(공식 Python SDK 1.4.1은 Card를 읽을 때 인증 헤더를 스스로 붙이지 않으므로 `resolver_http_kwargs`로 넘깁니다).
- 주소는 `localhost` 포트와, 설정했다면 Tailscale 주소입니다. Tailscale로 접속하는 클라이언트도 화면과 같이 소유자 계정이어야 합니다. 다른 사이트의 브라우저 페이지(다른 `Origin`)는 거절합니다. 토큰이 틀리거나, 다른 Project의 토큰이거나, 꺼졌거나 없는 Project이면 모두 같은 401을 받고, 한 Project 경로에서 1분에 20번을 넘게 실패하면 그 분이 끝날 때까지 실패한 요청은 429를 받습니다. 올바른 토큰은 그동안에도 통과합니다.
- 제공하는 것: `ListTasks`(상태·`contextId`·시각 필터와 페이지)와 `GetTask`. 그 Project에 등록된 모든 작업 경로(Worktree 포함)의 세션이 Task 하나씩이며 세션 키, 상태(실행 중 `WORKING`, 응답 필요 `INPUT_REQUIRED`, 실패 `FAILED`, 중단 `CANCELED`, 그 밖 `COMPLETED`), 마지막 변경 시각, 세션 제목, Provider ID만 담습니다. 보관한 세션은 빠집니다.
- 제공하지 않는 것: 메시지와 프롬프트 본문, 파일, 경로, 대화 이력, 산출물(artifact), 메시지 보내기(`SendMessage`)·취소, 스트리밍과 구독, 푸시 알림 설정. 이 요청에는 A2A 오류(지원하지 않는 작업)로 답합니다.
- A2A 조회는 읽기만 하므로 Daemon 활동으로 기록되지 않습니다. 업데이트 뒤 A2A 클라이언트가 조회해도 이전 버전으로의 롤백을 막지 않고, Daemon을 교체하는 동안에도 교체 직전까지 답합니다. 토큰을 켜고 끄는 명령은 설정을 바꾸므로 활동으로 기록됩니다.

## 확장 관리

우측 도구의 **확장** 탭에서 선택한 Provider의 MCP 서버·스킬·에이전트·명령·플러그인을 확인합니다. 변경은 그 Provider를 쓰는 모든 프로젝트에 적용됩니다.

- ez-code가 프로필과 설정을 소유한 Provider에서만 편집할 수 있습니다. 외부 관리 Provider와 사용자가 지정한 설정 파일은 읽기 전용입니다. 사용자의 OpenCode 프로필은 변경하지 않습니다.
- **MCP 서버**는 로컬 명령 또는 원격 URL로 추가·편집·삭제하고 켜고 끕니다. 변경은 Provider를 재시작하지 않고 적용합니다. 실행 중이거나 응답 대기 중인 세션이 있으면 영향받는 세션을 보여주고 확인을 받습니다. 환경 변수와 헤더 값은 마스킹해서 표시하며 편집할 때 비워 두면 기존 값을 유지합니다.
- **도구 목록**과 저장 전 **연결 테스트**는 요청할 때 Daemon이 MCP 서버에 직접 연결해 조회합니다. 인증이 필요한 원격 서버와 OAuth 서버는 조회하지 않습니다.
- **스킬**은 관리 디렉터리에서 추가·편집·삭제하고 `SKILL.md` 전체를 붙여 넣어 가져올 수 있습니다. 기본 제공 스킬과 다른 출처의 스킬은 보기만 가능합니다.

## 세션 간 협업

대화 상단의 **협업**에서 Git 변경 리뷰, 같은 질문 비교, 세션 이어가기, 워크트리 병렬 작업을 선택합니다. 대상 OpenCode와 모델을 고르면 같은 Project에 새 Native 세션이 열립니다. 워크트리 병렬 작업은 지정한 이름의 브랜치와 등록된 작업 경로를 새로 만듭니다.

Git 변경 리뷰를 새로 시작하면 Daemon이 선택한 Workspace의 Git diff를 전달하고, Native 세션에서 모든 도구 실행을 차단합니다. 각 요청은 최대 32개 경로와 약 96 KiB를 포함하며 생략한 부분을 표시합니다. 리뷰 세션은 **읽기 전용 리뷰**로 표시됩니다. 이전 버전에서 만든 일반 세션의 권한은 기존 설정을 따릅니다. 같은 질문 비교는 마지막 사용자 질문을 사용하고, 세션 이어가기는 최근 대화 일부를 새 세션의 입력 초안으로 준비합니다. 직접 지시를 입력하면 그 지시가 전달됩니다. 데스크톱에서는 리뷰와 비교 결과를 원래 대화 옆에서 볼 수 있습니다.

v0.6.1에서 이름을 지정해 만든 Worktree의 원본 브랜치가 잘못 기록된 경우, `./scripts/dev worktree-repair <원본 Workspace ID> <Worktree ID>`로 후보를 확인합니다. 생성 당시 원본 브랜치가 맞으면 같은 명령에 `--confirm-ref refs/heads/main`처럼 전체 ref를 지정합니다. 등록 정보를 고친 뒤 변경 미리보기를 다시 열어 적용합니다.

## 소스에서 빌드해 실행

검증 환경은 Ubuntu 26.04.1 WSL2 x86_64, Go 1.27.5, Node 24.18.0, pnpm 9.15.9, Git 2.53, Python 3.14입니다. 빌드에는 Python 3.12 이상, C 컴파일러, curl, make가 필요합니다. 휴대폰 접속을 추가할 때는 개인 Tailscale 노드와 MagicDNS HTTPS 인증서 접근 권한이 필요합니다.

```sh
make setup
make start
./scripts/dev status
```

새 개발 인스턴스에서 `make setup`은 OpenCode 2.2.5와 2.4.3을 준비합니다. 2.4.3만 사용하려면 `make setup PROVIDERS=v2`를 실행합니다. 기존 인스턴스에서 `make setup`을 다시 실행하면 등록된 Provider 구성을 유지합니다.

- 새 인스턴스는 **localhost**에서 시작합니다. 휴대폰 접속을 추가하려면 WSL에서 `./scripts/dev access tailscale`을 실행하세요. `./scripts/dev access local`로 PC 전용 접속으로 돌아갑니다. 두 명령은 실행 중인 Gateway에만 적용하며 PC 포트와 진행 중인 Agent 작업을 보존합니다.
- **휴대폰**에서 PC와 같은 사용자 계정으로 Tailscale을 연결하고 `status`에 표시된 HTTPS 주소를 엽니다. Gateway가 실제 TCP 상대에 대해 tailscaled의 WhoIs를 호출하고 최초 등록한 노드 소유자의 로그인명과 일치하는 요청을 허용합니다. 해당 포트로 연결할 수 있는 tailnet 접근 정책이 필요합니다.
- **PC**에서 출력된 localhost 주소를 엽니다. 처음 연결하는 브라우저는 `./scripts/dev pair`로 발급한 코드를 10분 안에 한 번 입력합니다. 틀린 코드가 20번 들어오면 그 코드를 폐기하므로 새로 발급합니다. **설정 → 로컬 브라우저 연결**에서 현재 PC 브라우저를 로그아웃하거나 선택한 브라우저의 연결만 해제할 수 있습니다. 다른 브라우저의 로그인은 Gateway 재시작 후에도 유지됩니다. 이전 버전에서 페어링한 브라우저들은 공유 연결 하나로 표시됩니다. 각 브라우저를 개별 관리하려면 새로 페어링하세요. 이전 인증 방식을 쓰는 Gateway 버전으로 되돌리면 PC 브라우저는 다시 페어링해야 합니다.
- 사이드바의 **프로젝트 등록(+)**에서 WSL 폴더를 등록하거나 GitHub 저장소를 복제합니다. 공개 저장소는 로그인 없이 사용할 수 있습니다. 비공개 저장소는 체크박스로 이번 복제에 호스트의 GitHub CLI 자격 증명 사용을 선택합니다.
- 같은 등록 화면에서 **새 폴더**를 만들 수 있습니다. **Native 가져오기**에서는 전용 Provider의 프로젝트·세션을 미리 보고 선택한 항목을 연결합니다. 새로 가져온 작업 경로에서는 선택한 세션과 이후 앱에서 만든 세션을 표시합니다. 이미 전체 세션을 표시하던 작업 경로는 기존 표시 범위를 유지합니다. 이동했거나 실제 경로를 확인할 수 없는 폴더는 선택할 수 없습니다.
- **프로젝트 설정**에서 이름, 즐겨찾기, 표시 순서, 세션을 만들 때 쓸 기본 Provider·모델·Agent 모드를 지정합니다. 같은 Git 공통 디렉터리를 사용하는 Worktree는 작업 경로로 추가·해제할 수 있습니다. 한 경로를 해제해도 해당 폴더와 Native 이력은 남습니다. 기본 Provider가 정지됐거나 모델이 바뀌면 새 세션에서 사용할 항목을 직접 선택하세요.
- GitHub 탭에서 호스트의 GitHub CLI 로그인을 선택하면 저장소를 검색해 복제 대상을 고를 수 있습니다.
- 프로젝트·상태 필터와 검색은 함께 적용됩니다. 세션 목록 보기에서 프로젝트별·상태별로 전환합니다.
- **새 세션**을 누르면 바로 입력할 수 있는 초안 화면이 열립니다. 첫 프롬프트를 보내기 전에 프로젝트, 작업 경로(Workspace), Provider, 모델, Agent 모드를 고릅니다. 데모 모델 응답 중 **중단**을 누르거나, 다른 Provider의 세션으로 이동할 수 있습니다. 모바일에서는 하단 내비게이션의 **세션**으로 세션 목록을 엽니다.
- **명령 팔레트**(`Ctrl+K` 또는 `⌘K`)에서 프로젝트·세션·작업과 이전 대화를 검색합니다. 서로 다른 프로젝트의 세션을 탭으로 열고 **분할 보기**에서 두 대화를 함께 볼 수 있습니다. 각 대화의 입력 초안과 열어 둔 탭은 브라우저에 저장됩니다.
- **응답 필요**에서 프로젝트와 세션을 확인한 후 권한을 승인·거절하거나 질문에 답합니다. **항상 허용**은 저장될 범위를 보여주는 확인 단계를 거칩니다. 응답 확인 중 연결이 끊기면 Native 요청 상태를 다시 조회합니다.
- **설정 → Provider**에서 각 Provider를 시작·재시작·종료할 수 있습니다. 한쪽만 사용하려면 다른 쪽을 종료하세요. 실행 중인 작업이나 승인·질문 대기가 있으면 해당 프로젝트와 세션을 확인한 뒤 진행합니다. 종료 선택은 Daemon을 다시 시작한 후에도 유지됩니다.
- 모든 Provider를 종료해도 프로젝트와 기존 세션 요약을 탐색할 수 있습니다. 오프라인 목록에 마지막 관측 시각이 표시됩니다. 대화 이력을 다시 읽거나 메시지를 보내려면 해당 Provider를 시작하세요. 기존 세션의 모델·모드가 변경된 경우 현재 선택 가능한 모델·모드로 새 세션을 만들 수 있습니다.

| 명령 | 동작 |
|---|---|
| `make restart` | Gateway만 다시 시작 |
| `./scripts/dev provider list` | Provider ID, 상태 및 관측 결과 확인 |
| `./scripts/dev provider start provider-v2` | 지정한 Provider 시작. 같은 형식으로 `restart`, `stop` 지원 |
| `make stop` | Gateway 종료. 진행 중인 작업은 Daemon에서 계속 실행 |
| `./scripts/dev stop-daemon` | Daemon과 해당 프로세스가 시작한 Provider 종료 |
| `make stop-all` | Gateway, Daemon, 개발 Provider 종료 |
| `make build` | Go 실행 파일, TypeScript 검사, Vite 정적 번들 생성 |
| `make test` | Go race 테스트와 Vitest 실행 |
| `./scripts/check-dev-providers.py` | 전용 시험 인스턴스에서 실행 파일·열린 DB·로그·Workspace를 점검하고 임시 세션 CRUD 및 목록 격리 확인. 운영 기본 루트에서는 실행을 거부 |
| `make smoke` | 단독·동시 실행, 시작 실패 복구, Gateway 강제 종료 및 브라우저 조작을 전용 인스턴스에서 검증 |

Playwright Chromium이 설치돼 있지 않으면 `pnpm -C web exec playwright install chromium`으로 사용자 브라우저 캐시에 설치합니다. `experience` 묶음은 입력 보존 시나리오를 WebKit에서도 실행하므로 `pnpm -C web exec playwright install webkit`이 필요합니다. WebKit을 설치할 수 없는 개발 환경에서는 `EZ_SKIP_WEBKIT=1`로 그 실행만 건너뜁니다(CI는 항상 실행). 스모크 테스트는 데모 세션을 만들고 임시 Gateway와 Daemon의 재시작, 실제 GitHub 복제와 프로젝트 필터를 검증한 뒤 임시 인스턴스를 정리합니다. 운영 인스턴스의 버전 교체에는 아래 로컬 릴리스 절차를 사용합니다.

등록 목록은 전용 루트의 projects.sqlite, 복제본은 projects/소유자/저장소에 저장합니다. 기존 데모 세션은 demo 프로젝트에서 확인할 수 있습니다.

실행 중에 `./scripts/dev sample-projects`를 호출하면 전용 테스트 폴더에 demo, demo-client, demo-notes 세 프로젝트를 등록합니다. 이 명령은 기존 소스 파일을 유지하며 등록을 해제한 샘플은 다음 앱 시작 때 자동으로 추가되지 않습니다.

## 구성

브라우저 → Gateway → 사용자 전용 Unix 소켓 → Daemon → Native Provider 순서로 연결됩니다. 운영 인스턴스는 호스트와 OS 사용자마다 Daemon 하나를 사용하며, 각 Provider의 Native serve 하나가 여러 등록 Workspace의 요청을 처리합니다. Daemon이 인증, 프로세스, 원본 이벤트 구독, 세션 상태와 실행 수명을 관리합니다. Gateway는 정적 번들과 HTTP/SSE 프록시를 제공하며 화면 리소스는 로컬 번들에서 가져옵니다.

데스크톱·모바일 UI는 선택한 세션의 상세 이벤트와 모든 세션의 요약을 구독합니다. 세션 상태 Surface는 A2UI 1.0의 Text와 데이터 바인딩을 사용합니다. Daemon은 A2UI Surface의 소유 범위와 수명을 관리하며, 데이터와 Action을 해당 Project, Workspace, 세션의 소유 범위 안에서 처리합니다.

- 실행 파일과 설치 영수증은 `~/.local/share/ez-code-dev/runtimes/`, 전용 HOME·XDG·임시 경로는 `profiles/`, 데모 Git 저장소는 `test-workspaces/demo/`에 있습니다. 기존 OpenCode 바이너리, 프로필, 인증 파일은 개발 스택에서 사용하지 않습니다.
- `providers.json`에 Provider ID, 표시 이름, 버전, 프로토콜, 실행 파일과 프로필 경로를 저장합니다. 각 요청은 선택한 등록 경로를 사용하며 두 프로필은 별도의 OpenCode DB를 사용합니다. 이 구조는 사용자 계정 내 저장 경로 격리입니다.
- 다른 모델 구성을 사용하려면 해당 항목의 `nativeConfig`에 전용 프로필의 `config/` 아래 파일명을 지정하고 그 Provider를 재시작합니다. 파일은 해당 OpenCode 버전의 Native 설정 형식을 사용합니다. 앱은 V1의 연결된 모델과 V2의 활성 모델, 사용 가능한 기본 Agent 모드를 읽습니다. 설정·인증 파일은 전용 프로필에서 직접 관리합니다.
- 화면이나 API로 지정하는 `nativeConfig`는 그 Provider 프로필의 `config/` 안에 있는 파일이거나, 인스턴스 폴더 밖에 있는 `.json`·`.jsonc` 일반 파일의 절대 경로여야 합니다. 심볼릭 링크와 그 밖의 파일은 거부합니다. `scripts/setup-dev-providers.py --config`로 이미 등록한 경로는 그대로 사용합니다.
- Daemon과 Native 서버는 `scripts/dev`를 실행한 셸의 umask로 작업 트리의 파일을 만듭니다. 인스턴스 루트(`0700`)와 그 안의 DB·소켓·로그는 umask와 무관하게 소유자 전용입니다. 다른 값을 쓰려면 `EZ_CODE_USER_UMASK`(8진수, 예: `027`)를 지정합니다. `EZ_CODE_INSTANCE_ROOT`는 절대 경로여야 하며 상대 경로는 시작을 거부합니다.
- Provider API와 로컬 모델은 loopback에 바인딩합니다. 브라우저용 HTTPS 포트는 `tailscale0`의 Tailscale 주소에서만 수신하고, 그 인터페이스에 주소가 없으면 켜져 있는 다른 인터페이스의 Tailscale 주소(100.64.0.0/10, fd7a:115c:a1e0::/48)에서 수신합니다. 그 밖의 주소에는 바인딩하지 않습니다. TLS 인증서는 tailscaled의 로컬 API를 통해 메모리에서 사용합니다. 포트·주소 재사용 정보는 `access.json`에 있습니다. Tailscale Serve나 Funnel 등록, sudo, 시스템 서비스 설치는 필요하지 않습니다.
- Native SSE 텍스트와 완료된 REST 기록을 결합합니다. Daemon은 최대 512개 이벤트를 재생하며 누락 범위를 넘으면 새 스냅샷을 제공합니다. 대화 패널은 최근 기록부터 표시하며 **이전 메시지 불러오기**로 과거 대화를 조회합니다. 세션 이력은 OpenCode가 보관하고, Daemon 재기동 시 Native API에서 다시 조회합니다.

실행 상태와 이후 범위는 [로드맵](ROADMAP.md)에 기록합니다. 버전별 API 계약의 근거는 [OpenCode V1 스키마](https://github.com/anomalyco/opencode/blob/v1.19.6/packages/sdk/openapi.json), [V2 스키마](https://github.com/anomalyco/opencode/blob/v2.4.3/packages/protocol/openapi.json), [A2UI 규격](https://github.com/a2ui-project/a2ui/tree/main/specification/v1_0)입니다.

## 성능과 복구 시험

`make perf-native`는 전용 프로필의 두 실제 OpenCode와 로컬 결정적 모델을 사용해 세션 100개, 표시할 메시지 1만 개와 파일 1,100개에서 측정합니다. `make perf-soak`는 두 모델 스트림이 동시에 열린 시점부터 1시간 동안 실행하며 Native 이벤트 연결과 Gateway를 중단하고 복구합니다. 결과는 명령이 출력한 사용자 캐시의 전용 디렉터리에 저장합니다. 기존 세션을 그대로 두고 실행할 수 있습니다. `make perf-stream`은 두 실제 Provider의 128KiB 한글 응답과 Gateway 재접속 후 본문 복구를 검증합니다. `scripts/test-stack recovery`는 두 실제 Provider를 각각 강제 종료하고 한 Provider를 멈춰 세운 뒤, Daemon을 강제 종료해 자동 재시작, 남은 프로세스 정리와 감시의 재시작을 확인합니다(`scripts/self-recovery-test.py`).

## 로컬 릴리스 설치와 업데이트

실행 파일과 정적 웹 번들은 Git 커밋 단위로 묶습니다. `manifest.json`에는 버전, 커밋·트리 ID, IPC 버전과 지원 기능, 파일별 SHA-256이 들어갑니다. 실행할 때는 Go Gateway가 웹 자산을 직접 제공합니다. 프런트엔드와 Go 라이브러리의 라이선스 고지는 번들의 `web/`에 포함됩니다.

**이전 버전에서 업데이트할 때**는 새 압축 파일을 푼 디렉터리에서 현재 운영 중인 인스턴스를 지정합니다. Daemon을 교체하기 전에 활성 작업이 끝났는지 확인합니다. 기본 경로에서 v0.8.1로 올린다면 다음과 같습니다.

```sh
export EZ_CODE_INSTANCE_ROOT="$HOME/.local/share/ez-code-dev"
./scripts/dev release stage ./app
./scripts/dev check-idle
./scripts/dev release activate daemon v0.8.1
./scripts/dev release activate gateway v0.8.1
./scripts/dev release status
```

Gateway만 교체할 때는 활성 터미널이나 Agent 작업이 계속 진행됩니다. Daemon 교체는 접수를 잠그고 Native 실행·백그라운드 Job·대기 요청·PTY·워크플로를 확인한 뒤 SQLite를 백업합니다. 이전 버전으로 두 역할을 되돌릴 때는 Gateway를 먼저 롤백합니다.

```sh
./scripts/dev release rollback gateway
./scripts/dev check-idle
./scripts/dev release rollback daemon
```

`./scripts/dev release status`의 `rollbackAvailable`은 지금 되돌릴 수 있는지를 나타냅니다. 이전 릴리스 디렉터리를 지웠거나, Daemon 롤백에 필요한 백업이 없거나, 업데이트 뒤 새 활동이 기록됐다면 `false`가 되고 `rollbackBlocked`에 이유가 나옵니다. 지운 릴리스는 해당 아카이브를 다시 받아 `release stage`로 올리면 됩니다. Daemon을 교체할 때마다 만드는 레지스트리 백업(`release-backups/`)은 현재 롤백 영수증이 가리키는 한 개와 그 밖의 최근 3개만 남기고 교체가 끝난 뒤 지웁니다.

**릴리스 만들기.** `main`의 CI가 통과한 커밋에 `v<버전>` 태그를 푸시하면 `.github/workflows/release.yml`이 깨끗한 러너에서 아카이브를 빌드하고, 빌드 출처 증명을 기록한 뒤 `release-notes/v<버전>.md`를 본문으로 GitHub 릴리스를 게시합니다. 태그의 커밋이 `main`에 없거나, 그 커밋의 CI가 통과하지 않았거나, `web/package.json`의 버전이 태그와 다르면 게시하지 않습니다. 같은 워크플로를 수동 실행하면 게시 없이 아카이브만 만들어 실행 결과에 첨부합니다. 받은 아카이브는 다음처럼 확인합니다.

```sh
sha256sum -c SHA256SUMS
gh attestation verify ez-code-v<버전>-linux-amd64.tar.gz --repo jihoon22-lee/ez-code
```

`SHA256SUMS`는 아카이브와 같은 곳에서 받으므로 전송 중 손상만 걸러냅니다. 이 저장소의 워크플로가 어느 커밋에서 만든 파일인지는 두 번째 명령이 확인합니다. v0.7.0까지의 릴리스에는 출처 증명이 없습니다.

워크플로 없이 손으로 만들 때는 `./scripts/dev release build <버전> --commit <커밋> --output <새 디렉터리>`로 빌드한 다음 `./scripts/package-release.py <빌드 디렉터리> <빈 출력 디렉터리>`를 실행합니다. 이미 준비된 고정 Native 런타임을 새 설치에 재사용하려면 `release install`에 `--runtimes <runtimes 경로>`를 추가합니다.

이전 Daemon과 레지스트리로 돌아가려면 `./scripts/dev release rollback daemon`을 사용하세요. 새 버전이 추가 작업을 접수한 경우 자동 복원을 보류하고 현재 DB와 백업을 보존합니다. 전환 명령이 Ctrl-C, 터미널 종료(SIGHUP)나 SIGTERM으로 끝나면 이전 버전을 되돌린 뒤 종료합니다. 강제 종료(SIGKILL)나 전원 차단으로 중단된 경우 `./scripts/dev release recover`로 트랜잭션을 복구합니다. 복구는 Provider가 준비되지 않아도 끝나고, 준비되지 않은 Provider를 알립니다. 복구 자체가 중단됐으면 같은 명령을 다시 실행합니다. Native 프로필과 대화 이력은 별도로 유지합니다. 버전별 접수 제어를 지원하기 전의 Daemon에서 처음 이전할 때는 활성 작업이 없는 시간을 확인하고 오프라인 레지스트리 백업을 만든 뒤 접수 제어를 지원하는 첫 Daemon을 시작합니다.

`./scripts/release-smoke --runtimes "$HOME/.local/share/ez-code-dev/runtimes"`는 별도 루트에서 단일·복수 Provider의 설치, 역할별 업데이트 및 롤백을 검사합니다. `--previous-bundle <이전 릴리스 아카이브를 푼 디렉터리>`를 더하면 공개된 이전 릴리스를 그 릴리스의 `scripts/dev`로 설치·실행한 뒤 위 순서대로 올리고, 되돌리고, 다시 올리는 경로(`scripts/upgrade-test.py`)도 검사합니다. CI는 이 검사를 직전 릴리스 아카이브로 실행합니다.

### 로그, 자가 복구와 자동 시작

`daemon.log`와 `gateway.log`는 인스턴스 루트에 이어 씁니다. 각 줄은 `time`, `level`, `msg`, `role` 키를 가진 JSON이고, 진단 사건 줄에는 `event`(코드)와 `provider`, `session`, `status`가 더 붙습니다. 파일이 16 MiB를 넘으면 역할을 시작할 때와 실행 중(10초마다 확인) 모두 `<역할>.log.1`로 옮기고 새 파일에 씁니다. 이전 파일은 하나만 남습니다. 역할이 panic이나 런타임 오류로 끝나면 모든 goroutine의 스택을 `<역할>-crash.log`에도 남기고, 다음 시작 때 내용이 있으면 `<역할>-crash.log.1`로 옮깁니다. 스택은 로그에도 평문으로 남으므로 로그를 읽는 도구는 JSON이 아닌 줄을 건너뛰어야 합니다.

**Provider.** 실행 중이던 Provider 프로세스가 끝나면 Daemon이 다시 시작합니다. 첫 재시작은 1초 뒤이고 이후 두 배씩 늘어납니다(1·2·4·8·16초). 10분 안에 5회 재시작한 뒤에도 끝나면 `failed`로 두고 이유를 Provider 관리 화면에 보여 줍니다. 사용자가 시작·중지·재시작하면 횟수를 지웁니다. 사용자가 중지했거나 시작 정책이 `manual`인 Provider는 다시 시작하지 않습니다. 프로세스는 살아 있는데 상태 확인(5초마다, 응답 대기 20초)에 3회 연속, 30초 넘게 응답하지 않으면 끝내고 같은 방식으로 다시 시작합니다. 재시작을 기다리는 동안 Provider는 `restarting`이고 `check-idle`과 Daemon 교체는 거절합니다.

**Daemon과 Gateway.** 요청 처리 중의 panic은 그 요청만 끝내지 않고 역할 전체를 끝냅니다. 상태를 반쯤 바꾼 채 계속 응답하는 것보다 다시 시작하는 편이 안전하기 때문입니다. Daemon은 내부 상태 잠금을 30초 넘게 얻지 못하면 스택을 남기고 스스로 끝냅니다. `GET /ipc/health`(Daemon 소켓)는 그 잠금을 얻어야 응답합니다. Daemon이 강제 종료되면 그 Daemon이 띄운 Provider 프로세스 그룹이 남을 수 있습니다. 다음 Daemon은 시작할 때 `native-processes.json`에 적힌 그룹 가운데, 같은 부팅에서 시작됐고 이 인스턴스의 프로필 경로를 환경에 가진 프로세스만 끝냅니다(SIGTERM, 3초 뒤 SIGKILL). 이름으로 고르지 않으므로 사용자가 따로 실행한 OpenCode는 건드리지 않습니다.

**감시.** 끝난 Daemon과 Gateway를 다시 띄우는 것은 `./scripts/dev supervise`입니다. 5초마다 확인해 운영자가 `start`로 띄운 역할이 없으면 다시 시작합니다. `stop`·`stop-daemon`·`stop-all`로 멈춘 역할은 그대로 둡니다(`run-intent.json`에 기록). SIGTERM을 받고 정상적으로 끝난 역할도 그대로 둡니다. 이때 역할이 `<역할>.ended.json`을 남기므로, 실행 의도를 기록하지 않는 이전 스크립트로 멈추거나 직접 `kill`로 끝낸 경우도 다시 띄우지 않습니다. 이전 부팅에서 남은 기록은 무시합니다. 다시 실행하려면 `./scripts/dev start`를 실행합니다. 다른 `scripts/dev` 명령이 실행 중이거나 릴리스 전환·설치가 끝나지 않았으면 아무것도 하지 않고, 전환이 중단돼 저널이 남았으면 `release recover`를 기다립니다. 다시 띄우는 간격은 2초부터 두 배씩 60초까지이고, 30분 안에 10회 끝나면 운영자가 `start`나 `stop`을 실행할 때까지 그대로 둡니다. 지금 무엇을 하고 있는지는 `supervisor.json`에 씁니다. Daemon이 응답하는지도 거기 적지만, 응답하지 않는 Daemon을 감시가 끝내지는 않습니다(위의 자체 종료가 맡습니다). 감시가 프로세스를 끝내는 것은 자신이 시작한 역할이 준비 시간 안에 응답하지 않을 때뿐입니다. 선택된 릴리스가 실행 의도를 기록하지 않는 버전(v0.7.1 이하로 롤백한 경우)이면 감시는 다시 띄우지 않습니다.

재부팅 뒤 자동 시작과 감시를 함께 맡기려면 systemd 사용자 유닛을 등록합니다. ez-code는 유닛을 설치하지 않습니다. WSL에서는 `/etc/wsl.conf`의 `systemd=true`와 `loginctl enable-linger`가 필요합니다.

```sh
export EZ_CODE_INSTANCE_ROOT="$HOME/.local/share/ez-code-dev"
./scripts/dev supervisor-unit > ~/.config/systemd/user/ez-code-supervisor.service
systemctl --user daemon-reload
systemctl --user enable --now ez-code-supervisor
```

`supervisor-unit`은 선택된 릴리스가 v0.8.0 이상일 때만 실행됩니다. 제어 스크립트를 `<인스턴스 루트>/control/`에 복사하고 그 사본을 실행하는 유닛을 출력합니다. 유닛이 임시로 푼 릴리스 디렉터리나 브랜치가 바뀌는 체크아웃을 가리키지 않게 하기 위해서입니다. 실행 의도가 아직 기록되지 않았으면(이전 릴리스에서 올린 인스턴스) 지금 실행 중인 역할을 실행 의도로 기록합니다. 새 릴리스로 올린 뒤에는 같은 명령을 다시 실행해 사본을 갱신하고 `systemctl --user restart ez-code-supervisor`를 실행합니다. 유닛은 `KillMode=process`라서 감시를 멈추거나 다시 시작해도 Daemon·Gateway·Provider는 계속 실행됩니다.

감시가 다시 띄운 Daemon은 운영자의 셸이 아니라 유닛의 환경을 물려받습니다. `supervisor-unit`은 실행 중인 Daemon의 환경(Daemon이 없으면 명령을 실행한 셸의 환경)에서 `PATH`, `SHELL`, 로캘, `TZ`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `GH_CONFIG_DIR`, `CODEX_HOME`과 도구 경로 변수를 가져와 유닛에 적고, 어느 환경에서 가져왔는지 출력 첫 줄에 적습니다. systemd가 따로 해석하는 문자(`%`, `$`, 따옴표, 역슬래시)가 든 값은 적지 않습니다. 그 밖에 Daemon의 Git 작업이나 Provider가 필요로 하는 값(`SSH_AUTH_SOCK`, 프록시, Provider의 `allowEnv`에 적은 변수)은 `<인스턴스 루트>/supervisor.env`에 `이름=값` 형식으로 적고 소유자만 읽게 둡니다.

역할을 멈출 때는 `./scripts/dev stop-all`을 씁니다. Daemon과 Provider까지 종료하므로 실행 중인 작업이 있으면 먼저 `./scripts/dev check-idle`로 확인합니다. 버전을 교체하는 `release activate`는 감시와 무관하게 그대로 사용합니다.

**진단 묶음.** 문제를 알릴 때는 `./scripts/dev diagnose`로 만든 묶음을 첨부합니다. `<인스턴스 루트>/diagnostics/ez-code-diagnostics-<UTC 시각>.tar.gz`(디렉터리 `0700`, 파일 `0600`)에 쓰고 마지막 줄에 경로를 출력합니다. 다른 곳에 두려면 `--output <디렉터리>`를 지정하며, 심볼릭 링크인 디렉터리에는 쓰지 않습니다. Daemon에는 GET 요청만 보내고 요청마다 5초까지 기다리므로, Daemon이 꺼져 있거나 응답하지 않아도 묶음을 만들고 그 이유를 `manifest.json`에 적습니다. 다른 명령이 실행 중이어도 기다리지 않습니다. 묶음에는 `GET /api/diagnostics` 응답, Daemon의 IPC 버전·기능·epoch·PID, 릴리스 버전과 롤백 가능 여부·중단된 전환 단계, `supervisor.json`의 상태, 역할과 Provider 프로세스의 PID·실행 여부·종료 요청 여부, `daemon.log`·`gateway.log`(와 `.log.1`)에서 고른 진단 이벤트 최근 500줄(정해진 키만), 크래시 기록의 역할·시각·종류가 들어갑니다. Provider ID는 `provider-1`, `provider-2`… 로, 인스턴스 루트와 홈 경로는 `<root>`, `~`로 바꿉니다. 사용량 내보내기의 수신 주소와 헤더 이름은 넣지 않고 설정 여부와 헤더 개수만 적습니다. `projects.sqlite`, `providers.json`, `access.json`, `pair-code`, `telemetry.json`, `push.json`, `supervisor.env`, `profiles/`, 브라우저 세션 DB는 열지 않으며, 프롬프트와 대화 본문, 키, 계정명, 명령줄과 환경 변수, 크래시 스택과 panic 값은 묶음에 넣지 않습니다.

## 오픈소스 고지

대화상자 컴포넌트는 shadcn/ui의 Radix 기반 구현을 이 프로젝트의 디자인 토큰과 한국어 조작에 맞춰 조정했습니다. [shadcn/ui](https://github.com/shadcn-ui/ui)

MIT License

Copyright (c) 2023 shadcn

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
