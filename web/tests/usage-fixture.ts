// What the sessions of the made-up world (screen-fixture.ts) have used, as the
// Daemon's ledger answers it: days as buckets, and the Projects, the session
// and the days that are asked for. Always the same for the same day.
import type { Session } from "../src/lib/types";
import type { UsageDimension, UsageGroup, UsageMetrics, UsageSessionRow, UsageSummary } from "../src/lib/usage-api";
import type { ScreenWorld } from "./screen-fixture";

const DAY = 24 * 3_600_000;
type Turn = UsageMetrics & { session: Session; at: number };

/** A few answers on a few days, by the session's place in the list. */
function turnsOf(session: Session, i: number, now: number): Turn[] {
  return Array.from({ length: 4 + ((i * 5) % 9) }, (_, k) => {
    const size = 1 + ((i * 3 + k) % 7);
    const input = 2_100 * size, output = 260 * size, reasoning = 40 * size, cacheRead = 9_400 * size, cacheWrite = 600 * size;
    return {
      session, at: Math.min(session.updated, now) - ((i + k * 4) % 29) * DAY,
      input, output, reasoning, cacheRead, cacheWrite, total: input + output + reasoning + cacheRead + cacheWrite,
      cost: 0.021 * size, turns: 1, pricedTurns: 1,
    };
  });
}

const SUMS = ["input", "output", "reasoning", "cacheRead", "cacheWrite", "total", "cost", "turns", "pricedTurns"] as const;

function sum(turns: Turn[]) {
  const add = (name: (typeof SUMS)[number]) => turns.reduce((n, turn) => n + turn[name], 0);
  const metrics = Object.fromEntries(SUMS.map((name) => [name, add(name)])) as unknown as UsageMetrics;
  return { ...metrics, sessions: new Set(turns.map((turn) => turn.session.key)).size };
}

/** What the Daemon answers a read of the usage with; undefined for another address. */
export function usageReply(world: ScreenWorld, url: URL): unknown {
  const query = url.searchParams;
  const { sessions, projects, providers, now } = world.snapshot;
  const from = Date.parse(query.get("from") ?? ""), to = Date.parse(query.get("to") ?? "") + DAY;
  const wanted = query.get("project")?.split(",");
  const asked = sessions.flatMap((s, i) =>
    (wanted && !wanted.includes(s.project)) || (query.has("session") && query.get("session") !== s.key) ? [] : turnsOf(s, i, now));
  const within = (start: number, end: number) => asked.filter((turn) => turn.at >= start && turn.at < end);
  const turns = within(from, to);
  const projectName = (id: string) => projects.find((p) => p.id === id)!.name;
  const providerName = (id: string) => providers.find((p) => p.id === id)!.name;
  const coverage = { sessionsTotal: sessions.length, sessionsIngested: sessions.length, oldestIngested: now - 60 * DAY, updatedAt: now, inProgress: false };

  if (url.pathname === "/api/usage/sessions") {
    const rows = sessions.flatMap((s): UsageSessionRow[] => {
      const own = turns.filter((turn) => turn.session === s);
      if (own.length === 0) return [];
      const { sessions: _, ...used } = sum(own);
      return [{
        ...used, key: s.key, title: s.title, project: s.project, projectName: projectName(s.project), workspace: s.workspace, provider: s.provider,
        providerName: providerName(s.provider), state: "live", depth: 0, models: [s.model!], first: Math.min(...own.map((t) => t.at)), last: Math.max(...own.map((t) => t.at)),
        context: { used: 31_730, limit: 200_000, ratio: 0.16, model: s.model },
      }];
    });
    return { rows, next: "" };
  }
  if (url.pathname !== "/api/usage/summary") return undefined;

  const names: Record<UsageDimension, (s: Session) => [key: string, label: string]> = {
    project: (s) => [s.project, projectName(s.project)],
    workspace: (s) => [s.workspace, s.workspace],
    provider: (s) => [s.provider, providerName(s.provider)],
    model: (s) => [s.model!, s.model!.split("/").pop()!],
    provider_model: (s) => [`${s.provider} ${s.model}`, `${providerName(s.provider)} · ${s.model}`],
  };
  const groups = (of: Turn[], by: UsageDimension): UsageGroup[] => {
    const labels = new Map(of.map((turn) => names[by](turn.session)));
    return [...labels].map(([key, label]) => ({ key, label, ...sum(of.filter((turn) => names[by](turn.session)[0] === key)) })).sort((a, b) => b.total - a.total);
  };
  const by = (query.get("by") ?? "project") as UsageDimension;
  const date = (at: number) => new Date(at).toISOString().slice(0, 10);
  const pairs = groups(turns, "provider_model").map((group) => ({ ...group, providerId: group.key.split(" ")[0], modelId: group.key.split(" ")[1] }));
  const summary: UsageSummary = {
    range: { from: date(from), to: date(to - DAY), tz: query.get("tz") ?? "UTC", bucket: "day", by, weekStart: "monday", start: from, end: to, previousFrom: date(from - (to - from)), previousStart: from - (to - from) },
    totals: sum(turns), previous: sum(within(from - (to - from), from)),
    buckets: Array.from({ length: Math.round((to - from) / DAY) }, (_, i) => {
      const start = from + i * DAY;
      const own = within(start, start + DAY);
      return { key: date(start), start, ...sum(own), groups: groups(own, by) };
    }),
    breakdowns: { project: groups(turns, "project"), workspace: groups(turns, "workspace"), provider: groups(turns, "provider"), model: groups(turns, "model"), ...(by === "provider_model" && { provider_model: pairs }) },
    providerModelOptions: pairs.map(({ key, label, providerId, modelId }) => ({ key, label, providerId, modelId })),
    coverage,
  };
  return summary;
}
