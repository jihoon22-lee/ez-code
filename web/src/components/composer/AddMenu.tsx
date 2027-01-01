import { AudioLines, LayoutGrid, Link2, Paperclip, Plus, RotateCw, Slash } from "lucide-react";
import { BOUNDARY_TERMS } from "../../lib/project-boundary";
import type { useUIGuide } from "../../store/ui-guide";
import { ActionMenu, afterMenu, type MenuNode } from "../../ui/action-menu";
import { BARE_ICON } from "./bare-button";

const ICON = 13;

export const NO_FILES_IN_REVIEW = "읽기 전용 리뷰에서는 파일을 첨부할 수 없습니다.";

/**
 * What a message can take along, and the settings of the composer that are
 * seldom changed. What cannot be used at the moment says why.
 */
export function AddMenu({ offline, readOnly, files, onReferences, onCommands, guide, onVoice }: {
  /** The Provider does not answer. */
  offline: boolean;
  /** A review that changes nothing: it takes text. */
  readOnly: boolean;
  files: { /** Which kinds, and how much. */ hint: string; /** The model takes some. */ usable: boolean; onChoose: () => void };
  /** Left out where the Daemon keeps no boundary between Projects. */
  onReferences?: () => void;
  /** Opens the list a "/" opens. */
  onCommands: () => void;
  guide: Pick<ReturnType<typeof useUIGuide>, "supported" | "ready" | "failed" | "busy" | "enabled" | "set" | "retry">;
  /** Left out where the Provider has no voice models. */
  onVoice?: () => void;
}) {
  const noAnswer = offline ? "Provider가 오프라인입니다." : undefined;
  const items = (): MenuNode[] => {
    const noFiles = readOnly ? NO_FILES_IN_REVIEW : noAnswer ?? (files.usable ? undefined : files.hint);
    const nodes: MenuNode[] = [
      {
        id: "attach",
        label: "파일 첨부",
        icon: <Paperclip size={ICON} />,
        detail: noFiles ? undefined : files.hint,
        disabled: Boolean(noFiles),
        reason: noFiles,
        onSelect: files.onChoose,
      },
    ];
    if (onReferences) {
      nodes.push({ id: "reference", label: BOUNDARY_TERMS.pickerButton, icon: <Link2 size={ICON} />, disabled: offline, reason: noAnswer, onSelect: onReferences });
    }
    if (!readOnly) {
      // The list stands at the text field, which takes the focus.
      nodes.push({ id: "commands", label: "스니펫과 명령", icon: <Slash size={ICON} />, shortcut: "/", disabled: offline, reason: noAnswer, onSelect: afterMenu(onCommands) });
    }
    if (!readOnly && guide.supported) nodes.push("separator", guideEntry(guide));
    if (onVoice) nodes.push({ id: "voice", label: "음성 모델", icon: <AudioLines size={ICON} />, onSelect: onVoice });
    return nodes;
  };
  return (
    <ActionMenu
      align="start"
      items={items}
      trigger={
        <button type="button" data-composer-add aria-label="메시지에 추가" title="파일, 참조, 스니펫, A2UI 카드" className={BARE_ICON}>
          <Plus size={16} />
        </button>
      }
    />
  );
}

function guideEntry(guide: Parameters<typeof AddMenu>[0]["guide"]): MenuNode {
  const entry = { id: "rich-ui", label: "A2UI 카드", icon: <LayoutGrid size={ICON} /> };
  if (guide.failed) {
    return { ...entry, label: "A2UI 카드 상태 다시 확인", icon: <RotateCw size={ICON} />, detail: "켜져 있는지 확인하지 못했습니다.", onSelect: guide.retry };
  }
  if (!guide.ready) return { ...entry, disabled: true, reason: "켜져 있는지 확인하고 있습니다.", onSelect: () => {} };
  return {
    ...entry,
    detail: "표, 차트, 다이어그램을 카드로 그리게 합니다.",
    checked: guide.enabled,
    disabled: guide.busy,
    onSelect: () => void guide.set(!guide.enabled),
  };
}
