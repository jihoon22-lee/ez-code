# Troubleshooting

[Back to English README](../../README.en.md) · [Getting Started](getting-started.md)

## Common `Ez-Error` Refusal Codes

| `Ez-Error` Code | Cause | Recommended Fix |
|---|---|---|
| `provider-offline` | The selected Provider process is stopped. | Open **Manage Providers** and start the Provider. |
| `update-draining` | Daemon is in Drain mode preparing for an upgrade. | Finish the upgrade (`./scripts/dev release switch <ver> --drain`) or turn off Drain mode in **Settings → App Version · Updates**. |
| `update-held` | A release switch is actively holding the Daemon. | Wait a few seconds and refresh the browser. |
| `budget-auto-paused` | Daily or monthly personal spend budget reached 100%. | Adjust caps in **Usage → Budget Settings**; manual prompts remain allowed. |
| `git-conflict` | A conflict file changed on disk while resolving. | Reload the file in the 3-Way Conflict Resolver and save again. |
| `invalid-open-token` | The 60-second token from `./scripts/dev open` expired or was already used. | Run `./scripts/dev open` again in your terminal. |
| `project-untrusted` | Project repository config has not been trusted yet. | Confirm or decline trust in the banner above the composer. |
| `project-boundary` | Prompt references another Project's file or session. | Approve or reject the transfer card above the composer. |

## Detached Terminals & Daemon Restarts

- On Linux, interactive workspace terminals run inside a detached `pty-host` child process so running shells survive Daemon upgrades.
- Check live terminal status and Daemon readiness in **Settings → App Version · Updates** or **Diagnostics**.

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
