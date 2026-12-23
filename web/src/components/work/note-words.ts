import type { Note, TaskEntry } from "../../lib/work";

/** Who did it, as the subject of a sentence. */
export const WRITERS: Record<TaskEntry["actor"], string> = { user: "내가", agent: "에이전트가", app: "ez-code가" };

/** All of them take the same particle. */
const PARTS: Record<string, string> = { title: "제목", body: "내용", pinned: "고정" };

/** The rest of the sentence about an entry of a note's history. */
export function noteEntryText(entry: Pick<TaskEntry, "kind" | "text">): string {
  if (entry.kind === "created") return "메모를 만들었습니다";
  if (entry.kind === "linked") return "연결을 추가했습니다";
  if (entry.kind === "unlinked") return "연결을 뺐습니다";
  const parts = (entry.text ?? "").split(",").flatMap((name) => PARTS[name] ?? []);
  return parts.length ? `${parts.join(", ")}을 바꿨습니다` : "메모를 바꿨습니다";
}

/** Who wrote on a note last. That it was pinned is no writing. */
export function lastWriting(note: Pick<Note, "history">): TaskEntry | undefined {
  return note.history.filter((e) => e.kind === "created" || (e.kind === "edited" && e.text !== "pinned")).at(-1);
}
