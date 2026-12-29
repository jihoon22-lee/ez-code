# ez-code 사용성 후속 작업

[조사 기준 0a3d78d](https://github.com/jihoon22-lee/ez-code/commit/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77)에서 13개 영역의 64건을 확인했다. 첫 조사에서 코드만 검토한 B09·B12·B16·U03·H02는 [a433f58](https://github.com/jihoon22-lee/ez-code/commit/a433f58576d329cc7a66e2e1091bf7590544aa83)을 기준으로 추가 시험에서 재현했다. 항목별 주된 확인 방법은 격리 실행 22건, 격리 API 9건, 화면 컴포넌트 33건이다. 컴포넌트와 모의 응답 시험은 해당 조건을 검증하며 다른 환경에서의 발생 빈도를 나타내지 않는다.

OpenCode 2.3.2는 프로젝트 경계 검증에 사용한 환경 중 하나다. B03·B05·B06·B15에는 OpenCode 연동 조건이 있고, B09는 다른 Provider가 처리하는 응답의 수명도 다룬다. Git, 편집기, 프로젝트, 메시지, 예약, 업데이트 등은 기능별로 확인한다. 프로젝트 접근 동의와 파일·대화 내용 전달 동의는 구분한다.

## 착수 순서

G06은 GitHub 서버 등록과 함께 수정했다. 나머지 63건은 아래 묶음별로 검증 결과를 기록한다. P0는 저장 내용이나 대상을 잃을 수 있는 경우다. P1은 반복이나 덮어쓰기로 작업을 막는 문제, P2는 범위와 결과를 오인하게 하는 문제, P3는 안내와 조작의 일관성 문제다. 원래 조사 번호와 우선순위를 유지한다.

각 묶음은 직전 PR을 병합한 최신 main에서 분기한다. 코드 위치는 조사 시점에 고정한 링크다. 관련 번호는 같이 확인할 동작을 가리킨다. 변경 전 재현을 확인하고 수정한 후 같은 조건과 정상 조건을 모두 시험한다. 화면 변경은 격리 인스턴스의 데스크톱·모바일을 검토한다. 관련 Go race·웹 테스트, 버전별 계약 검증 결과와 한계를 ROADMAP에 남긴다. 병합 전 최신 커밋의 필수 CI를 확인한다.

- [GH · GitHub 서버와 목록](#gh) — G06
- [Q01 · Git 파일과 스태시 보존](#q01) — G01 · G04 · G02 · G03
- [Q02 · 한 번만 동의하는 내용 전달](#q02) — B01 · B02 · B04 · B13 · B17
- [Q03 · 프로젝트 경계와 승인 문구](#q03) — B03 · B05 · B06 · B09 · B14 · B15
- [Q04 · 등록·신뢰와 Worktree 안내](#q04) — I01 · B07 · B08 · B16 · W02
- [Q05 · 편집본과 파일 작업](#q05) — F01 · F02 · F03 · F04 · F05 · G05
- [Q06 · 설정 충돌과 수정본 보존](#q06) — N04 · P01 · P02 · P03
- [Q07 · 작업·메시지 초안과 참조](#q07) — W01 · M04 · M05 · M06
- [Q08 · 협업 세션과 확장 설정](#q08) — A03 · A04 · A01 · A02
- [Q09 · 전달 자료 조회와 한도](#q09) — B10 · B11 · B12
- [Q10 · 작성 중 한도 확인](#q10) — M01 · M02 · M03 · M07
- [Q11 · 업데이트와 기기 연결](#q11) — I02 · I03 · I04 · I05
- [Q12 · 예산과 사용량](#q12) — U01 · U02 · U03 · U04 · U05
- [Q13 · 검색 범위와 대화 이동](#q13) — N01 · N02 · N03 · H01 · H02
- [Q14 · 예약·터미널 상태](#q14) — S01 · S02 · T01 · T02

## GH

**GitHub 서버와 목록** · 서버별 저장소 식별자와 연결 권한을 구분한다. PR만 있는 이슈 페이지, 부분 조회와 실패를 함께 검증한다.

사내 서버와 GitHub.com에서 이름이 같은 저장소를 준비하고 기존 공개 저장소, 이전 Daemon, 두 브라우저를 회귀 시험한다.

### G06

**P2 · GitHub 목록이 첫 페이지에서 끝나는데 이슈가 전혀 없다고 보일 수 있음**

컴포넌트 · v0.14.2 수정·검증

[`GitHubPanel.tsx:43`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/GitHubPanel.tsx#L43) · [`workspace_github.go:309`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/workspace_github.go#L309)

- 관찰 — 첫 페이지에서 PR을 제외해 이슈는 없고 다음 페이지가 있는 응답을 모의로 제공했다. 두 번째 페이지에는 이슈를 넣었다. 화면은 ‘열린 이슈가 없습니다.’라고 표시했고 다음 페이지를 요청할 방법이 없었다. 목록은 한 번에 30건이며 세부 댓글과 검사도 각 20건까지만 읽는다.
- 변경 — 다음 페이지와 더 보기 동작을 연결한다. 필터 후 빈 페이지도 다음 조회를 제공한다. 댓글과 검사도 일부 결과 및 읽기 실패를 구분한다.
- 완료 조건 — 첫 30건이 PR이어도 다음 이슈를 찾을 수 있어야 한다. 페이지가 더 있으면 전체가 없다고 단정하지 않는다.
- 회귀 시험 — 첫 두 페이지에서 이슈를 모두 거른 뒤 세 번째 페이지를 불러온다. 추가 조회 거절 후 기존 행을 유지한 채 재시도하며 댓글·검사 제한을 표시한다.

## Q01

**Git 파일과 스태시 보존** · 파일을 읽을 수 없는 상태, 선택한 경로, 스태시 객체의 동일성을 서버와 화면에서 확인한다.

실제 임시 Git 저장소 두 개와 브라우저 두 창을 사용한다. 취소, 실패, 지연 시 작업 파일·인덱스·스태시 객체 ID를 전후 비교한다.

### G01

**P0 · 큰 Git 충돌 파일을 빈 내용으로 저장할 수 있음**

격리 실행 · v0.14.2 수정·검증

[`GitConflictResolver.tsx:67`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/GitConflictResolver.tsx#L67) · [`workspace_git_advanced.go:160`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/workspace_git_advanced.go#L160)

- 관찰 — 양쪽에서 약 588 KB씩 다른 줄을 만든 뒤 병합해 1,176,039바이트가 된 충돌 파일을 열었다. 크기 경고 없이 빈 편집창이 열렸고 ‘해결 저장 및 스테이징’을 누르자 성공했다. 작업 파일과 Git 인덱스의 해당 파일이 모두 0바이트가 됐다. 원본 브랜치의 커밋은 남아도 로컬 해결 작업이 유실될 수 있다.
- 변경 — 전체 작업본을 읽지 못했을 때 저장과 스테이징을 막고 원인을 알린다. 서버에서도 기존 파일 버전과 완전한 읽기를 확인한다. 삭제 충돌은 별대로 처리한다.
- 완료 조건 — 1 MiB 초과, 읽기 실패, 실제 빈 파일, 삭제 충돌을 구분한다. 읽지 못한 파일은 디스크와 인덱스가 모두 유지돼야 한다.
- 회귀 시험 — 읽기 직후 다른 창이 파일을 교체한 경우 저장을 거절하고 변경된 파일과 충돌 단계별 인덱스가 유지되는지 비교한다.

### G04

**P0 · 스태시 삭제 확인창에 표시된 항목과 실제 삭제 대상이 달라짐**

격리 실행 · v0.14.2 수정·검증

[`GitPanel.tsx:976`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/GitPanel.tsx#L976) · [`workspace_git_ops.go:1329`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/workspace_git_ops.go#L1329)

- 관찰 — 첫 스태시 first-draft의 삭제 확인창을 연 뒤 임시 Git 저장소에서 another-draft를 추가했다. 확인창은 여전히 첫 이름을 가리켰다. 확인 후 첫 스태시가 남고 새 스태시가 사라졌다. 화면은 바뀔 수 있는 순번만 보냈고 서버는 요청 시점의 순번을 해석했다.
- 변경 — 조회할 때부터 스태시의 커밋 ID를 함께 보유한다. 복원·삭제 직전 표시한 대상과 같은지 확인해 다르면 중지하고 목록을 갱신한다.
- 완료 조건 — 두 창에서 추가·삭제 순서를 바꿔도 표시한 대상 이외에는 손대지 않아야 한다. 불일치할 때만 다시 확인한다.
- 회귀 시험 — 같은 설명의 스태시 두 개를 만들어 순서를 바꾼다. 삭제 후 객체 ID로 처음 고른 것만 사라졌거나 둘 다 남았음을 확인한다.

### G02

**P1 · 충돌 파일 전환 중 이전 파일로 저장 요청이 감**

컴포넌트 · v0.14.2 수정·검증 · 관련 G01

[`GitConflictResolver.tsx:55`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/GitConflictResolver.tsx#L55)

- 관찰 — A를 연 뒤 B를 선택하고 B의 응답을 먼저 돌려줬다. A의 응답이 뒤늦게 도착하자 B가 선택된 채 A의 본문을 표시했다. B를 불러오는 동안에도 이전 저장 버튼이 눌렸다. B를 고친다고 생각해도 요청 본문의 경로와 스테이징 대상은 A였다. 네트워크 응답 순서를 제어해 요청까지 확인했다.
- 변경 — 선택 경로가 바뀌면 이전 조회를 취소하고 결과를 무시한다. 선택 경로와 읽은 경로가 같고 조회가 끝났을 때만 저장한다.
- 완료 조건 — A와 B의 응답 순서를 뒤집거나 조회를 지연해도 선택 경로 외에 저장 요청이 없어야 한다.
- 회귀 시험 — A 선택 후 B를 누르고 B 응답 전에 저장을 시도한다. 요청 본문의 경로와 원본 버전이 함께 바뀌기 전까지 이전 파일로 저장하지 않는다.

### G03

**P1 · 충돌 해결 중 보기 방식이나 파일을 바꾸면 입력이 사라짐**

격리 실행 · v0.14.2 수정·검증 · 관련 G01, G02

[`GitConflictResolver.tsx:70`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/GitConflictResolver.tsx#L70)

- 관찰 — 직접 해결안을 입력하고 블록 보기로 갔다가 돌아왔다. 다른 충돌 파일을 선택하고 되돌아오는 경우도 시험했다. 두 흐름 모두 내 문장이 없어지고 충돌 마커가 다시 나타났다. 경고가 없었다.
- 변경 — 경로와 파일 버전별로 편집본을 보존한다. 블록으로 변환할 수 없을 때는 직접 편집본을 유지하고 폐기할 때만 확인한다.
- 완료 조건 — 보기 전환, 파일 왕복, 다시 불러오기와 패널 닫기에서 직접 편집 및 블록 선택을 보존한다.
- 회귀 시험 — 블록을 직접 합친 뒤 보기 모드를 두 번 전환한다. 취소와 명시적 폐기를 각각 실행해 편집본과 디스크 상태를 비교한다.

## Q02

**한 번만 동의하는 내용 전달** · 동의가 필요한 자료, 메시지와 진행 중인 요청을 일치시킨다. 승인 후에는 해당 입력에만 한 번 적용한다.

두 브라우저와 두 프로젝트로 순서를 뒤집어 승인·거절·만료·재시도를 시험한다. 실제 전달 횟수와 응답 대기 수를 대조한다.

### B01

**P1 · 같은 파일을 다시 전달하면 새 승인을 해도 계속 다시 물음**

격리 실행 · v0.14.2 수정·검증

[`boundary-transfers.ts:23`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/store/boundary-transfers.ts#L23) · [`project-boundary.ts:210`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/lib/project-boundary.ts#L210)

- 관찰 — 한 세션에서 타 프로젝트의 같은 파일을 두 번 첨부했다. 최초 승인으로 한 번 전송한 뒤 두 번째 메시지를 두 차례 더 승인했다. 브라우저가 매번 이미 쓴 첫 승인 번호를 보내 재전송이 계속 거절됐다. 가장 최근 승인 번호를 넣은 대조 전송은 성공했다. 일회성 승인 목록은 페이지에서 최대 15분 유지된다.
- 변경 — 소비한 번호를 즉시 제외하고 새 메시지에 맞는 최신 미사용 승인만 연결한다. 응답을 잃은 동일 요청은 전송 영수증으로 구분한다.
- 완료 조건 — 첫 메시지와 둘째 메시지에 각각 한 번만 동의하면 각각 한 번만 전달돼야 한다. 사용한 동의 재사용은 계속 거절한다.
- 회귀 시험 — 승인 뒤 같은 파일을 같은 세션에 두 번 요청한다. 두 번째 요청에 첫 번째 승인 ID가 들어가지 않고 재전송에도 소비 횟수가 하나인지 본다.

### B02

**P1 · 다른 기기에서 승인하면 작성 화면에서 다시 승인해야 함**

격리 실행 · v0.14.2 수정·검증 · 관련 B01

[`ProjectBoundary.tsx:60`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/ProjectBoundary.tsx#L60) · [`boundary-transfers.ts:13`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/store/boundary-transfers.ts#L13)

- 관찰 — 데스크톱에서 파일 전송 요청을 열고 별도 모바일 브라우저에서 이번만 허용했다. 데스크톱에서 카드가 사라진 뒤 원문을 재전송했다. 승인 결과는 버튼을 누른 페이지의 메모리에만 남았다. 작성 페이지는 승인 번호 없이 재전송했고 새 요청이 생겼다.
- 변경 — 동일한 대기 요청과 원래 메시지에만 승인을 연결하고 작성 기기에 진행 가능 상태를 돌려준다. 임의의 다른 초안에는 적용하지 않는다.
- 완료 조건 — 다른 기기에서 동의해도 원래 메시지에만 한 번 적용된다. 취소와 만료는 두 기기에 반영한다.
- 회귀 시험 — 두 화면이 같은 승인 요청을 열고 한쪽에서 먼저 처리한다. 응답 순서를 바꿔도 작성 중인 다른 입력에 동의가 옮겨지지 않아야 한다.

### B04

**P1 · 파일 세 개를 전달하려면 네 번 보내고 세 번 승인해야 함**

격리 실행 · v0.14.2 수정·검증 · 관련 B01, B02

[`boundary_transfers.go:229`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/boundary_transfers.go#L229) · [`ProjectBoundary.tsx:191`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/ProjectBoundary.tsx#L191)

- 관찰 — 다른 프로젝트의 파일 세 개를 한 메시지에 붙였다. 하나를 선택할 때마다 선택창이 닫히고 한 번 보낼 때마다 다음 한 개만 확인했다. 응답이 409, 409, 409, 202 순서였다. 사용자는 몇 번 남았는지 알 수 없다.
- 변경 — 다중 선택을 지원하고 해당 메시지에서 전달할 파일과 출처를 한 화면에 모두 보여 준다. 사용자가 선택한 항목만 일회성으로 함께 확인한다.
- 완료 조건 — 한 번의 검토로 표시된 항목만 한 번 전달한다. 내용 전달과 프로젝트 접근 허용은 계속 분리한다.
- 회귀 시험 — 세 자료 중 하나를 승인 직전에 바꾼다. 기존 승인이 바뀐 자료에 적용되거나 나머지 두 건이 중복 전달되지 않아야 한다.

### B13

**P1 · 실제 전달 승인 카드가 남았는데 ‘응답 필요’는 0건**

격리 실행 · v0.14.2 수정·검증 · 관련 B01

[`Composer.tsx:986`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/Composer.tsx#L986) · [`ProjectBoundary.tsx:49`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/ProjectBoundary.tsx#L49)

- 관찰 — 외부 파일을 선택해 문서 전달 요청 하나를 만들고 상단 응답 목록과 다른 모바일 브라우저에서 확인했다. 세션 안에는 한 건이 남았지만 전체 응답 목록은 없다고 표시했다. 모바일에서도 해당 세션을 찾아 열어야 했다.
- 변경 — 전달 대기를 다른 권한과 구별해 전체 목록과 세션에 반영하고 해당 원문으로 연결한다. 원문은 자동 전송하지 않는다.
- 완료 조건 — 대기·거절·승인·만료 시 데스크톱과 모바일의 건수가 일치한다. 프로젝트 권한으로 내용 전달을 대신하지 않는다.
- 회귀 시험 — 권한 요청과 내용 전달 요청을 한 건씩 동시에 둔다. 하나를 처리하면 모든 화면에서 한 건만 남는다.

### B17

**P2 · 처음으로 내용 전달 동의를 기다리는 정상 절차가 ‘전송 실패’로 두 번 표시됨**

격리 실행 · v0.14.2 수정·검증 · 관련 B01, B13

[`Composer.tsx:700`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/Composer.tsx#L700) · [`pending-prompts.ts:426`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/store/pending-prompts.ts#L426)

- 관찰 — 다른 프로젝트 파일을 처음 붙여 전송했다. 같은 화면에 전달 승인 카드, 실패한 메시지의 다시 시도 버튼, 전송 실패 알림이 동시에 나타났다. 고장이 난 것인지 답변을 기다리는 것인지 구분하기 어렵다. 승인 전과 후에 서로 다른 전송 버튼이 함께 보일 수 있다.
- 변경 — 승인을 기다리는 상태를 전송 오류와 구분하고 원래 메시지 옆에 한 가지 진행 동작을 제공한다. 거절과 실제 전송 실패도 구분한다.
- 완료 조건 — 첫 승인 대기는 실패 알림을 띄우지 않는다. 승인과 거절 모두 같은 메시지에 연결되고 중복 전송되지 않는다.
- 회귀 시험 — 승인 대기와 실제 서버 오류를 연달아 만든다. 대기 중에는 카드 하나만, 오류에는 해당 메시지에 대한 재시도 하나만 보여야 한다.

## Q03

**프로젝트 경계와 승인 문구** · 명령어와 실제 경로를 구분하고 사용자가 허용하는 범위와 수명을 정확히 표시한다.

경로 훅은 격리한 OpenCode 2.3.2와 고정 버전에서 비교한다. 공통 승인 카드는 지원하는 Provider별 결정과 수명을 대조한다. Native의 거절·질문을 유지한다.

### B03

**P1 · 하위 프로젝트 이름과 같은 Git 하위 명령이나 검색어를 경로로 인식**

격리 실행 · v0.14.2 수정·검증

[`project_boundary_paths.go:118`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/project_boundary_paths.go#L118) · [`project_scope_hook.go:255`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/project_scope_hook.go#L255)

- 관찰 — status, log, branch, main이라는 별도 프로젝트를 하위 폴더로 등록했다. git status --short, git log -1 --oneline, git branch --show-current, grep -F main README.md를 실행했다. 네 경우 모두 다른 프로젝트 접근 승인이 떴고 계속 허용 선택지도 보였다. 등록 전 git status에는 없었다. 실제 ls status의 대상은 status 폴더였다.
- 변경 — 명령어 문법에서 하위 명령, 검색어와 경로 피연산자를 구분한다. 대상이 불확실하면 영구 허용 후보를 만들지 않는다.
- 완료 조건 — 단순 명령·검색어에서는 오탐이 없어야 한다. 실제 경로 인자, 여러 경로, 리디렉션은 각각 확인한다.
- 회귀 시험 — status, log, branch, main을 하위 프로젝트로 등록한다. git status와 grep 검색어는 구분하고 실제 하위 파일 인자는 승인 대상으로 남긴다.

### B05

**P2 · 형제 프로젝트만 있어도 단순 동적 표현마다 대상을 모른다고 확인**

격리 실행 · v0.14.2 수정·검증 · 관련 B03

[`project_scope_hook.go:142`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/project_scope_hook.go#L142) · [`project_boundary_paths.go:107`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/project_boundary_paths.go#L107)

- 관찰 — 다른 프로젝트가 형제 폴더에만 있는 상태에서 ls *.md, echo $(pwd), printf '%s' "$PWD/README.md"를 보냈다. 모두 대상 프로젝트 이름 없이 이번만 허용과 거절이 표시됐다. 불확실한 경로를 보호하는 정책과 평범한 표현을 분석하지 못하는 문제가 겹친다.
- 변경 — 해석을 확실하게 할 수 있는 단순 표현만 좁게 판정하고 나머지는 원인 토큰과 직접 경로 사용 예시를 안내한다.
- 완료 조건 — 임의의 치환을 실행해 추측하지 않는다. 실제 대상이 불분명한 패턴과 혼합 명령의 확인을 유지한다.
- 회귀 시험 — 동적 표현을 실행하지 않고 판단할 수 있는 경우와 판단할 수 없는 경우를 나눠 기록한다. 후자는 한 번의 확인을 유지한다.

### B06

**P2 · 셸을 허용한 경로도 이동하면 별도 파일 접근 승인이 뜰 수 있음**

격리 실행 · v0.14.2 수정·검증 · 관련 B03

[`project_scope_hook.go:271`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/project_scope_hook.go#L271) · [`AttentionCard.tsx:90`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/AttentionCard.tsx#L90)

- 관찰 — A에서 B로 셸 명령만 계속 허용했다. 같은 경로의 절대 경로 cat은 조용했지만 cd로 이동 후 읽는 명령은 external_directory를 요청했다. 이전 동의가 사라진 것으로 오해하기 쉽다. 실제로는 디렉터리 접근과 셸 권한이 분리돼 있다.
- 변경 — 첫 확인과 후속 요청에서 필요한 별도 권한과 이미 허용한 종류를 알려 준다. 파일 권한을 임의로 추가하지 않는다.
- 완료 조건 — 셸만 허용한 경우 추가 확인의 이유가 보이고 두 작업을 명시적으로 선택하면 해당 범위 안에서만 반복되지 않는다.
- 회귀 시험 — 셸 전용 허용 뒤 같은 대상의 디렉터리 접근을 요청한다. 추가 카드에서 어떤 권한이 남았는지 확인하고 취소 시 기존 허용 범위를 대조한다.

### B09

**P2 · 일부 Provider에서 ‘항상 허용’의 실제 수명은 현재 세션**

컴포넌트 · v0.14.2 수정·검증 · 추가 재현

[`AttentionCard.tsx:556`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/AttentionCard.tsx#L556) · [`provider_codex_approvals.go:150`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/provider_codex_approvals.go#L150)

- 관찰 — Codex의 명령 승인과 Claude Code의 제안 규칙에서 앱이 만드는 세션 범위 문구를 승인 카드에 넣었다. ‘항상 허용…’을 눌러 ‘앞으로 묻지 않고 허용됩니다’ 안내와 저장 요청을 확인했다. 화면은 always를 보냈다. Go 변환 시험에서 Codex는 acceptForSession, Claude Code는 destination=session으로 처리했다. 범위 설명에는 세션이 표시되지만 버튼과 확인 문구만 보면 이후 세션에도 적용된다고 기대할 수 있다. 실제 계정으로 실행하지 않았다.
- 변경 — Provider가 보장하는 수명에 맞춰 ‘이번 실행’과 ‘이 세션에서 허용’을 구분한다. 장기 허용은 실제로 저장되는 경우만 사용한다.
- 완료 조건 — 각 Provider의 응답 범위와 첫 버튼, 확인창, 저장 후 문구가 일치한다. 사용자 프로필을 수정하지 않는다.
- 회귀 시험 — 일반 명령 카드부터 시작한다. 같은 세션과 새 세션의 후속 요청을 각 Provider의 응답 기록과 대조한다.

### B14

**P3 · 권한 카드가 제공하지 않는 단축키를 상단에서 안내**

격리 실행 · v0.14.2 수정·검증 · 관련 B09

[`AttentionModal.tsx:27`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/AttentionModal.tsx#L27) · [`permission-hotkeys.ts:35`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/lib/permission-hotkeys.ts#L35)

- 관찰 — 프로젝트 경계 승인 카드를 전체 응답 목록에서 열고 안내된 A를 눌렀다. 설명에는 A(항상)가 있지만 해당 카드는 항상 허용을 제공하지 않아 반응이 없다. 실제 가능한 세션 단축키 S는 카드에만 표시된다.
- 변경 — 현재 첫 카드가 지원하는 동작으로 설명을 만든다. 프로젝트 장기 동의는 범위 검토와 명시적 확인을 유지한다.
- 완료 조건 — 기본 승인, 프로젝트 경계, 이번만 가능, 질문 전용 상태의 단축키 문구가 실제 행동과 일치한다.
- 회귀 시험 — 배너에 표시된 단축키를 실제로 누른다. 제공하지 않는 결정을 전송하지 않고 텍스트 입력 중인 키가 승인을 발생시키지 않는지 본다.

### B15

**P3 · 배포판 검증과 실제 경로 정밀 검사 결과가 서로 다르게 보임**

격리 API · v0.14.2 수정·검증 · 관련 B03

[`project_scope.go:708`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/project_scope.go#L708) · [`ProjectBoundary.tsx:433`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/ProjectBoundary.tsx#L433)

- 관찰 — 공식 OpenCode 2.3.2로 외부 Provider의 경계 전용 플러그인을 켰다. Provider는 미검증, 해당 프로젝트는 한 경로 정밀 검사와 다른 한 경로 첫 실행 대기였다. 각 표시는 다른 대상을 설명하며 사유 문장도 있다. 같은 ‘프로젝트 경계’ 용어를 써서 검사가 전혀 안 되는 것으로 오해할 수 있다.
- 변경 — 배포판 자동 검증 여부와 작업 경로별 검사 상태를 제목부터 나누고 현재 경로의 확인 수단을 바로 연결한다.
- 완료 조건 — 버전 자동 검증 여부를 바꾸지 않고 실제 경로의 검사 상태를 독립적으로 이해할 수 있어야 한다.
- 회귀 시험 — 버전 검증 외부인 경로와 검사 준비 중 경로를 같은 Provider 아래에 둔다. 훅이 확인된 경로만 상태가 달라지는지 본다.
- 추가 확인 — 외부로 등록한 공식 OpenCode 2.3.2의 기본 상태에서는 PR 생성·CI 확인·병합은 작동하고, 완료 조건 검토용 읽기 전용 세션은 지원하지 않는 것으로 표시됐다. 2.6.7 고정 바이너리에서는 읽기 전용 세션의 검토까지 확인했다. 이 두 기능의 지원 여부와 경로 정밀 검사 상태를 구분한다.

## Q04

**등록·신뢰와 Worktree 안내** · 어디서 등록하든 사용자 선택을 지키고 다른 경로의 신뢰와 등록 해제 영향을 알려 준다.

Git 공통 디렉터리를 공유하는 Worktree, 독립 복제본과 일반 폴더를 준비한다. 동의 전후와 세션 활성 상태별로 시험한다.

### I01

**P1 · 처음 등록하는 경로에 따라 저장소 설정 신뢰 선택이 달라짐**

컴포넌트 · v0.14.2 수정·검증

[`OnboardingWizard.tsx:102`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/OnboardingWizard.tsx#L102) · [`AddProjectModal.tsx:273`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/AddProjectModal.tsx#L273)

- 관찰 — 시작 마법사의 프로젝트 등록을 모의 화면에서 눌렀다. 경로 입력만 보이는데 등록 요청에는 신뢰 동의가 포함됐다. 일반 추가 화면은 필요할 때 신뢰를 묻는다. 등록 방법에 따라 사용자가 선택할 수 있는 범위가 다르다. 아래에서 다시 설정을 바꾸려면 등록 해제까지 필요하다.
- 변경 — 첫 등록과 일반 등록에서 같은 신뢰 선택 화면을 사용한다. 사용자가 선택하지 않은 동의는 만들지 않고 신뢰가 필요한 시점에 영향을 설명한다.
- 완료 조건 — 등록 경로별로 같은 선택이 같은 결과를 내야 한다. 사용자의 실제 설정이나 정책을 바꾸지 않고 모의 등록으로 비교한다.
- 회귀 시험 — 같은 임시 폴더를 첫 실행, 일반 추가, 가져오기로 각각 선택한다. 명시하지 않은 신뢰가 요청에 들어가면 실패로 처리한다.

### B07

**P2 · 자식 프로젝트 신뢰를 마쳤는데 시작 시점에 부모 설정 신뢰로 막힘**

격리 API · v0.14.2 수정·검증 · 관련 I01

[`config_trust.go:301`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/config_trust.go#L301) · [`DraftSessionPane.tsx:152`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/DraftSessionPane.tsx#L152)

- 관찰 — 프로젝트 설정을 읽는 Provider에서 신뢰한 자식을 신뢰 미결인 부모 아래 등록했다. 부모에 별도 설정 파일이 없어도 세션 생성이 409로 거절됐다. 서버 메시지는 부모를 지목하지만 자식의 시작 화면은 현재 프로젝트의 동의만 미리 확인한다.
- 변경 — 시작 전에 상위 프로젝트의 설정 신뢰가 필요한지 확인해 해당 설정으로 연결한다. 가능한 경우 저장소 설정을 읽지 않는 선택지도 설명한다.
- 완료 조건 — 부모를 자동 신뢰하지 않고 영향받는 Provider와 진행 경로가 시작 전에 보여야 한다.
- 회귀 시험 — 하위만 신뢰한 채 상위의 설정 유무를 바꿔 새 대화를 연다. 안내된 경로와 실제로 읽는 경로가 일치하는지 본다.

### B08

**P2 · 등록 해제 시 함께 사라지는 접근 허용을 미리 알기 어려움**

격리 API · v0.14.2 수정·검증 · 관련 W02

[`projects.go:650`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/projects.go#L650) · [`project_management.go:375`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/project_management.go#L375)

- 관찰 — 대상 프로젝트를 해제했다. 출발 프로젝트 허용은 1건에서 0건이 됐다. 확인창은 로컬 파일과 이력 보존 등을 설명한다. 의도대로 이전 동의가 폐기된다. 다시 등록할 때 왜 재승인이 필요한지 연결하기 어렵다.
- 변경 — 기존 해제 확인창에 영향받는 연결 수와 재등록 시 재동의를 명시한다. 경로 분리와 Provider 삭제에도 해당 범위를 표시한다.
- 완료 조건 — 동의를 복구하거나 추가 확인창을 늘리지 않고 영향을 미리 설명한다.
- 회귀 시험 — 허용의 출발과 대상 양쪽에서 등록 해제를 시도하고 취소한다. 취소 시 허용은 유지되고 확정 후 다시 등록할 때 되살아나지 않아야 한다.

### B16

**P2 · 저장소 설정 신뢰만 거두려 해도 프로젝트를 해제하고 다시 등록해야 함**

격리 API · v0.14.2 수정·검증 · 추가 재현 · 관련 I01, B07

[`project-trust.ts:98`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/lib/project-trust.ts#L98) · [`project_management.go:155`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/project_management.go#L155)

- 관찰 — 임시 프로젝트에서 저장소 설정 신뢰를 켠 뒤 다른 설정은 그대로 두고 같은 API에 configTrusted=false를 보냈다. 활성화는 성공했고 철회는 HTTP 400으로 거절됐다. DB에 신뢰가 유지됐다. 현재는 프로젝트를 해제하고 다시 등록해야 하며 이 과정에서 프로젝트 간 허용도 제거된다.
- 변경 — 안전하게 재검증할 수 있는 시점에 신뢰만 철회하는 별도 동작을 검토한다. 그 전에는 영향 범위와 대기 이유를 함께 안내한다.
- 완료 조건 — 활성 작업을 임의로 멈추지 않는다. 실제로 설정을 적용하지 않게 된 상태를 확인한 뒤 완료를 표시한다.
- 회귀 시험 — 작업 중 철회와 정상 종료 뒤 철회를 비교한다. 신뢰를 거둔 뒤에도 등록 정보와 대화·작업·허용 목록은 유지돼야 한다.

### W02

**P2 · 다른 저장소가 별도 프로젝트로 추가됐는데 Worktree가 연결됐다고 안내**

격리 실행 · v0.14.2 수정·검증

[`ProjectSettingsModal.tsx:101`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/ProjectSettingsModal.tsx#L101) · [`projects.go:523`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/projects.go#L523)

- 관찰 — alpha 설정에서 같은 저장소의 Worktree를 추가하는 입력란에 별도 테스트 저장소 gamma를 선택했다. 화면은 연결 성공을 알렸지만 alpha의 작업 경로 수는 그대로였고 gamma가 별개 프로젝트로 등록됐다. 두 저장소를 분리하는 것은 올바른 동작이다.
- 변경 — 대상 프로젝트가 다르면 별도 등록으로 바뀐다는 안내와 확인을 먼저 제공한다. 완료 문구는 서버가 돌려준 실제 프로젝트와 경로를 사용한다.
- 완료 조건 — 같은 저장소의 Worktree, 다른 복제본, 일반 폴더를 구분하고 어디에 추가됐는지 보여 준다.
- 회귀 시험 — 다른 복제본을 추가한다. 응답이 명시한 프로젝트 ID로 이동하고 원 프로젝트의 Worktree 개수가 바뀌지 않는지 본다.

## Q05

**편집본과 파일 작업** · 여러 탭의 초안, 실제 경로와 변경 시점을 함께 확인한다. 읽기·쓰기 한도와 실패 안내를 맞춘다.

두 브라우저의 같은 파일 및 다른 파일을 교차 편집한다. 취소와 거절 뒤 버퍼·경로·디스크·Git 인덱스가 유지되는지 본다.

### F01

**P1 · 뒤에 열린 탭의 미저장 편집본이 삭제 경고에서 빠짐**

컴포넌트 · v0.14.2 수정·검증

[`FilesPanel.tsx:1394`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/FilesPanel.tsx#L1394)

- 관찰 — script.sh를 수정한 뒤 query.sql을 선택하고 트리에서 script.sh를 삭제했다. 활성 탭에서 같은 절차도 비교했다. 일반 영구 삭제 경고는 있었다. 비활성 탭일 때만 미저장 내용 안내가 빠졌고 확인 후 편집본과 탭이 사라졌다.
- 변경 — 모든 탭에서 삭제 경로와 하위 경로의 미저장 상태를 모아 기존 확인창 한 곳에 표시한다.
- 완료 조건 — 활성·비활성 탭 모두 미저장 편집본 경고가 있어야 하고 취소 시 전부 유지돼야 한다.
- 회귀 시험 — 비활성 탭 두 개를 같은 폴더에서 수정한 뒤 상위 폴더를 삭제해 본다. 무관한 탭의 변경은 경고와 삭제에서 제외한다.

### F02

**P1 · 비활성 편집본이 이름 변경 전 경로에 남음**

컴포넌트 · v0.14.2 수정·검증 · 관련 F01

[`FilesPanel.tsx:762`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/FilesPanel.tsx#L762)

- 관찰 — 미저장 script.sh를 다른 탭 뒤에 두고 트리에서 foo.sh로 변경했다. 이름 변경 요청은 나갔지만 편집본은 script.sh에 남았다. 계속 편집하거나 저장할 대상이 불명확하다.
- 변경 — 변경 전 경로 및 하위의 모든 버퍼를 확인해 새 경로로 함께 옮긴다. 지원하지 못하면 저장하거나 취소할 수 있게 한다.
- 완료 조건 — 폴더 이름 변경과 단일 파일 변경 모두 이후 저장 대상이 새 경로와 일치해야 한다.
- 회귀 시험 — 이름 변경 뒤 예전 경로를 새 파일로 다시 만든다. 편집본을 저장해도 새로 생긴 파일이 그대로인지 확인한다.

### F03

**P2 · 다른 탭에서 변경된 파일을 다시 열어도 옛 내용이 보임**

컴포넌트 · v0.14.2 수정·검증 · 관련 F01, F02

[`FilesPanel.tsx:202`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/FilesPanel.tsx#L202)

- 관찰 — 수정하지 않은 script.sh가 뒤에 있을 때 외부 변경 알림을 보냈다. 다시 선택했을 때 재조회가 없었고 이전 본문이 표시됐다. 에이전트가 변경한 파일을 예전 내용으로 검토하거나 편집할 수 있다. 저장 시 파일 버전 검사는 남아 있다.
- 변경 — 변경 알림과 재연결 시 비활성 탭도 갱신 대상으로 표시한다. 활성화하면 변경을 확인하고 미저장본은 비교를 제공한다.
- 완료 조건 — 미저장 탭은 그대로 두고 깨끗한 탭은 변경된 내용 또는 삭제 상태를 반영한다.
- 회귀 시험 — 외부 편집 뒤 같은 경로를 다시 연다. 변경한 탭과 변경하지 않은 탭을 별도로 시험하고 새 요청이 더 늦게 끝난 경우도 비교한다.

### F04

**P2 · 저장에 성공한 파일이 다시 열 때 읽기 전용으로 바뀜**

격리 API · v0.14.2 수정·검증

[`workspace_file_write.go:44`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/workspace_file_write.go#L44) · [`workspace_files.go:217`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/workspace_files.go#L217)

- 관찰 — 작은 파일을 연 뒤 1,000,000바이트 일반 텍스트로 저장했다. 다시 열면 262,144바이트만 조회되고 버전 정보는 없다. 쓰기 한도는 1 MiB, 미리보기는 256 KiB다. 큰 편집을 끝낸 뒤 같은 앱에서 다음 수정을 못 할 수 있다.
- 변경 — 전체 읽기를 명시적으로 지원하거나 편집 한도와 재열기 제한을 저장 전에 알린다. 부분 내용으로 저장하는 동작은 계속 막는다.
- 완료 조건 — 256 KiB 전후 파일에서 저장 후 재열기 가능 여부와 안내가 일치해야 한다.
- 회귀 시험 — 한도 직전 파일에 한 글자를 더 입력한다. 작업이 허용되면 다시 열어 편집하고, 거절되면 입력이 남아 있는지 확인한다.

### F05

**P2 · 같은 용량이라도 줄바꿈이 많은 파일만 형식 오류로 거절됨**

격리 API · v0.14.2 수정·검증 · 관련 F04

[`workspace_file_write.go:44`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/workspace_file_write.go#L44) · [`server.go:164`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/server.go#L164)

- 관찰 — 각각 1,000,000바이트인 단일 행과 여러 행을 기존 파일에 저장했다. 전자는 성공했고 후자는 요청 형식 오류가 났다. JSON으로 표현할 때 길어지는 문자를 본문 한도가 수용하지 못한다. 실제 텍스트가 안내된 크기 이하여도 저장을 거절한다.
- 변경 — 전송 표현과 실제 UTF-8 본문의 크기 제한을 따로 검증하고 한도에 맞는 오류를 표시한다.
- 완료 조건 — 동일한 바이트의 줄바꿈, 인용 부호, 한글, 한 줄을 비교하고 초과 시 명확히 안내한다.
- 회귀 시험 — 전송 표현의 길이와 실제 파일 크기를 따로 측정한다. 허용한 파일은 다시 불러와 원본 바이트와 비교한다.

### G05

**P2 · 스태시 목록과 파일 트리 조회 실패가 비어 있는 상태처럼 보임**

격리 실행 · v0.14.2 수정·검증 · 관련 G04

[`GitPanel.tsx:173`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/GitPanel.tsx#L173) · [`workspace_git_ops.go:1320`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/workspace_git_ops.go#L1320)

- 관찰 — 스태시와 파일이 있는 프로젝트에서 해당 목록 요청만 503으로 응답했다. 정상 응답으로 바꿔 다시 열면 첫 스태시가 보였다. 스태시가 없다고 표시됐고 파일 패널은 비어 있었다. 일부 Git 명령 오류도 서버가 빈 배열로 바꾼다.
- 변경 — 실패와 성공한 빈 목록을 구별하고 이전 정보에는 마지막 확인 시점을 표시한다. 새로고침 시 열려 있는 스태시도 다시 읽는다.
- 완료 조건 — 실패와 빈 저장소가 다른 문구로 보이고 불확실한 항목으로 삭제·복원을 진행하지 않는다.
- 회귀 시험 — 스태시 조회만 실패시킨다. 이전 항목의 파괴적 조작이 비활성 상태인지 보고 정상화 후 목록을 다시 읽는다.

## Q06

**설정 충돌과 수정본 보존** · 동시 편집으로 다른 값이 덮이지 않게 하고 저장하지 않은 변경을 보호한다.

모의 Provider와 설정 사본 두 개를 사용한다. 같은 필드와 다른 필드의 교차 저장, 거절, 닫기와 재열기를 비교한다.

### N04

**P1 · 두 창에서 서로 다른 설정을 바꾸면 먼저 저장한 값이 되돌아감**

격리 실행 · v0.14.2 수정·검증

[`ProjectSettingsModal.tsx:37`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/ProjectSettingsModal.tsx#L37) · [`project_management.go:125`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/project_management.go#L125)

- 관찰 — 두 브라우저에서 alpha 설정을 열었다. 처음 창에서 표시 이름을 바꿨고 다른 창은 실시간으로 제목만 갱신됐다. 다른 창에서 즐겨찾기만 선택해 저장했다. 새 이름이 원래 alpha로 돌아갔다. 두 번째 창은 수정하지 않은 이름과 기본 Provider·모델·모드도 전송했다. 실제로 되돌아간 것을 확인한 값은 이름이다.
- 변경 — 사용자가 바꾼 항목만 전송하고 나머지는 최신 상태를 반영한다. 같은 항목을 동시에 수정한 경우에만 충돌을 표시한다.
- 완료 조건 — 다른 창의 이름과 현재 창의 즐겨찾기를 모두 보존한다. 같은 항목의 경합에서 무조건 덮어쓰지 않는다.
- 회귀 시험 — 두 창에서 같은 설정을 서로 다른 값으로 저장한다. 충돌을 안내하고 사용자가 고르기 전에 둘째 창의 초안을 잃지 않아야 한다.

### P01

**P1 · 두 화면에서 설정을 편집하면 나중 저장이 먼저 저장한 변경을 덮을 수 있음**

컴포넌트 · v0.14.2 수정·검증 · 관련 N04

[`ProviderManagerView.tsx:177`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/ProviderManagerView.tsx#L177) · [`provider_config.go:283`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/provider_config.go#L283)

- 관찰 — 테스트 설정을 불러와 수정한 뒤 모의 요청을 확인했다. 저장 시 파일명과 내용만 보내고 원본 버전은 보내지 않았다. 서버는 쓰기를 직렬화한다. 동시에 쓰는 동작을 순서대로 처리해도 사용자가 열어 두었던 원본과 현재 파일이 다름을 구분하기 어렵다. 실제 사용자 설정은 변경하지 않았다.
- 변경 — 불러올 때 파일 버전을 함께 받아 저장 직전에 비교하고 충돌하면 내 편집본을 유지한 채 비교하게 한다.
- 완료 조건 — 두 화면에서 같은 원본을 열고 첫 화면만 저장한 뒤 둘째 화면에서 바로 덮어쓰지 못해야 한다.
- 회귀 시험 — 저장 요청 직전 다른 창에서 설정을 바꾼다. 변경한 원본을 기준으로 다시 읽거나 검토할 때까지 첫 저장을 보존한다.

### P02

**P2 · 등록할 수 있는 JSONC 설정도 주석이 있으면 앱에서 저장할 수 없음**

컴포넌트 · v0.14.2 수정·검증 · 관련 P01

[`ProviderForm.tsx:179`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/ProviderForm.tsx#L179) · [`ProviderManagerView.tsx:163`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/ProviderManagerView.tsx#L163)

- 관찰 — 주석이 들어 있는 모의 JSONC 파일을 설정 편집기에 열었다. 저장 시 문법 오류가 나고 요청이 전송되지 않았다. 설정 경로는 JSONC를 허용하지만 화면과 저장 코드는 엄격한 JSON으로만 다룬다. 파일명도 기본 JSON 이름으로 보일 수 있다.
- 변경 — 형식을 읽을 때 확인해 주석을 유지하는 편집을 제공하거나 열 때부터 읽기 전용과 이유를 표시한다.
- 완료 조건 — 주석과 설정 순서를 보존한다. 지원하지 않는 형식은 사용자가 편집을 시작하기 전에 안내한다.
- 회귀 시험 — 줄 주석·블록 주석과 인용된 URL을 함께 넣는다. 지원하는 필드만 수정하고 저장 전후의 무관한 설정 차이를 검사한다.

### P03

**P2 · Provider 설정 편집 도중 창을 닫으면 입력이 사라짐**

컴포넌트 · v0.14.2 수정·검증 · 관련 P01

[`ProviderManagerView.tsx:403`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/ProviderManagerView.tsx#L403)

- 관찰 — 테스트 설정 내용을 바꾸고 Esc로 창을 닫은 다음 다시 열었다. 변경한 문구가 경고 없이 사라졌다. 서버에 저장된 값만 다시 보였다.
- 변경 — 민감할 수 있는 설정을 별도 저장소에 남기지 말고 수정이 있을 때만 현재 화면에서 계속 편집할 선택지를 준다.
- 완료 조건 — 변경 없는 창은 바로 닫고, 변경이 있으면 취소할 수 있어야 한다.
- 회귀 시험 — 설정 변경 뒤 닫기·Esc·바깥 클릭과 저장 실패를 비교한다. 취소했을 때 편집값과 현재 Provider가 유지되는지 확인한다.

## Q07

**작업·메시지 초안과 참조** · 초안이 속한 프로젝트와 원본 참조를 보존하고 대기열의 지원 여부를 반영한다.

프로젝트 두 개, 새 대화와 기존 대화, 두 창에서 초안을 바꾼다. 복원 후 화면의 참조와 실제 전송된 참조를 대조한다.

### W01

**P1 · A에서 쓰던 작업이 B의 새 작업 입력창에 들어감**

컴포넌트 · v0.14.2 수정·검증

[`NewTaskDialog.tsx:23`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/work/NewTaskDialog.tsx#L23) · [`new-task-form.ts:24`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/work/new-task-form.ts#L24)

- 관찰 — A에서 새 작업 제목과 내용을 적고 창을 닫았다. B에서 새 작업을 열어 추가를 눌렀다. 빠른 추가에서도 프로젝트를 바꿔 같은 흐름을 시험했다. 두 화면 모두 A 문안으로 B의 작업 생성 요청이 나갔다. 확인된 것은 사용자가 추가를 누른 경우이며 자동 전송은 없었다.
- 변경 — 프로젝트별로 새 작업과 빠른 추가 초안을 구분한다. 다른 프로젝트 초안은 출처를 보여 주고 사용자가 고를 때만 옮긴다.
- 완료 조건 — A와 B를 오가도 각 초안이 유지된다. 제목·본문·기한과 전달 대상 프로젝트가 섞이지 않는다.
- 회귀 시험 — 일반 추가와 빠른 추가에서 A·B에 다른 제목을 입력한다. 전환 직후 엔터를 눌러도 현재 프로젝트의 본문만 사용한다.

### M04

**P1 · 새로고침 뒤 초안 문장만 복원되고 첨부한 참조가 빠짐**

격리 실행 · v0.14.2 수정·검증

[`composer-memory.ts:1`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/store/composer-memory.ts#L1) · [`Composer.tsx:168`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/Composer.tsx#L168)

- 관찰 — 외부 파일 칩과 ‘첨부한 문서를 비교해 주세요.’를 둔 채 세션을 다시 열었다. 칩 수가 1에서 0으로 바뀌고 글만 복원됐다. 파일을 보냈다고 생각하며 불완전한 요청을 전송할 수 있다. 일반 첨부도 같은 메모리 저장소를 사용한다.
- 변경 — 내용과 승인 정보를 임의 저장하지 않고 누락된 항목이 있음을 복원 시 알린다. 재선택 또는 명시적 제외를 제공한다.
- 완료 조건 — 탭 이동은 유지하고 새로고침, 다른 기기, 업데이트 후 복원 시 누락을 표시한다.
- 회귀 시험 — 복원 중 원본 파일을 삭제하거나 권한을 바꾼다. 누락된 참조를 사용자가 확인·제거하기 전 자동으로 보내지 않는다.

### M05

**P2 · 자동완성한 파일이 대기열에서 두 번 들어가거나 문장을 지워도 참조가 남음**

컴포넌트 · v0.14.2 수정·검증 · 관련 M04

[`Composer.tsx:551`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/Composer.tsx#L551)

- 관찰 — 자동완성으로 ‘확인 @readme.md’를 넣고 대기열에 보냈다. 별도 시험에서는 본문을 전부 다른 문장으로 바꾸고 바로 전송했다. 대기열 본문은 ‘@readme.md 확인 @readme.md’였다. 다른 문장으로 바꿨을 때도 파일 칩을 따로 지우지 않으면 이전 파일이 첨부됐다.
- 변경 — 본문 자동완성에서 생긴 참조와 직접 고른 칩을 구분한다. 연결된 토큰이 지워지면 반영하고 대기열에는 경로를 한 번만 넣는다.
- 완료 조건 — 토큰 삭제, 전체 교체, 직접 고른 칩, 동일 경로 재입력 모두에서 보낸 대상이 예상과 일치한다.
- 회귀 시험 — 자동완성으로 추가한 경로를 지운 뒤 같은 경로를 수동으로 선택한다. 대기열 저장과 실제 전송에서 참조가 하나인지 본다.

### M06

**P2 · 즉시 전달 미지원 환경에서도 즉시 전달로 바꾸라고 안내**

컴포넌트 · v0.14.2 수정·검증 · 관련 M05

[`Composer.tsx:789`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/Composer.tsx#L789) · [`project-boundary.ts:48`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/lib/project-boundary.ts#L48)

- 관찰 — 즉시 전달을 지원하지 않는 Provider로 실행 중인 세션에 참조를 붙여 대기열에 넣었다. 대기열은 텍스트 전용이라 거절하면서 사용할 수 없는 즉시 전달 기능을 대안으로 안내했다.
- 변경 — 즉시 전달 가능 여부와 작업 경로 준비 상태에 맞춰 제거, 완료 후 전송 등 실제 가능한 선택지만 제시한다.
- 완료 조건 — 지원하지 않는 Provider와 Worktree 준비 중에는 없는 버튼을 찾게 하지 않는다.
- 회귀 시험 — 동일한 메시지로 지원 여부만 바꾼다. 가능한 조작에 대한 안내가 달라지는지 확인하고 원래 입력은 보존한다.

## Q08

**협업 세션과 확장 설정** · 재시도가 세션이나 메시지를 중복 생성하지 않게 한다. 설정 저장과 삭제의 실제 결과를 표시한다.

격리 Provider에서 세션 생성만 성공한 경우와 첫 전송 응답이 끊긴 경우를 구분한다. 확장은 로컬 모의 서버와 설정을 쓴다.

### A03

**P1 · 협업 세션은 만들어졌는데 첫 전송만 거절돼도 재시도마다 세션을 또 만듦**

컴포넌트 · v0.14.2 수정·검증

[`CollaborateModal.tsx:93`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/CollaborateModal.tsx#L93)

- 관찰 — 비교용 세션 생성은 성공시키고 첫 지시 전송만 409로 거절했다. 같은 창에서 협업 시작을 다시 눌렀다. 두 개의 다른 세션에 각각 전송 요청이 나갔다. 기존 세션에 이어서 전달할 방법이 보이지 않았다. 모델이 두 번 실행됐다는 뜻은 아니다.
- 변경 — 생성과 전송 결과를 분리해 이미 만든 세션을 열거나 그 세션에서 재시도하게 한다. 결과 불명 시 먼저 전송 상태를 확인한다.
- 완료 조건 — 첫 전송 거절, 응답 유실, 작업 경로 준비 중 각각에서 중복 세션이나 중복 전송이 생기지 않아야 한다.
- 회귀 시험 — 세션 생성 직후와 첫 전송 직후 각각 응답을 잃게 한다. 재시도가 이미 만든 세션을 찾고 한 개의 메시지만 남기는지 센다.

### A04

**P2 · ‘세션 이어가기’가 지시 유무에 따라 전달 맥락과 즉시 실행 여부까지 바뀜**

컴포넌트 · v0.14.2 수정·검증 · 관련 A03

[`CollaborateModal.tsx:130`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/CollaborateModal.tsx#L130)

- 관찰 — 선택 지시를 비우면 최근 네 메시지 중 사용자·답변의 앞부분을 각 350자까지 붙인 초안을 열었다. 한 줄을 입력하면 기존 맥락을 조회하지 않고 그 한 줄만 즉시 전송했다. 같은 협업 시작 버튼으로 서로 다른 결과가 나온다. 지시를 추가하면 오히려 이전 작업 내용이 빠질 수 있다.
- 변경 — ‘초안 열기’와 ‘지금 전송’을 구분한다. 전달할 대화 범위와 잘린 내용, 추가 지시인지 대체 지시인지 미리 보여 준다.
- 완료 조건 — 이전 맥락을 자동 확대하지 않는다. 화면에서 확인한 범위와 실제 본문, 전송 시점이 일치한다.
- 회귀 시험 — 빈 지시와 지시가 있는 경우를 비교한다. 사용자가 선택한 자료 범위와 전송 시점을 각각 확인할 수 있어야 한다.

### A01

**P2 · 리치 UI 가이드를 저장하지 못해도 변경 완료로 보임**

컴포넌트 · v0.14.2 수정·검증

[`Composer.tsx:660`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/Composer.tsx#L660) · [`SettingsModal.tsx:53`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/SettingsModal.tsx#L53)

- 관찰 — 세션에서 가이드를 전환하며 저장 요청만 503으로 모의 응답했다. 화면은 전환됐고 적용했다는 알림만 떴다. 전역 설정도 요청 실패를 무시한다.
- 변경 — 현재 기기 표시와 Daemon 반영을 구별한다. 서버 저장 실패 시 이전 상태나 미반영 표시와 재시도를 제공한다.
- 완료 조건 — 성공·거절·연결 끊김에서 표시가 실제 저장 결과를 반영한다.
- 회귀 시험 — 화면 두 곳에서 같은 설정을 읽어 둔다. 저장 실패 뒤 둘 다 서버가 마지막으로 확인한 값을 표시하는지 본다.

### A02

**P3 · 사용 중인 MCP 서버 삭제는 같은 제목의 확인창이 연속으로 뜸**

컴포넌트 · v0.14.2 수정·검증

[`ExtensionsPanel.tsx:578`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/ExtensionsPanel.tsx#L578) · [`ImpactDialog.tsx:28`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/extensions/ImpactDialog.tsx#L28)

- 관찰 — 삭제 요청 후 영향받는 세션이 있다는 응답을 모의로 돌려줬다. 첫 확인 뒤 같은 제목의 두 번째 창이 겹쳤다. 두 번째 창에는 영향을 받는 세션이라는 중요한 추가 정보가 있다.
- 변경 — 같은 확인창에서 삭제 범위와 영향받는 세션을 보여 준다. 확정 시 영향 범위가 바뀐 경우에만 갱신해 다시 확인한다.
- 완료 조건 — 대상·범위·활성 세션 안내와 서버의 최종 재검증을 유지한다. 취소하면 삭제되지 않는다.
- 회귀 시험 — 확인하는 동안 활성 세션 수를 바꾼다. 변경이 없는 경우 검토 한 번으로 끝나고 영향이 달라질 때만 다시 확인한다.

## Q09

**전달 자료 조회와 한도** · 승인 전에 전송 가능 여부와 전달될 분량을 알린다. 파일 본문은 동의 후 읽는다.

빈 폴더·조회 거절·조회 중 변경, 긴 결과를 구분한다. 승인 카드와 수신 내용이 일치하는지 확인한다.

### B10

**P2 · 참조 파일 목록을 못 읽어도 빈 폴더처럼 보임**

격리 실행 · v0.14.2 수정·검증 · 관련 B04

[`ProjectBoundary.tsx:171`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/ProjectBoundary.tsx#L171)

- 관찰 — 파일이 있는 작업 경로의 목록 요청에만 503을 모의로 돌려줬다. ‘찾은 파일이 없습니다.’로 표시되고 오류 알림과 바로 다시 시도하는 버튼이 없었다.
- 변경 — 조회 중, 결과 없음, 응답 실패를 구별하고 선택과 검색어를 유지한 채 재시도하게 한다.
- 완료 조건 — 성공한 빈 목록만 빈 결과로 표시한다. 중단된 이전 검색 결과는 버린다.
- 회귀 시험 — 폴더 A에서 조회한 뒤 B로 전환하고 A의 지연된 오류를 돌려준다. B 목록은 유지하고 현재 폴더의 실패만 재시도하게 한다.

### B11

**P2 · 전달 불가 파일도 먼저 허용을 요구한 뒤 모호한 오류가 남음**

격리 API · v0.14.2 수정·검증 · 관련 B04, B10

[`boundary_transfers.go:229`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/boundary_transfers.go#L229) · [`native_composer.go:163`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/native_composer.go#L163)

- 관찰 — 256 KiB를 1바이트 넘은 텍스트와 바이너리 파일은 승인 후 400으로 거절됐다. 승인과 재전송 사이 파일을 옮겼을 때는 503이었고 복원 후 다시 승인을 요청했다. 한도·형식·이동 문제를 전송 상태나 Native 명령 오류로 안내한다. 사용자는 무엇을 고쳐야 하는지 알기 어렵다.
- 변경 — 허용된 목록 메타데이터로 알 수 있는 제한은 선택 전에 표시한다. 승인 후에만 확인할 수 있는 실패는 원인과 다시 선택할 파일을 표시한다.
- 완료 조건 — 동의 전에 파일 내용을 읽지 않는다. 대상이 바뀌면 새 동의가 필요함을 안내하고 이전 권한을 재사용하지 않는다.
- 회귀 시험 — 크기 초과와 접근 불가를 구분하고 승인 이후 파일을 바꾼 경우 본문이 전송되지 않는지 수신 측에서 확인한다.

### B12

**P2 · 긴 세션 결과를 전달할 때 뒷부분이 안내 없이 잘림**

격리 API · v0.14.2 수정·검증 · 추가 재현 · 관련 B04

[`boundary_transfers.go:298`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/boundary_transfers.go#L298) · [`ProjectBoundary.tsx:265`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/ProjectBoundary.tsx#L265)

- 관찰 — 다른 프로젝트의 마지막 답변을 한 번씩 승인해 모의 수신 세션으로 보냈다. 정확히 262,144바이트, 1바이트 초과, 마지막 한글이 경계에 걸린 답변을 비교했다. 각각 262,144바이트, 262,144바이트, 262,143바이트가 전달됐다. UTF-8은 유효했지만 수신 파일에는 이름과 URI만 있고 잘림 안내가 없었다. 긴 결과 끝의 결론과 주의사항이 누락될 수 있다.
- 변경 — 승인 시 전달 기준을 보여 주고 잘리면 사용자와 수신 세션 모두가 부분 결과임을 알 수 있게 한다.
- 완료 조건 — 정확히 한도 이하면 원문을 보존하고 초과 시 잘린 사실과 온전한 UTF-8을 보장한다.
- 회귀 시험 — 256 KiB 경계가 한글 한 글자의 중간에 오도록 답변을 만든다. 승인 화면과 수신 파일에서 누락 여부와 마지막 문자의 온전성을 본다.

## Q10

**작성 중 한도 확인** · 메시지·첨부·참조의 한도를 전송 전에 알리고 입력을 잃지 않게 한다.

한글·영문·이모지를 섞고 파일 선택·붙여넣기·드롭을 각각 실행한다. 클라이언트의 안내를 Daemon이 받은 실제 바이트 수와 비교한다.

### M01

**P2 · 첨부 파일당 크기만 검사해 합계 초과는 전송 후에 드러남**

격리 실행 · v0.14.2 수정·검증 · 관련 M04

[`Composer.tsx:566`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/Composer.tsx#L566) · [`composer.go:53`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/composer.go#L53)

- 관찰 — 5,500,000바이트 텍스트 파일 두 개를 선택했다. 둘 다 추가됐고 전송할 수 있었다. 총 10 MiB 제한을 넘어서 서버가 400을 돌려줬다. 형식과 용량 중 무엇이 문제인지 알기 어렵다. 입력한 글은 복원됐다.
- 변경 — 선택할 때 파일당 크기와 전체 사용량, 남은 첨부 용량을 함께 표시한다. 해결이 필요한 파일만 표시한다.
- 완료 조건 — 합계 한도 직전, 정확히 한도, 1바이트 초과를 선택과 붙여넣기 모두에서 시험한다.
- 회귀 시험 — 첨부를 하나 제거한 직후 다시 추가한다. 거절한 파일이 합계에 남지 않고 중복 첨부와 교체도 한 번만 계산한다.

### M02

**P2 · 한글 긴 메시지는 몇 글자를 줄여야 하는지 알 수 없음**

격리 실행 · v0.14.2 수정·검증 · 관련 M01

[`Composer.tsx:1500`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/Composer.tsx#L1500) · [`server.go:1000`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/server.go#L1000)

- 관찰 — 한글 88,000자에 해당하는 264,000바이트 메시지가 전송 버튼을 통과했다. 256 KiB 한도 때문에 첨부가 없어도 ‘메시지와 첨부 크기 또는 형식’ 오류가 나고 초안이 돌아왔다.
- 변경 — 한도에 접근할 때 UTF-8 사용량과 초과량을 알려 준다. 문장 일부를 자동으로 버리지 않는다.
- 완료 조건 — 한글, 영문, 이모지 혼합 시 서버 측 바이트 수와 화면이 일치한다.
- 회귀 시험 — 같은 글자 수의 한글과 영문으로 한도 양쪽을 만든다. 붙여넣기 직후와 전송 직전 표시가 일치하는지 본다.

### M03

**P2 · 참조 아홉 개를 고른 뒤에야 명령·참조 오류를 받음**

격리 실행 · v0.14.2 수정·검증 · 관련 M05

[`Composer.tsx:1366`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/Composer.tsx#L1366) · [`composer-memory.ts:35`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/store/composer-memory.ts#L35)

- 관찰 — 다른 작업 경로에서 파일 아홉 개를 선택하고 전송했다. 실제로 아홉 개가 요청에 들어갔다. 서버는 최대 8개만 받는다. ‘Native 명령·참조와 전달 방식’ 안내로는 개수 문제를 특정하기 어렵다.
- 변경 — 일반 첨부와 구별해 참조 개수와 남은 개수를 표시한다. 명령 참조도 포함해 최종 요청 개수로 검사한다.
- 완료 조건 — 여덟 개는 전송 가능하고 아홉 번째를 고를 때 바로 이유를 보여 준다.
- 회귀 시험 — 파일·세션 참조를 섞어 여덟 개를 선택한다. 한 개 제거하고 다시 고르면 즉시 선택할 수 있어야 한다.

### M07

**P3 · 참조만 선택하면 이유 없이 전송 버튼이 비활성화됨**

격리 실행 · v0.14.2 수정·검증 · 관련 M03

[`Composer.tsx:675`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/Composer.tsx#L675) · [`server.go:1017`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/server.go#L1017)

- 관찰 — 다른 작업 경로의 파일만 선택하고 문장을 비웠다. 전송 버튼이 꺼졌고 해당 버튼의 비활성 사유가 없었다. 파일 첨부만 한 경우와 규칙이 다르다.
- 변경 — 읽거나 비교할 요청 문구를 추가해야 한다고 입력창 옆에 안내한다.
- 완료 조건 — 참조와 일반 첨부 각각의 전송 가능 조건을 키보드와 터치 모두 확인할 수 있다.
- 회귀 시험 — 참조만 있는 상태에서 입력을 추가했다가 지운다. 비활성화 사유를 포인터 없이 확인할 수 있어야 한다.

## Q11

**업데이트와 기기 연결** · 업데이트 준비와 실행, 접속 가능 주소, 코드 만료와 조회 실패를 구분한다.

모의 시계, 별도 인스턴스와 두 브라우저를 쓴다. 일시 중지 해제, 재시도와 이전 버전 복귀를 포함한다. 실제 접속 코드나 주소를 기록하지 않는다.

### I02

**P2 · 업데이트 준비만 켜도 새 요청이 막히며 기다리면 자동 업데이트될 것처럼 보임**

격리 API · v0.14.2 수정·검증

[`updater_routes.go:227`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/updater_routes.go#L227) · [`update_admission.go:87`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/update_admission.go#L87)

- 관찰 — 격리 인스턴스에서 작업이 없을 때 설정의 신규 작업 일시 중지를 켰다. 상태는 교체 가능이었지만 새 메시지는 503으로 거절됐다. 별도 교체 절차는 시작하지 않았다. ‘진행 중인 작업이 끝나면 업데이트됩니다.’라는 안내와 달리 수동으로 켠 상태는 그대로였다. 시험 후 바로 껐다.
- 변경 — 수동 중지와 실제 교체 진행을 구분한다. 앱 전역에 중지 이유와 설정 바로가기를 표시한다. 교체 중인 상태는 별도로 보호한다.
- 완료 조건 — 일시 중지, 실제 교체, 해제 세 상태의 안내가 다르고 다른 브라우저도 중지 상태를 알 수 있어야 한다.
- 회귀 시험 — 브라우저 A에서 준비를 켜고 B에서 새 요청을 시도한다. 준비를 취소하면 새 요청을 보낼 수 있고 자동 교체를 오인할 문구가 없어야 한다.

### I03

**P2 · 같은 PC에서만 쓰는 localhost 주소도 스마트폰 연결용 QR로 표시**

컴포넌트 · v0.14.2 수정·검증

[`QrPairSection.tsx:30`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/settings/QrPairSection.tsx#L30) · [`browser_sessions.go:560`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/browser_sessions.go#L560)

- 관찰 — 로컬 주소만 제공한 모의 상태에서 모바일 QR 발급 화면을 열었다. 해당 PC에만 연결되는 주소를 그대로 QR로 보여 주고 이 기기 전용이라는 구분이 없었다. 스마트폰이 연결을 반복 시도할 수 있다.
- 변경 — 기기 간 접속 가능한 주소가 없으면 현재 PC에서 다른 브라우저를 연결하는 방법으로 명확히 구분한다. 외부 공개 설정은 자동 변경하지 않는다.
- 완료 조건 — 로컬 주소만 있는 경우, 원격 주소가 있는 경우 모두 사용할 수 있는 기기를 명시한다.
- 회귀 시험 — IPv4·IPv6 루프백과 원격 주소가 함께 있을 때 스마트폰용 QR에 표시되는 주소 유형을 비교한다. 실제 접속 정보는 저장하지 않는다.

### I04

**P3 · 유효 시간이 지난 연결 코드도 정상인 것처럼 남아 있음**

컴포넌트 · v0.14.2 수정·검증 · 관련 I03

[`QrPairSection.tsx:18`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/settings/QrPairSection.tsx#L18) · [`browser_sessions.go:557`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/browser_sessions.go#L557)

- 관찰 — 모의 응답으로 10분짜리 코드를 표시한 뒤 브라우저 시계를 601초 진행했다. 만료 안내 없이 QR과 링크 복사 버튼이 남았다. 화면을 오래 열어 두면 연결 실패 후 처음부터 해야 한다.
- 변경 — 서버가 준 만료 시각에 맞춰 남은 시간과 만료 상태를 표시한다. 재발급은 사용자가 직접 선택한다.
- 완료 조건 — 타이머 종료와 절전 후 복귀 시 만료된 항목을 더 이상 활성 상태로 보여 주지 않는다.
- 회귀 시험 — 화면을 숨긴 동안 만료시킨다. 복귀 직후 만료된 QR과 복사 동작이 사라지고 새 코드만 사용할 수 있어야 한다.

### I05

**P3 · 최신 버전 확인이 실패해도 아무 변화가 없음**

컴포넌트 · v0.14.2 수정·검증 · 관련 I02

[`UpdateSection.tsx:42`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/settings/UpdateSection.tsx#L42)

- 관찰 — 로컬 버전 확인은 성공시키고 원격 확인만 실패시켰다. 버튼이 원래대로 돌아왔고 화면과 알림에 실패가 나타나지 않았다.
- 변경 — 구형 Daemon의 기능 부재와 일시적인 연결 오류를 구별해 최근 성공 시각과 재시도 방법을 표시한다.
- 완료 조건 — 사용자가 직접 확인했을 때 최신 상태, 업데이트 가능, 확인 실패가 서로 구별된다.
- 회귀 시험 — 최신 확인을 직접 누르고 실패, 정상 최신, 새 버전을 순서대로 반환한다. 이전 실패가 새 성공 상태를 덮지 않게 한다.

## Q12

**예산과 사용량** · 저장할 예산의 범위를 분명히 하고 일부 조회가 실패해도 다른 정보와 편집본을 보존한다.

모의 사용 내역·단가와 예산 두 개로 시험한다. 회계 단위를 유지하며 계산 결과와 자동 실행 중지 조건을 모두 대조한다.

### U01

**P2 · 단가표 하나만 조회에 실패해도 자동 실행 중지 이유가 사라짐**

컴포넌트 · v0.14.2 수정·검증

[`BudgetPricingSection.tsx:90`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/usage/BudgetPricingSection.tsx#L90) · [`schedules.go:457`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/schedules.go#L457)

- 관찰 — 예산 조회는 한도 도달과 자동 실행 일시 중지로 응답하고 단가표 조회만 503을 돌려줬다. 두 응답을 한 번에 처리해 정상적으로 받은 예산 상태와 중지 안내까지 화면에 나타나지 않았다.
- 변경 — 예산 상태와 단가표를 독립적으로 표시하고 실패한 부분만 다시 읽는다.
- 완료 조건 — 단가표 조회가 실패해도 알려진 실행 중지 상태와 최근 확인 시각을 유지한다.
- 회귀 시험 — 예산 초과 상태에서 단가 조회만 거절한다. 재시도해도 중지 사유가 사라지지 않고 임의로 자동 실행을 재개하지 않는다.

### U02

**P2 · 단가를 저장하면 함께 수정 중인 예산이 원래 값으로 돌아감**

컴포넌트 · v0.14.2 수정·검증 · 관련 U01

[`BudgetPricingSection.tsx:96`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/usage/BudgetPricingSection.tsx#L96)

- 관찰 — 모의 화면에서 예산과 단가표를 함께 열었다. 일일 입력을 5에서 14로 고친 다음 단가만 저장했다. 단가표를 다시 읽으면서 예산 입력까지 5로 초기화됐다. 이미 저장한 예산에는 영향이 없었다.
- 변경 — 수정 중인 필드는 유지하고 저장한 섹션만 갱신한다. 다른 기기의 변경은 별도 안내한다.
- 완료 조건 — 한 화면에서 두 섹션을 어떤 순서로 저장해도 다른 쪽의 수정 내용과 포커스가 유지된다.
- 회귀 시험 — 예산과 단가에 다른 값을 적고 둘 중 하나만 저장한다. 늦게 도착한 조회 응답이 반대편 초안을 덮지 않게 한다.

### U03

**P2 · 프로젝트 필터 개수에 따라 예산 편집 범위가 조용히 바뀜**

격리 실행 · v0.14.2 수정·검증 · 추가 재현 · 관련 U01, U02

[`UsageView.tsx:636`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/usage/UsageView.tsx#L636) · [`BudgetPricingSection.tsx:179`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/usage/BudgetPricingSection.tsx#L179)

- 관찰 — 격리된 Chromium에서 전체 → 한 프로젝트 → 두 프로젝트로 필터를 바꾸며 ‘예산 저장’을 눌렀다. 브라우저에서 저장 요청을 가로채 전송 대상만 비교하고 예산은 바꾸지 않았다. 카드 제목이 ‘개인 지출 예산 · 로컬 비용 추정’으로 유지되는 동안 저장 대상은 전체 → 단일 프로젝트 → 전체로 바뀌었다. 두 프로젝트에만 적용한다고 오인할 수 있다.
- 변경 — 카드와 저장 버튼에 적용 범위를 명시한다. 실제 중지 원인이 되는 범위와 설정을 연결한다.
- 완료 조건 — 전체, 하나, 복수 선택에서 저장 대상이 명확하며 전체 한도로 중지된 상태를 개별 프로젝트에서도 구분한다.
- 회귀 시험 — 한 프로젝트의 예산을 편집하다 두 번째 프로젝트를 선택한다. 전체 예산에 같은 입력을 자동 적용하지 않아야 한다.

### U04

**P2 · 상위 사용량 조회가 실패해도 사용 기록이 전혀 없다고 표시**

컴포넌트 · v0.14.2 수정·검증 · 관련 U01

[`UsageLoadPanel.tsx:89`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/UsageLoadPanel.tsx#L89)

- 관찰 — 프로젝트를 바꾸며 요약은 정상으로 주고 상위 세션 목록 요청만 실패시켰다. 이전 프로젝트의 내용은 잘 제거됐다. 새 프로젝트의 상위 세션은 조회 실패인데도 최근 7일에 기록이 없다고 안내했다.
- 변경 — 조회 실패를 빈 결과와 구별하고 해당 영역의 새로고침을 지원한다.
- 완료 조건 — 성공한 빈 목록일 때만 사용 내역이 없다고 표시한다. 다른 프로젝트의 기록은 섞지 않는다.
- 회귀 시험 — 상위 요청만 실패하고 상세 조회는 성공하게 한다. 보존된 값의 출처를 표시하고 실패한 범위만 복구할 수 있게 한다.

### U05

**P2 · 사용자 단가에서 캐시 쓰기 비용을 입력하지 못함**

컴포넌트 · v0.14.2 수정·검증 · 관련 U02

[`BudgetPricingSection.tsx:148`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/usage/BudgetPricingSection.tsx#L148) · [`pricing_budgets.go:159`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/pricing_budgets.go#L159)

- 관찰 — 단가 추가 요청을 모의 화면에서 확인했다. 캐시 읽기만 입력받고 쓰기 값은 항상 0을 보냈다. 자동 실행 중지 판단에 쓰는 추정값은 캐시 쓰기도 계산한다. 실제 비용이 보고되지 않는 모델에서 입력할 수 없는 항목이 생긴다.
- 변경 — 지원하는 단가 항목을 모두 입력하고 목록에서도 확인할 수 있게 한다. 미입력과 명시적인 0을 구분한다.
- 완료 조건 — 직접 입력한 읽기 및 쓰기 값이 독립적으로 저장되고 추정 내역에 표시돼야 한다.
- 회귀 시험 — 읽기와 쓰기 단가를 서로 다르게 두고 0원과 미지정도 비교한다. 재접속 뒤 각 항목과 합계가 일치해야 한다.

## Q13

**검색 범위와 대화 이동** · 검색 대상과 읽어 온 범위, 실패한 출처와 이동 결과를 표시한다.

같은 파일명이 있는 두 프로젝트와 여러 페이지의 대화를 준비한다. 부분 실패, 삭제 및 접근 불가 상태와 정상 빈 결과를 구분한다.

### N01

**P2 · 명령 팔레트의 프로젝트 필터와 파일·작업 검색 범위가 다름**

컴포넌트 · v0.14.2 수정·검증

[`CommandPalette.tsx:144`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/CommandPalette.tsx#L144)

- 관찰 — A 세션에서 검색한 뒤 필터를 B로 바꿨다. B로 세션 검색 요청이 나갔지만 A의 작업과 파일도 계속 보였다. 파일 결과를 클릭했을 때 실제 열린 경로는 A였다. 작업 결과에는 프로젝트명이 보이지만 파일 행은 ‘파일’이라고만 표시한다.
- 변경 — 제목에 필터가 적용되는 범위를 표시한다. 프로젝트가 다르면 결과를 분리하거나 대상 프로젝트와 경로를 명확하게 표시한다.
- 완료 조건 — 필터 변경 시 이전 대상과 일치하는 파일명·작업명이 있어도 출처와 실제 열리는 경로가 분명해야 한다.
- 회귀 시험 — 같은 이름의 파일·작업을 프로젝트마다 만든다. 필터 전환과 조회 응답 순서를 바꾸고 결과를 열어 실제 프로젝트를 대조한다.

### N02

**P2 · 전체 검색 실패가 검색 결과 없음으로 보임**

컴포넌트 · v0.14.2 수정·검증 · 관련 N01

[`CommandPalette.tsx:206`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/CommandPalette.tsx#L206)

- 관찰 — 파일과 대화 검색 요청에 모두 503을 응답했다. 로컬 제목에 일치하지 않는 문구를 사용했다. ‘일치하는 항목이 없습니다.’만 보였다. 작업 중인 프로젝트나 대화 기록이 사라진 것으로 오해할 수 있다.
- 변경 — 로컬 결과와 원격 조회 상태를 구별하고 실패한 범위만 재시도한다. 취소한 이전 검색은 표시하지 않는다.
- 완료 조건 — 일부 오류, 전체 오류, 정상 빈 결과, 불러오는 중을 각각 구분한다.
- 회귀 시험 — 한 출처는 성공하고 한 출처는 실패하도록 한다. 성공한 결과는 선택할 수 있고 재시도 뒤 중복이 없어야 한다.

### N03

**P3 · 한 글자로는 파일이나 대화를 검색하지 않는다는 안내가 없음**

컴포넌트 · v0.14.2 수정·검증 · 관련 N01

[`CommandPalette.tsx:192`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/modals/CommandPalette.tsx#L192) · [`search.go:63`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/internal/ade/search.go#L63)

- 관찰 — 명령 팔레트에서 ‘앱’ 한 글자를 입력하고 검색 지연 시간보다 오래 기다렸다. 파일과 대화 검색은 요청하지 않았고 최소 글자 안내도 없었다. 제목 검색은 동작할 수 있다.
- 변경 — 두 글자부터 파일·대화를 검색한다는 힌트를 추가하거나 한 글자 검색이 지원되는 범위를 구분한다.
- 완료 조건 — 한글 한 글자와 두 글자의 조회 범위가 사용자가 보는 안내와 일치한다.
- 회귀 시험 — 한글 입력기 조합 중과 확정 후를 비교한다. 안내된 최소 길이에 도달하기 전 다른 범위의 결과가 섞이지 않아야 한다.

### H01

**P2 · 대화 검색이 불러온 본문만 보고 0건으로 표시함**

컴포넌트 · v0.14.2 수정·검증

[`ChatPane.tsx:1195`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/ChatPane.tsx#L1195)

- 관찰 — 이전 페이지에만 ‘주간 보고서’가 있는 대화를 만들었다. 처음 검색은 0건이었지만 이전 메시지를 더 불러오면 1건이 됐다. 본문 대신 도구 입력에만 있는 git status도 0건이었다. 긴 세션과 명령 실행 기록에서 과거 작업을 놓치기 쉽다. 화면에 보이는 도구 명령도 검색 대상이 아닐 수 있다.
- 변경 — 불러온 본문 기준임을 알려 주고 이전 페이지 또는 도구 입력·출력까지 찾는 기능을 구분한다.
- 완료 조건 — 조회 범위가 표시되고 전체 결과가 확인되기 전에는 전 기록에 일치 항목이 없다고 안내하지 않는다.
- 회귀 시험 — 앞쪽 페이지에만 검색어를 둔 대화를 연다. 아직 불러오지 않은 페이지가 있을 때와 끝까지 읽었을 때의 안내를 비교한다.

### H02

**P2 · 전체 검색에서 오래된 메시지를 고르면 이동을 포기해도 안내가 없음**

컴포넌트 · v0.14.2 수정·검증 · 추가 재현 · 관련 H01, N01

[`ChatPane.tsx:1214`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/ChatPane.tsx#L1214)

- 관찰 — 이전 이력을 읽어야 하는 검색 결과를 20번째 또는 21번째 추가 페이지에 두고 전체 검색에서 대화로 이동하는 동작을 실행했다. 자동 조회가 20회에서 끝나고 이동 목표가 해제됐다. 20번째 대상은 읽혔지만 21번째 대상은 추가 안내가 없었고 수동으로 이력을 한 번 더 읽어야 찾을 수 있었다.
- 변경 — 이동 중 상태와 중단 이유를 표시하고 사용자가 추가 조회하거나 검색 결과로 돌아갈 수 있게 한다.
- 완료 조건 — 한도를 넘는 이력과 더 이상 존재하지 않는 메시지를 구분한다. 무제한 자동 조회는 피한다.
- 회귀 시험 — 오래된 결과로 이동하는 동안 다른 대화로 전환한다. 이전 조회가 현재 대화의 위치를 바꾸지 않는지 본다.

## Q14

**예약·터미널 상태** · 실제 실행 상태에 맞는 예약 안내와 터미널 확인을 제공한다.

로컬 모의 시계와 격리 PTY를 쓴다. 실행 중과 종료 직후, 보존 기간 경과, 작업이 바쁜 경우를 대조한다.

### S01

**P2 · 예약 시 세션이 바쁘면 기다리는지 건너뛰는지 설명이 충돌함**

컴포넌트 · 수정 준비

[`ScheduleDialog.tsx:109`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/schedules/ScheduleDialog.tsx#L109) · [`RepeatFields.tsx:117`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/schedules/RepeatFields.tsx#L117)

- 관찰 — 기존 세션을 선택해 실행 간격을 지정했다. 창 위쪽은 바쁘면 끝난 뒤 보낸다고 하고 아래쪽은 회차를 건너뛴다고 했다. 지정한 세션이 아직 작업 중이면 간격 예약과 반복 작업 예약은 건너뛸 수 있다. 한 번 실행과 직접 실행에는 다른 기준이 적용된다.
- 변경 — 예약 종류와 반복 조건에 맞춰 한 가지 기준을 표시하고 해당 경우의 처리 결과를 이력에서 연결한다.
- 완료 조건 — 일회성, 간격, 반복 작업, 직접 실행마다 실제 대기·건너뛰기 조건과 문구를 대조한다.
- 회귀 시험 — 직전 실행이 끝나기 직전에 다음 회차가 오도록 한다. 대기와 건너뜀 기록이 실제 전송 횟수와 맞아야 한다.

### S02

**P2 · 예약 메시지를 고치다 창을 닫으면 편집본이 사라짐**

컴포넌트 · 수정 준비 · 관련 S01

[`ScheduleDialog.tsx:58`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/schedules/ScheduleDialog.tsx#L58) · [`SchedulesView.tsx:264`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/schedules/SchedulesView.tsx#L264)

- 관찰 — 기존 예약 편집 중 문구를 수정하고 Esc를 눌렀다가 다시 열었다. 예약을 실제로 등록하거나 실행하지 않았다. 수정 중이던 내용은 없어지고 저장 전 원문만 남았다. 저장 실패 때는 편집본을 유지하는 동작과 다르다.
- 변경 — 같은 탭에서 예약별 초안을 복원하거나 수정한 경우에만 폐기 의사를 확인한다.
- 완료 조건 — 내용을 바꾸지 않았을 때는 바로 닫히고, 편집 중에는 실수로 창을 닫아도 복원할 수 있어야 한다.
- 회귀 시험 — 서로 다른 예약을 순서대로 열고 닫는다. 편집본을 복원해도 다른 예약이나 새 일정에 같은 메시지가 들어가지 않아야 한다.

### T01

**P3 · 이미 종료된 터미널 한 개도 ‘다른 터미널 닫기’에서만 재확인**

컴포넌트 · 수정 준비

[`TerminalPanel.tsx:1320`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/TerminalPanel.tsx#L1320) · [`terminal-state.ts:171`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/terminal-state.ts#L171)

- 관찰 — 실패로 끝난 터미널 탭 하나를 정리했다. 개별 닫기와 다른 탭의 일괄 닫기를 비교했다. 같은 대상인데 일괄 닫기에서만 추가 확인을 요구했다. 작업 경로 전환 시 두 종류 창 모두 안전하게 닫혔다.
- 변경 — 대상 중 실행 중인 셸이 없을 때 개별 닫기와 같은 기준을 적용하고 출력 보존 여부를 안내한다.
- 완료 조건 — 실행 중인 셸은 계속 확인한다. 처리 중 상태가 바뀌면 다시 확인하고 새 대상을 임의로 닫지 않는다.
- 회귀 시험 — 이미 종료된 탭과 실행 중인 탭을 섞고 확인 도중 새 터미널을 연다. 처음 고른 대상만 닫아야 한다.

### T02

**P2 · 오래 숨겨 둔 터미널의 출력 조회 오류를 출력 없음으로 표시**

컴포넌트 · 수정 준비

[`TerminalPanel.tsx:1085`](https://github.com/jihoon22-lee/ez-code/blob/0a3d78dee9c6b153b718aced1dd1d8f1e8c1ad77/web/src/components/tools/TerminalPanel.tsx#L1085)

- 관찰 — 출력이 있는 터미널을 다른 탭 뒤에 5분 이상 둔 상태를 모의했다. 메뉴에서 출력을 인용할 때 이력 조회만 503으로 응답했다. 실패를 알려 주지 않고 ‘인용할 터미널 출력이 없습니다’로 끝났다.
- 변경 — 조회 실패 시 터미널로 돌아가거나 다시 읽는 동작을 안내한다. 기록 보존 범위와 인용 줄 수도 함께 보인다.
- 완료 조건 — 출력이 비었을 때와 연결 오류, 보존 기간 경과가 각각 다른 안내로 표시된다.
- 회귀 시험 — 출력이 남아 있는 터미널의 과거 조회를 한 번 거절한 뒤 재시도한다. 기존 출력이 사라지거나 두 번 붙지 않아야 한다.
