#!/usr/bin/env python3
"""Prove scheduled prompts (예약 실행) on every pinned Native binary.

A loopback model fixture answers every Provider and counts, per marker, the
model requests each prompt causes. Each prompt carries a marker of its own,
so a prompt sent twice shows up as two requests and as two user messages in
the session. For each pinned version:

- a schedule for an existing session, due in a few seconds, reaches the
  session through the prompt queue (its receipt is the run's ID), and the run
  ends;
- the run's turn has a Git checkpoint, as one sent by hand has (the harness
  workspaces are Git repositories);
- a schedule that opens a new session does so and its prompt runs there;
- a schedule that gives a task opens its session in a Worktree of its own,
  with the variant of the model that was chosen from the first request on, and
  the task goes to 확인 필요 when the run ends;
- a schedule that is off does not run;
- 지금 실행 queues one run and leaves the due time as it was;
- a run due while its session's queue is full fails and sends nothing;
- a new-session run whose queue row the registry refuses opens its session
  once: the attempts after it use that session, and once the row is written
  the prompt runs there, the only session the schedule opened;
- a run due while its Provider restarts (and cannot list its models yet)
  waits for it, then runs once.

Then, for every version at once, a run due while an update holds the Daemon
waits for the thaw (a new-session one opens nothing meanwhile) and then runs
once. Then the 예약 screen in a browser (web/tests/schedule-live.pw.ts), and,
for every version at once: a schedule due after the Daemon is stopped runs
once after it starts again, one that repeats every five minutes too, and then
is due five minutes later; one whose due time is more than two minutes
before the start (moved there in the registry while the Daemon was down) is
missed and not run; leaving a Project waits for its Worktree and takes its
schedules along; and the other schedules are deleted.
"""

import contextlib
import hashlib
import json
import os
import sqlite3
import subprocess
import threading
import time
from collections import Counter
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from types import SimpleNamespace
from urllib.parse import quote

import importlib.util

from instance import accepted, ISOLATED, ROOT, daemon_request, every_pin_registered, wait_until
from instance import daemon_json as api

SCRIPTS = Path(__file__).resolve().parent


def load(name, file):
    spec = importlib.util.spec_from_file_location(name, SCRIPTS / file)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


# The fixture Provider configuration and readiness check the attention and
# push checks use.
attention_test = load("attention_test", "attention-test.py")

MARKER = "ez schedule fixture"
REPLY = "The schedule fixture finished."
TERMINAL = ("succeeded", "failed", "interrupted")
# A second delivery of the same prompt would follow within seconds; this is
# how long each check waits for one after the first.
SETTLE = 12.0
TAG = os.urandom(3).hex()
# The fixture model's variant: the requests of a session that has it say so.
VARIANT = "high"


class FixtureModel(BaseHTTPRequestHandler):
    """Answers every chat request and counts it under the marker of the latest
    user message."""

    def log_message(self, *_):
        pass

    def do_POST(self):
        server = self.server
        provider = self.path.split("/", 2)[1]
        if provider not in server.providers or self.path != f"/{provider}/v1/chat/completions":
            self.send_error(404)
            return
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = body.get("messages") or []
        users = [str(m.get("content")) for m in messages if m.get("role") == "user"]
        latest = users[-1] if users else ""
        marker = next((word for word in latest.split() if word.startswith("sch-")), "")
        with server.lock:
            server.seen[marker] += 1
            server.efforts.setdefault(marker, []).append(body.get("reasoning_effort"))
            gate = server.holds.get(marker)
        # A held marker's turn runs until the check lets it answer.
        if gate is not None:
            gate.wait(timeout=180)
        if not body.get("stream"):
            data = json.dumps(
                {
                    "id": "chatcmpl-schedule",
                    "object": "chat.completion",
                    "created": 1,
                    "model": body.get("model"),
                    "choices": [{"index": 0, "message": {"role": "assistant", "content": REPLY}, "finish_reason": "stop"}],
                }
            ).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for delta, finish in (({"role": "assistant"}, None), ({"content": REPLY}, None), ({}, "stop")):
            chunk = {
                "id": "chatcmpl-schedule",
                "object": "chat.completion.chunk",
                "created": 1,
                "model": body.get("model"),
                "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
            }
            try:
                self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
            except (BrokenPipeError, ConnectionResetError):
                return
        self.wfile.write(b"data: [DONE]\n\n")


def session_path(key):
    return "/api/sessions/" + quote(key, safe="")


def schedule_path(sid, action=""):
    return "/api/schedules/" + quote(sid, safe="") + action


def schedules():
    return {sc["id"]: sc for sc in api("/api/schedules")["schedules"]}


def schedule(sid):
    return schedules().get(sid)


def session_row(key):
    return next((s for s in api("/api/state")["sessions"] if s["key"] == key), None)


def runs(key):
    return [e for e in api(session_path(key) + "/execution")["items"] if e["kind"] == "run"]


def user_messages(key, marker):
    """The session's user messages that carry the marker as a word of its own,
    as the fixture model counts it: one marker can start another
    (…-restart, …-restarting)."""
    data = api(session_path(key))
    return [m for m in data["messages"] if m["role"] == "user" and marker in m["text"].split()]


def run_id(sid, due):
    """The queue and receipt ID of a schedule's run, as the Daemon makes it."""
    return hashlib.sha256(f"ez-code/schedule-run\0{sid}\0{due}".encode()).hexdigest()[:32]


def marker(_ctx, provider, name):
    return f"sch-{TAG}-{provider['id']}-{name}"


def text(mark):
    return f"{MARKER} {mark} please answer briefly."


def far_minute(ctx):
    """A time of day twelve hours from the Daemon's clock: a repeating
    schedule made for it never comes due while the check runs."""
    now = int(time.time() // 60) + ctx.offset
    return (now + 12 * 60) % (24 * 60)


def ms(seconds_from_now):
    return int((time.time() + seconds_from_now) * 1000)


def create_session(ctx, provider, title):
    project = ctx.projects[provider["id"]]
    return api(
        "/api/sessions",
        {
            "provider": provider["id"],
            "project": project["id"],
            "workspace": project["workspaces"][0]["id"],
            "model": "fixture/local",
            "agent": "build",
            "title": title,
        },
    )["key"]


def create_schedule(ctx, provider, body):
    project = ctx.projects[provider["id"]]
    full = {"project": project["id"], "workspace": project["workspaces"][0]["id"], **body}
    code, data = daemon_request("/api/schedules", full)
    assert code == 201, (provider["version"], code, data)
    sc = json.loads(data)
    ctx.created.append(sc["id"])
    return sc


def wait_seen(ctx, mark, count=1, timeout=120, what=""):
    try:
        wait_until(lambda: ctx.fixture.seen[mark] >= count, timeout=timeout, message="")
    except AssertionError:
        raise AssertionError(f"{what}: the model saw {ctx.fixture.seen[mark]} requests for {mark}, want {count}") from None


def wait_run_ended(key, known, what):
    def ended():
        fresh = [r for r in runs(key) if r["id"] not in known and r["status"] in TERMINAL]
        return fresh[0] if fresh else None

    run = wait_until(ended, timeout=120, message=f"{what}: the run did not end; runs {runs(key)}")
    assert run["status"] == "succeeded", (what, run)


def settled_once(ctx, key, mark, what):
    """After SETTLE, the prompt reached the model once and the session holds it once."""
    time.sleep(SETTLE)
    assert ctx.fixture.seen[mark] == 1, f"{what}: the model saw {ctx.fixture.seen[mark]} requests for {mark}"
    found = user_messages(key, mark)
    assert len(found) == 1, f"{what}: the session holds {len(found)} user messages with {mark}"
    queue = api(session_path(key) + "/queue")
    assert queue == [], f"{what}: the queue still holds {queue}"


def check_existing_session(ctx, provider):
    version = provider["version"]
    key = create_session(ctx, provider, f"{version} 예약 대상")
    known = {r["id"] for r in runs(key)}
    mark = marker(ctx, provider, "existing")
    due = ms(8)
    sc = create_schedule(ctx, provider, {"session": key, "title": f"{version} 기존 세션 예약", "text": text(mark), "repeat": "once", "at": due})
    assert sc["next"] == due and sc["enabled"] and sc["session"] == key, sc
    assert ctx.fixture.seen[mark] == 0
    wait_seen(ctx, mark, what=f"{version}: an existing-session schedule")
    wait_run_ended(key, known, f"{version}: an existing-session schedule")
    settled_once(ctx, key, mark, f"{version}: an existing-session schedule")
    after = schedule(sc["id"])
    assert after["lastStatus"] == "queued" and after["lastAt"] == due and after["lastSession"] == key, after
    assert not after["enabled"] and after["next"] == 0, after
    # It went through the queue: the receipt is under the run's ID.
    receipt = api(session_path(key) + "/prompt-receipts/" + run_id(sc["id"], due))
    assert receipt["status"] == "accepted", receipt
    # Its turn was checkpointed like a prompt sent by hand: one checkpoint,
    # for the message the receipt names, labelled with the start of the prompt.
    listed = api(session_path(key) + "/checkpoints")["checkpoints"]
    turn = [c for c in listed if c["messageId"] == receipt["messageID"]]
    assert receipt["messageID"] and len(turn) == 1, (version, receipt, listed)
    assert turn[0]["session"] == key and turn[0]["label"].startswith(f"{MARKER} {mark}") and not turn[0].get("unavailable"), turn
    ctx.sessions[provider["id"]] = key
    print(f"{version}: an existing-session schedule ran once through the queue (receipt accepted, run succeeded, schedule done)", flush=True)


def check_new_session(ctx, provider):
    version = provider["version"]
    mark = marker(ctx, provider, "new")
    due = ms(8)
    sc = create_schedule(
        ctx,
        provider,
        {"provider": provider["id"], "agent": "build", "model": "fixture/local", "title": f"{version} 새 세션 예약", "text": text(mark), "repeat": "once", "at": due},
    )
    wait_seen(ctx, mark, what=f"{version}: a new-session schedule")
    after = wait_until(lambda: (row := schedule(sc["id"])) and row["lastSession"] and row, timeout=30, message=f"{version}: no session recorded")
    key = after["lastSession"]
    assert key.startswith(provider["id"] + "~"), after
    row = wait_until(lambda: session_row(key), timeout=30, message=f"{version}: the new session is not listed")
    assert row["title"] == f"{version} 새 세션 예약" and row["model"] == "fixture/local" and row["agent"] == "build", row
    wait_run_ended(key, set(), f"{version}: a new-session schedule")
    settled_once(ctx, key, mark, f"{version}: a new-session schedule")
    print(f"{version}: a new-session schedule opened '{row['title']}' and ran its prompt there once", flush=True)


def check_task(ctx, provider):
    """A schedule that gives a task: a new session in a Worktree of its own."""
    version = provider["version"]
    project = ctx.projects[provider["id"]]
    mark = marker(ctx, provider, "task")
    path = "/api/projects/" + quote(project["id"], safe="") + "/tasks"
    task = api(path, {"title": f"{version} 맡길 작업", "body": text(mark), "criteria": ["답이 온다"]})
    assert task["status"] == "todo", task
    due = ms(8)
    sc = create_schedule(
        ctx,
        provider,
        {"task": task["id"], "worktree": True, "provider": provider["id"], "agent": "build", "model": "fixture/local", "variant": VARIANT, "text": "", "repeat": "once", "at": due},
    )
    assert sc["next"] == due and sc["task"] == task["id"] and sc["worktree"] and sc["variant"] == VARIANT, sc
    what = f"{version}: a schedule that gives a task"
    wait_seen(ctx, mark, what=what)
    after = recorded(sc["id"], "queued", what)
    key = after["lastSession"]
    assert not after["enabled"] and after["next"] == 0, after
    row = wait_until(lambda: session_row(key), timeout=30, message=f"{version}: the task's session is not listed")
    assert row["title"] == f"#{task['number']} {task['title']}", row
    home = project["workspaces"][0]["id"]
    trees = {w["id"]: w for p in api("/api/state")["projects"] if p["id"] == project["id"] for w in p["workspaces"]}
    tree = trees[row["workspace"]]
    assert row["workspace"] != home and tree["branch"] == f"task-{task['number']}", (row, trees)
    wait_run_ended(key, set(), what)
    settled_once(ctx, key, mark, what)
    assert set(ctx.fixture.efforts[mark]) == {VARIANT}, (version, ctx.fixture.efforts[mark])
    told = user_messages(key, mark)[0]["text"]
    assert told.startswith(f"# 작업 #{task['number']}: {task['title']}\n") and "- [ ] c1: 답이 온다" in told, told
    done = wait_until(lambda: (now := api(path + "/" + task["id"])) and now["status"] == "review" and now, timeout=30, message=f"{what}: the task did not hear of the end of the run")
    assert [(link["kind"], link["target"], link.get("role")) for link in done["links"]] == [("session", key, "assigned"), ("workspace", tree["directory"], None)], done["links"]
    steps = [(e["kind"], e["actor"], e.get("to", "")) for e in done["history"]]
    assert steps == [("created", "user", ""), ("status", "app", "doing"), ("assigned", "app", ""), ("run", "app", "succeeded"), ("status", "app", "review")], steps
    print(f"{version}: a schedule gave a task to a new session in its own Worktree ({VARIANT} from the first request on); the task went to 확인 필요", flush=True)


def check_off(ctx, provider):
    version = provider["version"]
    mark = marker(ctx, provider, "off")
    sc = create_schedule(ctx, provider, {"session": ctx.sessions[provider["id"]], "text": text(mark), "repeat": "once", "at": ms(4), "enabled": False})
    assert sc["next"] == 0 and not sc["enabled"], sc
    time.sleep(4 + SETTLE)
    assert ctx.fixture.seen[mark] == 0, ctx.fixture.seen[mark]
    after = schedule(sc["id"])
    assert after["lastStatus"] == "" and after["lastAt"] == 0, after
    print(f"{version}: a schedule that is off did not run", flush=True)


def check_run_now(ctx, provider):
    version = provider["version"]
    key = ctx.sessions[provider["id"]]
    known = {r["id"] for r in runs(key)}
    mark = marker(ctx, provider, "now")
    sc = create_schedule(ctx, provider, {"session": key, "text": text(mark), "repeat": "daily", "minute": far_minute(ctx)})
    out = api(schedule_path(sc["id"], "/run"), {})
    assert out["session"] == key and out["schedule"]["lastStatus"] == "queued", out
    assert out["schedule"]["next"] == sc["next"] and out["schedule"]["enabled"], (sc, out)
    wait_seen(ctx, mark, what=f"{version}: 지금 실행")
    wait_run_ended(key, known, f"{version}: 지금 실행")
    settled_once(ctx, key, mark, f"{version}: 지금 실행")
    assert schedule(sc["id"])["next"] == sc["next"]
    print(f"{version}: 지금 실행 queued one run and left the due time as it was", flush=True)


QUEUE_FULL = "대기열 한도에 도달했습니다."
ROW_RETRY = "실행 기록을 남기지 못해 다시 시도합니다."
PROVIDER_WAIT = "Provider가 준비되기를 기다리고 있습니다."
UPDATE_WAIT = "Daemon 업데이트가 끝나면 실행합니다."


def owner(ctx, provider):
    """What a request about one of the provider's sessions names: its place and the current epochs."""
    state = api("/api/state")
    project = ctx.projects[provider["id"]]
    epoch = next(p["epoch"] for p in state["providers"] if p["id"] == provider["id"])
    return {"project": project["id"], "workspace": project["workspaces"][0]["id"], "epoch": epoch, "generation": state["epoch"]}


def titled(title):
    """The keys of the listed sessions with this name."""
    return [s["key"] for s in api("/api/state")["sessions"] if s["title"] == title]


def recorded(sid, status, what, timeout=60):
    def check():
        row = schedule(sid)
        return row if row and row["lastStatus"] == status else None

    try:
        return wait_until(check, timeout=timeout, message="")
    except AssertionError:
        raise AssertionError(f"{what}: the schedule did not record {status}: {schedule(sid)}") from None


def check_queue_full(ctx, provider):
    """A run due while its session's queue holds its 32 prompts fails and sends nothing."""
    version = provider["version"]
    key = ctx.sessions[provider["id"]]
    known = {r["id"] for r in runs(key)}
    turn = marker(ctx, provider, "full-turn")
    mark = marker(ctx, provider, "full")
    fillers = [marker(ctx, provider, f"filler-{i}") for i in range(32)]
    gate = ctx.fixture.holds[turn] = threading.Event()
    path = session_path(key)
    added = []
    try:
        # A turn the fixture holds keeps the session running, so the queue waits.
        code, data = daemon_request(path + "/prompt", {**owner(ctx, provider), "requestID": os.urandom(16).hex(), "text": text(turn)})
        assert code == 202, (version, code, data)
        wait_seen(ctx, turn, what=f"{version}: the turn before a full queue")
        for filler in fillers:
            qid = os.urandom(16).hex()
            code, data = daemon_request(path + "/queue", {**owner(ctx, provider), "id": qid, "text": text(filler), "action": "add", "revision": 0})
            assert code == 204, (version, code, data)
            added.append(qid)
        sc = create_schedule(ctx, provider, {"session": key, "text": text(mark), "repeat": "once", "at": ms(3)})
        after = recorded(sc["id"], "failed", f"{version}: a run due on a full queue")
        assert after["lastDetail"] == QUEUE_FULL and after["lastAt"] == sc["next"] and not after["enabled"], after
        assert len(api(path + "/queue")) == 32 and ctx.fixture.seen[mark] == 0, (version, ctx.fixture.seen[mark])
    finally:
        listed = {q["id"]: q for q in api(path + "/queue")}
        for qid in added:
            if qid in listed:
                code, data = daemon_request(path + "/queue", {**owner(ctx, provider), "id": qid, "action": "remove", "revision": listed[qid]["revision"]})
                assert code == 204, (version, code, data)
        gate.set()
    wait_run_ended(key, known, f"{version}: the turn before a full queue")
    time.sleep(SETTLE)
    assert ctx.fixture.seen[mark] == 0 and all(ctx.fixture.seen[f] == 0 for f in fillers), (version, ctx.fixture.seen)
    assert api(path + "/queue") == []
    print(f"{version}: a run due on a full queue (32 prompts) failed with '{QUEUE_FULL}' and sent nothing", flush=True)


def check_refused_row(ctx, provider):
    """A new-session run whose queue row the registry refuses is tried again in the session it opened."""
    version = provider["version"]
    mark = marker(ctx, provider, "refused-row")
    title = f"{version} 기록 거절 예약"
    trigger = "schedule_suite_refuse_" + hashlib.sha256(mark.encode()).hexdigest()[:12]
    assert "'" not in mark
    # The Daemon's registry, in WAL mode: the trigger reaches its connections
    # at once. It refuses this run's row only.
    with contextlib.closing(sqlite3.connect(ROOT / "projects.sqlite", timeout=10)) as db:
        db.execute(f"CREATE TRIGGER {trigger} BEFORE INSERT ON prompt_queue WHEN instr(NEW.text, '{mark}') > 0 BEGIN SELECT RAISE(ABORT, 'refused by the schedule suite'); END")
        db.commit()
    try:
        sc = create_schedule(ctx, provider, {"provider": provider["id"], "agent": "build", "model": "fixture/local", "title": title, "text": text(mark), "repeat": "once", "at": ms(4)})
        first = wait_until(
            lambda: (row := schedule(sc["id"])) and row["lastStatus"] == "deferred" and row["lastDetail"] == ROW_RETRY and row["lastSession"] and row,
            timeout=60,
            message=f"{version}: a refused row was not recorded as deferred: {schedule(sc['id'])}",
        )
        opened = first["lastSession"]
        # Two more attempts (one each scheduleRetry) while the row is refused.
        time.sleep(SETTLE)
        again = schedule(sc["id"])
        assert again["lastStatus"] == "deferred" and again["lastSession"] == opened and again["next"] == sc["next"], again
        assert titled(title) == [opened], (version, titled(title), opened)
        assert ctx.fixture.seen[mark] == 0
    finally:
        with contextlib.closing(sqlite3.connect(ROOT / "projects.sqlite", timeout=10)) as db:
            db.execute(f"DROP TRIGGER IF EXISTS {trigger}")
            db.commit()
    after = recorded(sc["id"], "queued", f"{version}: a run whose row was refused")
    assert after["lastSession"] == opened, (after, opened)
    wait_seen(ctx, mark, what=f"{version}: a run whose row was refused")
    wait_run_ended(opened, set(), f"{version}: a run whose row was refused")
    settled_once(ctx, opened, mark, f"{version}: a run whose row was refused")
    assert titled(title) == [opened], (version, titled(title), opened)
    print(f"{version}: a refused queue row kept its run due in the one session it opened; written, the prompt ran there once", flush=True)


def restart_provider(provider):
    def ask(confirmation):
        current = next(p for p in api("/api/state")["providers"] if p["id"] == provider["id"])
        return daemon_request(f"/api/providers/{quote(provider['id'], safe='')}/restart", {"epoch": current["epoch"], "confirmation": confirmation}, timeout=120)

    code, data = ask("")
    if code == 409 and b"confirmation" in data:
        code, data = ask(json.loads(data)["confirmation"])
    return code, data


def check_provider_restarting(ctx, provider):
    """A run due while its Provider restarts waits for it and then runs once."""
    version = provider["version"]
    key = ctx.sessions[provider["id"]]
    known = {r["id"] for r in runs(key)}
    mark = marker(ctx, provider, "restarting")
    sc = create_schedule(ctx, provider, {"session": key, "text": text(mark), "repeat": "once", "at": ms(5)})
    # The new process cannot list its models for a while (each GET /api/model
    # answers 503, and the Daemon asks again every 200 ms), so the Provider
    # stays "restarting" past the due time. A rule holds at most 20 answers.
    for _ in range(3):
        code, data = daemon_request(
            "/ipc/test-model/native-faults",
            {"provider": provider["id"], "method": "GET", "path": "^/api/model$", "mode": "reject", "status": 503, "count": 20},
        )
        assert code == 204, (version, code, data)
    answer, seen = {}, []
    restart = threading.Thread(target=lambda: answer.update(result=restart_provider(provider)))
    restart.start()
    try:
        def queued():
            row = schedule(sc["id"])
            seen.append((row["lastStatus"], row["lastDetail"]))
            return row if row["lastStatus"] == "queued" else None

        wait_until(queued, timeout=120, message=f"{version}: a run due during a restart was not queued: {schedule(sc['id'])}")
    finally:
        restart.join(timeout=150)
        code, data = daemon_request("/ipc/test-model/native-faults", method="DELETE")
        assert code == 204, (code, data)
    assert answer.get("result", (0,))[0] == 200, (version, answer)
    assert ("deferred", PROVIDER_WAIT) in seen, (version, sorted(set(seen)))
    wait_until(attention_test.providers_ready, timeout=90, message=f"{version}: the Provider was not ready after its restart")
    wait_seen(ctx, mark, what=f"{version}: a run due during a restart")
    wait_run_ended(key, known, f"{version}: a run due during a restart")
    settled_once(ctx, key, mark, f"{version}: a run due during a restart")
    print(f"{version}: a run due while its Provider restarted waited ('{PROVIDER_WAIT}') and ran once after it", flush=True)


def admission(action, token):
    """Freeze or thaw the Daemon the way a release does."""
    for _ in range(100):
        code, data = daemon_request("/ipc/update/admission", {"action": action, "token": token})
        if code == 204:
            return
        # A request in progress holds the gate a moment.
        assert code == 409 and "진행 중" in data.decode(), (action, code, data)
        time.sleep(0.2)
    raise AssertionError(f"the Daemon could not {action}")


def check_update_hold(ctx):
    """While an update holds the Daemon, due runs wait, a new-session one opens
    nothing; after the thaw each runs once."""
    due = ms(6)
    cases = []
    for provider in ctx.providers:
        version = provider["version"]
        key = ctx.sessions[provider["id"]]
        mark = marker(ctx, provider, "held-existing")
        sc = create_schedule(ctx, provider, {"session": key, "text": text(mark), "repeat": "once", "at": due})
        cases.append((provider, mark, sc, key, "", {r["id"] for r in runs(key)}))
        mark = marker(ctx, provider, "held-new")
        title = f"{version} 업데이트 뒤 예약"
        sc = create_schedule(ctx, provider, {"provider": provider["id"], "agent": "build", "model": "fixture/local", "title": title, "text": text(mark), "repeat": "once", "at": due})
        cases.append((provider, mark, sc, "", title, set()))
    token = os.urandom(32).hex()
    admission("freeze", token)
    try:
        def held():
            rows = schedules()
            return all(rows[sc["id"]]["lastStatus"] == "deferred" and rows[sc["id"]]["lastDetail"] == UPDATE_WAIT for _, _, sc, _, _, _ in cases)

        wait_until(held, timeout=30, message=f"the due runs did not wait for the update: {[schedule(c[2]['id']) for c in cases]}")
        # More attempts while the Daemon is held.
        time.sleep(SETTLE)
        for provider, mark, sc, _key, title, _known in cases:
            row = schedule(sc["id"])
            assert row["lastStatus"] == "deferred" and row["lastSession"] == "" and row["enabled"] and row["next"] == due, row
            assert ctx.fixture.seen[mark] == 0, (provider["version"], mark)
            if title:
                assert titled(title) == [], (provider["version"], titled(title))
    finally:
        admission("thaw", token)
    for provider, mark, sc, key, title, known in cases:
        what = f"{provider['version']}: a run held by an update ({'new session' if title else 'existing session'})"
        after = recorded(sc["id"], "queued", what)
        key = key or after["lastSession"]
        wait_seen(ctx, mark, what=what)
        wait_run_ended(key, known, what)
        if title:
            assert titled(title) == [key], (what, titled(title), key)
    time.sleep(SETTLE)
    for provider, mark, sc, key, _title, _known in cases:
        key = key or schedule(sc["id"])["lastSession"]
        assert ctx.fixture.seen[mark] == 1 and len(user_messages(key, mark)) == 1, (provider["version"], mark, ctx.fixture.seen[mark])
    print(f"update hold: {len(cases)} due runs waited ('{UPDATE_WAIT}'), new-session ones opened nothing; after the thaw each ran once", flush=True)


def browser(ctx):
    """The 예약 screen in a browser (web/tests/schedule-live.pw.ts): one fresh
    idle session per pinned version. The spec makes, edits, turns off and on,
    runs now (first session only) and deletes its schedules through the UI,
    and starts from the empty state, so the API checks' schedules (each has
    done its part) are deleted first. Then it deletes the session of a
    schedule and sees the notice on 응답 필요, the overview and the card until
    the schedule points at another session; and it stops the second version's
    Provider, saves a new time for its new-session schedule in the edit
    dialog (the target stays) and starts the Provider again."""
    for sid in list(schedules()):
        code, data = daemon_request(schedule_path(sid), method="DELETE")
        assert code == 204, (sid, code, data)
    assert schedules() == {}, schedules()
    sessions = []
    for provider in ctx.providers:
        project = ctx.projects[provider["id"]]
        title = f"{provider['version']} 예약 화면"
        key = create_session(ctx, provider, title)
        wait_until(lambda key=key: (row := session_row(key)) and row["status"] == "idle", timeout=30, message=f"{provider['version']}: the browser's session is not idle")
        mark = marker(ctx, provider, "browser")
        sessions.append(
            {
                "provider": provider["id"],
                "version": provider["version"],
                "key": key,
                "title": title,
                "project": project["id"],
                "workspace": project["workspaces"][0]["id"],
                "mark": mark,
                "text": text(mark),
            }
        )
    live = json.dumps({"marker": MARKER, "sessions": sessions})
    subprocess.run(
        ["pnpm", "-C", "web", "exec", "playwright", "test", "tests/schedule-live.pw.ts", "--output", str(ROOT / "playwright")],
        check=True,
        cwd=SCRIPTS.parent,
        env={**os.environ, "EZ_CODE_TEST_SCHEDULE": "1", "EZ_SCHEDULE_LIVE": live},
    )
    # 지금 실행 reached the model once for the first session; the second
    # session's schedule (daily, twelve hours away) never ran; the spec left none.
    first, *rest = sessions
    assert ctx.fixture.seen[first["mark"]] == 1, (first["mark"], ctx.fixture.seen[first["mark"]])
    for other in rest:
        assert ctx.fixture.seen[other["mark"]] == 0, (other["mark"], ctx.fixture.seen[other["mark"]])
    assert schedules() == {}, schedules()
    assert attention_test.providers_ready(), "the spec left a Provider that is not ready"
    print(
        "browser: the 예약 screen made, edited, switched, ran and deleted schedules on desktop and phone; a deleted "
        "target showed its notice until the schedule was pointed elsewhere; a stopped Provider's schedule was edited and saved",
        flush=True,
    )


def restart(stop_only=False):
    subprocess.run([SCRIPTS / "dev", "stop-all"], check=True)
    if stop_only:
        return
    start()


def start():
    subprocess.run([SCRIPTS / "dev", "start"], check=True)
    wait_until(attention_test.providers_ready, timeout=90, message="The Providers were not ready after the Daemon started")


def check_restart_and_missed(ctx):
    """One Daemon restart for every version: a run due after the stop runs
    once after the start; runs moved more than two minutes before the start
    are missed."""
    pending, repeating, missed = [], [], []
    for provider in ctx.providers:
        key = ctx.sessions[provider["id"]]
        mark = marker(ctx, provider, "restart")
        due = ms(40)
        sc = create_schedule(ctx, provider, {"session": key, "text": text(mark), "repeat": "once", "at": due})
        pending.append((provider, key, mark, sc, {r["id"] for r in runs(key)}))
        # In a session of its own: such a schedule leaves out a run while the
        # session is at work.
        often = marker(ctx, provider, "often")
        apart = create_session(ctx, provider, f"{provider['version']} 간격 예약")
        sc = create_schedule(ctx, provider, {"session": apart, "text": text(often), "repeat": "interval", "every": 5, "minute": 0, "maxRuns": 2})
        assert sc["next"] > ms(240), sc
        repeating.append((provider, often, sc))
        for repeat in ("once", "daily"):
            mmark = marker(ctx, provider, "missed-" + repeat)
            body = {"session": key, "text": text(mmark), "repeat": repeat}
            body.update({"at": ms(3600)} if repeat == "once" else {"minute": far_minute(ctx)})
            missed.append((provider, mmark, create_schedule(ctx, provider, body)))
    restart(stop_only=True)
    past = ms(-300)
    with sqlite3.connect(ROOT / "projects.sqlite") as db:
        for _, _, sc in missed:
            db.execute("UPDATE prompt_schedules SET next=?, at=CASE WHEN repeat='once' THEN ? ELSE at END WHERE id=?", (past, past, sc["id"]))
        # Five minutes are long to wait for: the first of them comes sooner.
        # v0.11.0 runs a row by next, so what it does not know is kept in due.
        soon = ms(45)
        for _, _, sc in repeating:
            assert db.execute("UPDATE prompt_schedules SET due=?, at=? WHERE id=? AND next=0 AND due=?", (soon, soon, sc["id"], sc["next"])).rowcount == 1, sc
    stopped_at = time.time()
    start()
    print(f"Daemon restarted in {time.time() - stopped_at:.1f}s", flush=True)
    for provider, key, mark, _sc, known in pending:
        version = provider["version"]
        wait_seen(ctx, mark, what=f"{version}: a run due across a restart")
        wait_run_ended(key, known, f"{version}: a run due across a restart")
    for provider, key, mark, sc, _known in pending:
        settled_once(ctx, key, mark, f"{provider['version']}: a run due across a restart")
        after = schedule(sc["id"])
        assert after["lastStatus"] == "queued" and not after["enabled"], after
    for provider, often, sc in repeating:
        what = f"{provider['version']}: a run every five minutes across a restart"
        wait_seen(ctx, often, what=what)
        after = recorded(sc["id"], "queued", what)
        assert after["lastAt"] == soon and after["runs"] == 1 and after["enabled"] and after["next"] == soon + 5 * 60_000, after
    for provider, _mark, sc in missed:
        after = wait_until(lambda sid=sc["id"]: (row := schedule(sid)) and row["lastStatus"] and row, timeout=30, message=f"{provider['version']}: no result")
        assert after["lastStatus"] == "missed" and after["lastAt"] == past, after
        assert after["lastDetail"] == "Daemon이 꺼져 있던 동안 실행 시각이 지났습니다.", after
        if sc["repeat"] == "once":
            assert not after["enabled"] and after["next"] == 0, after
        else:
            assert after["enabled"] and after["next"] > time.time() * 1000, after
    time.sleep(SETTLE)
    for provider, mark, _sc in missed:
        assert ctx.fixture.seen[mark] == 0, (provider["version"], mark, ctx.fixture.seen[mark])
    for provider, often, _sc in repeating:
        assert ctx.fixture.seen[often] == 1, (provider["version"], often, ctx.fixture.seen[often])
    events = api("/api/diagnostics")["events"]
    codes = Counter(e["code"] for e in events)
    assert codes["schedule.missed"] >= len(missed), codes
    for e in events:
        assert TAG not in e["message"], e
    print(
        f"Daemon restart: {len(pending)} runs due after the stop ran once each after the start, {len(repeating)} of a schedule "
        f"for every five minutes too, which then were due five minutes later; "
        f"{len(missed)} runs due more than two minutes before it were missed and not run",
        flush=True,
    )


def project_path(project):
    return "/api/projects/" + quote(project["id"], safe="")


def put_worktree_away(project):
    """Archive the one Worktree a schedule made here. Its session leaves the
    list with it, and what the task says about it stays."""
    trees = "/api/workspaces/" + quote(project["workspaces"][0]["id"], safe="") + "/managed-worktrees"
    (tree,) = api(trees)["items"]
    assert tree["status"] == "ready", tree
    revision = api(f"{trees}/{tree['id']}/review")["revision"]
    assert api(f"{trees}/{tree['id']}/reclaim", {"revision": revision})["status"] == "archived"
    state = api("/api/state")
    (now,) = (p for p in state["projects"] if p["id"] == project["id"])
    assert [w["id"] for w in now["workspaces"]] == [project["workspaces"][0]["id"]], now
    assert not [s["key"] for s in state["sessions"] if s["workspace"] == tree["workspace"]], tree
    task = api(project_path(project) + "/tasks/1")
    assert task["status"] == "review" and ("workspace", tree["directory"]) in [(link["kind"], link["target"]) for link in task["links"]], task


def check_unregister_and_delete(ctx):
    kept = len(schedules())
    for provider in ctx.providers:
        project = ctx.projects[provider["id"]]
        mine = sorted("schedule:" + sid for sid, sc in schedules().items() if sc["project"] == project["id"])
        found = api(project_path(project) + "/removal")
        (block,) = found["blocks"]
        assert block["kind"] == "worktree" and block["workspace"], block
        assert mine and sorted(item["id"] for item in found["clears"]) == mine, (found, mine)
        put_worktree_away(project)
        found = api(project_path(project) + "/removal")
        assert found["blocks"] == [] and len(found["clears"]) == len(mine), found
        # A page of v0.14.2 cannot show what would go, so it is told.
        code, data = daemon_request(project_path(project), method="DELETE")
        assert code == 409 and f"예약 {len(mine)}개" in data.decode(), (code, data.decode())
        # Nor does anything go that the user has not seen.
        code, data = daemon_request(project_path(project) + "/removal", {"workspace": "", "clear": mine[1:]})
        assert code == 409 and len(json.loads(data)["removal"]["clears"]) == len(mine), (code, data)
    assert len(schedules()) == kept, "a refusal took schedules along"
    # mine and project are of the last Provider now.
    code, data = daemon_request(project_path(project) + "/removal", {"workspace": "", "clear": mine})
    assert code == 204, (code, data)
    assert len(schedules()) == kept - len(mine) and project["id"] not in {p["id"] for p in api("/api/state")["projects"]}
    print("unregister: waits for a schedule's Worktree, says which schedules go, and takes along the ones the user saw", flush=True)
    for sid in list(schedules()):
        code, data = daemon_request(schedule_path(sid), method="DELETE")
        assert code == 204, (sid, code, data)
        code, _ = daemon_request(schedule_path(sid), method="DELETE")
        assert code == 404, (sid, code)
    assert schedules() == {}, schedules()
    print("delete: every schedule removed; deleting again answers 404", flush=True)


def git_workspace(directory):
    """Make a fixture workspace a Git repository with one commit, so a turn
    in it gets a checkpoint, as in a user's project."""
    env = {"PATH": os.environ["PATH"], "GIT_CONFIG_GLOBAL": "/dev/null", "GIT_CONFIG_NOSYSTEM": "1"}
    commit = ("-c", "user.name=fixture", "-c", "user.email=fixture@localhost", "commit", "-qm", "fixture")
    for words in (("init", "-q", "-b", "main"), ("add", "--", "fixture.txt"), commit):
        subprocess.run(["git", *words], env=env, cwd=directory, check=True)


def run(fixture):
    features = api("/ipc")["features"]
    assert "schedule-v1" in features, features
    providers = sorted(api("/api/state")["providers"], key=lambda p: tuple(int(part) for part in p["version"].split(".")))
    assert [p["version"] for p in providers] == [row["version"] for row in every_pin_registered()], [p["version"] for p in providers]
    listing = api("/api/schedules")
    assert listing["schedules"] == [] and isinstance(listing["timezone"], str) and isinstance(listing["offset"], int), listing
    print(f"Daemon time zone {listing['timezone'] or '(unnamed)'}, offset {listing['offset']} min", flush=True)
    ctx = SimpleNamespace(fixture=fixture, providers=providers, projects={}, sessions={}, created=[], offset=listing["offset"])
    for provider in providers:
        workspace = ROOT / f"attention-{provider['id']}"
        git_workspace(workspace)
        ctx.projects[provider["id"]] = api("/api/projects", accepted({"directory": str(workspace)}))
        check_existing_session(ctx, provider)
        check_new_session(ctx, provider)
        check_task(ctx, provider)
        check_off(ctx, provider)
        check_run_now(ctx, provider)
        check_queue_full(ctx, provider)
        check_refused_row(ctx, provider)
        check_provider_restarting(ctx, provider)
    check_update_hold(ctx)
    browser(ctx)
    check_restart_and_missed(ctx)
    check_unregister_and_delete(ctx)


def main():
    if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
        raise SystemExit("Use ./scripts/test-stack schedule in a private test instance")
    os.umask(0o077)
    with ThreadingHTTPServer(("127.0.0.1", 0), FixtureModel) as fixture:
        fixture.providers = attention_test.fixture_providers()
        fixture.lock = threading.Lock()
        fixture.seen = Counter()
        fixture.holds = {}
        fixture.efforts = {}
        attention_test.configure(fixture.server_port, variants=[VARIANT])
        thread = threading.Thread(target=fixture.serve_forever, daemon=True)
        thread.start()
        try:
            start()
            run(fixture)
        finally:
            fixture.shutdown()
            thread.join()
    print("Scheduled prompts ran once on every pinned provider.", flush=True)


if __name__ == "__main__":
    main()
