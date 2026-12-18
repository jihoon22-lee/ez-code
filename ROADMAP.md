# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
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

## v0.10.2 · Provider 실행 환경과 세션 저장소

### Phase 1 · 경로 지정, 중복 차단 및 릴리스

- Provider 관리의 실행 환경 변수와 저장소 미리보기를 Daemon 기능 `provider-paths-v1`로 제공한다. 등록·편집 API의 `env`와 상속 변수 이름 목록 `allowEnv`를 구분한다. `POST /api/providers/preview`는 등록 없이 `sessionPath`와 존재 여부를 반환한다.
- 설정 파일을 공유하거나 실행 파일을 재사용할 수 있다. 등록과 시작 시 실제 DB 또는 세션 폴더가 겹치면 차단한다. 외부 OpenCode DB는 명시적으로 연결하며 버전 보호 기록은 인스턴스에 둔다.
- 격리 인스턴스의 OpenCode 2.6.3에서 두 저장소 동시 실행, 같은 DB 중복 등록 거부, 실행 파일 경로 교체와 재시작 후 기존 세션 유지를 확인했다. 경로 별칭·버전 보호·사용자명 치환을 Go 테스트로 검증했다.
- Pi 1.10.0 RPC와 OMP 19.8.0 ACP는 격리 프로필과 로컬 모의 모델로 세션 생성, 응답 스트리밍, 지정한 위치의 JSONL 조회를 검증했다. Pi의 별도 세션 경로와 OMP의 별도 에이전트 경로를 사용했다.
- 전체 프로젝트와 Provider 등록 화면을 세 종류의 실제 Provider가 실행 중인 상태에서 데스크톱과 모바일로 검증했다. 웹 빌드·테스트와 Go race 테스트를 통과했다.
- 첫 CI의 외부 등록 재실행 검사에서 Daemon이 계산한 `sessionPath`까지 CLI 입력으로 비교하는 문제가 드러났다. 이 필드는 비교에서 제외하고 사용자가 넣은 `env`는 유지했다. OpenCode 2.4.3으로 같은 CLI 명령을 다시 실행한 뒤 등록 파일이 바이트 단위로 동일함을 확인했다.
- 격리된 외부 DB 사본을 `OPENCODE_DB`로 연결하고 Daemon을 재시작한 뒤 같은 대화를 조회했다. 로컬 `sqlite_fts5` 빌드의 Go race 테스트도 통과했다.
- **한계** OMP 19.8.0은 세션 폴더만 바꾸면 재시작 후 ACP 복원이 실패해 해당 변수를 노출하지 않는다. 중복 검사는 동일 Daemon의 등록 범위에 적용한다. 여러 호스트의 동시 쓰기, NFS 잠금, 비공개 바이너리는 검증하지 않았다.
