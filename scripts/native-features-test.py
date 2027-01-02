#!/usr/bin/env python3
"""Native session features on every pinned OpenCode serve binary the instance registered.

A retry the Native schedules after a rate limit, a shell tool's live output
(including a burst larger than one read), which files its tools say they
changed, moving a blocking shell to the background (and the update readiness
and unregister checks while it runs), a manual compaction that ends and one
that fails, MCP changes, and leaving a Project whose Provider was stopped in the
middle of a command, and one whose folder was deleted.

Run by the `native` suite of scripts/test-stack on an isolated instance with
the test model control on. A fixture model in this process answers each
scenario; the browser check (web/tests/native-live.pw.ts) runs at the end
while it still answers.
"""

import http.client
import importlib.util
import json
import os
import shutil
import subprocess
import sys
import threading
import time
from collections import Counter
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import quote, urlencode

SCRIPTS = Path(__file__).resolve().parent
REPO = SCRIPTS.parent
sys.path.insert(0, str(SCRIPTS))
from instance import (ISOLATED, ROOT, DaemonConnection, accepted, daemon_request, leave, registered_providers, removal,  # noqa: E402
                      wait_until, wait_update_ready)
from instance import daemon_json as api  # noqa: E402


def load(name, file):
    spec = importlib.util.spec_from_file_location(name, SCRIPTS / file)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


history_test = load("history_test", "history-test.py")
MCP_FIXTURE = SCRIPTS / "mcp-fixture-server.py"
MARKER = "ez native live"
SCENARIOS = ("plain", "retry", "progress", "background", "burst", "toolfail", "changes")
REPLY = "The native live check finished."
SUMMARY = "Native live summary: plain, retry, progress, background and burst turns."
RETRY_AFTER = 6
COMMANDS = {
    "progress": "for i in 1 2 3 4 5 6; do echo probe-$i; sleep 1; done",
    "background": "sleep 30; echo bg-done",
    # Larger than one 64 KiB read, then a marker the tail must end with.
    "burst": "head -c 150000 /dev/zero | tr '\\0' x | fold -w 100; echo BURST-END; sleep 4",
}
FEATURES = {"session-compact-v1", "session-background-v1", "session-activity-v1"}
# The calls of the toolfail turn, one per model turn, and how each ends in
# Native: a read of a file that is not there fails, a shell command that exits
# with 3 succeeds (its exit code is part of the result), and a read whose
# arguments do not match the tool's schema fails. Each builds its arguments
# from the workspace and the tool's schema; check_toolfail reads what Native
# made of each.
TOOL_FAILURES = (
    ("read", "failed", lambda workspace, schema: {path_key(schema): str(workspace / "missing-file.txt")}),
    ("shell", "success", lambda workspace, schema: shell_args(schema, "echo toolfail-before; exit 3", "native toolfail")),
    ("read", "failed", lambda workspace, schema: {"offset": "not a number"}),
)

# The calls of the changes turn for each model, one per model turn, and what the
# conversation must say each changed (path, what, lines added and deleted), or
# the code its command ended with. OpenCode offers patch in place of edit and
# write to models it takes for a GPT.
GPT = "gpt-5-local"
CHANGES = {
    "local": (
        ("write", {"path": "changes/new.txt", "content": "one\ntwo\n"}, [("changes/new.txt", "add", 2, 0)]),
        ("write", {"path": "changes/new.txt", "content": "one\ntwo\nthree\n"}, [("changes/new.txt", "change", None, None)]),
        ("edit", {"path": "changes/new.txt", "oldString": "two", "newString": "TWO\nand a half"}, [("changes/new.txt", "change", 2, 1)]),
        ("shell", {"command": "exit 3", "description": "fails"}, 3),
    ),
    GPT: (
        ("patch", {"patchText": "*** Begin Patch\n*** Add File: changes/added.txt\n+a\n+b\n*** Update File: changes/old.txt\n@@\n-before\n+after\n"
                                "*** Delete File: changes/gone.txt\n*** Update File: changes/from.txt\n*** Move to: changes/to.txt\n@@\n-here\n+there\n*** End Patch"},
         [("changes/added.txt", "add", 2, 0), ("changes/old.txt", "change", 1, 1), ("changes/gone.txt", "delete", 0, 1), ("changes/to.txt", "change", 1, 1)]),
    ),
}


def path_key(schema):
    """The name the read tool's schema gives the path ("filePath" before V2)."""
    properties = schema.get("properties") or {}
    return next((key for key in ("path", "filePath") if key in properties), "path")


def shell_args(schema, command, description):
    """Arguments for the shell tool, under the names its schema gives them."""
    args = {}
    for key in schema.get("properties") or {}:
        if key in ("command", "cmd"):
            args[key] = command
        elif key == "description":
            args[key] = description
    return args or {"command": command}


class Fixture(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def answer(self, status, value, headers=None):
        data = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        for k, v in (headers or {}).items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        server = self.server
        provider = self.path.split("/", 2)[1]
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = body.get("messages") or []
        users = [i for i, m in enumerate(messages) if m.get("role") == "user"]
        latest = str(messages[users[-1]].get("content")) if users else ""
        scenario = next((name for name in SCENARIOS if f"{MARKER} {provider} {name}" in latest), None)
        after = messages[users[-1] + 1 :] if users else []
        tool_results = [m for m in after if m.get("role") == "tool"]
        tools = {}
        for tool in body.get("tools") or []:
            fn = tool.get("function") or {}
            tools[fn.get("name")] = fn.get("parameters") or {}
        with server.lock:
            server.sequence += 1
            sequence = server.sequence
            # Each prompt (its count of user messages) is rate limited once.
            first = (provider, scenario, len(users)) not in server.seen
            server.seen[(provider, scenario, len(users))] += 1
            failing = server.fail_compaction.get(provider, False)
        if scenario == "retry" and first:
            self.answer(429, {"error": {"message": "Fixture rate limited", "type": "rate_limit_error"}}, {"Retry-After": str(RETRY_AFTER)})
            return
        shell = next((name for name in ("bash", "shell") if name in tools), None)
        call = None
        if scenario == "toolfail" and len(tool_results) < len(TOOL_FAILURES):
            # One call per turn, each answered with its result before the next.
            name, _, arguments = TOOL_FAILURES[len(tool_results)]
            name = shell if name == "shell" else name
            args = arguments(server.toolfail[provider], tools.get(name) or {})
            call = {"index": 0, "id": f"call_fail_{sequence}", "type": "function", "function": {"name": name, "arguments": json.dumps(args)}}
        elif scenario == "changes" and len(tool_results) < len(CHANGES[body["model"]]):
            name, args, _ = CHANGES[body["model"]][len(tool_results)]
            call = {"index": 0, "id": f"call_change_{sequence}", "type": "function", "function": {"name": name, "arguments": json.dumps(args)}}
        elif scenario in COMMANDS and not tool_results and shell:
            args = shell_args(tools[shell], COMMANDS[scenario], f"native {scenario}")
            call = {"index": 0, "id": f"call_live_{sequence}", "type": "function", "function": {"name": shell, "arguments": json.dumps(args)}}
        text = REPLY
        if scenario is None and users:
            # A compaction or a title request: fill the headings the prompt
            # names, one line each, unless this Provider's compaction must fail.
            text = SUMMARY
            prompt_text = "\n".join(str(m.get("content")) for m in messages if m.get("role") == "user")
            headings = []
            for line in prompt_text.splitlines():
                stripped = line.strip()
                if stripped.startswith("#") and stripped not in headings:
                    headings.append(stripped)
            if headings and not failing:
                text = "\n\n".join(f"{h}\n- {SUMMARY}" for h in headings)
        if not body.get("stream"):
            self.answer(200, {"id": f"c-{sequence}", "object": "chat.completion", "created": 1, "model": body.get("model"),
                              "choices": [{"index": 0, "message": {"role": "assistant", "content": text}, "finish_reason": "stop"}]})
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()

        def send(delta, finish=None):
            chunk = {"id": f"c-{sequence}", "object": "chat.completion.chunk", "created": 1, "model": body.get("model"),
                     "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())

        try:
            send({"role": "assistant"})
            if call:
                send({"tool_calls": [call]})
                send({}, "tool_calls")
            else:
                for piece in (text[: len(text) // 2], text[len(text) // 2 :]):
                    send({"content": piece})
                send({}, "stop")
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            pass


def configure(port):
    registrations = ROOT / "providers.json"
    providers = json.loads(registrations.read_text())
    for provider in providers:
        base = f"http://127.0.0.1:{port}/{provider['id']}/v1"
        assert provider["protocol"] == "v2", provider
        config = {
            "model": "fixture/local",
            "update": "disable",
            "share": "disabled",
            "automations": False,
            "permissions": [{"action": "*", "resource": "*", "effect": "allow"}],
            "providers": {
                "fixture": {
                    "name": "Native live fixture",
                    "package": "@opencode/ai/providers/openai-compatible",
                    "settings": {"baseURL": base},
                    "models": {"local": {}, GPT: {}},
                }
            },
        }
        path = Path(provider["profile"]) / "config/native-live-fixture.json"
        with path.open("x") as target:
            json.dump(config, target)
        provider["nativeConfig"] = str(path)
    registrations.write_text(json.dumps(providers))


class Stream:
    """The Daemon's SSE for one session (and the global events), in a thread."""

    def __init__(self, key):
        self.key = key
        self.events = []
        self.lock = threading.Lock()
        self.connection = DaemonConnection("daemon", timeout=600)
        self.connection.request("GET", "/api/events?" + urlencode({"session": key}))
        self.response = self.connection.getresponse()
        assert self.response.status == 200, self.response.status
        self.thread = threading.Thread(target=self.read, daemon=True)
        self.thread.start()

    def read(self):
        frame = {}
        try:
            while True:
                line = self.response.readline()
                if not line:
                    return
                line = line.decode().rstrip("\n")
                if not line:
                    if "event" in frame and "data" in frame:
                        try:
                            data = json.loads(frame["data"])
                        except ValueError:
                            data = frame["data"]
                        with self.lock:
                            self.events.append((time.time(), frame["event"], data))
                    frame = {}
                elif not line.startswith(":"):
                    name, _, value = line.partition(": ")
                    frame[name] = value
        except (OSError, ValueError, AttributeError):
            # Closed by close(): http.client drops its file under the read.
            return

    def mark(self):
        with self.lock:
            return len(self.events)

    def since(self, mark, kind=None):
        with self.lock:
            return [(t, k, d) for t, k, d in self.events[mark:] if kind is None or k == kind]

    def close(self):
        self.connection.close()


class NativeStream:
    """The Provider's own event stream (/api/event), read beside the Daemon's subscription."""

    def __init__(self, native):
        self.events = []
        self.lock = threading.Lock()
        self.connection = http.client.HTTPConnection("127.0.0.1", native.port, timeout=600)
        headers = {name: value for name, value in native.headers.items() if name != "Content-Type"}
        self.connection.request("GET", "/api/event", headers=headers)
        self.response = self.connection.getresponse()
        assert self.response.status == 200, self.response.status
        self.thread = threading.Thread(target=self.read, daemon=True)
        self.thread.start()

    def read(self):
        data = []
        try:
            while True:
                line = self.response.readline()
                if not line:
                    return
                line = line.decode().rstrip("\n")
                if line.startswith("data:"):
                    data.append(line[5:].lstrip())
                    continue
                if line or not data:
                    continue
                try:
                    event = json.loads("\n".join(data))
                except ValueError:
                    event = None
                data = []
                if isinstance(event, dict):
                    with self.lock:
                        self.events.append(event)
        except (OSError, ValueError, AttributeError):
            return

    def of(self, session):
        with self.lock:
            return [e for e in self.events if (e.get("data") or {}).get("sessionID") == session]

    def close(self):
        self.connection.close()


def session_path(key):
    return "/api/sessions/" + quote(key, safe="")


def session_row(key):
    return next((s for s in api("/api/state")["sessions"] if s["key"] == key), None)


def runs(key):
    return [e for e in api(session_path(key) + "/execution")["items"] if e["kind"] == "run"]


def prompt(provider, key, scenario):
    api(session_path(key) + "/prompt", {"text": f"{MARKER} {provider['id']} {scenario}"})


def run_ids(key):
    return {r["id"] for r in runs(key)}


def wait_run_end(key, known, timeout=90):
    def ended():
        fresh = [r for r in runs(key) if r["id"] not in known and r["status"] in ("succeeded", "failed", "interrupted")]
        return fresh[0] if fresh else None

    return wait_until(ended, timeout=timeout, message=f"{key}: no run ended")


def timeline_parts(key):
    detail = api(session_path(key) + "/messages?timeline=1")
    return [p for m in detail.get("messages", []) for p in (m.get("parts") or [])]


def tool_updates(stream, mark, key):
    return [d for _, _, d in stream.since(mark, "tool-update") if d.get("key") == key]


def check_retry(provider, key, stream):
    mark = stream.mark()
    known = run_ids(key)
    started = time.time() * 1000
    prompt(provider, key, "retry")
    row = wait_until(lambda: (r := session_row(key)) and r.get("retry") and r, timeout=40, message="no retry shown")
    retry = row["retry"]
    assert retry["attempt"] == 2 and retry["status"] == 429 and retry["kind"] == "provider.rate-limit", retry
    assert retry["message"] == "Fixture rate limited", retry
    # The Native's own clock: Retry-After from the request's failure.
    assert started + (RETRY_AFTER - 1) * 1000 <= retry["at"] <= time.time() * 1000 + RETRY_AFTER * 1000 + 2000, (started, retry)
    announced = [d for _, _, d in stream.since(mark, "session") if d.get("key") == key and d.get("retry")]
    assert announced and announced[0]["retry"]["attempt"] == 2, announced
    run = wait_run_end(key, known, 60)
    assert run["status"] == "succeeded", run
    assert "retry" not in session_row(key)
    return {"attempt": retry["attempt"], "waitMs": retry["at"] - started}


def check_progress(provider, key, stream):
    mark = stream.mark()
    known = run_ids(key)
    prompt(provider, key, "progress")
    run = wait_run_end(key, known, 60)
    assert run["status"] == "succeeded", run
    updates = tool_updates(stream, mark, key)
    running = [u for u in updates if u["status"] == "running"]
    assert running, updates
    first = running[0]
    assert "output" not in first and first["summary"] == COMMANDS["progress"], first
    assert first["name"] in ("shell", "bash") and first["call"] and first["messageID"], first
    outputs = [u["output"] for u in running if u.get("output")]
    assert any("probe-1" in o for o in outputs) and any("probe-3" in o for o in outputs), outputs
    assert len(set(outputs)) >= 2, outputs
    times = [t for t, _, d in stream.since(mark, "tool-update") if d.get("key") == key and d.get("status") == "running" and d.get("output")]
    # Pairs of neighbours: the shifted copy is one shorter by design.
    gaps = [b - a for a, b in zip(times, times[1:], strict=False)]
    assert all(g >= 0.5 for g in gaps), gaps
    final = updates[-1]
    assert final["status"] == "completed" and "probe-6" in final.get("output", ""), final
    assert {u["call"] for u in updates} == {first["call"]} and {u["name"] for u in updates} == {first["name"]}, updates
    # History has the same call, finished: the browser's live part gives way to it.
    part = next((p for p in timeline_parts(key) if p.get("call") == first["call"]), None)
    assert part and part.get("status") == "completed" and part.get("name") == first["name"], part
    return {"tool": first["name"], "updates": len(updates), "outputs": len(set(outputs))}


def check_toolfail(provider, key, stream, native, workspace, fixture):
    """Tool calls that fail in the real process: what Native sends, and what the Daemon shows of it.

    The fixture model makes the calls of TOOL_FAILURES one turn after another.
    Native's own stream says which of them failed; each failed call must reach
    the screen at once (tool-update) with its tool's name and Native's error
    text, and be a failed step of the run.
    """
    session = key.split("~", 1)[1]
    with fixture.lock:
        fixture.toolfail[provider["id"]] = workspace
    side = NativeStream(native)
    mark = stream.mark()
    known = run_ids(key)
    try:
        prompt(provider, key, "toolfail")
        run = wait_run_end(key, known, 90)
        assert run["status"] == "succeeded", run
        events = side.of(session)
    finally:
        side.close()
    calls = {}
    for e in events:
        kind, data = e.get("type", ""), e.get("data") or {}
        if not kind.startswith("session.tool.") or not data.get("id"):
            continue
        call = calls.setdefault(data["id"], {"types": []})
        call["types"].append(kind)
        if kind == "session.tool.input.started":
            call["name"] = data.get("name")
        elif kind in ("session.tool.success", "session.tool.failed"):
            call["outcome"], call["event"] = kind, e
    assert len(calls) == len(TOOL_FAILURES), {c: v["types"] for c, v in calls.items()}
    outcomes = [("shell" if v.get("name") == "bash" else v.get("name"), v.get("outcome", "").removeprefix("session.tool.")) for v in calls.values()]
    assert outcomes == [(name, outcome) for name, outcome, _ in TOOL_FAILURES], outcomes
    updates = tool_updates(stream, mark, key)
    steps = {item["part"]: item for item in api(session_path(key) + "/execution")["items"] if item["kind"] == "tool"}
    parts = {p.get("call"): p for p in timeline_parts(key)}
    shapes = []
    for ident, call in calls.items():
        data = call["event"]["data"]
        shapes.append({"name": call["name"], "outcome": call["outcome"].removeprefix("session.tool."), "fields": sorted(data),
                       **({"error": data["error"], "executed": data.get("executed")} if call["outcome"] == "session.tool.failed" else {})})
        if call["outcome"] != "session.tool.failed":
            continue
        message = data["error"]["message"]
        assert isinstance(message, str) and message, data
        shown = [u for u in updates if u.get("call") == ident]
        assert shown and shown[-1]["status"] == "error", (ident, shown)
        assert shown[-1]["name"] == call["name"] and shown[-1].get("error") == message[:1024], (ident, call["name"], message, shown[-1])
        assert steps.get(ident, {}).get("status") == "failed", (ident, steps.get(ident))
        assert parts.get(ident, {}).get("status") == "error", (ident, parts.get(ident))
    return shapes


def check_changes(provider, project, workspace):
    """What the tools of the real process changed, as the conversation tells it."""
    (workspace / "changes").mkdir()
    for name, text in (("old", "before\n"), ("gone", "bye\n"), ("from", "here\n")):
        (workspace / f"changes/{name}.txt").write_text(text)
    told = {}
    for model, calls in CHANGES.items():
        key = api("/api/sessions", {"provider": provider["id"], "project": project["id"], "workspace": project["workspaces"][0]["id"], "model": f"fixture/{model}", "agent": "build", "title": f"{provider['version']} changes {model}"})["key"]
        prompt(provider, key, "changes")
        assert wait_run_end(key, set())["status"] == "succeeded"
        parts = [p for p in timeline_parts(key) if p["kind"] == "tool"]
        assert [p["name"] for p in parts] == [name for name, _, _ in calls], parts
        for part, (name, _, want) in zip(parts, calls, strict=True):
            files = [(f["path"], f["what"], f.get("added"), f.get("deleted")) for f in part.get("files") or []]
            assert (part.get("exit") if isinstance(want, int) else files) == want, (name, part)
            # Each file is in the diff too, except one that was written over.
            shown = [path for path, _, added, _ in files if added is not None]
            assert all(path in part["diff"] for path in shown) and bool(part.get("diff")) == bool(shown), part
        told[model] = len(parts)
    return told


def check_burst(provider, key, stream, native, workspace):
    mark = stream.mark()
    known = run_ids(key)
    location = {"location[directory]": str(workspace)}
    prompt(provider, key, "burst")

    def running_shell():
        for shell in native.request("GET", "/api/shell?" + urlencode(location)) or []:
            if shell["status"] == "running" and shell["command"] == COMMANDS["burst"]:
                return shell
        return None

    shell = wait_until(running_shell, timeout=30, message="the burst shell did not run")
    # Native's output reads: the cursor is a byte offset, size the total.
    wait_until(lambda: native.request("GET", f"/api/shell/{shell['id']}/output?" + urlencode({**location, "cursor": 0, "limit": 1}))["size"] > 150000,
               timeout=10, message="the burst did not reach the file")
    one = native.request("GET", f"/api/shell/{shell['id']}/output?" + urlencode({**location, "cursor": 0, "limit": 1000}))
    assert len(one["output"].encode()) == one["cursor"] == 1000 and one["size"] > 150000, {k: one[k] for k in ("cursor", "size", "truncated")}
    two = native.request("GET", f"/api/shell/{shell['id']}/output?" + urlencode({**location, "cursor": one["cursor"], "limit": 1000}))
    assert two["cursor"] == 2000 and len(two["output"].encode()) == 1000, two["cursor"]
    end = native.request("GET", f"/api/shell/{shell['id']}/output?" + urlencode({**location, "cursor": one["size"] - 20, "limit": 1000}))
    assert end["output"].endswith("BURST-END\n") and end["cursor"] == one["size"] == end["size"], {k: end[k] for k in ("cursor", "size")}
    run = wait_run_end(key, known, 60)
    assert run["status"] == "succeeded", run
    running = [u for u in tool_updates(stream, mark, key) if u["status"] == "running" and u.get("output")]
    assert running and all(len(u["output"]) <= 2048 for u in running), [len(u["output"]) for u in running]
    assert any(u["output"].endswith("BURST-END\n") for u in running), [u["output"][-40:] for u in running]
    return {"size": one["size"], "updates": len(running)}


def readiness():
    return api("/ipc/update-readiness")


def check_background(provider, key, stream, project):
    mark = stream.mark()
    known = run_ids(key)
    prompt(provider, key, "background")
    running = wait_until(
        lambda: next((u for u in tool_updates(stream, mark, key) if u["status"] == "running" and u["summary"] == COMMANDS["background"]), None),
        timeout=30, message="the background shell did not show as running")
    assert "output" not in running, running
    blocked = readiness()
    assert not blocked["ready"] and any("명령 1개 실행 중" in b for b in blocked["blockers"]), blocked
    code, body = daemon_request(session_path(key) + "/background", method="POST")
    assert code == 204, (code, body)
    moved = time.time()
    wait_run_end(key, known, 15)
    assert time.time() - moved < 10, time.time() - moved
    final = [u for u in tool_updates(stream, mark, key) if u["call"] == running["call"] and u["status"] != "running"]
    assert final and final[-1]["status"] == "completed" and "background" in final[-1].get("output", "").lower(), final
    # The command runs on: updates and unregistering wait for it.
    still = readiness()
    assert not still["ready"] and any("명령 1개 실행 중" in b for b in still["blockers"]), still
    code, body = daemon_request(f"/api/projects/{project['id']}", method="DELETE")
    assert code == 409 and "명령 1개 실행 중" in body.decode(), (code, body.decode())
    # When it ends, Native runs the session again with its result.
    known = run_ids(key)
    wait_run_end(key, known, 60)
    wait_until(lambda: readiness()["ready"], timeout=30, message="readiness stayed blocked after the command ended")
    # With nothing blocking, moving to the background does nothing.
    before = run_ids(key)
    code, body = daemon_request(session_path(key) + "/background", method="POST")
    assert code == 204, (code, body)
    time.sleep(1.5)
    assert run_ids(key) == before and session_row(key)["status"] not in ("running", "busy"), session_row(key)
    return {"seconds": round(time.time() - moved, 1), "blocked": [b for b in blocked["blockers"] if "명령" in b]}


def check_compaction(provider, key, stream, fixture):
    mark = stream.mark()
    code, body = daemon_request(session_path(key) + "/compact", {})
    assert code == 202, (code, body)
    answer = json.loads(body)
    assert answer["id"].startswith("msg_"), answer
    row = wait_until(lambda: (r := session_row(key)) and (r.get("compaction") or {}).get("state") == "ended" and r, timeout=40, message="the compaction did not end")
    compaction = row["compaction"]
    assert compaction["reason"] == "manual" and 0 < compaction["started"] <= compaction["ended"], compaction
    states = [d["compaction"]["state"] for _, _, d in stream.since(mark, "session") if d.get("key") == key and d.get("compaction")]
    assert states[:1] == ["running"] and states[-1] == "ended", states
    kinds = [p.get("kind") for p in timeline_parts(key)]
    assert "compaction" in kinds, kinds
    # Refused while a run is on; nothing reaches Native.
    known = run_ids(key)
    prompt(provider, key, "progress")
    wait_until(lambda: session_row(key)["status"] in ("running", "busy"), timeout=20, message="the run did not start")
    code, body = daemon_request(session_path(key) + "/compact", {})
    assert code == 409 and "실행 중에는 대화를 압축할 수 없습니다." in body.decode(), (code, body.decode())
    wait_run_end(key, known, 60)
    assert "compaction" not in session_row(key)
    # A summary that does not follow the template: the compaction fails.
    with fixture.lock:
        fixture.fail_compaction[provider["id"]] = True
    try:
        code, body = daemon_request(session_path(key) + "/compact", {})
        assert code == 202, (code, body)
        row = wait_until(lambda: (r := session_row(key)) and (r.get("compaction") or {}).get("state") == "failed" and r, timeout=60, message="the compaction did not fail")
        failed = row["compaction"]
        assert failed["reason"] == "manual" and "template" in failed.get("message", ""), failed
    finally:
        with fixture.lock:
            fixture.fail_compaction[provider["id"]] = False
    return {"ended": compaction["ended"] - compaction["started"], "failed": failed["message"]}


def check_mcp(provider, stream):
    mark = stream.mark()
    path = f"/api/providers/{provider['id']}/mcp/live"
    code, body = daemon_request(path, {"type": "local", "command": [sys.executable, "-I", str(MCP_FIXTURE)], "create": True}, method="PUT", timeout=60)
    assert 200 <= code < 300, (code, body)
    try:
        wait_until(lambda: any(d == {"provider": provider["id"], "server": "live"} for _, _, d in stream.since(mark, "mcp")), timeout=30, message="no mcp event")
    finally:
        daemon_request(path, method="DELETE", timeout=60)
    return {"events": len(stream.since(mark, "mcp"))}


def check(provider, configs, fixture):
    version = provider["version"]
    caps = provider["capabilities"]
    assert caps["compaction"] is True and caps["backgroundTools"] is True, caps
    workspace = ROOT / f"native-{provider['id']}"
    workspace.mkdir()
    (workspace / "notes.txt").write_text("native live workspace\n")
    project = api("/api/projects", accepted({"directory": str(workspace)}))
    ws = project["workspaces"][0]["id"]
    key = api("/api/sessions", {"provider": provider["id"], "project": project["id"], "workspace": ws, "model": "fixture/local", "agent": "build", "title": f"{version} native"})["key"]
    native = history_test.Native(provider, configs[provider["id"]], workspace)
    stream = Stream(key)
    report = {"version": version}
    try:
        report["retry"] = check_retry(provider, key, stream)
        report["progress"] = check_progress(provider, key, stream)
        report["toolfail"] = check_toolfail(provider, key, stream, native, workspace, fixture)
        report["changes"] = check_changes(provider, project, workspace)
        report["burst"] = check_burst(provider, key, stream, native, workspace)
        report["background"] = check_background(provider, key, stream, project)
        report["compaction"] = check_compaction(provider, key, stream, fixture)
        report["mcp"] = check_mcp(provider, stream)
    finally:
        stream.close()
    print(f"native {version}: {json.dumps(report, ensure_ascii=False)}", flush=True)
    return project


def browser(providers, projects):
    sessions = []
    for provider in providers:
        project = projects[provider["id"]]
        key = api("/api/sessions", {"provider": provider["id"], "project": project["id"], "workspace": project["workspaces"][0]["id"],
                                    "model": "fixture/local", "agent": "build", "title": f"{provider['version']} 브라우저"})["key"]
        sessions.append({"provider": provider["id"], "version": provider["version"], "key": key, "marker": f"{MARKER} {provider['id']}"})
    env = dict(os.environ, EZ_CODE_TEST_NATIVE="1", EZ_NATIVE_LIVE=json.dumps({"sessions": sessions}))
    subprocess.run(["pnpm", "-C", "web", "exec", "playwright", "test", "tests/native-live.pw.ts", "--output", str(ROOT / "playwright")],
                   cwd=REPO, env=env, check=True)


def working_in(folder):
    """The command lines of the processes that work in a folder, also in one that was deleted under them."""
    found = []
    for process in Path("/proc").iterdir():
        try:
            if process.name.isdigit() and Path(os.readlink(process / "cwd").removesuffix(" (deleted)")).is_relative_to(folder):
                found.append((process / "cmdline").read_bytes().replace(b"\0", b" ").decode(errors="replace").strip())
        except OSError:
            pass  # It ended, or belongs to another user.
    return found


def switch(provider, action):
    """Stops or starts a Provider as the web does: what that cuts off is shown, then confirmed."""
    path = f"/api/providers/{provider['id']}/{action}"
    body = {"epoch": next(p["epoch"] for p in api("/api/state")["providers"] if p["id"] == provider["id"])}
    code, answer = daemon_request(path, body, timeout=60)
    if code == 409:
        code, answer = daemon_request(path, {**body, "confirmation": json.loads(answer)["confirmation"]}, timeout=60)
    assert 200 <= code < 300, (action, code, answer)


def check_leaving(providers, projects):
    """Leaving a Project while its agents work, after they were stopped, and without its folder.

    Nobody can be asked what an agent does once its Provider is off. The stop
    ends its commands, and the Daemon sees for itself that none is left.

    The folder of one more Project is deleted while all of them work in it. That
    holds it back like any other until they are done. A Provider that was
    started since refuses every question about a folder that is not there, and
    that holds back neither the Project nor an update.
    """
    def work(provider, project):
        key = api("/api/sessions", {"provider": provider["id"], "project": project["id"], "workspace": project["workspaces"][0]["id"],
                                    "model": "fixture/local", "agent": "build", "title": f"{provider['version']} leaving"})["key"]
        prompt(provider, key, "background")
        return "session", key

    def commands(folder):
        return working_in(folder).count("sleep 30")

    def held(project):
        found = removal(project["id"])["blocks"]
        assert all("실행 중" in block["reason"] for block in found), found
        return sorted((block["kind"], block.get("session", "")) for block in found)

    gone = ROOT / "native-gone"
    gone.mkdir()
    lost = api("/api/projects", accepted({"directory": str(gone)}))
    everyone = sorted(work(provider, lost) for provider in providers)
    wait_until(lambda: commands(gone) == len(providers), timeout=30, message="not all commands run")
    assert held(lost) == everyone, held(lost)
    shutil.rmtree(gone)
    assert commands(gone) == len(providers) and held(lost) == everyone, (working_in(gone), held(lost))
    for provider in providers:
        project, folder = projects[provider["id"]], ROOT / f"native-{provider['id']}"
        session = work(provider, project)
        wait_until(lambda: commands(folder), timeout=30, message="the command does not run")
        assert held(project) == [session], held(project)
        switch(provider, "stop")
        assert held(project) == [] and working_in(folder) == [], (held(project), working_in(folder))
        leave(project["id"])
        assert (folder / "notes.txt").is_file(), "the folder went with the Project"
    assert held(lost) == [] and working_in(gone) == [], (held(lost), working_in(gone))
    for provider in providers:
        switch(provider, "start")
    wait_until(lambda: answering(len(providers)), timeout=90, message="the Providers did not start again")
    assert held(lost) == [], held(lost)
    wait_update_ready(message="a Project without its folder holds the update back")
    leave(lost["id"])
    assert api("/api/state")["projects"] == [], api("/api/state")["projects"]
    print(f"leaving: {len(providers)} Projects whose Provider was stopped in the middle of a command, and one without its folder", flush=True)


def answering(count):
    """The state, once that many Providers answer and have the fixture's model."""
    state = api("/api/state")
    rows = state["providers"]
    return state if len(rows) == count and all(all(p["health"].values()) and "fixture/local" in (p["models"] or []) for p in rows) else None


def main():
    if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
        raise SystemExit("isolated test instance with the test model control only")
    with ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as fixture:
        fixture.lock = threading.Lock()
        fixture.sequence = 0
        fixture.seen = Counter()
        fixture.fail_compaction = {}
        fixture.toolfail = {}
        configure(fixture.server_port)
        thread = threading.Thread(target=fixture.serve_forever, daemon=True)
        thread.start()
        try:
            subprocess.run([SCRIPTS / "dev", "start"], check=True)

            registered = registered_providers()
            state = wait_until(lambda: answering(len(registered)), timeout=90, message="providers not ready")
            assert FEATURES <= set(state["features"]), state["features"]
            configs = {c["id"]: c for c in json.loads((ROOT / "providers.json").read_text())}
            order = [r["id"] for r in registered]
            providers = sorted(state["providers"], key=lambda p: order.index(p["id"]) if p["id"] in order else len(order))
            assert [(p["id"], p["version"]) for p in providers] == [(r["id"], r["version"]) for r in registered], (
                [p["version"] for p in providers], [r["version"] for r in registered])
            projects = {}
            for provider in providers:
                projects[provider["id"]] = check(provider, configs, fixture)
            browser(providers, projects)
            check_leaving(providers, projects)
        finally:
            fixture.shutdown()
            thread.join()
    print(f"native features: {', '.join(p['version'] for p in providers)} passed", flush=True)


if __name__ == "__main__":
    main()
