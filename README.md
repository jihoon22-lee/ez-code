# ez-code

ez-code는 WSL에서 여러 프로젝트와 OpenCode 세션을 함께 사용하는 개발 플랫폼입니다. Daemon이 OpenCode 2.2.5와 2.4.3을 독립 Provider로 동시에 실행하고 각 세션의 이력을 관리합니다. 기존 OpenCode 1.19.6 프로필도 사용할 수 있습니다. 기본 모델 `demo/demo`는 계정이나 API 결제 없이 정해진 한국어 응답을 제공합니다.

## v0.3.0에서 작업하기

- **프로젝트와 세션** · 프로젝트 행의 **+**로 세션을 엽니다. 다른 프로젝트로 이동해도 트리와 실행 상태가 유지됩니다. 헤더의 **ez-code**는 전체 개요를 열고 **요청함**은 모든 프로젝트의 승인·질문을 보여 줍니다. 세션 메뉴에서 고정, 분기, ez-code 보관·복원을 선택할 수 있습니다. Native 세션 삭제는 이름을 입력해 확인합니다.
- **대화** · 메시지와 도구 실행, 권한 요청, 선택 양식과 위임 결과를 한 타임라인에서 확인합니다. Composer에서 확인된 모델·Agent를 선택하고 세션별 초안을 작성합니다. 지원되는 V2 세션에서 Workspace의 파일, Agent, Skill을 참조하거나 Native Command를 실행할 수 있습니다. 후속 요청은 대기열에 저장해 순서를 바꿀 수 있고, 진행 중인 실행에 지시를 보내려면 Steering을 선택합니다.
- **개발 도구** · 파일·변경 참조를 누르면 소유 Workspace의 도구 패널이 열립니다. 대화를 보면서 파일, Git Diff, GitHub 이슈·PR, 터미널, 성능 지표를 확인합니다. 전체 텍스트 Diff를 검토한 뒤 스테이징하거나 해제할 수 있습니다. 데스크톱에서는 구분선을 드래그하거나 화살표 키로 패널 너비를 조절합니다. 모바일에서는 패널을 닫아 대화로 돌아갑니다.
- **다른 Agent와 협업** · 세션의 **협업**에서 변경 리뷰, 이어가기, 같은 질문, 위임, 병렬 분석을 선택합니다. 전달할 내용과 대상 Provider를 확인하고 승인하면 원래 타임라인에 결과가 표시됩니다. 프로젝트 간 전송과 반환은 각각 승인합니다. 고급 워크플로는 **작업 내역**에서 엽니다.
- **테마와 복원** · **설정 → 화면 테마**에서 시스템 설정, 라이트 또는 다크를 선택합니다. 활성 세션과 탭, 초안, 파일 선택을 복원하고 대기 중인 생성 양식의 입력은 같은 브라우저 탭에서 유지합니다. [검증 기록과 지원 범위](ROADMAP.md)

## v0.3.0 설치

배포 대상은 x86_64 Linux이며 Ubuntu 26.04 WSL2에서 검증합니다. 배포 바이너리에는 Daemon, Gateway와 정적 웹 앱이 들어 있습니다. 설치에는 Python 3.12 이상, Git, curl, tar 및 sha256sum이 필요합니다. OpenCode V1의 플러그인 설치에는 Node.js와 npm도 필요합니다. Tailscale은 모바일 HTTPS 접속을 사용할 때 추가합니다.

빈 다운로드 폴더에서 다음 명령을 실행하세요. [v0.3.0 릴리스](https://github.com/jihoon22-lee/ez-code/releases/tag/v0.3.0)

```sh
release_url=https://github.com/jihoon22-lee/ez-code/releases/download/v0.3.0
archive=ez-code-v0.3.0-linux-amd64.tar.gz
curl -fLO "$release_url/$archive"
curl -fLO "$release_url/SHA256SUMS"
sha256sum -c SHA256SUMS && tar -xzf "$archive"
cd ez-code-v0.3.0-linux-amd64
```

**처음 설치할 때**는 빈 인스턴스 경로를 명시합니다. 아래 경로에서는 나중에 `./scripts/dev access tailscale`로 모바일 접속을 추가할 수 있습니다. 공식 OpenCode 런타임은 이 경로 안에 내려받아 릴리스 SHA-256을 검증합니다. 한 버전만 사용하려면 `--providers v1` 또는 `--providers v2`를 선택하세요.

```sh
export EZ_CODE_INSTANCE_ROOT="$HOME/.local/share/ez-code-dev"
./scripts/dev release install ./app --providers dual-v2
./scripts/dev start
./scripts/dev status
./scripts/dev pair
```

`status`에 표시된 PC 주소를 열고 마지막 명령이 터미널에 출력한 일회용 코드로 연결합니다. 두 번째 독립 인스턴스에는 다른 빈 경로를 지정할 수 있으며 그 인스턴스는 localhost 전용입니다. 관리 명령은 압축을 푼 디렉터리에서 실행하세요. **이미 운영 중이면** 아래 업데이트 절차를 사용합니다.

### 두 V2 Provider와 외부 바이너리

`--providers dual-v2`는 OpenCode 2.2.5와 2.4.3을 독립 프로필에 준비합니다. `v1`, `v2`, `both`는 각각 기존 1.19.6, 2.4.3, 두 버전 조합을 가리킵니다. 아래 명령은 별도 개발 인스턴스에서 실행합니다.

```sh
export EZ_CODE_INSTANCE_ROOT="$HOME/.local/share/ez-code-v2-lab"
./scripts/setup-dev-providers.py --providers dual-v2
```

이미 등록된 2.4.3은 원래 ID와 프로필을 사용합니다. 2.2.5만 추가하려면 `--providers v2-225`를 지정합니다. 동일 ID의 실행 경로나 버전이 다르면 기존 등록을 확인해야 합니다. 새 등록은 Daemon의 다음 기동에 반영됩니다. 가동 중인 인스턴스는 먼저 `./scripts/dev check-idle`로 작업을 확인합니다.

사내 바이너리만 사용하는 새 인스턴스는 `./scripts/dev release install ./app --providers external`로 빈 레지스트리를 설치할 수 있습니다. 관리 런타임을 오프라인에서 재사용할 때는 `--providers dual-v2 --runtimes /absolute/path/to/runtimes`로 공식 설치 영수증을 함께 제공합니다. 외부 등록의 예는 다음과 같습니다.

```sh
./scripts/setup-dev-providers.py --external team-agent --name "Team Agent" \
  --executable /opt/team/bin/agent --native-version 2.2.5 --protocol v2 \
  --config /opt/team/config/agent.json --startup manual --allow-env TEAM_API_KEY
./scripts/dev provider start team-agent
```

`--external`은 실행 파일의 SHA-256과 버전, loopback `serve --hostname/--port` 옵션을 확인합니다. Daemon이 같은 파일과 서버 버전을 다시 확인하며 사용자 지정 설정은 원래 경로에서 읽습니다. HOME·XDG·SQLite·런타임·임시 경로는 인스턴스의 전용 프로필을 사용합니다. 자식에게 전달할 인증·엔드포인트 환경변수 이름과 필요한 프록시·인증서 변수만 `--allow-env`로 지정합니다. 인증 값은 레지스트리에 저장하지 않습니다.

외부 바이너리의 기본 플러그인 정책은 `disabled`입니다. 공식 해시와 일치하는 외부 런타임에 한해 `--plugins managed`로 전용 프로필의 ez-code Surface 연동을 선택할 수 있습니다. 외부 설정을 사용하는 프로필에서 읽기 전용 리뷰는 비활성입니다. 프로필은 데이터 분리를 제공하며 프로세스는 기존 OS 사용자 권한으로 실행됩니다. 외부 Provider에서 진행 중인 백그라운드 작업을 확인할 수 없으면 쓰기 위임과 Daemon 교체를 보류합니다. Gateway는 독립적으로 재시작할 수 있습니다.

## 프로젝트와 작업 경로

- **Project**는 등록한 작업 경로와 세션을 묶는 논리적 단위입니다. **Workspace**는 세션을 실제로 실행하는 경로입니다. Git Worktree도 Workspace로 등록할 수 있습니다. Worktree의 Git 공통 디렉터리가 같다고 확인되면 한 Project로 묶고, 별도 복제본과 Git 저장소가 아닌 폴더는 독립 Project로 유지합니다.
- **전체 프로젝트** 화면에서 실행 중인 세션과 응답이 필요한 세션을 열고, 사이드바에서 여러 프로젝트를 함께 펼칠 수 있습니다. 새 브라우저는 전체 프로젝트 화면에서 시작하고, 기존 브라우저는 마지막 세션 또는 프로젝트를 복원합니다. 전체 프로젝트로는 한 번의 조작으로 돌아갑니다.
- 프로젝트에 실행 중인 작업이나 응답 대기 요청이 있으면 등록 해제를 차단하고 이유를 표시합니다. 해제해도 파일, Git 저장소, OpenCode 세션과 대화 이력을 보존합니다.
- Agent 협업의 기본 범위는 등록한 프로젝트입니다. 다른 프로젝트에 접근하거나 세션 맥락, 파일 참조 또는 결과를 넘기는 작업에는 사용자의 명시적 허락이 필요합니다.

## 작업 경로 도구

프로젝트에서 여러 Worktree를 등록했다면 도구 상단에서 경로를 바꿀 수 있습니다. 대화에서 열면 해당 세션의 경로가 먼저 선택됩니다.

- **파일**에서 폴더를 펼치거나 **파일 검색**에서 경로 또는 파일 내용으로 찾아 결과를 엽니다. 검색 범위는 선택한 Workspace입니다. 긴 파일은 앞부분을 표시하고 바이너리·크기 제한·심볼릭 링크는 목록에서 구분합니다.
- **Git 변경**에서 파일의 스테이징된 변경과 아직 스테이징하지 않은 변경을 각각 열어 diff를 확인합니다. Git 필터가 설정된 파일은 작업 트리의 실제 바이트를 기준으로 비교합니다.
- **GitHub PR**과 **GitHub 이슈**는 선택한 경로의 GitHub origin을 사용합니다. 공개 저장소는 로그인 없이 조회하고 비공개 저장소는 해당 화면에서 호스트 GitHub CLI 로그인 사용을 선택해 조회합니다.

**터미널**에서 새 셸을 열면 선택한 Workspace에서 Bash가 시작됩니다. 창을 닫거나 프로젝트를 이동해도 셸은 계속 실행됩니다. 같은 작업 경로에서 다시 열면 최근 256 KiB의 출력과 종료 코드를 확인할 수 있습니다. 보관 범위를 넘어간 출력은 화면에 표시합니다. 터미널은 로그인한 WSL 사용자 권한으로 명령을 실행합니다. 셸 초기화 파일을 읽지 않고 히스토리를 디스크에 쓰지 않습니다.

열린 터미널은 **종료**로 닫거나 셸에서 `exit`로 끝낼 수 있습니다. Daemon을 업데이트하기 전에는 `./scripts/dev check-idle`로 진행 중인 작업·응답 대기·열린 터미널을 확인하세요. Gateway만 재시작할 때는 `make restart`를 사용합니다.

파일 목록이 길어지면 현재 보이는 행만 렌더링합니다. 펼친 하위 폴더와 선택한 파일은 스크롤 후에도 유지됩니다.

## 구조화된 응답과 작업 계획

대화에는 Agent가 생성한 표·차트·체크리스트·리뷰·입력 양식이 해당 호출과 함께 표시됩니다. **작업 내역 → 세션 인사이트**에서는 생성 화면과 도구 기록을 다시 열 수 있습니다. 계획은 직접 추가하거나 완료 처리할 수 있고, 다른 브라우저에서 먼저 수정했으면 새 버전을 확인한 뒤 저장합니다. Native 할 일 조회는 해당 API가 있는 OpenCode V1에서 제공합니다. 작업 경로 도구의 인사이트에서는 Git 변경 요약과 Daemon 성능을 확인할 수 있습니다.

두 OpenCode 전용 프로필에 등록하는 `ez_surface` 도구는 모델이 구조화된 결과나 입력 양식을 대화에 보낼 때 사용합니다. 양식의 **보내기**는 해당 도구를 실행한 세션으로 답합니다. Gateway를 재시작한 뒤에도 대기 중인 양식에 답할 수 있습니다. Daemon이나 Provider가 재시작되어 원래 도구 호출이 끝난 양식은 읽기 전용으로 표시합니다. 일반 텍스트와 코드 블록은 Markdown으로 읽을 수 있습니다.

## 세션 간 작업 위임

대화의 **위임 내역**에서 목표, 요약, 전달할 파일과 단계별 작업 경로·Provider·모델·모드를 정합니다. 미리보기에서 확인한 파일 내용과 대상만 전달합니다. 각 단계는 지정한 Workspace에서 새 Native 세션을 사용합니다. 다른 프로젝트로 보내는 경우에는 전송 범위를 승인하고, 그 결과를 원래 프로젝트에 돌려보낼 때도 내용을 확인할 수 있습니다.

진행과 결과는 원래 세션의 위임 내역이나 전체 프로젝트 개요에서 확인합니다. UI를 닫아도 Daemon이 계속 추적합니다. V1에서 최종 답변만 확인된 경우 사용자가 내용을 검토한 뒤 다음 단계로 진행합니다. Native가 요청을 받았는지 확인되지 않은 작업은 **확인 필요**로 남으며 자동 재전송하지 않습니다.

**병렬 작업**에서는 독립된 분석을 함께 시작하거나 앞 작업의 결과를 읽는 교차 검토를 구성할 수 있습니다. 읽기 전용 검토는 두 고정 버전의 검증된 관리 프로필에서 제공합니다. 검토 세션에는 해당 경로를 조회하는 도구와 명시적으로 허용한 후속 위임 제안 도구만 제공합니다. 모델이 제안한 후속 작업은 미리보기에서 전달 내용과 대상을 확인하고 승인해야 실행됩니다.

**작업 경로 도구 → 관리 Worktree**에서 현재 브랜치의 커밋을 기준으로 독립 작업 경로를 만들 수 있습니다. 같은 작업 경로의 쓰기는 한 번에 하나씩 처리하며 서로 다른 Worktree에서는 동시에 진행할 수 있습니다. 변경을 적용하면 검토한 내용으로 만든 커밋을 원본 브랜치에 반영합니다. 원본 커밋이나 로컬 변경이 달라지면 다시 검토해야 합니다. Worktree를 보관하면 해당 작업 경로의 미추적·무시 파일도 전용 보관 디렉터리에 남습니다.

## 소스에서 빌드해 실행

검증 환경은 Ubuntu 26.04.1 WSL2 x86_64, Go 1.27.4, Node 24.18.0, pnpm 9.15.9, Git 2.53, Python 3.14입니다. 빌드에는 Python 3.12 이상, C 컴파일러, curl, make가 필요합니다. 휴대폰 접속을 추가할 때는 개인 Tailscale 노드와 MagicDNS HTTPS 인증서 접근 권한이 필요합니다.

```sh
make setup
make start
./scripts/dev status
```

처음 설치할 때 V1만 쓰려면 `make setup PROVIDERS=v1`, V2만 쓰려면 `make setup PROVIDERS=v2`를 사용합니다. 개발 설치의 기존 기본값은 1.19.6과 2.4.3입니다. 두 V2를 준비하려면 `make setup PROVIDERS=dual-v2`를 사용합니다. 기존 인스턴스에서 `make setup`을 다시 실행하면 등록된 Provider 구성을 유지합니다.

- 새 인스턴스는 **localhost**에서 시작합니다. 휴대폰 접속을 추가하려면 WSL에서 `./scripts/dev access tailscale`을 실행하세요. `./scripts/dev access local`로 PC 전용 접속으로 돌아갑니다. 두 명령은 실행 중인 Gateway에만 적용하며 PC 포트와 진행 중인 Agent 작업을 보존합니다.
- **휴대폰**에서 PC와 같은 사용자 계정으로 Tailscale을 연결하고 `status`에 표시된 HTTPS 주소를 엽니다. Gateway가 실제 TCP 상대에 대해 tailscaled의 WhoIs를 호출하고 최초 등록한 노드 소유자의 로그인명과 일치하는 요청을 허용합니다. 해당 포트로 연결할 수 있는 tailnet 접근 정책이 필요합니다.
- **PC**에서 출력된 localhost 주소를 엽니다. 처음 연결하는 브라우저는 `./scripts/dev pair`로 발급한 코드를 10분 안에 한 번 입력합니다. **설정 → 로컬 브라우저 연결**에서 현재 PC 브라우저를 로그아웃하거나 선택한 브라우저의 연결만 해제할 수 있습니다. 다른 브라우저의 로그인은 Gateway 재시작 후에도 유지됩니다. 이전 버전에서 페어링한 브라우저들은 공유 연결 하나로 표시됩니다. 각 브라우저를 개별 관리하려면 새로 페어링하세요. 이전 인증 방식을 쓰는 Gateway 버전으로 되돌리면 PC 브라우저는 다시 페어링해야 합니다.
- 사이드바의 **프로젝트 등록(+)**에서 WSL 폴더를 등록하거나 GitHub 저장소를 복제합니다. 공개 저장소는 로그인 없이 사용할 수 있습니다. 비공개 저장소는 체크박스로 이번 복제에 호스트의 GitHub CLI 자격 증명 사용을 선택합니다.
- 같은 등록 화면에서 **새 폴더**를 만들 수 있습니다. **Native 가져오기**에서는 전용 Provider의 프로젝트·세션을 미리 보고 선택한 항목을 연결합니다. 새로 가져온 작업 경로에서는 선택한 세션과 이후 앱에서 만든 세션을 표시합니다. 이미 전체 세션을 표시하던 작업 경로는 기존 표시 범위를 유지합니다. 이동했거나 실제 경로를 확인할 수 없는 폴더는 선택할 수 없습니다.
- **프로젝트 설정**에서 이름, 즐겨찾기, 표시 순서, 세션을 만들 때 쓸 기본 Provider·모델·Agent 모드를 지정합니다. 같은 Git 공통 디렉터리를 사용하는 Worktree는 작업 경로로 추가·해제할 수 있습니다. 한 경로를 해제해도 해당 폴더와 Native 이력은 남습니다. 기본 Provider가 정지됐거나 모델이 바뀌면 새 세션에서 사용할 항목을 직접 선택하세요.
- GitHub 탭에서 호스트의 GitHub CLI 로그인을 선택하면 저장소를 검색해 복제 대상을 고를 수 있습니다.
- 프로젝트·상태 필터와 검색은 함께 적용됩니다. 세션 목록 보기에서 프로젝트별·상태별로 전환합니다.
- **새 세션**에서 프로젝트, 작업 경로(Workspace), Provider, 모델, Agent 모드를 선택합니다. 데모 모델 응답 중 **중단**을 누르거나, 다른 Provider의 세션으로 이동할 수 있습니다. 모바일에서는 왼쪽 위 목록 버튼으로 세션을 전환합니다.
- **명령 팔레트**(`Ctrl+K` 또는 `⌘K`)에서 프로젝트·세션·작업을 검색합니다. 서로 다른 프로젝트의 세션을 탭으로 열고 **분할 보기**에서 두 대화를 함께 볼 수 있습니다. 각 대화의 입력 초안과 표시 중인 세션은 브라우저에 저장됩니다.
- **전체 프로젝트 → 전체 작업**에서 여러 프로젝트의 실행·단계·도구를 찾아 원래 세션을 열 수 있습니다. 대화의 **실행 타임라인**에는 Native 관측 시각과 근거가 표시됩니다. V1의 유휴 상태만 관측한 실행은 결과 확인 불가로 남고, 도구 결과와 V2 실행 결과는 각각 기록합니다.
- 상단의 **요청함**에서 프로젝트와 세션을 확인한 후 권한을 승인·거절하거나 질문에 답합니다. 항상 허용을 선택할 때는 표시된 저장 범위를 확인하세요. 응답 확인 중 연결이 끊기면 대기함이 Native 요청 상태를 다시 조회합니다.
- **설정 → Provider**에서 각 Provider를 시작·재시작·종료할 수 있습니다. 한쪽만 사용하려면 다른 쪽을 종료하세요. 실행 중인 작업이나 승인·질문 대기가 있으면 해당 프로젝트와 세션을 확인한 뒤 진행합니다. 종료 선택은 Daemon을 다시 시작한 후에도 유지됩니다.
- 모든 Provider를 종료해도 프로젝트와 기존 세션 요약을 탐색할 수 있습니다. 오프라인 목록에 마지막 관측 시각이 표시됩니다. 대화 이력을 다시 읽거나 메시지를 보내려면 해당 Provider를 시작하세요. 기존 세션의 모델·모드가 변경된 경우 현재 선택 가능한 모델·모드로 새 세션을 만들 수 있습니다.

| 명령 | 동작 |
|---|---|
| `make restart` | Gateway만 다시 시작 |
| `./scripts/dev provider list` | Provider ID, 상태 및 관측 결과 확인 |
| `./scripts/dev provider start provider-v1` | 지정한 Provider 시작. 같은 형식으로 `restart`, `stop` 지원 |
| `make stop` | Gateway 종료. 진행 중인 작업은 Daemon에서 계속 실행 |
| `./scripts/dev stop-daemon` | Daemon과 해당 프로세스가 시작한 Provider 종료 |
| `make stop-all` | Gateway, Daemon, 개발 Provider 종료 |
| `make build` | Go 실행 파일, TypeScript 검사, Vite 정적 번들 생성 |
| `make test` | Go race 테스트와 Vitest 실행 |
| `./scripts/check-dev-providers.py` | 실행 파일·열린 DB·로그·Workspace를 점검하고 임시 세션 CRUD 및 목록 격리 확인 |
| `make smoke` | 단독·동시 실행, 시작 실패 복구, Gateway 강제 종료 및 브라우저 조작을 전용 인스턴스에서 검증 |

Playwright Chromium이 설치돼 있지 않으면 `pnpm -C web exec playwright install chromium`으로 사용자 브라우저 캐시에 설치합니다. 스모크 테스트는 데모 세션을 만들고 임시 Gateway와 Daemon의 재시작, 실제 GitHub 복제와 프로젝트 필터를 검증한 뒤 임시 인스턴스를 정리합니다. 운영 인스턴스의 버전 교체에는 아래 로컬 릴리스 절차를 사용합니다.

등록 목록은 전용 루트의 projects.sqlite, 복제본은 projects/소유자/저장소에 저장합니다. 기존 데모 세션은 demo 프로젝트에서 확인할 수 있습니다.

실행 중에 `./scripts/dev sample-projects`를 호출하면 전용 테스트 폴더에 demo, demo-client, demo-notes 세 프로젝트를 등록합니다. 이 명령은 기존 소스 파일을 유지하며 등록을 해제한 샘플은 다음 앱 시작 때 자동으로 추가되지 않습니다.

## 구성

브라우저 → Gateway → 사용자 전용 Unix 소켓 → Daemon → Native Provider 순서로 연결됩니다. 운영 인스턴스는 호스트와 OS 사용자마다 Daemon 하나를 사용하며, 각 Provider의 Native serve 하나가 여러 등록 Workspace의 요청을 처리합니다. Daemon이 인증, 프로세스, 원본 이벤트 구독, 세션 상태와 실행 수명을 관리합니다. Gateway는 정적 번들과 HTTP/SSE 프록시를 제공하며 화면 리소스는 로컬 번들에서 가져옵니다.

데스크톱·모바일 UI는 선택한 세션의 상세 이벤트와 모든 세션의 요약을 구독합니다. 세션 상태 Surface는 A2UI 1.0의 Text와 데이터 바인딩을 사용합니다. Daemon은 A2UI Surface의 소유 범위와 수명을 관리하며, 데이터와 Action을 해당 Project, Workspace, 세션의 소유 범위 안에서 처리합니다.

- 실행 파일과 설치 영수증은 `~/.local/share/ez-code-dev/runtimes/`, 전용 HOME·XDG·임시 경로는 `profiles/`, 데모 Git 저장소는 `test-workspaces/demo/`에 있습니다. 기존 OpenCode 바이너리, 프로필, 인증 파일은 개발 스택에서 사용하지 않습니다.
- `providers.json`에 Provider ID, 표시 이름, 버전, 프로토콜, 실행 파일과 프로필 경로를 저장합니다. 각 요청은 선택한 등록 경로를 사용하며 두 프로필은 별도의 OpenCode DB를 사용합니다. 이 구조는 사용자 계정 내 저장 경로 격리입니다.
- 다른 모델 구성을 사용하려면 해당 항목의 `nativeConfig`에 전용 프로필의 `config/` 아래 파일명을 지정하고 그 Provider를 재시작합니다. 파일은 해당 OpenCode 버전의 Native 설정 형식을 사용합니다. 앱은 V1의 연결된 모델과 V2의 활성 모델, 사용 가능한 기본 Agent 모드를 읽습니다. 설정·인증 파일은 전용 프로필에서 직접 관리합니다.
- Provider API와 로컬 모델은 loopback에 바인딩합니다. 브라우저용 HTTPS 포트는 `tailscale0`의 IP 주소에서만 수신합니다. TLS 인증서는 tailscaled의 로컬 API를 통해 메모리에서 사용합니다. 포트·주소 재사용 정보는 `access.json`에 있습니다. Tailscale Serve나 Funnel 등록, sudo, 시스템 서비스 설치는 필요하지 않습니다.
- Native SSE 텍스트와 완료된 REST 기록을 결합합니다. Daemon은 최대 512개 이벤트를 재생하며 누락 범위를 넘으면 새 스냅샷을 제공합니다. 대화 패널은 최근 기록부터 표시하며 **이전 메시지 불러오기**로 과거 대화를 조회합니다. 세션 이력은 OpenCode가 보관하고, Daemon 재기동 시 Native API에서 다시 조회합니다.

실행 상태와 이후 범위는 [로드맵](ROADMAP.md)에 기록합니다. 버전별 API 계약의 근거는 [OpenCode V1 스키마](https://github.com/anomalyco/opencode/blob/v1.19.6/packages/sdk/openapi.json), [V2 스키마](https://github.com/anomalyco/opencode/blob/v2.4.3/packages/protocol/openapi.json), [A2UI 규격](https://github.com/a2ui-project/a2ui/tree/main/specification/v1_0)입니다.

## 성능과 복구 시험

`make perf-native`는 전용 프로필의 두 실제 OpenCode와 로컬 결정적 모델을 사용해 세션 100개, 표시할 메시지 1만 개와 파일 1,100개에서 측정합니다. `make perf-soak`는 두 모델 스트림이 동시에 열린 시점부터 1시간 동안 실행하며 Native 이벤트 연결과 Gateway를 중단하고 복구합니다. 결과는 명령이 출력한 사용자 캐시의 전용 디렉터리에 저장합니다. 기존 세션을 그대로 두고 실행할 수 있습니다. `make perf-stream`은 두 실제 Provider의 128KiB 한글 응답과 Gateway 재접속 후 본문 복구를 검증합니다.

## 로컬 릴리스 설치와 업데이트

실행 파일과 정적 웹 번들은 Git 커밋 단위로 묶습니다. `manifest.json`에는 버전, 커밋·트리 ID, IPC 버전과 지원 기능, 파일별 SHA-256이 들어갑니다. 실행할 때는 Go Gateway가 웹 자산을 직접 제공합니다. 프런트엔드와 Go 라이브러리의 라이선스 고지는 번들의 `web/`에 포함됩니다.

**v0.2.0에서 v0.3.0으로 업데이트할 때**는 새 압축 파일을 푼 디렉터리에서 현재 운영 중인 인스턴스를 지정합니다. Daemon을 교체하기 전에 활성 작업이 끝났는지 확인합니다. 기본 경로를 사용한다면 다음과 같습니다.

```sh
export EZ_CODE_INSTANCE_ROOT="$HOME/.local/share/ez-code-dev"
./scripts/dev release stage ./app
./scripts/dev check-idle
./scripts/dev release activate daemon v0.3.0
./scripts/dev release activate gateway v0.3.0
./scripts/dev release status
```

Gateway만 교체할 때는 활성 터미널이나 Agent 작업이 계속 진행됩니다. Daemon 교체는 접수를 잠그고 Native 실행·백그라운드 Job·대기 요청·PTY·워크플로를 확인한 뒤 SQLite를 백업합니다. 이전 v0.2.0으로 두 역할을 되돌릴 때는 Gateway를 먼저 롤백합니다.

```sh
./scripts/dev release rollback gateway
./scripts/dev check-idle
./scripts/dev release rollback daemon
```

소스 체크아웃에서 다음 버전을 준비할 때는 `./scripts/dev release build <버전> --commit <커밋> --output <새 디렉터리>`로 빌드한 다음 `./scripts/package-release.py <빌드 디렉터리> <빈 출력 디렉터리>`를 실행합니다. 이미 준비된 고정 Native 런타임을 새 설치에 재사용하려면 `release install`에 `--runtimes <runtimes 경로>`를 추가합니다.

이전 Daemon과 레지스트리로 돌아가려면 `./scripts/dev release rollback daemon`을 사용하세요. 새 버전이 추가 작업을 접수한 경우 자동 복원을 보류하고 현재 DB와 백업을 보존합니다. 업데이트 도중 중단된 경우 `./scripts/dev release recover`로 트랜잭션을 복구합니다. Native 프로필과 대화 이력은 별도로 유지합니다. 버전별 접수 제어를 지원하기 전의 Daemon에서 처음 이전할 때는 활성 작업이 없는 시간을 확인하고 오프라인 레지스트리 백업을 만든 뒤 접수 제어를 지원하는 첫 Daemon을 시작합니다.

`./scripts/release-smoke --runtimes "$HOME/.local/share/ez-code-dev/runtimes"`는 별도 루트에서 단일·복수 Provider의 설치, 역할별 업데이트 및 롤백을 검사합니다.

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
