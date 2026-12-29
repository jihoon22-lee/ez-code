import type { AttachedFile, ComposerReference } from "../store/composer-memory";
import { queueWithReferences } from "./composer-references";
import { splitSlashCommand } from "./slash-command";

// Match the decoded payload in internal/ade/{composer,prompt_queue}.go.
export const PROMPT_BYTES = 256 * 1024;
export const QUEUE_BYTES = 48_000;
export const ATTACHMENT_BYTES = 10 * 1024 * 1024;
export const MAX_ATTACHMENTS = 8;
export const MAX_REFERENCES = 8;
const encoder = new TextEncoder();

export const byteLength = (text: string) => encoder.encode(text).length;
export const bytes = (n: number) => n.toLocaleString("ko-KR") + "바이트";

// FileReader and restored prompts contain padded standard base64. There is
// no need to decode (and allocate) the files to count them at each keypress.
export function fileBytes({ data }: Pick<AttachedFile, "data">) {
  return (data.length / 4) * 3 - (data.endsWith("==") ? 2 : data.endsWith("=") ? 1 : 0);
}

export function attachmentBytes(files: AttachedFile[]) {
  return files.reduce((total, file) => total + fileBytes(file), 0);
}

export function fileLimit(files: AttachedFile[], size: number) {
  if (size > ATTACHMENT_BYTES) return `파일당 10 MiB 한도를 ${bytes(size - ATTACHMENT_BYTES)} 초과합니다.`;
  if (files.length >= MAX_ATTACHMENTS) return `첨부 파일은 최대 ${MAX_ATTACHMENTS}개까지 가능합니다.`;
  const remaining = ATTACHMENT_BYTES - attachmentBytes(files);
  if (size > remaining) return `첨부 합계 10 MiB를 ${bytes(size - remaining)} 초과합니다. 남은 용량 ${bytes(remaining)}`;
}

export function textUsage(text: string, queue = false) {
  const used = byteLength(text);
  const limit = queue ? QUEUE_BYTES : PROMPT_BYTES;
  const extra = used - limit;
  const label = queue ? "대기열" : "메시지";
  const detail = extra > 0 ? `${bytes(extra)} 초과` : `${bytes(-extra)} 남음`;
  return {
    over: extra > 0,
    hint: used < limit * 0.8 ? "" : `${label} UTF-8 ${used.toLocaleString("ko-KR")} / ${bytes(limit)} · ${detail}`,
  };
}

// Use the same command resolution and text for the counter and the POST.
// In the queue, local references become literal text and no command is sent.
export function outgoingMessage(
  text: string,
  refs: ComposerReference[],
  commands: { id: string; name: string }[],
  queue: boolean,
) {
  const slash = !queue && commands.length ? splitSlashCommand(text) : null;
  const command = slash ? commands.find((c) => c.id === slash.name || c.name === slash.name)?.id : undefined;
  const body = queue ? queueWithReferences(refs, text) : command && slash?.args.trim() ? slash.args : text;
  const count = refs.length + Number(!!command);
  const usage = textUsage(body, queue);
  return { body, command, count, usage, blocked: usage.over || count > MAX_REFERENCES };
}

export function referenceUsage(count: number, command: boolean) {
  const left = MAX_REFERENCES - count;
  const hint = left > 0 ? `${left}개 남음` : left === 0 ? "한도에 도달했습니다" : `${-left}개 초과 · 참조를 빼세요`;
  return `참조 ${count}/${MAX_REFERENCES}개${command ? " (명령 포함)" : ""} · ${hint}`;
}
