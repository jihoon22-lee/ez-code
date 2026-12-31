import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { focusedView, visibleKeys } from "../lib/pane-layout";
import { buildSessionForest } from "../lib/session-forest";
import { hasWords, inPlace, rowHeight, searchText, searchWords, shiftOf, sidebarRows, sortProjects } from "../lib/sidebar-rows";
import type { Project } from "../lib/types";
import { cn, workspaceLabel } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { unsavedLossNotice, useDirtyEditors } from "../store/editor-buffers";
import { unregisterProject } from "../store/project-actions";
import { projectMenu } from "../store/project-menu";
import { useRemovalImpact } from "../store/removal-impact";
import { useTallRows } from "../store/session-lists";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { ConfirmDialog } from "../ui/confirm-dialog";
import { useCoarsePointer } from "../ui/use-coarse-pointer";
import { useHeld } from "../ui/use-held";
import { SidebarFoot, SidebarTools, SidebarViews } from "./SidebarHead";
import { EmptyRow, PinnedHeading, ProjectRow, SessionItemRow } from "./SidebarRows";

export const LeftSidebar = memo(function LeftSidebar({ mobile }: { mobile?: boolean }) {
  const projects = useAppStore((s) => s.projects);
  const coarse = useCoarsePointer();
  const touch = Boolean(mobile) || coarse;

  const mainView = useUI((s) => s.mainView);
  const layout = useUI((s) => s.layout);
  const query = useUI((s) => s.sidebarQuery);
  const archived = useUI((s) => s.sidebarFilter === "archived");
  const folded = useUI((s) => s.collapsedProjects);
  const pinned = useUI((s) => s.pinnedSessions);
  const unfolded = useUI((s) => s.expandedSessions);
  const reveal = useUI((s) => s.sidebarReveal);

  const [unregisterTarget, setUnregisterTarget] = useState<Project | null>(null);
  const unregisterImpact = useRemovalImpact(unregisterTarget ? { project: unregisterTarget.id } : null);
  // Unregistering drops the unsaved editor buffers of the project's workspaces.
  const unsaved = useDirtyEditors();
  const unregisterLoss = unregisterTarget
    ? unsavedLossNotice(
        unsaved,
        unregisterTarget.workspaces.map((w) => w.id),
        unregisterTarget.workspaces.length > 1
          ? (id) => {
              const w = unregisterTarget.workspaces.find((x) => x.id === id);
              return w ? workspaceLabel(w) : id;
            }
          : undefined,
      )
    : "";
  const menuOf = useCallback((project: Project) => projectMenu(project, setUnregisterTarget), []);

  // Sessions on screen: the focused pane's is highlighted strongly, the other
  // pane's subtly.
  const focusedKey = mainView === "session" ? focusedView(layout) : "";
  const otherVisible = useMemo(
    () => new Set(mainView === "session" ? visibleKeys(layout).filter((k) => k !== focusedKey) : []),
    [mainView, layout, focusedKey],
  );

  // Which sessions there are and in which order, and which have a second line;
  // what each is at is up to its row. Both stay as they are while the user's
  // hand is on the list, so that no row slips under the pointer.
  const listed = useAppStore((s) => s.listed);
  const tall = useTallRows();
  const now = useMemo(() => ({ listed, tall }), [listed, tall]);
  const listRef = useRef<HTMLDivElement>(null);
  const seen = useHeld(listRef, now);
  // What the user does to a session shows at once all the same.
  const sessions = useMemo(() => (seen.listed === listed ? listed : inPlace(seen.listed, listed)), [seen, listed]);

  const forest = useMemo(() => buildSessionForest(sessions.filter((s) => Boolean(s.archived) === archived)), [sessions, archived]);
  const words = useMemo(() => searchWords(query), [query]);
  // Titles change while a session works; the list only when that changes who is found.
  const foundKeys = useAppStore((s) => {
    if (!words.length) return "";
    const project = new Map(s.projects.map((p) => [p.id, p]));
    const provider = new Map(s.providers.map((p) => [p.id, p.name]));
    return s.sessions
      .filter((x) => hasWords(searchText(x, project.get(x.project), provider.get(x.provider) ?? ""), words))
      .map((x) => x.key)
      .join("\n");
  });
  const found = useMemo(() => new Set(foundKeys.split("\n")), [foundKeys]);
  const sorted = useMemo(() => sortProjects(projects), [projects]);
  const rows = useMemo(
    () => sidebarRows({ projects: sorted, forest, archived, words, found, pinned, folded, unfolded, tall: seen.tall }),
    [sorted, forest, archived, words, found, pinned, folded, unfolded, seen.tall],
  );

  // A shown sub-agent hidden in a collapsed parent highlights the nearest
  // visible ancestor instead.
  const highlight = useMemo(() => {
    const shown = new Set<string>();
    for (const r of rows) if (r.kind === "session") shown.add(r.session);
    const resolve = (key: string) => {
      if (!key || shown.has(key)) return key;
      return forest.ancestors(key).find((a) => shown.has(a)) ?? key;
    };
    return { focused: resolve(focusedKey), others: new Set([...otherVisible].map(resolve)) };
  }, [rows, forest, focusedKey, otherVisible]);

  // Every row has the height it is told to have, so the places of all are
  // known before any is drawn. They are worked out anew when this changes.
  const rowKey = useCallback((i: number) => (touch ? "touch " : "") + (rows[i]?.key ?? i), [rows, touch]);
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => listRef.current,
    estimateSize: (i) => (rows[i] ? rowHeight(rows[i], touch) : 0),
    getItemKey: rowKey,
    overscan: 4,
  });

  // Sessions that start, end or come above what the user looks at do not move
  // it. Folding does: what was pressed stays, and the rest makes room.
  const drawn = useRef({ rows, touch, folded, unfolded, query, archived });
  useLayoutEffect(() => {
    const was = drawn.current;
    drawn.current = { rows, touch, folded, unfolded, query, archived };
    const list = listRef.current;
    if (!list || was.rows === rows) return;
    if (was.query !== query || was.archived !== archived) list.scrollTop = 0;
    else if (list.scrollTop > 0 && was.touch === touch && was.folded === folded && was.unfolded === unfolded) {
      const by = shiftOf(was.rows, rows, touch, list.scrollTop, list.scrollTop + list.clientHeight);
      if (by) list.scrollTop += by;
    }
  }, [rows, touch, folded, unfolded, query, archived]);

  // "사이드바에서 보기": scroll to the row and flash it for a moment.
  const [flashKey, setFlashKey] = useState("");
  const handledReveal = useRef(0);
  const flashTimer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(flashTimer.current), []);
  useEffect(() => {
    if (!reveal || reveal.seq === handledReveal.current) return;
    const index = rows.findIndex((r) => r.kind === "session" && r.session === reveal.key);
    if (index < 0) {
      // It came while the list is held: its row will be there in a moment.
      if (seen !== now && !seen.listed.some((s) => s.key === reveal.key)) return;
      // The user's own search or the archive hides the row. Say so and let
      // them decide; what they set is never reset for them.
      handledReveal.current = reveal.seq;
      const session = useAppStore.getState().sessionsByKey[reveal.key];
      if (!session) return;
      const elsewhere = Boolean(session.archived) !== archived;
      toast(
        "지금 목록에는 보이지 않는 세션입니다",
        "info",
        !elsewhere ? "찾는 말과 맞지 않습니다." : session.archived ? "보관함에 있습니다." : "지금은 보관한 세션만 보고 있습니다.",
        {
          label: "목록에서 보기",
          run: () => {
            const ui = useUI.getState();
            ui.setSidebarQuery("");
            ui.setSidebarFilter(session.archived ? "archived" : "all");
            ui.revealInSidebar(session.key);
          },
        },
      );
      return;
    }
    handledReveal.current = reveal.seq;
    virtualizer.scrollToIndex(index, { align: "center" });
    setFlashKey(reveal.key);
    window.clearTimeout(flashTimer.current);
    flashTimer.current = window.setTimeout(() => setFlashKey(""), 1800);
  }, [reveal, rows, virtualizer, archived, seen, now]);

  return (
    <div className={cn("flex flex-col h-full bg-panel select-none", !mobile && "border-r border-border")}>
      <SidebarViews touch={touch} />
      <SidebarTools projects={projects.length} touch={touch} />

      {/* The browser is not to keep a row in place by itself as well. */}
      <div ref={listRef} className="flex-1 overflow-y-auto px-[8px] pb-[8px] [overflow-anchor:none]">
        {rows.length === 0 ? (
          <div className="px-3 py-8 text-center text-12 text-faint">{projects.length === 0 ? "등록된 프로젝트가 없습니다." : "일치하는 항목이 없습니다."}</div>
        ) : (
          <div style={{ height: virtualizer.getTotalSize(), position: "relative" }}>
            {virtualizer.getVirtualItems().map(({ index, start, size }) => {
              const row = rows[index];
              if (!row) return null;
              return (
                <div key={row.key} data-index={index} style={{ position: "absolute", top: 0, left: 0, width: "100%", height: size, transform: `translateY(${start}px)` }}>
                  {row.kind === "pinned" ? (
                    <PinnedHeading />
                  ) : row.kind === "empty" ? (
                    <EmptyRow>{row.text}</EmptyRow>
                  ) : row.kind === "project" ? (
                    <ProjectRow project={row.project} count={row.count} roots={row.roots} folded={row.folded} searching={words.length > 0} touch={touch} menu={menuOf} />
                  ) : (
                    <SessionItemRow
                      sessionKey={row.session}
                      lines={row.lines}
                      branch={row.branch}
                      depth={row.depth}
                      childCount={row.children}
                      below={row.below}
                      unfolded={row.unfolded}
                      active={highlight.focused === row.session}
                      visibleElsewhere={!mobile && highlight.others.has(row.session)}
                      flash={flashKey === row.session}
                      searching={words.length > 0}
                      touch={touch}
                      splitAvailable={!mobile}
                    />
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      <SidebarFoot touch={touch} />

      <ConfirmDialog
        open={Boolean(unregisterTarget)}
        onOpenChange={(open) => { if (!open) setUnregisterTarget(null); }}
        title="프로젝트 등록 해제"
        description={`"${unregisterTarget?.name ?? ""}" 프로젝트를 ez-code 목록에서 해제합니다. 로컬 폴더, Git 저장소, 대화 기록은 보존됩니다. 작업과 메모는 같은 폴더를 다시 등록하면 다시 보입니다.\n실행 중인 작업이나 응답이 필요한 요청, 열린 터미널이 있으면 안전하게 차단됩니다.${unregisterLoss ? `\n\n${unregisterLoss}` : ""}${unregisterImpact.note}`}
        disabled={unregisterImpact.loading}
        confirmLabel="등록 해제"
        danger
        onConfirm={async () => {
          if (unregisterTarget) await unregisterProject(unregisterTarget);
        }}
      />
    </div>
  );
});
