# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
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

## v0.11.0 · Provider와 모델별 사용량

### Phase C1 · 읽기 전용 카탈로그와 사용량 조합

- 기존 Daemon에 읽기 전용 카탈로그와 사용량 조합을 추가했다. 두 기능은 IPC에서 제공하며 Gateway의 필수 기능은 유지한다. 별도 제품이나 공유 DB, 새 네트워크 설정은 필요 없다. [조회 계약과 필터](README.md#사용량)를 참고한다.
- 기존 네 분류의 응답 구조와 원장 스키마를 유지한다. 조합 분류에서만 접근 가능한 행의 고유 조합마다 키를 한 번 만들고 같은 순회에서 버킷과 성능을 집계한다. 세션 표는 일치하는 턴을 먼저 고른 뒤 상위 세션에 합산한다.
- 카탈로그의 허용 필드와 경로 검사, IPC 선택 기능, 동일 모델을 쓰는 두 Provider, 프로젝트와 가져오기 범위, 하위 세션, 시간대와 주별 집계, 이전 응답과의 합계 일치, 브라우저의 ID 인코딩과 구형 Daemon 호환성을 합성 데이터로 시험했다.
- 로컬에서 C1 Go 단위 테스트를 SQLite FTS5 및 race 모드로 통과했다. 웹 단위 테스트 1,589건, lint와 빌드, 문서 링크 검사를 통과했다. 전체 Go race의 첫 실행은 임시 폴더 경로가 길어 Unix 소켓을 만들 수 없었다. 짧은 임시 경로에서 해당 시작 검사를 통과했다.
- 새 격리 프로필에 고정 OpenCode 네 버전을 설치하고 로컬 모의 응답과 합성 이력으로 원장 집계, 재시작 후 중복 방지와 수집기 복구를 확인했다. 실제 Daemon과 Gateway를 연결한 Chromium에서 사용량 검증 4건이 통과했다. 1440×900 키보드 조작과 390×844 터치 화면에서 조합 필터·합계·성능과 긴 이름 표시를 확인했다. 30일 차트는 마지막 날짜를 위한 폭을 확보하고 인접 날짜의 실제 표시 영역이 겹치지 않는지 검증한다. 두 화면의 전체·선택·성능 캡처는 저장소 밖에 보관했다.
- 이 단계는 자체 사용량 화면까지다. 미측정 성능을 보충하지 않으며 현재 컨텍스트와 원장 수집 상태는 조합별 지표가 아니다. 외부 결과 조회와 세션 모델 선택, 운영 전환은 별도 단계다. 사용자 프로필과 실제 유료·인증 모델을 사용하지 않았다.
