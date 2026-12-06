import { useMemo } from "react";
import { Columns2, Plus, X } from "lucide-react";
import { Group, Panel, Separator } from "react-resizable-panels";
import { cn, statusMeta } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { useUI } from "../store/ui-store";
import { Button } from "../ui/primitives";
import { ChatPane } from "./ChatPane";
import { ErrorBoundary } from "./ErrorBoundary";

export function SessionWorkspace() {
  const sessions = useAppStore((s) => s.sessions);
  const projects = useAppStore((s) => s.projects);

  const openTabs = useUI((s) => s.openTabs);
  const splitMode = useUI((s) => s.splitMode);
  const focusedPane = useUI((s) => s.focusedPane);
  const activeSessionLeft = useUI((s) => s.activeSessionLeft);
  const activeSessionRight = useUI((s) => s.activeSessionRight);
  const openSession = useUI((s) => s.openSession);
  const closeTab = useUI((s) => s.closeTab);
  const setFocusedPane = useUI((s) => s.setFocusedPane);
  const toggleSplitMode = useUI((s) => s.toggleSplitMode);
  const openNewSessionModal = useUI((s) => s.openNewSessionModal);

  const sessionMap = useMemo(() => new Map(sessions.map((s) => [s.key, s])), [sessions]);
  const projectMap = useMemo(() => new Map(projects.map((p) => [p.id, p.name])), [projects]);

  const validTabs = useMemo(() => openTabs.filter((k) => sessionMap.has(k)), [openTabs, sessionMap]);
  const leftSession = sessionMap.get(activeSessionLeft) ?? sessionMap.get(validTabs[0] ?? "");
  const rightSession = splitMode ? sessionMap.get(activeSessionRight) : undefined;

  if (!leftSession) {
    return (
      <div className="h-full flex flex-col items-center justify-center gap-3 text-dim p-6">
        <p className="text-[13.5px]">열려 있는 세션이 없습니다.</p>
        <Button variant="primary" onClick={() => openNewSessionModal()}>
          <Plus size={14} /> 새 세션 만들기
        </Button>
      </div>
    );
  }

  // Minimize tab bar when only 1 tab is open and not split (avoids title duplication!)
  const showTabBar = validTabs.length > 1 || splitMode;

  return (
    <div className="flex flex-col h-full min-w-0">
      {showTabBar && (
        <div className="h-9 px-2 border-b border-border bg-panel flex items-center gap-1 overflow-x-auto shrink-0">
          <div className="flex items-center gap-1 flex-1 min-w-0 overflow-x-auto">
            {validTabs.map((key) => {
              const s = sessionMap.get(key)!;
              const isLeft = leftSession.key === key;
              const isRight = rightSession?.key === key;
              const isFocused = (focusedPane === "left" && isLeft) || (focusedPane === "right" && isRight);
              const meta = statusMeta(s.status, s.offline);
              const projName = projectMap.get(s.project);

              return (
                <div
                  key={key}
                  onAuxClick={(e) => {
                    if (e.button === 1) closeTab(key);
                  }}
                  className={cn(
                    "group inline-flex items-center gap-1.5 h-7 pl-2.5 pr-1 rounded-md border text-[12px] shrink-0 max-w-[220px] transition-colors",
                    isFocused
                      ? "bg-panel2 border-accent/50 text-text font-medium"
                      : isLeft || isRight
                        ? "bg-panel2/60 border-border2 text-text"
                        : "bg-transparent border-transparent text-dim hover:bg-panel2/50 hover:text-text",
                  )}
                >
                  <button
                    type="button"
                    onClick={() => openSession(key)}
                    className="inline-flex items-center gap-1.5 min-w-0 cursor-pointer"
                  >
                    <span className={cn("h-1.5 w-1.5 rounded-full shrink-0", meta.dotClass)} />
                    <span className="truncate">{s.title || "세션"}</span>
                    {projName && <span className="text-[10.5px] text-faint hidden lg:inline truncate">· {projName}</span>}
                  </button>
                  <button
                    type="button"
                    aria-label={`${s.title} 탭 닫기`}
                    onClick={() => closeTab(key)}
                    className="h-5 w-5 inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0"
                  >
                    <X size={11} />
                  </button>
                </div>
              );
            })}
          </div>

          {validTabs.length >= 2 && (
            <button
              type="button"
              onClick={toggleSplitMode}
              title={splitMode ? "단일 보기로 전환" : "2분할 보기"}
              className={cn(
                "hidden md:inline-flex items-center gap-1 px-2 h-7 rounded-md border text-[11.5px] cursor-pointer shrink-0",
                splitMode ? "bg-accent/15 border-accent/40 text-accent" : "bg-panel2 border-border text-dim hover:text-text",
              )}
            >
              <Columns2 size={13} />
              <span>{splitMode ? "분할 중" : "2분할"}</span>
            </button>
          )}
        </div>
      )}

      {/* Single or 2-Way Split Session Panes */}
      <div className="flex-1 min-h-0">
        {splitMode && rightSession && rightSession.key !== leftSession.key ? (
          <Group orientation="horizontal" className="h-full">
            <Panel id="session-left" defaultSize="50%" minSize="30%" className="min-w-0 h-full">
              <ErrorBoundary scope="좌측 세션" compact>
                <ChatPane
                  key={leftSession.key}
                  session={leftSession}
                  focused={focusedPane === "left"}
                  onFocus={() => setFocusedPane("left")}
                />
              </ErrorBoundary>
            </Panel>
            <Separator className="w-1 bg-border hover:bg-accent/60 transition-colors cursor-col-resize" />
            <Panel id="session-right" defaultSize="50%" minSize="30%" className="min-w-0 h-full">
              <ErrorBoundary scope="우측 세션" compact>
                <ChatPane
                  key={rightSession.key}
                  session={rightSession}
                  focused={focusedPane === "right"}
                  onFocus={() => setFocusedPane("right")}
                />
              </ErrorBoundary>
            </Panel>
          </Group>
        ) : (
          <ErrorBoundary scope="세션" compact>
            <ChatPane key={leftSession.key} session={leftSession} focused onFocus={() => setFocusedPane("left")} />
          </ErrorBoundary>
        )}
      </div>
    </div>
  );
}
