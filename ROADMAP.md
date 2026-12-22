# 로드맵

진행 중인 릴리스의 계획, Phase별 검증 결과, 결정과 한계를 이 문서에 기록합니다. 게시한 릴리스의 기록은 다음 릴리스의 계획을 적을 때 `docs/roadmap/`으로 옮깁니다. 남은 일은 [이슈](https://github.com/jihoon22-lee/ez-code/issues)로 다루고, 일부러 남긴 한계는 각 릴리스 기록의 '한계'와 '결정'에 그대로 둡니다.

| 릴리스 | 기록 | 절 |
|---|---|---|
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

## v0.10.5 · 전 영역 코드 점검·정확도·CPU 렌더링·성능 최적화

### Phase 1 · 벤치마크 하네스 자산화 및 Critical·High 결함 수정

- Go 마이크로벤치마크 8종(`internal/ade/perf_benchmarks_test.go`)과 GPU 비활성(`--disable-gpu --disable-gpu-compositing --disable-webgl`) CPU-only Playwright 벤치마크(`web/tests/cpu-rendering.pw.ts`)를 저장소에 추가했다.
- **보안·경계·기능 파손(Critical 4건)**: OMP/Pi MCP 브리지(`internal/ade/surface_mcp_bridge.go`)에 `X-Ez-Session`/`X-Ez-Directory` 세션·워크스페이스 바인딩, 엄격 JSON 검증(`DisallowUnknownFields`·깊이 검사)과 고정 메시지 ID 레이트리밋을 적용하고, `ExtensionsPanel.tsx` OMP 확장 토글 이중 `JSON.stringify`, `surface-form.ts` A2UI `multiselect` 2번째 선택 초기화, `MediaAssetsPanel.tsx` 동일 출처 `<iframe>` `sandbox=""` 및 `Escape` 닫기를 수정했다.
- **동시성·누수·정합성(High)**: `Provider.NativeConfig`/`ctrl.config` 데이터 레이스(`provider_config.go`, `provider_ux.go`), 외부 OMP/Pi 고아 프로세스 식별(`EZ_CODE_PROVIDER_PROFILE`, `provider_paths.go`, `native_orphans.go`), Pi RPC 중복 워커 누수 및 워커 종료 시 `extension_ui_request` 고루틴·주의 항목 정리(`provider_pi_rpc.go`), `providerSSEHub` 버퍼 초과 시 무음 유실 대신 재동기화 종료(`provider_adapter.go`), Pi/OMP 툴 `v2ExecutionTool` 30초 무한 재시도 폭주(`execution_rest.go`, `pi_jsonl.go`), Git 변경 API 배타 락 전환(`workspace_git_ops.go`, `workspace_git.go`, `workspace_github.go`), 일시 미노출 시 `pin` 삭제 방지(`shared_state.go`), 교차 프로젝트 다중 참조 원자적 승인·정착 이력 용량 분리(`boundary_transfers.go`), SQLite URI 특수문자 이스케이프(`sqlite_config.go`, `store_health.go`), A2A 저장소 스코프·임포트 필터(`a2a.go`), MCP stdio 회수 후 `-pgid` 시그널 방지(`mcp_client.go`)를 수정했다.
- **웹 스트리밍·UI 정합성**: `ChatPane.tsx` 동시 메시지 ID별 델타 버퍼 분리, `conversation-state.ts` `withLive()` 정본 파트 필드 보존, `follow-bottom.ts` rAF 취소 시 `autoScrolling` 해제, `FilesPanel.tsx` 비활성 탭 `Ctrl+S` 가로채기 차단, `app-store.ts` SSE 구독 전환 병합, `Composer.tsx` 대기열 변경 `sessionStore` 전달을 수정했다.
- **검증** Go `vet`·`race`·`lockcheck`·비-FTS5 테스트, 웹 ESLint(`--max-warnings 0`)·TypeScript·Vitest·Vite 빌드, `scripts/check-release-docs.py` 통과.
- **한계** 파싱·성능지표·검색 정확도(Phase 2), CPU 절약 모드 렌더링·번들 최적화(Phase 3), Go 백엔드·SQLite·Git 속도 최적화(Phase 4), 운영 스크립트·CI 안정화 및 `v0.10.5` 릴리스·전/후 실모델 비교(Phase 5)는 후속 Phase에서 이어간다.
