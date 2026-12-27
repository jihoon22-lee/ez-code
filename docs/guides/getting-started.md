# Getting Started (5-Minute Quickstart)

[Back to English README](../../README.en.md) · [한국어 README](../../README.md)

## 1. Prerequisites

- **OS**: x86_64 Linux (verified on Ubuntu 24.04 and Ubuntu WSL2)
- **Tools**: Python 3.12+, Git, `curl`, `tar`, `sha256sum`
- **Agent CLIs**: Install and log in to whichever official CLIs you already use (`opencode`, `claude`, `codex`, `pi`, `omp`, `agy`, `gemini`). ez-code launches your installed binaries directly and never touches your auth files.

## 2. Install & Start

Choose a persistent instance directory outside the git repo:

```sh
export EZ_CODE_INSTANCE_ROOT="$HOME/.local/share/ez-code"

# Use --providers external to bring your own CLIs, or --providers latest to install OpenCode 2.6.7
./scripts/dev release install ./app --providers external
./scripts/dev start
./scripts/dev status
```

## 3. Open in Browser (`./scripts/dev open`)

```sh
./scripts/dev open
```

`./scripts/dev open` creates a single-use 60-second token (`GET /auth/open?token=...`) and launches your default browser already paired. On headless servers, pass `--no-browser` or run `./scripts/dev pair` to enter a 10-minute pairing code manually.

## 4. First-Run Onboarding Wizard

On an empty instance, click **Quick Setup** (**초기 설정 시작**) at the top of the overview screen:

1. **Detect CLIs**: ez-code scans `PATH` and standard local bin directories (`~/.local/bin`, `~/bin`) and runs `--version` with a 2-second timeout. Click **Register** on the CLIs you want to manage.
2. **Register Project**: If you launched from a Git repo, ez-code suggests it automatically — or enter any local repository/folder path. Worktrees sharing the same Git common directory are grouped automatically under one Project.
3. **Start Your First Session**: Jump straight into a conversation, open workspace files/Git/terminal tools, or press `Ctrl/Cmd+K` to search across everything.

## 5. Safe Zero-Downtime Upgrades

Before switching to a new release, pause new work using Drain mode (in **Settings → App Version · Updates** or via `--drain`):

```sh
./scripts/dev release switch <version> --drain
```

Detached PTY terminals (`pty-host`) remain alive across Daemon restarts, and automatic daily SQLite backups (last 7 verified copies) protect your database.
