# Connecting Providers

[Back to English README](../../README.en.md) · [Compatibility Matrix](../compatibility.en.md)

ez-code runs your installed official agent CLIs directly. It never creates a login screen and never reads, copies, or stores credential files.

## Auto-Detection via Onboarding

1. Open **All Projects → Quick Setup** (or **Settings → Agents → Manage Providers → + Add Provider**).
2. `GET /api/onboarding/detect` checks read-only `--version` output for `opencode`, `claude`, `codex`, `pi`, `omp`, `agy`, and `gemini`.
3. Register any detected CLI with one click.

## Provider Notes

- **OpenCode V2 (`v2`)**: Supports continuous range `>= 2.2.5 < 3.0.0`. Can be managed by a preset (`latest` installs `2.6.7`) or registered as `--external`.
- **Claude Code (`claude-code`)**: Point to `~/.local/bin/claude`. Log in first with `claude` in a terminal. It starts in a Project only after you trust the repository’s settings (`.claude/`, `.mcp.json`).
- **Codex (`codex-app-server`)**: Point to `~/.local/bin/codex`. Log in first with `codex login`. Set `CODEX_HOME` in allowed env vars if you use an alternate profile.
- **Pi (`pi-rpc`) & OMP (`omp-acp`)**: Idle workers automatically reap after 10 minutes of inactivity to save RAM.
- **Antigravity (`antigravity-acp`) & Other ACP CLIs (`acp`)**: For generic ACP CLIs such as Gemini CLI, Copilot CLI, or Qwen Code, pass `--acp` in the CLI arguments field.

## Personal Spend Budget & Local Cost Estimates

Not every Provider reports dollar costs per turn. On the **Usage** screen:

- View **Provider-reported** vs **Local-estimated** spend separately.
- Edit the local per-1M-token pricing table (`GET/PUT/DELETE /api/usage/pricing`) for custom or unpriced models.
- Set optional daily or monthly personal spend caps (`GET/PUT /api/usage/budget`). At **80%** (configurable) a warning appears; at **100%**, **scheduled runs and automatic check retries pause automatically**, while manual prompts remain allowed with a dismissible notice.
