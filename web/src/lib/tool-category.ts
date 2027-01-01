// What a tool does, guessed by its name, whichever CLI or MCP server it belongs
// to. That is good enough to say in a conversation what was done. What the user
// allows is told more strictly (requestKind in permission-labels.ts).
export type ToolCategory =
  | "reasoning"
  | "read"
  | "list"
  | "search"
  | "edit"
  | "shell"
  | "web"
  | "browser"
  | "agent"
  | "plan"
  | "ask"
  | "other";

const names = (list: string) => list.split(/\s+/);

const CATEGORIES = new Map<string, ToolCategory>(
  (
    [
      ["read", "read read_file read_text_file view view_file view_file_outline view_code_item cat"],
      ["list", "list ls list_dir list_files list_directory dir"],
      ["search", "grep grep_search ripgrep rg glob find find_by_name find_files search search_files codebase_search ast_grep"],
      [
        "edit",
        "edit edit_file write write_file write_to_file create_file replace_file_content multi_replace_file_content apply_patch apply_diff patch multiedit str_replace notebook_edit notebookedit delete_file rm_file delete move ast_edit",
      ],
      ["shell", "shell shell_command bash exec exec_command run_command run_shell_command command_status command execute terminal monitor powershell"],
      ["web", "web_search websearch search_web web_fetch webfetch fetch fetch_url read_url_content open_url"],
      ["agent", "subagent invoke_subagent spawn_agent send_message task agent delegate dispatch_agent"],
      // The names the Daemon reads a plan from, and the ones it takes for a question (internal/progress/tools.go).
      ["plan", "todowrite todo_write todo todos ez_plan update_plan update_steps taskcreate taskupdate"],
      ["ask", "question ask askuserquestion ask_user_question request_user_input"],
    ] as [ToolCategory, string][]
  ).flatMap(([category, list]) => names(list).map((name) => [name, category] as const)),
);

/** The name without the server it came from: "fs:read_file", "pkg/read_file", "mcp__filesystem__read_text_file", "functions.exec_command", "mcp_read_file". */
export function plainToolName(raw?: string): string {
  let lower = (raw ?? "").trim().toLowerCase();
  const dunder = lower.lastIndexOf("__");
  if (dunder >= 0) lower = lower.slice(dunder + 2);
  const sep = Math.max(lower.lastIndexOf(":"), lower.lastIndexOf("/"), lower.lastIndexOf("."));
  if (sep >= 0) lower = lower.slice(sep + 1);
  return lower.startsWith("mcp_") ? lower.slice(4) : lower;
}

export function classifyTool(tool?: string): ToolCategory {
  const name = plainToolName(tool);
  return CATEGORIES.get(name) ?? (name.startsWith("browser_") ? "browser" : "other");
}
