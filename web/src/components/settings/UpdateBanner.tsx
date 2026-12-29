import { UPDATE_MODE_TEXT, useUpdateMode } from "../../store/update-mode";
import { useUI } from "../../store/ui-store";

export function UpdateBanner() {
  const { mode, refresh } = useUpdateMode();
  const settings = useUI((s) => s.setSettingsOpen);
  if (!mode || mode === "open") return null;
  return (
    <aside role="status" data-update-mode={mode} className="flex shrink-0 items-center justify-center gap-3 border-b border-warning/40 bg-warning/10 px-3 py-1.5 text-[12px]">
      <span>{UPDATE_MODE_TEXT[mode]}</span>
      {mode === "unavailable" ? (
        <button type="button" className="shrink-0 text-accent underline" onClick={() => void refresh()}>다시 확인</button>
      ) : (
        <button type="button" className="shrink-0 text-accent underline" onClick={() => settings(true, "update")}>업데이트 설정</button>
      )}
    </aside>
  );
}
