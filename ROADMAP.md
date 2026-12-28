# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
| v0.14.0 | [docs/roadmap/v0.14.0.md](docs/roadmap/v0.14.0.md) | 9 |
| v0.13.0 | [docs/roadmap/v0.13.0.md](docs/roadmap/v0.13.0.md) | 9 |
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

## v0.14.1 · 상위·하위 폴더 등록 제한 해제

**변경**

- 일반 폴더와 Git 저장소가 서로 포함될 때 등록을 거부하던 검사를 제거했다. 로컬 폴더 등록, 새 폴더 생성, 세션 가져오기에서 같은 기준을 사용한다.
- 동일 경로는 기존 Workspace를 재사용하고 Git 공통 디렉터리가 같은 Worktree는 한 Project로 묶는다. 상하위 관계만으로는 기존 세션의 소속이나 설정 신뢰를 변경하지 않는다.
- 가져오기 요청의 일시적인 신뢰 답변은 선택한 세션을 확인할 때만 사용한다. 등록 후 새로고침에서는 상위 폴더를 포함해 저장된 신뢰 상태를 다시 확인한다.

**검증**

- 수정 전 격리된 HTTP 테스트에서 하위 저장소를 먼저 등록하면 상위 폴더가 409로 거절되는 것을 재현했다. 수정 후 SQLite FTS5를 켠 Go race 테스트에서 양방향 등록, 중복 등록, 한쪽 해제, 새 폴더 생성, 가져오기, Worktree 묶기와 Project 경계 검사가 통과했다.
- 격리된 Chromium에서 `projects/ez-code`와 `projects`를 차례로 등록했다. 데스크톱과 모바일에서 새로고침 후에도 각각의 프로젝트 카드가 보이는 것을 확인했다.
- 고정한 OpenCode에서 하위 세션 가져오기 후 최초 새로고침이 미승인 상위 폴더 설정을 읽는 문제를 재현했다. 수정 후 Go 회귀 테스트와 OpenCode 2.2.5·2.4.3·2.5.1·2.6.3·2.6.7에서 상위 폴더 설정을 신뢰하기 전에는 두 폴더의 설정을 모두 불러오지 않고, 작업 상태를 확인할 수 없는 하위 프로젝트의 등록 해제도 보류하는 것을 확인했다.
- OpenCode 2.4.3 시험 인스턴스에서 하위 프로젝트에 세션을 만든 뒤 상위 폴더를 등록하고 별도 세션을 만들었다. Daemon 재시작 후 각 세션의 키와 Project·Workspace ID가 그대로였다.
- 웹 빌드, Vitest 2,253개, 고정 Provider를 사용하는 프로젝트 관리 시험과 릴리스 문서 검사를 통과했다.

**한계**

- 상위 폴더의 파일 도구와 터미널에서 하위 파일을 다룰 수 있다. 상위 폴더의 설정까지 읽는 Provider는 상위 프로젝트의 설정이 신뢰될 때까지 하위 프로젝트에서 사용이 제한된다. 기존 프로젝트의 신뢰를 자동으로 확대하지 않는다.
