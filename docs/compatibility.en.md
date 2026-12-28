# Provider Compatibility Matrix (English Summary)

ez-code verifies each Provider's capabilities dynamically at startup within its supported Semver range (via `/openapi.json`, RPC, or ACP handshake probes) rather than hard-locking a single patch version.

For the auto-generated full version-by-version changelog, see [docs/compatibility.md](compatibility.md) or run `./scripts/dev provider compat`.

## Supported Providers & Semver Ranges

| Provider | Protocol | Continuous Range | Latest Verified Anchor | CI Anchors | Project Boundary Policy |
|---|---|---|---|---|---|
| **OpenCode V2** | `v2` | `>= 2.2.5, < 3.0.0` | `2.6.7` | `2.2.5`, `2.4.3`, `2.5.1`, `2.6.3`, `2.6.7` | Official SHA-256 anchors auto-trust read-only review & project boundary. Custom/newer builds enable general features via `/openapi.json` and support explicit boundary trust opt-in. |
| **Pi** | `pi-rpc` | `>= 1.10.0, < 2.0.0` | `1.12.0` | `1.10.0`, `1.12.0` | Enforces read-only review via isolated CLI worker arguments and validates workspace tool paths. |
| **OMP** | `omp-acp` | `>= 19.8.0, < 20.0.0` | `19.8.14` | `19.8.0`, `19.8.11`, `19.8.14` | Enables read-only review when `plan` mode is reported; probes `_omp/*` extensions at startup. |
| **Codex** | `codex-app-server` | `>= 0.180.0, < 1.0.0` | `0.180.0` | `0.180.0` | Access boundaries are enforced by Codex's own sandbox and approval modes. |
| **Claude Code** | `claude-code` | `>= 2.1.357, < 3.0.0` | `2.1.357` | `2.1.357` | Asks explicitly before trusting repository `.claude/` and `.mcp.json` files and prompts before cross-project access. |
| **Antigravity CLI (ACP)** | `antigravity-acp` | Anchor (`1.6.3`) | `1.6.3` | `1.6.3` | Permissions are governed by the CLI's own modes and approval requests. |
| **Other ACP CLIs** | `acp` | Dynamic (ACP v1) | — | — | Capabilities discovered via ACP v1 handshake (e.g., Gemini CLI, Copilot CLI, Qwen Code with `--acp`). |

## Support Tiers

- **Verified Anchor (`verified_anchor`)**: Matches a CI-tested release anchor (plus official SHA-256 for OpenCode).
- **Verified Range (`verified_range`)**: Intermediate or custom build inside `[min_supported, latest_verified]`.
- **Compatible Newer (`compatible_newer`)**: Newer minor/patch inside `(latest_verified, next_major)`.
- **Outside Range (`outside_range`)**: Below minimum or at/above next major — conservative fallback; refuses start if core contracts fail.
