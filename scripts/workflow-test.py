#!/usr/bin/env python3
"""Confirm explicit cross-project handoff and return in a browser with two Native Providers."""

import json
import os
import subprocess
from pathlib import Path
from instance import ISOLATED, ROOT, daemon_json as api, wait_until


def main():
    if not ISOLATED:
        raise SystemExit("Run in a private test instance")
    control = Path(__file__).with_name("dev")
    subprocess.run([control, "start"], check=True)

    def ready():
        ps = api("/api/state")["providers"]
        return len(ps) == 2 and all(
            p["models"] and p["agents"] and all(p["health"].values()) for p in ps
        )

    wait_until(ready, timeout=90)
    source_provider, destination_provider = sorted(api("/api/state")["providers"], key=lambda p: p["version"])
    source_path = ROOT / "test-workspaces" / "handoff-source"
    target_path = source_path.with_name("handoff-target")
    source_project = api("/api/projects/new", {"directory": str(source_path)})
    target = api("/api/projects/new", {"directory": str(target_path)})
    (source_path / "review.txt").write_text("APPROVED_FIXTURE_EVIDENCE")
    (source_path / "private.txt").write_text("UNSELECTED_FIXTURE_TEXT")
    title = "프로젝트 간 위임 원본"
    source = api(
        "/api/sessions",
        {
            "project": source_project["id"],
            "workspace": source_project["workspaces"][0]["id"],
            "provider": source_provider["id"],
            "title": title,
            "model": "demo/demo",
            "agent": "build",
        },
    )["key"]
    original = api("/api/sessions/" + source + "/messages")["messages"]
    attempts = api("/ipc")["modelRequests"]
    descriptor = {
        "source": source,
        "sourceTitle": title,
        "destination": target["workspaces"][0]["id"],
        "destinationProvider": destination_provider["id"],
        "file": "review.txt",
    }
    subprocess.run(
        [
            "pnpm",
            "-C",
            "web",
            "exec",
            "playwright",
            "test",
            "workflow-native-live.pw.ts",
            "--output",
            str(ROOT / "playwright"),
        ],
        env={**os.environ, "EZ_CODE_TEST_WORKFLOW_SESSIONS": json.dumps(descriptor)},
        check=True,
    )
    assert api("/ipc")["modelRequests"] == attempts + 1
    assert api("/api/sessions/" + source + "/messages")["messages"] == original
    entries = api("/api/workflows?session=" + source)["workflows"]
    assert len(entries) == 1 and len(entries[0]["tasks"]) == 1
    child = entries[0]["tasks"][0]["session"]
    row = api("/api/sessions/" + child)["session"]
    assert row["project"] == target["id"] and row["provider"] == destination_provider["id"]
    sent = api("/api/sessions/" + child + "/messages")["messages"]
    text = "\n".join(message["text"] for message in sent)
    assert (
        "APPROVED_FIXTURE_EVIDENCE" in text
        and "UNSELECTED_FIXTURE_TEXT" not in text
        and "완료했습니다." in text
    )
    subprocess.run([control, "stop-all"], check=True)
    subprocess.run([control, "start"], check=True)
    wait_until(ready, timeout=90)
    assert api("/ipc")["modelRequests"] == 0
    assert (
        entries[0]["tasks"]
        == api("/api/workflows?session=" + source)["workflows"][0]["tasks"]
    )
    # A second workflow exercises the daily review action with real Git data.
    def git(*args):
        subprocess.run(["/usr/bin/git","-c","core.hooksPath=/dev/null",*args],cwd=source_path,check=True,stdout=subprocess.DEVNULL)
    git("init","-q","--template=")
    git("add","--","review.txt","private.txt")
    git("-c","user.name=Fixture","-c","user.email=fixture@localhost","commit","-qm","Review base")
    (source_path / "review.txt").write_text("REVIEW_THIS_CHANGE\n")
    subprocess.run(["pnpm","-C","web","exec","playwright","test","quick-native.pw.ts","--output",str(ROOT/"quick-playwright")],
        env={**os.environ,"EZ_QUICK_REVIEW_TEST":json.dumps({"source":source,"title":title})},check=True)
    assert api("/ipc")["modelRequests"] == 1
    assert api("/api/sessions/"+source+"/messages")["messages"]==original
    wait_until(lambda: api("/ipc/update-readiness?proof=release")["ready"], timeout=60,
               message="Native inbox and background ownership did not return to idle")
    print(
        "Cross-project review: approved file only, one destination model request, unchanged source transcript; returned result and IDs persisted."
    )


if __name__ == "__main__":
    main()
