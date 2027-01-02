import * as DialogPrimitive from "@radix-ui/react-dialog";
import { Command } from "cmdk";
import { FileCode2, Folder, MessageSquare, Search, StickyNote, Terminal, X } from "lucide-react";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { paletteResults, paletteWork, rankPalette, type PaletteGroup, type PaletteSearch } from "../../lib/palette-results";
import { api } from "../../lib/api";
import { getSessionForest } from "../../lib/session-forest";
import type { Session } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useToolsWorkspace } from "../../store/use-tools-workspace";
import { reloadWork, useWork } from "../../store/work";
import { DialogRoot, keepOpenForToast, useFocusBack } from "../../ui/dialog";
import { cn } from "../../lib/utils";
import { usePaletteCommands, type PaletteRow } from "./palette-commands";
import { usePaletteRead } from "./use-palette-read";
import { StateDot } from "../SessionProgress";
import { UNTITLED } from "../SessionRow";
import { StatusMark } from "../work/parts";
import { Button, Kbd, Select } from "../../ui/primitives";
import { LINK } from "../../ui/link";

const NO_SESSIONS: Session[] = [];

interface QuickFileHit {
  path: string;
}

export function CommandPalette() {
  const open = useUI((s) => s.commandPaletteOpen);
  const focus = useFocusBack(open);
  const setOpen = useUI((s) => s.setCommandPaletteOpen);

  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const sessions = useAppStore((s) => (open ? s.sessions : NO_SESSIONS));

  const openSession = useUI((s) => s.openSession);
  const openDraftSession = useUI((s) => s.openDraftSession);
  const openWork = useUI((s) => s.openWork);
  const jumpToFile = useUI((s) => s.jumpToFile);
  const jumpToMessage = useUI((s) => s.jumpToMessage);

  const seed = useUI((s) => s.paletteQuery);
  const [query, setQuery] = useState(seed?.query ?? "");
  const [filterProject, setFilterProject] = useState(seed?.project ?? "");
  const [filterProvider, setFilterProvider] = useState(seed?.provider ?? "");
  const [filterPeriod, setFilterPeriod] = useState<"" | "1d" | "7d" | "30d">(seed?.period ?? "");
  const [chosenWorkspace, chooseWorkspace] = useState(seed?.workspace ?? "");
  const [composing, setComposing] = useState(false);
  /** The user has chosen a row since the query was typed. */
  const userChose = useRef(false);
  const owners = useAppStore((s) => s.providers.map((p) => [p.id, p.epoch, p.storageScope].join("/")).join("|"));
  const remembered = useUI((s) => s.workspaceByProject);
  const tools = useToolsWorkspace();
  const fileProject = filterProject ? projects.find((p) => p.id === filterProject) : tools.project;
  const commands = usePaletteCommands(fileProject);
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
      userChose.current = false;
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
  const openFound = (key: string, messageId?: string) => {
    openSession(key, modifierRef.current ? "other" : undefined);
    if (messageId) jumpToMessage(key, messageId, q, {
      query: q, project: filterProject, provider: filterProvider, period: filterPeriod, workspace: workspaceId,
    });
  };
  const { parentOf } = getSessionForest(useAppStore((s) => s.listed));
  const sessionContext = (key: string, project: string) => {
    const parent = parentOf.get(key);
    if (parent === undefined) return projectMap.get(project);
    return `${useAppStore.getState().sessionsByKey[parent]?.title || UNTITLED} › 서브에이전트`;
  };

  const sessionRows: PaletteGroup<PaletteRow> = {
    id: "sessions",
    heading: "세션",
    others: "그 밖의 세션",
    rows: hits.sessions.map(({ session: s, label, score }) => ({
      id: `session:${s.key}`,
      label,
      place: sessionContext(s.key, s.project),
      score,
      icon: <StateDot sessionKey={s.key} />,
      onSelect: () => openFound(s.key),
    })),
  };
  const projectRows: PaletteGroup<PaletteRow> = {
    id: "projects",
    heading: "프로젝트에서 새 세션",
    rows: visibleProjects.map((p) => ({
      id: `new-session:${p.id}`,
      label: p.name,
      place: `작업 경로 ${p.workspaces.length}개`,
      words: p.id,
      // The server found it by something the row does not say.
      score: matchedProjects.has(p.id) && !p.name.toLowerCase().includes(q.toLowerCase()) ? 0.9 : undefined,
      icon: <Folder size={14} className="text-folder" />,
      onSelect: () => openDraftSession(p.id),
    })),
  };
  // In the order of groups that fit equally well. Before something is typed, all
  // sessions stand at the end and the parts of the settings are left out.
  const groups = q
    ? rankPalette([
        commands.start,
        commands.screens,
        sessionRows,
        {
          id: "work",
          heading: "작업과 메모",
          rows: works.map(({ kind, item, score }) => ({
            id: `${kind}:${item.id}`,
            label: kind === "task" ? `#${item.number} ${item.title}` : item.title,
            place: projectMap.get(item.project),
            score,
            icon: kind === "task" ? <StatusMark status={item.status} /> : <StickyNote size={14} />,
            onSelect: () => openWork(undefined, { kind, project: item.project, id: item.id }),
          })),
        },
        projectRows,
        commands.arrangement,
        ...commands.settings,
        {
          id: "runs",
          heading: "실행 내역",
          rows: hits.tasks.map(({ session: s, label, score }) => ({
            id: `run:${s.key}`,
            label,
            place: s.title || projectMap.get(s.project) || s.key,
            score,
            icon: <Terminal size={14} />,
            onSelect: () => openFound(s.key),
          })),
        },
        {
          id: "messages",
          heading: "대화 내용",
          rows: hits.messages.map(({ session: s, label, score, messageId }) => ({
            id: `message:${s.key}:${messageId ?? ""}`,
            label,
            place: s.title || projectMap.get(s.project) || s.key,
            score,
            icon: <MessageSquare size={14} />,
            onSelect: () => openFound(s.key, messageId),
          })),
        },
        {
          id: "files",
          heading: "파일",
          rows: workspaceId
            ? fileHits.map(({ path }) => ({
                id: `file:${path}`,
                label: path.slice(path.lastIndexOf("/") + 1),
                about: path.slice(0, Math.max(0, path.lastIndexOf("/"))),
                score: 0.89,
                icon: <FileCode2 size={14} />,
                onSelect: () => jumpToFile(workspaceId, path),
              }))
            : [],
        },
      ], q)
    : rankPalette([commands.start, commands.screens, projectRows, commands.arrangement, sessionRows], "");

  // Until the user chooses another row, Enter opens the one on top, also when it
  // got there later. cmdk stays with the row that was on top when the query was
  // typed; the key that chooses the first row also tells it to screen readers.
  const root = useRef<HTMLDivElement>(null);
  const first = groups[0]?.rows[0]?.id;
  useLayoutEffect(() => {
    if (open && !userChose.current) root.current?.dispatchEvent(new KeyboardEvent("keydown", { key: "Home", bubbles: true }));
  }, [open, first]);

  return (
    <DialogRoot open={open} onOpenChange={setOpen}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ez-modal-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          {...focus}
          aria-describedby={undefined}
          // Pressing a toast must not close the palette and lose the query.
          onInteractOutside={keepOpenForToast}
          className="ez-modal-content fixed left-1/2 top-[12vh] z-50 -translate-x-1/2 w-[calc(100vw-24px)] max-w-lg max-h-[82dvh] rounded-xl bg-panel border border-border2 shadow-2xl overflow-hidden text-text outline-none"
        >
          <DialogPrimitive.Title className="sr-only">명령 팔레트</DialogPrimitive.Title>
          {/* What is shown, and in which order, is decided here and not by cmdk, which
              orders the rows of a group but not the groups. */}
          <Command
            ref={root}
            shouldFilter={false}
            label="명령 팔레트"
            onKeyDown={(e) => {
              if (/^(Arrow(Up|Down)|End)$/.test(e.key) || (e.ctrlKey && /^[njpk]$/.test(e.key))) userChose.current = true;
            }}
            className="w-full flex flex-col max-h-[82dvh]"
          >
            <div className="flex items-center gap-2 touch:gap-3 px-3 border-b border-border">
              <Search size={15} className="text-faint shrink-0" />
              <Command.Input
                value={query}
                onValueChange={(text) => { userChose.current = false; setQuery(text); }}
                onCompositionStart={() => setComposing(true)}
                onCompositionEnd={(e) => { setComposing(false); setQuery(e.currentTarget.value); }}
                autoFocus
                placeholder="세션, 작업, 메모, 파일, 대화 내용 또는 명령 검색…"
                className="w-full h-[44px] bg-transparent text-14 text-text placeholder:text-faint outline-none"
              />
              <button
                type="button"
                aria-label="닫기 (ESC)"
                onClick={() => setOpen(false)}
                className="touch-hit inline-flex h-24px shrink-0 items-center rounded border border-border bg-panel2 px-1.5 font-mono text-12 text-dim hover:text-text cursor-pointer"
              >
                <span className="touch:hidden">ESC</span>
                <X size={13} aria-hidden className="hidden touch:block" />
              </button>
            </div>

            {(q || filterProject || filterProvider || filterPeriod) && (
              <div className="flex flex-wrap items-center gap-1.5 px-3 py-2 border-b border-border bg-panel2/30 text-12">
                {projects.length > 1 && (
                  <Select
                    size="bar"
                    aria-label="프로젝트 필터"
                    value={filterProject}
                    onChange={(e) => { setFilterProject(e.target.value); chooseWorkspace(""); }}
                    className="max-w-full"
                  >
                    <option value="">전체 프로젝트</option>
                    {projects.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name}
                      </option>
                    ))}
                  </Select>
                )}
                {providers.length > 1 && (
                  <Select
                    size="bar"
                    aria-label="Provider 필터"
                    value={filterProvider}
                    onChange={(e) => setFilterProvider(e.target.value)}
                    className="max-w-full"
                  >
                    <option value="">전체 Provider</option>
                    {providers.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.name || p.id}
                      </option>
                    ))}
                  </Select>
                )}
                <Select
                  size="bar"
                  aria-label="기간 필터"
                  value={filterPeriod}
                  onChange={(e) => setFilterPeriod(e.target.value as "" | "1d" | "7d" | "30d")}
                  className="max-w-full"
                >
                  <option value="">전체 기간</option>
                  <option value="1d">최근 24시간</option>
                  <option value="7d">최근 7일</option>
                  <option value="30d">최근 30일</option>
                </Select>
                {(filterProject || filterProvider || filterPeriod) && (
                  <Button
                    size="24"
                    variant="ghost"
                    onClick={() => {
                      setFilterProject("");
                      chooseWorkspace("");
                      setFilterProvider("");
                      setFilterPeriod("");
                    }}
                  >
                    필터 초기화
                  </Button>
                )}
              </div>
            )}

            {!!q && (
              <div className="space-y-1 px-3 pt-2 text-12 text-dim">
                {(filterProvider || filterPeriod) && <p>Provider와 기간은 세션·실행 내역·대화에 적용합니다.</p>}
                {composing ? <p role="status">입력을 마치면 검색합니다.</p> : !enough ? (
                  <p role="status">제목과 명령을 검색합니다. 파일과 대화 본문은 두 글자부터 검색합니다.</p>
                ) : workspace && (
                  <div className="flex min-w-0 items-center gap-2">
                    <span className="shrink-0">파일 범위</span>
                    {paths.length > 1 ? (
                      <Select size="bar" aria-label="검색할 작업 경로" className="min-w-0 flex-1"
                        value={workspace.id} onChange={(e) => chooseWorkspace(e.target.value)}>
                        {paths.map((w) => <option key={w.id} value={w.id}>{fileProject?.name} · {w.directory}</option>)}
                      </Select>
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
              <p className="px-3 pt-2 text-12 text-dim">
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
              onPointerMove={() => (userChose.current = true)}
              onWheel={() => (userChose.current = true)}
            >
              {!reading && !composing && !failed && (
                <Command.Empty className="py-8 text-center text-13 text-faint">
                  {coverage && coverage.complete < coverage.sessions ? "현재 색인된 범위에 일치하는 항목이 없습니다." :
                    q && !enough ? "일치하는 제목이나 명령이 없습니다." : "일치하는 항목이 없습니다."}
                </Command.Empty>
              )}

              {groups.map((group) => (
                <Command.Group key={group.id} heading={group.heading} className={GROUP_HEADING_CLS}>
                  {group.rows.map((row) => (
                    <Row key={row.id} row={row} onChoose={() => run(row.onSelect)} />
                  ))}
                </Command.Group>
              ))}
            </Command.List>
          </Command>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogRoot>
  );
}

const GROUP_HEADING_CLS =
  "[&_[cmdk-group-heading]]:px-2 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-12 [&_[cmdk-group-heading]]:font-semibold [&_[cmdk-group-heading]]:text-faint";

function SearchFailure({ label, error, retry }: { label: string; error: string; retry: () => void }) {
  return (
    <div role="alert" className="flex items-center justify-between gap-2 text-warning">
      <span className="min-w-0 truncate" title={error}>{label} 검색 실패 · {error}</span>
      <button type="button" className={LINK} onClick={retry}>{label} 다시 검색</button>
    </div>
  );
}

function Row({ row: { id, label, about, place, shortcut, icon }, onChoose }: { row: PaletteRow; onChoose: () => void }) {
  return (
    <Command.Item
      value={id}
      onSelect={onChoose}
      className="flex items-center gap-2.5 px-2.5 py-2 touch:min-h-[44px] rounded-md text-13 text-text cursor-pointer select-none data-[selected=true]:bg-panel2"
    >
      <span className="flex w-3.5 shrink-0 justify-center text-dim">{icon}</span>
      <span title={label} className={cn("truncate", about ? "max-w-[70%] shrink-0" : "min-w-0 flex-1")}>{label}</span>
      {about && <span title={about} className="min-w-0 flex-1 truncate text-12 text-dim">{about}</span>}
      {place && <span title={place} className="max-w-[140px] shrink-0 truncate text-12 text-dim">{place}</span>}
      {shortcut && <span className="shrink-0 touch:hidden"><Kbd>{shortcut}</Kbd></span>}
    </Command.Item>
  );
}
