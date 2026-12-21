# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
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

## v0.10.4 · 툴콜 그룹핑, A2UI 확장과 OTel Weaver

### Phase 1 · 툴콜 그룹핑과 타임라인 UX 개편

- 텍스트(Markdown) 사이에 연속으로 나오는 툴콜과 생각 과정을 스트리밍 중에도 구간별(`ToolClusterCard`)로 실시간 묶고, 그룹 헤더 → 개별 1줄 행 → 세부 인자·출력·Diff의 2단계 펼침 UX를 적용했다(`web/src/lib/tool-grouping.ts`, `web/src/components/MessageTurn.tsx`).
- OpenCode·Pi·OMP 및 네임스페이스 MCP 툴명(`read_file`, `grep_search`, `apply_patch`, `exec_command`, `web_search`, `browser_*`, `invoke_subagent` 등)을 카테고리별로 정규화해 그룹 요약(`생각`, `읽기`, `수정`, `명령`, `웹`, `하위 작업`, `도구`), 누적 Diff(`+A/-D`), 총 소요 시간과 실행 중 미리보기를 표시한다.
- 생각 과정과 수정(Diff)·완료 툴은 그룹 안에 수납하고, 실행 중인 셸(라이브 출력·백그라운드 이동 버튼), 오류 툴, 중단/미완료 단계와 `AttentionCard`·A2UI `RichCard`·`SurfaceChip`은 항상 그룹 밖에 노출한다. 단독 1건 단계는 불필요한 외곽 그룹 없이 단일 카드로 유지한다.
- 웹 ESLint(`--max-warnings 0`), TypeScript, Vite 빌드, 단위 테스트 149개 파일 1,563건(Istanbul 실행문 64.72%, 분기 57.77%), `stream-render.pw.ts`(2,000턴 이벤트당 1턴 렌더, 2.73ms), `mobile-a11y.pw.ts`(7/7)와 Chromium 1440×900·390×844 격리 렌더링에서 2단계 펼침과 가로 넘침 0px를 확인했다.
- **한계** 이번 Phase는 프런트엔드 타임라인 표시 개편에 한정하며, 실제 유료 모델이나 운영 인스턴스를 변경하지 않았다.
