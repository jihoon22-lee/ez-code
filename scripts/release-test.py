#!/usr/bin/env python3
"""Exercise released artifacts against both pinned runtimes in a disposable instance."""

import argparse
import base64
import contextlib
import hashlib
import json
import os
import shlex
import signal
import sqlite3
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import quote

from instance import (
    ISOLATED,
    ROOT,
    accepted,
    gateway,
    gateway_cookie,
    gateway_json,
    identities,
    supervisor_rounds,
    wait_until,
    wait_update_ready,
)
from instance import daemon_json as api
from release import (
    KEPT_BACKUPS,
    PROVIDER_VERSIONS,
    control_digest,
    control_marker,
    digest,
    prune_backups,
    restore,
    rollback_outlook,
    sqlite_copy,
    verify,
    write_control,
)

CONTROL = Path(__file__).with_name("dev")
REPO = Path(__file__).resolve().parents[1]


def command(*words, fail=None):
    result = subprocess.run(
        [CONTROL, "release", *map(str, words)],
        text=True,
        capture_output=True,
        check=False,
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


def ready():
    rows = api("/api/state")["providers"]
    return len(rows) == len(json.loads((ROOT / "providers.json").read_text())) and all(
        row["lifecycle"] == "running"
        and all(row["health"].values())
        and "build" in (row.get("agents") or [])
        and "demo/demo" in (row.get("models") or [])
        for row in rows
    )


class Model(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        payload = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = payload["messages"]
        continuation = any(message["role"] == "tool" for message in messages)
        with self.server.calls_lock:
            self.server.calls += 1
        send_job = "release background fixture" in str(messages) and not continuation
        if send_job:
            tools = {item["function"]["name"] for item in payload.get("tools", [])}
            if "shell" not in tools:
                self.send_error(422, "Pinned shell tool is not available")
                return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()

        def send(delta, finish=None):
            event = {
                "id": "release-fixture",
                "object": "chat.completion.chunk",
                "model": "release-fixture",
                "created": int(time.time()),
                "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
            }
            self.wfile.write(f"data: {json.dumps(event)}\n\n".encode())

        send({"role": "assistant"})
        if "release form fixture" in str(messages) and not continuation:
            question = {
                "questions": [
                    {
                        "header": "Release",
                        "question": "Continue?",
                        "multiple": False,
                        "custom": False,
                        "options": [
                            {"label": "Yes", "description": "Continue fixture"},
                            {"label": "No", "description": "Stop fixture"},
                        ],
                    }
                ]
            }
            send(
                {
                    "tool_calls": [
                        {
                            "index": 0,
                            "id": "call_release_form",
                            "type": "function",
                            "function": {
                                "name": "question",
                                "arguments": json.dumps(question),
                            },
                        }
                    ]
                }
            )
            send({}, "tool_calls")
        elif send_job:
            logfile = shlex.quote(str(ROOT / "release-background-go"))
            send(
                {
                    "tool_calls": [
                        {
                            "index": 0,
                            "id": "call_release_background",
                            "type": "function",
                            "function": {
                                "name": "shell",
                                "arguments": json.dumps(
                                    {
                                        "command": f"while [ ! -f {logfile} ]; do sleep 0.1; done; printf release-job-done",
                                        "background": True,
                                    }
                                ),
                            },
                        }
                    ]
                }
            )
            send({}, "tool_calls")
        else:
            send({"content": "Pinned V2 fixture completed."})
            send({}, "stop")
        self.wfile.write(b"data: [DONE]\n\n")


def configure_model(server):
    path = ROOT / "providers.json"
    providers = json.loads(path.read_text())
    v2 = next(row for row in providers if row["version"].startswith("2.4"))
    profile = Path(v2["profile"])
    assert profile.is_relative_to(ROOT)
    config = {
        "update": "disable",
        "automations": False,
        "share": "disabled",
        "providers": {
            "demo": {
                "name": "Release fixture",
                "package": "@opencode/ai/providers/openai-compatible",
                "settings": {"baseURL": f"http://127.0.0.1:{server.server_port}/v1"},
                "models": {"demo": {}},
            }
        },
        "permissions": [{"action":"question","resource":"*","effect":"allow"},{"action": "shell", "resource": "*", "effect": "allow"}],
    }
    (profile / "config/release-fixture.json").write_text(json.dumps(config))
    v2["nativeConfig"] = "release-fixture.json"
    path.write_text(json.dumps(providers))


def new_session(provider_prefix, project, title):
    p = next(
        row
        for row in api("/api/state")["providers"]
        if row["version"].startswith(provider_prefix)
    )
    row = api(
        "/api/sessions",
        {
            "provider": p["id"],
            "project": project["id"],
            "workspace": project["workspaces"][0]["id"],
            "agent": "build",
            "model": "demo/demo",
            "title": title,
        },
    )
    return "/api/sessions/" + quote(row["key"], safe="")


def active_execution(path, kind, status):
    return next(
        (
            row
            for row in gateway_json(path + "/execution")["items"]
            if row["kind"] == kind and row["status"] == status
        ),
        None,
    )


def confirm_browser_cookie(cookie):
    connection = gateway()
    try:
        connection.request("GET", "/api/state", headers={"Cookie": cookie})
        response = connection.getresponse()
        assert response.status == 200
        response.read()
        connection.request(
            "POST",
            "/api/sessions",
            "{}",
            headers={
                "Cookie": cookie,
                "Content-Type": "application/json",
                "Origin": "https://untrusted.invalid",
            },
        )
        response = connection.getresponse()
        assert response.status == 403
        response.read()
    finally:
        connection.close()


def gateway_version(directory):
    manifest = verify(directory)
    connection = gateway()
    try:
        connection.request("GET", "/")
        response = connection.getresponse()
        assert (
            hashlib.sha256(response.read()).hexdigest()
            == manifest["files"]["web/index.html"]
        )
    finally:
        connection.close()
    pid = json.loads((ROOT / "gateway.pid").read_text())["pid"]
    expected = ROOT / "releases" / manifest["version"] / "ez-code"
    assert Path(f"/proc/{pid}/exe").resolve() == expected
    return pid


def assert_daemon_version(version):
    pid = api("/ipc")["pid"]
    assert Path(f"/proc/{pid}/exe").resolve() == ROOT / "releases" / version / "ez-code"


def sqlite_state():
    with contextlib.closing(sqlite3.connect(ROOT / "projects.sqlite")) as conn:
        return (
            conn.execute("PRAGMA user_version").fetchone()[0],
            conn.execute(
                "SELECT name FROM sqlite_master WHERE name='release_fixture_migration'"
            ).fetchone(),
        )


def terminal_start(workspace):
    path = f"/api/workspaces/{workspace}/terminals"
    term = api(path, {"cols": 80, "rows": 22})
    path += "/" + term["id"]

    def send(text):
        api(
            path + "/input",
            {"epoch": term["epoch"], "data": base64.b64encode(text.encode()).decode()},
        )

    send("echo $$ > release-pty-pid\n")
    return path, send, term


def check_wal_backup():
    with tempfile.TemporaryDirectory(prefix="ez-release-wal-") as directory:
        root = Path(directory)
        source = root / "projects.sqlite"
        snapshot = root / "snapshot.sqlite"
        with contextlib.closing(sqlite3.connect(source)) as writer:
            writer.execute("PRAGMA journal_mode=WAL")
            writer.execute("PRAGMA wal_autocheckpoint=0")
            writer.execute("CREATE TABLE rows (id INTEGER)")
            writer.execute("INSERT INTO rows VALUES(1)")
            writer.commit()
            assert (root / "projects.sqlite-wal").stat().st_size > 0
            writer.execute("INSERT INTO rows VALUES(2)")
            sqlite_copy(source, snapshot)
            with contextlib.closing(sqlite3.connect(snapshot)) as reader:
                assert reader.execute("SELECT id FROM rows").fetchall() == [(1,)]
            writer.commit()
        restore(root, snapshot)
        with contextlib.closing(sqlite3.connect(source)) as reader:
            assert reader.execute("SELECT id FROM rows").fetchall() == [(1,)]


def check_runtime_checksum(artifact):
    with tempfile.TemporaryDirectory(prefix="ez-release-pins-") as directory:
        root = Path(directory)
        pinned = root / "pins" / "opencode-v2.2.5"
        pinned.mkdir(parents=True)
        (pinned / "opencode").write_text("altered executable")
        (pinned / "release.json").write_text(
            json.dumps(
                {
                    "digest": "sha256:" + "a" * 64,
                    "binary": "opencode",
                    "files": {"opencode": "b" * 64},
                }
            )
        )
        target = root / "instance"
        result = subprocess.run(
            [CONTROL, "release", "install", artifact, "--runtimes", pinned.parent],
            text=True,
            capture_output=True,
            check=False,
            env={**os.environ, "EZ_CODE_INSTANCE_ROOT": str(target)},
        )
        assert (
            result.returncode != 0
            and "Native runtime checksum mismatch" in result.stderr
        ), result.stderr
        assert not (target / "release-daemon.json").exists()
        assert not (target / "runtimes" / pinned.name).exists()


def check_backup_retention():
    with tempfile.TemporaryDirectory(prefix="ez-release-backups-") as directory:
        root = Path(directory)
        folder = root / "release-backups"
        folder.mkdir()
        names = [f"{index:032x}.sqlite" for index in range(KEPT_BACKUPS + 4)]
        for age, name in enumerate(names):
            (folder / name).write_bytes(b"registry")
            os.utime(folder / name, ns=(age * 10**9, age * 10**9))
        (folder / "notes.txt").write_text("not a backup")
        referenced = names[0]  # The oldest copy is the one a rollback needs.
        (root / "release-daemon.json").write_text(
            json.dumps(
                {
                    "current": "new",
                    "previous": "old",
                    "rollbackAvailable": True,
                    "rollback": {"backup": referenced, "watermark": 3},
                }
            )
        )
        # An interrupted switch may still need any copy.
        (root / "release-transaction.json").write_text("{}")
        assert prune_backups(root) == []
        (root / "release-transaction.json").unlink()
        removed = prune_backups(root)
        assert sorted(removed) == names[1:4], removed
        assert sorted(item.name for item in folder.iterdir()) == sorted(
            [referenced, *names[4:], "notes.txt"]
        )
        assert prune_backups(root) == []

        # What status reports follows the release directory and the backup.
        selection = json.loads((root / "release-daemon.json").read_text())
        assert "no longer installed" in rollback_outlook(root, "daemon", selection)
        assert "no longer installed" in rollback_outlook(root, "gateway", selection)
        (root / "releases" / "old").mkdir(parents=True)
        assert rollback_outlook(root, "gateway", selection) == ""
        # No Daemon runs yet, and only a Daemon can say what was recorded.
        assert "not running" in rollback_outlook(root, "daemon", selection)
        (folder / referenced).unlink()
        assert "backup" in rollback_outlook(root, "daemon", selection)
        assert rollback_outlook(root, "daemon", {"current": "new", "previous": None}) is None


def check_single_provider(args):
    protocol = args.providers
    version = PROVIDER_VERSIONS[protocol]
    runtime = f"opencode-v{version}"
    if protocol == "v2":
        # Simulate a failed first download, then retry the exact request.
        # No installed or shared runtime is available in this instance.
        install = [CONTROL, "release", "install", args.baseline, "--providers", protocol]
        with tempfile.TemporaryDirectory(prefix="ez-release-offline-") as tools:
            curl = Path(tools) / "curl"
            curl.write_text("#!/bin/sh\nexit 22\n")
            curl.chmod(0o700)
            result = subprocess.run(
                install, env={**os.environ, "PATH": tools + os.pathsep + os.environ["PATH"]},
                capture_output=True, text=True,
            )
            assert result.returncode != 0, result.stdout
        assert (ROOT / "release-install.json").is_file()
        assert not (ROOT / "release-daemon.json").exists()
        command("install", args.baseline, "--providers", "dual-v2", fail="different inputs")
        command("install", args.baseline, "--providers", protocol)
        assert not (ROOT / "runtimes" / runtime).is_symlink()
    else:
        with tempfile.TemporaryDirectory(prefix="ez-release-one-pin-") as directory:
            runtimes = Path(directory)
            (runtimes / runtime).symlink_to((args.runtimes / runtime).resolve(strict=True))
            command(
                "install", args.baseline, "--runtimes", runtimes, "--providers", protocol
            )
    command("install", args.baseline, "--providers", protocol, fail="fresh dedicated")
    config = json.loads((ROOT / "providers.json").read_text())
    assert [(row["protocol"], row["version"]) for row in config] == [
        (protocol, version)
    ]
    assert sorted(item.name for item in (ROOT / "runtimes").iterdir()) == [runtime]
    assert sorted(item.name for item in (ROOT / "profiles").iterdir()) == [
        f"provider-{protocol}"
    ]
    candidate = verify(args.candidate)["version"]
    command("stage", args.candidate)
    try:
        subprocess.run([CONTROL, "start"], check=True)

        def selected_ready():
            rows = api("/api/state")["providers"]
            return (
                len(rows) == 1
                and rows[0]["version"] == version
                and rows[0]["lifecycle"] == "running"
                and all(rows[0]["health"].values())
            )

        wait_until(
            selected_ready, timeout=75, message=f"{protocol} did not become ready"
        )
        persisted = digest(ROOT / "providers.json")
        # A fresh root lists no Project until one is registered.
        (ROOT / "test-workspaces").mkdir(exist_ok=True)
        project = api("/api/projects/new", accepted({"directory": str(ROOT / "test-workspaces" / "single")}))
        path = new_session(version, project, f"Single Provider release {protocol}")
        api(path + "/prompt", {"text": "Verify the single Provider release."})
        wait_until(
            lambda: "완료했습니다." in str(gateway_json(path)["messages"]), timeout=30
        )
        wait_update_ready(60)
        timeline = gateway_json(path)["messages"]
        connection = identities()
        command("activate", "gateway", candidate)
        assert identities() == connection
        command("rollback", "gateway")
        assert identities() == connection
        command("activate", "daemon", candidate)
        assert selected_ready() and gateway_json(path)["messages"] == timeline
        command("rollback", "daemon")
        assert selected_ready() and gateway_json(path)["messages"] == timeline
        assert persisted == digest(ROOT / "providers.json")
        assert sorted(item.name for item in (ROOT / "runtimes").iterdir()) == [runtime]
        assert sorted(item.name for item in (ROOT / "profiles").iterdir()) == [
            f"provider-{protocol}"
        ]
        print(
            f"{protocol}: installed with only its runtime, preserved timeline across Gateway and Daemon switches.",
            flush=True,
        )
    finally:
        if (ROOT / "release-transaction.json").exists():
            subprocess.run([CONTROL, "release", "recover"], check=False)
        subprocess.run([CONTROL, "stop-all"], check=True)


def check_supervisor_keeps_out(candidate, interrupt, previous_daemon_is_back):
    """A supervisor leaves release switches alone: one that runs holds the
    control lock, and one that was killed leaves its journal for recover."""
    journal = ROOT / "release-transaction.json"
    log = (ROOT / "supervisor.log").open("ab")
    supervisor = subprocess.Popen(
        [CONTROL, "supervise"], stdin=subprocess.DEVNULL, stdout=log, stderr=log, start_new_session=True
    )
    try:
        wait_until(lambda: supervisor_rounds()["roles"].get("daemon") == "running", timeout=60)

        command("activate", "daemon", candidate)
        switched = json.loads((ROOT / "daemon.pid").read_text())
        report = supervisor_rounds()
        assert json.loads((ROOT / "daemon.pid").read_text()) == switched, "The supervisor replaced the new Daemon"
        assert report["roles"]["daemon"] == "running" and "standingBy" not in report, report
        assert_daemon_version(candidate)
        command("rollback", "daemon")
        previous_daemon_is_back()

        down = json.loads((ROOT / "daemon.pid").read_text())
        assert interrupt("daemon:backed-up:KILL", "activate", "daemon", candidate).returncode == -9
        assert json.loads(journal.read_text())["phase"] == "backed-up"
        assert not Path(f"/proc/{down['pid']}").exists(), "The Daemon was still running at backed-up"
        report = supervisor_rounds()
        assert "recover" in report.get("standingBy", ""), report
        assert json.loads((ROOT / "daemon.pid").read_text()) == down, "The supervisor started a Daemon beside the journal"
        command("recover")
        previous_daemon_is_back()
        report = supervisor_rounds()
        assert report["roles"]["daemon"] == "running" and "standingBy" not in report, report
    finally:
        supervisor.terminate()
        supervisor.wait(timeout=30)
        log.close()
    print("A supervisor kept out of a release switch and of a switch that was killed.", flush=True)


def supervisor_json():
    return json.loads((ROOT / "supervisor.json").read_text())


def role_record(role):
    """The PID record of a role, once its process is checked to be the one."""
    record = json.loads((ROOT / f"{role}.pid").read_text())
    fields = Path(f"/proc/{record['pid']}/stat").read_text().rsplit(")", 1)[1].split()
    assert fields[19] == record["start"] and os.path.samefile(f"/proc/{record['pid']}/exe", record["exe"]), record
    return record


def process_state(pid):
    try:
        return Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[0]
    except (OSError, IndexError):
        return None


def check_control_upkeep(args, baseline, candidate, incompatible, failed, previous_daemon_is_back):
    """A switch keeps the control copy, the unit file and releases/ in order.

    A supervisor runs from <root>/control, as the unit runs it. The copy is
    first made an earlier program's; a switch replaces it with this
    program's, and the supervisor runs the new one as the same process
    while the roles keep running.
    """
    control = ROOT / "control"
    unit = ROOT / "units" / "ez-code-supervisor.service"
    unit.parent.mkdir()
    written = subprocess.run(
        [CONTROL, "supervisor-unit", "--write", unit], capture_output=True, text=True, check=True
    )
    assert "daemon-reload" in written.stdout and unit.stat().st_mode & 0o777 == 0o644, written
    text = unit.read_text()
    assert f'"{control}/scripts/dev" supervise' in text
    ours = control_marker(control)
    names = sorted(ours["files"])
    assert ours["files"] == {name: digest(REPO / name) for name in names}
    earlier = ROOT / "earlier-program"
    for name in names:
        (earlier / name).parent.mkdir(parents=True, exist_ok=True)
        (earlier / name).write_text((REPO / name).read_text())
    with (earlier / "scripts/dev").open("a") as program:
        program.write("# An earlier control program.\n")
    first = write_control(ROOT, earlier, names, "earlier")
    log_path = ROOT / "supervisor.log"
    offset = log_path.stat().st_size if log_path.exists() else 0
    log = log_path.open("ab")
    supervisor = subprocess.Popen(
        [control / "scripts/dev", "supervise"], stdin=subprocess.DEVNULL, stdout=log, stderr=log, start_new_session=True
    )

    def replaced():
        with log_path.open("rb") as file:
            file.seek(offset)
            return file.read().decode().count("were replaced")

    def following(marker):
        report = supervisor_json()
        return report.get("control") == marker["digest"] and report["pid"] == supervisor.pid and report["roles"] == {
            "daemon": "running",
            "gateway": "running",
        }

    try:
        wait_until(lambda: following(first), timeout=60, message="The supervisor does not run from the earlier copy")
        daemon = role_record("daemon")
        newer = REPO / "scripts/dev"
        # A copy being written, and one whose files are not those its marker
        # names, are not run.
        (control / "control.json").unlink()
        (control / "scripts/dev").write_text(newer.read_text()[:4096])
        supervisor_rounds()
        assert following(first) and replaced() == 0, (supervisor_json(), replaced())
        theirs = {name: digest(REPO / name) for name in names}
        release_json = {"files": theirs, "digest": control_digest(theirs), "version": "development"}
        (control / "control.json").write_text(json.dumps(release_json))
        supervisor_rounds()
        assert following(first) and replaced() == 0, (supervisor_json(), replaced())
        assert write_control(ROOT, earlier, names, "earlier")["digest"] == first["digest"]

        # A switch replaces the copy; the supervisor runs it as the same
        # process, and the Daemon is the one it was.
        out = command("activate", "gateway", candidate)
        assert "Copied the control scripts" in out and "Rewrote" not in out and "not tracked" not in out, out
        assert unit.read_text() == text, "a unit that is up to date was rewritten"
        current = control_marker(control)
        assert current and current["files"] == theirs and current["version"] == "development", current
        gateway_record = role_record("gateway")
        wait_until(lambda: following(current), timeout=60, message="The supervisor did not run the new control copy")
        assert supervisor.poll() is None and replaced() == 1, replaced()
        assert role_record("daemon") == daemon and role_record("gateway") == gateway_record
        assert gateway_version(args.candidate) == gateway_record["pid"]

        # The supervisor it now is still starts a role that was killed ...
        os.kill(gateway_record["pid"], signal.SIGKILL)

        def restarted():
            record = json.loads((ROOT / "gateway.pid").read_text())
            return record["pid"] != gateway_record["pid"] and Path(f"/proc/{record['pid']}").exists()

        wait_until(restarted, timeout=60, message="The re-executed supervisor did not start the killed Gateway")
        wait_until(lambda: following(current), timeout=60, message="The restarted Gateway is not reported running")
        assert gateway_version(args.candidate) == role_record("gateway")["pid"]
        # ... and leaves one the operator stopped alone.
        stopped = role_record("gateway")
        subprocess.run([CONTROL, "stop"], check=True)
        supervisor_rounds()
        report = supervisor_rounds()
        assert report["roles"]["gateway"] == "stopped by the operator", report
        # Started by the supervisor, the Gateway is its child: until it is
        # reaped it is a zombie, which is ended all the same.
        assert process_state(stopped["pid"]) in (None, "Z"), process_state(stopped["pid"])
        assert json.loads((ROOT / "gateway.pid").read_text())["pid"] == stopped["pid"], "the supervisor started a stopped Gateway"
        subprocess.run([CONTROL, "start"], check=True, stdout=subprocess.DEVNULL)
        wait_until(lambda: following(current), timeout=60)
        assert role_record("daemon") == daemon

        # A rollback refreshes the copy as well (this program is not older
        # than the copy or the releases: their labels have no order). A unit
        # this program writes differently is rewritten, from the values it
        # was written with, and systemd is left to the operator.
        write_control(ROOT, earlier, names, "earlier")
        wait_until(lambda: supervisor_json().get("control") == first["digest"], timeout=60)
        assert replaced() == 2
        unit.write_text(text.replace("RestartSec=5", "RestartSec=10"))
        record = json.loads((control / "unit.json").read_text())
        record["sha256"] = digest(unit)
        (control / "unit.json").write_text(json.dumps(record))
        out = command("rollback", "gateway")
        assert "Copied the control scripts" in out and "systemctl --user daemon-reload" in out, out
        assert unit.read_text() == text
        wait_until(lambda: following(current), timeout=60, message="The supervisor did not follow the copy a rollback wrote")
        assert replaced() == 3
        # Changed by hand: left as it is.
        unit.write_text(text + "# changed by hand\n")
        out = command("activate", "gateway", candidate)
        assert "changed after it was written" in out and "Copied" not in out, out
        assert unit.read_text().endswith("# changed by hand\n")
        # Not tracked: said so.
        (control / "unit.json").unlink()
        out = command("rollback", "gateway")
        assert "not tracked" in out and "--write" in out, out
        assert role_record("daemon") == daemon and replaced() == 3

        # releases/: what was staged and is not selected goes, links and
        # other files stay, and both roles can still roll back.
        for artifact in (args.incompatible, args.failed):
            command("stage", artifact)
        outside = ROOT / "outside-releases"
        (outside / "web").mkdir(parents=True)
        (outside / "web" / "index.html").write_text("not a release")
        (ROOT / "releases" / "linked").symlink_to(outside, target_is_directory=True)
        (ROOT / "releases" / "stray.txt").write_text("not a release")
        wait_update_ready(75)
        out = command("activate", "daemon", candidate)
        assert f"Removed release directories no selection returns to: {failed}, {incompatible}" in out, out
        assert sorted(item.name for item in (ROOT / "releases").iterdir()) == sorted([baseline, candidate, "linked", "stray.txt"])
        assert (outside / "web" / "index.html").read_text() == "not a release"
        assert_daemon_version(candidate)
        wait_update_ready(75)
        command("rollback", "daemon")
        previous_daemon_is_back()
        command("rollback", "gateway")
        assert gateway_version(args.candidate)
        command("activate", "gateway", baseline)
        assert gateway_version(args.baseline)
        assert sorted(item.name for item in (ROOT / "releases").iterdir()) == sorted([baseline, candidate, "linked", "stray.txt"])
        wait_until(lambda: following(current), timeout=60)
        assert supervisor.poll() is None and replaced() == 3
    finally:
        supervisor.terminate()
        supervisor.wait(timeout=30)
        log.close()
    # Ending the supervisor ends no role.
    assert api("/ipc/health")["ok"] is True and role_record("gateway")
    print(
        "A switch refreshed the control copy and the tracked unit; a supervisor run from the copy took up the new "
        "scripts as the same process, kept the roles, restarted a killed Gateway and respected a stop; "
        "releases/ kept only what the roles can return to, and both roles rolled back.",
        flush=True,
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("baseline", type=Path)
    parser.add_argument("candidate", type=Path)
    parser.add_argument("incompatible", type=Path)
    parser.add_argument("failed", type=Path)
    parser.add_argument("--previous-control", type=Path)
    parser.add_argument("--runtimes", required=True, type=Path)
    parser.add_argument("--providers", choices=("v2", "v2-225", "dual-v2", "triple-v2", "quad-v2", "penta-v2"), default="dual-v2")
    args = parser.parse_args()
    assert ISOLATED and os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") == "1"
    assert not ROOT.exists() or not list(ROOT.iterdir()), "Supply a fresh isolated root"
    if args.providers not in ("dual-v2", "triple-v2", "quad-v2", "penta-v2"):
        check_single_provider(args)
        return
    baseline, candidate, incompatible, failed = (
        verify(path)["version"]
        for path in (args.baseline, args.candidate, args.incompatible, args.failed)
    )
    check_wal_backup()
    check_backup_retention()
    check_runtime_checksum(args.baseline)
    if args.previous_control:
        subprocess.run(
            [
                args.previous_control,
                "release",
                "install",
                args.baseline,
                "--runtimes",
                args.runtimes,
            ],
            check=True,
        )
    else:
        command("install", args.baseline, "--runtimes", args.runtimes, "--providers", args.providers)
    for artifact in (args.candidate, args.incompatible, args.failed):
        command("stage", artifact)
    server = ThreadingHTTPServer(("127.0.0.1", 0), Model)
    server.calls = 0
    server.calls_lock = threading.Lock()
    worker = threading.Thread(target=server.serve_forever, daemon=True)
    worker.start()
    try:
        configure_model(server)
        subprocess.run([CONTROL, "start"], check=True)
        wait_until(ready, timeout=75, message="Pinned Providers did not become ready")
        workspace_path = ROOT / "test-workspaces" / "release"
        project = api("/api/projects/new", accepted({"directory": str(workspace_path)}))
        workspace = project["workspaces"][0]["id"]
        v1_path = new_session("2.2", project, "Active V2.2 Native run")
        v2_path = new_session("2.4", project, "Active V2.4 Native background job")
        # With more than the two versions, each later one holds a run as well.
        held = [v1_path]
        if args.providers in ("triple-v2", "quad-v2", "penta-v2"):
            held.append(new_session("2.5", project, "Active V2.5 Native run"))
        if args.providers in ("quad-v2", "penta-v2"):
            held.append(new_session("2.6.3", project, "Active V2.6.3 Native run"))
        if args.providers == "penta-v2":
            held.append(new_session("2.6.7", project, "Active V2.6.7 Native run"))

        form_project = api(
            "/api/projects/new", accepted({"directory": str(ROOT / "test-workspaces/form")})
        )
        form_path = new_session("2.4", form_project, "Pending release input")
        api(form_path + "/prompt", {"text": "release form fixture"})

        def pending_form():
            return next(
                (
                    row
                    for row in gateway_json("/api/attention")["items"]
                    if row["kind"] == "form" and row["project"] == form_project["id"]
                ),
                None,
            )

        original_form = wait_until(pending_form)
        _, send, term = terminal_start(workspace)
        shell_file = workspace_path / "release-pty-pid"
        wait_until(lambda: shell_file.exists() and shell_file.read_text().strip())
        shell = int(shell_file.read_text())
        shell_stat = Path(f"/proc/{shell}/stat")
        shell_identity = shell_stat.read_text().rsplit(")", 1)[1].split()[19]
        native_identity = identities()
        original_gateway = gateway_version(args.baseline)
        browser_cookie = gateway_cookie()
        original_access = digest(ROOT / "access.json")
        api("/ipc/test-model/hold", method="POST")
        for path in held:
            api(path + "/prompt", {"text": "[ez-code fixture: wait before output]"})
        api(v2_path + "/prompt", {"text": "release background fixture"})
        running = {path: wait_until(lambda: active_execution(path, "run", "running")) for path in held}
        job = wait_until(
            lambda: active_execution(v2_path, "job", "running"), timeout=40
        )

        command("activate", "daemon", incompatible, fail="different IPC")
        command(
            "activate", "gateway", incompatible, fail="returned non-zero exit status"
        )
        command("activate", "daemon", candidate, fail="update blocked")
        assert (
            identities() == native_identity
            and gateway_version(args.baseline) == original_gateway
        )

        out = command("activate", "gateway", candidate)
        # The first switch that succeeded removed what was staged and is
        # neither role's current or previous release.
        assert "Removed release directories" in out and f"{failed}, {incompatible}" in out, out
        assert sorted(item.name for item in (ROOT / "releases").iterdir()) == sorted([baseline, candidate])
        assert gateway_version(args.candidate) != original_gateway
        confirm_browser_cookie(browser_cookie)
        assert pending_form()==original_form
        assert identities() == native_identity
        assert all(active_execution(path, "run", "running")["id"] == row["id"] for path, row in running.items())
        assert active_execution(v2_path, "job", "running")["id"] == job["id"]
        command("rollback", "gateway")
        assert gateway_version(args.baseline) != original_gateway
        confirm_browser_cookie(browser_cookie)
        assert digest(ROOT / "access.json") == original_access
        assert identities() == native_identity
        assert active_execution(v2_path, "job", "running")["id"] == job["id"]
        assert shell_stat.read_text().rsplit(")", 1)[1].split()[19] == shell_identity
        send("echo terminal-survived > release-pty-proof; exit\n")
        # The shell makes the file before it writes to it.
        proof = workspace_path / "release-pty-proof"
        wait_until(lambda: proof.exists() and proof.read_text().strip())
        assert proof.read_text().strip() == "terminal-survived", proof.read_text()
        assert any(
            row["id"] == term["id"]
            for row in gateway_json(f"/api/workspaces/{workspace}/terminals")["items"]
        )
        print(
            "Gateway upgrade and rollback preserved daemon, providers, run, background job, and PTY.",
            flush=True,
        )

        assert pending_form() == original_form
        api(
            form_path + "/attention/form/" + quote(original_form["id"], safe=""),
            {
                "action": "answer",
                "answers": {"q0": "Yes"},
                "epoch": original_form["epoch"],
                "version": original_form["version"],
            },
        )
        wait_until(lambda:pending_form() is None)
        (ROOT / "release-background-go").touch()
        api("/ipc/test-model/release", method="POST")
        wait_until(lambda: active_execution(v2_path, "job", "succeeded"), timeout=30)
        for path in held:
            wait_until(
                lambda: "완료했습니다." in str(gateway_json(path)["messages"]),
                timeout=30,
            )
        wait_update_ready(60)
        timeline = {path: gateway_json(path)["messages"] for path in (*held, v2_path)}
        schema = sqlite_state()
        running_gateway = gateway_version(args.baseline)
        native_profiles = digest(ROOT / "providers.json")

        # Removed by the switch above; staged again to rehearse a failure.
        command("stage", args.failed)
        command("activate", "daemon", failed, fail="exited")
        assert sqlite_state() == schema
        assert_daemon_version(baseline)
        assert gateway_version(args.baseline) == running_gateway
        assert not (ROOT / "release-transaction.json").exists()
        assert all(
            gateway_json(path)["messages"] == messages
            for path, messages in timeline.items()
        )

        command("activate", "daemon", candidate)
        assert sqlite_state() == (schema[0] + 1, ("release_fixture_migration",))
        assert_daemon_version(candidate)
        assert digest(ROOT / "providers.json") == native_profiles
        assert all(
            gateway_json(path)["messages"] == messages
            for path, messages in timeline.items()
        )
        # Verify read-only API calls do not advance the release watermark before rollback
        gateway_json("/api/providers/provider-v2/config")
        command("rollback", "daemon")
        assert (
            sqlite_state() == schema
            and gateway_version(args.baseline) == running_gateway
        )
        assert all(
            gateway_json(path)["messages"] == messages
            for path, messages in timeline.items()
        )
        print(
            "Daemon recovery and rollback restored a checked registry snapshot and retained both Native timelines.",
            flush=True,
        )

        # The harness can end a switch at a named point; later checks build
        # their interrupted states on this.
        interrupted = subprocess.run(
            [CONTROL, "release", "activate", "daemon", candidate],
            env={**os.environ, "EZ_CODE_TEST_RELEASE_INTERRUPT": "daemon:stopping:KILL"},
            capture_output=True,
            check=False,
        )
        journal = ROOT / "release-transaction.json"
        assert interrupted.returncode == -9, interrupted
        assert json.loads(journal.read_text())["phase"] == "stopping"
        command("recover")
        assert not journal.exists()
        assert_daemon_version(baseline)
        assert sqlite_state() == schema
        assert all(
            gateway_json(path)["messages"] == messages
            for path, messages in timeline.items()
        )
        print("A switch killed while stopping was recovered to the previous Daemon.", flush=True)

        def interrupt(spec, *words):
            return subprocess.run(
                [CONTROL, "release", *words],
                env={**os.environ, "EZ_CODE_TEST_RELEASE_INTERRUPT": spec},
                capture_output=True,
                text=True,
                check=False,
            )

        def previous_daemon_is_back():
            assert not journal.exists()
            assert_daemon_version(baseline)
            assert sqlite_state() == schema
            assert api("/ipc/update/admission")["frozen"] is False
            # A command ended by a signal does not stay to see the Providers
            # come up; the timelines and the next switch need them.
            wait_update_ready(75)
            assert all(
                gateway_json(path)["messages"] == messages
                for path, messages in timeline.items()
            )

        if "update-drain-v1" in api("/ipc")["features"]:
            # At this point the old Daemon owns all work and still accepts
            # interrupts. Recovery must lift the controller's pause even
            # when the process died before freezing admission.
            ended = interrupt("daemon:drained:KILL", "activate", "daemon", candidate, "--drain")
            assert ended.returncode == -9, ended
            assert api("/ipc/update/admission")["draining"] is True
            command("recover")
            assert api("/ipc/update/admission")["draining"] is False
            previous_daemon_is_back()

        # A switch that is told to end puts the previous Daemon back before it
        # does, and reports the signal as the reason it ended.
        for point, name in (("starting", "TERM"), ("started", "HUP")):
            ended = interrupt(f"daemon:{point}:{name}", "activate", "daemon", candidate)
            assert ended.returncode == 128 + getattr(signal, "SIG" + name), ended
            previous_daemon_is_back()
        # Once the candidate is accepted, ending the command finishes the switch.
        ended = interrupt("daemon:accept:TERM", "activate", "daemon", candidate)
        assert ended.returncode == 128 + signal.SIGTERM, ended
        assert not journal.exists()
        assert_daemon_version(candidate)
        assert api("/ipc/update/admission")["frozen"] is False
        wait_update_ready(75)
        command("rollback", "daemon")
        previous_daemon_is_back()
        print("A switch ended by SIGTERM or SIGHUP left one complete release running.", flush=True)

        # A signal that arrives inside a recovery waits until it is complete.
        # (Killed at "starting", the previous Daemon is down and the recovery
        # has to start it; at "stopping" it would still be running.)
        assert interrupt("daemon:starting:KILL", "activate", "daemon", candidate).returncode == -9
        ended = interrupt("daemon:resumed:TERM", "recover")
        assert ended.returncode == 128 + signal.SIGTERM, ended
        previous_daemon_is_back()

        # Only SIGKILL ends a recovery part-way. The next one continues from
        # where the first got to. The previous Daemon is up and still frozen ...
        assert interrupt("daemon:started:KILL", "activate", "daemon", candidate).returncode == -9
        assert json.loads(journal.read_text())["phase"] == "starting"
        assert_daemon_version(candidate)
        assert interrupt("daemon:resumed:KILL", "recover").returncode == -9
        assert json.loads(journal.read_text())["phase"] == "restored"
        assert api("/ipc/update/admission")["frozen"] is True
        assert_daemon_version(baseline)
        command("recover")
        previous_daemon_is_back()
        # ... not yet started ...
        assert interrupt("daemon:backed-up:KILL", "activate", "daemon", candidate).returncode == -9
        assert interrupt("daemon:restored:KILL", "recover").returncode == -9
        assert json.loads(journal.read_text())["phase"] == "restored"
        assert not Path(f"/proc/{json.loads((ROOT / 'daemon.pid').read_text())['pid']}").exists()
        command("recover")
        previous_daemon_is_back()

        # ... or already admitting work, which a second restore would erase.
        assert interrupt("daemon:starting:KILL", "activate", "daemon", candidate).returncode == -9
        assert interrupt("daemon:thawed:KILL", "recover").returncode == -9
        assert journal.exists()
        assert_daemon_version(baseline)
        later = ROOT / "test-workspaces/after-recovery"
        registered = api("/api/projects/new", {"directory": str(later)})["id"]
        # The Daemon ends before anyone recovers, as a reboot would end it.
        # Nothing running is then left to show that the registry holds newer
        # work; the journal has to say that it was already put back.
        ended_daemon = json.loads((ROOT / "daemon.pid").read_text())["pid"]
        assert_daemon_version(baseline)
        os.kill(ended_daemon, signal.SIGTERM)
        wait_until(lambda: not Path(f"/proc/{ended_daemon}").exists(), timeout=30)
        command("recover")
        assert not journal.exists()
        assert_daemon_version(baseline)
        assert any(
            row["id"] == registered for row in api("/api/state")["projects"]
        ), "the registry was restored over work admitted after the first recovery"
        assert sqlite_state() == schema
        wait_update_ready(60)
        print("A recovery ended part-way was completed without a second restore.", flush=True)

        # Every other point a switch can be killed at: one recovery returns to
        # the previous Daemon, or completes a candidate that was accepted.
        for point in ("draining", "backed-up"):
            assert interrupt(f"daemon:{point}:KILL", "activate", "daemon", candidate).returncode == -9
            assert json.loads(journal.read_text())["phase"] == point
            command("recover")
            previous_daemon_is_back()
        assert interrupt("daemon:accept:KILL", "activate", "daemon", candidate).returncode == -9
        assert json.loads(journal.read_text())["phase"] == "accept"
        command("recover")
        assert not journal.exists()
        assert_daemon_version(candidate)
        assert api("/ipc/update/admission")["frozen"] is False
        wait_update_ready(75)
        command("rollback", "daemon")
        previous_daemon_is_back()
        for name, code in (("KILL", -9), ("TERM", 128 + signal.SIGTERM)):
            ended = interrupt(f"gateway:prepared:{name}", "activate", "gateway", candidate)
            assert ended.returncode == code, ended
            if name == "KILL":
                assert json.loads(journal.read_text())["phase"] == "prepared"
                command("recover")
            assert not journal.exists()
            running_gateway = gateway_version(args.baseline)
        assert_daemon_version(baseline)
        print("A switch killed at each of its points was recovered by one command.", flush=True)

        check_supervisor_keeps_out(candidate, interrupt, previous_daemon_is_back)
        check_control_upkeep(args, baseline, candidate, incompatible, failed, previous_daemon_is_back)
        # That check switched the Gateway and left the baseline running.
        running_gateway = gateway_version(args.baseline)

        command("activate", "daemon", candidate)
        after = new_session("2.4", project, "Keep newer Native session")
        current = identities()
        command("rollback", "daemon", fail="Newer activity")
        assert identities() == current and gateway_json(after)["messages"] == []
        assert gateway_version(args.baseline) == running_gateway
        print(
            "Newer admitted activity blocked Daemon rollback before process changes.",
            flush=True,
        )
    finally:
        (ROOT / "release-background-go").touch()
        try:
            api("/ipc/test-model/release", method="POST", timeout=2)
        except (OSError, RuntimeError):
            pass
        if (ROOT / "release-transaction.json").exists():
            subprocess.run([CONTROL, "release", "recover"], check=False)
        subprocess.run([CONTROL, "stop-all"], check=True)
        server.shutdown()
        worker.join(timeout=5)
        server.server_close()


if __name__ == "__main__":
    main()
