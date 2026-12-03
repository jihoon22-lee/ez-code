#!/usr/bin/env python3
"""Check release receipts and running profile isolation without reading credentials."""

import hashlib
import json
import os
import subprocess
from pathlib import Path

root = Path.home() / ".local/share/ez-code-dev"


def sha(path):
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def main():
    state = json.loads(
        subprocess.check_output(
            [
                "curl",
                "-fsS",
                "--max-time",
                "5",
                "--unix-socket",
                root / "daemon.sock",
                "http://daemon/api/state",
            ]
        )
    )
    configs = {p["id"]: p for p in json.loads((root / "providers.json").read_text())}
    seen_db = set()
    assert len(state["providers"]) == 2
    result = json.loads(
        subprocess.check_output(
            [
                "curl",
                "-fsS",
                "--max-time",
                "60",
                "--unix-socket",
                root / "daemon.sock",
                "-X",
                "POST",
                "http://daemon/ipc/check",
            ]
        )
    )
    assert result == {"crud": True, "isolated": True}
    for p in state["providers"]:
        cfg = configs[p["id"]]
        proc = Path("/proc") / str(p["pid"])
        binary = Path(cfg["executable"])
        profile = Path(cfg["profile"])
        assert (proc / "exe").resolve() == binary.resolve()
        assert (proc / "cwd").resolve() == (root / "test-workspaces/demo").resolve()
        receipt = json.loads(binary.with_name("release.json").read_text())
        assert sha(binary) == receipt["files"][receipt["binary"]]
        assert all(p["health"].values())
        open_files = []
        for fd in (proc / "fd").iterdir():
            try:
                open_files.append(Path(os.readlink(fd)))
            except FileNotFoundError:
                pass
        db = profile / "data/opencode/opencode.db"
        assert db in open_files and db.stat().st_ino not in seen_db
        seen_db.add(db.stat().st_ino)
        assert all(
            path.is_relative_to(profile)
            for path in open_files
            if path.name.startswith("opencode.db") or path.name.endswith(".log")
        )
        for part in ["home", "config", "data", "cache", "state", "runtime", "tmp"]:
            assert (profile / part).is_dir()
        print(
            p["id"],
            p["version"],
            "release hash, API, SSE, native executable, workspace, private DB and log paths verified",
        )


if __name__ == "__main__":
    main()
