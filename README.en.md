# ez-code

**Multi-project, multi-agent local web cockpit** for OpenCode V2, Claude Code, Codex, Pi, OMP, Antigravity, and any ACP-compatible CLI — on desktop and mobile, with zero external CDN dependencies.

[한국어 README](README.md) · [5-Minute Quickstart](docs/guides/getting-started.md) · [Provider Guide](docs/guides/providers.md) · [Mobile & Tailscale](docs/guides/mobile-tailscale.md) · [Troubleshooting](docs/guides/troubleshooting.md) · [Compatibility Matrix](docs/compatibility.en.md)

## New in v0.14.2

OpenCode can distinguish nested projects and registered Git worktrees when its permission hook is active. For access to another project, review the provider, direction and path, then choose which operations to remember. Revoke a grant in the source project's settings. OpenCode policies and separate consent for sharing content remain in effect.

For OpenCode 2.3.2, check the provider’s compatibility report and the boundary status of the workspace. We tested this version separately. It is outside the five releases with pinned checksums. Enabling the boundary plugin alone leaves trust unchanged. Check the binary’s source and your organization’s policy before opting in.

The release also helps protect unsaved edits, shows message and attachment limits, and improves search, budgets, scheduling and terminal history. See the [release notes](release-notes/v0.14.2.md) and [verification record](docs/roadmap/v0.14.2.md). Upgrade the Daemon first, then the Gateway, and refresh open browser tabs.

## GitHub Enterprise

Add the GitHub web domain under **Settings → GitHub servers**. The default remains `github.com`. For private repositories, use the host PC’s [GitHub CLI login](https://cli.github.com/manual/gh_auth_login) for that domain, for example `gh auth login --hostname git.corp.example`. Check the connection in Settings, then choose the server when cloning over HTTPS or open an existing project with an HTTPS or SSH `origin`.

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
