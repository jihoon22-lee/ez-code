#!/usr/bin/env python3
"""Check release receipts and running profile isolation without reading credentials."""

import hashlib
import json
import os
from pathlib import Path

from instance import ISOLATED
from instance import ROOT as root
from instance import daemon_json, wait_until


def sha(path):
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def main():
    if not ISOLATED:
        # The checks below expect the fixture workspace of a test instance and
        # create and delete Native sessions through /ipc/check.
        raise SystemExit(
            "check-dev-providers.py verifies a private test instance. "
            "Set EZ_CODE_INSTANCE_ROOT to one; use scripts/dev provider list "
            "for the operating instance."
        )
    configs = {p["id"]: p for p in json.loads((root / "providers.json").read_text())}

    def settled_state():
        state = daemon_json("/api/state", timeout=5)
        assert {p["id"] for p in state["providers"]} == set(configs)
        for p in state["providers"]:
            if p["lifecycle"] in ("stopped", "failed"):
                continue
            if p["lifecycle"] != "running" or not all(p["health"].values()):
                return None
        return state

    state = wait_until(
        settled_state, timeout=60, message="Provider API/SSE readiness timed out"
    )
    seen_db = set()
    failed = False
    for p in state["providers"]:
        cfg = configs[p["id"]]
        if p["lifecycle"] == "stopped":
            print(p["id"], "stopped · runtime checks skipped")
            continue
        if p["lifecycle"] == "failed":
            print(p["id"], "failed ·", p.get("error", "startup failed"))
            failed = True
            continue
        proc = Path("/proc") / str(p["pid"])
        binary = Path(cfg["executable"]).resolve()
        profile = Path(cfg["profile"])
        assert (proc / "exe").resolve() == binary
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
    if seen_db:
        assert daemon_json("/ipc/check", method="POST", timeout=60) == {
            "crud": True,
            "isolated": True,
        }
        print("Native CRUD and session list isolation verified")
    if failed:
        raise SystemExit("One or more configured Providers failed")


if __name__ == "__main__":
    main()
