# Troubleshooting

[Back to English README](../../README.en.md) · [Getting Started](getting-started.md)

## Common `Ez-Error` Refusal Codes

| `Ez-Error` Code | Cause | Recommended Fix |
|---|---|---|
| `provider-offline` | The selected Provider process is stopped. | Open **Manage Providers** and start the Provider. |
| `update-draining` | Daemon is in Drain mode preparing for an upgrade. | Finish the upgrade (`./scripts/dev release switch <ver> --drain`) or turn off **새 실행 받지 않기** in **Settings → App**. |
| `update-held` | A release switch is actively holding the Daemon. | Wait a few seconds and refresh the browser. |
| `budget-auto-paused` | Daily or monthly personal spend budget reached 100%. | Adjust caps in **Usage → Budget Settings**; manual prompts remain allowed. |
| `git-conflict` | A conflict file changed on disk while resolving. | Reload the file in the 3-Way Conflict Resolver and save again. |
| `invalid-open-token` | The 60-second token from `./scripts/dev open` expired or was already used. | Run `./scripts/dev open` again in your terminal. |
| `project-untrusted` | You have not trusted the repository's settings yet. | Answer the question above the composer, on the new-session screen, or under **Project settings → Permissions and access**. |
| `project-boundary` | The prompt contains another Project's file or session, and you have not allowed that yet. | Answer the question above the composer. The text stays, and your answer is remembered for the two Projects. |
| `push-hook` | The repository has a `pre-push` hook, and Git hooks are off for the Project. | Turn on **Run Git hooks** under **Project settings → Permissions and access**, or push once without the hook. |
| `hook-failed` | Git or one of its hooks failed during a commit or a push. | Read the output in the change tool, or hand it to a session with **고치게 하기**. |
| `git-busy` | A commit or a push is still running Git hooks in that worktree. | Wait until it is through, or stop it in the change tool. |

## Detached Terminals & Daemon Restarts

- On Linux, interactive workspace terminals run inside a detached `pty-host` child process so running shells survive Daemon upgrades.
- Check live terminal status and Daemon readiness in **Settings → App** or **Diagnostics**.

## SQLite Health & Automatic Backups

- The Daemon runs `PRAGMA quick_check` at startup and creates verified daily SQLite backups (`registry.db.bak-*`, keeping the latest 7 copies) plus periodic passive WAL checkpoints.
- Inspect database size, WAL status, and backup history anytime on the **Diagnostics** screen.

## Diagnostics & Logs

Logs and runtime state live exclusively under `$EZ_CODE_INSTANCE_ROOT` (never inside your source repositories):

```sh
./scripts/dev status
tail -n 100 "$EZ_CODE_INSTANCE_ROOT/daemon.log"
tail -n 100 "$EZ_CODE_INSTANCE_ROOT/gateway.log"
```
