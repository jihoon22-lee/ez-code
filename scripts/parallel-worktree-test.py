#!/usr/bin/env python3
"""Exercise managed worktree writer leases with two pinned Native providers."""

import json
import os
import subprocess
import uuid
from pathlib import Path
from instance import ISOLATED, ROOT, daemon_json as api, daemon_request, wait_until


def main():
    if not ISOLATED or os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") != "1":
        raise SystemExit("Use a private test instance")
    control = Path(__file__).with_name("dev")
    subprocess.run([control, "start"], check=True)

    def ready():
        rows = api("/api/state")["providers"]
        return len(rows) == 2 and all(
            p["lifecycle"] == "running" and p["models"] and all(p["health"].values())
            for p in rows
        )

    wait_until(ready, timeout=90)
    source = ROOT / "test-workspaces" / "parallel-writes"
    source.mkdir()
    git_env = {
        "HOME": str(ROOT),
        "PATH": "/usr/bin:/bin",
        "GIT_CONFIG_GLOBAL": "/dev/null",
        "GIT_CONFIG_NOSYSTEM": "1",
    }

    def git(*args):
        return (
            subprocess.check_output(["git", "-C", source, *args], env=git_env)
            .decode()
            .strip()
        )

    git("init", "-q", "-b", "main")
    (source / "README.txt").write_text("A dedicated managed worktree fixture\n")
    git("add", "README.txt")
    git(
        "-c",
        "user.name=Fixture",
        "-c",
        "user.email=fixture@localhost",
        "commit",
        "-qm",
        "base",
    )
    project = api("/api/projects", {"directory": str(source)})
    ws = project["workspaces"][0]["id"]
    provider_ids = [p["id"] for p in api("/api/state")["providers"]]
    primary = "provider-v2" if "provider-v2" in provider_ids else provider_ids[-1]
    secondary = next(pid for pid in provider_ids if pid != primary)
    key = api(
        "/api/sessions",
        {
            "project": project["id"],
            "workspace": ws,
            "provider": secondary,
            "title": "Worktree coordination",
            "agent": "build",
            "model": "demo/demo",
        },
    )["key"]
    path = f"/api/workspaces/{ws}/managed-worktrees"
    children = [api(path, {"requestId": uuid.uuid4().hex}) for _ in range(2)]

    def step(key, work, provider):
        return {
            "key": key,
            "mode": "write",
            "workspace": work["workspace"],
            "provider": provider,
            "agent": "build",
            "model": "demo/demo",
        }

    nodes = [
        step("first", children[0], secondary),
        step("other", children[1], primary),
        step("same-path", children[0], primary),
    ]
    prompt = {
        "source": key,
        "goal": "Inspect the workspace fixture.",
        "summary": "Retain original files",
        "dag": nodes,
    }
    offer = api("/api/workflows/preview", prompt)
    assert not offer["crossProject"]
    api("/ipc/test-model/hold", method="POST")
    try:
        before = api("/ipc")["modelRequests"]
        wf = api("/api/workflows", {"preview": offer["preview"]})["workflow"]
        route = "/api/workflows/" + wf["id"]
        wait_until(
            lambda: api("/ipc")["modelRequests"] == before + 2,
            timeout=65,
            message="Independent worktrees did not both start",
        )
        record = api(route)["workflow"]
        leased = [
            t
            for t in record["tasks"]
            if t.get("session") and t["status"] in ("running", "dispatching")
        ]
        assert {t["destination"]["workspace"] for t in leased} == {
            c["workspace"] for c in children
        }
        for child in children:
            term = "/api/workspaces/" + child["workspace"] + "/terminals"
            assert daemon_request(term, {"cols": 80, "rows": 24})[0] == 409
        assert (
            daemon_request("/api/projects/" + project["id"], method="DELETE")[0] == 409
        )
        assert (
            daemon_request(
                "/api/sessions/" + leased[0]["session"] + "/prompt",
                {"text": "wrong owner prompt"},
            )[0]
            == 409
        )
        assert api("/ipc")["modelRequests"] == before + 2
        api(route + "/cancel", {})
    finally:
        api("/ipc/test-model/release", method="POST")
    wait_until(
        lambda: api(route)["workflow"]["status"] == "cancelled",
        timeout=75,
        message="Workflow did not finish cancellation",
    )
    for i, child in enumerate(children):
        directory = Path(child["directory"])
        (directory / "notes.txt").write_text("preserved " + str(i))
        child_route = path + "/" + child["id"]

        def reclaim():
            info = api(child_route + "/review")
            status, data = daemon_request(
                child_route + "/reclaim", {"revision": info["revision"]}
            )
            if status == 409:
                return None
            assert status == 200, (status, data)
            return json.loads(data)

        archived = wait_until(
            reclaim, timeout=40, message="Task writer lease remained after cancellation"
        )
        assert archived["status"] == "archived" and (
            Path(archived["directory"]) / "notes.txt"
        ).read_text() == "preserved " + str(i)
    assert git("status", "--porcelain") == ""
    print(
        "Concurrent Native work on separate worktrees, same-path writer exclusion, cancellation, and recoverable worktree archive verified."
    )


if __name__ == "__main__":
    main()
