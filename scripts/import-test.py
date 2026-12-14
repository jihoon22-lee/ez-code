#!/usr/bin/env python3
"""Verify selective import with every pinned Native profile in a private stack."""

import os
import subprocess
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import accepted, ISOLATED, ROOT, daemon_request, registered_providers, wait_until
from instance import daemon_json as api

CONTROL = Path(__file__).with_name("dev")
PREFIX = "ez import acceptance"


def route(part):
    return quote(part, safe="")


def check_status(path, code, body=None, *, method=None):
    status, data = daemon_request(path, body, method=method)
    assert status == code, (path, status, data.decode().strip())


def providers_ready(previous=None):
    rows = api("/api/state")["providers"]
    providers = {item["id"]: item for item in rows}
    assert all(item["lifecycle"] != "failed" for item in rows)
    if len(providers) != len(registered_providers()) or not all(
        all(item["health"].values()) and "demo/demo" in item["models"] for item in rows
    ):
        return None
    if previous and any(
        item["epoch"] == previous[item["id"]]["epoch"] for item in rows
    ):
        return None
    return providers


def create_session(provider, project, title):
    key = api(
        "/api/sessions",
        {
            "provider": provider,
            "project": project["id"],
            "workspace": project["workspaces"][0]["id"],
            "agent": "build",
            "model": "demo/demo",
            "title": title,
        },
    )["key"]
    return api("/api/sessions/" + route(key))["session"]


def seed(provider, directory, index):
    directory.mkdir()
    if index == 3:
        # V1's project discovery exposes Git roots independently of sessions.
        env = {
            "PATH": os.environ["PATH"],
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_CONFIG_GLOBAL": "/dev/null",
        }
        subprocess.run(
            ["git", "init", "-q", "--template="], cwd=directory, env=env, check=True
        )
        subprocess.run(
            [
                "git",
                "-c",
                "user.name=Fixture",
                "-c",
                "user.email=fixture@localhost",
                "commit",
                "--allow-empty",
                "-qm",
                "Import fixture",
            ],
            cwd=directory,
            env=env,
            check=True,
        )
    (directory / "keep.txt").write_text("Workspace fixture preserved.\n")
    project = api("/api/projects", accepted({"directory": str(directory)}))
    selected = create_session(
        provider, project, f"{PREFIX} {provider} {index} selected"
    )
    hidden = create_session(provider, project, f"{PREFIX} {provider} {index} hidden")
    if index == 1:
        key = "/api/sessions/" + route(selected["key"])
        api(key + "/prompt", {"text": "Original Native transcript for import."})
        wait_until(
            lambda: (
                api(key)["session"]["status"] in ("idle", "succeeded")
                and any(
                    item["role"] == "assistant" and "완료했습니다." in item["text"]
                    for item in api(key)["messages"]
                )
            ),
            message="Original Native transcript did not finish",
        )
    # V1 surfaces a pooled non-Git project. Discovery must still find each
    # session from its actual local directory once registration is gone.
    check_status("/api/projects/" + route(project["id"]), 204, method="DELETE")
    return {
        "selected": selected,
        "hidden": hidden,
        "directory": str(directory),
    }


def import_input(provider, epoch, records):
    return {
        "provider": provider,
        "epoch": epoch,
        "items": [
            {"native": item["selected"]["native"], "directory": item["directory"]}
            for item in records
        ],
    }


def preview(provider):
    path = "/api/import?" + urlencode({"provider": provider, "q": PREFIX})
    return api(path)


def assert_visibility(visible, invisible):
    rows = {row["key"]: row for row in api("/api/state")["sessions"]}
    assert all(key in rows for key in visible), visible
    assert all(key not in rows for key in invisible), invisible
    for key in invisible:
        check_status("/api/sessions/" + route(key), 404)


def main():
    if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
        raise SystemExit("Run with ./scripts/test-stack workspace in a private instance")
    providers = wait_until(providers_ready, timeout=75)
    workspaces = ROOT / "test-workspaces/import"
    workspaces.mkdir()
    visible, invisible = [], []
    for provider, settings in providers.items():
        first, second, expired = [
            seed(provider, workspaces / f"{provider} {index}", index)
            for index in range(1, 4)
        ]
        discovered = preview(provider)
        candidates = {row["native"]: row for row in discovered["items"]}
        assert discovered["epoch"] == settings["epoch"]
        for record in (first, second, expired):
            for disposition in ("selected", "hidden"):
                row = candidates[record[disposition]["native"]]
                assert row["directory"] == record["directory"]
                assert row["available"] and not row["registered"], row

        missing = Path(expired["directory"])
        moved = missing.with_name(missing.name + " moved")
        missing.rename(moved)
        expired_row = next(
            row
            for row in preview(provider)["items"]
            if row["native"] == expired["selected"]["native"]
        )
        assert not expired_row["available"], expired_row
        before = len(api("/api/state")["projects"])
        check_status(
            "/api/import",
            409,
            import_input(provider, settings["epoch"], [first, expired]),
        )
        assert len(api("/api/state")["projects"]) == before
        check_status("/api/import", 409, import_input(provider, "stale", [first]))
        wrong = import_input(provider, settings["epoch"], [first])
        wrong["items"][0]["directory"] = second["directory"]
        check_status("/api/import", 409, wrong)
        assert len(api("/api/state")["projects"]) == before

        requests = api("/ipc")["modelRequests"]
        selection = import_input(provider, settings["epoch"], [first, second])
        imported = api("/api/import", selection)
        repeated = api("/api/import", selection)
        assert imported == repeated, (imported, repeated)
        assert len(imported["projects"]) == 2
        assert len(api("/api/state")["projects"]) == before + 2
        assert imported["sessions"] == [
            first["selected"]["key"],
            second["selected"]["key"],
        ]
        visible.extend(imported["sessions"])
        invisible.extend(record["hidden"]["key"] for record in (first, second))
        assert_visibility(visible, invisible)
        candidates = {row["native"]: row for row in preview(provider)["items"]}
        assert candidates[first["selected"]["native"]]["registered"]
        assert not candidates[first["hidden"]["native"]]["registered"]
        transcript = api("/api/sessions/" + route(first["selected"]["key"]))["messages"]
        assert any(
            item["text"] == "Original Native transcript for import."
            for item in transcript
        )
        assert any(item["role"] == "assistant" for item in transcript)
        assert api("/ipc")["modelRequests"] == requests

        project = imported["projects"][0]
        created = create_session(provider, project, f"{PREFIX} {provider} created")
        visible.append(created["key"])
        assert_visibility(visible, invisible)
        assert (
            Path(first["directory"]) / "keep.txt"
        ).read_text() == "Workspace fixture preserved.\n"
        moved.rename(missing)
        project_candidate = next(
            row
            for row in preview(provider)["projects"]
            if row["directory"] == str(missing)
        )
        assert project_candidate["available"] and not project_candidate["registered"]
        project_only = api(
            "/api/import",
            {
                "provider": provider,
                "epoch": settings["epoch"],
                "items": [{"directory": str(missing)}],
            },
        )
        assert len(project_only["projects"]) == 1 and project_only["sessions"] == []
        project_selected = expired["selected"]["key"]
        invisible.extend([project_selected, expired["hidden"]["key"]])
        assert_visibility(visible, invisible)
        selected_later = api(
            "/api/import", import_input(provider, settings["epoch"], [expired])
        )
        assert selected_later["projects"] == project_only["projects"]
        assert selected_later["sessions"] == [project_selected]
        invisible.remove(project_selected)
        visible.append(project_selected)
        assert_visibility(visible, invisible)
        print(
            f"{provider}: exact selections, project-only registration, unchanged transcript, atomic stale rejection and repeat import",
            flush=True,
        )

    subprocess.run([CONTROL, "stop-daemon"], check=True)
    subprocess.run([CONTROL, "start"], check=True)
    wait_until(lambda: providers_ready(providers), timeout=75)
    assert_visibility(visible, invisible)
    print(
        "Import filters and newly created sessions survived Daemon restart", flush=True
    )


if __name__ == "__main__":
    main()
