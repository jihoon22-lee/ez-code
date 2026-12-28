import { Keyboard } from "lucide-react";
import { PANE_TERMS } from "../../lib/pane-terms";
import { shortcutLabel } from "../../lib/shortcuts";
import { useT } from "../../lib/use-t";
import { useUI } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { Kbd } from "../../ui/primitives";

interface ShortcutGroup {
  titleKo: string;
  titleEn: string;
  items: { ko: string; en: string; keys: string }[];
}

export function ShortcutsModal() {
  const open = useUI((s) => s.shortcutsOpen);
  const setOpen = useUI((s) => s.setShortcutsOpen);
  const { locale, t } = useT();

  const groups: ShortcutGroup[] = [
    {
      titleKo: "탐색 · 검색",
      titleEn: "Navigation & Search",
      items: [
        { ko: "명령 팔레트 · 전역 검색", en: "Command Palette & Global Search", keys: shortcutLabel("K") },
        { ko: "키보드 단축키 치트시트 열기", en: "Open Keyboard Shortcuts Cheat Sheet", keys: "?" },
        { ko: "대화 내 검색", en: "Find in Conversation", keys: shortcutLabel("F") },
      ],
    },
    {
      titleKo: "화면 · 패널",
      titleEn: "Layout & Panes",
      items: [
        { ko: PANE_TERMS.toggleLeftSidebar, en: "Toggle Left Sidebar", keys: shortcutLabel("B") },
        { ko: PANE_TERMS.toggleRightTools, en: "Toggle Workspace Tools", keys: shortcutLabel("J") },
        { ko: PANE_TERMS.toggleSplit, en: "Toggle Split Pane", keys: shortcutLabel("\\") },
        { ko: PANE_TERMS.dockBottom, en: "Dock Terminal to Bottom", keys: shortcutLabel("`") },
      ],
    },
    {
      titleKo: "파일 편집기",
      titleEn: "File Editor",
      items: [
        { ko: "현재 파일 저장", en: "Save Active File", keys: shortcutLabel("S") },
        { ko: "편집기 파일 내 검색", en: "Find in Open File", keys: shortcutLabel("F") },
        { ko: "현재 파일 탭 닫기", en: "Close Current File Tab", keys: "Alt+W" },
      ],
    },
  ];

  return (
    <Modal open={open} onOpenChange={setOpen} title={t("shortcuts.title")} className="max-w-lg">
      <div className="space-y-4">
        <p className="flex items-center gap-2 text-[12.5px] text-dim">
          <Keyboard size={14} className="text-accent shrink-0" />
          <span>{t("shortcuts.hint")}</span>
        </p>

        <div className="space-y-3">
          {groups.map((group) => (
            <section key={group.titleEn} className="space-y-1.5">
              <h3 className="text-[12px] font-semibold text-dim uppercase tracking-wide">
                {locale === "en" ? group.titleEn : group.titleKo}
              </h3>
              <div className="rounded-lg bg-panel2/60 border border-border divide-y divide-border text-[12.5px]">
                {group.items.map((item) => (
                  <div key={item.en} className="flex items-center justify-between gap-3 px-3 py-2">
                    <span className="text-text">{locale === "en" ? item.en : item.ko}</span>
                    <Kbd>{item.keys}</Kbd>
                  </div>
                ))}
              </div>
            </section>
          ))}
        </div>
      </div>
    </Modal>
  );
}
