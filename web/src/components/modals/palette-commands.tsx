// What the command palette has by itself: what can be begun at once, every
// screen, each part of the settings, the tools and how the app is laid out.
// Every row is called as on the screen it opens.
import type { ReactNode } from "react";
import {
  Activity,
  ArrowLeftRight,
  BarChart3,
  Bell,
  CalendarClock,
  CircleCheck,
  Columns2,
  Cpu,
  FolderPlus,
  LayoutGrid,
  ListTodo,
  Moon,
  PanelBottom,
  PanelLeft,
  PanelRight,
  PanelRightClose,
  Plus,
  Server,
  Settings,
  Settings2,
  Sparkles,
  Stethoscope,
  Sun,
} from "lucide-react";
import type { PaletteGroup, PaletteText } from "../../lib/palette-results";
import { focusedTab } from "../../lib/pane-layout";
import { dockTerm, PANE_TERMS } from "../../lib/pane-terms";
import { SCREEN_NAME } from "../../lib/screen-names";
import { PROJECT_PARTS, SETTINGS_PARTS } from "../../lib/settings-parts";
import { shortcutLabel } from "../../lib/shortcuts";
import type { Project } from "../../lib/types";
import { useT } from "../../lib/use-t";
import { startHere } from "../../store/start-from";
import { useUI } from "../../store/ui-store";
import { useOfferedTools } from "../../store/use-tools-workspace";
import { useIsDesktop } from "../../ui/use-is-desktop";
import { ToolIcon } from "../ToolIcon";

export interface PaletteRow extends PaletteText {
  icon: ReactNode;
  shortcut?: string;
  /** Runs when the palette has closed. */
  onSelect: () => void;
}

type Group = PaletteGroup<PaletteRow>;
const ICON = 14;
const ui = () => useUI.getState();

const START: Group = {
  id: "start",
  heading: "바로 하기",
  rows: [
    { id: "new-session", label: "새 세션", words: "에이전트 세션 시작", icon: <Plus size={ICON} />, onSelect: startHere },
    { id: "add-project", label: "프로젝트 등록", about: "로컬 폴더, 새 폴더, GitHub 복제, 기존 세션 가져오기", icon: <FolderPlus size={ICON} />, onSelect: () => ui().setAddProjectOpen(true) },
    { id: "add-task", label: "작업 추가", icon: <Plus size={ICON} />, onSelect: () => ui().setWorkDialog({ kind: "new" }) },
    { id: "snippets", label: "스니펫 관리", about: "자주 쓰는 프롬프트", icon: <Sparkles size={ICON} />, onSelect: () => ui().setSnippetsOpen(true) },
  ],
};

const SCREENS: PaletteRow[] = [
  { id: "overview", label: "전체 프로젝트", about: "모든 프로젝트의 세션 상태", icon: <LayoutGrid size={ICON} />, onSelect: () => ui().openOverview() },
  { id: "attention", label: SCREEN_NAME.attention, about: "승인과 질문에 답하기", icon: <Bell size={ICON} />, onSelect: () => ui().setAttentionOpen(true) },
  { id: "running", label: SCREEN_NAME.running, about: "지금 실행 중인 세션", icon: <Activity size={ICON} />, onSelect: () => ui().openCollection("running") },
  { id: "review", label: SCREEN_NAME.review, about: "끝났거나 실패한 세션", icon: <CircleCheck size={ICON} />, onSelect: () => ui().openCollection("review") },
  { id: "work", label: SCREEN_NAME.work, about: "목록, 보드, 달력, 메모", icon: <ListTodo size={ICON} />, onSelect: () => ui().openWork() },
  { id: "schedules", label: SCREEN_NAME.schedules, about: "정한 시각에 보낼 메시지와 맡길 작업", icon: <CalendarClock size={ICON} />, onSelect: () => ui().openSchedules() },
  { id: "usage", label: SCREEN_NAME.usage, about: "토큰, 비용, 예산, 사용 한도", icon: <BarChart3 size={ICON} />, onSelect: () => ui().openUsage() },
  { id: "diagnostics", label: SCREEN_NAME.diagnostics, about: "Daemon과 Provider의 상태, 최근 문제", icon: <Stethoscope size={ICON} />, onSelect: () => ui().openDiagnostics() },
  { id: "providers", label: SCREEN_NAME.providers, about: "에이전트 CLI 등록, 시작과 종료, 로그", icon: <Server size={ICON} />, onSelect: () => ui().openProviders() },
];

/** `project` is the one whose settings can be found. */
export function usePaletteCommands(project: Project | undefined) {
  const { t } = useT();
  const isDesktop = useIsDesktop();
  const layout = useUI((s) => s.layout);
  // Pane commands only where they do something: the session view on desktop.
  const panes = useUI((s) => s.mainView === "session") && isDesktop;
  const docked = useUI((s) => s.terminalDockedBottom);
  const light = useUI((s) => s.theme === "light");
  const reducedMotion = useUI((s) => s.reducedMotion);
  const offered = useOfferedTools();

  const screens: Group = {
    id: "screens",
    heading: "화면",
    rows: [
      ...SCREENS,
      { id: "settings", label: t("settings.title"), about: SETTINGS_PARTS.map((part) => t(`settings.part.${part}`)).join(", "), icon: <Settings size={ICON} />, onSelect: () => ui().openSettings() },
      ...(project ? [{ id: "project", label: t("project.settings"), place: project.name, words: project.name, icon: <Settings2 size={ICON} />, onSelect: () => ui().openProjectSettings(project.id) }] : []),
    ],
  };

  /** Found by what is in them; without a query the two rows above lead there. */
  const settings: Group[] = [
    {
      id: "settings-parts",
      heading: t("settings.title"),
      rows: SETTINGS_PARTS.map((part) => ({
        id: `settings:${part}`,
        label: `${t("settings.title")}: ${t(`settings.part.${part}`)}`,
        about: t(`settings.part.${part}.about`),
        icon: <Settings size={ICON} />,
        onSelect: () => ui().openSettings(part),
      })),
    },
    {
      id: "project-parts",
      heading: project ? `${t("project.settings")} · ${project.name}` : "",
      rows: project
        ? PROJECT_PARTS.map((part) => ({
            id: `project:${part}`,
            label: `${t("project.settings")}: ${t(`project.part.${part}`)}`,
            about: t(`project.part.${part}.about`),
            icon: <Settings2 size={ICON} />,
            onSelect: () => ui().openProjectSettings(project.id, part),
          }))
        : [],
    },
  ];

  const arrangement: Group = {
    id: "layout",
    heading: "레이아웃 · 도구 · 테마",
    rows: [
      { id: "left-sidebar", label: PANE_TERMS.toggleLeftSidebar, shortcut: shortcutLabel("B"), icon: <PanelLeft size={ICON} />, onSelect: () => ui().toggleLeftSidebar() },
      { id: "right-tools", label: PANE_TERMS.toggleRightTools, shortcut: shortcutLabel("J"), icon: <PanelRight size={ICON} />, onSelect: () => ui().toggleTools(isDesktop) },
      ...(panes ? [{ id: "split", label: PANE_TERMS.toggleSplit, shortcut: shortcutLabel("\\"), icon: <Columns2 size={ICON} />, onSelect: () => ui().toggleSplitMode() }] : []),
      ...(panes && (layout.right || layout.left.tabs.length > 1)
        ? [{ id: "other-pane", label: PANE_TERMS.moveToOtherPane, icon: <ArrowLeftRight size={ICON} />, onSelect: () => ui().moveTabToOtherPane(focusedTab(layout)) }]
        : []),
      ...(panes && layout.right ? [{ id: "close-split", label: PANE_TERMS.closeSplit, icon: <PanelRightClose size={ICON} />, onSelect: () => ui().closePane(layout.focused) }] : []),
      // The bottom dock exists only on wide screens.
      ...(isDesktop ? [{ id: "dock", label: dockTerm(docked), shortcut: shortcutLabel("`"), icon: <PanelBottom size={ICON} />, onSelect: () => ui().toggleTerminalDockedBottom() }] : []),
      // On a narrow screen the tools open in the sheet, not in the (absent) right sidebar.
      ...offered.map((tool) => ({
        id: `tool:${tool.id}`,
        label: `도구: ${tool.label} 열기`,
        about: tool.about,
        words: tool.words,
        icon: <ToolIcon tool={tool.id} />,
        onSelect: () => ui().openTool(tool.id, isDesktop),
      })),
      { id: "theme", label: light ? "다크 테마로 전환" : "라이트 테마로 전환", icon: light ? <Moon size={ICON} /> : <Sun size={ICON} />, onSelect: () => ui().setTheme(light ? "dark" : "light") },
      {
        id: "motion",
        label: reducedMotion ? "CPU 절약 모드 끄기" : "CPU 절약 모드 켜기",
        about: reducedMotion ? "애니메이션 켜기" : "애니메이션과 블러 끄기",
        icon: <Cpu size={ICON} />,
        onSelect: () => ui().setReducedMotion(!reducedMotion),
      },
    ],
  };

  return { start: START, screens, settings, arrangement };
}
