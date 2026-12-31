// What a tool does, guessed by its name, whichever CLI or MCP server it belongs
// to. That is good enough to group the steps of a conversation. What the user
// allows is told more strictly (requestKind in permission-labels.ts).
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

export function classifyTool(tool?: string): ToolCategory {
  const name = normalizeToolName(tool);
  if (SHELL_TOOLS.has(name)) return "shell";
  if (EDIT_TOOLS.has(name)) return "edit";
  if (READ_TOOLS.has(name)) return "read";
  if (WEB_TOOLS.has(name) || name.startsWith("browser_")) return "web";
  if (AGENT_TOOLS.has(name)) return "agent";
  return "other";
}
