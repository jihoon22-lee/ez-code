import type { Provider } from "./types";

/** What the screens say about each kind of agent a Provider can be. */
export interface ProviderProtocol {
  id: string;
  /** In the list of a new Provider. */
  label: string;
  /** On the Provider's card. */
  badge: string;
  example: { id: string; name: string; executable: string };
  /** What to know before registering it. */
  note?: string;
  /** It has no profile of ez-code's own: the user's sign-in and settings are used. */
  sharedOnly?: boolean;
  /** Where its own profile is, when the registration may move it. */
  profile?: string;
  /** Its files the app can edit; the first is what opens without a choice. */
  files: string[];
  /** It says when a used-up limit of the account is over, so a session can go on by itself then. */
  tellsLimit?: boolean;
  /** The user names the arguments it is started with. */
  takesArguments?: boolean;
  /** It keeps a conversation as a tree, and can go on from any earlier point of it. */
  keepsTree?: boolean;
}

/** It reads other files of a repository than the usual trust question names (lib/project-trust.ts). */
export const CLAUDE_CODE = "claude-code";
export const CODEX = "codex-app-server";

const signedInCLI = "터미널에서 쓰던 로그인과 설정을 그대로 사용합니다. 로그인하지 않았다면 터미널에서 먼저 로그인하세요.";

export const providerProtocols: readonly ProviderProtocol[] = [
  {
    id: "v2", label: "OpenCode (V2)", badge: "OpenCode", files: ["opencode.json"],
    example: { id: "team-opencode", name: "OpenCode 2.5.1 (사내)", executable: "/usr/local/bin/opencode" },
  },
  {
    id: "omp-acp", label: "OMP (ACP)", badge: "OMP · ACP", files: ["models.yml", "config.yml"], profile: "~/.omp/agent", keepsTree: true,
    example: { id: "omp-local", name: "OMP", executable: "/home/user/.local/bin/omp" },
  },
  {
    id: "pi-rpc", label: "Pi (RPC)", badge: "Pi · RPC", files: ["models.json", "settings.json", "mcp.json"], profile: "~/.pi/agent", keepsTree: true,
    example: { id: "pi-local", name: "Pi", executable: "/home/user/.local/bin/pi" },
  },
  {
    id: CLAUDE_CODE, label: "Claude Code", badge: "Claude Code", files: [], sharedOnly: true, tellsLimit: true,
    note: `${signedInCLI} 저장소의 Hook과 MCP 서버를 실행해도 되는지는 프로젝트마다 따로 묻습니다.`,
    example: { id: "claude-code", name: "Claude Code", executable: "/home/user/.local/bin/claude" },
  },
  {
    id: CODEX, label: "Codex", badge: "Codex", files: [], sharedOnly: true, tellsLimit: true, note: signedInCLI,
    example: { id: "codex", name: "Codex", executable: "/home/user/.local/bin/codex" },
  },
  {
    id: "antigravity-acp", label: "Antigravity CLI (ACP)", badge: "Antigravity · ACP", files: [], sharedOnly: true, note: signedInCLI,
    example: { id: "antigravity", name: "Antigravity", executable: "/home/user/.local/bin/agy" },
  },
  {
    id: "acp", label: "그 밖의 CLI (ACP)", badge: "ACP", files: [], sharedOnly: true, takesArguments: true,
    note: `Gemini CLI, Copilot CLI, Qwen Code처럼 ACP(Agent Client Protocol)를 지원하는 CLI를 연결합니다. ${signedInCLI}`,
    example: { id: "gemini", name: "Gemini CLI", executable: "/usr/local/bin/gemini" },
  },
];

/** A Provider without one is from before there was a choice. One the page does not know is named as it is. */
export function protocolOf(id: string | undefined): ProviderProtocol {
  return (
    providerProtocols.find((p) => p.id === (id || "v2")) ??
    { id: id!, label: id!, badge: id!, files: [], example: { id: "", name: "", executable: "" } }
  );
}

/** Whether the user has a say in the model. A CLI that offers none lists one stand-in. */
export const choosesModel = (p: Pick<Provider, "capabilities">) => p.capabilities.modelSelection !== false;
/** The same for the agent's mode. */
export const choosesMode = (p: Pick<Provider, "capabilities">) => p.capabilities.modeSelection !== false;

/** What the CLI calls one of its modes. */
export const modeName = (p: Pick<Provider, "agentTexts"> | undefined, id: string) => p?.agentTexts?.[id]?.name ?? id;
/** What the CLI does in the mode, where it says so. */
export const modeNote = (p: Pick<Provider, "agentTexts"> | undefined, id: string) => p?.agentTexts?.[id]?.description;

/** One argument a line: what a shell would do with quotes and spaces is nobody's guess then. */
export function argumentLines(text: string): string[] {
  return text.split("\n").map((line) => line.trim()).filter(Boolean);
}
