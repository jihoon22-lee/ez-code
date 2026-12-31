# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
| v0.14.2 | [docs/roadmap/v0.14.2.md](docs/roadmap/v0.14.2.md) | 3 |
| v0.14.1 | [docs/roadmap/v0.14.1.md](docs/roadmap/v0.14.1.md) | 1 |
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

## v0.15.0 · 계획

화면을 깔끔하게 정리하고, 기능과 기능 사이를 잇고, 같은 허락을 두 번 묻지 않게 한다. 자세한 내용은 [설계](docs/roadmap/v0.15.0-design.md)와 [구현 계획](docs/roadmap/v0.15.0-plan.md)에 있다.

### 배경

- 기능이 늘면서 세션 화면에 승인 하나가 여덟 곳에 반복되고, 목록은 화면 위에서 355px 아래에서 시작한다. 커밋, 검사, PR, 병합 사이의 다음 할 일은 사용자가 화면을 찾아가 이어야 한다.
- 보안을 이유로 넣은 확인 가운데 일부는 같은 일을 매번 다시 묻는다. 다른 프로젝트의 파일과 명령을 따로 허용하고, 붙여 보낼 때는 메시지마다 승인한 뒤 다시 전송해야 한다.

### 사용자가 정한 것

- 세션 화면부터 한 구역씩 디자인, 연결, 제한을 함께 고친다.
- 다른 프로젝트의 접근과 내용 보내기는 한 번 허락하면 기억하고 설정에서 취소한다.
- 프로젝트마다 ‘묻지 않고 진행’ 스위치를 둔다. 기본은 꺼 두고, 켜면 허락해 둔 다른 프로젝트에서도 묻지 않는다. 어느 폴더를 쓰는지 알 수 없는 명령도 묻지 않는 선택은 켤 때 미리 선택해 둔다.
- 끝까지 진행하고 화면을 한 번에 본다. AGENTS.md의 Milestone별 화면 검토는 v0.15.0에 한해 생략한다. 화면을 확인받은 뒤 게시하고 운영 인스턴스를 교체한다.

### Phase

| Phase | 내용 |
|---|---|
| 0 | 준비. v0.14.2 기록 이동, AGENTS.md의 두 문장, 화면을 재는 시험, 글자와 높이 기준 |
| 1 | 승인과 허락. 다른 프로젝트의 허락 기억, 모르는 명령, 붙여 보내기, 승인 카드(PR 2개) |
| 2 | 묻지 않고 진행 |
| 3 | 목록과 틀 |
| 4 | 대화와 입력창 |
| 5 | 일이 끝난 뒤. 변경 칩, 다음 버튼, 검사 실패, 새 Worktree에서 시작 |
| 6 | 화면 이동. 주소와 뒤로 가기 |
| 7 | 설정과 나머지. 저장소 신뢰, 등록 해제, Git Hook, 말 |
| 8 | 마무리. 전체 여정, 접근성, 성능, 문서, 화면 모아 보기 |
