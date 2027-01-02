import { useEffect, useRef, useState } from "react";
import { Check, ClipboardCopy, FileDown } from "lucide-react";
import { copyLargeAnyway, formatBytes, saveLargeAsFile, useCopyDialogs, useCopyStatus } from "../lib/conversation-actions";
import { shortcutLabel } from "../lib/shortcuts";
import { DialogActions, DialogText, Modal } from "../ui/dialog";
import { Button } from "../ui/primitives";

/**
 * The clipboard fallback, the large-conversation question, and the live
 * regions that announce every copy and export result. The regions stay
 * mounted so screen readers announce text put into them.
 */
export function CopyDialogs() {
  const status = useCopyStatus((s) => s.status);
  const alert = useCopyStatus((s) => s.alert);
  const fallback = useCopyDialogs((s) => s.fallback);
  const large = useCopyDialogs((s) => s.large);
  const setFallback = useCopyDialogs((s) => s.setFallback);
  const setLarge = useCopyDialogs((s) => s.setLarge);
  const areaRef = useRef<HTMLTextAreaElement>(null);
  const [copied, setCopied] = useState<"" | "ok" | "failed">("");

  useEffect(() => {
    setCopied("");
    if (!fallback) return;
    const id = window.setTimeout(() => {
      areaRef.current?.focus();
      areaRef.current?.select();
    }, 0);
    return () => window.clearTimeout(id);
  }, [fallback]);

  function copySelected() {
    const area = areaRef.current;
    if (!area) return;
    area.focus();
    area.select();
    let ok = false;
    try {
      ok = document.execCommand("copy");
    } catch {
      ok = false;
    }
    setCopied(ok ? "ok" : "failed");
  }

  return (
    <>
      <div role="status" aria-live="polite" aria-atomic="true" className="sr-only" data-copy-status>
        {status}
      </div>
      <div role="alert" aria-atomic="true" className="sr-only" data-copy-alert>
        {alert}
      </div>
      <Modal
        open={Boolean(fallback)}
        onOpenChange={(open) => { if (!open) setFallback(null); }}
        title={fallback?.title ?? "복사할 내용"}
        description={fallback ? `${fallback.reason} 아래 내용이 모두 선택되어 있으니 ${shortcutLabel("C")}로 복사하세요.` : undefined}
        className="sm:max-w-xl [overflow-wrap:anywhere]"
      >
        <div className="space-y-3">
          <textarea
            ref={areaRef}
            readOnly
            aria-label="복사할 내용"
            data-copy-fallback
            value={fallback?.text ?? ""}
            spellCheck={false}
            rows={Math.min(16, Math.max(4, (fallback?.text ?? "").split("\n").length + 1))}
            className="block w-full max-h-[52dvh] resize-none rounded-lg bg-code-bg border border-border px-3 py-2.5 font-mono text-12 leading-relaxed text-text outline-none focus:border-accent"
          />
          <DialogActions>
            {copied === "failed" ? (
              <span role="alert" className="mr-auto text-12 text-danger">
                복사하지 못했습니다 · {shortcutLabel("C")}를 누르세요
              </span>
            ) : (
              <span className="mr-auto text-12 text-faint tabular-nums">
                {fallback ? `${fallback.text.length.toLocaleString("ko-KR")}자` : ""}
              </span>
            )}
            <Button variant="ghost" onClick={() => setFallback(null)}>닫기</Button>
            <Button variant="primary" onClick={copySelected}>
              {copied === "ok" ? <Check size={13} /> : <ClipboardCopy size={13} />}
              {copied === "ok" ? "복사됨" : "다시 복사"}
            </Button>
          </DialogActions>
        </div>
      </Modal>

      <Modal
        open={Boolean(large)}
        onOpenChange={(open) => { if (!open) setLarge(null); }}
        title="긴 대화를 복사할까요?"
        className="[overflow-wrap:anywhere]"
      >
        <div className="space-y-4">
          {large && <DialogText>Markdown으로 {formatBytes(large.bytes)}입니다. 붙여넣을 앱이 느려질 수 있어 파일로 저장하는 편이 안전합니다.</DialogText>}
          <DialogActions>
            <Button variant="ghost" onClick={() => setLarge(null)}>취소</Button>
            <Button
              variant="secondary"
              onClick={() => {
                if (!large) return;
                setLarge(null);
                void copyLargeAnyway(large);
              }}
            >
              <ClipboardCopy size={13} /> 그래도 복사
            </Button>
            <Button
              variant="primary"
              autoFocus
              onClick={() => {
                if (!large) return;
                setLarge(null);
                saveLargeAsFile(large);
              }}
            >
              <FileDown size={13} /> 파일로 저장
            </Button>
          </DialogActions>
        </div>
      </Modal>
    </>
  );
}
