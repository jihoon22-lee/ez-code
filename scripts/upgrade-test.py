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
import base64
import contextlib
import http.server
import json
import os
import secrets
import signal
import sqlite3
import subprocess
import threading
import time
import uuid
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import ISOLATED, ROOT, accepted, gateway, gateway_cookie, gateway_json, registered_providers, supervisor_rounds, wait_until, wait_update_ready
from instance import daemon_json as api
from release import KEPT_BACKUPS, control_marker, verify

REPLY = "완료했습니다."
# The test-control model calls ez_surface with the JSON that follows
# (internal/ade/demo.go): the candidate's panels of a Workspace and a Project.
SURFACE = "[ez-code fixture: surface] "
PANEL = {
    "scope": "workspace",
    "slot": "upgrade-checks",
    "kind": "panel",
    "title": "Upgrade checks",
    "blocks": [{"kind": "checklist", "label": "Checks", "items": [{"label": "Candidate active", "done": True}]}],
    "actions": [{"id": "rerun", "label": "Re-run checks"}],
    "fallback": "The candidate is active.",
}
FORM = {
    "scope": "project",
    "slot": "upgrade-approve",
    "kind": "form",
    "title": "Keep the candidate",
    "fields": [{"id": "decision", "label": "Decision", "type": "radio", "options": ["keep", "revert"]}],
    "fallback": "Answer in the local app.",
}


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


def gateway_get(path):
    """Status, Cache-Control and body of a GET through the Gateway, as a paired browser sends it."""
    connection = gateway()
    try:
        connection.request("GET", path, headers={"Cookie": gateway_cookie()})
        response = connection.getresponse()
        return response.status, response.getheader("Cache-Control") or "", response.read()
    finally:
        connection.close()


def gateway_post(path, body):
    """A change a browser makes: through the Gateway, with its session and its origin."""
    connection = gateway()
    try:
        connection.request(
            "POST",
            path,
            json.dumps(body),
            {"Content-Type": "application/json", "Cookie": gateway_cookie(), "Origin": f"http://127.0.0.1:{connection.port}"},
        )
        response = connection.getresponse()
        return response.status, response.read()
    finally:
        connection.close()


def ended_terminal(workspace, script):
    """The path and epoch of a terminal of the workspace that ran script and ended."""
    base = f"/api/workspaces/{quote(workspace, safe='')}/terminals"
    term = api(base, {"cols": 80, "rows": 24})
    path = base + "/" + term["id"]
    api(path + "/input", {"epoch": term["epoch"], "data": base64.b64encode(script.encode()).decode()})
    wait_until(
        lambda: any(row["id"] == term["id"] and row["status"] == "exited" for row in api(base)["items"]),
        timeout=30,
        message="The terminal did not end",
    )
    return path, term["epoch"]


def terminal_events(path, epoch):
    """The events of an ended terminal's stream through the Gateway, asked
    for as every published web client asks: without frames=1 or a cursor."""
    connection = gateway()
    try:
        connection.request("GET", path + "/events?" + urlencode({"epoch": epoch}), headers={"Cookie": gateway_cookie()})
        with connection.getresponse() as response:
            assert response.status == 200, response.status
            events, frame = [], {}
            for raw in response:
                line = raw.decode().rstrip("\r\n")
                if line and not line.startswith(":"):
                    key, value = line.split(":", 1)
                    frame[key] = value.lstrip(" ")
                if line or not frame:
                    continue
                events.append((frame.get("event"), json.loads(frame["data"])))
                if events[-1][0] == "status" and events[-1][1].get("exitCode") is not None:
                    return events
                frame = {}
            raise AssertionError("The terminal stream ended without an exit status")
    finally:
        connection.close()


def panels(project):
    return {row["slot"]: row for row in api("/api/projects/" + quote(project, safe="") + "/surfaces")["surfaces"]}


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


class Collector:
    """A local OTLP/HTTP receiver that records the IDs of the response (chat)
    spans it was sent: one per ledger row, as usage_export records them.
    Turn and tool spans are checked by usage-test.py."""

    def __init__(self):
        self.ids = []
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)))
                outer.ids += [
                    span["spanId"]
                    for resource in body["resourceSpans"]
                    for scope in resource["scopeSpans"]
                    for span in scope["spans"]
                    if span["name"].startswith("chat ")
                ]
                self.send_response(200)
                self.send_header("Content-Length", "2")
                self.end_headers()
                self.wfile.write(b"{}")

            def log_message(self, *args):
                pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def stop(self):
        self.server.shutdown()
        self.server.server_close()


class PushReceiver:
    """A local push service that records what the Daemon sends it. It does not
    decrypt; the push suite checks the content (scripts/push-test.py)."""

    def __init__(self):
        self.got = []
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                self.rfile.read(int(self.headers.get("Content-Length") or 0))
                outer.got.append(
                    {
                        "path": self.path,
                        "encoding": self.headers.get("Content-Encoding"),
                        "authorization": self.headers.get("Authorization") or "",
                    }
                )
                self.send_response(201)
                self.send_header("Content-Length", "0")
                self.end_headers()

            def log_message(self, *args):
                pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def stop(self):
        self.server.shutdown()
        self.server.server_close()


# A browser's subscription keys: RFC 8291 Appendix A's user agent key and
# authentication secret (any valid P-256 point and 16 bytes would do).
PUSH_KEYS = {
    "p256dh": "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
    "auth": "BTBZMqHH6r4Tts7J_aSIgg",
}


def served(path, headers=None):
    """Status and Content-Type of a Gateway path, without a session cookie."""
    connection = gateway()
    try:
        connection.request("GET", path, headers=headers or {})
        response = connection.getresponse()
        response.read()
        return response.status, response.getheader("Content-Type") or ""
    finally:
        connection.close()


def ledger(query):
    with contextlib.closing(
        sqlite3.connect((ROOT / "projects.sqlite").as_uri() + "?mode=ro", uri=True)
    ) as conn:
        return conn.execute(query).fetchall()


def listed_sessions():
    return {row["key"] for row in api("/api/state")["sessions"]}


def exported():
    return api("/api/diagnostics")["telemetry"]["pending"] == 0


def registry():
    with contextlib.closing(
        sqlite3.connect((ROOT / "projects.sqlite").as_uri() + "?mode=ro", uri=True)
    ) as conn:
        return (
            conn.execute("PRAGMA user_version").fetchone()[0],
            conn.execute("SELECT id, directory FROM workspaces ORDER BY id").fetchall(),
        )


def project_columns():
    with contextlib.closing(
        sqlite3.connect((ROOT / "projects.sqlite").as_uri() + "?mode=ro", uri=True)
    ) as conn:
        return [row[1] for row in conn.execute("PRAGMA table_info(projects)")]


def treated(provider):
    """The pinned version a Provider's registration says it is treated as."""
    return next(row for row in registered_providers() if row["id"] == provider).get("treatAs")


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
    # A control program verifies the release a role runs from, and the copy
    # the supervisor unit runs is the published one until the unit is written
    # again. So the published control program has to accept the candidate's
    # manifest, whatever the candidate pins beyond what it knows.
    checked = subprocess.run(
        [
            "python3",
            "-c",
            "import sys; from pathlib import Path; sys.path.insert(0, sys.argv[1]); "
            "import release; release.verify(Path(sys.argv[2]))",
            previous / "scripts",
            candidate / "app",
        ],
        text=True,
        capture_output=True,
        check=False,
    )
    assert checked.returncode == 0, ("The published control program refuses the candidate", checked.stderr)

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
        # What the published release already does decides what the candidate
        # can be seen to add, and what the published release is seen to leave
        # alone. Its Daemon says which features it has; its start has or has
        # not recorded what the operator wants running.
        announced = set(api("/ipc")["features"])
        exports, notifies, answers_agents, asks = (
            name in announced for name in ("telemetry-otlp-v1", "push-v1", "a2a-v1", "project-trust-v1")
        )
        records_intent = (ROOT / "run-intent.json").exists()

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
        # A published release that asks about the repository's own OpenCode
        # config is answered; one from before the question registers as it did.
        project = api("/api/projects", accepted({"directory": str(directory)}))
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
        wait_update_ready(60, "The published release never became idle")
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

        supervisor = supervise(new_control)
        report = supervisor_rounds()
        if records_intent:
            # The published release recorded its start, and a supervisor of
            # the candidate goes by that record at once.
            assert report["roles"] == {"daemon": "running", "gateway": "running"} and "standingBy" not in report, report
        else:
            # The published release recorded no start, so a supervisor of the
            # candidate stands by.
            assert not (ROOT / "run-intent.json").exists()
            assert "recorded" in report.get("standingBy", ""), report
        end(supervisor)
        # Writing the unit records what runs now where nothing was recorded,
        # and the unit's copy of the scripts supervises from then on.
        unit = run(new_control, "supervisor-unit")
        assert f'"{ROOT}/control/scripts/dev" supervise' in unit, unit
        intent = json.loads((ROOT / "run-intent.json").read_text())
        assert intent["daemon"] == intent["gateway"] == "running", intent
        # The copy says which program it is and that it is complete.
        copied = control_marker(ROOT / "control")
        assert copied and copied["version"] == new, copied
        supervisor = supervise(ROOT / "control/scripts/dev")
        report = supervisor_rounds()
        assert report["roles"] == {"daemon": "running", "gateway": "running"} and "standingBy" not in report, report

        def inspect():
            state = api("/api/state")
            kept = [row for row in state["projects"] if row["id"] == project["id"]]
            # A Project the published release registered was answered there,
            # or was in use before the question existed: either way it is not
            # asked about after the update.
            assert kept and kept[0]["configTrusted"] is True, kept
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
        # The candidate's program rolled back; the copy stays the candidate's
        # (a newer program supervising the published release), and both
        # releases are still there to switch to.
        assert control_marker(ROOT / "control") == copied
        assert sorted(item.name for item in (ROOT / "releases").iterdir()) == sorted([old, new])
        # A page of the candidate left open finds no history route on a
        # published Daemon that does not announce one.
        terminals = f"/api/workspaces/{quote(workspace, safe='')}/terminals"
        term = api(terminals, {"cols": 80, "rows": 24})
        code, _, _ = gateway_get(terminals + "/" + term["id"] + "/history?" + urlencode({"epoch": term["epoch"]}))
        assert code == (200 if "terminal-history-v1" in announced else 404), code
        api(terminals + "/" + term["id"] + "?" + urlencode({"epoch": term["epoch"]}), method="DELETE")
        wait_until(lambda: api(terminals)["items"] == [], timeout=30, message="The terminal did not close")
        # A published release that records what the operator wants is
        # supervised, and its stop is respected. One whose stop records
        # nothing is a release the supervisor cannot follow: it leaves that
        # release alone instead of undoing the stop.
        stopped = json.loads((ROOT / "gateway.pid").read_text())["pid"]
        run(old_control, "stop")
        report = supervisor_rounds()
        if records_intent:
            assert report["roles"]["gateway"] == "stopped by the operator", report
        else:
            assert "not supervised" in report["roles"]["gateway"], report
        assert not Path(f"/proc/{stopped}").exists()
        assert json.loads((ROOT / "gateway.pid").read_text())["pid"] == stopped, "The supervisor started a Gateway"
        run(old_control, "start")
        assert running_release("gateway") == old
        assert served_index() == old_index
        assert {key: texts(path) for key, path in paths.items()} == before
        assert registry() == left_by_previous
        # The rollback put back the registry as the published release left
        # it. A release from before the question has no column, so the
        # candidate's went with it, and a folder that release registers now is,
        # to the next update, one more Project from before the question: that
        # release asked its Provider about the folder as soon as it was
        # registered, so there is nothing left to withhold, and the update
        # does not ask about it. A release that asks keeps its column, and a
        # folder registered there without an answer stays unanswered.
        assert ("config_trusted" in project_columns()) == asks
        during = ROOT / "test-workspaces" / "registered-in-rollback"
        during.mkdir(parents=True)
        during_project = api("/api/projects", {"directory": str(during)})

        run(new_control, "release", "activate", "daemon", new)
        run(new_control, "release", "activate", "gateway", new)
        assert running_release("daemon") == new and running_release("gateway") == new
        wait_until(providers_ready, timeout=75, message="Providers lost by reactivation")
        came_back = next(row for row in api("/api/state")["projects"] if row["id"] == during_project["id"])
        assert came_back["configTrusted"] is (not asks), came_back
        # It is left again, so that what follows compares the same registry.
        wait_update_ready(60, "The candidate never became idle")
        api("/api/projects/" + quote(during_project["id"], safe=""), method="DELETE")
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
        wait_update_ready(60, "The candidate never became idle")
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
        wait_update_ready(60, "The candidate never became idle")
        api("/api/projects/" + quote(project["id"], safe=""), method="DELETE")
        again = api("/api/projects", accepted({"directory": str(directory)}))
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
        # What only the candidate writes stays when the published release is
        # activated again (no restore): the ledger column and export records
        # in the registry, the collector settings, a log the candidate set
        # aside and a diagnostics bundle. The published release keeps working
        # on it, and the candidate takes it up again without sending twice.
        collector = Collector()
        authorization = "Bearer upgrade-" + secrets.token_hex(8)
        endpoint = f"http://127.0.0.1:{collector.port}"
        api(
            "/api/telemetry",
            {"enabled": True, "endpoint": endpoint, "headers": [{"name": "Authorization", "value": authorization}]},
            method="PUT",
        )
        by_candidate = {}
        for key, path in paths.items():
            prompt(path, "Exported by the candidate.")
            turn = [row["id"] for row in api(path + "/checkpoints")["checkpoints"] if row["label"] == "Exported by the candidate."]
            assert len(turn) == 1, (key, turn)
            by_candidate[key] = turn[0]
        wait_until(
            lambda: len(collector.ids) >= len(paths) and exported(),
            timeout=60,
            message="The candidate did not export its usage",
        )
        sent = len(collector.ids)
        assert ledger("SELECT count(*) FROM usage_export")[0][0] == sent, sent
        assert ledger("SELECT count(*) FROM usage_ledger WHERE parent_message <> ''")[0][0] >= len(paths)
        daemon_pid = json.loads((ROOT / "daemon.pid").read_text())["pid"]
        with open(ROOT / "daemon.log", "ab") as log:
            log.write(b"filler written by upgrade-test.py\n" * (16 * 1024 * 1024 // 34 + 1))
        wait_until(
            lambda: (ROOT / "daemon.log.1").exists()
            and os.stat(f"/proc/{daemon_pid}/fd/2").st_ino == os.stat(ROOT / "daemon.log").st_ino,
            timeout=30,
            message="The Daemon did not set its large log aside",
        )
        for fd in (1, 2):
            assert os.readlink(f"/proc/{daemon_pid}/fd/{fd}") == str(ROOT / "daemon.log"), fd
        assert (ROOT / "daemon.log").stat().st_size < 1024 * 1024
        run(new_control, "diagnose")
        bundles = list((ROOT / "diagnostics").iterdir())
        assert len(bundles) == 1 and bundles[0].name.endswith(".tar.gz"), bundles
        # Browser notifications: the candidate's signing key, a registered
        # browser, and the files a browser needs at the root of the site.
        pushes = PushReceiver()
        assert api("/api/push")["publicKey"] == "" and not (ROOT / "push.json").exists()
        api("/api/push/key", {})
        device = api(
            "/api/push/devices",
            {
                "endpoint": f"http://127.0.0.1:{pushes.port}/push/upgrade",
                "keys": PUSH_KEYS,
                "label": "upgrade",
                "events": ["attention", "completed", "failed"],
            },
            method="PUT",
        )
        api(f"/api/push/devices/{device['id']}/test", {})
        wait_until(lambda: len(pushes.got) == 1, timeout=30, message="The candidate sent no test notification")
        for path, kind in (
            ("/sw.js", "text/javascript"),
            ("/manifest.webmanifest", "application/manifest+json"),
            ("/icon-192.png", "image/png"),
            ("/icon-512.png", "image/png"),
            ("/apple-touch-icon.png", "image/png"),
        ):
            code, content_type = served(path)
            assert code == 200 and content_type.startswith(kind), (path, code, content_type)
        assert b'rel="manifest"' in served_index()
        # The export's second stage has recorded the turns it sent, in a
        # table the published release has never seen.
        wait_until(
            lambda: ledger("SELECT count(*) FROM usage_turn_export")[0][0] >= 1,
            timeout=90,
            message="The candidate recorded no exported turn",
        )
        # A scheduled prompt twelve hours ahead: it comes due under neither
        # release, and the published release must leave its row as it is.
        far = (int(time.time() // 60) + api("/api/schedules")["offset"] + 12 * 60) % (24 * 60)
        planned = api(
            "/api/schedules",
            {
                "project": again["id"],
                "workspace": again["workspaces"][0]["id"],
                "session": next(iter(paths)),
                "text": "Scheduled by the candidate.",
                "repeat": "daily",
                "minute": far,
            },
        )
        assert planned["enabled"] and planned["next"] > 0, planned
        # The read-only A2A endpoint, turned on for this Project: the token's
        # row is in a table the published release has never seen.
        shown = run(new_control, "a2a", "enable", again["id"])
        token = dict(line.split(": ", 1) for line in shown.splitlines() if ": " in line)["token"]
        card = "/a2a/" + quote(again["id"], safe="") + "/.well-known/agent-card.json"
        bearer = {"Authorization": "Bearer " + token}
        assert served(card, bearer) == (200, "application/json"), served(card, bearer)
        assert served(card)[0] == 401
        # A registration field the published release may not know: which
        # pinned version an operator said a Provider is to be treated as.
        named = sorted(row["id"] for row in api("/api/state")["providers"])[0]
        api("/api/providers/" + quote(named, safe=""), {"treatAs": "2.4.3"}, method="PATCH")
        assert treated(named) == "2.4.3"
        rows = ledger("SELECT count(*) FROM usage_ledger")[0][0]
        wait_update_ready(60, "The candidate never became idle")
        run(new_control, "release", "activate", "gateway", old)
        # The published Gateway in front of the candidate's Daemon (here, as
        # opening a terminal counts as activity that would hold back the
        # rollbacks above). A terminal printed more than the 256 KiB the
        # published release keeps: its web client, which does not ask for
        # frames, reads what that release sent it (a gap, then the last
        # 256 KiB), and the history route reaches the bytes before.
        assert "terminal-history-v1" in api("/ipc")["features"]
        path, epoch = ended_terminal(again["workspaces"][0]["id"], "echo OLDER-OUTPUT; head -c 300000 /dev/zero | tr '\\0' x; exit 7\n")
        events = terminal_events(path, epoch)
        output = b"".join(base64.b64decode(data["data"]) for name, data in events if name == "output")
        assert events[0][0] == "gap" and len(output) == 256 * 1024, (events[0], len(output))
        assert b"OLDER-OUTPUT" not in output
        code, cache, body = gateway_get(path + "/history?" + urlencode({"epoch": epoch}))
        assert code == 200 and "no-store" in [part.strip() for part in cache.split(",")], (code, cache, body[:200])
        page = json.loads(body)
        older = base64.b64decode(page["data"])
        assert page["start"] == page["oldest"] == 0 and len(older) == page["end"] > len(output), page["end"]
        assert b"OLDER-OUTPUT" in older and older.endswith(output)
        api(path + "?" + urlencode({"epoch": epoch}), method="DELETE")
        run(new_control, "release", "activate", "daemon", old)
        assert running_release("daemon") == old and running_release("gateway") == old
        wait_until(providers_ready, timeout=75, message="Providers lost by activating the published release")
        # Here nothing was put back: the published release runs on the
        # registry the candidate opened, and the column is still there. A
        # folder it registers without an answer gets a row the candidate reads
        # as not answered when it is activated again.
        assert "config_trusted" in project_columns()
        unasked = ROOT / "test-workspaces" / "registered-by-published"
        unasked.mkdir(parents=True)
        unasked_project = api("/api/projects", {"directory": str(unasked)})
        # The published release started that Provider from a row with a field
        # it does not read, and left the row as it was.
        assert treated(named) == "2.4.3", "the published release rewrote the Provider registration"
        assert "parent_message" in [row[1] for row in ledger("PRAGMA table_info(usage_ledger)")]
        # The published release lists and restores a checkpoint the candidate
        # recorded: where the candidate keeps it is where the published
        # release looks.
        for key, path in paths.items():
            listed = {row["id"]: row for row in api(path + "/checkpoints")["checkpoints"]}
            assert by_candidate[key] in listed and not listed[by_candidate[key]].get("unavailable"), (key, listed)
            note.write_text("changed by hand under the published release\n")
            restored = api(path + f"/checkpoints/{by_candidate[key]}/restore", {})
            assert restored["ok"] and restored["undo"], restored
            assert note.read_text() == "written before the upgrade\n"
            assert api(path + f"/checkpoints/{restored['undo']}/restore", {})["ok"]
            assert note.read_text() == "changed by hand under the published release\n"
            note.write_text("written before the upgrade\n")
        for path in paths.values():
            prompt(path, "Recorded by the published release on the candidate's data.")
        wait_until(
            lambda: ledger("SELECT count(*) FROM usage_ledger")[0][0] == rows + len(paths),
            timeout=40,
            message="The published release did not record usage in the candidate's table",
        )
        assert listed_sessions() >= set(paths)
        assert (ROOT / "telemetry.json").exists() and (ROOT / "daemon.log.1").exists() and bundles[0].exists()
        if exports:
            # It exports what it records itself, to the collector the
            # candidate was given.
            wait_until(
                lambda: len(collector.ids) == sent + len(paths),
                timeout=60,
                message="The published release did not export what it recorded",
            )
        else:
            assert len(collector.ids) == sent, "the published release sent usage"
        # The published release opens its own page on the candidate's data.
        assert served_index() == old_index
        assert ledger("SELECT count(*) FROM push_devices")[0][0] == 1 and (ROOT / "push.json").exists()
        if notifies:
            # It notifies the browser the candidate registered, with the
            # candidate's key, of the runs it finished.
            assert served("/sw.js")[0] == 200
            wait_until(
                lambda: len(pushes.got) == 1 + len(paths),
                timeout=30,
                message="The published release did not notify the registered browser",
            )
        else:
            # It has no service worker to offer (a browser keeps the one it
            # has, which handles only push and notificationclick) and sends
            # nothing.
            assert served("/sw.js")[0] == 404
            assert len(pushes.got) == 1, "the published release sent a notification"
        notified = len(pushes.got)
        kept = ledger("SELECT id, next, last_at FROM prompt_schedules")
        assert kept == [(planned["id"], planned["next"], 0)], kept
        if answers_agents:
            # The token the candidate issued opens the same Project there.
            assert served(card, bearer) == (200, "application/json"), served(card, bearer)
        else:
            # The published release has no A2A route: the token opens nothing
            # there.
            assert not served(card, bearer)[1].startswith("application/json"), served(card, bearer)
        # Either way its row is left alone.
        assert ledger("SELECT project FROM a2a_tokens") == [(again["id"],)]
        wait_update_ready(60, "The published release never became idle")
        run(new_control, "release", "activate", "daemon", new)
        run(new_control, "release", "activate", "gateway", new)
        assert running_release("daemon") == new and running_release("gateway") == new
        wait_until(providers_ready, timeout=75, message="Providers lost by activating the candidate again")
        answers = {row["id"]: row["configTrusted"] for row in api("/api/state")["projects"]}
        assert answers[unasked_project["id"]] is False, answers
        # The answer given to the candidate outlived the published release
        # writing to the same table.
        assert answers[again["id"]] is True, answers
        api("/api/projects/" + quote(unasked_project["id"], safe=""), method="DELETE")
        shown = {row["id"]: row["distribution"] for row in api("/api/state")["providers"]}
        assert shown[named]["treatAs"] == "2.4.3" and treated(named) == "2.4.3", shown
        api("/api/providers/" + quote(named, safe=""), {"treatAs": ""}, method="PATCH")
        assert treated(named) is None
        # The settings were kept; what the published release recorded goes
        # out once (from whichever release exported it), and nothing sent
        # before is sent again.
        wait_until(
            lambda: len(collector.ids) == sent + len(paths) and exported(),
            timeout=60,
            message="The candidate did not export what the published release recorded",
        )
        assert len(set(collector.ids)) == len(collector.ids), "a span was sent twice"
        assert [d["id"] for d in api("/api/push")["devices"]] == [device["id"]]
        api(f"/api/push/devices/{device['id']}/test", {})
        wait_until(
            lambda: len(pushes.got) == notified + 1,
            timeout=30,
            message="The candidate sent no notification after the round trip",
        )
        for request in pushes.got:
            assert request["path"] == "/push/upgrade" and request["encoding"] == "aes128gcm", request
            assert request["authorization"].startswith("vapid t="), request
        pushes.stop()
        # The schedule is as it was made: the published release neither ran
        # nor changed it, and the candidate did not count the time away as a
        # missed run.
        assert api("/api/schedules")["schedules"] == [planned], api("/api/schedules")
        assert served(card, bearer) == (200, "application/json"), "the A2A token did not survive the round trip"
        run(new_control, "a2a", "disable", again["id"])
        assert served(card, bearer)[0] == 401 and ledger("SELECT count(*) FROM a2a_tokens")[0][0] == 0
        api("/api/schedules/" + planned["id"], method="DELETE")
        assert ledger("SELECT count(*) FROM prompt_schedules")[0][0] == 0
        api(
            "/api/telemetry",
            {"enabled": False, "endpoint": endpoint, "headers": [{"name": "Authorization"}]},
            method="PUT",
        )
        collector.stop()

        # The candidate's panels of a Workspace and a Project (see
        # internal/ade/scoped_surface.go). The agent of one session puts a
        # button on its Workspace's panel. Nothing is notified of the turns
        # from here on: the receiver is gone.
        api(f"/api/push/devices/{device['id']}", method="DELETE")
        writer, asker = paths
        prompt(paths[writer], SURFACE + json.dumps(PANEL))
        written = panels(again["id"])
        assert [(row["revision"], row["session"], row["actions"]) for row in written.values()] == [
            (1, writer, PANEL["actions"])
        ], written
        # A rollback replaces the Gateway first, so the published web meets
        # the candidate's Daemon. A form the agent put in the Project's panel
        # waits in its writer's timeline, where that web lists it, and is
        # answered through the session's route, as any form is there.
        wait_update_ready(60, "The candidate never became idle")
        run(new_control, "release", "activate", "gateway", old)
        assert running_release("gateway") == old and served_index() == old_index
        seen = texts(paths[asker]).count(REPLY)
        api(paths[asker] + "/prompt", {"text": SURFACE + json.dumps(FORM)})
        waiting = wait_until(
            lambda: [row for row in gateway_json(paths[asker] + "/surfaces")["surfaces"] if row["state"] == "pending"],
            timeout=40,
            message="The panel's form was not listed in its writer's timeline",
        )
        assert [(row["kind"], row["scope"], row["slot"]) for row in waiting] == [("form", "project", FORM["slot"])], waiting
        code, body = gateway_post(
            paths[asker] + "/surfaces/" + quote(waiting[0]["id"], safe="") + "/answer",
            {"action": "submit", "version": waiting[0]["version"], "values": {"decision": "keep"}},
        )
        assert code == 204, (code, body)
        wait_until(
            lambda: texts(paths[asker]).count(REPLY) > seen,
            timeout=40,
            message="The answered form did not return to its call",
        )
        assert panels(again["id"])[FORM["slot"]]["state"] == "retired"
        # The published Daemon leaves the panels as they are, and the
        # candidate takes them up again.
        stored = ledger("SELECT id, version FROM scoped_surfaces ORDER BY id")
        assert len(stored) == 2, stored
        wait_update_ready(60, "The candidate never became idle")
        run(new_control, "release", "activate", "daemon", old)
        assert running_release("daemon") == old
        wait_until(providers_ready, timeout=75, message="Providers lost by activating the published Daemon")
        wait_update_ready(60, "The published release never became idle")
        run(new_control, "release", "activate", "daemon", new)
        run(new_control, "release", "activate", "gateway", new)
        assert running_release("daemon") == new and running_release("gateway") == new
        wait_until(providers_ready, timeout=75, message="Providers lost by activating the candidate again")
        assert ledger("SELECT id, version FROM scoped_surfaces ORDER BY id") == stored
        report = status(new_control)
        assert report["daemon"]["rollbackAvailable"] is True, report
        # Pressing the button is the user's activity: the Daemon's rollback
        # would restore the registry over it, so it is refused from then on.
        button = panels(again["id"])[PANEL["slot"]]
        seen = texts(paths[writer]).count(REPLY)
        code, body = gateway_post(
            "/api/surfaces/" + quote(button["id"], safe="") + "/action",
            {"action": "rerun", "version": button["version"], "request": uuid.uuid4().hex},
        )
        assert code == 200 and json.loads(body)["session"] == writer, (code, body)
        wait_until(
            lambda: "[ez-code surface action]" in texts(paths[writer]) and texts(paths[writer]).count(REPLY) > seen,
            timeout=40,
            message="The button's prompt did not reach the session that wrote the panel",
        )
        wait_update_ready(60, "The candidate never became idle")
        run(new_control, "release", "rollback", "daemon", fail="Newer activity")
        assert running_release("daemon") == new
        report = status(new_control)
        assert report["daemon"]["rollbackAvailable"] is False and "Newer activity" in report["daemon"]["rollbackBlocked"], report
        versions = {row["id"]: row["version"] for row in api("/api/state")["providers"]}
        print(
            f"{new} with {old}'s web: a waiting form of a Project's panel was answered through its writer's "
            f"timeline (OpenCode {versions[asker.split('~')[0]]}); {old}'s Daemon left the panels to the candidate, "
            f"and a press of a panel's button reached its writer (OpenCode {versions[writer.split('~')[0]]}) "
            "and kept the Daemon from rolling back over it",
            flush=True,
        )
        print(
            f"{new} -> {old} -> {new} without a restore: the published release ran on the "
            "candidate's ledger column, export records, settings, set-aside log, "
            "diagnostics bundle, notification devices, scheduled prompt and A2A token, and "
            "restored a checkpoint the candidate recorded; the "
            "candidate sent only what it had not sent, notified the same browser again and "
            "kept the schedule and the token",
            flush=True,
        )
        print(
            f"{old} -> {new}: sessions, timelines and checkpoints of the published "
            "release survived activation, rollback, reactivation and a "
            "re-registration of their path. "
            + (
                "A supervisor went by what the published release recorded, and respected its stop after the rollback."
                if records_intent
                else "A supervisor stood by until its unit recorded what runs, and left the published release alone after the rollback."
            ),
            flush=True,
        )
    finally:
        end(supervisor)
        if (ROOT / "release-transaction.json").exists():
            subprocess.run([new_control, "release", "recover"], check=False)
        subprocess.run([new_control, "stop-all"], check=True)


if __name__ == "__main__":
    main()
