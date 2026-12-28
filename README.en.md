# ez-code

**Multi-project, multi-agent local web cockpit** for OpenCode V2, Claude Code, Codex, Pi, OMP, Antigravity, and any ACP-compatible CLI — on desktop and mobile, with zero external CDN dependencies.

[한국어 README](README.md) · [5-Minute Quickstart](docs/guides/getting-started.md) · [Provider Guide](docs/guides/providers.md) · [Mobile & Tailscale](docs/guides/mobile-tailscale.md) · [Troubleshooting](docs/guides/troubleshooting.md) · [Compatibility Matrix](docs/compatibility.en.md)

## GitHub Enterprise

In the next release, add the GitHub web domain under **Settings → GitHub servers**. The default remains `github.com`. For private repositories, use the host PC’s [GitHub CLI login](https://cli.github.com/manual/gh_auth_login) for that domain, for example `gh auth login --hostname git.corp.example`. Check the connection in Settings, then choose the server when cloning over HTTPS or open an existing project with an HTTPS or SSH `origin`.

Automatic PR and CI reads are a separate project setting. Creating a PR also turns them on for the selected server. Removing the server disables those reads, preserves local files and task links, and leaves the CLI login untouched. The server list is shared by browsers paired to the same Daemon. See the [Korean setup guide](README.md#사내-github-서버-연결) for details.

## Why ez-code?

- **One place for all coding CLIs**: Monitor running runs, pending permission approvals, Git worktrees, files, terminals, and token spend across projects and CLIs from a single Daemon.
- **Uses your own official CLIs**: ez-code never asks for API keys, never reads or copies CLI auth files, and never replaces your CLI login.
- **Zero-downtime local workflow**: Detached PTY terminals (`pty-host`) survive Daemon upgrades, Drain mode pauses new runs cleanly, and verified daily SQLite backups protect your workspace history.
- **Built for desktop and phone**: Keyboard-first Command Palette (`Ctrl/Cmd+K`), 12-tab file editor with in-file search, Git hunk staging & 3-way conflict resolver, local SVG QR pairing, and auto-detected English/Korean UI.

## 5-Minute Quickstart (Linux x86_64 / WSL2)

Requirements: Python 3.12+, Git, `curl`, `tar`, `sha256sum` (and Tailscale only if you want remote HTTPS mobile access).

```sh
# 1. Extract a release (or build from source)
export EZ_CODE_INSTANCE_ROOT="$HOME/.local/share/ez-code"
./scripts/dev release install ./app --providers external

# 2. Start the Daemon and Gateway
./scripts/dev start

# 3. Open in your browser with automatic one-time sign-in (60s token)
./scripts/dev open
```

In the browser:
1. Click **Quick Setup** on the overview banner to auto-detect already-installed official CLIs (`opencode`, `claude`, `codex`, `pi`, `omp`, `agy`, `gemini`) and register your current Git repository.
2. Open **Settings → Mobile QR Pairing** to pair your phone in one scan (or run `./scripts/dev pair` in your terminal).
3. Switch between **Auto (Browser)**, **English**, and **한국어** anytime in **Settings → Display Language**.

## Guides & Reference

- **[Getting Started](docs/guides/getting-started.md)** — Install, first launch with `./scripts/dev open`, onboarding wizard, and upgrades.
- **[Connecting Providers](docs/guides/providers.md)** — OpenCode V2, Claude Code, Codex, Pi, OMP, Antigravity, and generic ACP CLIs.
- **[Mobile & Tailscale](docs/guides/mobile-tailscale.md)** — Local SVG QR pairing, Tailscale HTTPS, Web Push, and mobile gestures.
- **[Troubleshooting](docs/guides/troubleshooting.md)** — `Ez-Error` codes, Detached PTY recovery, Drain mode, SQLite backups, and spend budget pause.
- **[Provider Compatibility Matrix](docs/compatibility.en.md)** — Supported Semver ranges and verified CI anchors (full Korean matrix in [docs/compatibility.md](docs/compatibility.md)).
- **[Roadmap & Verification Log](ROADMAP.md)** — Phase-by-phase changes, verification runs, and known limits.
