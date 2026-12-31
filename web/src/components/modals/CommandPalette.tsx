import * as DialogPrimitive from "@radix-ui/react-dialog";
import { Command } from "cmdk";
import {
  Activity,
  ArrowLeftRight,
  BarChart3,
  Bell,
  CalendarClock,
  CircleCheck,
  Columns2,
  Cpu,
  FileCode2,
  Folder,
  FolderPlus,
  GitBranch,
  GitPullRequest,
  LayoutGrid,
  ListTodo,
  MessageSquare,
  Moon,
  PanelBottom,
  PanelLeft,
  PanelRight,
  PanelRightClose,
  Plus,
  Puzzle,
  Search,
  Server,
  Settings,
  Sparkles,
  Stethoscope,
  StickyNote,
  Sun,
  Terminal,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { paletteFilter, paletteResults, paletteWork, type PaletteSearch } from "../../lib/palette-results";
import { api } from "../../lib/api";
import { focusedTab } from "../../lib/pane-layout";
import { getSessionForest } from "../../lib/session-forest";
import type { Session } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useToolsWorkspace } from "../../store/use-tools-workspace";
import { reloadWork, useWork } from "../../store/work";
import { keepOpenForToast } from "../../ui/dialog";
import { useIsDesktop } from "../../ui/use-is-desktop";
import { dockTerm, PANE_TERMS } from "../../lib/pane-terms";
import { usePaletteRead } from "./use-palette-read";
import { shortcutLabel } from "../../lib/shortcuts";
import { StateDot } from "../SessionProgress";
import { UNTITLED } from "../SessionRow";
import { StatusMark } from "../work/parts";

const NO_SESSIONS: Session[] = [];

interface QuickFileHit {
  path: string;
}

export function CommandPalette() {
  const open = useUI((s) => s.commandPaletteOpen);
  const setOpen = useUI((s) => s.setCommandPaletteOpen);

  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const sessions = useAppStore((s) => (open ? s.sessions : NO_SESSIONS));

  const openOverview = useUI((s) => s.openOverview);
  const openSession = useUI((s) => s.openSession);
  const openCollection = useUI((s) => s.openCollection);
  const openDraftSession = useUI((s) => s.openDraftSession);
  const openProviders = useUI((s) => s.openProviders);
  const openUsage = useUI((s) => s.openUsage);
  const openDiagnostics = useUI((s) => s.openDiagnostics);
  const openSchedules = useUI((s) => s.openSchedules);
  const openWork = useUI((s) => s.openWork);
  const setWorkDialog = useUI((s) => s.setWorkDialog);
  const setAddProjectOpen = useUI((s) => s.setAddProjectOpen);
  const setSettingsOpen = useUI((s) => s.setSettingsOpen);
  const setSnippetsOpen = useUI((s) => s.setSnippetsOpen);
  const setAttentionOpen = useUI((s) => s.setAttentionOpen);
  const toggleLeftSidebar = useUI((s) => s.toggleLeftSidebar);
  const toggleTools = useUI((s) => s.toggleTools);
  const toggleSplitMode = useUI((s) => s.toggleSplitMode);
  const layout = useUI((s) => s.layout);
  const mainView = useUI((s) => s.mainView);
  const isDesktop = useIsDesktop();
  // Pane commands only where they do something: the session view on desktop.
  const paneCommands = isDesktop && mainView === "session";
  const moveTabToOtherPane = useUI((s) => s.moveTabToOtherPane);
  const closePane = useUI((s) => s.closePane);
  const toggleTerminalDockedBottom = useUI((s) => s.toggleTerminalDockedBottom);
  const terminalDockedBottom = useUI((s) => s.terminalDockedBottom);
  const openTool = useUI((s) => s.openTool);
  const jumpToFile = useUI((s) => s.jumpToFile);
  const jumpToMessage = useUI((s) => s.jumpToMessage);
  const theme = useUI((s) => s.theme);
  const setTheme = useUI((s) => s.setTheme);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const setReducedMotion = useUI((s) => s.setReducedMotion);

  const seed = useUI((s) => s.paletteQuery);
  const [query, setQuery] = useState(seed?.query ?? "");
  const [filterProject, setFilterProject] = useState(seed?.project ?? "");
  const [filterProvider, setFilterProvider] = useState(seed?.provider ?? "");
  const [filterPeriod, setFilterPeriod] = useState<"" | "1d" | "7d" | "30d">(seed?.period ?? "");
  const [chosenWorkspace, chooseWorkspace] = useState(seed?.workspace ?? "");
  const [composing, setComposing] = useState(false);
  const owners = useAppStore((s) => s.providers.map((p) => [p.id, p.epoch, p.storageScope].join("/")).join("|"));
  const remembered = useUI((s) => s.workspaceByProject);
  const tools = useToolsWorkspace();
  const fileProject = filterProject ? projects.find((p) => p.id === filterProject) : tools.project;
  const paths = fileProject?.workspaces ?? [];
  const workspace = paths.find((w) => w.id === chosenWorkspace) ??
    paths.find((w) => w.id === tools.workspace?.id) ??
    paths.find((w) => w.id === remembered[fileProject?.id ?? ""]) ?? paths[0];
  const workspaceId = workspace?.id;
  const fileLabel = fileProject && workspace ? `${fileProject.name} · ${workspace.directory}` : "";
  const projectMap = useMemo(() => new Map(projects.map((p) => [p.id, p.name])), [projects]);
  const q = query.trim();
  const enough = [...q].length >= 2;
  const remote = open && !composing && enough;
  const visibleProjects = filterProject ? projects.filter((p) => p.id === filterProject) : projects;
  const filteredSessions = useMemo(() => {
    if (!filterProject && !filterProvider && !filterPeriod) return sessions;
    const cutoff =
      filterPeriod === "1d"
        ? Date.now() - 86_400_000
        : filterPeriod === "7d"
          ? Date.now() - 7 * 86_400_000
          : filterPeriod === "30d"
            ? Date.now() - 30 * 86_400_000
            : 0;
    return sessions.filter((s) => {
      if (filterProject && s.project !== filterProject) return false;
      if (filterProvider && s.provider !== filterProvider) return false;
      if (cutoff > 0 && (s.updated ?? 0) < cutoff) return false;
      return true;
    });
  }, [sessions, filterProject, filterProvider, filterPeriod]);
  useEffect(() => {
    if (!open) {
      setQuery("");
      setFilterProject("");
      setFilterProvider("");
      setFilterPeriod("");
      chooseWorkspace("");
      setComposing(false);
    }
  }, [open]);

  // Search results that arrive while a row is pressed wait for the release:
  // drawn in between, they move the rows, so the press and the release land
  // on different rows and the click is lost (or opens the row that moved in).
  // The others are drawn before anything else can happen: React would do it a
  // little later, and a press can come before that.
  const pressing = useRef(false);
  const heldResults = useRef<(() => void)[]>([]);
  const showResults = (apply: () => void) => {
    if (pressing.current) heldResults.current.push(apply);
    else flushSync(apply);
  };
  useEffect(() => {
    if (!open) return;
    const release = () => {
      if (!pressing.current) return;
      pressing.current = false;
      // After the click that ends this press, which is dispatched right after pointerup.
      window.setTimeout(() => {
        if (pressing.current) return;
        const held = heldResults.current;
        heldResults.current = [];
        flushSync(() => { for (const apply of held) apply(); });
      }, 0);
    };
    window.addEventListener("pointerup", release, true);
    window.addEventListener("pointercancel", release, true);
    return () => {
      window.removeEventListener("pointerup", release, true);
      window.removeEventListener("pointercancel", release, true);
      pressing.current = false;
      heldResults.current = [];
    };
  }, [open]);

  const files = usePaletteRead(
    remote && workspaceId ? JSON.stringify([q, workspaceId, workspace?.directory]) : "",
    async (signal) => {
      const res = await api<{ matches: QuickFileHit[] | null; truncated?: boolean }>(
        `/api/workspaces/${encodeURIComponent(workspaceId ?? "")}/search?mode=name&q=${encodeURIComponent(q)}&limit=12`,
        { signal },
      );
      if (res?.matches !== null && (!Array.isArray(res?.matches) || !res.matches.every((hit) => typeof hit?.path === "string" && !!hit.path))) {
        throw new Error("파일 검색 응답 오류");
      }
      return { hits: res.matches?.slice(0, 12) ?? [], truncated: res.truncated };
    },
    showResults,
  );
  const index = usePaletteRead(
    remote ? JSON.stringify([q, filterProject, filterProvider, filterPeriod, owners]) : "",
    async (signal) => {
      const params = new URLSearchParams({ q });
      if (filterProject) params.set("project", filterProject);
      if (filterProvider) params.set("provider", filterProvider);
      if (filterPeriod) params.set("from", String(Date.now() - Number.parseInt(filterPeriod, 10) * 86_400_000));
      const res = await api<PaletteSearch>(`/api/search?${params}`, { signal });
      if ((!Array.isArray(res?.items) && !Array.isArray(res?.messages)) ||
          (res.items != null && !Array.isArray(res.items)) || (res.messages != null && !Array.isArray(res.messages))) {
        throw new Error("대화 검색 응답 오류");
      }
      return res;
    },
    showResults,
  );
  const fileHits = files.data?.hits ?? [];
  const response = index.data;
  const coverage = response?.messageCoverage;
  const hits = useMemo(
    () => paletteResults(filteredSessions, projectMap, q, response),
    [filteredSessions, projectMap, q, response],
  );
  const tasks = useWork((s) => s.tasks);
  const notes = useWork((s) => s.notes);
  const workError = useWork((s) => s.error);
  const works = useMemo(() => open ? paletteWork(
    filterProject ? tasks.filter((t) => t.project === filterProject) : tasks,
    filterProject ? notes.filter((n) => n.project === filterProject) : notes,
    q,
  ) : [], [open, tasks, notes, q, filterProject]);
  const matchedProjects = new Set(response?.items?.filter((item) => item.kind === "project").map((item) => item.project));

  const reading = files.loading || index.loading;
  const failed = files.error || index.error || (!!q && workError);

  const run = (fn: () => void) => {
    setOpen(false);
    fn();
  };
  // ⌘/Ctrl held while choosing a session opens it in the other pane.
  const modifierRef = useRef(false);
  useEffect(() => {
    if (!open) return;
    const track = (e: KeyboardEvent | MouseEvent) => {
      modifierRef.current = e.ctrlKey || e.metaKey;
    };
    window.addEventListener("keydown", track, true);
    window.addEventListener("keyup", track, true);
    window.addEventListener("pointerdown", track, true);
    return () => {
      window.removeEventListener("keydown", track, true);
      window.removeEventListener("keyup", track, true);
      window.removeEventListener("pointerdown", track, true);
    };
  }, [open]);
  const openFromPalette = (key: string, messageId?: string) =>
    run(() => {
      openSession(key, modifierRef.current ? "other" : undefined);
      if (messageId) jumpToMessage(key, messageId, q, {
        query: q, project: filterProject, provider: filterProvider, period: filterPeriod, workspace: workspaceId,
      });
    });
  const { parentOf } = getSessionForest(useAppStore((s) => s.listed));
  const sessionContext = (key: string, project: string) => {
    const parent = parentOf.get(key);
    if (parent === undefined) return projectMap.get(project);
    return `${useAppStore.getState().sessionsByKey[parent]?.title || UNTITLED} › 서브에이전트`;
  };

  return (
    <DialogPrimitive.Root open={open} onOpenChange={setOpen}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ez-modal-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          aria-describedby={undefined}
          // Pressing a toast must not close the palette and lose the query.
          onInteractOutside={keepOpenForToast}
          className="ez-modal-content fixed left-1/2 top-[12vh] z-50 -translate-x-1/2 w-[calc(100vw-24px)] max-w-lg max-h-[82dvh] rounded-xl bg-panel border border-border2 shadow-2xl overflow-hidden text-text outline-none"
        >
          <DialogPrimitive.Title className="sr-only">명령 팔레트</DialogPrimitive.Title>
          <Command filter={paletteFilter} label="명령 팔레트" className="w-full flex flex-col max-h-[82dvh]">
            <div className="flex items-center gap-2 px-3 border-b border-border">
              <Search size={15} className="text-faint shrink-0" />
              <Command.Input
                value={query}
                onValueChange={setQuery}
                onCompositionStart={() => setComposing(true)}
                onCompositionEnd={(e) => { setComposing(false); setQuery(e.currentTarget.value); }}
                autoFocus
                placeholder="세션, 작업, 메모, 파일, 대화 내용 또는 명령 검색…"
                className="w-full h-11 bg-transparent text-[13.5px] text-text placeholder:text-faint outline-none"
              />
              <button
                type="button"
                onClick={() => setOpen(false)}
                className="text-[12px] font-mono px-1.5 py-0.5 rounded bg-panel2 border border-border text-dim cursor-pointer"
              >
                ESC
              </button>
            </div>

            {(q || filterProject || filterProvider || filterPeriod) && (
              <div className="flex flex-wrap items-center gap-1.5 px-3 py-2 border-b border-border bg-panel2/30 text-[12px]">
                {projects.length > 1 && (
                  <select
                    aria-label="프로젝트 필터"
                    value={filterProject}
                    onChange={(e) => { setFilterProject(e.target.value); chooseWorkspace(""); }}
                    className="h-7 max-w-full rounded border border-border bg-panel px-1.5 text-[12px] text-text outline-none"
                  >
                    <option value="">전체 프로젝트</option>
                    {projects.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                      </option>
                    ))}
                  </select>
                )}
                {providers.length > 1 && (
                  <select
                    aria-label="Provider 필터"
                    value={filterProvider}
                    onChange={(e) => setFilterProvider(e.target.value)}
                    className="h-7 max-w-full rounded border border-border bg-panel px-1.5 text-[12px] text-text outline-none"
                  >
                    <option value="">전체 Provider</option>
                    {providers.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name || p.id}
                      </option>
                    ))}
                  </select>
                )}
                <select
                  aria-label="기간 필터"
                  value={filterPeriod}
                  onChange={(e) => setFilterPeriod(e.target.value as "" | "1d" | "7d" | "30d")}
                  className="h-7 max-w-full rounded border border-border bg-panel px-1.5 text-[12px] text-text outline-none"
                >
                  <option value="">전체 기간</option>
                  <option value="1d">최근 24시간</option>
                  <option value="7d">최근 7일</option>
                  <option value="30d">최근 30일</option>
                </select>
                {(filterProject || filterProvider || filterPeriod) && (
                  <button
                    type="button"
                    onClick={() => {
                      setFilterProject("");
                      chooseWorkspace("");
                      setFilterProvider("");
                      setFilterPeriod("");
                    }}
                    className="text-[12px] text-accent hover:underline cursor-pointer px-1"
                  >
                    필터 초기화
                  </button>
                )}
              </div>
            )}

            {!!q && (
              <div className="space-y-1 px-3 pt-2 text-[12px] text-dim">
                {(filterProvider || filterPeriod) && <p>Provider와 기간은 세션·실행 내역·대화에 적용합니다.</p>}
                {composing ? <p role="status">입력을 마치면 검색합니다.</p> : !enough ? (
                  <p role="status">제목과 명령을 검색합니다. 파일과 대화 본문은 두 글자부터 검색합니다.</p>
                ) : workspace && (
                  <div className="flex min-w-0 items-center gap-2">
                    <span className="shrink-0">파일 범위</span>
                    {paths.length > 1 ? (
                      <select aria-label="검색할 작업 경로" className="min-w-0 flex-1 rounded border border-border bg-panel p-1"
                        value={workspace.id} onChange={(e) => chooseWorkspace(e.target.value)}>
                        {paths.map((w) => <option key={w.id} value={w.id}>{fileProject?.name} · {w.directory}</option>)}
                      </select>
                    ) : <span className="truncate" title={fileLabel}>{fileLabel}</span>}
                  </div>
                )}
                {reading && <p role="status">{[files.loading && "파일", index.loading && "세션·대화"].filter(Boolean).join(", ")} 검색 중…</p>}
                {files.data?.truncated && <p>파일 검색 결과 일부만 표시합니다.</p>}
                {files.error && <SearchFailure label="파일" error={files.error} retry={files.retry} />}
                {index.error && <SearchFailure label="세션·대화" error={index.error} retry={index.retry} />}
                {workError && <SearchFailure label="작업·메모" error={workError} retry={reloadWork} />}
              </div>
            )}
            {coverage && (
              <p className="px-3 pt-2 text-[12px] text-dim">
                {coverage.chunked
                  ? `대화 색인 ${coverage.complete}/${coverage.sessions}세션 · 메시지당 최대 ${Math.round((coverage.maxBytes ?? 131072) / 1024)}KB 본문`
                  : `대화 색인 ${coverage.complete}/${coverage.sessions}세션 · 메시지당 처음 ${coverage.characters.toLocaleString()}자`}
              </p>
            )}
            <Command.List
              className="max-h-[60dvh] overflow-y-auto p-1.5"
              onPointerDown={(e) => {
                if (e.button === 0) pressing.current = true;
              }}
            >
              {!reading && !composing && !failed && (
                <Command.Empty className="py-8 text-center text-[12.5px] text-faint">
                  {coverage && coverage.complete < coverage.sessions ? "현재 색인된 범위에 일치하는 항목이 없습니다." :
                    q && !enough ? "일치하는 제목이나 명령이 없습니다." : "일치하는 항목이 없습니다."}
                </Command.Empty>
              )}

              {fileHits.length > 0 && workspaceId && (
                <Command.Group heading="워크스페이스 파일 열기" className={GROUP_HEADING_CLS}>
                  {fileHits.map((f) => (
                    <CmdItem
                      key={`file:${f.path}`}
                      icon={<FileCode2 size={14} />}
                      label={f.path}
                      meta={fileLabel}
                      match={[q, 0.89]}
                      onSelect={() => run(() => jumpToFile(workspaceId, f.path))}
                    />
                  ))}
                </Command.Group>
              )}

              {works.length > 0 && (
                <Command.Group heading="작업과 메모" className={GROUP_HEADING_CLS}>
                  {works.map(({ kind, item, score }) => (
                    <CmdItem
                      key={item.id}
                      icon={kind === "task" ? <StatusMark status={item.status} /> : <StickyNote size={14} />}
                      label={kind === "task" ? `#${item.number} ${item.title}` : item.title}
                      meta={projectMap.get(item.project)}
                      searchValue={item.id}
                      match={[q, score]}
                      onSelect={() => run(() => openWork(undefined, { kind, project: item.project, id: item.id }))}
                    />
                  ))}
                </Command.Group>
              )}

              {hits.messages.length > 0 && (
                <Command.Group heading="대화 내용 일치" className={GROUP_HEADING_CLS}>
                  {hits.messages.map(({ session: s, label, score, messageId }) => (
                    <CmdItem
                      key={`${s.key}:${messageId ?? "msg"}`}
                      icon={<MessageSquare size={14} />}
                      label={label}
                      meta={s.title || projectMap.get(s.project) || s.key}
                      searchValue={s.key}
                      match={[q, score]}
                      onSelect={() => openFromPalette(s.key, messageId)}
                    />
                  ))}
                </Command.Group>
              )}

              {hits.tasks.length > 0 && (
                <Command.Group heading="실행 내역 일치" className={GROUP_HEADING_CLS}>
                  {hits.tasks.map(({ session: s, label, score }) => (
                    <CmdItem
                      key={s.key}
                      icon={<Terminal size={14} />}
                      label={label}
                      meta={s.title || projectMap.get(s.project) || s.key}
                      searchValue={s.key}
                      match={[q, score]}
                      onSelect={() => openFromPalette(s.key)}
                    />
                  ))}
                </Command.Group>
              )}

              <Command.Group heading="빠른 작업" className={GROUP_HEADING_CLS}>
                <CmdItem icon={<Plus size={14} />} label="새 에이전트 세션 즉시 시작" onSelect={() => run(() => openDraftSession())} />
                <CmdItem icon={<FolderPlus size={14} />} label="프로젝트 등록" onSelect={() => run(() => setAddProjectOpen(true))} />
                <CmdItem icon={<LayoutGrid size={14} />} label="전체 프로젝트 개요" onSelect={() => run(openOverview)} />
                <CmdItem icon={<Plus size={14} />} label="작업 추가" onSelect={() => run(() => setWorkDialog({ kind: "new" }))} />
                <CmdItem icon={<ListTodo size={14} />} label="작업과 메모 열기" onSelect={() => run(() => openWork())} />
                <CmdItem icon={<Bell size={14} />} label="응답 필요 열기" onSelect={() => run(() => setAttentionOpen(true))} />
                <CmdItem icon={<Activity size={14} />} label="작업 중인 세션 보기" onSelect={() => run(() => openCollection("running"))} />
                <CmdItem icon={<CircleCheck size={14} />} label="확인할 세션 보기" onSelect={() => run(() => openCollection("review"))} />
                <CmdItem icon={<Server size={14} />} label="Provider 관리" onSelect={() => run(openProviders)} />
                <CmdItem icon={<BarChart3 size={14} />} label="사용량 보기 (토큰 차트 · 세션별 표)" onSelect={() => run(openUsage)} />
                <CmdItem icon={<CalendarClock size={14} />} label="예약 열기" onSelect={() => run(() => openSchedules())} />
                <CmdItem icon={<Sparkles size={14} />} label="프롬프트 스니펫 관리" onSelect={() => run(() => setSnippetsOpen(true))} />
                <CmdItem icon={<Stethoscope size={14} />} label="진단 열기" onSelect={() => run(openDiagnostics)} />
                <CmdItem icon={<Settings size={14} />} label="설정 열기" onSelect={() => run(() => setSettingsOpen(true))} />
              </Command.Group>

              {visibleProjects.length > 0 && (
                <Command.Group heading="프로젝트에서 새 세션" className={GROUP_HEADING_CLS}>
                  {visibleProjects.map((p) => (
                    <CmdItem
                      key={`proj:${p.id}`}
                      icon={<Folder size={14} className="text-folder" />}
                      label={p.name}
                      searchValue={p.id}
                      match={matchedProjects.has(p.id) ? [q, 0.9] : undefined}
                      meta={`${p.workspaces.length}개 워크스페이스`}
                      onSelect={() => run(() => openDraftSession(p.id))}
                    />
                  ))}
                </Command.Group>
              )}

              <Command.Group heading="레이아웃 · 도구 · 테마" className={GROUP_HEADING_CLS}>
                <CmdItem icon={<PanelLeft size={14} />} label={PANE_TERMS.toggleLeftSidebar} shortcut={shortcutLabel("B")} onSelect={() => run(toggleLeftSidebar)} />
                <CmdItem icon={<PanelRight size={14} />} label={PANE_TERMS.toggleRightTools} shortcut={shortcutLabel("J")} onSelect={() => run(() => toggleTools(isDesktop))} />
                {paneCommands && (
                  <CmdItem icon={<Columns2 size={14} />} label={PANE_TERMS.toggleSplit} shortcut={shortcutLabel("\\")} onSelect={() => run(toggleSplitMode)} />
                )}
                {paneCommands && (layout.right || layout.left.tabs.length > 1) && (
                  <CmdItem
                    icon={<ArrowLeftRight size={14} />}
                    label={PANE_TERMS.moveToOtherPane}
                    onSelect={() => run(() => moveTabToOtherPane(focusedTab(layout)))}
                  />
                )}
                {paneCommands && layout.right && (
                  <CmdItem icon={<PanelRightClose size={14} />} label={PANE_TERMS.closeSplit} onSelect={() => run(() => closePane(layout.focused))} />
                )}
                {/* The bottom dock exists only on wide screens. */}
                {isDesktop && (
                  <CmdItem icon={<PanelBottom size={14} />} label={dockTerm(terminalDockedBottom)} shortcut={shortcutLabel("`")} onSelect={() => run(toggleTerminalDockedBottom)} />
                )}
                {/* On a narrow screen the tools open in the sheet, not in the (absent) right sidebar. */}
                <CmdItem icon={<FileCode2 size={14} />} label="도구: 파일 탐색기 열기" onSelect={() => run(() => openTool("files", isDesktop))} />
                <CmdItem icon={<GitBranch size={14} />} label="도구: Git 변경 / Diff 열기" onSelect={() => run(() => openTool("git", isDesktop))} />
                <CmdItem icon={<GitPullRequest size={14} />} label="도구: GitHub 이슈 / PR 열기" onSelect={() => run(() => openTool("github", isDesktop))} />
                <CmdItem icon={<Terminal size={14} />} label="도구: 터미널 열기" onSelect={() => run(() => openTool("terminal", isDesktop))} />
                <CmdItem icon={<BarChart3 size={14} />} label="도구: 토큰 사용량 / 부하 열기" onSelect={() => run(() => openTool("usage", isDesktop))} />
                <CmdItem icon={<Puzzle size={14} />} label="도구: 확장 (MCP · Skill · Plugin) 열기" onSelect={() => run(() => openTool("extensions", isDesktop))} />
                <CmdItem
                  icon={theme === "light" ? <Moon size={14} /> : <Sun size={14} />}
                  label={theme === "light" ? "다크 테마로 전환" : "라이트 테마로 전환"}
                  onSelect={() => run(() => setTheme(theme === "light" ? "dark" : "light"))}
                />
                <CmdItem
                  icon={<Cpu size={14} />}
                  label={reducedMotion ? "CPU 절약 모드 끄기 (애니메이션 켜기)" : "CPU 절약 모드 켜기 (애니메이션·블러 끄기)"}
                  onSelect={() => run(() => setReducedMotion(!reducedMotion))}
                />
              </Command.Group>

              {hits.sessions.length > 0 && (
                <Command.Group heading="세션으로 이동" className={GROUP_HEADING_CLS}>
                  {hits.sessions.map(({ session: s, label, score }) => (
                    <CmdItem
                      key={s.key}
                      icon={<span className="w-3.5 flex justify-center"><StateDot sessionKey={s.key} /></span>}
                      label={label}
                      match={q ? [q, score] : undefined}
                      meta={sessionContext(s.key, s.project)}
                      searchValue={s.key}
                      onSelect={() => openFromPalette(s.key)}
                    />
                  ))}
                </Command.Group>
              )}
            </Command.List>
          </Command>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

const GROUP_HEADING_CLS =
  "[&_[cmdk-group-heading]]:px-2 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-[12px] [&_[cmdk-group-heading]]:font-semibold [&_[cmdk-group-heading]]:text-faint";

function SearchFailure({ label, error, retry }: { label: string; error: string; retry: () => void }) {
  return (
    <div role="alert" className="flex items-center justify-between gap-2 text-warning">
      <span className="min-w-0 truncate" title={error}>{label} 검색 실패 · {error}</span>
      <button type="button" className="shrink-0 text-accent underline" onClick={retry}>{label} 다시 검색</button>
    </div>
  );
}

function CmdItem({
  icon,
  label,
  meta,
  shortcut,
  searchValue,
  match,
  onSelect,
}: {
  icon: React.ReactNode;
  label: string;
  meta?: string;
  shortcut?: string;
  searchValue?: string;
  match?: [query: string, score: number];
  onSelect: () => void;
}) {
  return (
    <Command.Item
      value={`${label} ${meta ?? ""} ${searchValue ?? ""} ${match?.join(" ") ?? ""}`}
      keywords={match?.map(String)}
      onSelect={onSelect}
      className="flex items-center gap-2.5 px-2.5 py-2 rounded-md text-[12.5px] text-text cursor-pointer select-none data-[selected=true]:bg-panel2"
    >
      <span className="flex text-dim shrink-0">{icon}</span>
      <span className="flex-1 truncate">{label}</span>
      {meta && <span title={meta} className="text-[12px] text-faint truncate max-w-[140px]">{meta}</span>}
      {shortcut && <kbd className="text-[12px] font-mono text-faint px-1 py-0.5 rounded bg-panel2 border border-border">{shortcut}</kbd>}
    </Command.Item>
  );
}
