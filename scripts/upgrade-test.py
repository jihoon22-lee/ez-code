#!/usr/bin/env python3
"""Upgrade a published release to a candidate bundle the way an operator does.

release-test.py builds its baseline from the commit under test, so it cannot
notice a candidate that fails on data or processes a real earlier release left
behind. This script installs and runs the unpacked archive of a published
release with that release's own control program, records what it left, and
then follows the documented update steps with the candidate bundle's control
program: check-idle, stage, activate daemon, activate gateway. It then rolls
both roles back, activates them again and keeps working on the same data.
"""

import argparse
import contextlib
import json
import os
import signal
import sqlite3
import subprocess
import uuid
from pathlib import Path
from urllib.parse import quote

from instance import ISOLATED, ROOT, gateway, gateway_cookie, gateway_json, supervisor_rounds, wait_until
from instance import daemon_json as api
from release import KEPT_BACKUPS, verify

REPLY = "완료했습니다."


def run(control, *words, fail=None):
    result = subprocess.run(
        [control, *map(str, words)], text=True, capture_output=True, check=False
    )
    if fail is not None:
        assert result.returncode != 0 and fail in result.stderr, (
            words,
            result.stdout,
            result.stderr,
        )
    else:
        assert result.returncode == 0, (words, result.stdout, result.stderr)
    return result.stdout


def providers_ready():
    rows = api("/api/state")["providers"]
    return len(rows) == 2 and all(
        row["lifecycle"] == "running"
        and all(row["health"].values())
        and "demo/demo" in (row.get("models") or [])
        for row in rows
    )


def running_release(role):
    if role == "daemon":
        pid = api("/ipc")["pid"]
    else:
        pid = json.loads((ROOT / "gateway.pid").read_text())["pid"]
    executable = Path(f"/proc/{pid}/exe").resolve()
    assert executable.parent.parent == ROOT / "releases", executable
    return executable.parent.name


def served_index():
    connection = gateway()
    try:
        connection.request("GET", "/")
        response = connection.getresponse()
        assert response.status == 200
        return response.read()
    finally:
        connection.close()


def gateway_status(path):
    connection = gateway()
    try:
        connection.request("GET", path, headers={"Cookie": gateway_cookie()})
        response = connection.getresponse()
        response.read()
        return response.status
    finally:
        connection.close()


def texts(path):
    return json.dumps(gateway_json(path)["messages"], ensure_ascii=False, sort_keys=True)


def prompt(path, text):
    seen = texts(path).count(REPLY)
    # With a receipt ID, as the web client sends it: that is the prompt that
    # records a checkpoint of the working tree.
    api(path + "/prompt", {"text": text, "requestId": uuid.uuid4().hex})
    wait_until(
        lambda: texts(path).count(REPLY) > seen,
        timeout=40,
        message=f"No reply to {text!r}",
    )


def registry():
    with contextlib.closing(
        sqlite3.connect((ROOT / "projects.sqlite").as_uri() + "?mode=ro", uri=True)
    ) as conn:
        return (
            conn.execute("PRAGMA user_version").fetchone()[0],
            conn.execute("SELECT id, directory FROM workspaces ORDER BY id").fetchall(),
        )


def status(control):
    # A notice about an interrupted switch may follow the JSON document.
    return json.JSONDecoder().raw_decode(run(control, "release", "status"))[0]


def supervise(control):
    log = (ROOT / "supervisor.log").open("ab")
    try:
        return subprocess.Popen(
            [control, "supervise"], stdin=subprocess.DEVNULL, stdout=log, stderr=log, start_new_session=True
        )
    finally:
        log.close()


def end(supervisor):
    if supervisor and supervisor.poll() is None:
        supervisor.terminate()
        supervisor.wait(timeout=30)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("previous", type=Path, help="unpacked published bundle")
    parser.add_argument("candidate", type=Path, help="unpacked candidate bundle")
    parser.add_argument("--runtimes", required=True, type=Path)
    args = parser.parse_args()
    assert ISOLATED and os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") == "1"
    assert not ROOT.exists() or not list(ROOT.iterdir()), "Supply a fresh isolated root"
    previous = args.previous.resolve(strict=True)
    candidate = args.candidate.resolve(strict=True)
    old_control, new_control = previous / "scripts/dev", candidate / "scripts/dev"
    old = verify(previous / "app")["version"]
    new = verify(candidate / "app")["version"]
    assert old != new, "The candidate must carry a different version label"

    run(
        old_control,
        "release",
        "install",
        previous / "app",
        "--providers",
        "dual-v2",
        "--runtimes",
        args.runtimes.resolve(strict=True),
    )
    supervisor = None
    try:
        run(old_control, "start")
        wait_until(
            providers_ready, timeout=75, message="Pinned Providers did not become ready"
        )
        assert running_release("daemon") == old and running_release("gateway") == old
        old_index = served_index()

        directory = ROOT / "test-workspaces" / "upgrade"
        directory.mkdir(parents=True)
        (directory / "note.txt").write_text("written before the upgrade\n")
        git = ["git", "-C", directory, "-c", "core.hooksPath=/dev/null"]
        subprocess.run([*git, "init", "-q"], check=True)
        subprocess.run([*git, "add", "note.txt"], check=True)
        subprocess.run(
            [
                *git,
                "-c",
                "user.name=Upgrade fixture",
                "-c",
                "user.email=upgrade@example.invalid",
                "commit",
                "-qm",
                "Upgrade fixture",
            ],
            check=True,
        )
        project = api("/api/projects", {"directory": str(directory)})
        workspace = project["workspaces"][0]["id"]
        paths = {}
        for provider in api("/api/state")["providers"]:
            row = api(
                "/api/sessions",
                {
                    "provider": provider["id"],
                    "project": project["id"],
                    "workspace": workspace,
                    "agent": "build",
                    "model": "demo/demo",
                    "title": "Upgrade " + provider["version"],
                },
            )
            path = "/api/sessions/" + quote(row["key"], safe="")
            prompt(path, "Recorded by the published release.")
            paths[row["key"]] = path
        assert len(paths) == 2
        before = {key: texts(path) for key, path in paths.items()}
        recorded = {
            key: [row["id"] for row in api(path + "/checkpoints")["checkpoints"]]
            for key, path in paths.items()
        }
        assert all(len(rows) == 1 for rows in recorded.values()), recorded
        left_by_previous = registry()

        # The documented operator steps, from the candidate bundle.
        wait_until(
            lambda: api("/ipc/update-readiness")["ready"],
            timeout=60,
            message="The published release never became idle",
        )
        run(new_control, "check-idle")
        run(new_control, "release", "stage", candidate / "app")
        run(new_control, "release", "activate", "daemon", new)
        assert running_release("daemon") == new and running_release("gateway") == old
        wait_until(providers_ready, timeout=75, message="Providers lost by the Daemon update")
        # The published Gateway and web client keep working on the new Daemon.
        assert served_index() == old_index
        assert {key: texts(path) for key, path in paths.items()} == before
        run(new_control, "release", "activate", "gateway", new)
        assert running_release("gateway") == new
        assert served_index() == (candidate / "app/web/index.html").read_bytes()
        # texts() reuses the browser session paired with the published Gateway.
        assert {key: texts(path) for key, path in paths.items()} == before

        # The published release recorded no start, so a supervisor of the
        # candidate stands by. Writing the unit records what runs now, and
        # the unit's copy of the scripts supervises from then on.
        assert not (ROOT / "run-intent.json").exists()
        supervisor = supervise(new_control)
        report = supervisor_rounds()
        assert "recorded" in report.get("standingBy", ""), report
        end(supervisor)
        unit = run(new_control, "supervisor-unit")
        assert f'"{ROOT}/control/scripts/dev" supervise' in unit, unit
        intent = json.loads((ROOT / "run-intent.json").read_text())
        assert intent["daemon"] == intent["gateway"] == "running", intent
        supervisor = supervise(ROOT / "control/scripts/dev")
        report = supervisor_rounds()
        assert report["roles"] == {"daemon": "running", "gateway": "running"} and "standingBy" not in report, report

        def inspect():
            state = api("/api/state")
            assert [row["id"] for row in state["projects"] if row["id"] == project["id"]]
            listed = {row["key"] for row in state["sessions"]}
            assert set(paths) <= listed, (sorted(paths), sorted(listed))
            for path in paths.values():
                assert gateway_status(path + "/checkpoints") == 200, path
            assert registry()[1] == left_by_previous[1]

        inspect()
        report = status(new_control)
        assert all(
            report[role]["current"] == new
            and report[role]["previous"] == old
            and report[role]["rollbackAvailable"] is True
            and "rollbackBlocked" not in report[role]
            for role in ("daemon", "gateway")
        ), report

        # Nothing was recorded since the switch, so both roles can go back.
        run(new_control, "release", "rollback", "gateway")
        run(new_control, "release", "rollback", "daemon")
        assert running_release("daemon") == old and running_release("gateway") == old
        wait_until(providers_ready, timeout=75, message="Providers lost by the rollback")
        # The published release's stop records nothing. The supervisor leaves
        # a release it cannot follow alone instead of undoing that stop.
        stopped = json.loads((ROOT / "gateway.pid").read_text())["pid"]
        run(old_control, "stop")
        report = supervisor_rounds()
        assert "not supervised" in report["roles"]["gateway"], report
        assert not Path(f"/proc/{stopped}").exists()
        assert json.loads((ROOT / "gateway.pid").read_text())["pid"] == stopped, "The supervisor started a Gateway"
        run(old_control, "start")
        assert running_release("gateway") == old
        assert served_index() == old_index
        assert {key: texts(path) for key, path in paths.items()} == before
        assert registry() == left_by_previous

        run(new_control, "release", "activate", "daemon", new)
        run(new_control, "release", "activate", "gateway", new)
        assert running_release("daemon") == new and running_release("gateway") == new
        wait_until(providers_ready, timeout=75, message="Providers lost by reactivation")
        report = supervisor_rounds()
        assert report["roles"] == {"daemon": "running", "gateway": "running"} and "standingBy" not in report, report
        # The copy the unit runs starts a Gateway that was killed.
        killed = json.loads((ROOT / "gateway.pid").read_text())
        fields = Path(f"/proc/{killed['pid']}/stat").read_text().rsplit(")", 1)[1].split()
        assert fields[19] == killed["start"] and os.path.samefile(f"/proc/{killed['pid']}/exe", killed["exe"])
        os.kill(killed["pid"], signal.SIGKILL)

        def replaced():
            record = json.loads((ROOT / "gateway.pid").read_text())
            return record["pid"] != killed["pid"] and Path(f"/proc/{record['pid']}").exists()

        wait_until(replaced, timeout=60, message="The supervisor did not start the killed Gateway again")

        def serving():
            # The record is written before the Gateway listens.
            try:
                return served_index() == (candidate / "app/web/index.html").read_bytes()
            except (OSError, AssertionError):
                return False

        wait_until(serving, timeout=60, message="The restarted Gateway does not serve the candidate")
        assert running_release("gateway") == new
        report = supervisor_rounds()
        assert report["roles"]["gateway"] in ("running", "restarted"), report
        inspect()
        for key, path in paths.items():
            prompt(path, "Recorded by the candidate.")
            assert before[key] != texts(path)
        inspect()
        assert (directory / "note.txt").read_text() == "written before the upgrade\n"
        # Work recorded by the candidate must not be discarded by a restore.
        wait_until(
            lambda: api("/ipc/update-readiness")["ready"],
            timeout=60,
            message="The candidate never became idle",
        )
        run(new_control, "release", "rollback", "daemon", fail="Newer activity")
        assert running_release("daemon") == new
        report = status(new_control)
        assert report["daemon"]["rollbackAvailable"] is False
        assert "Newer activity" in report["daemon"]["rollbackBlocked"], report
        assert report["gateway"]["rollbackAvailable"] is True
        # Three Daemon switches left three registry copies; none was needed
        # beyond the one the current rollback receipt names.
        receipt = json.loads((ROOT / "release-daemon.json").read_text())["rollback"]
        copies = sorted(item.name for item in (ROOT / "release-backups").iterdir())
        assert receipt["backup"] in copies and len(copies) <= KEPT_BACKUPS + 1, copies

        # A path the published release registered is unregistered and
        # registered again. It gets new Project and Workspace IDs; the
        # checkpoints the published release recorded stay listed and restorable.
        wait_until(
            lambda: api("/ipc/update-readiness")["ready"],
            timeout=60,
            message="The candidate never became idle",
        )
        api("/api/projects/" + quote(project["id"], safe=""), method="DELETE")
        again = api("/api/projects", {"directory": str(directory)})
        assert again["id"] != project["id"], again["id"]
        wait_until(
            lambda: {
                row["key"]
                for row in api("/api/state")["sessions"]
                if row["project"] == again["id"]
            }
            >= set(paths),
            timeout=60,
            message="Sessions did not come back with the re-registered path",
        )
        note = directory / "note.txt"
        for key, path in paths.items():
            listed = [row["id"] for row in api(path + "/checkpoints")["checkpoints"]]
            assert recorded[key][0] in listed and len(listed) == 2, (recorded[key], listed)
            note.write_text("changed by hand after the upgrade\n")
            restored = api(path + f"/checkpoints/{recorded[key][0]}/restore", {})
            assert restored["ok"] and restored["undo"], restored
            assert note.read_text() == "written before the upgrade\n"
            assert api(path + f"/checkpoints/{restored['undo']}/restore", {})["ok"]
            assert note.read_text() == "changed by hand after the upgrade\n"
            note.write_text("written before the upgrade\n")
        print(
            f"{old} -> {new}: sessions, timelines and checkpoints of the published "
            "release survived activation, rollback, reactivation and a "
            "re-registration of their path. A supervisor stood by until its unit "
            "recorded what runs, and left the published release alone after the rollback.",
            flush=True,
        )
    finally:
        end(supervisor)
        if (ROOT / "release-transaction.json").exists():
            subprocess.run([new_control, "release", "recover"], check=False)
        subprocess.run([new_control, "stop-all"], check=True)


if __name__ == "__main__":
    main()
