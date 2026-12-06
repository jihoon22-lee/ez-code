import { Command } from "cmdk";
import {
  Bell,
  Columns2,
  Cpu,
  FileCode2,
  FolderPlus,
  GitBranch,
  LayoutGrid,
  MessageSquare,
  Moon,
  PanelBottom,
  PanelLeft,
  PanelRight,
  Plus,
  Puzzle,
  Search,
  Server,
  Settings,
  Sun,
  Terminal,
  BarChart3,
} from "lucide-react";
import { useEffect, useState } from "react";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";

export function CommandPalette() {
  const open = useUI((s) => s.commandPaletteOpen);
  const setOpen = useUI((s) => s.setCommandPaletteOpen);

  const projects = useAppStore((s) => s.projects);
  const sessions = useAppStore((s) => s.sessions);

  const openOverview = useUI((s) => s.openOverview);
  const openSession = useUI((s) => s.openSession);
  const openProviders = useUI((s) => s.openProviders);
  const openNewSessionModal = useUI((s) => s.openNewSessionModal);
  const setAddProjectOpen = useUI((s) => s.setAddProjectOpen);
  const setSettingsOpen = useUI((s) => s.setSettingsOpen);
  const setAttentionOpen = useUI((s) => s.setAttentionOpen);
  const toggleLeftSidebar = useUI((s) => s.toggleLeftSidebar);
  const toggleRightSidebar = useUI((s) => s.toggleRightSidebar);
  const toggleSplitMode = useUI((s) => s.toggleSplitMode);
  const toggleTerminalDockedBottom = useUI((s) => s.toggleTerminalDockedBottom);
  const setRightTab = useUI((s) => s.setRightTab);
  const theme = useUI((s) => s.theme);
  const setTheme = useUI((s) => s.setTheme);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const setReducedMotion = useUI((s) => s.setReducedMotion);

  const [query, setQuery] = useState("");

  useEffect(() => {
    if (!open) {
      setQuery("");
      return;
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.preventDefault();
        setOpen(false);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [open, setOpen]);

  if (!open) return null;

  const run = (fn: () => void) => {
    setOpen(false);
    fn();
  };

  const projectMap = new Map(projects.map((p) => [p.id, p.name]));

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label="명령 팔레트"
      className="fixed inset-0 z-50 bg-scrim flex items-start justify-center pt-[12vh] px-3"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) setOpen(false);
      }}
    >
      <Command
        label="명령 팔레트"
        className="w-full max-w-lg rounded-xl bg-panel border border-border2 shadow-2xl overflow-hidden text-text"
      >
        <div className="flex items-center gap-2 px-3 border-b border-border">
          <Search size={15} className="text-faint shrink-0" />
          <Command.Input
            value={query}
            onValueChange={setQuery}
            autoFocus
            placeholder="세션, 프로젝트, 또는 명령 검색…"
            className="w-full h-11 bg-transparent text-[13.5px] text-text placeholder:text-faint outline-none"
          />
          <button
            type="button"
            onClick={() => setOpen(false)}
            className="text-[11px] font-mono px-1.5 py-0.5 rounded bg-panel2 border border-border text-dim cursor-pointer"
          >
            ESC
          </button>
        </div>

        <Command.List className="max-h-[60dvh] overflow-y-auto p-1.5">
          <Command.Empty className="py-8 text-center text-[12.5px] text-faint">
            일치하는 항목이 없습니다.
          </Command.Empty>

          <Command.Group heading="빠른 작업" className="[&_[cmdk-group-heading]]:px-2 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-[11px] [&_[cmdk-group-heading]]:font-semibold [&_[cmdk-group-heading]]:text-faint">
            <CmdItem icon={<Plus size={14} />} label="새 에이전트 세션 시작" onSelect={() => run(() => openNewSessionModal())} />
            <CmdItem icon={<FolderPlus size={14} />} label="프로젝트 등록" onSelect={() => run(() => setAddProjectOpen(true))} />
            <CmdItem icon={<LayoutGrid size={14} />} label="전체 프로젝트 개요" onSelect={() => run(openOverview)} />
            <CmdItem icon={<Bell size={14} />} label="요청함 열기" onSelect={() => run(() => setAttentionOpen(true))} />
            <CmdItem icon={<Server size={14} />} label="OpenCode Provider 관리" onSelect={() => run(openProviders)} />
            <CmdItem icon={<Settings size={14} />} label="설정 열기" onSelect={() => run(() => setSettingsOpen(true))} />
          </Command.Group>

          <Command.Group heading="레이아웃 · 도구 · 테마" className="[&_[cmdk-group-heading]]:px-2 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-[11px] [&_[cmdk-group-heading]]:font-semibold [&_[cmdk-group-heading]]:text-faint">
            <CmdItem icon={<PanelLeft size={14} />} label="좌측 사이드바 접기/펼치기" shortcut="⌘B" onSelect={() => run(toggleLeftSidebar)} />
            <CmdItem icon={<PanelRight size={14} />} label="우측 도구 사이드바 접기/펼치기" shortcut="⌘J" onSelect={() => run(toggleRightSidebar)} />
            <CmdItem icon={<Columns2 size={14} />} label="2분할 세션 보기 전환" shortcut="⌘\\" onSelect={() => run(toggleSplitMode)} />
            <CmdItem icon={<PanelBottom size={14} />} label="터미널 하단 도킹 전환" onSelect={() => run(toggleTerminalDockedBottom)} />
            <CmdItem icon={<FileCode2 size={14} />} label="도구: 파일 탐색기 열기" onSelect={() => run(() => setRightTab("files"))} />
            <CmdItem icon={<GitBranch size={14} />} label="도구: Git 변경 / Diff 열기" onSelect={() => run(() => setRightTab("git"))} />
            <CmdItem icon={<Terminal size={14} />} label="도구: 터미널 열기" onSelect={() => run(() => setRightTab("terminal"))} />
            <CmdItem icon={<BarChart3 size={14} />} label="도구: 토큰 사용량 / 부하 열기" onSelect={() => run(() => setRightTab("usage"))} />
            <CmdItem icon={<Puzzle size={14} />} label="도구: 확장 (MCP · Skill · Plugin) 열기" onSelect={() => run(() => setRightTab("extensions"))} />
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

          {sessions.length > 0 && (
            <Command.Group heading="세션으로 이동" className="[&_[cmdk-group-heading]]:px-2 [&_[cmdk-group-heading]]:py-1.5 [&_[cmdk-group-heading]]:text-[11px] [&_[cmdk-group-heading]]:font-semibold [&_[cmdk-group-heading]]:text-faint">
              {sessions.filter((s) => !s.archived).slice(0, 30).map((s) => (
                <CmdItem
                  key={s.key}
                  icon={<MessageSquare size={14} />}
                  label={s.title || "제목 없는 세션"}
                  meta={projectMap.get(s.project)}
                  onSelect={() => run(() => openSession(s.key))}
                />
              ))}
            </Command.Group>
          )}
        </Command.List>
      </Command>
    </div>
  );
}

function CmdItem({
  icon,
  label,
  meta,
  shortcut,
  onSelect,
}: {
  icon: React.ReactNode;
  label: string;
  meta?: string;
  shortcut?: string;
  onSelect: () => void;
}) {
  return (
    <Command.Item
      value={`${label} ${meta ?? ""}`}
      onSelect={onSelect}
      className="flex items-center gap-2.5 px-2.5 py-2 rounded-md text-[12.5px] text-text cursor-pointer select-none data-[selected=true]:bg-panel2"
    >
      <span className="text-dim shrink-0">{icon}</span>
      <span className="flex-1 truncate">{label}</span>
      {meta && <span className="text-[11px] text-faint truncate max-w-[140px]">{meta}</span>}
      {shortcut && <kbd className="text-[10.5px] font-mono text-faint px-1 py-0.5 rounded bg-panel2 border border-border">{shortcut}</kbd>}
    </Command.Item>
  );
}
