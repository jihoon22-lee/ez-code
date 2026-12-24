#!/usr/bin/env python3
"""A coding agent CLI that speaks ACP, from its registration in the browser to a finished turn.

Run through ./scripts/test-stack agents, in a root without providers.json:

    agents-test.py

The CLI is scripts/acp_fixture.py: no account, no model. A copy of it is
registered twice, in the browser: once as it is, once offering neither models
nor modes. The browser half is web/tests/agents-live.pw.ts. When the Daemon has
restarted, the conversations are read back from the CLI, and the files say
what the user let it do.
"""

import json
import os
import shutil
import subprocess
from pathlib import Path
from urllib.parse import quote

from instance import ISOLATED, ROOT, accepted, daemon_json, wait_until

SCRIPTS = Path(__file__).resolve().parent
WEB = SCRIPTS.parent / "web"
# It runs as the user's own CLI would, with a home that is not the user's.
ENV = dict(os.environ, HOME=str(ROOT / "home"))


def git(directory, *args):
    subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", *args], cwd=directory, env=ENV, check=True, stdout=subprocess.DEVNULL)


def launcher(*args):
    subprocess.run([SCRIPTS / "dev", *args], env=ENV, check=True, stdout=subprocess.DEVNULL)


def main():
    assert ISOLATED, "Private instance required"
    cli = ROOT / "cli" / "fixture-agent"
    for folder in (cli.parent, ROOT / "home"):
        folder.mkdir()
    shutil.copy(SCRIPTS / "acp_fixture.py", cli)
    cli.chmod(0o755)
    (ROOT / "providers.json").write_text("[]")
    launcher("start")
    live = {"cli": str(cli)}
    for size in ("desktop", "mobile"):
        directory = ROOT / "workspaces" / f"agents-{size}"
        directory.mkdir(parents=True)
        (directory / "config.txt").write_text("timeout=10\n")
        for args in (("init", "-q"), ("add", "-A"), ("commit", "-q", "-m", "start")):
            git(directory, *args)
        project = daemon_json("/api/projects", accepted({"directory": str(directory)}))
        live[size] = {"project": project["id"], "workspace": project["workspaces"][0]["id"], "store": str(ROOT / "home" / f"sessions-{size}")}
    subprocess.run(["pnpm", "exec", "playwright", "test", "agents-live.pw.ts", "--output", ROOT / "playwright"], cwd=WEB, check=True,
                   env=dict(os.environ, EZ_CODE_TEST_AGENTS="1", EZ_AGENTS_LIVE=json.dumps(live)))
    for size in ("desktop", "mobile"):
        directory = ROOT / "workspaces" / f"agents-{size}"
        assert (directory / "config.txt").read_text() == "timeout=30\n", "What the user allowed was not done"
        assert not (directory / "rules.txt").exists(), "What the user refused was done"

    before = {s["key"]: s["title"] for s in daemon_json("/api/state")["sessions"]}
    assert len(before) >= 2, before
    launcher("restart")
    wait_until(lambda: all(p["lifecycle"] == "running" for p in daemon_json("/api/state")["providers"]), timeout=60)
    for key, title in before.items():
        messages = daemon_json(f"/api/sessions/{quote(key, safe='')}/messages?timeline=1&limit=50")["messages"]
        assert messages, f"The conversation '{title}' is gone after the restart"
    print(f"agents: {len(before)} conversations of two registrations, read back after a restart")


if __name__ == "__main__":
    main()
