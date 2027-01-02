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
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import ISOLATED, ROOT, accepted, gateway, gateway_cookie, gateway_json, identities, registered_providers, supervisor_rounds, wait_until, wait_update_ready
from instance import daemon_json as api
from release import KEPT_BACKUPS, control_marker, verify

REPLY = "완료했습니다."
# The test-control model reads the file that follows (internal/ade/demo.go).
READ = "[ez-code fixture: read file] "
# Likewise it calls ez_surface with the JSON that follows: the candidate's
# panels of a Workspace and a Project.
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


def asking_and_other():
    """The Provider that reads a Project's own config, and the other one."""
    rows = registered_providers()
    (asking,) = (row["id"] for row in rows if row.get("enableProjectConfig"))
    return asking, next(row["id"] for row in rows if row["id"] != asking)


def new_session(provider, project, title):
    """The path and key of a session with the test-control model."""
    row = api(
        "/api/sessions",
        {"provider": provider, "project": project["id"], "workspace": project["workspaces"][0]["id"],
         "agent": "build", "model": "demo/demo", "title": title},
    )
    return "/api/sessions/" + quote(row["key"], safe=""), row["key"]


def asked(key):
    """The permission the session waits for, or None."""
    rows = [
        row for row in api("/api/attention?" + urlencode({"session": key}))["items"]
        if row["kind"] == "permission" and row["status"] == "pending"
    ]
    assert len(rows) <= 1, rows
    return rows[0] if rows else None


def read(session, file, reply=None, page=False):
    """Have the session read a file, and return the permission it waited for,
    or None. reply makes the answer of that permission (this once, without
    it); page sends it as the page that the Gateway serves would."""
    path, key = session
    seen = texts(path).count(REPLY)
    api(path + "/prompt", {"text": READ + str(file), "requestId": uuid.uuid4().hex})
    # Its last words are there before the run is over, and until then it takes no other prompt.
    ended = lambda: texts(path).count(REPLY) > seen and api(path)["session"]["status"] in ("idle", "succeeded")  # noqa: E731
    wait_until(lambda: asked(key) or ended(), timeout=40, message=f"The session neither read {file} nor asked")
    if item := asked(key):
        answer = {"epoch": item["epoch"], "version": item["version"], **(reply(item) if reply else {"action": "once"})}
        target = path + "/attention/permission/" + quote(item["id"], safe="")
        if page:
            code, body = gateway_post(target, answer)
            assert code == 204, (code, body)
        else:
            api(target, answer)
        wait_until(ended, timeout=40, message=f"The session did not go on after the answer about {file}")
    return item


class Consents:
    """What the user allowed the sessions of a Project, through an update, back
    and forward again.

    The sessions of one Project need files of three others. The first is
    allowed under the published release, as far as that one can remember it.
    The second is allowed under the candidate (internal/ade/project_access.go),
    the third there too, but with the published page's answer. In one more
    Project the CLI asks by rules of its own and the repository has a hook:
    there the user turns on that nothing is asked, and that hooks run."""

    def __init__(self):
        asking, other = asking_and_other()
        self.folders = {}
        borrower = self.project("borrower")
        self.lenders = [self.project(name) for name in ("lent-before", "lent-after", "lent-by-old-page")]
        self.borrower, self.access = borrower["id"], "/api/projects/" + quote(borrower["id"], safe="") + "/access"
        self.one, self.two = (new_session(provider, borrower, "Borrows with " + provider) for provider in (asking, other))
        rules = {"permissions": [{"action": "read", "resource": "*", "effect": "ask"}]}
        self.strict = self.project("asks-itself", {"opencode.json": json.dumps(rules)})
        self.third = new_session(asking, self.strict, "Asks by itself")
        self.git("init", "-q")
        self.git("config", "user.name", "Upgrade fixture")
        self.git("config", "user.email", "upgrade@example.invalid")
        hook = self.folders["asks-itself"] / ".git/hooks/pre-commit"
        hook.parent.mkdir(exist_ok=True)
        hook.write_text("#!/bin/sh\necho ran >> .git/hook-log\n")
        hook.chmod(0o755)

    def project(self, name, files=()):
        folder = self.folders[name] = ROOT / "test-workspaces" / name
        folder.mkdir(parents=True)
        for file, text in {"kept.txt": f"kept in {name}\n", **dict(files)}.items():
            (folder / file).write_text(text)
        return api("/api/projects", accepted({"directory": str(folder)}))

    def git(self, *words):
        subprocess.run(["git", "-C", self.folders["asks-itself"], *words], check=True)

    def read(self, session, name, reply=None, page=False):
        return read(session, self.folders[name] / "kept.txt", reply, page)

    def at_once(self, *reads):
        """Several of them, each in a session of its own. A session takes the
        next prompt only some seconds after its last words, and this runs for
        every published release."""
        with ThreadPoolExecutor(len(reads)) as pool:
            return list(pool.map(lambda each: self.read(*each), reads))

    def commits(self, message):
        """Commit a change through the app; how many times the hook ran for it."""
        log = self.folders["asks-itself"] / ".git/hook-log"
        ran = lambda: len(log.read_text().split()) if log.exists() else 0  # noqa: E731
        before = ran()
        (self.folders["asks-itself"] / "changed.txt").write_text(message)
        self.git("add", "changed.txt")
        api("/api/workspaces/" + quote(self.strict["workspaces"][0]["id"], safe="") + "/git/commit", {"message": message})
        head = subprocess.run(["git", "-C", self.folders["asks-itself"], "log", "-1", "--format=%s"], check=True, capture_output=True, text=True)
        assert head.stdout.strip() == message, head.stdout
        return ran() - before

    def under_published(self):
        """That release asks, and remembers it for a Project, a session or not at all."""
        def lasting(item):
            if "project" in item["decisions"]:
                return {"action": "project", "grantFiles": True}
            return {"action": "session" if "session" in item["decisions"] else "once"}

        first = self.read(self.one, "lent-before", lasting)
        assert first, "the published release did not ask about another Project"
        self.lasts = lasting(first)["action"]
        again = self.read(self.one, "lent-before")
        assert (again is None) == (self.lasts != "once"), (self.lasts, again)

    def earlier(self):
        given = api(self.access)["earlier"]
        return [(row["target"], row["files"], row["shell"]) for row in given["projects"]], [row["target"] for row in given["sessions"]]

    def under_candidate(self):
        """What was allowed before has the scope it had; what is allowed now holds for the whole Project."""
        before, after = self.lenders[0]["id"], self.lenders[1]["id"]
        kept = {"project": ([(before, True, False)], []), "session": ([], [before]), "once": ([], [])}[self.lasts]
        assert self.earlier() == kept, (self.lasts, self.earlier())
        same, other, rules = self.at_once((self.one, "lent-before"), (self.two, "lent-before"), (self.third, "asks-itself"))
        assert (same is None) == (self.lasts != "once"), (self.lasts, same)
        assert other, "what one session was allowed holds for another Provider's"
        assert rules, "the CLI did not ask by its own rules"
        item = self.read(self.one, "lent-after", lambda item: {"action": "access"})
        assert item and item["decisions"][0] == "access", item
        api("/api/projects/" + quote(self.strict["id"], safe=""), {"auto": True, "autoUnknown": True, "gitHooks": True}, method="PATCH")
        self.hold()
        assert [row["target"] for row in api(self.access)["access"]] == [after]

    def hold(self):
        """The consent and the switches, as the candidate goes by them."""
        same, other, rules = self.at_once((self.one, "lent-after"), (self.two, "lent-after"), (self.third, "asks-itself"))
        assert same is None and other is None, ("a session was asked about a Project that is allowed", same, other)
        assert rules is None, ("it was asked although the user turned that off", rules)
        assert self.commits("with hooks") == 1, "the hook did not run"

    def with_published_page(self):
        """Its answers mean what they meant there: for one Provider, and for files."""
        if self.lasts != "project":
            return
        item = self.read(self.two, "lent-by-old-page", lambda item: {"action": "project", "grantFiles": True}, page=True)
        assert item and "project" in item["decisions"], item
        same, other = self.at_once((self.two, "lent-by-old-page"), (self.one, "lent-by-old-page"))
        assert same is None, ("the published page's answer did not last", same)
        assert other, "the published page's answer was widened"

    def under_published_again(self):
        """It knows neither the consent nor the switches, and asks; what it knew itself holds."""
        new, rules = self.at_once((self.one, "lent-after"), (self.third, "asks-itself"))
        assert new and rules, ("the published release went by what it does not know", new, rules)
        assert (self.read(self.one, "lent-before") is None) == (self.lasts != "once")
        assert self.commits("without hooks") == 0, "the published release ran the hook"

    def given(self):
        """What is allowed; not how each Provider checks at the moment, which a new server says with its first request."""
        access = api(self.access)
        return {name: access[name] for name in ("access", "unknown", "earlier")}

    def under_candidate_again(self, given):
        assert self.given() == given, (given, self.given())
        (strict,) = (row for row in api("/api/state")["projects"] if row["id"] == self.strict["id"])
        assert strict["auto"] and strict["gitHooks"], strict
        self.hold()
        assert self.read(self.two, "lent-before"), "an earlier consent was widened"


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


def terminal_shows(path, epoch, marker):
    """Whether the terminal's output, replayed from its start through the
    running Gateway, holds marker."""
    connection = gateway()
    output = bytearray()
    try:
        connection.request(
            "GET",
            path + "/events?" + urlencode({"epoch": epoch}),
            headers={"Cookie": gateway_cookie(), "Last-Event-ID": "0"},
        )
        response = connection.getresponse()
        assert response.status == 200, response.status
        frame = {}
        deadline = time.monotonic() + 5
        while marker.encode() not in output and time.monotonic() < deadline:
            line = response.readline().decode().rstrip("\r\n")
            if line and not line.startswith(":"):
                key, value = line.split(":", 1)
                frame[key] = value.lstrip(" ")
            elif not line and frame:
                if frame.get("event") == "output":
                    output.extend(base64.b64decode(json.loads(frame["data"])["data"]))
                frame = {}
    except TimeoutError:
        pass
    finally:
        connection.close()
    return marker.encode() in output


def lacks(ipc, gateway, daemon):
    """What the Gateway of one release needs and the Daemon of another does not offer."""
    return [feature for feature in ipc[gateway]["requires"] if feature not in ipc[daemon]["provides"]]


def live_work_across_switches(new_control, project, refused, switches, old, new, ipc):
    """A held run, an open terminal with output and a pending permission
    request, kept while the Daemon switch to new named by refused is refused
    (each is a reason the Daemon is not ready for an update) and while the
    Gateway is switched as switches says, each time on the same Daemon and
    Providers. ipc holds the contracts of both releases: a switch that would
    leave a Gateway in front of a Daemon without a feature it needs is refused
    for that before anything else, and what runs stays.
    Then the form is answered and the run let go: each reaches Native once."""
    form_provider, run_provider = asking_and_other()
    held_path, _ = new_session(run_provider, project, "Held across a switch")
    # A Project whose own config has Native ask before it reads a file.
    asking = ROOT / "test-workspaces" / f"asks-{old}-{new}"
    asking.mkdir(parents=True)
    (asking / "opencode.json").write_text(
        json.dumps({"permissions": [{"action": "read", "resource": "*", "effect": "ask"}]})
    )
    (asking / "read-me.txt").write_text("read once after the switch\n")
    form_project = api("/api/projects", accepted({"directory": str(asking)}))
    form_path, form_key = new_session(form_provider, form_project, "Form across a switch")
    api(form_path + "/prompt", {"text": READ + str(asking / "read-me.txt")})
    form = lambda: asked(form_key)  # noqa: E731
    pending = wait_until(form, timeout=40, message="Native did not ask before reading outside the Workspace")
    api("/ipc/test-model/hold", method="POST")
    try:
        api(held_path + "/prompt", {"text": "[ez-code fixture: wait before output]"})

        def running():
            rows = gateway_json(held_path + "/execution")["items"]
            return next((row for row in rows if row["kind"] == "run" and row["status"] == "running"), None)

        run_row = wait_until(running, timeout=40, message="The held run did not start")
        terminals = f"/api/workspaces/{project['workspaces'][0]['id']}/terminals"
        term = api(terminals, {"cols": 80, "rows": 24})
        term_path = terminals + "/" + term["id"]

        def type_in(text):
            api(term_path + "/input", {"epoch": term["epoch"], "data": base64.b64encode(text.encode()).decode()})

        # The shell prints the sum, so the echoed input never matches.
        type_in("echo before-switch-$((20+22))\n")
        wait_until(lambda: terminal_shows(term_path, term["epoch"], "before-switch-42"), timeout=20)
        native = identities()
        idle = subprocess.run([new_control, "check-idle"], text=True, capture_output=True, check=False)
        assert idle.returncode != 0 and "열린 터미널 1개" in idle.stderr, idle
        refusals, turned_away = set(), []

        def daemon_stays():
            needed = lacks(ipc, running_release("gateway"), new)
            refusals.add("needs" if needed else "work")
            run(new_control, "release", *refused,
                fail="Daemon lacks Gateway IPC features" if needed else "Daemon update blocked")

        daemon_stays()
        for number, (action, version) in enumerate(switches):
            words = ("release", action, "gateway", *([version] if action == "activate" else []))
            if needed := lacks(ipc, version, old):
                turned_away.append(f"{version} for {needed[0]}")
                stays = running_release("gateway"), served_index(), (ROOT / "gateway.pid").read_text()
                run(new_control, *words, fail=f"Daemon에 {needed[0]} 기능이 없습니다")
                version = stays[0]
                assert (running_release("gateway"), served_index(), (ROOT / "gateway.pid").read_text()) == stays
                assert not (ROOT / "release-transaction.json").exists()
            else:
                run(new_control, *words)
            daemon_stays()
            assert running_release("gateway") == version and identities() == native, (version, identities(), native)
            # The run goes on, the form is the same request at the same
            # version, and the terminal shows what it printed before and
            # takes new input.
            assert running()["id"] == run_row["id"]
            assert form() == pending, (form(), pending)
            assert terminal_shows(term_path, term["epoch"], "before-switch-42")
            type_in(f"echo after-switch-{number}-$((40+2))\n")
            wait_until(
                lambda: terminal_shows(term_path, term["epoch"], f"after-switch-{number}-42"),
                timeout=20,
                message=f"The terminal took no input after the Gateway switched to {version}",
            )
        assert "work" in refusals, refusals
        api(
            form_path + "/attention/permission/" + quote(pending["id"], safe=""),
            {"epoch": pending["epoch"], "version": pending["version"], "action": "once"},
        )
    finally:
        api("/ipc/test-model/release", method="POST")
    wait_until(
        lambda: texts(form_path).count(REPLY) == 1 and texts(held_path).count(REPLY) == 1,
        timeout=40,
        message="The answered form or the held run did not finish",
    )
    assert form() is None
    # The answer reached Native once: one read ran, and one reply followed.
    tools = [row["status"] for row in gateway_json(form_path + "/execution")["items"] if row["kind"] == "tool"]
    assert tools == ["succeeded"], tools
    # The held run finished once, as the same run.
    runs = lambda: [(row["id"], row["status"]) for row in gateway_json(held_path + "/execution")["items"] if row["kind"] == "run"]  # noqa: E731
    try:
        wait_until(lambda: runs() == [(run_row["id"], "succeeded")], timeout=20)
    except AssertionError:
        raise AssertionError(("The held run did not finish once", runs(), run_row["id"])) from None
    api(term_path, method="DELETE")
    wait_update_ready(60, "Work kept across the switches did not end")
    api("/api/projects/" + quote(form_project["id"], safe=""), method="DELETE")
    print(
        f"{old} -> {new}: a held run, an open terminal and a pending permission request kept their "
        f"state while {' '.join(refused[:1])} of the Daemon was refused and the Gateway "
        + ("turned away: " + ", ".join(turned_away) if turned_away else "switched " + ", ".join(v for _, v in switches)),
        flush=True,
    )


def published_work(project, paths):
    """Record the published Gateway's view of a task and the user's unsent input."""
    work = "/api/projects/" + quote(project["id"], safe="")
    note = api(work + "/notes", {"title": "Before upgrade", "body": "이전 버전의 메모"})
    task = api(work + "/tasks", {
        "title": "Published task",
        "criteria": ["Keep my changes"],
        "links": [{"kind": "note", "target": note["id"]}, {"kind": "session", "target": next(iter(paths))}],
    })
    task_path = work + "/tasks/" + task["id"]
    task = api(task_path + "/comments", {"text": "Written by the previous release."})
    assert len(task["links"]) == 2 and task["history"][-1]["kind"] == "comment"
    saved = {task_path: task, work + "/notes/" + note["id"]: note}
    for i, (key, path) in enumerate(paths.items()):
        draft = f"Unsent input {i + 1}\n아직 보내지 않은 글"
        api(path + "/draft", {"text": draft}, method="PUT")
        if i == 0:
            api(path + "/pin", {"pinned": True}, method="PUT")
        query = "/api/shared?" + urlencode({"session": key})
        result = gateway_json(query)
        assert [(r["session"], r["text"]) for r in result["drafts"]] == [(key, draft)]
        pins = [(r["session"], r["pinned"]) for r in result["pins"]]
        assert pins == ([(key, True)] if i == 0 else [])
        saved[query] = result  # Includes the Provider storage scopes and revisions.
    return saved


def check_published_work(saved):
    for path, expected in saved.items():
        assert gateway_json(path) == expected, ("Published work or input changed", path)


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
    published = verify(previous / "app")
    old = published["version"]
    wanted = verify(candidate / "app")
    new = wanted["version"]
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
    # One Provider reads a Project's own config (a test-model instance reads
    # none by default), so that a Project can have Native ask before a read.
    registrations = json.loads((ROOT / "providers.json").read_text())
    registrations[0]["enableProjectConfig"] = True
    (ROOT / "providers.json").write_text(json.dumps(registrations))
    # v0.11.0 brought usage by Provider and model, which its Daemon
    # announces, and the Gateway's connection to a benchmark service, which
    # nothing announces. An operator of a release that has them may have
    # turned the connection on, with the file its release notes give. (The
    # Gateway answers for its state without asking that service.)
    has_pairs = "usage-provider-model-v1" in published["ipc"]["provides"]
    bench_file = '{"enabled":true,"port":12345}' if has_pairs else None
    # v0.12.0 brought repeats by an interval, together with the tasks.
    knows_repeats = "tasks-v1" in published["ipc"]["provides"]
    if bench_file:
        (ROOT / "bench.json").write_text(bench_file)
    supervisor = None
    try:
        run(old_control, "start")
        wait_until(
            providers_ready, timeout=75, message="Pinned Providers did not become ready"
        )
        assert running_release("daemon") == old and running_release("gateway") == old
        old_index = served_index()
        # An update is supported from v0.9.0 on (v0.7.1 goes through v0.9.0
        # first): the published release exports usage, notifies browsers,
        # answers A2A, asks about a repository's own config and records what
        # the operator wants running. An older bundle fails here, not later.
        announced = set(api("/ipc")["features"])
        assert {"telemetry-otlp-v1", "push-v1", "a2a-v1", "project-trust-v1"} <= announced, sorted(announced)
        assert (ROOT / "run-intent.json").exists(), "the published release recorded no start"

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
        # The published release asks about the repository's own OpenCode
        # config, and is answered.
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
        saved = published_work(project, paths) if knows_repeats else {}
        check_published_work(saved)
        consents = Consents()
        consents.under_published()
        left_by_previous = registry()

        # The documented operator steps, from the candidate bundle.
        wait_update_ready(60, "The published release never became idle")
        run(new_control, "check-idle")
        run(new_control, "release", "stage", candidate / "app")
        # Work in progress keeps the published Daemon. The candidate's Gateway
        # comes in front of it (Gateway first) and goes back, if that Daemon
        # announces all it needs; if not, it is refused.
        ipc = {old: published["ipc"], new: wanted["ipc"]}
        lacking = lacks(ipc, new, old)
        live_work_across_switches(
            new_control, project, ("activate", "daemon", new),
            [("activate", new)] if lacking else [("activate", new), ("rollback", old)], old, new, ipc,
        )

        def daemon_kept_for(reason):
            """Refuse a rollback of the candidate's Daemon for reason. In front
            of it runs the candidate's Gateway, which goes back first when it
            needs what the published Daemon lacks."""
            if lacking:
                run(new_control, "release", "rollback", "daemon", fail="Daemon lacks Gateway IPC features")
                run(new_control, "release", "rollback", "gateway")
            run(new_control, "release", "rollback", "daemon", fail=reason)
            if lacking:
                run(new_control, "release", "activate", "gateway", new)
            assert running_release("daemon") == new and running_release("gateway") == new

        # Updating from v0.10.5 brings usage by Provider and model and the
        # benchmark connection, and the rollback takes them away again. A
        # release that has them answers the same at every step. The releases
        # before v0.10.5 are not asked.
        asks_usage = old == "v0.10.5" or has_pairs
        if asks_usage:
            # Include a UTC midnight crossed during the test. The two fixture
            # sessions and the held run all spent tokens in this project.
            now = time.time()
            query = urlencode({
                "from": time.strftime("%Y-%m-%d", time.gmtime(now - 86400)),
                "to": time.strftime("%Y-%m-%d", time.gmtime(now + 86400)),
                "tz": "UTC", "project": project["id"],
            })
            summary = "/api/usage/summary?" + query
            by_pair = summary + "&by=provider_model"
            bench_status = "/api/integrations/bench/status"

            def published_usage():
                usage = gateway_json(summary)
                assert set(usage["breakdowns"]) == {"project", "workspace", "model", "provider"}
                return usage["totals"]["sessions"] == 3 and usage["totals"]["total"]

            def usage_pairs():
                """Tokens by Provider and model, adding up to the totals; None
                from a Daemon that refuses to divide usage that way."""
                if gateway_status(by_pair) == 400:
                    return None
                catalog = gateway_json("/api/providers/catalog")
                assert {"provider-catalog-v1", "usage-provider-model-v1"} <= set(catalog["features"])
                usage = gateway_json(by_pair)
                pairs = {(item["providerId"], item["modelId"]): item["total"] for item in usage["breakdowns"]["provider_model"]}
                assert {provider for provider, _ in pairs} == {p["id"] for p in catalog["providers"]}
                assert sum(pairs.values()) == prior_total == usage["totals"]["total"]
                return pairs

            def bench():
                """State and port of the benchmark connection; None from a
                Gateway without the route."""
                if gateway_status(bench_status) == 404:
                    return None
                answer = gateway_json(bench_status)
                return answer["state"], answer["port"]

            prior_total = wait_until(published_usage, timeout=40, message="Published usage incomplete")
            prior_pairs, prior_bench = usage_pairs(), bench()
            assert (prior_pairs is not None) == has_pairs, prior_pairs
            assert prior_bench == (("configured", 12345) if has_pairs else None), prior_bench
        run(new_control, "release", "activate", "daemon", new)
        assert running_release("daemon") == new and running_release("gateway") == old
        wait_until(providers_ready, timeout=75, message="Providers lost by the Daemon update")
        # The published Gateway and web client keep working on the new Daemon.
        assert served_index() == old_index
        assert {key: texts(path) for key, path in paths.items()} == before
        check_published_work(saved)
        if asks_usage:
            assert published_usage() == prior_total
            pairs = usage_pairs()
            assert pairs and prior_pairs in (None, pairs), (pairs, prior_pairs)
            assert bench() == prior_bench, bench()
        run(new_control, "release", "activate", "gateway", new)
        assert running_release("gateway") == new
        assert served_index() == (candidate / "app/web/index.html").read_bytes()
        # texts() reuses the browser session paired with the published Gateway.
        assert {key: texts(path) for key, path in paths.items()} == before
        check_published_work(saved)
        if asks_usage:
            assert usage_pairs() == pairs, (usage_pairs(), pairs)
            assert bench() == (prior_bench or ("disabled", 0)), bench()
            written = (ROOT / "bench.json").read_text() if (ROOT / "bench.json").exists() else None
            assert written == bench_file, written

        supervisor = supervise(new_control)
        report = supervisor_rounds()
        # The published release recorded its start, and a supervisor of the
        # candidate goes by that record at once.
        assert report["roles"] == {"daemon": "running", "gateway": "running"} and "standingBy" not in report, report
        end(supervisor)
        # Writing the unit keeps the record of what runs, and the unit's copy
        # of the scripts supervises from then on.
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
        if asks_usage:
            assert published_usage() == prior_total
            assert usage_pairs() == prior_pairs, (usage_pairs(), prior_pairs)
            assert bench() == prior_bench, bench()
            print(
                f"{old} -> {new} -> {old}: the {prior_total} tokens of 3 sessions read the same at every step, "
                + (
                    "and so did their division by Provider and model and the benchmark connection set up before the update"
                    if has_pairs
                    else "and only the candidate divided them by Provider and model and had a benchmark connection, turned off"
                ),
                flush=True,
            )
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
        # The published release records what the operator wants, so it is
        # supervised and its stop is respected.
        stopped = json.loads((ROOT / "gateway.pid").read_text())["pid"]
        run(old_control, "stop")
        report = supervisor_rounds()
        assert report["roles"]["gateway"] == "stopped by the operator", report
        assert not Path(f"/proc/{stopped}").exists()
        assert json.loads((ROOT / "gateway.pid").read_text())["pid"] == stopped, "The supervisor started a Gateway"
        run(old_control, "start")
        assert running_release("gateway") == old
        assert served_index() == old_index
        assert {key: texts(path) for key, path in paths.items()} == before
        check_published_work(saved)
        assert registry() == left_by_previous
        # The rollback put back the registry as the published release left
        # it. That release asks too and keeps its column, and a folder
        # registered there without an answer stays unanswered.
        assert "config_trusted" in project_columns()
        during = ROOT / "test-workspaces" / "registered-in-rollback"
        during.mkdir(parents=True)
        during_project = api("/api/projects", {"directory": str(during)})

        run(new_control, "release", "activate", "daemon", new)
        run(new_control, "release", "activate", "gateway", new)
        assert running_release("daemon") == new and running_release("gateway") == new
        wait_until(providers_ready, timeout=75, message="Providers lost by reactivation")
        check_published_work(saved)
        if saved:
            print(f"{old}: task, linked note, comment, input scopes, drafts and pins match through rollback and reactivation", flush=True)
        came_back = next(row for row in api("/api/state")["projects"] if row["id"] == during_project["id"])
        assert came_back["configTrusted"] is False, came_back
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
        # Work in progress keeps the candidate's Daemon from a rollback, and
        # the Gateway goes back to the published release and forward again.
        live_work_across_switches(
            new_control, project, ("rollback", "daemon"), [("rollback", old), ("activate", new)], new, old, ipc
        )
        daemon_kept_for("Newer activity")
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
            # The Daemon renames the full log before it opens the new one, so
            # for a moment only the one set aside exists.
            lambda: (ROOT / "daemon.log.1").exists()
            and (ROOT / "daemon.log").exists()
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
        # A task, a note, and a schedule of a kind the published release does
        # not know: it gives the task again every week.
        work = "/api/projects/" + quote(again["id"], safe="")
        new_task = {"title": "Kept by the candidate", "criteria": ["It is still there"]}
        new_note = {"title": "Kept", "body": "Written by the candidate."}
        if "work-requests-v1" in wanted["ipc"]["provides"]:
            new_task["requestId"] = secrets.token_hex(16)
            new_note["requestId"] = secrets.token_hex(16)
        task = api(work + "/tasks", new_task)
        memo = api(work + "/notes", new_note)
        weekly = api(
            "/api/schedules",
            {
                "project": again["id"],
                "workspace": again["workspaces"][0]["id"],
                "session": next(iter(paths)),
                "task": task["id"],
                "text": "",
                "repeat": "interval",
                "every": 7 * 24 * 60,
                "at": planned["next"],
            },
        )
        assert weekly["enabled"] and weekly["next"] == planned["next"] and weekly["task"] == task["id"], weekly
        # A check of the Project with one run of it, and the leave to ask
        # GitHub about it: a column of a table the published release writes to.
        # (The Project has no origin, so nothing is asked.)
        listed = api(work + "/commands")
        commands = api(work + "/commands", {"version": listed["version"], "commands": [{"id": "", "kind": "check", "name": "Kept", "script": "echo checked", "minutes": 5}]}, method="PUT")
        checked = api("/api/workspaces/" + quote(again["workspaces"][0]["id"], safe="") + "/commands/" + commands["commands"][0]["id"] + "/run", {})
        checked = wait_until(lambda: (now := api("/api/command-runs/" + checked["id"]))["run"].get("ended") and now, timeout=30, message="The check did not end")
        assert checked["run"]["state"] == "passed" and "checked" in checked["output"], checked
        api(work, {"githubLogin": True}, method="PATCH")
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
        # It exports what it records itself, to the collector the candidate
        # was given.
        wait_until(
            lambda: len(collector.ids) == sent + len(paths),
            timeout=60,
            message="The published release did not export what it recorded",
        )
        # The published release opens its own page on the candidate's data.
        assert served_index() == old_index
        assert ledger("SELECT count(*) FROM push_devices")[0][0] == 1 and (ROOT / "push.json").exists()
        # It notifies the browser the candidate registered, with the
        # candidate's key, of the runs it finished.
        assert served("/sw.js")[0] == 200
        wait_until(
            lambda: len(pushes.got) == 1 + len(paths),
            timeout=30,
            message="The published release did not notify the registered browser",
        )
        notified = len(pushes.got)
        # A release before v0.12.0 sees no time in the schedule it does not know.
        kept = ledger("SELECT id, next, last_at FROM prompt_schedules")
        assert sorted(kept) == sorted([(planned["id"], planned["next"], 0), (weekly["id"], 0, 0)]), kept
        assert {row["id"]: row["next"] for row in api("/api/schedules")["schedules"]} == {planned["id"]: planned["next"], weekly["id"]: weekly["next"] if knows_repeats else 0}
        # The token the candidate issued opens the same Project there, and
        # its row is left alone.
        assert served(card, bearer) == (200, "application/json"), served(card, bearer)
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
        # The schedules are as they were made: the published release neither
        # ran nor changed them, and the candidate did not count the time away
        # as a missed run. So are the task and the note.
        assert {row["id"]: row for row in api("/api/schedules")["schedules"]} == {planned["id"]: planned, weekly["id"]: weekly}, api("/api/schedules")
        assert api(work + "/tasks/" + task["id"]) == task and api(work + "/notes/" + memo["id"]) == memo
        if "requestId" in new_task:
            # The published Daemon wrote to this DB in between. Reply with
            # the original items now, including their exact history.
            assert api(work + "/tasks", new_task) == task
            assert api(work + "/notes", new_note) == memo
            print("Candidate task and note receipts survived the published Daemon", flush=True)
        assert api(work + "/commands") == commands and api("/api/command-runs/" + checked["run"]["id"]) == checked
        assert ledger("SELECT github_login FROM projects WHERE id='" + again["id"] + "'") == [(1,)]
        assert served(card, bearer) == (200, "application/json"), "the A2A token did not survive the round trip"
        run(new_control, "a2a", "disable", again["id"])
        assert served(card, bearer)[0] == 401 and ledger("SELECT count(*) FROM a2a_tokens")[0][0] == 0
        for schedule in (planned, weekly):
            api("/api/schedules/" + schedule["id"], method="DELETE")
        assert ledger("SELECT count(*) FROM prompt_schedules")[0][0] == 0
        api(work + "/tasks/" + task["id"], method="DELETE")
        api(work + "/notes/" + memo["id"], method="DELETE")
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
        consents.under_candidate()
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
        consents.with_published_page()
        given = consents.given()
        # The published Daemon leaves the panels as they are, and the
        # candidate takes them up again.
        stored = ledger("SELECT id, version FROM scoped_surfaces ORDER BY id")
        assert len(stored) == 2, stored
        wait_update_ready(60, "The candidate never became idle")
        run(new_control, "release", "activate", "daemon", old)
        assert running_release("daemon") == old
        wait_until(providers_ready, timeout=75, message="Providers lost by activating the published Daemon")
        consents.under_published_again()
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
        daemon_kept_for("Newer activity")
        report = status(new_control)
        assert report["daemon"]["rollbackAvailable"] is False and "Newer activity" in report["daemon"]["rollbackBlocked"], report
        consents.under_candidate_again(given)
        print(
            f"{old} -> {new} -> {old} -> {new}: a Project allowed once stayed allowed for every session and the two "
            f"switches stayed on; {old} asked again and ran no hook meanwhile, and what it had allowed itself "
            f"(for {'one Provider' if consents.lasts == 'project' else 'one session'}) was not widened",
            flush=True,
        )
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
            "re-registration of their path. A supervisor went by what the published "
            "release recorded, and respected its stop after the rollback.",
            flush=True,
        )
    finally:
        end(supervisor)
        if (ROOT / "release-transaction.json").exists():
            subprocess.run([new_control, "release", "recover"], check=False)
        subprocess.run([new_control, "stop-all"], check=True)


if __name__ == "__main__":
    main()
