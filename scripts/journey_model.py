"""An OpenAI-compatible chat-completions model for the journey suite.

One loopback server answers every Provider of an instance. Each Provider
reaches it under its own route (http://127.0.0.1:<port>/<route>/v1), so the
counts stay per Provider. The reply is chosen from a marker in the last user
message, `ez-journey <scenario> <nonce>`, and always streams as server-sent
events with a usage chunk at the end:

  plain      the answer in several text deltas
  reasoning  reasoning deltas (`reasoning_content`) before the text
  approval   one shell tool call, then the answer once its result is back
  parallel   two read calls in one assistant message (indexes 0 and 1), then
             the answer once both results are back
  edit       write journey.txt, then read it back, then the answer
  long       LONG_SIZE characters of text across many deltas
  slow       a delta every SLOW_TICK seconds until the client goes away, or
             for `cap=<seconds>` when the prompt names one (SLOW_CAP otherwise)

The progress suite (scripts/progress-test.py) adds:

  work       a shell command that prints for some seconds, then a file, then
             the answer
  delegate   two agents at once, each asked for `errand`, then the answer
  hand       one agent, asked for `approval`, then the answer
  linger     two agents at once, each asked for `sleep`, then the answer
  errand     a shell command that waits for a file named after the nonce,
             half a minute at most, then the answer
  todo       a list of two items, taken from open to done in three calls
  planned    the same list around a command that waits for a file named
             after the nonce, then the answer
  ask        QUESTION, then the answer once the user chose
  refuse     HTTP 400 with REFUSAL

The flow suite (scripts/flow-test.py) adds:

  fix        writes FIX_FILE as FIXES has it under the nonce, then the answer
  borrow     reads the file whose path the nonce is, then the answer with the
             word that follows it
  print      the same with a shell command

Any other request (a title, a summary) gets a short plain answer. Tools are
called by the names and parameters the request offers (`tools`), the way
OpenCode sends them; when a scenario's tool is not offered the model answers
with text, and `missing` records it.

Only what a check needs is kept: per route, how many turns each prompt
started (a request whose last message is the user's, with tools offered) and
the tool names offered. Request and response bodies are never written out.
"""

import json
import select
import socket
import threading
import time
from collections import Counter
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MARKER = "ez-journey"
SCENARIOS = ("plain", "reasoning", "approval", "parallel", "edit", "long", "slow", "slowthink", "slowtool", "sleep",
             "work", "delegate", "hand", "linger", "errand", "todo", "planned", "ask", "refuse", "fix", "borrow", "print")
REPLY = "The journey fixture finished."
REASONING = ("Thinking about the journey: ", "the files are in place, ", "so the answer can follow.")
EDIT_FILE = "journey.txt"
EDIT_CONTENT = "hello from the journey\n"
PARALLEL_FILES = ("README.md", "notes.txt")
APPROVAL_COMMAND = "echo journey-approved"
# A shell command that is still running when the user stops the run.
# It prints a line first: what it printed before the stop stays on screen.
SLEEP_PRINTS = "started-before-stop"
SLEEP_COMMAND = f"echo {SLEEP_PRINTS}; sleep 300"
WORK_COMMAND = "for i in 1 2 3 4; do echo line $i; sleep 1; done"
# Prints a line and waits as long as the check needs; {name} is the prompt's nonce.
HOLD_PRINTS = "printed-before-open"
HOLD_COMMAND = f"echo {HOLD_PRINTS}; until [ -e {{name}}.go ]; do sleep 0.2; done"
WORK_FILE = "progress.txt"
# Works until the check has seen it; {name} is the errand's nonce.
ERRAND_COMMAND = "for i in $(seq 150); do [ -e {name}.go ] && break; sleep 0.2; done; echo errand"
# What the agents of a prompt are asked for, and their names.
ERRANDS = {"delegate": ("errand", ("one", "two")), "hand": ("approval", ("one",)), "linger": ("sleep", ("one", "two"))}
TODO = ("Read the code", "Write the fix")
TODO_STEPS = (("in_progress", "pending"), ("completed", "in_progress"), ("completed", "completed"))
QUESTION = {"question": "Which colour should the button have?", "header": "Colour", "options": [
    {"label": "Blue", "description": "As the other buttons"}, {"label": "Green", "description": "It stands out"}]}
REFUSAL = "The fixture has no credit left"
# A small change in three goes. The path is relative: the session's own folder,
# which is a Worktree of its own for a task that was given to it.
FIX_FILE = "src/limit.js"
FIX_START = "export function allowed(count) {\n  return true;\n}\n"
FIXES = {
    "first": FIX_START.replace("true", "count < 10"),
    "second": FIX_START.replace("true", "count <= 10").replace("return", "debugger;\n  return"),
    "third": FIX_START.replace("true", "count <= 10"),
}
LONG_SIZE = 72 * 1024
LONG_CHUNK = 512
SLOW_TICK = 0.25
SLOW_CAP = 180.0
# How long the model thinks about what an agent that was stopped brings back.
STOPPED_PAUSE = 10.0

SHELL_TOOLS = ("bash", "shell")
WRITE_TOOLS = ("write",)
READ_TOOLS = ("read",)
AGENT_TOOLS = ("subagent", "task")
TODO_TOOLS = ("todowrite",)
QUESTION_TOOLS = ("question",)
PATH_KEYS = ("path", "filePath", "file_path", "filename")


def prompt(scenario, nonce, cap=None):
    """The marker text that selects `scenario`; `nonce` keeps each prompt apart."""
    assert scenario in SCENARIOS, scenario
    text = f"{MARKER} {scenario} {nonce}"
    return f"{text} cap={cap:g}" if cap is not None else text


def long_text():
    line = "journey long output line {:05d} " + "x" * 90 + "\n"
    out, n = [], 0
    while sum(map(len, out)) < LONG_SIZE:
        out.append(line.format(n))
        n += 1
    return "".join(out)


def _text(content):
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return "\n".join(str(p.get("text", "")) for p in content if isinstance(p, dict))
    return str(content or "")


def _args(schema, values):
    """Arguments for a tool, keyed by the names its schema declares."""
    props = (schema or {}).get("properties") or {}
    args = {}
    for key in props:
        if key in PATH_KEYS and "path" in values:
            args[key] = values["path"]
        elif key in ("content", "contents", "text") and "content" in values:
            args[key] = values["content"]
        elif key in ("command", "cmd") and "command" in values:
            args[key] = values["command"]
        elif key == "description":
            args[key] = values.get("description", "journey step")
        elif key in values:
            args[key] = values[key]
    if not args:
        args = dict(values)
    return args


class _Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def _hung_up(self, seconds):
        """Whether the client gives up on its request within that time."""
        readable, _, _ = select.select([self.connection], [], [], seconds)
        try:
            return bool(readable) and not self.connection.recv(1, socket.MSG_PEEK)
        except OSError:
            return True

    def do_POST(self):
        model = self.server.model
        parts = self.path.split("/")
        if len(parts) < 4 or parts[2] != "v1" or not self.path.endswith("/chat/completions"):
            self.send_error(404)
            return
        route = parts[1]
        body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
        messages = body.get("messages") or []
        users = [i for i, m in enumerate(messages) if m.get("role") == "user"]
        latest = _text(messages[users[-1]].get("content")) if users else ""
        after = messages[users[-1] + 1 :] if users else []
        results = sum(1 for m in after if m.get("role") == "tool")
        tools = {}
        for tool in body.get("tools") or []:
            fn = tool.get("function") or {}
            if fn.get("name"):
                tools[fn["name"]] = fn.get("parameters") or {}
        scenario, nonce, told, cap = None, "", "", None
        for word_index, word in enumerate(latest.split()):
            if word == MARKER:
                rest = latest.split()[word_index + 1 :]
                if rest and rest[0] in SCENARIOS:
                    scenario, nonce, told = rest[0], "".join(rest[1:2]), "".join(rest[2:3])
                    for token in rest[1:]:
                        if token.startswith("cap="):
                            try:
                                cap = float(token[4:])
                            except ValueError:
                                pass
                break
        with model.lock:
            model.sequence += 1
            sequence = model.sequence
            model.offered[route] = sorted(tools)
            if scenario and tools and not after:
                model.turns[(route, latest.strip())] += 1
        if 'sessionID="' in latest and 'state="cancelled"' in latest and self._hung_up(STOPPED_PAUSE):
            # The session was stopped as well, before a real model would have said a word.
            self.close_connection = True
            return
        workspace = model.workspaces.get(route)
        calls, text, reasoning = [], REPLY, ()

        def call(names, values):
            name = next((n for n in names if n in tools), None)
            if name is None:
                with model.lock:
                    model.missing.append((route, scenario, names))
                return None
            return {"name": name, "arguments": json.dumps(_args(tools[name], values))}

        if scenario == "reasoning":
            reasoning = REASONING
        elif scenario == "approval" and results == 0:
            calls = [call(SHELL_TOOLS, {"command": APPROVAL_COMMAND, "description": "Print a journey marker"})]
        elif scenario == "parallel" and results == 0 and workspace:
            calls = [call(READ_TOOLS, {"path": str(workspace / name)}) for name in PARALLEL_FILES]
        elif scenario == "edit" and workspace and results == 0:
            calls = [call(WRITE_TOOLS, {"path": str(workspace / EDIT_FILE), "content": EDIT_CONTENT})]
        elif scenario == "edit" and workspace and results == 1:
            calls = [call(READ_TOOLS, {"path": str(workspace / EDIT_FILE)})]
        elif scenario == "sleep" and results == 0:
            calls = [call(SHELL_TOOLS, {"command": SLEEP_COMMAND, "description": "Wait for the stop"})]
        elif scenario == "work" and results == 0:
            calls = [call(SHELL_TOOLS, {"command": WORK_COMMAND, "description": "Count to four"})]
        elif scenario == "work" and workspace and results == 1:
            calls = [call(WRITE_TOOLS, {"path": str(workspace / WORK_FILE), "content": f"{sequence}\n"})]
        elif scenario in ERRANDS and results == 0:
            asked, errands = ERRANDS[scenario]
            calls = [call(AGENT_TOOLS, {"agent": "general", "description": f"Errand {name}", "prompt": prompt(asked, f"{sequence}-{name}")})
                     for name in errands]
        elif scenario == "errand" and results == 0:
            calls = [call(SHELL_TOOLS, {"command": ERRAND_COMMAND.format(name=nonce), "description": "Run an errand"})]
        elif scenario == "todo" and results < len(TODO_STEPS):
            calls = [call(TODO_TOOLS, {"todos": [{"content": text, "status": status, "priority": "high"}
                                                 for text, status in zip(TODO, TODO_STEPS[results], strict=True)]})]
        elif scenario == "planned" and results < 3:
            calls = [call(SHELL_TOOLS, {"command": HOLD_COMMAND.format(name=nonce), "description": "Wait for the check"}) if results == 1 else
                     call(TODO_TOOLS, {"todos": [{"content": text, "status": status, "priority": "high"}
                                                 for text, status in zip(TODO, TODO_STEPS[results], strict=True)]})]
        elif scenario == "ask" and results == 0:
            calls = [call(QUESTION_TOOLS, {"questions": [QUESTION]})]
        elif scenario == "fix" and results == 0 and nonce in FIXES:
            calls = [call(WRITE_TOOLS, {"path": FIX_FILE, "content": FIXES[nonce]})]
        elif scenario in ("borrow", "print"):
            text = f"{REPLY} {told}"
            if results == 0:
                calls = [call(READ_TOOLS, {"path": nonce}) if scenario == "borrow" else
                         call(SHELL_TOOLS, {"command": f"cat {nonce}", "description": "Print a file"})]
        elif scenario == "refuse":
            self._json({"error": {"message": REFUSAL, "type": "invalid_request_error"}}, 400)
            return
        elif scenario == "slowtool" and workspace and results == 0:
            calls = [call(WRITE_TOOLS, {"path": str(workspace / EDIT_FILE), "content": "x" * 4096})]
        elif scenario == "long":
            text = long_text()
        calls = [c for c in calls if c]
        if not body.get("stream"):
            self._json({"id": f"journey-{sequence}", "object": "chat.completion", "created": 1, "model": body.get("model"),
                        "choices": [{"index": 0, "message": {"role": "assistant", "content": text}, "finish_reason": "stop"}],
                        "usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}})
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Connection", "close")
        self.end_headers()
        self.close_connection = True

        def send(delta, finish=None):
            chunk = {"id": f"journey-{sequence}", "object": "chat.completion.chunk", "created": 1, "model": body.get("model"),
                     "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
            self.wfile.flush()

        try:
            send({"role": "assistant", "content": ""})
            for piece in reasoning:
                send({"reasoning_content": piece})
            if scenario == "slowthink" or (scenario == "slowtool" and calls):
                # Opens a reasoning step or a tool call and keeps it open,
                # a little more every tick, until the cap (or a cut).
                deadline = time.monotonic() + (cap if cap is not None else SLOW_CAP)
                if scenario == "slowtool":
                    c = calls[0]
                    send({"tool_calls": [{"index": 0, "id": f"call_journey_{sequence}_0", "type": "function",
                                          "function": {"name": c["name"], "arguments": ""}}]})
                    args, at = c["arguments"], 0
                    while time.monotonic() < deadline and at < len(args) - 1:
                        send({"tool_calls": [{"index": 0, "function": {"arguments": args[at]}}]})
                        at += 1
                        time.sleep(SLOW_TICK)
                    send({"tool_calls": [{"index": 0, "function": {"arguments": args[at:]}}]})
                    send({}, "tool_calls")
                    calls = []
                else:
                    tick = 0
                    while time.monotonic() < deadline:
                        send({"reasoning_content": f"step {tick} "})
                        tick += 1
                        time.sleep(SLOW_TICK)
                    send({"content": REPLY})
                    send({}, "stop")
            elif calls:
                send({"tool_calls": [
                    {"index": i, "id": f"call_journey_{sequence}_{i}", "type": "function",
                     "function": {"name": c["name"], "arguments": ""}}
                    for i, c in enumerate(calls)
                ]})
                for i, c in enumerate(calls):
                    args = c["arguments"]
                    half = len(args) // 2
                    for piece in (args[:half], args[half:]):
                        send({"tool_calls": [{"index": i, "function": {"arguments": piece}}]})
                send({}, "tool_calls")
            elif scenario == "slow":
                deadline = time.monotonic() + (cap if cap is not None else SLOW_CAP)
                tick = 0
                while time.monotonic() < deadline:
                    send({"content": f"tick {tick} "})
                    tick += 1
                    time.sleep(SLOW_TICK)
                send({"content": "\n" + REPLY})
                send({}, "stop")
            else:
                size = LONG_CHUNK if scenario == "long" else max(1, len(text) // 3)
                for start in range(0, len(text), size):
                    send({"content": text[start : start + size]})
                send({}, "stop")
            usage = {"prompt_tokens": 10, "completion_tokens": 5 + len(text) // 4, "total_tokens": 15 + len(text) // 4}
            if reasoning:
                usage["completion_tokens_details"] = {"reasoning_tokens": 7}
            chunk = {"id": f"journey-{sequence}", "object": "chat.completion.chunk", "created": 1, "model": body.get("model"),
                     "choices": [], "usage": usage}
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            with model.lock:
                model.disconnects[route] += 1

    def _json(self, value, status=200):
        data = json.dumps(value).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


class JourneyModel:
    """The fixture server, in a thread. Use as a context manager."""

    def __init__(self):
        self.lock = threading.Lock()
        self.sequence = 0
        self.turns = Counter()
        self.disconnects = Counter()
        self.offered = {}
        self.missing = []
        self.workspaces = {}
        self._server = ThreadingHTTPServer(("127.0.0.1", 0), _Handler)
        self._server.daemon_threads = True
        self._server.model = self
        self._thread = None

    @property
    def port(self):
        return self._server.server_port

    def base_url(self, route):
        return f"http://127.0.0.1:{self.port}/{route}/v1"

    def serve(self, route, workspace):
        """Tool paths for `route` point into `workspace`."""
        with self.lock:
            self.workspaces[route] = workspace

    def disconnect_count(self, route):
        with self.lock:
            return self.disconnects[route]

    def turn_count(self, route, text):
        with self.lock:
            return self.turns[(route, text.strip())]

    def __enter__(self):
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self._thread.start()
        return self

    def __exit__(self, *_):
        self._server.shutdown()
        self._server.server_close()
        self._thread.join()
