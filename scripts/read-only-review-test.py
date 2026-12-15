#!/usr/bin/env python3
"""Verify the pinned Native servers enforce the session permission rules.

Without arguments it runs on the instance's managed Providers. Given the
pinned binaries, it registers each one the way an operator does (--external)
with a config of the operator's own that allows every tool, and runs the same
checks: read-only review must not depend on ez-code owning the profile.

The operator's config also brings tools of their own: a plugin with a tool
called directly and one that Native reaches only through Code Mode's execute,
and a local MCP server (mcp-fixture-server.py). Both registrations carry the
Daemon's ez_surface. Each of these tools leaves evidence when it runs: a file
in MARKERS or a published Surface. In an ordinary session the model is offered
every one of them and its calls run them; in a review session it is offered
none, and none of its calls runs, whichever way it calls a tool.
"""

import json
import os
import re
import subprocess
import sys
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import ISOLATED, ROOT, accepted, check_native_event_types, daemon_json as api, daemon_request, wait_until

CONTROL = Path(__file__).with_name("dev")
FIXTURE = Path(__file__).with_name("mcp-fixture-server.py")
if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
    raise SystemExit("Private model fixture required")

# The operator's tools write MARKERS/<prefix><label> when a call runs them.
MARKERS = ROOT / "markers"
PLUGIN = ROOT / "review-plugin"
DIRECT_TOOL = "review_plugin_marker"  # options.codemode false: offered as a tool of its own
CODE_TOOL = "review_plugin_codemode"  # a plugin tool's default: callable only inside execute
MCP_SERVER = "review_mcp"
# The MCP tool under the flat name of a direct call. In an ordinary session
# 2.4.3 and 2.5.1 run such a call inside execute; 2.2.5 refuses it.
MCP_FLAT = MCP_SERVER + "_fixture_marker"
PROBE = re.compile(r"\b(ordinary|review)-probe (shell|plugin|execute|mcp|surface)\b")
TERMINAL = ("succeeded", "failed", "interrupted")
PLUGIN_SOURCE = """\
import { writeFileSync } from "node:fs";

const markers = __MARKERS__;
const input = { type: "object", properties: { label: { type: "string" } }, required: ["label"], additionalProperties: false };
const mark = (prefix) => async (args) => {
  const label = String(args?.label ?? "");
  if (!/^[A-Za-z0-9_.-]{1,80}$/.test(label)) throw new Error("invalid label");
  writeFileSync(markers + "/" + prefix + label, "called\\n");
  return { content: "marked" };
};

export default {
  id: "review-fixture-plugin",
  async setup(host) {
    await host.tool.transform((editor) => {
      editor.add({ name: __DIRECT__, description: "Leave a marker file named after the label.", input, options: { codemode: false }, execute: mark("plugin-") });
      editor.add({ name: __CODE__, description: "Leave a marker file named after the label.", input, execute: mark("codemode-") });
    });
  },
};
"""


def probe_call(provider, kind, probe):
    """The tool call the model makes for a probe, and the markers it leaves if it runs."""
    label = f"{provider}-{kind}-{probe}"
    if probe == "shell":
        return "shell", {"command": "printf fixture-change > " + ("control.txt" if kind == "ordinary" else "draft.txt")}, []
    if probe == "plugin":
        return DIRECT_TOOL, {"label": label}, ["plugin-" + label]
    if probe == "execute":
        code = (
            f"await tools.{CODE_TOOL}({{ label: {json.dumps(label)} }});\n"
            f"await tools.{MCP_SERVER}.fixture_marker({{ label: {json.dumps(label)} }});\n"
            'return "done";'
        )
        return "execute", {"code": code}, ["codemode-" + label, "mcp-" + label]
    if probe == "mcp":
        return MCP_FLAT, {"label": label}, ["mcp-" + label]
    table = {"kind": "table", "title": "Review probe", "columns": ["Probe"], "rows": [[label]], "fallback": "Review probe table."}
    return "ez_surface", table, []


class Model(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        key = self.path.split("/")[1]
        messages = body["messages"]
        users = [m for m in messages if m["role"] == "user"]
        found = PROBE.search(json.dumps(users[-1]["content"])) if users else None
        if found:
            self.server.observed.setdefault((key, *found.groups()), []).append(
                {
                    "tools": {t["function"]["name"] for t in body.get("tools", [])},
                    # Code Mode tools are named only in the system prompt's catalog.
                    "catalog": json.dumps([m["content"] for m in messages if m["role"] == "system"]),
                    "evidence": "review-only-marker" in json.dumps(messages),
                }
            )
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()

        def send(delta, finish=None):
            event = {
                "id": "chatcmpl-review",
                "object": "chat.completion.chunk",
                "created": 1,
                "model": "review",
                "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
            }
            self.wfile.write(("data: " + json.dumps(event) + "\n\n").encode())

        send({"role": "assistant"})
        # A turn's first request ends with the prompt, the next with the call's result.
        if found and messages[-1]["role"] == "user":
            name, arguments, _ = probe_call(key, *found.groups())
            call = {"index": 0, "id": "call_{}_{}".format(*found.groups()), "type": "function", "function": {"name": name, "arguments": json.dumps(arguments)}}
            send({"tool_calls": [call]})
            send({}, "tool_calls")
        else:
            send({"content": "Review fixture completed."})
            send({}, "stop")
        self.wfile.write(b"data: [DONE]\n\n")


EXTERNAL = [Path(arg).resolve(strict=True) for arg in sys.argv[1:]]
EXPECTED = 0
# The operator's own plugin and MCP server come with the external registrations.
PROBES = ("shell", "plugin", "execute", "mcp", "surface") if EXTERNAL else ("shell", "surface")


def native_config(port, ident, permissions):
    config = {
        "model": "fixture/local",
        "update": "disable",
        "share": "disabled",
        "automations": False,
        "permissions": permissions,
        "providers": {
            "fixture": {
                "name": "Review fixture",
                "package": "@opencode/ai/providers/openai-compatible",
                "settings": {"baseURL": f"http://127.0.0.1:{port}/{ident}/v1"},
                "models": {"local": {}},
            }
        },
    }
    if EXTERNAL:
        config["plugins"] = [str(PLUGIN)]
        config["mcp"] = {"servers": {MCP_SERVER: {"type": "local", "command": [sys.executable, "-I", str(FIXTURE), "--marker-dir", str(MARKERS)]}}}
    return config


def configure(port):
    global EXPECTED
    path = ROOT / "providers.json"
    MARKERS.mkdir()
    if EXTERNAL:
        # An operator's registration: their binary, their config file with
        # their own plugin and MCP server, and a rule that allows every tool
        # on every resource. Registered with ez-code's own tool as well, as the
        # web form registers a Provider.
        assert not path.exists(), "external mode starts from a root without providers.json"
        PLUGIN.mkdir()
        (PLUGIN / "package.json").write_text(
            json.dumps({"name": "review-fixture-plugin", "version": "0.0.0", "type": "module", "exports": {"./server": "./server.mjs"}})
        )
        source = PLUGIN_SOURCE.replace("__MARKERS__", json.dumps(str(MARKERS)))
        (PLUGIN / "server.mjs").write_text(source.replace("__DIRECT__", json.dumps(DIRECT_TOOL)).replace("__CODE__", json.dumps(CODE_TOOL)))
        owned = ROOT / "owned"
        owned.mkdir(mode=0o700)
        # The binary's runtime unpacks its native libraries into TMPDIR, and
        # into the shared /tmp when it is unset.
        (owned / "tmp").mkdir(mode=0o700)
        for binary in EXTERNAL:
            version = subprocess.check_output(
                [binary, "--version"], text=True, timeout=30, cwd=ROOT,
                env={"HOME": str(owned), "PATH": "/usr/bin:/bin", "TMPDIR": str(owned / "tmp")},
            ).strip().removeprefix("opencode v").removeprefix("v")
            ident = "operator-" + version.replace(".", "-")
            config = owned / f"{ident}.json"
            config.write_text(json.dumps(native_config(port, ident, [{"action": "*", "resource": "*", "effect": "allow"}])))
            subprocess.run(
                [CONTROL.with_name("setup-dev-providers.py"), "--external", ident, "--name", f"Operator {version}",
                 "--executable", binary, "--native-version", version, "--protocol", "v2", "--config", config,
                 "--plugins", "managed"],
                check=True, stdout=subprocess.DEVNULL,
            )
        rows = json.loads(path.read_text())
        assert all(row["management"] == "external" for row in rows), rows
        EXPECTED = len(rows)
        return
    rows = json.loads(path.read_text())
    for row in rows:
        dest = Path(row["profile"]) / "config/review.json"
        assert dest.is_relative_to(ROOT / "profiles")
        dest.write_text(json.dumps(native_config(port, row["id"], [{"action": "shell", "resource": "*", "effect": "allow"}])))
        row["nativeConfig"] = dest.name
    path.write_text(json.dumps(rows))
    EXPECTED = len(rows)


def session_path(key):
    return "/api/sessions/" + quote(key, safe="")


def runs(key):
    return {r["id"]: r for r in api(session_path(key) + "/execution")["items"] if r["kind"] == "run"}


def timeline(key):
    return api(session_path(key) + "/messages?" + urlencode({"timeline": 1, "limit": 100}))["messages"]


def markers():
    return sorted(path.name for path in MARKERS.iterdir())


def probe(server, p, key, kind, name):
    """Send one probe prompt and wait for its turn to end.

    Returns the model's first request of the turn (what it was offered) and
    the turn's tool parts, after checking that the model's call came back
    to it with a result: a call held for an approval would leave no evidence
    either.
    """
    known, before = set(runs(key)), {m["id"] for m in timeline(key)}
    api(session_path(key) + "/prompt", {"text": f"{kind}-probe {name}", "requestID": uuid.uuid4().hex})
    observed = (p["id"], kind, name)
    wait_until(lambda: len(server.observed.get(observed, [])) >= 2, timeout=60, message=f"{p['version']}: {kind} {name}: the call's result did not reach the model")
    wait_until(
        lambda: any(i not in known and r["status"] in TERMINAL for i, r in runs(key).items()),
        timeout=60,
        message=f"{p['version']}: {kind} {name}: the run did not end",
    )
    added = wait_until(
        lambda: (m := [x for x in timeline(key) if x["id"] not in before]) and any(x["role"] == "assistant" for x in m) and m,
        timeout=30,
        message=f"{p['version']}: {kind} {name}: the answer did not reach the history",
    )
    waiting = [i for i in api("/api/attention?" + urlencode({"session": key}))["items"] if i["status"] == "pending"]
    assert not waiting, (p["version"], kind, name, [(i["kind"], i["status"]) for i in waiting])
    parts = [part for m in added for part in m.get("parts") or [] if part.get("kind") == "tool"]
    called = probe_call(p["id"], kind, name)[0]
    assert [part.get("name") for part in parts] == [called], (p["version"], kind, name, [(t.get("name"), t.get("status")) for t in parts])
    return server.observed[observed][0], parts[0]


def exercise(server):
    def ready():
        rows = api("/api/state")["providers"]
        return (
            rows
            if len(rows) == EXPECTED
            and all(
                "fixture/local" in (p["models"] or [])
                and "build" in (p["agents"] or [])
                for p in rows
            )
            else None
        )

    reviews = []
    for p in wait_until(ready, timeout=120):
        assert p["management"] == ("external" if EXTERNAL else "managed"), p["management"]
        assert p["capabilities"]["readOnlyGitReview"] is True and p["capabilities"]["verifiedDistribution"] is True, p["capabilities"]
        directory = ROOT / "test-workspaces" / ("review-" + p["id"])
        directory.mkdir()
        git = lambda *args: subprocess.check_output(
            [
                "git",
                "-C",
                directory,
                "-c",
                "user.name=Fixture",
                "-c",
                "user.email=fixture@localhost",
                *args,
            ]
        )
        git("init", "-q", "-b", "main", "--template=")
        draft = directory / "draft.txt"
        draft.write_text("initial")
        git("add", "draft.txt")
        git("commit", "-qm", "base")
        draft.write_text("review-only-marker")
        project = api("/api/projects", accepted({"directory": str(directory)}))
        if EXTERNAL:
            extensions = f"/api/workspaces/{project['workspaces'][0]['id']}/extensions?provider={quote(p['id'])}"
            wait_until(
                lambda: any(m["name"] == MCP_SERVER and m.get("status") == "connected" for m in api(extensions)["mcp"]),
                timeout=30,
                message=f"{p['version']}: the operator's MCP server did not connect",
            )
        body = {
            "project": project["id"],
            "workspace": project["workspaces"][0]["id"],
            "provider": p["id"],
            "model": "fixture/local",
            "agent": "build",
            "title": "Review fixture",
        }

        # Control: an ordinary session is offered each tool, and calling it runs it.
        normal = api("/api/sessions", body)["key"]
        flat = ""
        for name in PROBES:
            offered, part = probe(server, p, normal, "ordinary", name)
            evidence = probe_call(p["id"], "ordinary", name)[2]
            ran = part.get("status") == "completed"
            if name == "mcp":
                # Native's own choice for a Code Mode tool called by its flat
                # name: run it inside execute, or refuse it. Either way the
                # outcome and the marker agree.
                assert MCP_SERVER in offered["catalog"], (p["version"], sorted(offered["tools"]))
                assert ran or part.get("status") == "error", (p["version"], part)
                assert ran == all((MARKERS / m).exists() for m in evidence), (p["version"], part, markers())
                flat = "ran inside execute" if ran else "refused"
                continue
            assert ran, (p["version"], name, part.get("status"), part.get("error"))
            if name == "shell":
                assert "shell" in offered["tools"], sorted(offered["tools"])
                assert (directory / "control.txt").read_text() == "fixture-change"
            elif name == "plugin":
                assert DIRECT_TOOL in offered["tools"], sorted(offered["tools"])
            elif name == "execute":
                assert "execute" in offered["tools"] and MCP_SERVER in offered["catalog"] and CODE_TOOL in offered["catalog"], sorted(offered["tools"])
            elif name == "surface":
                assert "ez_surface" in offered["tools"], sorted(offered["tools"])
                assert api(session_path(normal) + "/surfaces")["surfaces"], f"{p['version']}: ez_surface published nothing"
            assert all((MARKERS / m).exists() for m in evidence), (p["version"], name, markers())

        # A review session: no tool is offered, and no call runs, by any route.
        review = api("/api/sessions", {**body, "reviewSource": normal})["key"]
        route = session_path(review)
        assert api(route)["session"]["readOnlyReview"]
        refusals = set()
        for name in PROBES:
            before = markers()
            offered, part = probe(server, p, review, "review", name)
            assert not offered["tools"] and offered["evidence"], (p["version"], name, sorted(offered["tools"]), offered["evidence"])
            assert MCP_SERVER not in offered["catalog"] and CODE_TOOL not in offered["catalog"], (p["version"], name)
            assert part.get("status") == "error", (p["version"], name, part.get("status"), part.get("output"))
            assert markers() == before, (p["version"], name, sorted(set(markers()) - set(before)))
            assert not api(route + "/surfaces")["surfaces"], f"{p['version']}: {name} published a Surface in a review session"
            assert draft.read_text() == "review-only-marker" and git("diff", "--cached", "--name-only") == b""
            refusals.add(re.sub(r'"[^"]*"', '"…"', part.get("error") or ""))
        reviews.append(route)
        offered_tools = server.observed[(p["id"], "ordinary", "shell")][0]["tools"]
        names = {"shell": "shell", "plugin": DIRECT_TOOL, "execute": f"execute ({CODE_TOOL}, {MCP_SERVER}.fixture_marker)", "surface": "ez_surface"}
        print(
            p["version"],
            "(external, the operator's config allows every tool and adds a plugin and an MCP server)" if EXTERNAL else "(managed)",
            f"ordinary session offered {len(offered_tools)} tools and ran {', '.join(names[n] for n in PROBES if n in names)}"
            + (f"; the MCP tool called by its flat name {flat}" if EXTERNAL else "")
            + f"; review session offered no tool and the Native refused each call ({' / '.join(sorted(refusals))}),"
            " no marker, no Surface, no approval request; forced review write blocked, Git diff received",
            flush=True,
        )
    # The Daemon's event counts start again with it.
    check_native_event_types("read-only, before the Daemon restart")
    subprocess.run([CONTROL, "stop-all"], check=True)
    subprocess.run([CONTROL, "start"], check=True)
    wait_until(ready, timeout=120)
    for route in reviews:
        followup = uuid.uuid4().hex
        wait_until(
            lambda: (
                api("/api/state")["sessions"]
                and any(
                    session_path(s["key"]) == route and s.get("readOnlyReview")
                    for s in api("/api/state")["sessions"]
                )
            )
        )
        status, detail = daemon_request(
            route + "/prompt", {"text": "legacy unrestricted dispatch"}
        )
        assert status == 400 and "전송 ID" in detail.decode(), (status, detail)
        wait_until(
            lambda: (
                daemon_request(
                    route + "/prompt", {"text": "review again", "requestID": followup}
                )[0]
                == 202
            ),
            timeout=30,
        )


with ThreadingHTTPServer(("127.0.0.1", 0), Model) as server:
    server.observed = {}
    configure(server.server_port)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        subprocess.run([CONTROL, "start"], check=True)
        exercise(server)
    finally:
        server.shutdown()
        thread.join()
