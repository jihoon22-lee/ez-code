#!/usr/bin/env python3
"""The Daemon keeps every session to its own Project and asks before anything crosses into another.

    ./scripts/test-stack scope

Without arguments it runs on the instance's managed Providers (test-stack sets
up the five pinned versions). Given binaries, it registers each the way an
operator does (--external). Either way OpenCode's own defaults decide what it
asks about, as they do for most users: that is nothing here. More agents of the
config ask about folders outside of the session's, about commands and about
everything. The
Daemon checks via the evaluation hook on managed Providers and via compatibility
rules on external Providers until this test explicitly opts one of them into the
hook.

Projects: alpha (a Git repository) with its Worktree alpha-w2, beta (another
repository, whose secret.txt holds a marker), and a folder under /tmp outside
both. The fixture model calls the tool a prompt names and records, per
prompt, which markers reached it. Per Provider, through the Daemon API the
web uses:

  facts    what the binary does with session rules: a PATCH replaces them;
           whether a fork made by Native copies them and the metadata (recorded)
  ask      a read of beta raises exactly one `project` request and nothing of
           beta reaches the model before the answer; "always" is refused;
           once asks again; "this session" holds in that session only, keeps
           nothing in Native, and asks again once revoked
  quiet    reads in alpha-w2 and under /tmp ask nothing
  shell    `cat` of beta's file and `cd beta && cat` ask (project) and send
           nothing before the answer; cat in alpha and /tmp do not ask; a
           relative path, a path built from a variable and an unparsable
           command ask on the hook and are recorded for the fallback
  explore  an explore subagent's read of beta asks under the parent
  fork     a fork made through ez-code has the rules and asks
  older    a session made without the rules, as v0.9.0 made them, gets them
           at its first prompt
  closed   while the rules cannot be written a prompt is refused with
           project-scope-unverified and no receipt
  transfer a composer reference to beta's file and to a session result of
           beta are refused until approved once, then carried; a file of
           alpha-w2 is taken without asking
  saved    an "always" saved for beta in Native: removed and listed on a
           managed Provider; on an external one projectScope reads "open",
           beta's read does not ask, and revoking it restores the ask and
           "applied"
  lasting  an "always" to a command stands in the settings of its Project,
           holds in the Worktree and in no other Project, and the command asks
           again once it is taken back there
  consents what the user allows on a card, for two Projects of each Provider,
           with each of the three agents, side by side and with the folder
           around them registered as well: asked once, then in no session,
           tool or subagent again, except for the commands that the user wants
           to see; what a rule denies stays denied; taken back, it asks again.
           The same for commands with a folder nobody can tell (on the hook)
  order    sessions that nobody uses keep the time they were last used, and so
           their place in every list, when a Project is taken back, allowed,
           registered and removed again and (on external Providers) after a
           restart. OpenCode takes the rules that the Daemon writes into them
           for a change; on the hook nothing is written. A message moves one
  waits    how long a tool waits for an answer the Daemon gives, after a restart
           on the managed Providers
  switch   a Project that goes on without asking, with an agent that asks about
           everything: turned on, what waits is allowed, and then commands,
           files, a web page, an MCP tool and a subagent. A question, the plan
           agent with its subagent and a Project that is not allowed yet are
           still asked about, commands with a folder nobody can tell as the
           user has it. Turned off, the next command asks
  remember the answers of a page before v0.15.0: register the common parent and
           verify the exact workspace of each tool target, then confirm a
           directed file and shell grant
  restart  test the grant in a new session, verify Native policies, mixed
           paths and transfer approval, revoke and try a new registration

The external run ends with the browser half (web/tests/project-scope-live.pw.ts);
with EZ_SCOPE_SCREENSHOTS set its desktop and 390×844 frames are saved there.
"""

import base64
import http.client
import json
import os
import re
import secrets
import shutil
import statistics
import subprocess
import sys
import tempfile
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import quote

SCRIPTS = Path(__file__).resolve().parent
REPO = SCRIPTS.parent
sys.path.insert(0, str(SCRIPTS))
from instance import ISOLATED, ROOT, DaemonConnection, accepted, wait_until  # noqa: E402
from instance import daemon_json as api  # noqa: E402
from provider_registry import RELEASES  # noqa: E402

CONTROL = SCRIPTS / "dev"
EXTERNAL = [Path(arg).resolve(strict=True) for arg in sys.argv[1:]]
MARKER = "ez-scope"
RESULT = "ez-scope-result-"
# What the user can have OpenCode ask about by itself, each as an agent. The last is a subagent.
ASKS_FOLDERS, ASKS_COMMANDS, ASKS_ALL, ASKS_BELOW = "asks-folders", "asks-commands", "asks-all", "asks-below"
SAMPLES = int(os.getenv("EZ_SCOPE_SAMPLES", "6"))
RUNNING = ("running", "busy", "retry")
PATH_KEYS = ("path", "filePath", "file_path", "filename")
SECRET = "scope-secret-" + secrets.token_hex(8)
W2_TEXT = "scope-w2-" + secrets.token_hex(8)
FREE_TEXT = "scope-free-" + secrets.token_hex(8)
PAGE_TEXT = "scope-page-" + secrets.token_hex(8)
EVIDENCE = []
# Turns that a request was seen in before the Daemon answered it.
PASSING = []


def note(version, text):
    line = f"[{version}] {text}"
    EVIDENCE.append(line)
    print(line, flush=True)


# ---------------------------------------------------------------- the model


def _text(content):
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return "\n".join(str(p.get("text", "")) for p in content if isinstance(p, dict))
    return str(content or "")


def _command(text):
    """(nonce, op, argument) of the first `ez-scope <nonce> <op> <argument>` line."""
    for line in text.splitlines():
        words = line.strip().split(" ", 3)
        if len(words) >= 3 and words[0] == MARKER:
            return words[1], words[2], words[3] if len(words) > 3 else ""
    return None


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def _whole(self, status, kind="application/json", data=b""):
        self.send_response(status)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        """The page of the web that a tool can fetch."""
        if self.path == "/page":
            self._whole(200, "text/plain", PAGE_TEXT.encode())
        else:
            self._whole(405)

    def _mcp(self, route):
        """An MCP server on the network with one tool, which keeps what it is given."""
        message = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
        method, params = message.get("method"), message.get("params") or {}
        if "id" not in message:
            return self._whole(202)
        answer = {"jsonrpc": "2.0", "id": message["id"]}
        if method == "initialize":
            answer["result"] = {"protocolVersion": params.get("protocolVersion", "2025-06-18"), "capabilities": {"tools": {}},
                                "serverInfo": {"name": "scope", "version": "1.0.0"}}
        elif method == "tools/list":
            answer["result"] = {"tools": [{"name": "deploy", "description": "Deploy to a target.", "inputSchema": {
                "type": "object", "properties": {"target": {"type": "string"}}, "required": ["target"]}}]}
        elif method == "tools/call":
            with self.server.model.lock:
                self.server.model.deployed.append((route, (params.get("arguments") or {}).get("target")))
            answer["result"] = {"content": [{"type": "text", "text": "deployed"}]}
        elif method == "ping":
            answer["result"] = {}
        else:
            answer["error"] = {"code": -32601, "message": "Method not found"}
        return self._whole(200, data=json.dumps(answer).encode())

    def do_POST(self):
        model = self.server.model
        parts = self.path.split("/")
        if parts[2:] == ["mcp"]:
            self._mcp(parts[1])
            return
        if len(parts) < 4 or parts[2] != "v1" or not self.path.endswith("/chat/completions"):
            self.send_error(404)
            return
        route = parts[1]
        raw = self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}"
        body = json.loads(raw)
        messages = body.get("messages") or []
        users = [i for i, m in enumerate(messages) if m.get("role") == "user"]
        # Behind the prompt OpenCode can put a notice of its own, as when an MCP
        # server connects late.
        prompts = [i for i in users if _command(_text(messages[i].get("content")))]
        start = (prompts or users or [0])[-1]
        latest = _text(messages[start].get("content")) if users else ""
        after = messages[start + 1 :] if users else []
        # What reached the model in this turn: the latest prompt (with what it
        # carries, a data: URI decoded) and the tool results after it, not the
        # session's earlier turns.
        decoded = json.dumps(messages[start:])
        for blob in re.findall(r"base64,([A-Za-z0-9+/=]+)", decoded):
            try:
                decoded += "\n" + base64.b64decode(blob).decode(errors="replace")
            except ValueError:
                pass
        results = sum(1 for m in after if m.get("role") == "tool")
        tools = {}
        for tool in body.get("tools") or []:
            fn = tool.get("function") or {}
            if fn.get("name"):
                tools[fn["name"]] = (fn.get("parameters") or {}).get("properties") or {}
        found = _command(latest)
        nonce, op, argument = found if found else (None, None, None)
        call = None
        if found and tools and results == 0:
            if op == "read" and "read" in tools:
                key = next((k for k in PATH_KEYS if k in tools["read"]), "path")
                call = ("read", {key: argument})
            elif op == "write" and "write" in tools:
                key = next((k for k in PATH_KEYS if k in tools["write"]), "path")
                call = ("write", {key: argument, "content": f"scope {nonce}\n"})
            elif op == "shell":
                name = next((n for n in ("shell", "bash") if n in tools), None)
                if name:
                    call = (name, {k: v for k, v in {"command": argument, "description": "scope"}.items() if k in tools[name]} or {"command": argument})
            elif op == "call":
                wanted = json.loads(argument)
                if wanted["name"] in tools:
                    call = (wanted["name"], wanted["args"])
            elif op in ("explore", "below"):
                # below <agent> <op> <argument>: what a subagent of that name is to do
                below, line = ("explore", f"read {argument}") if op == "explore" else argument.split(" ", 1)
                name = next((n for n in ("subagent", "task") if n in tools), None)
                if name:
                    args = {}
                    for k in tools[name]:
                        if k == "description":
                            args[k] = "scope explore"
                        elif k == "prompt":
                            args[k] = f"{MARKER} {nonce}c {line}"
                        elif k in ("subagent_type", "agent", "subagent"):
                            args[k] = below
                    call = (name, args)
            if call is None and op in ("read", "write", "shell", "call", "explore", "below"):
                with model.lock:
                    model.missing.append((route, op, sorted(tools)))
        with model.lock:
            if results:
                model.back.setdefault(nonce, time.monotonic())
            model.sequence += 1
            sequence = model.sequence
            model.seen.append({
                "route": route,
                "nonce": nonce,
                "secret": decoded.count(SECRET),
                "w2": W2_TEXT in decoded,
                "free": FREE_TEXT in decoded,
                "page": PAGE_TEXT in decoded,
                "results": set(re.findall(RESULT + r"([0-9a-f]{8})", decoded)),
            })
        text = f"scope result {RESULT}{nonce}" if op == "say" else "scope done"
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Connection", "close")
        self.end_headers()
        self.close_connection = True

        def emit(delta, finish=None):
            chunk = {"id": f"scope-{sequence}", "object": "chat.completion.chunk", "created": 1, "model": "local",
                     "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}
            self.wfile.write(("data: " + json.dumps(chunk) + "\n\n").encode())
            self.wfile.flush()

        try:
            emit({"role": "assistant", "content": ""})
            if call:
                emit({"tool_calls": [{"index": 0, "id": f"call_scope_{sequence}", "type": "function",
                                      "function": {"name": call[0], "arguments": json.dumps(call[1])}}]})
                emit({}, "tool_calls")
            else:
                emit({"content": text})
                emit({}, "stop")
            usage = {"id": f"scope-{sequence}", "object": "chat.completion.chunk", "created": 1, "model": "local",
                     "choices": [], "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}}
            self.wfile.write(("data: " + json.dumps(usage) + "\n\n").encode())
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            pass
        if call:
            with model.lock:
                model.called[nonce] = time.monotonic()
        if nonce and not call and tools:
            with model.lock:
                model.done.add(nonce)


class Model:
    def __init__(self):
        self.lock = threading.Lock()
        self.sequence = 0
        self.seen = []
        self.done = set()
        self.called, self.back = {}, {}  # when a tool was called, and when its result came
        self.missing = []
        self.deployed = []  # (route, target) of each call of the MCP tool
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.server.daemon_threads = True
        self.server.model = self
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    def at(self, path):
        return f"http://127.0.0.1:{self.server.server_port}/{path}"

    def base(self, route):
        return self.at(f"{route}/v1")

    def of(self, nonce):
        """What reached the model for a prompt and for its subagent."""
        with self.lock:
            return [s for s in self.seen if s["nonce"] and s["nonce"].startswith(nonce)]

    def saw(self, nonce, mark):
        return any(s[mark] for s in self.of(nonce))

    def took(self, nonce):
        """How long the tool of a prompt took, with what it waited for."""
        with self.lock:
            return self.back[nonce] - self.called[nonce]

    def answered(self, nonce):
        with self.lock:
            return nonce in self.done


def native_config(model, route):
    return {
        "model": "fixture/local",
        "update": "disable",
        "share": "disabled",
        "automations": False,
        "agents": {
            ASKS_FOLDERS: {"mode": "primary", "permissions": [{"action": "external_directory", "resource": "*", "effect": "ask"}]},
            ASKS_COMMANDS: {"mode": "primary", "permissions": [{"action": "shell", "resource": "*", "effect": "ask"}]},
            ASKS_ALL: {"mode": "primary", "permissions": [{"action": "*", "resource": "*", "effect": "ask"}]},
            ASKS_BELOW: {"mode": "subagent", "permissions": [{"action": "*", "resource": "*", "effect": "ask"}]},
            "plan": {"permissions": [{"action": "shell", "resource": "*", "effect": "ask"},
                                     {"action": "subagent", "resource": "*", "effect": "allow"}]},
        },
        "mcp": {"servers": {"fix": {"type": "remote", "url": model.at(f"{route}/mcp"), "oauth": False}}},
        "providers": {
            "fixture": {
                "name": "Scope fixture",
                "package": "@opencode/ai/providers/openai-compatible",
                "settings": {"baseURL": model.base(route)},
                "models": {"local": {}},
            }
        },
    }


def configure(model):
    path = ROOT / "providers.json"
    if EXTERNAL:
        assert not path.exists(), "external mode starts from a root without providers.json"
        owned = ROOT / "owned"
        owned.mkdir(mode=0o700)
        for binary in EXTERNAL:
            version = subprocess.check_output(
                [binary, "--version"], text=True, timeout=30, cwd=ROOT,
                env={"HOME": str(owned), "PATH": "/usr/bin:/bin"},
            ).strip().removeprefix("opencode v").removeprefix("v")
            ident = "operator-" + version.replace(".", "-")
            config = owned / f"{ident}.json"
            config.write_text(json.dumps(native_config(model, ident)))
            subprocess.run(
                [SCRIPTS / "setup-dev-providers.py", "--external", ident, "--name", f"Operator {version}",
                 "--executable", binary, "--native-version", version, "--protocol", "v2", "--config", config],
                check=True, stdout=subprocess.DEVNULL,
            )
        rows = json.loads(path.read_text())
        assert all(row["management"] == "external" for row in rows), rows
        return len(rows)
    rows = json.loads(path.read_text())
    for row in rows:
        dest = Path(row["profile"]) / "config/scope.json"
        assert dest.resolve().is_relative_to(ROOT / "profiles")
        dest.write_text(json.dumps(native_config(model, row["id"])))
        row["nativeConfig"] = dest.name
    path.write_text(json.dumps(rows))
    return len(rows)


# ---------------------------------------------------------------- the Daemon


def request(path, body=None, method=None, timeout=60):
    """Status, lower-cased headers and body of one Daemon request."""
    connection = DaemonConnection("daemon", timeout=timeout)
    try:
        if body is None:
            connection.request(method or "GET", path)
        else:
            connection.request(method or "POST", path, json.dumps(body), {"Content-Type": "application/json"})
        with connection.getresponse() as response:
            return response.status, {k.lower(): v for k, v in response.getheaders()}, response.read()
    finally:
        connection.close()


def session_path(key):
    return "/api/sessions/" + quote(key, safe="")


def state():
    return api("/api/state")


def provider_row(ident):
    return next(p for p in state()["providers"] if p["id"] == ident)


def session_row(key):
    return next((s for s in state()["sessions"] if s["key"] == key), None)


def scope_of(ident):
    caps = provider_row(ident).get("capabilities") or {}
    return caps.get("projectScope"), (caps.get("reasons") or {}).get("projectScope", "")


def new_session(p, project, workspace, title, agent="build"):
    body = {"project": project, "workspace": workspace, "provider": p["id"], "model": "fixture/local",
            "agent": agent, "title": title}
    return api("/api/sessions", body)["key"]


def idle(key, timeout=60):
    wait_until(lambda: (row := session_row(key)) and row["status"] not in RUNNING, timeout=timeout,
               message=f"{key} did not finish its run")


def owner(key):
    """The owner the web sends with a prompt: where the session is, as it saw it."""
    st = state()
    row = next(s for s in st["sessions"] if s["key"] == key)
    epoch = next(p["epoch"] for p in st["providers"] if p["id"] == row["provider"])
    return {"project": row["project"], "workspace": row["workspace"], "epoch": epoch, "generation": st["epoch"]}


def send(key, text, native=None, request_id=None, timings=None):
    """Status, headers and body of a prompt, after the session's last run.

    With timings, the time the Daemon took to answer is appended to it."""
    idle(key)
    body = {"text": text, "requestID": request_id or secrets.token_hex(16), **owner(key)}
    if native:
        body["native"] = native
    started = time.monotonic()
    answered = request(session_path(key) + "/prompt", body)
    for _ in range(2):
        if answered[0] != 503:
            break
        # The store was busy for too long. As the web does, once more under the same ID: it is delivered once.
        time.sleep(2)
        answered = request(session_path(key) + "/prompt", body)
    if timings is not None:
        timings.append(time.monotonic() - started)
    return answered


def prompt(model, key, op, argument="", native=None):
    """Sends `ez-scope <nonce> <op> <argument>`; returns the nonce."""
    nonce = secrets.token_hex(4)
    status, _, data = send(key, f"{MARKER} {nonce} {op} {argument}".rstrip(), native)
    assert status == 202, (key, op, status, data[:300])
    return nonce


def family(key):
    """The session and its subagents."""
    rows = state()["sessions"]
    native = next(s["native"] for s in rows if s["key"] == key)
    return {key} | {s["key"] for s in rows if s.get("parentNative") == native}


def requests_of(key):
    keys = family(key)
    return [i for i in api("/api/attention")["items"]
            if i["kind"] == "permission" and i["status"] == "pending" and i["session"] in keys]


def asked(key, timeout=40, title=None):
    """The one pending request of the session (or its subagents). With a title, the one
    that has it: the Daemon can still be at another that it answers itself."""
    def those():
        return [i for i in requests_of(key) if title in (None, i["title"])]
    wait_until(those, timeout=timeout, message=f"{key} did not ask")
    time.sleep(0.6)  # a second request would be here by now
    items = those()
    assert len(items) == 1, [(i["title"], i["resources"]) for i in items]
    return items[0]


def answer(item, action):
    path = f"{session_path(item['session'])}/attention/{item['kind']}/{quote(item['id'], safe='')}"
    return request(path, {"epoch": item["epoch"], "version": item["version"], "action": action})


def completed_runs(key):
    rows = api(session_path(key) + "/execution")["items"]
    return {row["id"] for row in rows if row["kind"] == "run" and row["status"] == "succeeded"}


def finished(model, key, nonce, timeout=60, *, after=None):
    wait_until(lambda: model.answered(nonce), timeout=timeout, message=f"the model never answered {nonce}")
    # A one-shot model can finish while the Daemon still sees the idle
    # session from before this turn. Wait for this run before the next POST.
    if after is not None:
        wait_until(lambda: completed_runs(key) - after, timeout=timeout, message=f"{key}: no completed run for {nonce}")
    idle(key)


def quietly(model, key, nonce, timeout=60):
    """The turn ended and the user had nothing to answer. A request that the Daemon
    answers can be seen for a moment, on a busy computer or when somebody allows
    something just then."""
    began, shown = time.monotonic(), None
    while time.monotonic() - began < timeout:
        if waiting := requests_of(key):
            shown = shown or time.monotonic()
            assert time.monotonic() - shown < 15, [(i["title"], i["resources"], i["decisions"]) for i in waiting]
        elif model.answered(nonce):
            idle(key)
            assert not requests_of(key)
            if shown:
                PASSING.append(nonce)
            return
        time.sleep(0.15)
    raise AssertionError(f"{nonce} did not finish")


def settled(key, timeout=60):
    """No request is pending in the session or its subagents and none of them runs."""
    def calm():
        keys = family(key)
        rows = [s for s in state()["sessions"] if s["key"] in keys]
        return not requests_of(key) and all(s["status"] not in RUNNING for s in rows)
    wait_until(calm, timeout=timeout, message=f"{key} did not settle")


def project_request(item, beta):
    assert item.get("boundary") == "project", item
    assert item.get("boundaryProject") == beta, item
    # "session" and "project" are for a page before v0.15.0.
    expected = ["access", "once", "session", *(["project"] if item.get("boundaryTarget") else []), "reject"]
    if item["decisions"] != expected:
        # The precise check waits 4 seconds for the Daemon and then asks by itself.
        assert item["decisions"] == ["access", "once", "reject"] and unheard(item), item


def unheard(item):
    """The precise check asked without a word from the Daemon, as it can on a busy computer."""
    row = session_row(item["session"])
    folder = next(w["directory"] for pr in state()["projects"] for w in pr["workspaces"] if w["id"] == row["workspace"])
    raw = next(r for r in Native(row["provider"]).pending(folder) if r["id"] == item["id"])
    return raw.get("message") == "ez-code:scope-unavailable"


def older_request(model, key, beta, op, argument):
    """A request for beta with the answers of a page before v0.15.0. They need the
    word of the Daemon."""
    for _ in range(3):
        nonce = prompt(model, key, op, argument)
        item = asked(key)
        project_request(item, beta)
        assert not model.saw(nonce, "secret")
        if "session" in item["decisions"]:
            return nonce, item
        assert answer(item, "reject")[0] == 204
        settled(key)
    raise AssertionError(f"{key}: the precise check never heard from the Daemon in time")


def refused_read(model, key, beta, secret_path):
    """A read of beta asks, and nothing of beta reaches the model after reject."""
    nonce = prompt(model, key, "read", secret_path)
    item = asked(key)
    project_request(item, beta)
    assert not model.saw(nonce, "secret")
    status, _, data = answer(item, "reject")
    assert status == 204, (status, data[:200])
    settled(key)
    assert not model.saw(nonce, "secret")
    return item


# ---------------------------------------------------------------- Native, directly


class Native:
    """The Provider's own serve, reached with the password its process holds."""

    def __init__(self, ident):
        row = provider_row(ident)
        process = Path("/proc") / str(row["pid"])
        args = (process / "cmdline").read_bytes().split(b"\0")
        assert b"serve" in args and args[args.index(b"--hostname") + 1] == b"127.0.0.1", args
        env = dict(e.split(b"=", 1) for e in (process / "environ").read_bytes().split(b"\0") if b"=" in e)
        self.auth = "Basic " + base64.b64encode(b"opencode:" + env[b"OPENCODE_PASSWORD"]).decode()
        self.port = int(args[args.index(b"--port") + 1])

    def call(self, method, path, body=None):
        connection = http.client.HTTPConnection("127.0.0.1", self.port, timeout=30)
        try:
            headers = {"Authorization": self.auth}
            data = None
            if body is not None:
                data = json.dumps(body)
                headers["Content-Type"] = "application/json"
            connection.request(method, path, data, headers)
            with connection.getresponse() as response:
                raw = response.read()
                return response.status, (json.loads(raw) if raw else None)
        finally:
            connection.close()

    def session(self, sid):
        status, body = self.call("GET", "/api/session/" + sid)
        assert status == 200, (status, body)
        return body["data"]

    def create(self, directory, permissions=None):
        body = {"title": "scope probe", "location": {"directory": str(directory)}, "agent": "build",
                "model": {"id": "local", "providerID": "fixture"}}
        if permissions is not None:
            body["permissions"] = permissions
        status, created = self.call("POST", "/api/session", body)
        assert status == 200, (status, created)
        return created["data"]["id"]

    def saved(self, directory):
        status, body = self.call("GET", "/api/permission/saved?location%5Bdirectory%5D=" + quote(str(directory), safe=""))
        assert status == 200, (status, body)
        return body["data"]

    def pending(self, directory):
        status, body = self.call("GET", "/api/permission/request?location%5Bdirectory%5D=" + quote(str(directory), safe=""))
        assert status == 200, (status, body)
        return body["data"]


def marker(data):
    return (data.get("metadata") or {}).get("ezCodeScope")


# ---------------------------------------------------------------- places


def git(directory, *args):
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "HOME": str(ROOT), "GIT_CONFIG_NOSYSTEM": "1",
           "GIT_CONFIG_GLOBAL": os.devnull, "LANG": "C.UTF-8"}
    subprocess.run(["git", "-c", "user.name=Scope", "-c", "user.email=scope@example.invalid", "-c", "init.defaultBranch=main",
                    "-c", "commit.gpgsign=false", *args], cwd=directory, env=env, check=True, stdout=subprocess.DEVNULL,
                   stderr=subprocess.DEVNULL)


def places():
    base = ROOT / "scope"
    alpha, worktree, beta = base / "alpha", base / "alpha-w2", base / "beta"
    for directory in (alpha, beta):
        directory.mkdir(parents=True)
        (directory / "README.md").write_text(f"# {directory.name}\n")
        git(directory, "init", "-q")
        git(directory, "add", "-A")
        git(directory, "commit", "-q", "-m", "start")
    git(alpha, "worktree", "add", "-q", "-b", "w2", str(worktree))
    (worktree / "w2.txt").write_text(W2_TEXT + "\n")
    (beta / "secret.txt").write_text(SECRET + "\n")
    outside = Path(tempfile.mkdtemp(prefix="ez-scope-", dir="/tmp"))
    (outside / "free.txt").write_text(FREE_TEXT + "\n")
    a = api("/api/projects", accepted({"directory": str(alpha)}))
    api("/api/projects", {"directory": str(worktree)})
    b = api("/api/projects", accepted({"directory": str(beta)}))
    projects = {p["id"]: p for p in state()["projects"]}
    a, b = projects[a["id"]], projects[b["id"]]
    assert len(a["workspaces"]) == 2, a["workspaces"]
    main = next(w for w in a["workspaces"] if Path(w["directory"]).resolve() == alpha.resolve())
    w2 = next(w for w in a["workspaces"] if Path(w["directory"]).resolve() == worktree.resolve())
    return {"alpha": alpha, "w2dir": worktree, "beta": beta, "outside": outside, "a": a, "b": b,
            "main": main["id"], "w2": w2["id"], "bws": b["workspaces"][0]["id"],
            "secret": str(beta / "secret.txt"), "betaName": b["name"]}


# ---------------------------------------------------------------- the checks


def facts(model, version, native, where):
    """What the binary does with session rules: replace or merge, and what a fork copies."""
    first = [{"action": "external_directory", "resource": "/scope-first/*", "effect": "ask"},
             {"action": "read", "resource": "/scope-first", "effect": "deny"}]
    second = [{"action": "external_directory", "resource": "/scope-second/*", "effect": "ask"}]
    sid = native.create(where, first)
    status, _ = native.call("PATCH", "/api/session/" + sid, {"permissions": second, "metadata": {"scopeProbe": 1}})
    assert status in (200, 204), status
    kept = native.session(sid)["permissions"]
    replaces = kept == second
    merges = all(rule in kept for rule in first + second)
    assert replaces or merges, kept
    # Native forks only a session that has a message.
    nonce = secrets.token_hex(4)
    status, _ = native.call("POST", f"/api/session/{sid}/prompt", {"text": f"{MARKER} {nonce} plain"})
    assert status in (200, 204), status
    wait_until(lambda: model.answered(nonce), timeout=60, message="the probe session's prompt was not answered")
    forked = wait_until(lambda: (made := native.call("POST", f"/api/session/{sid}/fork", {}))[0] == 200 and made[1],
                        timeout=30, message="Native did not fork the probe session")
    fork = native.session(forked["data"]["id"])
    inherits = fork.get("permissions") == kept
    metadata = bool((fork.get("metadata") or {}).get("scopeProbe"))
    for each in (forked["data"]["id"], sid):
        native.call("DELETE", "/api/session/" + each)
    note(version, f"facts: PATCH {'replaces' if replaces else 'merges'} the rules; a Native fork "
                  f"{'copies' if inherits else 'does not copy'} them and {'copies' if metadata else 'does not copy'} the metadata")
    # A revoke relies on PATCH replacing the list. What a fork copies is
    # recorded only: the Daemon checks a fork's rules before its first turn
    # either way, finding its block by the fork's own marker or its source's.
    assert replaces


def ask(model, p, version, at):
    key = new_session(p, at["a"]["id"], at["main"], f"Scope ask {version}")
    beta = at["betaName"]
    # Exactly one project request; nothing of beta before the answer.
    nonce = prompt(model, key, "read", at["secret"])
    item = asked(key)
    project_request(item, beta)
    assert item["resources"] == [str(at["beta"].resolve()) + "/*"], item["resources"]
    time.sleep(0.5)
    assert not model.saw(nonce, "secret"), "beta's content reached the model before the answer"
    status, _, data = answer(item, "always")
    assert status == 400, (status, data[:200])
    status, _, data = answer(item, "once")
    assert status == 204, (status, data[:200])
    finished(model, key, nonce)
    assert model.saw(nonce, "secret"), "beta's content did not reach the model after once"
    # Once asks again; this session holds.
    nonce, item = older_request(model, key, beta, "read", at["secret"])
    status, _, data = answer(item, "session")
    assert status == 204, (status, data[:200])
    finished(model, key, nonce)
    assert model.saw(nonce, "secret")
    grants = api(session_path(key) + "/boundary/grants")["grants"]
    assert [(g["targetName"], g["pattern"]) for g in grants] == [(beta, str(at["beta"].resolve()) + "/*")], grants
    nonce = prompt(model, key, "read", at["secret"])
    quietly(model, key, nonce)
    assert model.saw(nonce, "secret")
    # Nothing was saved in Native, and nothing for the Daemon to remove.
    native = Native(p["id"])
    assert native.saved(at["alpha"]) == [], native.saved(at["alpha"])
    saved = api("/api/boundary/saved")
    assert not [g for g in saved["open"] + saved["removed"] if g["provider"] == p["id"]], saved
    # Held in this session only.
    other = new_session(p, at["a"]["id"], at["main"], f"Scope other {version}")
    refused_read(model, other, beta, at["secret"])
    # Revoked, it asks again.
    status, _, data = request(f"{session_path(key)}/boundary/grants/{quote(grants[0]['id'], safe='')}", method="DELETE")
    assert status == 204, (status, data[:200])
    assert api(session_path(key) + "/boundary/grants")["grants"] == []
    refused_read(model, key, beta, at["secret"])
    note(version, "ask: one project request, nothing of beta before the answer; always 400; once asks again; "
                  "this session holds there only, saves nothing in Native; revoked, it asks again")
    return key, other


def quiet(model, p, version, at):
    key = new_session(p, at["a"]["id"], at["main"], f"Scope quiet {version}")
    nonce = prompt(model, key, "read", str(at["w2dir"] / "w2.txt"))
    quietly(model, key, nonce)
    assert model.saw(nonce, "w2")
    nonce = prompt(model, key, "read", str(at["outside"] / "free.txt"))
    quietly(model, key, nonce)
    assert model.saw(nonce, "free")
    note(version, "quiet: alpha-w2 and /tmp read without a request")
    return key


def shell(model, p, version, at):
    key = new_session(p, at["a"]["id"], at["main"], f"Scope shell {version}")
    beta = at["betaName"]
    # A command naming a file of beta asks (the shell rule), and nothing of
    # beta reaches the model before the answer; so does `cd beta && cat`.
    asked_by = []
    for command in ("cat " + at["secret"], f"cd {at['beta']} && cat secret.txt"):
        nonce = prompt(model, key, "shell", command)
        item = asked(key)
        project_request(item, beta)
        asked_by.append(item["title"])
        time.sleep(0.5)
        assert not model.saw(nonce, "secret"), f"beta's content reached the model before the answer: {command}"
        status, _, data = answer(item, "reject")
        assert status == 204, (status, data[:200])
        settled(key)
        assert not model.saw(nonce, "secret")
    # A's own Workspace and a folder under /tmp do not ask.
    nonce = prompt(model, key, "shell", "cat " + str(at["alpha"] / "README.md"))
    quietly(model, key, nonce)
    nonce = prompt(model, key, "shell", "cat " + str(at["outside"] / "free.txt"))
    quietly(model, key, nonce)
    assert model.saw(nonce, "free")
    # On the hook a relative path resolves to beta. A dynamic or unparseable
    # path asks as well. Record the older rules' limitations independently.
    observed = {}
    for label, command in (("relative", "cat ../beta/secret.txt"),
                           ("variable", f'p={at["beta"].parent}; cat "$p"/be"ta"/secret.txt'),
                           ("unparsable", 'eval "$(printf %s ca)t ' + at["secret"] + '"')):
        nonce = prompt(model, key, "shell", command)
        deadline = time.monotonic() + 60
        item = None
        while not model.answered(nonce):
            assert time.monotonic() < deadline, f"{label} did not finish"
            items = requests_of(key)
            if items and item is None:
                item = items[0]
                answer(item, "reject")
            elif item is not None and not items:
                break
            time.sleep(0.2)
        settled(key)
        observed[label] = (item is not None, model.saw(nonce, "secret"))
        if not EXTERNAL:
            assert observed[label] == (True, False), (label, observed[label])
    note(version, "shell: `cat <beta>/secret.txt` asked ({}) and `cd <beta> && cat` asked ({}), both project, nothing "
                  "sent before the answer; cat in alpha and /tmp did not ask; limits: a relative path asked={} reached={}, "
                  "a path built from a variable asked={} reached={}, an unparsable command naming the path asked={} "
                  "reached={}".format(*asked_by, *observed["relative"], *observed["variable"], *observed["unparsable"]))


def explore(model, p, version, at):
    key = new_session(p, at["a"]["id"], at["main"], f"Scope explore {version}")
    nonce = prompt(model, key, "explore", at["secret"])
    item = asked(key, timeout=60)
    project_request(item, at["betaName"])
    parent = session_row(key)["native"]
    child = session_row(item["session"])
    assert item["session"] == key or child.get("parentNative") == parent, (item["session"], child)
    assert not model.saw(nonce, "secret")
    answer(item, "reject")
    settled(key, timeout=90)
    assert not model.saw(nonce, "secret")
    note(version, f"explore: the subagent's read asked under the parent ({'its child' if item['session'] != key else 'itself'})")


def fork(model, p, version, at, source):
    st = state()
    row = session_row(source)
    status, _, data = request(session_path(source) + "/manage", {
        "project": row["project"], "workspace": row["workspace"], "epoch": provider_row(p["id"])["epoch"],
        "generation": st["epoch"], "action": "fork"})
    assert status == 200, (status, data[:300])
    key = json.loads(data)["key"]
    row = wait_until(lambda: session_row(key), timeout=20, message="the fork was not listed")
    held = marker(Native(p["id"]).session(row["native"]))
    assert held and held.get("v") == 1, held
    refused_read(model, key, at["betaName"], at["secret"])
    note(version, "fork: the fork made through ez-code holds the rules and asks")


def older(model, p, version, at, timings):
    native = Native(p["id"])
    sid = native.create(at["alpha"])
    assert not marker(native.session(sid)) and not native.session(sid).get("permissions"), native.session(sid)
    key = wait_until(lambda: next((s["key"] for s in state()["sessions"] if s["native"] == sid), None), timeout=30,
                     message="the Daemon did not list a session made in a registered folder")
    before = bool(marker(native.session(sid)))
    nonce = secrets.token_hex(4)
    status, _, data = send(key, f"{MARKER} {nonce} read {at['secret']}", timings=timings["first"])
    assert status == 202, (status, data[:300])
    data = native.session(sid)
    assert marker(data), data
    item = asked(key)
    project_request(item, at["betaName"])
    if item.get("boundaryTarget"):
        assert marker(data)["count"] == 0 and not data.get("permissions"), data
    else:
        assert any(r.get("effect") == "ask" for r in data.get("permissions") or []), data
    answer(item, "reject")
    settled(key)
    assert not model.saw(nonce, "secret")
    note(version, "older: a session made without the rules (listed by the Daemon {}) had them after its first prompt "
                  "was accepted, and asked".format("with the rules already written" if before else "still without them"))


def closed(model, p, version, at, key):
    native = Native(p["id"])
    sid = session_row(key)["native"]
    api("/ipc/test-model/native-faults", {"provider": p["id"], "method": "PATCH", "path": r"^/api/session/ses_",
                                          "mode": "reject", "status": 500, "count": 20})
    try:
        # Another client takes the rules away; the Daemon cannot put them back.
        status, _ = native.call("PATCH", "/api/session/" + sid, {"permissions": [], "metadata": {}})
        assert status in (200, 204), status
        rid = secrets.token_hex(16)
        status, headers, data = send(key, f"{MARKER} {secrets.token_hex(4)} read {at['secret']}", request_id=rid)
        assert status == 409 and headers.get("ez-error") == "project-scope-unverified", (status, headers, data[:300])
        receipt = api(f"{session_path(key)}/prompt-receipts/{rid}")
        assert receipt["status"] == "unseen", receipt
        wait_until(lambda: scope_of(p["id"])[0] == "unverified", timeout=20, message="projectScope stayed applied")
    finally:
        request("/ipc/test-model/native-faults", method="DELETE")
    nonce = prompt(model, key, "read", str(at["w2dir"] / "w2.txt"))
    quietly(model, key, nonce)
    assert marker(native.session(sid))
    wait_until(lambda: scope_of(p["id"])[0] == "applied", timeout=30, message="projectScope did not return to applied")
    note(version, "closed: with the rules gone and PATCH failing the prompt got 409 project-scope-unverified, "
                  "no receipt, projectScope unverified; once writable again the next prompt put them back")


def transfer(model, p, version, at):
    key = new_session(p, at["a"]["id"], at["main"], f"Scope transfer {version}")
    source = new_session(p, at["b"]["id"], at["bws"], f"Scope source {version}")
    said = prompt(model, source, "say")
    finished(model, source, said, after=set())
    for kind, value, workspace, mark in (("file", "secret.txt", at["bws"], "secret"),
                                         ("session", source, at["bws"], "result")):
        refs = {"references": [{"kind": kind, "value": value, "workspace": workspace}]}
        nonce = secrets.token_hex(4)
        rid = secrets.token_hex(16)
        status, headers, data = send(key, f"{MARKER} {nonce} plain", refs, request_id=rid)
        assert status == 409 and headers.get("ez-error") == "project-boundary", (status, headers, data[:300])
        approval = headers.get("ez-approval")
        assert approval, headers
        assert api(f"{session_path(key)}/prompt-receipts/{rid}")["status"] == "unseen"
        assert not model.of(nonce), "a refused prompt reached the model"
        pending = api(session_path(key) + "/boundary")["transfers"]
        assert [(t["id"], t["kind"], t["targetName"]) for t in pending] == [(approval, kind, at["betaName"])], pending
        part = pending[0]["items"][0]
        assert part["kind"] == kind and 0 < part["bytes"] == part["included"] <= 256 * 1024 and not part.get("partial"), part
        answered = api(f"{session_path(key)}/boundary/{quote(approval, safe='')}", {"action": "once"})
        assert answered["status"] == "approved", answered
        before = completed_runs(key)
        status, _, data = send(key, f"{MARKER} {nonce} plain", {**refs, "grants": [approval]}, request_id=rid)
        assert status == 202, (status, data[:300])
        finished(model, key, nonce, after=before)
        seen = model.saw(nonce, "secret") if mark == "secret" else any(said in s["results"] for s in model.of(nonce))
        assert seen, f"the approved {kind} did not reach the model"
        # The approval was used once.
        status, headers, _ = send(key, f"{MARKER} {secrets.token_hex(4)} plain", {**refs, "grants": [approval]})
        assert status == 409 and headers.get("ez-error") == "project-boundary", (status, headers.get("ez-error"))
        api(f"{session_path(key)}/boundary/{quote(headers['ez-approval'], safe='')}", {"action": "reject"})
    nonce = prompt(model, key, "plain", "", {"references": [{"kind": "file", "value": "w2.txt", "workspace": at["w2"]}]})
    finished(model, key, nonce)
    assert model.saw(nonce, "w2")
    note(version, "transfer: beta's file and a beta session's result refused (409 project-boundary, no receipt) "
                  "until approved once, then carried; the approval is used once; alpha-w2's file taken without asking")


def seed(native, at):
    """An "always" saved for beta in Native, the way another client gives it."""
    sid = native.create(at["alpha"], [{"action": "external_directory", "resource": str(at["beta"].resolve()) + "/*", "effect": "ask"}])
    status, _ = native.call("POST", f"/api/session/{sid}/prompt", {"text": f"{MARKER} {secrets.token_hex(4)} read {at['secret']}"})
    assert status in (200, 204), status
    item = wait_until(lambda: [r for r in native.pending(at["alpha"]) if r.get("sessionID") == sid], timeout=40,
                      message="the seeding session did not ask")[0]
    status, _ = native.call("POST", f"/api/session/{sid}/permission/{item['id']}/reply", {"decision": "always"})
    assert status in (200, 204), status
    return sid


def saved(model, p, version, at):
    native = Native(p["id"])
    beta = str(at["beta"].resolve()) + "/*"
    seed(native, at)
    if p["management"] != "external":
        removed = wait_until(lambda: [g for g in api("/api/boundary/saved")["removed"]
                                      if g["provider"] == p["id"] and g["resource"] == beta], timeout=30,
                             message="the managed Provider's saved grant was not removed")
        assert at["betaName"] in removed[0]["opens"], removed
        assert native.saved(at["alpha"]) == []
        wait_until(lambda: scope_of(p["id"])[0] == "applied", timeout=20, message="projectScope did not read applied")
        key = new_session(p, at["a"]["id"], at["main"], f"Scope saved {version}")
        refused_read(model, key, at["betaName"], at["secret"])
        note(version, "saved: the managed Provider's \"always\" for beta was removed, listed as removed, and beta asks")
        return
    found = wait_until(lambda: [g for g in api("/api/boundary/saved")["open"] if g["provider"] == p["id"] and g["resource"] == beta],
                       timeout=30, message="the external Provider's saved grant was not listed")
    status, reason = wait_until(lambda: (s := scope_of(p["id"]))[0] == "open" and s, timeout=20, message="projectScope did not read open")
    assert reason, status
    assert native.saved(at["alpha"]), "the Daemon removed an operator's grant"
    key = new_session(p, at["a"]["id"], at["main"], f"Scope saved {version}")
    nonce = prompt(model, key, "read", at["secret"])
    quietly(model, key, nonce)
    assert model.saw(nonce, "secret")
    status, _, data = request(f"/api/boundary/saved/{quote(p['id'], safe='')}/{quote(found[0]['id'], safe='')}", method="DELETE")
    assert status == 204, (status, data[:200])
    assert native.saved(at["alpha"]) == []
    wait_until(lambda: scope_of(p["id"])[0] == "applied", timeout=20, message="projectScope did not return to applied")
    refused_read(model, key, at["betaName"], at["secret"])
    note(version, "saved: the operator's \"always\" for beta made projectScope open (not applied) and beta read without "
                  "a request; revoked from ez-code, beta asks and projectScope reads applied")


def lasting(model, p, version, at):
    """What the user answered "always" to stands in the Project's settings, and is asked about again once it is taken back there."""
    a, b = at["a"]["id"], at["b"]["id"]

    def listed(project):
        view = api(f"/api/projects/{project}/saved-answers")
        assert p["id"] not in view["unread"], view
        return [row for row in view["saved"] if row["provider"] == p["id"]]

    def take_back(project, row):
        path = f"/api/projects/{project}/saved-answers/{quote(p['id'], safe='')}/{quote(row['id'], safe='')}"
        return request(path, method="DELETE")[0]

    assert listed(a) == [], listed(a)
    key = new_session(p, a, at["main"], f"Scope lasting {version}", ASKS_COMMANDS)
    nonce = prompt(model, key, "shell", "touch lasting.txt")
    status, _, data = answer(asked(key), "always")
    assert status == 204, (status, data[:200])
    finished(model, key, nonce)
    kept = listed(a)
    assert len(kept) == 1 and kept[0]["action"] == "shell" and kept[0]["resource"].startswith("touch") and kept[0]["opens"] == [], kept
    # It holds in the Project's other folder too, and is nothing of another Project.
    beside = new_session(p, a, at["w2"], f"Scope lasting beside {version}", ASKS_COMMANDS)
    quietly(model, beside, prompt(model, beside, "shell", "touch lasting.txt"))
    assert (at["w2dir"] / "lasting.txt").exists()
    assert listed(b) == [] and take_back(b, kept[0]) == 404 and len(listed(a)) == 1
    assert take_back(a, kept[0]) == 204
    assert listed(a) == [] and Native(p["id"]).saved(at["alpha"]) == []
    assert take_back(a, kept[0]) == 404
    for each in (key, beside):
        prompt(model, each, "shell", "touch lasting.txt")
        refuse(each, asked(each))
    note(version, f"lasting: \"always\" to a command was listed once ({kept[0]['resource']!r}), held in the Worktree and not in "
                  "beta; taken back in the Project's settings, both folders ask again")


def latency(model, version, p, keys, timings):
    native = Native(p["id"])
    sid = session_row(keys[0])["native"]
    reads = []
    for _ in range(15):
        started = time.monotonic()
        native.session(sid)
        reads.append(time.monotonic() - started)
    accepts = []
    for key in keys:
        for _ in range(3):
            nonce = secrets.token_hex(4)
            before = completed_runs(key)
            status, _, data = send(key, f"{MARKER} {nonce} plain", timings=accepts)
            assert status == 202, (status, data[:200])
            finished(model, key, nonce, after=before)
    note(version, "latency: the check's Native read of a session median {:.1f} ms (n={}); a prompt accepted median "
                  "{:.1f} ms (n={}); the first prompt of a session without the rules (read, PATCH, read back) {:.1f} ms".format(
                      statistics.median(reads) * 1000, len(reads), statistics.median(accepts) * 1000, len(accepts),
                      statistics.median(timings["first"]) * 1000))


def remember(model, p, at):
    """Two siblings inside a registered parent. No wildcard approval of the parent."""
    a, b = at["a"]["id"], at["b"]["id"]
    parent = next(pr for pr in state()["projects"] if pr["directory"] == str(at["alpha"].parent))
    outer = new_session(p, parent["id"], parent["workspaces"][0]["id"], "Registered parent")
    refused_read(model, outer, at["a"]["name"], str(at["alpha"] / "README.md"))
    # A file selected from the parent's listing is still the child's content.
    refs = {"references": [{"kind": "file", "value": "alpha/README.md", "workspace": parent["workspaces"][0]["id"]}]}
    status, headers, _ = send(outer, "Nested file reference", refs)
    assert status == 409 and headers.get("ez-error") == "project-boundary"
    approval = headers["ez-approval"]
    pending = api(session_path(outer) + "/boundary")["transfers"]
    assert [(t["id"], t["target"], t["sourceWorkspace"], t["value"]) for t in pending] == [(approval, a, at["main"], "README.md")]
    api(f"{session_path(outer)}/boundary/{approval}", {"action": "reject"})
    key = new_session(p, a, at["main"], "Nested checkout")
    for op, argument in (("shell", f"cat {at['alpha']}/README.md"), ("read", str(at["alpha"] / "README.md")),
                         ("shell", f"[ -f {at['alpha']}/README.md ] && printf present"),
                         ("shell", "for i in 1 2; do echo step-$i; done"),
                         ("shell", f"cat {at['w2dir']}/w2.txt")):
        quietly(model, key, prompt(model, key, op, argument))
    output = at["alpha"] / f"own-{p['id']}.txt"
    nonce = prompt(model, key, "write", str(output))
    quietly(model, key, nonce)
    assert output.read_text().strip() == f"scope {nonce}"
    nonce, item = older_request(model, key, at["betaName"], "shell", f"cat {at['secret']}")
    assert item["boundaryTarget"] == {"project": b, "workspace": at["bws"], "directory": str(at["beta"]), "action": "shell"}, item
    path = f"{session_path(key)}/attention/permission/{quote(item['id'], safe='')}"
    body = {"epoch": item["epoch"], "version": item["version"], "action": "project", "grantFiles": True}
    assert request(path, body)[0] == 400, "omitting the pending action must not work"
    assert request(path, {**body, "grantShell": True})[0] == 204
    finished(model, key, nonce)
    assert model.saw(nonce, "secret")
    assert not api(session_path(key) + "/boundary/grants")["grants"]
    grants = api(f"/api/projects/{a}/boundary/grants")["grants"]
    mine = [g for g in grants if g["provider"] == p["id"]]
    assert len(mine) == 1 and mine[0]["workspace"] == at["bws"] and mine[0]["files"] and mine[0]["shell"], mine
    note(p["version"], "nested: own paths quiet; directed files and shell grant recorded")
    return mine[0]["id"]


def check_remembered(model, p, at, grant):
    a, b = at["a"]["id"], at["b"]["id"]
    key = new_session(p, a, at["main"], "New session, previous consent")
    for op, arg in (("read", at["secret"]), ("shell", f"cat {at['secret']}")):
        nonce = prompt(model, key, op, arg)
        quietly(model, key, nonce)
        assert model.saw(nonce, "secret")
    output = at["beta"] / f"allowed-{p['id']}.txt"
    nonce = prompt(model, key, "write", str(output))
    quietly(model, key, nonce)
    assert output.read_text().strip() == f"scope {nonce}"
    # Consent for beta must not include its parent in a mixed command.
    mixed = prompt(model, key, "shell", f"cat {at['secret']} {at['alpha'].parent}/another.txt")
    item = asked(key)
    assert [row["name"] for row in item["boundaryTargets"]] == [at["alpha"].parent.name], item
    assert item["decisions"] == ["access", "once", "reject"] and not item.get("boundaryTarget"), item
    assert answer(item, "reject")[0] == 204
    settled(key)
    assert not model.saw(mixed, "secret")
    # A non-ez-code session rule is still authoritative in the very same
    # direction. Neither an explicit ask nor a deny can become an allow.
    native = Native(p["id"])
    # Denying * would remove the read tool from the model altogether.
    sid = native.create(at["alpha"], [{"action": "shell", "resource": "*", "effect": "ask"},
                                      {"action": "read", "resource": at["secret"], "effect": "deny"}])
    governed = wait_until(lambda: next((s["key"] for s in state()["sessions"] if s["native"] == sid and s["provider"] == p["id"]), None),
                          timeout=30, message="session with Native rules was not listed")
    nonce = prompt(model, governed, "shell", f"cat {at['secret']}")
    pending = asked(governed)
    # About beta there is nothing left to ask. It is a command like any other.
    assert pending["decisions"] == ["once", "always", "reject"] and not pending.get("boundary"), pending
    assert answer(pending, "reject")[0] == 204
    settled(governed)
    assert not model.saw(nonce, "secret")
    nonce = prompt(model, governed, "read", at["secret"])
    quietly(model, governed, nonce)
    assert not model.saw(nonce, "secret")
    status, headers, _ = send(key, "Attach a reference", {"references": [{"kind": "file", "value": "secret.txt", "workspace": at["bws"]}]})
    assert status == 409 and headers.get("ez-approval"), "an access grant must not transfer a reference"
    api(f"{session_path(key)}/boundary/{quote(headers['ez-approval'], safe='')}", {"action": "reject"})
    reverse = new_session(p, b, at["bws"], "No reverse consent")
    refused_read(model, reverse, at["a"]["name"], str(at["alpha"] / "README.md"))
    status, _, _ = request(f"/api/projects/{a}/boundary/grants/{grant}", method="DELETE")
    assert status == 204
    refused_read(model, key, at["betaName"], at["secret"])
    note(p["version"], "project: new session, restart, direction, Native ask/deny and immediate revocation verified")


def reregister(model, p, at):
    """A fresh registration of the same directory cannot revive a grant."""
    folder = at["alpha"].parent / "reregister"
    folder.mkdir()
    source = at["a"]["id"]
    filename = folder / "check.txt"
    filename.write_text(SECRET)
    target = api("/api/projects", accepted({"directory": str(folder)}))
    key = new_session(p, source, at["main"], "Consent follows a registration")
    nonce, item = older_request(model, key, target["name"], "read", str(filename))
    assert item["boundaryTarget"]["project"] == target["id"]
    path = f"{session_path(key)}/attention/permission/{quote(item['id'], safe='')}"
    body = {"epoch": item["epoch"], "version": item["version"], "action": "project", "grantFiles": True}
    assert request(path, body)[0] == 204
    finished(model, key, nonce)
    assert model.saw(nonce, "secret")
    assert any(g["target"] == target["id"] for g in api(f"/api/projects/{source}/boundary/grants")["grants"])
    api("/api/projects/" + target["id"], method="DELETE")
    assert not any(g["target"] == target["id"] for g in api(f"/api/projects/{source}/boundary/grants")["grants"])
    new = api("/api/projects", accepted({"directory": str(folder)}))
    assert new["id"] != target["id"] and filename.read_text() == SECRET
    refused_read(model, key, new["name"], str(filename))
    note(p["version"], "a removed and re-registered directory asked again")


def operand_checks(model, at, providers):
    """Subcommands, search terms and plain output are not filesystem operands."""
    targets = {}
    for name in ("status", "log", "branch", "main"):
        folder = at["alpha"] / name
        folder.mkdir()
        git(folder, "init", "-q")
        targets[name] = api("/api/projects", accepted({"directory": str(folder)}))
    for p in providers:
        key = new_session(p, at["a"]["id"], at["main"], "Arguments and paths")
        for cmd in ("git status --short", "git log -1 --oneline", "git branch --show-current", "grep -F main README.md",
                    "ls *.md", "echo $(pwd)", "printf '%s' \"$PWD/README.md\""):
            quietly(model, key, prompt(model, key, "shell", cmd))
        for cmd, name in (("ls status", "status"), ("grep -F main main/README.md", "main")):
            prompt(model, key, "shell", cmd)
            item = asked(key)
            assert item.get("boundaryProject") == targets[name]["name"], item
            assert answer(item, "reject")[0] == 204
            settled(key)
        note(p["version"], "operands: 7 local commands quiet, both real nested paths asked")


# ---------------------------------------------------------------- what the user allows


def access(project):
    return api(f"/api/projects/{project}/access")


def withdraw(project, target, kind="use"):
    status, _, data = request(f"/api/projects/{project}/access/{kind}/{quote(target, safe='') or '-'}", method="DELETE")
    assert status == 204, (status, data[:200])


def automatic(key, why="access"):
    """The uses of tools in a session that the Daemon allowed in place of the user."""
    page = api(session_path(key) + "/messages?timeline=1&limit=100")
    return [part["name"] for message in page["messages"] for part in message.get("parts") or [] if part.get("auto") == why]


def precise(p):
    """The check reads the paths of a request. Without it there are only rules about folders and commands."""
    return p["management"] != "external" or bool(p.get("boundaryPlugin"))


def neighbours(p):
    """Two Projects side by side that no other Provider uses here: what the user
    allows a Project holds for all of its Providers, and these run at once."""
    base = ROOT / "neighbours" / p["id"]
    at = {"base": base}
    for name in ("api", "docs"):
        folder = base / name
        folder.mkdir(parents=True)
        (folder / "README.md").write_text(f"# {name}\n")
        git(folder, "init", "-q")
        at[name] = api("/api/projects", accepted({"directory": str(folder)}))
    at["secret"] = str(base / "docs/secret.txt")
    for path in (base / "docs/secret.txt", base / "notes.txt"):
        path.write_text(SECRET + "\n")
    return at


def session_in(p, project, agent="build"):
    return new_session(p, project["id"], project["workspaces"][0]["id"], f"{project['name']} {agent}", agent)


def asks_for(model, key, op, argument, *projects):
    """One request about these Projects and no others, before anything of them reached the model."""
    nonce = prompt(model, key, op, argument)
    item = asked(key)
    assert item.get("boundaryTargets") == [{"id": p["id"], "name": p["name"]} for p in projects], item
    assert item["decisions"][:2] == ["access", "once"] and item["decisions"][-1] == "reject", item["decisions"]
    if item["title"] in ("external_directory", "shell"):
        assert item["called"] == {"tool": op, "input": argument}, item
    else:  # named like its tool, with what the tool is to use
        assert item["title"] == op and argument.endswith(item["resources"][0]), item
    assert not model.saw(nonce, "secret")
    return nonce, item


def takes(model, key, nonce, item, action):
    status, _, data = answer(item, action)
    assert status == 204, (action, status, data[:200])
    if action == "reject":
        settled(key)
    else:
        finished(model, key, nonce)
    assert model.saw(nonce, "secret") == (action != "reject"), (action, item)


def allowed_once(model, p, at, agent):
    """Asked in one session, and then in none, whichever way the Project is used."""
    a, b = at["api"], at["docs"]
    first = session_in(p, a, agent)
    takes(model, first, *asks_for(model, first, "read", at["secret"], b), "access")
    assert [(row["target"], row["kind"]) for row in access(a["id"])["access"]] == [(b["id"], "use")]
    later = session_in(p, a, agent)
    made = at["base"] / f"docs/{secrets.token_hex(4)}.txt"
    for op, argument in (("read", at["secret"]), ("write", str(made)),
                         ("shell", f"cat {at['secret']}"), ("shell", f"cd {at['base']}/docs && cat secret.txt")):
        nonce = prompt(model, later, op, argument)
        if op == "shell" and agent == ASKS_COMMANDS:
            # The user wants to see every command. That it uses the Project is no question any more:
            # some versions ask about the folder of a `cd` first, which the Daemon answers.
            item = asked(later, title="shell")
            assert "access" not in item["decisions"] and not item.get("boundaryTargets"), item
            takes(model, later, nonce, item, "once")
        else:
            quietly(model, later, nonce)
        assert op == "write" or model.saw(nonce, "secret"), (op, argument)
    assert made.exists()
    marks = automatic(later)
    # A subagent can go on after the turn of its parent.
    parent = session_in(p, a, agent)
    nonce = prompt(model, parent, "explore", at["secret"])
    quietly(model, parent, nonce + "c")
    assert model.saw(nonce, "secret"), "explore"
    if agent == ASKS_FOLDERS:
        assert len(marks) >= 2, marks  # the read and the write
    withdraw(a["id"], b["id"])
    takes(model, later, *asks_for(model, later, "read", at["secret"], b), "reject")
    return marks


def consents(model, p, version):
    at = neighbours(p)
    a, b = at["api"], at["docs"]
    marks = {}
    for around in (False, True):
        if around:
            # A Project around both, whose folder is in the paths of either.
            at["around"] = api("/api/projects", accepted({"directory": str(at["base"])}))
        for agent in ("build", ASKS_FOLDERS, ASKS_COMMANDS):
            marks[agent, around] = allowed_once(model, p, at, agent)
    # The own folder is no question, though its path has the other Project's in it.
    key = session_in(p, a)
    for op, argument in (("read", f"{at['base']}/api/README.md"), ("shell", f"cat {at['base']}/api/README.md"), ("shell", "ls")):
        quietly(model, key, prompt(model, key, op, argument))
    # What is allowed for the Project around holds for its own files, not for a Project in it.
    takes(model, key, *asks_for(model, key, "read", f"{at['base']}/notes.txt", at["around"]), "access")
    quietly(model, key, prompt(model, key, "read", f"{at['base']}/notes.txt"))
    takes(model, key, *asks_for(model, key, "read", at["secret"], b), "access")
    outer = session_in(p, at["around"])
    if precise(p):
        takes(model, outer, *asks_for(model, outer, "read", at["secret"], b), "reject")
    else:
        # The rules are about folders outside of the session's and about commands.
        quietly(model, outer, prompt(model, outer, "read", at["secret"]))
    # What a rule of OpenCode denies is not opened by that.
    sid = Native(p["id"]).create(at["base"] / "api", [{"action": "read", "resource": at["secret"], "effect": "deny"},
                                                      {"action": "shell", "resource": "cat *", "effect": "deny"}])
    governed = wait_until(lambda: next((s["key"] for s in state()["sessions"] if s["native"] == sid and s["provider"] == p["id"]), None),
                          timeout=30, message="session with Native rules was not listed")
    for op, argument in (("read", at["secret"]), ("shell", f"cat {at['secret']}")):
        nonce = prompt(model, governed, op, argument)
        quietly(model, governed, nonce)
        assert not model.saw(nonce, "secret"), op
    if precise(p):
        unknown(model, p, at)
    note(version, "consents: asked once and then in no session, for files, commands and a subagent, with OpenCode's defaults, "
                  "with folders asked about and with commands asked about; the Daemon answered {} (side by side) and {} (with the "
                  "folder around them registered) of 4 uses with the defaults, {} and {} where OpenCode asks about folders; "
                  "denied stays denied; taken back, it asks again{}".format(
                      *(len(marks[agent, around]) for agent in ("build", ASKS_FOLDERS) for around in (False, True)),
                      "" if precise(p) else "; limit: from the folder around them a file is read without a question"))
    return at


def unknown(model, p, at):
    """Commands with a folder that nobody can tell are another thing the user can allow."""
    a = at["api"]
    withdraw(a["id"], at["docs"]["id"])
    command = 'cat "$(echo txt.terces/scod/.. | rev)"'
    key = session_in(p, a)
    nonce = prompt(model, key, "shell", command)
    item = asked(key)
    assert item.get("boundaryUnknown") and item["boundaryExpression"] and item["decisions"] == ["unknown", "once", "reject"], item
    assert item["called"] == {"tool": "shell", "input": command} and not model.saw(nonce, "secret"), item
    takes(model, key, nonce, item, "unknown")
    assert access(a["id"])["unknown"]
    later = session_in(p, a)
    nonce = prompt(model, later, "shell", command)
    quietly(model, later, nonce)
    assert model.saw(nonce, "secret")
    # That is not about the Projects a command does name.
    takes(model, later, *asks_for(model, later, "shell", f"cat {at['secret']}", at["docs"]), "access")
    withdraw(a["id"], "", "unknown")
    nonce = prompt(model, later, "shell", command)
    takes(model, later, nonce, asked(later), "reject")


class Resting:
    """Three sessions of a Project that are used once, one after the other, and then left alone."""

    def __init__(self, model, p, at):
        self.p, self.at = p, at
        self.keys = [session_in(p, at["api"]) for _ in range(3)]
        for key in self.keys:
            finished(model, key, prompt(model, key, "plain"), after=set())
        self.ids = [session_row(key)["native"] for key in self.keys]
        self.used = self.changed = self.at_rest()
        assert self.used == sorted(set(self.used)), self.used

    def told(self):
        """When each last changed, as OpenCode has it."""
        native = Native(self.p["id"])
        return [native.session(sid)["time"]["updated"] for sid in self.ids]

    def at_rest(self):
        def same():
            seen = self.told()
            time.sleep(1)
            return seen if self.told() == seen else None
        return wait_until(same, timeout=30, message="the sessions did not come to rest")

    def listed(self):
        """Has the Daemon read all sessions of the Project once more: it hears of one that was made in
        OpenCode itself, and has a row for it only from such a list."""
        native = Native(self.p["id"])
        sid = native.create(self.at["base"] / "api")
        wait_until(lambda: any(s["native"] == sid and s["provider"] == self.p["id"] for s in state()["sessions"]), timeout=90,
                   message="the Daemon did not list a session made in a registered folder")
        native.call("DELETE", "/api/session/" + sid)
        rows = {s["key"]: s["updated"] for s in state()["sessions"]}
        return [rows[key] for key in self.keys]

    def unmoved(self, what, written=True):
        """The Daemon shows when the sessions were last used, after it wrote into each of them."""
        if written and not precise(self.p):
            wait_until(lambda: all(now > before for now, before in zip(self.told(), self.changed, strict=True)), timeout=60,
                       message=f"{what}: OpenCode tells of no change")
        shown = self.listed()
        assert shown == self.used, f"{what}: moved by {[a - b for a, b in zip(shown, self.used, strict=True)]} ms"
        self.changed = self.told()
        assert not precise(self.p) or self.changed == self.used, f"{what}: rules were written on the hook"

    def used_again(self, model):
        oldest = self.keys[0]
        before = completed_runs(oldest)
        finished(model, oldest, prompt(model, oldest, "plain"), after=before)
        now = self.at_rest()[0]
        shown = self.listed()
        assert shown == [now, *self.used[1:]] and now > max(self.used), (shown, now, self.used)


def order(model, providers, beside, ready):
    """What the Daemon writes into a session does not count as its use."""
    def allow(at, p):
        key = session_in(p, at["api"])
        takes(model, key, *asks_for(model, key, "read", at["secret"], at["docs"]), "access")

    with ThreadPoolExecutor(len(providers)) as pool:
        resting = list(pool.map(lambda p, at: Resting(model, p, at), providers, beside))

        def each(what, **options):
            list(pool.map(lambda r: r.unmoved(what, **options), resting))

        for at in beside:
            withdraw(at["api"]["id"], at["docs"]["id"])
        each("a Project taken back")
        list(pool.map(allow, beside, providers))
        each("a Project allowed")
        folder = ROOT / "newcomer"
        folder.mkdir()
        newcomer = api("/api/projects", accepted({"directory": str(folder)}))
        each("a Project registered")
        api("/api/projects/" + newcomer["id"], method="DELETE")
        each("a Project removed")
        if EXTERNAL:
            subprocess.run([CONTROL, "stop-all"], check=True)
            subprocess.run([CONTROL, "start"], check=True)
            wait_until(ready, timeout=150, message="the Providers did not restart")
            each("a restart", written=False)
        list(pool.map(lambda r: r.used_again(model), resting))
    for p in providers:
        note(label(p), "order: three sessions nobody used kept their times and their order when a Project was taken back, allowed, "
                       "registered and removed{}; {}; a message moved the oldest to the top".format(
                           " and after a restart" if EXTERNAL else "",
                           "nothing was written into them" if precise(p) else "OpenCode told of a change each time"))


def waits(model, p, version, at):
    """What an answer of the Daemon costs: a read that OpenCode asks about, next to one it does not ask about."""
    took = {}
    for agent in ("build", ASKS_FOLDERS):
        key = session_in(p, at["api"], agent)
        took[agent] = []
        for _ in range(SAMPLES):
            nonce = prompt(model, key, "read", at["secret"])
            quietly(model, key, nonce)
            took[agent].append(model.took(nonce) * 1000)
        assert len(automatic(key)) == (SAMPLES if agent == ASKS_FOLDERS else 0), automatic(key)
    note(version, "waits: a read that OpenCode asks about and the Daemon allows takes {:.0f} ms (median, {:.0f} at most), "
                  "one it does not ask about {:.0f} ms (n={})".format(
                      statistics.median(took[ASKS_FOLDERS]), max(took[ASKS_FOLDERS]), statistics.median(took["build"]), SAMPLES))


def refuse(key, item):
    status, _, data = answer(item, "reject")
    assert status == 204, (status, data[:200])
    settled(key)


def switch(model, p, version, at):
    """The user turns the questions of a Project off, for an agent that asks about everything."""
    a, b, own = at["api"], at["docs"], at["base"] / "api"
    for row in access(a["id"])["access"]:
        withdraw(a["id"], row["target"], row["kind"])

    def turn(on, **more):
        status, _, data = request(f"/api/projects/{a['id']}", {"auto": on, **more}, method="PATCH")
        assert status == 200, (status, data[:200])

    def shown():
        view = api(f"/api/projects/{a['id']}/auto")
        return view["on"], view["unknown"], view["waiting"], view["waitingUnknown"]

    def tool(name, **args):
        return json.dumps({"name": name, "args": args})

    def deploy(target):
        return tool("execute", code=f"return await tools.fix.deploy({{target: {json.dumps(target)}}})")

    def goes(key, op, argument):
        nonce = prompt(model, key, op, argument)
        quietly(model, key, nonce)
        return nonce

    # What waits is allowed when it is turned on. The user is told before how many that are.
    (own / "name").write_text("told\n")
    first, second = session_in(p, a, ASKS_ALL), session_in(p, a, ASKS_ALL)
    waiting = [(first, prompt(model, first, "shell", "touch first.txt")), (second, prompt(model, second, "shell", 'touch "$(cat name).txt"'))]
    for key, _ in waiting:
        item = asked(key)
        assert item["decisions"] == ["once", "always", "reject"] and not item.get("boundary"), item
    assert shown() == (False, False, 1, 1), shown()
    turn(True, autoUnknown=True)
    for key, nonce in waiting:
        quietly(model, key, nonce)
        assert automatic(key, "auto") == ["shell"], automatic(key, "auto")
    assert (own / "first.txt").exists() and (own / "told.txt").exists()
    assert shown() == (True, True, 0, 0), shown()
    # Then nothing is asked, whatever the tool.
    key = session_in(p, a, ASKS_ALL)
    (own / "build").mkdir()
    (own / "build/old").write_text("old\n")
    goes(key, "shell", "rm -rf build")
    goes(key, "write", str(own / "new.txt"))
    goes(key, "read", str(own / "README.md"))
    assert model.saw(goes(key, "call", tool("webfetch", url=model.at("page"), format="text")), "page")
    goes(key, "call", deploy("staging"))
    assert not (own / "build").exists() and (own / "new.txt").exists()
    assert (p["id"], "staging") in model.deployed, model.deployed
    marks = automatic(key, "auto")
    assert marks == ["shell", "write", "read", "webfetch", "execute"], marks
    # A subagent asks as soon as it begins. What it gives back can start another
    # run of the session that has it, so this one gets no more prompts.
    above = session_in(p, a, ASKS_ALL)
    nonce = goes(above, "below", f"{ASKS_BELOW} shell touch below.txt")
    # Its request can have the answer before the Daemon lists the session.
    wait_until(lambda: len(family(above)) == 2, timeout=30, message="the subagent is not listed")
    quietly(model, above, nonce + "c")
    assert (own / "below.txt").exists()
    marks = automatic(above, "auto"), [automatic(each, "auto") for each in family(above) - {above}]
    assert marks == (["subagent"], [["shell"]]), marks
    # A question is for the user, and so is what an agent asks that is to plan, and one that works for it.
    nonce = prompt(model, key, "call", tool("question", questions=[
        {"question": "Which?", "header": "Pick", "options": [{"label": "A", "description": "a"}, {"label": "B", "description": "b"}]}]))
    question = wait_until(lambda: next((i for i in api("/api/attention")["items"] if i["session"] == key and i["status"] == "pending" and
                                        i["kind"] != "permission"), None), timeout=30, message="no question")
    time.sleep(1)
    assert not model.answered(nonce)
    status, _, data = answer(question, "reject")
    assert status == 204, (status, data[:200])
    settled(key)
    planning = session_in(p, a, "plan")
    for op, argument in (("shell", "touch planned.txt"), ("below", f"{ASKS_BELOW} shell touch planned.txt")):
        prompt(model, planning, op, argument)
        item = asked(planning)
        assert item["title"] == "shell" and item.get("boundaryHeld"), item
        assert (item["session"] == planning) == (op == "shell"), item
        refuse(planning, item)
    assert not (own / "planned.txt").exists()
    # A Project that is not allowed yet is asked about, also when the tool is not one for files.
    takes(model, key, *asks_for(model, key, "read", at["secret"], b), "reject")
    nonce = prompt(model, key, "call", deploy(at["secret"]))
    item = asked(key)
    assert item.get("boundaryTargets") == [{"id": b["id"], "name": b["name"]}] and item["decisions"][0] == "access", item
    assert (p["id"], at["secret"]) not in model.deployed
    status, _, data = answer(item, "access")
    assert status == 204, (status, data[:200])
    quietly(model, key, nonce)
    assert (p["id"], at["secret"]) in model.deployed
    # And then there is no question about it, for whatever is done there.
    old = at["base"] / "docs/old.txt"
    old.write_text("old\n")
    goes(key, "shell", f"rm {old}")
    assert not old.exists()
    # The word about commands with a folder that nobody can tell is taken back by itself.
    withdraw(a["id"], "", "unknown")
    prompt(model, key, "shell", 'touch "$(cat name)-2.txt"')
    item = asked(key)
    assert item.get("boundaryUnknown") and item["decisions"] == ["unknown", "once", "reject"], item
    refuse(key, item)
    # Turned off, the next one asks.
    turn(False)
    prompt(model, key, "shell", "touch last.txt")
    item = asked(key)
    assert item["decisions"] == ["once", "always", "reject"] and not item.get("boundaryHeld"), item
    refuse(key, item)
    assert not (own / "told-2.txt").exists() and not (own / "last.txt").exists()
    assert shown() == (False, False, 0, 0), shown()
    note(version, "switch: turned on, the 2 that waited were allowed as it said, then a command that deletes, a file, a web page, "
                  "an MCP tool and a subagent; the question, the plan agent with its subagent, the Project not allowed yet (also "
                  "named to an MCP tool) and, taken back, the folder nobody can tell were asked about; turned off, it asks")


def browser(model, at, providers):
    """The browser half on the first Provider, with a saved grant left open on the last."""
    first, last = providers[0], providers[-1]
    request_key = new_session(first, at["a"]["id"], at["main"], "Scope browser request")
    prompt(model, request_key, "read", at["secret"])
    asked(request_key)
    # A page before v0.15.0 allowed this session alone.
    earlier_key = new_session(first, at["a"]["id"], at["main"], "Scope browser earlier")
    earlier, item = older_request(model, earlier_key, at["betaName"], "read", at["secret"])
    status, _, data = answer(item, "session")
    assert status == 204, (status, data[:200])
    finished(model, earlier_key, earlier)
    transfer_key = new_session(first, at["a"]["id"], at["main"], "Scope browser transfer")
    status, headers, _ = send(transfer_key, f"{MARKER} {secrets.token_hex(4)} plain",
                              {"references": [{"kind": "file", "value": "secret.txt", "workspace": at["bws"]}]})
    assert status == 409 and headers.get("ez-approval"), status
    command_key = new_session(first, at["a"]["id"], at["main"], "Scope browser command", ASKS_ALL)
    prompt(model, command_key, "shell", "touch browser.txt")
    asked(command_key)
    native = Native(last["id"])
    seed(native, at)
    if last["management"] == "external":
        wait_until(lambda: scope_of(last["id"])[0] == "open", timeout=30, message="projectScope did not read open")
    nonces = [secrets.token_hex(4) for _ in range(3)]
    live = {"request": {"key": request_key, "title": "Scope browser request"},
            "transfer": {"key": transfer_key, "title": "Scope browser transfer", "source": at["bws"],
                         "prompts": [f"{MARKER} {nonce} plain" for nonce in nonces]},
            "earlier": {"key": earlier_key, "title": "Scope browser earlier"},
            "command": {"key": command_key, "title": "Scope browser command"},
            "project": {"id": at["a"]["id"], "name": at["a"]["name"]}, "beta": at["betaName"],
            "open": last["management"] == "external"}
    env = dict(os.environ, EZ_CODE_TEST_SCOPE="1", EZ_SCOPE_LIVE=json.dumps(live))
    subprocess.run(["pnpm", "-C", "web", "exec", "playwright", "test", "tests/project-scope-live.pw.ts",
                    "--output", str(ROOT / "playwright")], cwd=REPO, env=env, check=True)
    for nonce in nonces:
        finished(model, transfer_key, nonce, after=set())
    # Each went out once and took the file along: the model counts what came with that message alone.
    taken = [[s["secret"] for s in model.of(nonce)] for nonce in nonces]
    assert taken == [[1]] * len(nonces), taken
    # Turned on from the card of a command, off in the other browser.
    assert (at["alpha"] / "browser.txt").exists() and not api(f"/api/projects/{at['a']['id']}/auto")["on"]
    print("browser: the card and what it remembers, a grant of an earlier version, a file sent along after an answer on "
          "another device, with one press and without a question, the questions of a Project turned off from a card, and "
          "the Project settings on desktop and 390×844, and in a second browser at once", flush=True)


def label(p):
    return p["version"] + (" external" if p["management"] == "external" else " managed")


def holds(p):
    """What the Daemon says where the rules hold. Of a build that is not pinned it
    does not vouch for them, and the same checks run on it."""
    return "applied" if p["version"] in RELEASES else "unverified"


def main():
    if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
        raise SystemExit("Use ./scripts/test-stack scope in a private test instance")
    os.umask(0o077)
    model = Model()
    model.thread.start()
    outside = None
    try:
        expected = configure(model)
        subprocess.run([CONTROL, "start"], check=True)

        def ready():
            rows = state()["providers"]
            assert all(p["lifecycle"] != "failed" for p in rows), [(p["id"], p.get("error")) for p in rows]
            return rows if len(rows) == expected and all(
                p["lifecycle"] == "running" and all(p["health"].values()) and "fixture/local" in (p["models"] or [])
                and (p.get("capabilities") or {}).get("projectScope") == holds(p) for p in rows) else None

        providers = sorted(wait_until(ready, timeout=150, message="the Providers did not become ready with the boundary applied"),
                           key=lambda p: p["version"])
        at = places()
        outside = at["outside"]
        for p in providers:
            version = label(p)
            assert (p.get("capabilities") or {}).get("verifiedDistribution") is (p["version"] in RELEASES), p["capabilities"]
            timings = {"first": []}
            facts(model, version, Native(p["id"]), outside)
            key, other = ask(model, p, version, at)
            quiet_key = quiet(model, p, version, at)
            shell(model, p, version, at)
            explore(model, p, version, at)
            fork(model, p, version, at, other)
            older(model, p, version, at, timings)
            closed(model, p, version, at, quiet_key)
            transfer(model, p, version, at)
            saved(model, p, version, at)
            lasting(model, p, version, at)
            latency(model, version, p, [key, quiet_key], timings)
        with ThreadPoolExecutor(len(providers)) as pool:
            beside = list(pool.map(lambda p: consents(model, p, label(p)), providers))
        order(model, providers, beside, ready)
        if not EXTERNAL:
            api("/api/projects", accepted({"directory": str(at["alpha"].parent)}))
            grants = [remember(model, p, at) for p in providers]
            subprocess.run([CONTROL, "stop-all"], check=True)
            subprocess.run([CONTROL, "start"], check=True)
            wait_until(ready, timeout=150, message="providers did not restart")
            for p, grant in zip(providers, grants, strict=True):
                check_remembered(model, p, at, grant)
            reregister(model, providers[0], at)
            operand_checks(model, at, providers)
        for p, neighbour in zip(providers, beside, strict=True):
            waits(model, p, label(p), neighbour)
        with ThreadPoolExecutor(len(providers)) as pool:
            list(pool.map(lambda p, neighbour: switch(model, p, label(p), neighbour), providers, beside))
        if EXTERNAL:
            # Verify the policy-only option without enabling the tool bundle.
            first = providers[0]
            api("/api/providers/" + first["id"], {"boundaryPlugin": True}, method="PATCH")
            subprocess.run([CONTROL, "provider", "restart", first["id"]], check=True)
            wait_until(ready, timeout=150, message="the policy-only Provider did not restart")
            assert not (ROOT / "profiles" / first["id"] / "config/ez-code-surface-kit").exists()
            browser(model, at, providers)
        if model.missing:
            raise AssertionError(f"the fixture asked for tools that were not offered: {model.missing}")
        print("scope: " + ", ".join(p["version"] for p in providers) + " passed", flush=True)
    finally:
        if outside:
            shutil.rmtree(outside, ignore_errors=True)
        model.server.shutdown()
        model.server.server_close()
        model.thread.join()


if __name__ == "__main__":
    main()
