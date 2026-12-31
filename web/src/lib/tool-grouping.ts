import { isInterruptPart, partFailed, type StoppedCallKind } from "./conversation-format";
import type { AttentionItem, ConversationPart, GeneratedSurfaceEntry } from "./types";
import type { ScopedSurface } from "./scoped-surfaces";

export type ToolCategory = "reasoning" | "read" | "edit" | "shell" | "web" | "agent" | "other";

const READ_TOOLS = new Set([
  "read",
  "read_file",
  "read_text_file",
  "view",
  "view_file",
  "view_file_outline",
  "view_code_item",
  "cat",
  "grep",
  "grep_search",
  "ripgrep",
  "rg",
  "glob",
  "find",
  "find_by_name",
  "find_files",
  "search",
  "search_files",
  "codebase_search",
  "list",
  "ls",
  "list_dir",
  "list_files",
  "dir",
]);

const EDIT_TOOLS = new Set([
  "edit",
  "edit_file",
  "write",
  "write_file",
  "write_to_file",
  "create_file",
  "replace_file_content",
  "multi_replace_file_content",
  "apply_patch",
  "apply_diff",
  "patch",
  "multiedit",
  "str_replace",
  "notebook_edit",
  "notebookedit",
  "delete_file",
  "rm_file",
]);

const SHELL_TOOLS = new Set([
  "shell",
  "shell_command",
  "bash",
  "exec",
  "exec_command",
  "run_command",
  "run_shell_command",
  "command_status",
  "command",
  "execute",
  "terminal",
  "monitor",
  "powershell",
]);

const WEB_TOOLS = new Set([
  "web_search",
  "websearch",
  "search_web",
  "web_fetch",
  "webfetch",
  "fetch",
  "fetch_url",
  "read_url_content",
  "open_url",
]);

const AGENT_TOOLS = new Set([
  "subagent",
  "invoke_subagent",
  "spawn_agent",
  "send_message",
  "task",
  "agent",
  "delegate",
  "dispatch_agent",
]);

function normalizeToolName(raw?: string): string {
  let lower = (raw ?? "").trim().toLowerCase();
  if (!lower) return "";
  // Strip MCP / namespace prefixes: "fs:read_file", "pkg/read_file",
  // "mcp__filesystem__read_text_file", "functions.exec_command", "mcp_read_file".
  const dunder = lower.lastIndexOf("__");
  if (dunder >= 0) lower = lower.slice(dunder + 2);
  const sep = Math.max(lower.lastIndexOf(":"), lower.lastIndexOf("/"), lower.lastIndexOf("."));
  if (sep >= 0) lower = lower.slice(sep + 1);
  if (lower.startsWith("mcp_")) lower = lower.slice(4);
  return lower;
}

export function classifyToolPart(part: ConversationPart): ToolCategory {
  if (part.kind === "reasoning") return "reasoning";
  if (part.kind === "shell") return "shell";
  if (part.kind === "patch") return "edit";
  if (part.kind === "subtask") return "agent";
  return classifyTool(part.name);
}

export function classifyTool(tool?: string): ToolCategory {
  const name = normalizeToolName(tool);
  if (SHELL_TOOLS.has(name)) return "shell";
  if (EDIT_TOOLS.has(name)) return "edit";
  if (READ_TOOLS.has(name)) return "read";
  if (WEB_TOOLS.has(name) || name.startsWith("browser_")) return "web";
  if (AGENT_TOOLS.has(name)) return "agent";
  return "other";
}

export function isShellPart(part: ConversationPart): boolean {
  return classifyToolPart(part) === "shell";
}

export function isEditPart(part: ConversationPart): boolean {
  return classifyToolPart(part) === "edit";
}

export function isReadPart(part: ConversationPart): boolean {
  return classifyToolPart(part) === "read";
}

export interface DiffStats {
  added: number;
  deleted: number;
}

export function countDiffLines(diff?: string): DiffStats {
  if (!diff) return { added: 0, deleted: 0 };
  let added = 0;
  let deleted = 0;
  const lines = diff.replace(/\r\n?/g, "\n").split("\n");
  let sawHunk = false;
  let inHunk = false;
  let remOld = 0;
  let remNew = 0;
  for (const line of lines) {
    const hunk = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/.exec(line);
    if (hunk) {
      sawHunk = true;
      inHunk = true;
      remOld = hunk[2] !== undefined ? Number(hunk[2]) : 1;
      remNew = hunk[4] !== undefined ? Number(hunk[4]) : 1;
      continue;
    }
    if (inHunk) {
      if (line.startsWith("+") && remNew > 0) {
        added++;
        remNew--;
        if (remOld === 0 && remNew === 0) inHunk = false;
      } else if (line.startsWith("-") && remOld > 0) {
        deleted++;
        remOld--;
        if (remOld === 0 && remNew === 0) inHunk = false;
      } else if (line.startsWith("\\")) {
        // "\ No newline at end of file"
      } else if ((line.startsWith(" ") || line === "") && (remOld > 0 || remNew > 0)) {
        if (remOld > 0) remOld--;
        if (remNew > 0) remNew--;
        if (remOld === 0 && remNew === 0) inHunk = false;
      } else {
        inHunk = false;
      }
      continue;
    }
    // Headerless fallback diffs (no @@ hunks)
    if (!sawHunk) {
      if (line.startsWith("+") && !line.startsWith("+++ ")) added++;
      else if (line.startsWith("-") && !line.startsWith("--- ")) deleted++;
    }
  }
  return { added, deleted };
}

export interface StepItem {
  part: ConversationPart;
  category: ToolCategory;
  stopped?: StoppedCallKind;
  isError: boolean;
  isRunning: boolean;
  isUnfinished: boolean;
  isHalted: boolean;
  /** The kind of request that holds the call up: it does not run yet. */
  waitsFor?: AttentionItem["kind"];
  /** True when the step must stay visible outside any collapsed cluster. */
  extracted: boolean;
  diffStats: DiffStats;
}

export interface ClusterSummary {
  total: number;
  counts: Record<ToolCategory, number>;
  added: number;
  deleted: number;
  durationMs: number;
  activeStep?: StepItem;
}

export type AssistantTimelineEntry =
  | { kind: "prose"; id: string; text: string }
  | { kind: "step"; id: string; step: StepItem }
  | { kind: "cluster"; id: string; steps: StepItem[]; summary: ClusterSummary }
  | { kind: "interrupted"; id: string }
  | { kind: "surface"; id: string; entry: GeneratedSurfaceEntry }
  | { kind: "panel"; id: string; panel: ScopedSurface }
  | { kind: "attention"; id: string; item: AttentionItem };

export function summarizeCluster(steps: StepItem[]): ClusterSummary {
  const counts: Record<ToolCategory, number> = {
    reasoning: 0,
    read: 0,
    edit: 0,
    shell: 0,
    web: 0,
    agent: 0,
    other: 0,
  };
  let added = 0;
  let deleted = 0;
  let durationMs = 0;
  let activeStep: StepItem | undefined;
  for (const step of steps) {
    counts[step.category]++;
    added += step.diffStats.added;
    deleted += step.diffStats.deleted;
    if (step.part.durationMs && step.part.durationMs > 0) {
      durationMs += step.part.durationMs;
    }
    if (step.isRunning) {
      activeStep = step;
    }
  }
  return {
    total: steps.length,
    counts,
    added,
    deleted,
    durationMs,
    activeStep,
  };
}

export function formatClusterSummaryParts(summary: ClusterSummary): string[] {
  const bits: string[] = [];
  if (summary.counts.reasoning > 0) {
    bits.push(summary.counts.reasoning === 1 ? "생각" : `생각 ${summary.counts.reasoning}`);
  }
  if (summary.counts.read > 0) bits.push(`읽기 ${summary.counts.read}`);
  if (summary.counts.edit > 0) bits.push(`수정 ${summary.counts.edit}`);
  if (summary.counts.shell > 0) bits.push(`명령 ${summary.counts.shell}`);
  if (summary.counts.web > 0) bits.push(`웹 ${summary.counts.web}`);
  if (summary.counts.agent > 0) bits.push(`하위 작업 ${summary.counts.agent}`);
  if (summary.counts.other > 0) bits.push(`도구 ${summary.counts.other}`);
  return bits;
}

/** The command of a shell call. Antigravity has a name of its own for it. */
export function commandOf(input: ConversationPart["input"]): string {
  const command = input?.command ?? input?.CommandLine;
  return typeof command === "string" ? command : "";
}

export function stepPreviewLabel(part: ConversationPart, workspaceDir?: string): string {
  const cat = classifyToolPart(part);
  if (cat === "reasoning") {
    const first = (part.detail ?? "").trim().split("\n")[0]?.trim() ?? "";
    return first ? `생각: ${first}` : "생각 과정";
  }
  const cleanDir = workspaceDir?.replace(/\/+$/, "");
  const relPath = part.path && cleanDir && (part.path === cleanDir || part.path.startsWith(`${cleanDir}/`))
    ? part.path.slice(cleanDir.length).replace(/^\/+/, "")
    : part.path ?? "";
  if (cat === "shell") {
    return commandOf(part.input).trim() || part.title || part.name || "셸 명령";
  }
  if (cat === "edit") {
    return relPath || part.title || part.name || "파일 수정";
  }
  if (cat === "read") {
    const target = relPath
      || (typeof part.input?.pattern === "string" ? part.input.pattern : "")
      || (typeof part.input?.query === "string" ? part.input.query : "");
    if (target) return `${part.name || "read"} ${target}`;
    return part.title || part.name || "파일 읽기";
  }
  if (cat === "web") {
    const target = (typeof part.input?.query === "string" ? part.input.query : "")
      || (typeof part.input?.url === "string" ? part.input.url : "");
    if (target) return `${part.name || "web"} ${target}`;
  }
  return part.title || part.name || part.kind;
}

export function buildAssistantTimeline({
  parts,
  turnText,
  stopped,
  cutShort,
  surfaces,
  panels,
  attentionItems,
}: {
  parts: ConversationPart[];
  turnText: string;
  stopped: Map<string, StoppedCallKind>;
  cutShort: boolean;
  surfaces: GeneratedSurfaceEntry[];
  panels: ScopedSurface[];
  attentionItems: AttentionItem[];
}): AssistantTimelineEntry[] {
  const entries: AssistantTimelineEntry[] = [];
  const attachedCalls = new Set<string>();
  let pendingSteps: StepItem[] = [];

  const flushCluster = () => {
    if (pendingSteps.length === 0) return;
    if (pendingSteps.length === 1) {
      const only = pendingSteps[0];
      entries.push({ kind: "step", id: `step:${only.part.kind}:${only.part.id}`, step: only });
    } else {
      entries.push({
        kind: "cluster",
        id: `cluster:${pendingSteps[0].part.id}`,
        steps: pendingSteps,
        summary: summarizeCluster(pendingSteps),
      });
    }
    pendingSteps = [];
  };

  for (const part of parts) {
    if (part.kind === "text") {
      const start = Math.max(0, part.start ?? 0);
      const end = Math.min(turnText.length, Math.max(start, part.end ?? turnText.length));
      const slice = turnText.slice(start, end);
      if (slice.trim()) {
        flushCluster();
        entries.push({ kind: "prose", id: `text:${part.id}`, text: slice });
      }
      continue;
    }

    if (isInterruptPart(part)) {
      flushCluster();
      entries.push({ kind: "interrupted", id: `stop:${part.id}` });
      continue;
    }

    const category = classifyToolPart(part);
    const stop = stopped.get(part.id);
    const isError = !stop && partFailed(part);
    const unsettled = !stop && (part.status === "running" || part.status === "pending" || part.status === "streaming");
    const isUnfinished = stop === "cut" || (cutShort && unsettled && !isError);
    const isHalted = stop === "stopped";
    const isRunning = unsettled && !isUnfinished;
    const waitsFor = isRunning && part.call ? attentionItems.find((a) => a.call === part.call)?.kind : undefined;
    const isLiveShell = category === "shell" && isRunning && !isError;
    // Errors, live shells (for live output + background button), and interrupted/cut steps
    // stay visible outside collapsed clusters.
    const extracted = isError || isLiveShell || isUnfinished || isHalted;

    const step: StepItem = {
      part,
      category,
      stopped: stop,
      isError,
      isRunning,
      isUnfinished,
      isHalted,
      waitsFor,
      extracted,
      diffStats: countDiffLines(part.diff),
    };

    const callSurfaces = part.call && !attachedCalls.has(part.call)
      ? surfaces.filter((s) => s.call === part.call)
      : [];
    const callPanels = part.call && !attachedCalls.has(part.call)
      ? panels.filter((p) => p.call === part.call)
      : [];
    const callAttention = part.call && !attachedCalls.has(part.call)
      ? attentionItems.filter((a) => a.call === part.call)
      : [];
    const hasCallAttachments = callSurfaces.length > 0 || callPanels.length > 0 || callAttention.length > 0;

    if (extracted) {
      flushCluster();
      entries.push({ kind: "step", id: `step:${part.kind}:${part.id}`, step });
    } else {
      pendingSteps.push(step);
    }

    if (hasCallAttachments && part.call) {
      attachedCalls.add(part.call);
      // Flush before call-linked cards/chips/permissions so they stay anchored right after their call.
      flushCluster();
      for (const s of callSurfaces) {
        entries.push({ kind: "surface", id: `surface:${s.id}`, entry: s });
      }
      for (const p of callPanels) {
        entries.push({ kind: "panel", id: `panel:${p.id}`, panel: p });
      }
      for (const a of callAttention) {
        entries.push({ kind: "attention", id: `attention:${a.id}`, item: a });
      }
    }
  }

  flushCluster();

  if (parts.length === 0 && turnText) {
    entries.push({ kind: "prose", id: "plain-text", text: turnText });
  }

  for (const s of surfaces) {
    if (!s.call || !attachedCalls.has(s.call)) {
      entries.push({ kind: "surface", id: `surface:${s.id}`, entry: s });
    }
  }
  for (const p of panels) {
    if (!p.call || !attachedCalls.has(p.call)) {
      entries.push({ kind: "panel", id: `panel:${p.id}`, panel: p });
    }
  }
  for (const a of attentionItems) {
    if (!a.call || !attachedCalls.has(a.call)) {
      entries.push({ kind: "attention", id: `attention:${a.id}`, item: a });
    }
  }

  return entries;
}
