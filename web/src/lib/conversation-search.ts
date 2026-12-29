import type { GroupedTurn } from "./turn-grouping";

// Search only the parts in the local timeline. A command or its result can
// be in a tool part even when the assistant's message has no body.
export function conversationMatches(turns: GroupedTurn[], query: string, tools: boolean) {
  const q = query.trim().toLowerCase();
  const hits: number[] = [];
  if (!q) return hits;
  const matches = (value?: string) => !!value?.toLowerCase().includes(q);
  turns.forEach((turn, i) => {
    const text = turn.kind === "user" ? turn.message.text : turn.text;
    const parts = turn.kind === "user" ? turn.message.parts : turn.parts;
    if (matches(text) || tools && parts?.some((part) => part.kind === "tool" &&
      (matches(part.name) || matches(part.title) || matches(part.output) || matches(part.error) ||
       matches(part.detail) || matches(part.diff) || (part.input && matches(JSON.stringify(part.input)))))) {
      hits.push(i);
    }
  });
  return hits;
}
