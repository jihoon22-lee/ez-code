// Counts renders for the browser spec that measures them
// (tests/stream-render.pw.ts). Nothing is counted unless a page installed
// the counter before the app started.

export function countRender(name: string) {
  const counts = (globalThis as { __ezRenders?: Record<string, number> }).__ezRenders;
  if (counts) counts[name] = (counts[name] ?? 0) + 1;
}
