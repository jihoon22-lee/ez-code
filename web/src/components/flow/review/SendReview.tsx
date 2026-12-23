// The comments as the one message they become. The user sees it, may change
// how it begins, and sends it. Until a session took it, nothing is removed.
import { useMemo, useState } from "react";
import { Send } from "lucide-react";
import { byteLength, MESSAGE_BYTES, REVIEW_INTRO, reviewMessage, type ReviewComment } from "../../../lib/review-comments";
import { onlineProviders } from "../../../lib/session-choice";
import { useAppStore } from "../../../store/app-store";
import { dropComments } from "../../../store/review-comments";
import { createSender, SEND_LOST } from "../../../store/send-to-session";
import { refusalText } from "../../../store/work-actions";
import { keepWorkDraft, useWorkDraft } from "../../../store/work-drafts";
import { DialogActions, Modal } from "../../../ui/dialog";
import { Field, FormError, TextArea } from "../../../ui/form";
import { Button } from "../../../ui/primitives";
import { SessionChoice } from "../SessionChoice";

/**
 * By Workspace, and longer than the dialog: after a lost answer the same
 * message is still the same request when the review is opened once more.
 */
const senders = new Map<string, ReturnType<typeof createSender>>();
function senderOf(workspace: string) {
  const sender = senders.get(workspace) ?? createSender();
  senders.set(workspace, sender);
  return sender;
}

export function SendReview({ workspace, session: given = "", comments, onClose, onSent }: { workspace: string; session?: string; comments: readonly ReviewComment[]; onClose: () => void; onSent: () => void }) {
  const [session, setSession] = useState(given);
  const online = useAppStore((s) => onlineProviders(s.providers).some((p) => p.id === s.sessionsByKey[session]?.provider));
  const introKey = `review-intro:${workspace}`;
  const intro = useWorkDraft(introKey)?.fields.text ?? REVIEW_INTRO;
  const message = useMemo(() => reviewMessage(intro, comments), [intro, comments]);
  const tooLong = byteLength(message) > MESSAGE_BYTES;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const said = `코멘트 ${comments.length}개`;

  async function send() {
    setBusy(true);
    setError("");
    try {
      await senderOf(workspace)(session, message, `${said}를 보냈습니다`);
      keepWorkDraft(introKey, null);
      dropComments(workspace, comments.map((c) => c.id));
      onSent();
    } catch (err) {
      setError(refusalText(err, SEND_LOST));
      setBusy(false);
    }
  }

  return (
    <Modal open onOpenChange={() => !busy && onClose()} title="코멘트 보내기" className="max-w-2xl!">
      <div className="space-y-3.5">
        <SessionChoice workspace={workspace} value={session} onChange={setSession} />
        <Field label="머리말">
          <TextArea rows={3} value={intro} disabled={busy} onChange={(e) => keepWorkDraft(introKey, { base: 0, fields: { text: e.target.value } })} />
        </Field>
        <div className="space-y-1">
          <h3 className="text-[12px] font-medium text-dim">보낼 내용</h3>
          <pre tabIndex={0} aria-label="보낼 내용" className="max-h-[40dvh] overflow-y-auto whitespace-pre-wrap break-words rounded-md border border-border bg-bg px-2.5 py-2 text-[12px] leading-relaxed text-dim [tab-size:4]">
            {message}
          </pre>
        </div>
        <FormError>{tooLong ? "코멘트가 길어 한 번에 보낼 수 없으니, 글을 줄이거나 일부를 지운 뒤 보내세요." : error}</FormError>
        <DialogActions>
          <Button variant="ghost" disabled={busy} onClick={onClose}>
            돌아가기
          </Button>
          <Button variant="primary" disabled={busy || tooLong || !session || !online} onClick={() => void send()}>
            <Send size={13} /> {busy ? "보내는 중…" : `${said} 보내기`}
          </Button>
        </DialogActions>
      </div>
    </Modal>
  );
}
