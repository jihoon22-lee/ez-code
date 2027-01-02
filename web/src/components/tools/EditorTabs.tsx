import { X } from "lucide-react";
import { cn } from "../../lib/utils";

export interface OpenEditorTab {
  path: string;
  dirty: boolean;
}

export function EditorTabs({
  tabs,
  activePath,
  onSelect,
  onClose,
}: {
  tabs: OpenEditorTab[];
  activePath: string;
  onSelect: (path: string) => void;
  onClose: (path: string) => void;
}) {
  if (tabs.length === 0) return null;

  return (
    <div
      role="tablist"
      aria-label="열린 파일 탭"
      className="flex items-center gap-0.5 px-1.5 pt-1 bg-panel2/60 border-b border-border overflow-x-auto overflow-y-hidden shrink-0"
    >
      {tabs.map((tab) => {
        const active = tab.path === activePath;
        const name = tab.path.split("/").pop() || tab.path;
        return (
          <div
            key={tab.path}
            className={cn(
              "group flex items-center gap-1 max-w-[180px] rounded-t-md border border-b-0 text-12 transition-colors shrink-0",
              active
                ? "bg-panel text-text border-border font-medium -mb-px pb-px"
                : "bg-transparent text-dim border-transparent hover:bg-panel/60 hover:text-text",
            )}
          >
            <button
              type="button"
              role="tab"
              aria-selected={active}
              title={tab.path}
              onClick={() => onSelect(tab.path)}
              onMouseDown={(e) => {
                if (e.button === 1) {
                  e.preventDefault();
                  onClose(tab.path);
                }
              }}
              className="flex h-24px touch:h-[44px] items-center gap-1.5 pl-2.5 pr-1 min-w-0 cursor-pointer"
            >
              {tab.dirty && (
                <span
                  aria-label="저장되지 않은 변경"
                  className="h-1.5 w-1.5 rounded-full bg-warning shrink-0"
                />
              )}
              <span className="font-mono truncate">{name}</span>
            </button>
            <button
              type="button"
              aria-label={`${tab.path} 탭 닫기`}
              title="탭 닫기"
              onClick={(e) => {
                e.stopPropagation();
                onClose(tab.path);
              }}
              className={cn(
                "mr-1 size-[18px] touch:h-[44px] touch:w-32px inline-flex items-center justify-center rounded text-faint hover:text-text hover:bg-panel3 cursor-pointer shrink-0",
                !active && "opacity-70 group-hover:opacity-100",
              )}
            >
              <X size={11} />
            </button>
          </div>
        );
      })}
    </div>
  );
}
