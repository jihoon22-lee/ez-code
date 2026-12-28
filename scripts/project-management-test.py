#!/usr/bin/env python3
"""Exercise project settings, default routing, and linked worktrees with the pinned native servers."""

import os
import subprocess
from pathlib import Path

from instance import accepted, ISOLATED, ROOT, daemon_request, registered_providers, wait_until
from instance import daemon_json as api


def main():
    if not ISOLATED:
        raise SystemExit("Run this check in a disposable instance")
    directory = ROOT / "test-workspaces" / "managed-project"
    project = api("/api/projects/new", accepted({"directory": str(directory)}))
    assert directory.is_dir() and project["directory"] == str(directory)
    route = "/api/projects/" + project["id"]
    (directory / "keep.txt").write_text("retained")
    code, _ = daemon_request("/api/projects/new", {"directory": str(directory)})
    assert code >= 400 and (directory / "keep.txt").read_text() == "retained"

    def configured_providers():
        rows = api("/api/state")["providers"]
        if len(rows) == len(registered_providers()) and all(
            p["lifecycle"] == "running"
            and all(p["health"].values())
            and p["models"]
            and p["agents"]
            for p in rows
        ):
            return {item["id"]: item for item in rows}
        return None

    providers = wait_until(
        configured_providers,
        timeout=80,
        message="Native model and agent catalogs were not ready",
    )
    native = providers["provider-v2"]
    model, agent = native["models"][0], native["agents"][0]
    settings = {
        "name": "사용자 지정 프로젝트",
        "favorite": True,
        "order": 2,
        "defaultProvider": native["id"],
        "defaultModel": model,
        "defaultAgent": agent,
    }
    changed = api(route, settings, method="PATCH")
    assert all(changed[k] == v for k, v in settings.items())
    session = api(
        "/api/sessions", {"project": project["id"], "title": "프로젝트 기본값 검증"}
    )
    row = api("/api/sessions/" + session["key"])["session"]
    assert (row["provider"], row["model"], row["agent"]) == (native["id"], model, agent)
    code, _ = daemon_request(
        route, {"defaultModel": "unavailable/model"}, method="PATCH"
    )
    assert code >= 400
    # Register a clean fixture repository and its real linked worktree.
    repo = ROOT / "test-workspaces" / "managed-git"
    work = repo.with_name("managed-feature")
    git_env = {
        "PATH": os.environ["PATH"],
        "GIT_CONFIG_GLOBAL": "/dev/null",
        "GIT_CONFIG_NOSYSTEM": "1",
    }

    def git(*args):
        subprocess.run(
            ["git", "-c", "core.hooksPath=/dev/null", *args],
            env=git_env,
            cwd=repo,
            check=True,
            stdout=subprocess.DEVNULL,
        )

    repo.mkdir()
    git("init", "-q")
    git(
        "-c",
        "user.name=fixture",
        "-c",
        "user.email=fixture@localhost",
        "commit",
        "--allow-empty",
        "-qm",
        "fixture",
    )
    git("worktree", "add", "-q", "--detach", str(work))
    owner = api("/api/projects", accepted({"directory": str(repo)}))
    workspace_route = "/api/projects/" + owner["id"] + "/workspaces"
    code, _ = daemon_request(workspace_route, {"directory": str(directory)})
    assert code >= 400
    linked = api(workspace_route, {"directory": str(work)})
    assert linked["id"] == owner["id"] and len(linked["workspaces"]) == 2
    primary = next(w for w in linked["workspaces"] if w["directory"] == str(repo))
    alternate = next(w for w in linked["workspaces"] if w["directory"] == str(work))
    # A session stays inside one Project: a Workspace of another Project and a
    # review source from another Project are both refused.
    scope = {"provider": native["id"], "model": model, "agent": agent}
    code, detail = daemon_request(
        "/api/sessions",
        {**scope, "project": project["id"], "workspace": primary["id"], "title": "다른 Project의 작업 경로"},
    )
    assert code == 400 and "프로젝트에 속한 작업 경로" in detail.decode(), (code, detail)
    code, detail = daemon_request(
        "/api/sessions",
        {**scope, "project": owner["id"], "workspace": primary["id"], "title": "다른 Project의 원본", "reviewSource": session["key"]},
    )
    assert code == 409 and "원본 리뷰 세션" in detail.decode(), (code, detail)
    # A registered checkout and an ordinary directory below it stay independent.
    inner = repo / "docs"
    inner.mkdir()
    docs = api("/api/projects", {"directory": str(inner)})
    assert docs["id"] != owner["id"] and docs["directory"] == str(inner)
    assert len(docs["workspaces"]) == 1 and docs["configTrusted"] is False
    assert api("/api/projects", {"directory": str(inner)})["id"] == docs["id"]
    api("/api/projects/" + docs["id"], method="DELETE")
    assert inner.is_dir()
    peer = providers["provider-v2-225"]
    one = api(
        "/api/sessions",
        {
            "project": owner["id"],
            "workspace": primary["id"],
            "provider": peer["id"],
            "model": peer["models"][0],
            "agent": peer["agents"][0],
            "title": "작업 경로 삭제 검증",
        },
    )
    # Keep the real model in flight until the detach decision has been checked.
    api("/ipc/test-model/hold", method="POST")
    try:
        api(
            "/api/sessions/" + one["key"] + "/prompt",
            {"text": "실행 중인 작업 경로를 보호합니다."},
        )
        wait_until(
            lambda: any(
                s["key"] == one["key"] and s["status"] in ("running", "busy")
                for s in api("/api/state")["sessions"]
            )
        )
        code, _ = daemon_request(workspace_route + "/" + primary["id"], method="DELETE")
        assert code == 409
    finally:
        api("/ipc/test-model/release", method="POST")
    wait_until(
        lambda: any(
            s["key"] == one["key"] and s["status"] in ("idle", "succeeded")
            for s in api("/api/state")["sessions"]
        )
    )
    api(workspace_route + "/" + primary["id"], method="DELETE")
    current = next(p for p in api("/api/state")["projects"] if p["id"] == owner["id"])
    assert (
        current["directory"] == str(work)
        and current["workspaces"][0]["id"] == alternate["id"]
    )
    assert repo.is_dir() and work.is_dir()
    code, _ = daemon_request(workspace_route + "/" + alternate["id"], method="DELETE")
    assert code == 409
    control = Path(__file__).with_name("dev")
    subprocess.run([control, "stop-daemon"], check=True)
    subprocess.run([control, "start"], check=True)
    wait_until(
        lambda: all(p["health"]["stream"] for p in api("/api/state")["providers"]),
        timeout=80,
    )
    restored = next(
        p for p in api("/api/state")["projects"] if p["id"] == project["id"]
    )
    assert all(restored[k] == v for k, v in settings.items())
    assert any(s["key"] == row["key"] for s in api("/api/state")["sessions"])
    latest = {item["id"]: item for item in api("/api/state")["providers"]}
    default = latest[native["id"]]
    api(f"/api/providers/{default['id']}/stop", {"epoch": default["epoch"]})
    try:
        code, _ = daemon_request(
            "/api/sessions", {"project": project["id"], "title": "기본 Provider 정지"}
        )
        assert code == 409
        fallback = api(
            "/api/sessions",
            {
                "project": project["id"],
                "provider": peer["id"],
                "model": peer["models"][0],
                "agent": peer["agents"][0],
                "title": "직접 고른 Provider",
            },
        )
        assert (
            api("/api/sessions/" + fallback["key"])["session"]["provider"] == peer["id"]
        )
    finally:
        stopped = next(
            item
            for item in api("/api/state")["providers"]
            if item["id"] == default["id"]
        )
        api(
            f"/api/providers/{default['id']}/start",
            {"epoch": stopped["epoch"]},
            timeout=80,
        )
        wait_until(
            lambda: all(p["health"]["stream"] for p in api("/api/state")["providers"]),
            timeout=80,
        )
    print(
        "Project creation, settings, default model, worktree ownership, guarded detach, and restart verified"
    )


if __name__ == "__main__":
    main()
