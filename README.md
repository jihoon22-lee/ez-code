# ez-code

WSL에서 OpenCode 1.19.6과 2.4.3의 세션을 한 화면에서 사용하는 로컬 개발 환경입니다. 등록한 프로젝트에서 Provider와 Agent 모드를 선택하고 메시지를 보내면 두 버전의 실제 서버가 응답을 스트리밍합니다. 기본 모델 `demo/demo`는 입력에 관계없이 정해진 한국어 응답을 생성합니다. 모델 계정이나 API 결제는 필요하지 않습니다.

## 실행

검증 환경은 Ubuntu 26.04.1 WSL2 x86_64, Go 1.27.4, Node 24.18.0, pnpm 9.15.9, Git 2.53, Python 3.14입니다. Python 3.12 이상, C 컴파일러, curl, make, 동작 중인 개인 Tailscale 노드와 MagicDNS HTTPS 인증서 접근 권한을 사용합니다.

```sh
make setup
make start
./scripts/dev status
```

- **휴대폰**에서 PC와 같은 사용자 계정으로 Tailscale을 연결하고 `status`에 표시된 HTTPS 주소를 엽니다. Gateway가 실제 TCP 상대에 대해 tailscaled의 WhoIs를 호출하고 최초 등록한 노드 소유자의 로그인명과 일치하는 요청을 허용합니다. 해당 포트로 연결할 수 있는 tailnet 접근 정책이 필요합니다.
- **PC**에서 출력된 localhost 주소를 엽니다. 처음 연결하는 브라우저는 `./scripts/dev pair`로 출력한 일회용 코드를 입력합니다. 이후 같은 브라우저의 로그인은 Gateway 재시작 후에도 유지됩니다.
- 사이드바의 **프로젝트 등록(+)**에서 WSL 폴더를 등록하거나 GitHub 저장소를 복제합니다. 공개 저장소는 로그인 없이 사용할 수 있습니다. 비공개 저장소는 체크박스로 이번 복제에 호스트의 GitHub CLI 자격 증명 사용을 선택합니다.
- 프로젝트·상태 필터와 검색은 함께 적용됩니다. 세션 목록 보기에서 프로젝트별·상태별로 전환합니다.
- **새 세션**에서 프로젝트, Provider, 모델, Agent 모드를 선택합니다. 데모 모델 응답 중 **중단**을 누르거나, 다른 Provider의 세션으로 이동할 수 있습니다. 모바일에서는 왼쪽 위 목록 버튼으로 세션을 전환합니다.

| 명령 | 동작 |
|---|---|
| `make restart` | Gateway만 다시 시작 |
| `make stop` | Gateway 종료. 진행 중인 작업은 Daemon에서 계속 실행 |
| `./scripts/dev stop-daemon` | Daemon과 해당 프로세스가 시작한 Provider 종료 |
| `make stop-all` | Gateway, Daemon, 개발 Provider 종료 |
| `make build` | Go 실행 파일, TypeScript 검사, Vite 정적 번들 생성 |
| `make test` | Go race 테스트와 Vitest 실행 |
| `./scripts/check-dev-providers.py` | 실행 파일·열린 DB·로그·Workspace를 점검하고 임시 세션 CRUD 및 목록 격리 확인 |
| `make smoke` | 격리된 임시 인스턴스에서 두 Provider와 Gateway 강제 종료·복구, Playwright 브라우저 검증 |

Playwright Chromium이 설치돼 있지 않으면 `pnpm -C web exec playwright install chromium`으로 사용자 브라우저 캐시에 설치합니다. 스모크 테스트는 데모 세션을 만들고 임시 Gateway와 Daemon의 재시작, 실제 GitHub 복제와 프로젝트 필터를 검증한 뒤 임시 인스턴스를 정리합니다. Daemon 실행 파일을 업데이트할 때는 실행 중인 작업이 끝난 뒤 `make stop-all && make start`를 사용합니다.

등록 목록은 전용 루트의 projects.sqlite, 복제본은 projects/소유자/저장소에 저장합니다. 기존 데모 세션은 demo 프로젝트에서 확인할 수 있습니다.

## 구성

브라우저 → Gateway → 사용자 전용 Unix 소켓 → Daemon → 두 OpenCode 서버 순서로 연결됩니다. Gateway는 Go로 빌드한 정적 파일 서버와 HTTP/SSE 프록시입니다. Daemon이 인증, 프로세스, 원본 이벤트 구독과 세션 상태를 관리합니다. 데스크톱·모바일 UI는 선택한 세션의 상세 이벤트와 모든 세션의 요약을 구독합니다. 세션 상태 Surface는 A2UI 1.0의 Text와 데이터 바인딩을 사용합니다.

- 실행 파일과 설치 영수증은 `~/.local/share/ez-code-dev/runtimes/`, 전용 HOME·XDG·임시 경로는 `profiles/`, 데모 Git 저장소는 `test-workspaces/demo/`에 있습니다. 기존 OpenCode 바이너리, 프로필, 인증 파일은 개발 스택에서 사용하지 않습니다.
- `providers.json`에 Provider ID, 표시 이름, 버전, 프로토콜, 실행 파일과 프로필 경로를 저장합니다. 각 요청은 선택한 프로젝트 경로를 사용하며 두 프로필은 별도의 OpenCode DB를 사용합니다. 이 구조는 사용자 계정 내 저장 경로 격리입니다.
- Provider API와 로컬 모델은 loopback에 바인딩합니다. 브라우저용 HTTPS 포트는 `tailscale0`의 IP 주소에서만 수신합니다. TLS 인증서는 tailscaled의 로컬 API를 통해 메모리에서 사용합니다. 포트·주소 재사용 정보는 `access.json`에 있습니다. Tailscale Serve나 Funnel 등록, sudo, 시스템 서비스 설치는 필요하지 않습니다.
- Native SSE 텍스트와 완료된 REST 기록을 결합합니다. Daemon은 최대 512개 이벤트를 재생하며 누락 범위를 넘으면 새 스냅샷을 제공합니다. 대화 패널은 최근 100개 메시지를 표시합니다. 세션 이력은 OpenCode가 보관하고, Daemon 재기동 시 Native API에서 다시 조회합니다.

실행 상태와 이후 범위는 [로드맵](ROADMAP.md)에 기록합니다. 버전별 API 계약의 근거는 [OpenCode V1 스키마](https://github.com/anomalyco/opencode/blob/v1.19.6/packages/sdk/openapi.json), [V2 스키마](https://github.com/anomalyco/opencode/blob/v2.4.3/packages/protocol/openapi.json), [A2UI 규격](https://github.com/a2ui-project/a2ui/tree/main/specification/v1_0)입니다.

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
