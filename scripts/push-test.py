#!/usr/bin/env python3
"""Prove browser push notifications end to end on every pinned Native binary.

scripts/push-mock-server.mjs stands in for the browsers' push services: it
makes each device's keys, checks the VAPID token of every request (RFC 8292)
and decrypts its payload (RFC 8291). A loopback model fixture makes each
pinned Provider ask to read a file, finish a turn, fail one on a rejected
model request and stop one on an interrupt. Each push that should follow
arrives once on each device that chose its event, with its tag, URL and
headers, and none arrives where none should: a later push that must arrive
shows that a silence is real. A 410 removes its device, a 429 is tried again,
a 500 is recorded on the device, a Daemon restart keeps the devices and sends
nothing twice, and no endpoint, browser key, device label, contact or signing
key reaches the diagnostics, the role logs or a diagnose bundle.
"""

import base64
import contextlib
import hashlib
import http.client
import importlib.util
import json
import os
import secrets
import signal
import sqlite3
import subprocess
import tarfile
import threading
import time
import uuid
from collections import Counter
from itertools import pairwise
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from types import SimpleNamespace
from urllib.parse import parse_qs, quote, quote_plus, urlencode, urlsplit

from instance import accepted, ISOLATED, ROOT, check_native_event_types, daemon_request, every_pin_registered, wait_until
from instance import daemon_json as api

SCRIPTS = Path(__file__).resolve().parent


def load(name, file):
    spec = importlib.util.spec_from_file_location(name, SCRIPTS / file)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


# The permission fixture's Provider configuration and readiness check, and
# the direct Native client, as the attention and usage checks use them.
attention_test = load("attention_test", "attention-test.py")
history_test = load("history_test", "history-test.py")
# Signals only a Provider process this instance recorded (PID, start time and
# profile checked first), as the self-recovery check does.
recovery = load("recovery", "self-recovery-test.py")

MARKER = "ez push fixture"
SCENARIOS = ("permission", "complete", "fail", "hold")
REPLY = "The push fixture finished."
TERMINAL = ("succeeded", "failed", "interrupted")
ALL_EVENTS = ["attention", "completed", "failed", "provider"]
# A second push of the same message would follow the first within
# milliseconds; this is how long each check waits for one.
SETTLE = 2.0
TAG = secrets.token_hex(4)
CONTACT = f"mailto:push-{TAG}@example.com"
TITLES = {
    "attention": "ez-code 응답 필요",
    "completed": "ez-code 실행 완료",
    "failed": "ez-code 실행 실패",
    "test": "ez-code 알림 시험",
    "provider": "ez-code Provider 중단",
}
TEST_BODY = "이 기기로 알림이 도착했습니다."
PERMISSION_BODY = "권한 승인 요청이 도착했습니다."
# TTL and Urgency of each kind.
DELIVERY = {"attention": (86400, "high"), "completed": (3600, "normal"), "failed": (3600, "normal"), "test": (60, "normal"), "provider": (86400, "high")}
# The Daemon's automatic restarts: this many within 10 minutes, then the
# Provider is left failed.
RESTART_LIMIT = 5
PAYLOAD_KEYS = {"v", "kind", "title", "body", "tag", "session", "url"}
DEVICE_KEYS = {"id", "label", "events", "origin", "created", "lastSuccess", "lastFailure", "failureStatus", "failure"}


def b64url(raw):
    return base64.urlsafe_b64encode(raw).rstrip(b"=").decode()


def unb64url(text):
    return base64.urlsafe_b64decode(text + "=" * (-len(text) % 4))


def topic(tag):
    return b64url(hashlib.sha256(tag.encode()).digest())[:32]


def device_id(endpoint):
    """The Daemon's device ID, computed the way the web computes it."""
    return b64url(hashlib.sha256(endpoint.encode()).digest()[:16])


def session_path(key):
    return "/api/sessions/" + quote(key, safe="")


def device_path(device, action=""):
    return "/api/push/devices/" + quote(device["id"], safe="") + action


def session_row(key):
    return next((s for s in api("/api/state")["sessions"] if s["key"] == key), None)


def runs(key):
    return [e for e in api(session_path(key) + "/execution")["items"] if e["kind"] == "run"]


def event_types(provider):
    return api("/ipc/test-model/native-event-samples?" + urlencode({"provider": provider["id"]}))["types"]


def diagnostic_events(code):
    return [e for e in api("/api/diagnostics")["events"] if e["code"] == code]


def registered():
    return {d["id"]: d for d in api("/api/push")["devices"]}


def process_identity(pid):
    """Start time and command line of a process, as /proc shows them."""
    start = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[19]
    return start, tuple(Path(f"/proc/{pid}/cmdline").read_bytes().split(b"\0"))


def log_events(role):
    """The diagnostic event lines of a role's log. Other lines are skipped."""
    found = []
    for name in (role + ".log.1", role + ".log"):
        path = ROOT / name
        if not path.exists():
            continue
        for line in path.read_text(errors="replace").splitlines():
            if not line.startswith("{"):
                continue
            try:
                item = json.loads(line)
            except ValueError:
                continue
            if isinstance(item, dict) and "event" in item:
                found.append(item)
    return found


class MockPush:
    """scripts/push-mock-server.mjs in a child process. Its PID, start time
    and command are recorded and checked again before it is ended."""

    def __init__(self, state):
        self.state = state
        state.mkdir(mode=0o700)
        self.log = (ROOT / "push-mock.log").open("ab")
        self.process = subprocess.Popen(
            ["node", str(SCRIPTS / "push-mock-server.mjs"), "--state-dir", str(state)],
            stdin=subprocess.DEVNULL,
            stdout=self.log,
            stderr=subprocess.STDOUT,
        )
        try:
            self.identity = process_identity(self.process.pid)
            assert os.fsencode(SCRIPTS / "push-mock-server.mjs") in self.identity[1], self.identity
        except BaseException:
            self.process.kill()
            self.process.wait()
            self.log.close()
            raise
        self.origin, self.port = "", 0

    def wait_ready(self):
        def started():
            if self.process.poll() is not None:
                raise AssertionError(f"the mock push service exited with {self.process.returncode}; see {ROOT / 'push-mock.log'}")
            try:
                return json.loads((self.state / "server.json").read_text())
            except (FileNotFoundError, ValueError):
                return None

        info = wait_until(started, timeout=20, message="the mock push service did not start")
        assert info["pid"] == self.process.pid and info["origin"] == f"http://127.0.0.1:{info['port']}", info
        self.origin, self.port = info["origin"], info["port"]
        print(f"mock push service at {self.origin} (PID {self.process.pid})", flush=True)

    def stop(self):
        if self.process.poll() is None:
            # Not waited for yet, so the PID is still this child's.
            assert process_identity(self.process.pid) == self.identity, "the mock push service's PID is another process now"
            self.process.terminate()
            try:
                self.process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait(timeout=10)
        self.log.close()

    def call(self, method, path, body=None):
        connection = http.client.HTTPConnection("127.0.0.1", self.port, timeout=10)
        try:
            if body is None:
                connection.request(method, path)
            else:
                connection.request(method, path, json.dumps(body), {"Content-Type": "application/json"})
            with connection.getresponse() as response:
                return response.status, response.read()
        finally:
            connection.close()

    def mint(self):
        status, data = self.call("POST", "/control/devices", {})
        assert status == 200, (status, data)
        return json.loads(data)

    def received(self, device):
        status, data = self.call("GET", "/control/received?" + urlencode({"device": device["mock"]["id"]}))
        assert status == 200, (status, data)
        return json.loads(data)

    def answer_next(self, device, status, retry_after=None, count=1):
        body = {"device": device["mock"]["id"], "status": status, "count": count}
        if retry_after is not None:
            body["retryAfter"] = retry_after
        code, data = self.call("POST", "/control/next", body)
        assert code == 204, (code, data)


def summary(new):
    return {
        name: [(r["status"], (r.get("payload") or {}).get("kind"), (r.get("payload") or {}).get("tag"), r.get("error")) for r in records]
        for name, records in new.items()
        if records
    }


class Devices:
    """Every device registered here, and what its push service received."""

    def __init__(self, mock):
        self.mock = mock
        self.all = {}

    def mark(self):
        return {name: len(self.mock.received(device)) for name, device in self.all.items()}

    def since(self, mark):
        return {name: self.mock.received(device)[mark.get(name, 0) :] for name, device in self.all.items()}

    def expect(self, mark, counts, what, statuses=None, timeout=60):
        """Wait for `counts` new pushes on the named devices, give a second
        push time to arrive, then require exactly those: none on any other
        device. Each one passed the push service's checks."""
        statuses = statuses or {}

        def arrived():
            new = self.since(mark)
            return new if all(len(new[name]) >= count for name, count in counts.items()) else None

        try:
            wait_until(arrived, timeout=timeout, message="")
        except AssertionError:
            raise AssertionError(f"{what}: expected {counts}, received {summary(self.since(mark))}") from None
        time.sleep(SETTLE)
        new = self.since(mark)
        got = {name: len(records) for name, records in new.items() if records}
        assert got == {name: count for name, count in counts.items() if count}, f"{what}: expected {counts}, received {summary(new)}"
        for name, records in new.items():
            wanted = statuses.get(name) or [201] * len(records)
            for record, status in zip(records, wanted, strict=True):
                assert "error" not in record and record["vapid"]["valid"], f"{what}: the push service refused a push to {name}: {record.get('error')}"
                assert record["status"] == status, f"{what}: {name} answered {record['status']}, expected {status}: {summary(new)}"
        return new


def check_push(ctx, record, kind, tag, session, body, contact=None):
    """One push as the contract describes it, read back by the push service."""
    payload = record["payload"]
    assert set(payload) == PAYLOAD_KEYS and payload["v"] == 1, payload
    assert (payload["kind"], payload["title"], payload["tag"], payload["session"]) == (kind, TITLES[kind], tag, session), payload
    if len(body) <= 240:
        assert payload["body"] == body, (payload["body"], body)
    else:
        # Cut to 240 runes so that the message fits one record.
        assert len(payload["body"]) <= 240 and body.startswith(payload["body"][:200]), (payload["body"], body)
    if session:
        url = urlsplit(payload["url"])
        assert payload["url"].startswith("/?session=") and url.path == "/", payload["url"]
        assert parse_qs(url.query) == {"session": [session]}, payload["url"]
    elif kind == "provider":
        assert payload["url"] == "/?view=providers&provider=" + quote_plus(tag.removeprefix("ez-provider-")), payload
    else:
        assert payload["url"] == "/", payload
    ttl, urgency = DELIVERY[kind]
    expected = {"ttl": ttl, "urgency": urgency, "topic": topic(tag), "contentEncoding": "aes128gcm", "contentType": "application/octet-stream"}
    assert record["headers"] == expected, (record["headers"], expected)
    vapid = record["vapid"]
    assert vapid["valid"] and vapid["aud"] == ctx.mock.origin and vapid["k"] == ctx.public_key and vapid["sub"] == contact, vapid
    # 12 hours from signing; the push service already refused more than 24.
    assert 12 * 3600 - 120 <= vapid["exp"] - record["at"] / 1000 <= 12 * 3600 + 5, (vapid["exp"], record["at"])
    assert record["size"] < 4096, record["size"]


class FixtureModel(BaseHTTPRequestHandler):
    """The model both Providers use. The latest user message names the
    scenario: permission asks to read a file, complete answers, fail is
    refused with HTTP 400 and hold answers only once released."""

    def log_message(self, *_):
        pass

    def answer(self, status, value):
        data = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        server = self.server
        provider = self.path.split("/", 2)[1]
        if provider not in server.providers or self.path != f"/{provider}/v1/chat/completions":
            self.send_error(404)
            return
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = body.get("messages") or []
        users = [index for index, message in enumerate(messages) if message.get("role") == "user"]
        latest = str(messages[users[-1]].get("content")) if users else ""
        scenario = next((name for name in SCENARIOS if f"{MARKER} {provider} {name}" in latest), None)
        answered = bool(users) and any(message.get("role") == "tool" for message in messages[users[-1] + 1 :])
        tools = {(tool.get("function") or {}).get("name") for tool in body.get("tools") or []}
        with server.lock:
            server.sequence += 1
            sequence = server.sequence
            server.seen[(provider, scenario)] += 1
            if scenario == "permission" and not answered and "read" not in tools:
                server.notes.append(f"{provider}: the permission turn offered no read tool ({sorted(filter(None, tools))})")
        if scenario == "fail":
            # A request error rather than a 5xx or 429, which both binaries
            # retry; a retry of this one is refused the same way.
            self.answer(400, {"error": {"message": "Fixture rejected the model request", "type": "invalid_request_error"}})
            return
        if not body.get("stream"):
            # Nothing here asks for a whole answer; one is given all the same.
            self.answer(
                200,
                {
                    "id": f"chatcmpl-push-{sequence}",
                    "object": "chat.completion",
                    "created": 1,
                    "model": body.get("model"),
                    "choices": [{"index": 0, "message": {"role": "assistant", "content": REPLY}, "finish_reason": "stop"}],
                },
            )
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()

        def send(delta, finish=None):
            chunk = {
                "id": f"chatcmpl-push-{sequence}",
                "object": "chat.completion.chunk",
                "created": 1,
                "model": body.get("model"),
                "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
            }
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())

        try:
            send({"role": "assistant"})
            if scenario == "permission" and not answered and "read" in tools:
                path = ROOT / f"attention-{provider}" / "fixture.txt"
                args = {"filePath" if server.providers[provider] == "v1" else "path": str(path)}
                call = {"index": 0, "id": f"call_push_{sequence}", "type": "function", "function": {"name": "read", "arguments": json.dumps(args)}}
                send({"tool_calls": [call]})
                send({}, "tool_calls")
            elif scenario == "hold" and not answered:
                send({"content": "Holding the push fixture turn. "})
                with server.lock:
                    server.holding[provider] += 1
                try:
                    server.release.wait(120)
                finally:
                    with server.lock:
                        server.holding[provider] -= 1
                send({"content": REPLY})
                send({}, "stop")
            else:
                send({"content": REPLY})
                send({}, "stop")
            self.wfile.write(b"data: [DONE]\n\n")
        except (BrokenPipeError, ConnectionResetError):
            pass  # Native ended the request: the interrupted turn.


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


def prompt(provider, key, scenario):
    api(session_path(key) + "/prompt", {"text": f"{MARKER} {provider['id']} {scenario}"})


def turn(ctx, provider, key, scenario, expect):
    """Run one turn of `scenario` and wait for its run to end as `expect`."""
    known = {run["id"] for run in runs(key)}
    before = ctx.fixture.seen[(provider["id"], scenario)]
    prompt(provider, key, scenario)

    def ended():
        fresh = [run for run in runs(key) if run["id"] not in known and run["status"] in TERMINAL]
        if fresh:
            return fresh[0]["status"]
        # A failure Native reports only as session.error ends no run item.
        if expect == "failed" and ctx.fixture.seen[(provider["id"], scenario)] > before:
            return "failed" if (session_row(key) or {}).get("status") == "failed" else None
        return None

    try:
        status = wait_until(ended, timeout=90, message="")
    except AssertionError:
        raise AssertionError(
            f"{provider['version']}: the {scenario} turn did not end: model requests "
            f"{ctx.fixture.seen[(provider['id'], scenario)] - before}, runs {runs(key)}, session {session_row(key)}, "
            f"fixture notes {ctx.fixture.notes}, Native event types {sorted(event_types(provider))}"
        ) from None
    assert status == expect, (provider["version"], scenario, status, runs(key))


def finished_body(key, outcome):
    row = session_row(key) or {}
    return f'"{row.get("title") or key}" 세션의 실행이 {outcome}'


def device_body(minted, label, events):
    return {"endpoint": minted["endpoint"], "keys": dict(minted["keys"]), "label": label, "events": events}


def check_device(ctx, row, minted, label, events):
    assert set(row) == DEVICE_KEYS, row
    assert row["id"] == device_id(minted["endpoint"]) and len(row["id"]) == 22, "the device ID is not base64url(SHA-256(endpoint)[:16])"
    assert (row["label"], sorted(row["events"]), row["origin"]) == (label, sorted(events), ctx.mock.origin), row
    assert row["created"] > 0 and (row["lastSuccess"], row["lastFailure"], row["failureStatus"], row["failure"]) == (0, 0, 0, ""), row
    shown = json.dumps(row)
    assert not [value for value in (minted["id"], *minted["keys"].values()) if value in shown], "a device shows its endpoint or keys"


def register(ctx, name, label, events, minted=None):
    minted = minted or ctx.mock.mint()
    ctx.minted[name] = minted
    ctx.labels.append(label)
    code, data = daemon_request("/api/push/devices", device_body(minted, label, events), method="PUT")
    assert code in (200, 201), (name, code, data)
    row = json.loads(data)
    check_device(ctx, row, minted, label, events)
    device = {"name": name, "mock": minted, "id": row["id"], "label": label, "events": events}
    ctx.devices.all[name] = device
    return device


def send_test(device, expect=202):
    code, data = daemon_request(device_path(device, "/test"), {})
    assert code == expect, (device["name"], code, data)


def check_default_off(ctx):
    state = api("/api/push")
    assert (state["publicKey"], state["contact"], state["devices"]) == ("", "", []), state
    key_file = ROOT / "push.json"
    assert not key_file.exists(), "push.json exists before anyone turned push on"
    # No device before the key exists, and asking does not make the key.
    first = ctx.mock.mint()
    ctx.minted["refused before the key"] = first
    code, data = daemon_request("/api/push/devices", device_body(first, f"push-label-{TAG}-early", ALL_EVENTS), method="PUT")
    ctx.labels.append(f"push-label-{TAG}-early")
    assert code == 409, (code, data)
    assert not key_file.exists() and api("/api/push")["publicKey"] == "", "asking for a device made a key"
    print("default off: no key, no device and no push.json on a fresh instance; a device is refused (409) before the key exists", flush=True)

    public = api("/api/push/key", {})["publicKey"]
    raw = unb64url(public)
    assert len(raw) == 65 and raw[0] == 4, public
    assert key_file.stat().st_mode & 0o777 == 0o600, oct(key_file.stat().st_mode)
    stored = json.loads(key_file.read_text())
    assert stored["vapid"]["public"] == public and len(unb64url(stored["vapid"]["private"])) == 32, sorted(stored)
    assert stored["contact"] == "" and stored["created"] > 0, sorted(stored)
    assert api("/api/push/key", {})["publicKey"] == public and api("/api/push")["publicKey"] == public
    ctx.public_key = public
    print("POST /api/push/key: push.json written 0600 with a 65-byte P-256 public key; asking again keeps the same key", flush=True)
    return first


def check_devices(ctx, first):
    draft = f"push-label-{TAG}-phone-draft"
    a = register(ctx, "A", draft, ALL_EVENTS, minted=first)
    # The same endpoint again updates the device: same ID, label cleaned.
    label = f"push-label-{TAG}-phone"
    ctx.labels.append(label)
    code, data = daemon_request("/api/push/devices", device_body(first, f"  {label}\u0007\n ", ALL_EVENTS), method="PUT")
    assert code in (200, 201), (code, data)
    row = json.loads(data)
    assert row["id"] == a["id"] and row["label"] == label, row
    a["label"] = label
    assert list(registered()) == [a["id"]], registered()

    b = register(ctx, "B", f"push-label-{TAG}-tablet", ["attention", "completed"])
    code, data = daemon_request(device_path(b), {"events": ["attention"]}, method="PATCH")
    assert code == 200, (code, data)
    row = json.loads(data)
    assert set(row) == DEVICE_KEYS and row["events"] == ["attention"] and row["label"] == b["label"], row
    b["events"] = ["attention"]
    code, data = daemon_request(device_path(b), {"events": ["attention", "finished"]}, method="PATCH")
    assert code == 400, (code, data)
    assert registered()[b["id"]]["events"] == ["attention"]

    refused = ctx.mock.mint()
    ctx.minted["refused"] = refused
    label = f"push-label-{TAG}-refused"
    ctx.labels.append(label)
    good = device_body(refused, label, ALL_EVENTS)
    p256dh, auth = (unb64url(refused["keys"][name]) for name in ("p256dh", "auth"))
    for what, body in (
        ("a 64-byte p256dh", {**good, "keys": {"p256dh": b64url(p256dh[:64]), "auth": refused["keys"]["auth"]}}),
        ("a 12-byte auth", {**good, "keys": {"p256dh": refused["keys"]["p256dh"], "auth": b64url(auth[:12])}}),
        ("an unknown event", {**good, "events": ["attention", "finished"]}),
    ):
        code, data = daemon_request("/api/push/devices", body, method="PUT")
        assert code == 400, (what, code, data)
    assert sorted(registered()) == sorted([a["id"], b["id"]]), registered()
    print(
        "devices: ID = base64url(SHA-256(endpoint)[:16]); PUT updates by endpoint (label trimmed, control characters removed); "
        "PATCH changes the events; a 64-byte p256dh, a 12-byte auth and an unknown event are refused (400); "
        "no endpoint or key in any answer",
        flush=True,
    )


def check_test_push(ctx):
    a = ctx.devices.all["A"]
    mark = ctx.devices.mark()
    send_test(a)
    new = ctx.devices.expect(mark, {"A": 1}, "test push")
    check_push(ctx, new["A"][0], "test", "ez-test", "", TEST_BODY)
    send_test({"name": "unknown", "id": "A" * 22}, expect=404)
    print(
        "test push: one push the service accepts (aes128gcm decrypted, ES256 token for its origin, k = the public key, exp 12 h), "
        "kind test, tag ez-test, TTL 60, Urgency normal, Topic = SHA-256 of the tag; none to the other device; unknown device 404",
        flush=True,
    )

    assert api("/api/push/settings", {"contact": CONTACT}, method="PUT") == {"contact": CONTACT}
    ctx.contact_answer = json.dumps(api("/api/push"), ensure_ascii=False)
    assert json.loads(ctx.contact_answer)["contact"] == CONTACT
    mark = ctx.devices.mark()
    send_test(a)
    new = ctx.devices.expect(mark, {"A": 1}, "test push with a contact")
    check_push(ctx, new["A"][0], "test", "ez-test", "", TEST_BODY, contact=CONTACT)
    code, data = daemon_request("/api/push/settings", {"contact": f"push-{TAG}@example.com"}, method="PUT")
    assert code == 400, (code, data)
    assert api("/api/push/settings", {"contact": ""}, method="PUT") == {"contact": ""}
    mark = ctx.devices.mark()
    send_test(a)
    new = ctx.devices.expect(mark, {"A": 1}, "test push after the contact was cleared")
    check_push(ctx, new["A"][0], "test", "ez-test", "", TEST_BODY)
    print("contact: the token carries sub only while a mailto: contact is set; a contact without mailto:/https: is refused (400)", flush=True)


def import_child(ctx, provider, parent):
    """A sub-agent session under `parent`, imported into Native the way
    usage-test.py imports history."""
    directory = ROOT / f"attention-{provider['id']}"
    native = history_test.Native(provider, ctx.configs[provider["id"]], directory)
    sid = parent.split("~", 1)[1]
    template = native.request("GET", native.prefix + "/" + quote(sid, safe=""))
    created = int(time.time() * 1000) - 60_000
    prefix = "msg_push" + secrets.token_hex(4)
    messages = [
        {"id": f"{prefix}_001_u", "time": {"created": created}, "type": "user", "text": "Imported sub-agent task"},
        {
            "id": f"{prefix}_001_a",
            "time": {"created": created + 1000, "completed": created + 9000},
            "type": "assistant",
            "agent": "build",
            "model": {"id": "local", "providerID": "fixture"},
            "finish": "stop",
            "content": [{"type": "text", "text": REPLY}],
            "tokens": {"input": 1, "output": 1, "reasoning": 0, "cache": {"read": 0, "write": 0}},
            "cost": 0,
        },
    ]
    info = dict(template)
    info.update(id="ses_" + uuid.uuid4().hex[:24], title="Push sub-agent", parentID=sid)
    info["time"] = {**info.get("time", {}), "created": created, "updated": created + 9000}
    imported = native.request(
        "POST",
        "/api/experimental/session/import",
        {"info": info, "messages": messages, "location": {"directory": str(directory)}},
    )
    key = provider["id"] + "~" + imported["id"]
    wait_until(
        lambda: (row := session_row(key)) and row.get("parentNative") == sid,
        timeout=40,
        message=f"the imported sub-agent session {key} was not listed under its root",
    )
    return key


def check_provider(ctx, provider):
    version = provider["version"]
    fixture = ctx.fixture
    directory = ROOT / f"attention-{provider['id']}"
    ctx.projects[provider["id"]] = api("/api/projects", accepted({"directory": str(directory)}))

    # d. A permission request.
    title = f"{version} 승인 알림"
    key = create_session(ctx, provider, title)
    mark = ctx.devices.mark()
    prompt(provider, key, "permission")

    def requested():
        items = api("/api/attention?" + urlencode({"session": key}))["items"]
        return items[0] if items else None

    try:
        item = wait_until(requested, timeout=60, message="")
    except AssertionError:
        raise AssertionError(f"{version}: the fixture's file read did not become a permission request; fixture notes {fixture.notes}") from None
    assert item["kind"] == "permission", item
    new = ctx.devices.expect(mark, {"A": 1, "B": 1}, f"{version}: a permission request")
    for name in ("A", "B"):
        # The body names the session, then the request.
        check_push(ctx, new[name][0], "attention", "ez-att-" + item["id"], key, f"{title} · {item['title'] or PERMISSION_BODY}")
    ctx.pending.append({"provider": provider, "key": key, "item": item})
    print(
        f"{version}: a permission request -> one attention push on each device that chose attention, "
        "tag ez-att-<request ID>, Urgency high, TTL 86400, url /?session=<key>",
        flush=True,
    )

    # e. A finished turn, with a long Korean title in the body.
    title = (f"{version} 완료 알림 " + "가" * 80)[:80]
    parent = create_session(ctx, provider, title)
    mark = ctx.devices.mark()
    turn(ctx, provider, parent, "complete", "succeeded")
    new = ctx.devices.expect(mark, {"A": 1}, f"{version}: a finished turn")
    check_push(ctx, new["A"][0], "completed", "ez-done-" + parent, parent, finished_body(parent, "완료되었습니다."))
    print(f"{version}: a finished turn -> one completed push, only on the device that chose it, tag ez-done-<key>, an 80-rune title in the body", flush=True)

    # A sub-agent's turn is part of its root's work: no push of its own.
    mark = ctx.devices.mark()
    root_known = {run["id"] for run in runs(parent)}
    # The sub-agent session has to exist and finish a turn: a run that could
    # not make one has not checked the rule, so it fails instead of noting it.
    child = import_child(ctx, provider, parent)
    turn(ctx, provider, child, "complete", "succeeded")
    # Never a push for the sub-agent itself. Its root may run a turn of
    # its own when the sub-agent's result reaches it (2.4.3 does); that
    # run is announced like any other run of the root.
    time.sleep(SETTLE)
    during = ctx.devices.since(mark)
    tags = [record["payload"]["tag"] for records in during.values() for record in records]
    assert "ez-done-" + child not in tags, f"{version}: a sub-agent session was pushed: {summary(during)}"
    assert set(tags) <= {"ez-done-" + parent} and not any(during[name] for name in during if name != "A"), summary(during)
    root_runs = len(during.get("A", []))
    # Each of those pushes is a run the Daemon recorded for the root.
    root_ran = [run for run in runs(parent) if run["id"] not in root_known and run["status"] in TERMINAL]
    assert len(root_ran) == root_runs, (version, root_runs, root_ran)
    mark = ctx.devices.mark()
    turn(ctx, provider, parent, "complete", "succeeded")
    new = ctx.devices.expect(mark, {"A": 1}, f"{version}: the root's turn after its sub-agent's")
    assert new["A"][0]["payload"]["tag"] == "ez-done-" + parent, summary(new)
    print(
        f"{version}: a sub-agent session's finished turn -> no push for it (its root ran {root_runs} turn(s) of its own "
        "on the result, each announced as the root's); the root's next turn -> one",
        flush=True,
    )

    # f. A failed turn: the model refuses the request.
    key = create_session(ctx, provider, f"{version} 실패 알림")
    types = event_types(provider)
    mark = ctx.devices.mark()
    turn(ctx, provider, key, "fail", "failed")
    new = ctx.devices.expect(mark, {"A": 1}, f"{version}: a failed turn")
    check_push(ctx, new["A"][0], "failed", "ez-done-" + key, key, finished_body(key, "실패했습니다."))
    after = event_types(provider)
    sent = {name: after.get(name, {}).get("count", 0) - types.get(name, {}).get("count", 0) for name in ("session.execution.failed", "session.error")}
    assert sent == {"session.execution.failed": 1, "session.error": 0}, (version, sent)
    print(
        f"{version}: a model request refused with HTTP 400 ends the run failed (Native sent session.execution.failed x{sent['session.execution.failed']}, "
        f"session.error x{sent['session.error']}) -> one failed push, tag ez-done-<key>",
        flush=True,
    )

    # An interrupted turn: nothing; the session's next finished turn: one push.
    key = create_session(ctx, provider, f"{version} 중단 알림")
    mark = ctx.devices.mark()
    known = {run["id"] for run in runs(key)}
    fixture.release.clear()
    prompt(provider, key, "hold")
    wait_until(
        lambda: fixture.holding[provider["id"]] > 0 and any(run["id"] not in known and run["status"] == "running" for run in runs(key)),
        timeout=60,
        message=f"{version}: the held turn did not start",
    )
    code, data = daemon_request(session_path(key) + "/interrupt", {})
    assert code == 204, (version, code, data)

    def stopped():
        fresh = [run for run in runs(key) if run["id"] not in known and run["status"] in TERMINAL]
        return fresh[0]["status"] if fresh else None

    try:
        status = wait_until(stopped, timeout=60, message=f"{version}: the interrupted turn did not end")
    finally:
        fixture.release.set()
    assert status == "interrupted", (version, status, runs(key))
    turn(ctx, provider, key, "complete", "succeeded")
    new = ctx.devices.expect(mark, {"A": 1}, f"{version}: an interrupted turn, then a finished one")
    check_push(ctx, new["A"][0], "completed", "ez-done-" + key, key, finished_body(key, "완료되었습니다."))
    print(f"{version}: an interrupted turn -> no push; the session's next finished turn -> one completed push", flush=True)


def check_filters(ctx):
    a, b = ctx.devices.all["A"], ctx.devices.all["B"]
    mark = ctx.devices.mark()
    send_test(b)
    new = ctx.devices.expect(mark, {"B": 1}, "the attention-only device's own test push")
    check_push(ctx, new["B"][0], "test", "ez-test", "", TEST_BODY)
    got = Counter(record["payload"]["kind"] for record in ctx.mock.received(b))
    other = Counter(record["payload"]["kind"] for record in ctx.mock.received(a))
    assert got == Counter({"attention": len(ctx.providers), "test": 1}), got
    print(
        f"per-device events: the attention-only device received {got['attention']} attention pushes and its own test push, "
        f"none of the {other['completed']} completed, {other['failed']} failed and {other['test']} test pushes of the other device",
        flush=True,
    )


# Whether a pinned version lists a pending permission request again after it
# is restarted with the Daemon. None does: each keeps them in memory only, so
# there is no request a restart could push twice. A version that keeps them
# fails here, and then the check below has requests to look at.
KEPT_OVER_A_RESTART = {"2.2.5": False, "2.4.3": False, "2.5.1": False, "2.6.3": False, "2.6.7": False}


def check_restart(ctx):
    before = api("/api/push")
    mark = ctx.devices.mark()
    # The Daemon's event counts start again with it.
    check_native_event_types("push, before the Daemon restart")
    subprocess.run([SCRIPTS / "dev", "stop-all"], check=True)
    subprocess.run([SCRIPTS / "dev", "start"], check=True)
    wait_until(attention_test.providers_ready, timeout=90, message="The Providers were not ready after the Daemon restart")
    # The Daemon's list of requests starts empty. The Providers were
    # restarted with it: a Native that keeps pending requests lists the same
    # ones again (and they must not be pushed again); one that keeps them in
    # memory only has lost them, and there is nothing left to push.
    def back(held):
        items = api("/api/attention?" + urlencode({"session": held["key"]}))["items"]
        return next((item for item in items if item["id"] == held["item"]["id"]), None)

    # A version that keeps them lists them within a minute; all are watched at once.
    found = {}
    deadline = time.monotonic() + 60
    while len(found) < len(ctx.pending) and time.monotonic() < deadline:
        for index, held in enumerate(ctx.pending):
            if index not in found and (item := back(held)):
                found[index] = item
        time.sleep(0.5)
    listed_again, lost = [], []
    for index, held in enumerate(ctx.pending):
        if index in found:
            held["item"] = found[index]
            listed_again.append(held["provider"]["version"])
        else:
            held["lost"] = True
            lost.append(held["provider"]["version"])
    kept = {held["provider"]["version"]: held["provider"]["version"] in listed_again for held in ctx.pending}
    assert kept == {version: KEPT_OVER_A_RESTART[version] for version in kept}, kept
    print(f"pending permission requests after the restart: listed again on {listed_again or 'none'}, lost on {lost or 'none'}, "
          "as each version did before", flush=True)
    after = api("/api/push")
    assert (after["publicKey"], after["contact"]) == (before["publicKey"], before["contact"]), (before, after)

    def kept(state):
        return sorted((d["id"], d["label"], tuple(sorted(d["events"])), d["origin"], d["created"]) for d in state["devices"])

    assert kept(after) == kept(before), (before, after)
    # Turns that end after the restart are pushed; by the time they are, a
    # second push of anything sent before would have arrived too.
    keys = []
    for provider in ctx.providers:
        key = create_session(ctx, provider, f"{provider['version']} 재시작 뒤 완료")
        turn(ctx, provider, key, "complete", "succeeded")
        keys.append(key)
    new = ctx.devices.expect(mark, {"A": len(keys)}, "the Daemon restart and the turns after it")
    tags = {record["payload"]["tag"]: record for record in new["A"]}
    assert sorted(tags) == sorted("ez-done-" + key for key in keys), summary(new)
    for key in keys:
        check_push(ctx, tags["ez-done-" + key], "completed", "ez-done-" + key, key, finished_body(key, "완료되었습니다."))
    print(
        f"Daemon restart: {len(after['devices'])} devices and the key kept; permission requests listed again "
        f"({', '.join(listed_again) or 'none'}) were not pushed again; nothing sent before was sent twice; "
        "turns finished after it were pushed",
        flush=True,
    )


def check_service_answers(ctx):
    gone = register(ctx, "G", f"push-label-{TAG}-gone", ["attention"])
    retry = register(ctx, "R", f"push-label-{TAG}-retry", ["attention"])

    # 410: the subscription has ended.
    mark = ctx.devices.mark()
    ctx.mock.answer_next(gone, 410)
    send_test(gone)
    wait_until(lambda: gone["id"] not in registered(), timeout=30, message="a 410 from the push service did not remove the device")
    event = wait_until(lambda: next(iter(diagnostic_events("push.gone")), None), timeout=15, message="no push.gone event")
    assert event["level"] == "info", event
    ctx.devices.expect(mark, {"G": 1}, "a 410", statuses={"G": [410]})
    send_test(gone, expect=404)
    print("410 from the push service: the device is removed after that one request (no retry) and a push.gone event shows in the diagnostics", flush=True)

    # 429: tried again after Retry-After, then delivered once.
    mark = ctx.devices.mark()
    ctx.mock.answer_next(retry, 429, retry_after=1)
    send_test(retry)
    new = ctx.devices.expect(mark, {"R": 2}, "a 429, then the retry", statuses={"R": [429, 201]})
    first, second = new["R"]
    waited = (second["at"] - first["at"]) / 1000
    assert waited >= 0.9 and first["payload"] == second["payload"], (waited, first["payload"], second["payload"])
    row = registered()[retry["id"]]
    assert row["lastSuccess"] > 0 and (row["failureStatus"], row["failure"]) == (0, ""), row
    print(f"429 with Retry-After 1: sent again after {waited:.1f} s and delivered once; no failure recorded on the device", flush=True)

    # 500 three times: three attempts, then a failure on the device.
    mark = ctx.devices.mark()
    ctx.mock.answer_next(retry, 500, count=3)
    send_test(retry)
    new = ctx.devices.expect(mark, {"R": 3}, "a 500 three times", statuses={"R": [500, 500, 500]}, timeout=40)
    at = [record["at"] / 1000 for record in new["R"]]
    gaps = [round(later - earlier, 1) for earlier, later in pairwise(at)]
    assert gaps[0] >= 0.9 and gaps[1] >= 3.9, gaps
    row = wait_until(
        lambda: (d := registered().get(retry["id"])) and d["failureStatus"] == 500 and d,
        timeout=15,
        message="the device does not show the failure",
    )
    assert row["failure"] and row["lastFailure"] > 0, row
    event = wait_until(lambda: next(iter(diagnostic_events("push.send")), None), timeout=15, message="no push.send event")
    assert event["level"] == "warn", event
    push = api("/api/diagnostics")["push"]
    assert push["devices"] == len(registered()) and push["sent"] >= 1 and push["failed"] >= 1, push
    assert push["lastError"] and push["lastErrorAt"] > 0, push
    print(
        f"500 three times: attempts {gaps[0]} s and {gaps[1]} s apart, then the device shows HTTP 500 and \"{row['failure']}\", "
        f"a push.send warning, and the diagnostics count {push['sent']} sent and {push['failed']} failed",
        flush=True,
    )


def check_provider_gives_up(ctx):
    """A Provider that keeps ending is restarted RESTART_LIMIT times, then left
    failed and announced once, to the devices that chose provider. The
    decision is the Daemon's and the same for every version, so one Provider
    is enough."""
    provider = ctx.providers[-1]
    ident, version = provider["id"], provider["version"]
    name = (ctx.configs[ident].get("name") or "").strip() or ident
    mark = ctx.devices.mark()
    previous, kills = None, 0
    while True:
        view = recovery.running(ident, other_than=previous, timeout=90)
        recovery.signal_provider(ident, signal.SIGKILL)
        kills += 1
        previous = view["pid"]
        # Decided: the next attempt planned, or no more.
        def decided():
            v = recovery.providers()[ident]
            return v if v["lifecycle"] == "failed" or (v["lifecycle"] == "restarting" and v.get("nextRestartAt")) else None

        state = wait_until(decided, timeout=30, message=f"{version}: nothing was decided after the Provider ended")
        if state["lifecycle"] == "failed":
            break
        assert kills <= RESTART_LIMIT, f"{version}: restarted again after {kills} ends: {state}"
    assert kills == RESTART_LIMIT + 1, (kills, state)
    assert "자동 재시작" in state["error"] and f"{RESTART_LIMIT}회" in state["error"], state["error"]
    new = ctx.devices.expect(mark, {"A": 1}, f"{version}: the restarts gave up")
    body = f"{name[:59] + '…' if len(name) > 60 else name} · 10분 안에 자동 재시작을 {RESTART_LIMIT}회 시도해 더 이상 다시 시작하지 않습니다. 로그를 확인한 뒤 시작하세요."
    check_push(ctx, new["A"][0], "provider", "ez-provider-" + ident, "", body)
    event = wait_until(lambda: next(iter(diagnostic_events("provider.restart.limit")), None), timeout=15, message="no provider.restart.limit event")
    assert event["level"] == "error", event
    # Started by hand, it runs again for the browser step.
    api(f"/api/providers/{ident}/start", {"epoch": state["epoch"]}, timeout=80)
    recovery.running(ident, other_than=None, timeout=90)
    wait_until(attention_test.providers_ready, timeout=90, message="The Providers were not ready after the start")
    print(
        f"{version}: ended {kills} times -> restarted {RESTART_LIMIT} times, then left failed with one provider push "
        f"(tag ez-provider-<id>, Urgency high, TTL 86400, url /?view=providers&provider=<id>) on the device that chose it only; started again by hand",
        flush=True,
    )


def diagnose_bundle():
    out = ROOT / "push-diagnose"
    done = subprocess.run(
        [str(SCRIPTS / "dev"), "diagnose", "--output", str(out)],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    assert done.returncode == 0, (done.returncode, done.stdout, done.stderr)
    bundle = Path(done.stdout.strip().splitlines()[-1])
    assert bundle.parent == out and bundle.stat().st_mode & 0o777 == 0o600, bundle
    members = {}
    with tarfile.open(bundle, "r:gz") as archive:
        for member in archive.getmembers():
            assert member.isfile() and not member.uname and not member.gname, member.name
            members[member.name] = archive.extractfile(member).read().decode()
    for name in ("manifest.json", "diagnostics.json", "events.jsonl"):
        assert name in members, (name, sorted(members))
    return members


def check_privacy(ctx):
    """No endpoint path, browser key, device label, contact or signing key
    in the diagnostics, the role logs or a diagnose bundle. The scans run
    before anything else is asserted about those places."""
    needles = {}
    for name, minted in ctx.minted.items():
        needles[f"the endpoint of {name}"] = minted["id"]
        needles[f"the p256dh of {name}"] = minted["keys"]["p256dh"]
        needles[f"the auth of {name}"] = minted["keys"]["auth"]
    for label in ctx.labels:
        needles[f"the label {label}"] = label
    needles["the contact"] = CONTACT.removeprefix("mailto:")
    needles["the VAPID private key"] = json.loads((ROOT / "push.json").read_text())["vapid"]["private"]

    def found(text):
        return sorted(what for what, needle in needles.items() if needle in text)

    report = api("/api/diagnostics")
    leaked = found(json.dumps(report, ensure_ascii=False))
    assert not leaked, f"GET /api/diagnostics holds {leaked}"
    lines = log_events("daemon") + log_events("gateway")
    leaked = found(json.dumps(lines, ensure_ascii=False))
    assert not leaked, f"event lines of the role logs hold {leaked}"
    for name in ("daemon.log.1", "daemon.log", "gateway.log.1", "gateway.log"):
        path = ROOT / name
        if path.exists():
            leaked = found(path.read_text(errors="replace"))
            assert not leaked, f"{name} holds {leaked}"
    members = diagnose_bundle()
    for name, text in members.items():
        leaked = found(text)
        assert not leaked, f"{name} in the bundle holds {leaked}"

    # The scans covered the push records: they are in each place.
    assert "push" in report and "push" in json.loads(members["diagnostics.json"]), sorted(report)
    logged = {line["event"] for line in lines}
    bundled = {json.loads(line)["event"] for line in members["events.jsonl"].splitlines() if line}
    assert {"push.gone", "push.send"} <= logged & bundled, (sorted(logged), sorted(bundled))
    # The search finds each of them where it really is, so its silence above means something.
    current = [device for device in ctx.devices.all.values() if device["id"] in registered()]
    shown = found(json.dumps(api("/api/push"), ensure_ascii=False))
    source = (ROOT / "projects.sqlite").as_uri() + "?mode=ro"
    with contextlib.closing(sqlite3.connect(source, uri=True)) as db:
        stored = found(json.dumps(db.execute("SELECT endpoint, p256dh, auth, label FROM push_devices").fetchall(), ensure_ascii=False))
    for device in current:
        assert f"the label {device['label']}" in shown, (device["name"], shown)
        wanted = {f"the {part} of {device['name']}" for part in ("endpoint", "p256dh", "auth")}
        assert wanted <= set(stored), (device["name"], stored)
    assert "the VAPID private key" in found((ROOT / "push.json").read_text())
    assert "the contact" in found(ctx.contact_answer)
    print(
        f"privacy: diagnostics API, role logs and bundle ({len(members)} members, push section and push events included) hold no endpoint path, "
        f"browser key, label, contact or signing key of {len(ctx.minted)} devices; the same search finds them in GET /api/push, the registry and push.json",
        flush=True,
    )


def clean_up(ctx):
    """No device and no pending request are left for the browser step, which
    starts from none."""
    for device in ctx.devices.all.values():
        if device["id"] in registered():
            code, data = daemon_request(device_path(device), method="DELETE")
            assert code == 204, (device["name"], code, data)
    assert registered() == {}, registered()
    for held in ctx.pending:
        items = api("/api/attention?" + urlencode({"session": held["key"]}))["items"]
        item = next((item for item in items if item["id"] == held["item"]["id"]), None)
        if item is None:
            continue
        action = "reject" if "reject" in item["decisions"] else item["decisions"][-1]
        path = session_path(held["key"]) + f"/attention/{quote(item['kind'], safe='')}/{quote(item['id'], safe='')}"
        code, data = daemon_request(path, {"epoch": item["epoch"], "version": item["version"], "action": action})
        assert code == 204, (held["provider"]["version"], code, data[:200])
    wait_until(lambda: not api("/api/attention")["items"], timeout=60, message="a permission request was still pending")
    wait_until(
        lambda: all((session_row(held["key"]) or {}).get("status") not in ("running", "busy", "retry") for held in ctx.pending),
        timeout=60,
        message="a session whose request was answered was still running",
    )
    print("clean up: every device removed and the pending requests answered; push.json and its key stay (no API removes them)", flush=True)


def run(mock, fixture):
    features = api("/ipc")["features"]
    assert "push-v1" in features, features
    providers = sorted(api("/api/state")["providers"], key=lambda p: tuple(int(part) for part in p["version"].split(".")))
    assert [p["version"] for p in providers] == [row["version"] for row in every_pin_registered()], [p["version"] for p in providers]
    ctx = SimpleNamespace(
        mock=mock,
        fixture=fixture,
        devices=Devices(mock),
        providers=providers,
        configs={config["id"]: config for config in json.loads((ROOT / "providers.json").read_text())},
        projects={},
        pending=[],
        minted={},
        labels=[],
        public_key="",
        contact_answer="",
    )
    first = check_default_off(ctx)
    check_devices(ctx, first)
    check_test_push(ctx)
    for provider in providers:
        check_provider(ctx, provider)
    check_filters(ctx)
    check_restart(ctx)
    check_service_answers(ctx)
    check_provider_gives_up(ctx)
    check_privacy(ctx)
    clean_up(ctx)


def main():
    if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
        raise SystemExit("Use ./scripts/test-stack push in a private test instance")
    os.umask(0o077)
    # The mock service's own RFC 8291 Appendix A, VAPID and HTTP checks first.
    subprocess.run(["node", str(SCRIPTS / "push-mock-server.mjs"), "--self-test"], check=True)
    with ThreadingHTTPServer(("127.0.0.1", 0), FixtureModel) as fixture:
        fixture.providers = attention_test.fixture_providers()
        fixture.lock = threading.Lock()
        fixture.release = threading.Event()
        fixture.sequence = 0
        fixture.seen = Counter()
        fixture.holding = Counter()
        fixture.notes = []
        attention_test.configure(fixture.server_port)
        thread = threading.Thread(target=fixture.serve_forever, daemon=True)
        thread.start()
        mock = None
        try:
            mock = MockPush(ROOT / "push-mock")
            mock.wait_ready()
            subprocess.run([SCRIPTS / "dev", "start"], check=True)
            wait_until(attention_test.providers_ready, timeout=75, message="Both Native push fixtures must be ready")
            run(mock, fixture)
        finally:
            fixture.release.set()
            if mock is not None:
                mock.stop()
            fixture.shutdown()
            thread.join()
    print("Push notifications reached every pinned provider.", flush=True)


if __name__ == "__main__":
    main()
