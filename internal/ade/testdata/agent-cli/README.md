# Recorded agent CLI traffic

Short recordings of real CLIs, reduced to what the adapters read. Each line is `{"t": seconds, "dir": "in"|"out", "m": message}`; `out` is what the client sent.

| File | CLI | What happens |
|---|---|---|
| `codex-0.180.0.jsonl` | `codex app-server` | Three approved commands, an interrupt during `sleep`, a second turn. The interrupted command reports its result 41 s later, inside the second turn. |
| `codex-0.180.0-work.jsonl` | `codex app-server` with a local fixture model | One conversation: a plan, a change, a command approved and one withdrawn by a stop, a command that ends after its turn, a cut answer and a failed one, a question, a compaction, a web search. Then a second process reads it back. |
| `codex-0.180.0-agents.jsonl` | `codex app-server` with a local fixture model | A sub-agent that reads a file and reports. |
| `claude-code-2.1.357.jsonl` | `claude -p` with stream-json in both directions | A task list, an approved write, an interrupt, a mode change, a question answered by the user. |
| `claude-code-2.1.357-work.jsonl` | the same, with a scripted local model | One chat over two processes: a plan, tools side by side, approvals once, for the session and refused, a command that starts where the one before it went, a question, messages during a run, an interrupt, a command left behind, a compaction, a retry, a refused request. |
| `claude-code-2.1.357-agents.jsonl` | the same, with a scripted local model | A sub-agent that asks, a plan that is approved, a copy of the chat, a stop at a question and a copy after it. |
| `antigravity-1.6.3.jsonl` | `agy acp` | Model and thinking level, a step list sent as a tool call, an approved write, a cancel. |

Recorded on 2026-12-23 in an empty scratch repository. Accounts, plans, usage windows, hooks, plugins, MCP servers, user commands, chat lists and real paths and IDs were removed or replaced before the files were added. Do not add a raw recording here.

`provider_claude_replay_test.go` made the last two Claude Code files itself, without an account, and its first comment says how to make them again. They were last made on 2027-01-01, when ez-code began to register a hook of its own. The calls of that one are in them, and no others. Their lines have `p`, the number of the process, in place of `t`. `file` marks a line that Claude Code added to the transcript of that chat at this point. The messages `start`, `end` and `exit` stand for the start of the process, the end of its input and its own end.

`omp-transcript.txt` is no recording of a real CLI. `TestOMPTranscript` writes it with a scripted one: what OMP is sent, the events and the answers of the Provider. `EZ_CODE_UPDATE_GOLDEN=1` writes it anew; a changed line is a changed behaviour.
