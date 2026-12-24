# Recorded agent CLI traffic

Short recordings of real CLIs, reduced to what the adapters read. Each line is `{"t": seconds, "dir": "in"|"out", "m": message}`; `out` is what the client sent.

| File | CLI | What happens |
|---|---|---|
| `codex-0.180.0.jsonl` | `codex app-server` | Three approved commands, an interrupt during `sleep`, a second turn. The interrupted command reports its result 41 s later, inside the second turn. |
| `claude-code-2.1.357.jsonl` | `claude -p` with stream-json in both directions | A task list, an approved write, an interrupt, a mode change, a question answered by the user. |
| `antigravity-1.6.3.jsonl` | `agy acp` | Model and thinking level, a step list sent as a tool call, an approved write, a cancel. |

Recorded on 2026-12-23 in an empty scratch repository. Accounts, plans, usage windows, hooks, plugins, MCP servers, user commands, chat lists and real paths and IDs were removed or replaced before the files were added. Do not add a raw recording here.

`omp-transcript.txt` is no recording of a real CLI. `TestOMPTranscript` writes it with a scripted one: what OMP is sent, the events and the answers of the Provider. `EZ_CODE_UPDATE_GOLDEN=1` writes it anew; a changed line is a changed behaviour.
