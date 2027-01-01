import { BarChart3, FileCode2, GitBranch, Image, LayoutPanelTop, Puzzle, Terminal, type LucideIcon } from "lucide-react";
import type { ToolId } from "../lib/tools";
import { GithubIcon } from "./GithubIcon";

const ICONS: Record<ToolId, LucideIcon> = {
  git: GitBranch,
  files: FileCode2,
  terminal: Terminal,
  github: GithubIcon,
  usage: BarChart3,
  extensions: Puzzle,
  surfaces: LayoutPanelTop,
  media: Image,
};

/** The mark of a tool in a menu or the command palette. Its own row shows names only. */
export function ToolIcon({ tool, size = 14 }: { tool: ToolId; size?: number }) {
  const Icon = ICONS[tool];
  return <Icon size={size} />;
}
