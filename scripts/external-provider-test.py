"""Verify offline operator registration in a fresh isolated instance."""

import hashlib
import json
import os
import subprocess
import sys
from pathlib import Path

from instance import ISOLATED, ROOT, daemon_json as api, wait_until

assert ISOLATED and not (ROOT / "providers.json").exists()
owned_config = ROOT / "operator.json"
owned_config.write_text(
    json.dumps(
        {
            "update": "disable",
            "share": "disabled",
            "model": "local/fixture",
            "providers": {
                "local": {
                    "name": "Offline",
                    "package": "@opencode/ai/providers/openai-compatible",
                    "settings": {"baseURL": "http://127.0.0.1:1"},
                    "models": {"fixture": {}},
                }
            },
        }
    )
)
binary = Path(sys.argv[1]).resolve(strict=True)


def digest(path):
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


before = [digest(path) for path in (binary, owned_config)]
cmd = [
    "scripts/setup-dev-providers.py",
    "--external",
    "operator-v2",
    "--protocol",
    "v2",
    "--native-version",
    "2.4.3",
    "--executable",
    binary,
    "--config",
    owned_config,
    "--name",
    "Offline provider",
    "--allow-env",
    "FIXTURE_API_KEY",
    "--startup",
    "manual",
]
subprocess.run(cmd, check=True)
registry = ROOT / "providers.json"
registered = registry.read_bytes()
subprocess.run(cmd, check=True)
assert registry.read_bytes() == registered and not (ROOT / "runtimes").exists()
# The script no longer records the executable's SHA-256. A row it wrote
# before v0.9.1 has one, and the same command still finds that row its own.
(row,) = json.loads(registered)
assert "executableSHA256" not in row, row
registry.write_text(json.dumps([{**row, "executableSHA256": digest(binary)}]))
legacy = registry.read_bytes()
subprocess.run(cmd, check=True)
assert registry.read_bytes() == legacy
try:
    subprocess.run(
        ["scripts/dev", "start"],
        check=True,
        env={
            **os.environ,
            "FIXTURE_API_KEY": "approved-local-value",
            "UNLISTED_API_KEY": "not-inherited",
        },
    )
    (provider,) = api("/api/state")["providers"]
    assert provider["lifecycle"] == "stopped"
    subprocess.run(["scripts/dev", "provider", "start", "operator-v2"], check=True)
    provider = wait_until(
        lambda: next(
            (
                p
                for p in api("/api/state")["providers"]
                if p["health"]["stream"] and "local/fixture" in p["models"]
            ),
            None,
        )
    )
    assert provider["capabilities"]["manageSessions"]
    assert provider["pluginPolicy"] == "disabled"
    env = Path(f"/proc/{provider['pid']}/environ").read_bytes().split(b"\0")
    assert b"FIXTURE_API_KEY=approved-local-value" in env
    assert not any(
        v.startswith((b"UNLISTED_API_KEY=", b"EZ_NATIVE_TOOL_SECRET=")) for v in env
    )
    # Every OPENCODE_ variable is one a pinned binary contains.
    record = json.loads(Path("internal/ade/testdata/native-env.json").read_text())
    known = {name for names in record["pins"].values() for name in names}
    given = {v.split(b"=")[0].decode() for v in env if v.startswith(b"OPENCODE_")}
    assert given and given <= known, sorted(given - known)
    assert not (ROOT / "profiles/operator-v2/config/ez-code-surface-kit").exists()
    # A Daemon that saves the registry writes it in its own key case ("ID",
    # "Version") and leaves out what it no longer reads.
    api("/api/providers/operator-v2", {"name": "Offline provider"}, method="PATCH")
    saved = registry.read_bytes()
    (row,) = json.loads(saved)
    assert "ID" in row and "id" not in row and "executableSHA256" not in row, row
    assert row["sessionPath"] == str(ROOT / "profiles/operator-v2/data/opencode/opencode.db")
finally:
    subprocess.run(["scripts/dev", "stop-all"], check=True)
# The same command still finds that row its own and leaves the file as the
# Daemon wrote it.
subprocess.run(cmd, check=True)
assert registry.read_bytes() == saved
print("The same registration on the registry as the Daemon saved it: found its own, the file left byte-identical.")
assert before == [digest(path) for path in (binary, owned_config)]
print(
    "External binary and config preserved, manual start and isolated Native API/SSE verified."
)
