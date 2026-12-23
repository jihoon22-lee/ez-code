#!/usr/bin/env python3
"""Run the managed tool in every pinned Native provider with an isolated local model."""

import collections
import contextlib
import hashlib
import importlib.util
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import threading
import socket
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from instance import accepted, ISOLATED, ROOT, daemon_json, daemon_request, wait_until, identities, kill_gateway

if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
    raise SystemExit("Requires an isolated test instance")
spec = importlib.util.spec_from_file_location(
    "fixture", Path(__file__).with_name("attention-test.py")
)
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)
PROVIDERS = fixture.fixture_providers()
records = collections.defaultdict(list)
# The user messages each request of a scene carried, in order.
prompts = collections.defaultdict(list)
gate = threading.Lock()
document = {
    "kind": "form",
    "title": "Pick a color",
    "fields": [{"id": "color", "label": "Color"}, {"id":"format","label":"Format","type":"select","options":["summary","full"]},{"id":"priority","label":"Priority","type":"radio","options":["normal","urgent"]},{"id":"reviewed","label":"Reviewed","type":"checkbox"}],
    "fallback": "Please select the color in the local app.",
}


def build_status(done):
    return {
        "scope": "workspace", "slot": "build-status", "kind": "panel", "title": "Build status", "layout": "column",
        "blocks": [
            {"kind": "progress", "label": "Checks passed", "value": 100 if done else 50},
            {"kind": "checklist", "label": "Checks", "items": [{"label": "Compiled", "done": True}, {"label": "Tests", "done": done}]},
            {"kind": "file", "label": "Evidence file", "path": "surface-evidence.txt"},
        ],
        "actions": [{"id": "rerun", "label": "Re-run checks"}],
        "fallback": "All checks passed." if done else "Half of the checks passed.",
    }


# The panels of a Project and of a Workspace. Each scene runs in a session of
# its own in each Provider's Project, in this order: the call its agent makes
# and what the tool tells the agent (None for the form, which waits for the
# user's answer).
SCOPED = {
    "scoped-ws": ("ez_surface", build_status(False), "Shown in the Workspace as build-status, revision 1."),
    "scoped-project": ("ez_surface", {
        "scope": "project", "slot": "release", "kind": "panel", "title": "Release checklist",
        "blocks": [{"kind": "checklist", "label": "Release", "items": [{"label": "Notes written", "done": True}, {"label": "Tagged", "done": False}]}],
        "actions": [{"id": "ship", "label": "Ship it"}],
        "fallback": "The release waits for its tag.",
    }, "Shown in the Project as release, revision 1."),
    # Another session of the Workspace writes the slot again: the last writer wins.
    "scoped-update": ("ez_surface", build_status(True), "Shown in the Workspace as build-status, revision 2."),
    "scoped-scratch": ("ez_surface", {
        "scope": "project", "slot": "scratch", "kind": "table", "title": "Scratch table",
        "columns": ["Note"], "rows": [["Temporary"]], "fallback": "A temporary table.",
    }, "Shown in the Project as scratch, revision 1."),
    "scoped-remove": ("ez_surface_remove", {"scope": "project", "slot": "scratch"},
                      "Removed the surface in the slot scratch from the Project."),
    "scoped-ask": ("ez_surface", {
        "scope": "project", "slot": "approve", "kind": "form", "title": "Approve the release",
        "fields": [{"id": "decision", "label": "Decision", "type": "radio", "options": ["ship", "hold"]}],
        "fallback": "Answer the release question in the local app.",
    }, None),
    "scoped-note": ("ez_surface", {
        "scope": "workspace", "slot": "notes", "kind": "review", "title": "Review notes",
        "sections": [{"title": "Finding", "text": "Nothing blocks the release."}],
        "fallback": "Nothing blocks the release.",
    }, "Shown in the Workspace as notes, revision 1."),
}
# The tasks and notes of a Project (internal/tasks), in the same way: the user
# wrote task #1 before, and each call is made in a session of its own.
TASK = {"title": "Ship the release", "body": "The notes come first.", "criteria": ["The notes are written", "The tag is pushed"]}
TASKS = {
    "task-list": ("ez_tasks", {}, ("Number of tasks: 1.", "#1 ", TASK["title"], "0 of 2 criteria met")),
    "task-read": ("ez_tasks", {"task": 1}, ("Task #1 ", "c1 (open): ", *TASK["criteria"], TASK["body"])),
    "task-update": ("ez_task_update", {
        "task": 1, "status": "review", "criteria": [{"id": "c1", "met": True, "note": "They are in release-notes."}],
        "comment": "Only the tag is left.",
    }, ("Task #1 has the status review. Criteria met: 1 of 2. Your comment is added.",)),
    # OpenCode refuses what the schema does not have, and the Daemon the rest.
    "task-done": ("ez_task_update", {"task": 1, "status": "done"}, ("ez_task_update", "status")),
    "task-missing": ("ez_task_update", {"task": 9, "comment": "Is it here?"}, ("There is no task #9 in this project.",)),
    "task-propose": ("ez_task_propose", {"title": "Check the links", "criteria": ["No link is broken"], "priority": "high"},
                     ("Task #2 is proposed.",)),
    "note-write": ("ez_note_write", {"text": "# How to release\n\nRun the script twice."}, ("The note is kept as nte_",)),
    "note-read": ("ez_notes", {"query": "script"}, ("Notes with all of these words: 1.", "How to release", "Run the script twice.")),
}
# What a press of build-status's button queues for the session that wrote the
# revision shown.
RERUN = ('[ez-code surface action] The user pressed "Re-run checks" (action rerun) on the workspace surface '
         '"Build status" in the slot build-status, revision 2.')
# The answer each Provider's panel form gets: the first Provider's in the
# tools' Surface tab and the second's in the writer's timeline (in the
# browser), any further Provider's through the panel's route.
DECISIONS = ("ship", "hold")


class Model(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        protocol = self.path.split("/")[1]
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        scene = next(
            name
            for name in ("form", "review", "table", "panel", "cancel", *SCOPED, *TASKS)
            if any(
                f"native surface fixture {name}" in str(message["content"])
                for message in body["messages"]
                if message["role"] == "user"
            )
        )
        tools = {tool["function"]["name"] for tool in body.get("tools", [])}
        tool_output = next(
            (str(msg["content"]) for msg in body["messages"] if msg["role"] == "tool"),
            "",
        )
        with gate:
            first = not records[(protocol, scene)]
            records[(protocol, scene)].append((tools, tool_output))
            prompts[(protocol, scene)].append(
                [str(message["content"]) for message in body["messages"] if message["role"] == "user"]
            )
        call = None
        if first and scene in (*SCOPED, *TASKS):
            name, args, _ = {**SCOPED, **TASKS}[scene]
            if name in tools:
                call = (name, args)
        elif first and "ez_surface" in tools:
            call = ("ez_surface", {
                "form": document,
                "cancel": {**document, "title": "Cancel the fixture form"},
                "review": {
                    "kind": "review",
                    "title": "Fixture review",
                    "sections": [{"title": "Evidence", "text": "A local marker."}],
                    "fallback": "A local marker.",
                },
                "panel": {"kind":"panel","layout":"column","title":"Build metrics","fallback":"Two builds measured.","blocks":[
                    {"kind":"bar","label":"Build duration","points":[{"label":"First build","value":24},{"label":"Second build","value":12}]},
                    {"kind":"series","label":"Build stages","unit":"ms","labels":["Before","After"],"series":[
                        {"label":"Compile","values":[22,15]},
                        {"label":"Test","values":[12,9]}]},
                    {"kind":"checklist","label":"Checks","items":[{"label":"Compiled","done":True}]},
                    {"kind":"file","label":"Evidence file","path":"surface-evidence.txt"}]},
                "table": {
                    "kind": "table",
                    "title": "Fixture table",
                    "columns": ["Evidence"],
                    "rows": [["A local marker."]],
                    "fallback": "A local marker.",
                },
            }[scene])
        if call:
            delta = {
                "tool_calls": [
                    {
                        "index": 0,
                        "id": f"call_{protocol}_{scene}",
                        "type": "function",
                        "function": {
                            "name": call[0],
                            "arguments": json.dumps(call[1]),
                        },
                    }
                ]
            }
            outcome = "tool_calls"
        else:
            delta, outcome = {"content": "Fixture completed."}, "stop"
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for chunk, finish in [
            ({"role": "assistant"}, None),
            (delta, None),
            ({}, outcome),
        ]:
            event = {
                "id": "chatcmpl_surface",
                "object": "chat.completion.chunk",
                "created": 1,
                "model": body["model"],
                "choices": [{"index": 0, "delta": chunk, "finish_reason": finish}],
            }
            self.wfile.write(f"data: {json.dumps(event)}\n\n".encode())
        self.wfile.write(b"data: [DONE]\n\n")


def configure(port):
    fixture.configure(port)
    for row in json.loads((ROOT / "providers.json").read_text()):
        protocol = row["protocol"]
        directory = Path(row["profile"]) / "config"
        config_path = directory / "attention-fixture.json"
        config = json.loads(config_path.read_text())
        if protocol == "v1":
            tool = directory / "opencode/tools/fixture_keep.ts"
            tool.parent.mkdir(parents=True, exist_ok=True)
            tool.write_text(
                'export default {description:"Existing private tool", args:{}, execute:async() => "kept"};'
            )
            config["permission"]["fixture_keep"] = "allow"
        else:
            plugin = directory / "fixture-keep"
            plugin.mkdir()
            (plugin / "package.json").write_text(
                json.dumps(
                    {
                        "name": "ez-fixture-keep",
                        "version": "0.0.0",
                        "type": "module",
                        "exports": {"./server": "./server.mjs"},
                    }
                )
            )
            (plugin / "server.mjs").write_text("""
export default { id:"fixture-keep", async setup(ctx) {
 await ctx.tool.transform(editor => editor.add({
   name:"fixture_keep", description:"Existing private tool", input:{type:"object",properties:{}},
   options:{codemode:false}, execute:async() => ({content:"kept"})
 }));
}};
""")
            config["plugins"] = [str(plugin)]
            config["permissions"].insert(
                0, {"action": "*", "resource": "*", "effect": "deny"}
            )
            config["permissions"].append(
                {"action": "fixture_keep", "resource": "*", "effect": "allow"}
            )
        config_path.write_text(json.dumps(config))


def panels(project, workspace=""):
    query = f"?workspace={workspace}" if workspace else ""
    return daemon_json(f"/api/projects/{project}/surfaces{query}")["surfaces"]


def run_scoped(provider, project):
    """Run each panel scene in a session of its own; return their keys by scene."""
    keys = {}
    for scene, (_, _, told) in SCOPED.items():
        key = daemon_json(
            "/api/sessions",
            {
                "provider": provider,
                "project": project["id"],
                "workspace": project["workspaces"][0]["id"],
                "model": "fixture/local",
                "agent": "build",
                "title": f"Panel {provider} {scene.removeprefix('scoped-')}",
            },
        )["key"]
        keys[scene] = key
        daemon_json(f"/api/sessions/{key}/prompt", {"text": f"native surface fixture {scene}"})
        if told is None:
            wait_until(
                lambda: any(p["slot"] == "approve" and p["state"] == "pending" for p in panels(project["id"])),
                timeout=40,
                message=f"{provider} {scene}: the form did not reach the Project's panel",
            )
        else:
            wait_until(
                lambda: len(records[(provider, scene)]) >= 2,
                timeout=40,
                message=f"{provider} {scene}: the tool did not answer the agent",
            )
        with gate:
            calls = list(records[(provider, scene)])
        assert {"ez_surface", "ez_surface_remove", "fixture_keep"} <= calls[0][0], calls[0][0]
        assert "bash" not in calls[0][0] and "write" not in calls[0][0]
        if told is not None:
            assert told in calls[1][1], (provider, scene, calls[1][1])
    return keys


def check_panels(project, keys):
    """The panels the scenes leave, and the one timeline among them that lists its surface."""
    listed = panels(project["id"])
    workspace = project["workspaces"][0]["id"]
    assert [(p["scope"], p["slot"], p["kind"], p["revision"], p["state"]) for p in listed] == [
        ("project", "release", "panel", 1, "ready"),
        ("project", "approve", "form", 1, "pending"),
        ("workspace", "build-status", "panel", 2, "ready"),
        ("workspace", "notes", "review", 1, "ready"),
    ], listed
    # Buttons send their prompt to whoever wrote the revision shown.
    assert {p["slot"]: p["session"] for p in listed} == {
        "release": keys["scoped-project"],
        "approve": keys["scoped-ask"],
        "build-status": keys["scoped-update"],
        "notes": keys["scoped-note"],
    }, listed
    assert {p["slot"]: p["actions"] for p in listed} == {
        "release": [{"id": "ship", "label": "Ship it"}],
        "approve": [],
        "build-status": [{"id": "rerun", "label": "Re-run checks"}],
        "notes": [],
    }, listed
    for p in listed:
        assert p["project"] == project["id"] and p.get("workspace", "") == (workspace if p["scope"] == "workspace" else "")
        assert p["sessionTitle"] and not p.get("sessionGone") and p["messages"], p
    assert panels(project["id"], workspace) == listed
    approve = listed[1]
    assert [f["id"] for f in approve["document"]["fields"]] == ["decision"]
    # A waiting form is listed in its writer's timeline as well (where a
    # v0.9.0 web answers it); what the other scenes wrote is in the panels alone.
    for scene, key in keys.items():
        timeline = daemon_json(f"/api/sessions/{key}/surfaces")["surfaces"]
        if scene == "scoped-ask":
            assert [(s["id"], s["scope"], s["slot"], s["state"], s["version"]) for s in timeline] == [
                (approve["id"], "project", "approve", "pending", approve["version"])
            ], timeline
        else:
            assert timeline == [], (scene, timeline)
    return listed


def run_tasks(provider, project):
    """Run each task scene in a session of its own; return their keys by scene."""
    made = daemon_json(f"/api/projects/{project['id']}/tasks", TASK)
    assert (made["number"], made["status"], [c["met"] for c in made["criteria"]]) == (1, "todo", [False, False]), made
    keys = {}
    for scene, (name, _, told) in TASKS.items():
        key = daemon_json(
            "/api/sessions",
            {"provider": provider, "project": project["id"], "workspace": project["workspaces"][0]["id"],
             "model": "fixture/local", "agent": "build", "title": f"Task {provider} {scene}"},
        )["key"]
        keys[scene] = key
        daemon_json(f"/api/sessions/{key}/prompt", {"text": f"native surface fixture {scene}"})
        wait_until(lambda: len(records[(provider, scene)]) >= 2, timeout=40,
                   message=f"{provider} {scene}: the tool did not answer the agent")
        with gate:
            calls = list(records[(provider, scene)])
        assert name in calls[0][0], (scene, calls[0][0])
        assert all(text in calls[1][1] for text in told), (provider, scene, calls[1][1])
    return keys


def check_tasks(provider, project, keys):
    """The user's view of what the scenes did: who did it, and in which session."""
    [work] = daemon_json(f"/api/work?project={project['id']}")["projects"]
    assert [(t["number"], t["title"], t["status"], t["author"], t["priority"], t.get("met", 0), t["total"]) for t in work["tasks"]] == [
        (1, TASK["title"], "review", "user", 0, 1, 2), (2, "Check the links", "proposed", "agent", 1, 0, 1),
    ], work["tasks"]
    assert [(n["title"], n["author"], n["editor"]) for n in work["notes"]] == [("How to release", "agent", "agent")], work["notes"]
    links = [[(link["kind"], link["target"], link["label"]) for link in t["links"]] for t in work["tasks"]]
    assert links == [
        [("session", keys[scene], f"Task {provider} {scene}")] for scene in ("task-update", "task-propose")
    ], links
    first = daemon_json(f"/api/projects/{project['id']}/tasks/1")
    assert [(e["actor"], e["kind"], e.get("session", "")) for e in first["history"]] == [
        ("user", "created", ""), *(("agent", kind, keys["task-update"]) for kind in ("criterion", "status", "comment")),
    ], first["history"]
    return work


def kept(project):
    return [(p["id"], p["slot"], p["version"], p["revision"], p["state"]) for p in panels(project)]


def settled(key):
    row = next(r for r in daemon_json("/api/state")["sessions"] if r["key"] == key)
    return row["status"] not in {"running", "busy", "retry"} and not daemon_json(f"/api/sessions/{key}/queue")


def socket_folders():
    """The folders of this root's tool sockets in /tmp (internal/ade/surface_sockets.go)."""
    tag = hashlib.sha256(os.path.normpath(os.environ["EZ_CODE_INSTANCE_ROOT"]).encode()).hexdigest()[:12]
    return sorted(Path("/tmp").glob(f"ez-surface-{tag}-*"))


def plant_socket_folder():
    """What a killed Daemon of this root leaves: a folder whose socket nobody listens on."""
    tag = hashlib.sha256(os.path.normpath(os.environ["EZ_CODE_INSTANCE_ROOT"]).encode()).hexdigest()[:12]
    folder = Path("/tmp") / f"ez-surface-{tag}-killed"
    folder.mkdir(mode=0o700)
    with socket.socket(socket.AF_UNIX) as dead:
        dead.bind(str(folder / "tool.sock"))
    return folder


def leave(project):
    """Unregister a Project. Right after a start the Daemon refuses (409) until
    it has confirmed what the sessions wait for; a refusal that lasts fails
    with its reason."""
    tries = []

    def gone():
        tries.append(daemon_request(f"/api/projects/{project}", method="DELETE"))
        return tries[-1][0] != 409

    try:
        wait_until(gone, timeout=40)
    except AssertionError:
        raise AssertionError(f"The Project stayed registered: {tries[-1]}") from None
    assert tries[-1][0] == 204, tries[-1]


def main():
    with ThreadingHTTPServer(("127.0.0.1", 0), Model) as model:
        configure(model.server_port)
        thread = threading.Thread(target=model.serve_forever, daemon=True)
        thread.start()
        try:
            subprocess.run(["./scripts/dev", "start"], check=True)
            wait_until(fixture.providers_ready, timeout=80)
            # Each Provider's tool socket is in a folder named for this root.
            wait_until(lambda: len(socket_folders()) == len(PROVIDERS), timeout=20, message="tool socket folders")
            keys = {p: {} for p in PROVIDERS}
            reports = {}
            projects = {}
            for protocol in PROVIDERS:
                pr = daemon_json(
                    "/api/projects", accepted({"directory": str(ROOT / f"attention-{protocol}")})
                )
                projects[protocol] = pr
                (ROOT / f"attention-{protocol}" / "surface-evidence.txt").write_text("Scoped Native evidence.")
                for kind in ("table", "review", "panel", "form"):
                    key = daemon_json(
                        "/api/sessions",
                        {
                            "provider": protocol,
                            "project": pr["id"],
                            "workspace": pr["workspaces"][0]["id"],
                            "model": "fixture/local",
                            "agent": "build",
                            "title": f"UI {protocol} {kind}",
                        },
                    )["key"]
                    keys[protocol][kind] = key
                    route = "/api/sessions/" + key
                    daemon_json(
                        route + "/prompt", {"text": f"native surface fixture {kind}"}
                    )
                    rows = wait_until(
                        lambda: daemon_json(route + "/surfaces")["surfaces"],
                        timeout=40,
                        message=f"{protocol} {kind}: scoped Native tool did not publish surface",
                    )
                    surface = rows[0]
                    assert surface["kind"] == kind and surface["session"] == key
                    assert surface["message"] and surface["call"]
                    assert surface["state"] == (
                        "pending" if kind == "form" else "ready"
                    )
                    reports[key] = surface["id"]
                    with gate:
                        tools = records[(protocol, kind)][0][0]
                    assert "ez_surface" in tools and "fixture_keep" in tools
                    assert "bash" not in tools and "write" not in tools
                    if kind == "form":
                        assert len(records[(protocol, kind)]) == 1
            # The panels of each Provider's Project: the same slots in both.
            scoped = {p: run_scoped(p, projects[p]) for p in PROVIDERS}
            written = {p: check_panels(projects[p], scoped[p]) for p in PROVIDERS}
            reported = {p: run_tasks(p, projects[p]) for p in PROVIDERS}
            work = {p: check_tasks(p, projects[p], reported[p]) for p in PROVIDERS}
            # The browser takes the first two Providers' Projects; any further
            # Provider's panels take the same press and answer by the routes.
            first, second, *rest = PROVIDERS
            decisions = {first: DECISIONS[0], second: DECISIONS[1], **{p: DECISIONS[0] for p in rest}}
            ids = [s["id"] for p in PROVIDERS for s in written[p]]
            assert len(ids) == len(set(ids)), ids
            # A Project's route reads none of another Project's Workspaces.
            code, _ = daemon_request(
                f"/api/projects/{projects[first]['id']}/surfaces?workspace={projects[second]['workspaces'][0]['id']}"
            )
            assert code == 404, code
            # The app's status counts each Project's slots and what waits in
            # it: the session's form and the panel's.
            report = daemon_json("/api/surfaces/status")
            for p in PROVIDERS:
                assert report["projects"][projects[p]["id"]] == {"surfaces": 4, "pending": 2}, report["projects"]
                assert scoped[p]["scoped-ask"] in report["targets"].values(), report["targets"]
            shown = {p: kept(projects[p]["id"]) for p in PROVIDERS}
            before = identities()
            kill_gateway()
            assert not daemon_json("/ipc/update-readiness")["ready"]
            subprocess.run(["./scripts/dev", "start"], check=True)
            assert identities() == before
            for p in PROVIDERS:
                key = keys[p]["form"]
                assert (
                    daemon_json("/api/sessions/" + key + "/surfaces")["surfaces"][0][
                        "id"
                    ]
                    == reports[key]
                )
            assert {p: kept(projects[p]["id"]) for p in PROVIDERS} == shown
            subprocess.run(
                [
                    "pnpm",
                    "-C",
                    "web",
                    "exec",
                    "playwright",
                    "test",
                    "generated-native-live.pw.ts",
                    "--output",
                    str(ROOT / "playwright"),
                ],
                env={**os.environ, "EZ_CODE_TEST_SURFACE_SESSIONS": json.dumps(keys)},
                check=True,
            )
            for proto in PROVIDERS:
                wait_until(
                    lambda: any(
                        all(value in text for value in ("sapphire","full","urgent","true")) for _, text in records[(proto, "form")]
                    ),
                    timeout=25,
                )
                for kind in ("table", "review", "panel", "form"):
                    assert len(records[(proto, kind)]) == 2, (
                        "Native tool must execute and settle exactly once"
                    )
            # The panels in the browser: the first Provider's Project on a
            # desktop, the second's on a phone (scoped-surfaces-live.pw.ts).
            subprocess.run(
                [
                    "pnpm",
                    "-C",
                    "web",
                    "exec",
                    "playwright",
                    "test",
                    "scoped-surfaces-live.pw.ts",
                    "--output",
                    str(ROOT / "playwright"),
                ],
                env={
                    **os.environ,
                    "EZ_CODE_TEST_SCOPED_SURFACES": json.dumps(
                        [
                            {
                                "provider": p,
                                "project": projects[p]["id"],
                                "workspace": projects[p]["workspaces"][0]["id"],
                                "sessions": scoped[p],
                            }
                            for p in (first, second, *rest)
                        ]
                    ),
                },
                check=True,
            )
            for p in rest:
                slots = {row["slot"]: row for row in panels(projects[p]["id"])}
                code, _ = daemon_request(
                    f"/api/surfaces/{slots['build-status']['id']}/action",
                    {"action": "rerun", "version": slots["build-status"]["version"], "request": os.urandom(16).hex()},
                )
                assert code == 200, (p, code)
                code, _ = daemon_request(
                    f"/api/surfaces/{slots['approve']['id']}/answer",
                    {"action": "submit", "version": slots["approve"]["version"], "values": {"decision": decisions[p]}},
                )
                assert code == 204, (p, code)
            approve = {}
            for p in PROVIDERS:
                decision = decisions[p]
                wait_until(
                    lambda: len(records[(p, "scoped-ask")]) >= 2,
                    timeout=25,
                    message=f"{p}: the answer to the panel's form did not reach its call",
                )
                with gate:
                    output = records[(p, "scoped-ask")][1][1]
                assert "decision" in output and decision in output, output
                assert not any(other in output for other in DECISIONS if other != decision), output
                approve[p] = next(s for s in panels(projects[p]["id"]) if s["slot"] == "approve")
            # Answered once: after the panel's route answered, the timeline's
            # finds nothing to answer, and after the timeline's, the panel's.
            for path, p in (
                (f"/api/sessions/{scoped[first]['scoped-ask']}/surfaces/{approve[first]['id']}/answer", first),
                (f"/api/surfaces/{approve[second]['id']}/answer", second),
            ):
                code, _ = daemon_request(path, {"action": "submit", "version": approve[p]["version"], "values": {"decision": "hold"}})
                assert code == 409, (path, code)
            # Each press reached the session that wrote the revision shown, once.
            for p in PROVIDERS:
                key = scoped[p]["scoped-update"]
                wait_until(
                    lambda: any(texts and RERUN in texts[-1] for texts in prompts[(p, "scoped-update")]),
                    timeout=40,
                    message=f"{p}: the button's prompt did not reach the session that wrote build-status",
                )
                wait_until(lambda: settled(key), timeout=40, message=f"{p}: the button's prompt was not finished")
                with gate:
                    asked = list(prompts[(p, "scoped-update")])
                    others = [text for scene in SCOPED if scene != "scoped-update" for texts in prompts[(p, scene)] for text in texts]
                assert sum(RERUN in texts[-1] for texts in asked) == 1, asked
                assert sum(RERUN in text for text in asked[-1]) == 1, asked[-1]
                assert not any(RERUN in text for text in others)
                assert len(records[(p, "scoped-ask")]) == 2, "the panel's form must settle its call exactly once"
            # The first Provider's notes were removed in the browser.
            after = {p: kept(projects[p]["id"]) for p in PROVIDERS}
            assert [(row[1], row[4]) for row in after[first]] == [
                ("release", "ready"), ("approve", "retired"), ("build-status", "ready")
            ], after[first]
            for p in (second, *rest):
                assert [(row[1], row[4]) for row in after[p]] == [
                    ("release", "ready"), ("approve", "retired"), ("build-status", "ready"), ("notes", "ready")
                ], after[p]
            report = daemon_json("/api/surfaces/status")
            assert report["projects"][projects[first]["id"]] == {"surfaces": 3, "pending": 0}, report["projects"]
            for p in (second, *rest):
                assert report["projects"][projects[p]["id"]] == {"surfaces": 4, "pending": 0}, report["projects"]
            subprocess.run(["./scripts/dev", "stop-all"], check=True)
            planted = plant_socket_folder()
            subprocess.run(["./scripts/dev", "start"], check=True)
            wait_until(fixture.providers_ready, timeout=80)
            # The start removed what a killed Daemon of this root left.
            assert not planted.exists()
            wait_until(lambda: len(socket_folders()) == len(PROVIDERS), timeout=20, message="tool socket folders")
            wait_until(
                lambda: all(
                    s in {row["key"] for row in daemon_json("/api/state")["sessions"]}
                    for s in reports
                ),
                timeout=40,
            )
            for key, ident in reports.items():
                surface = daemon_json("/api/sessions/" + key + "/surfaces")["surfaces"][
                    0
                ]
                assert surface["id"] == ident and surface["state"] != "pending"
            # The panels outlive the Daemon and the Providers.
            assert {p: kept(projects[p]["id"]) for p in PROVIDERS} == after
            # So do the tasks and notes, and with them who worked on them.
            assert {p: check_tasks(p, projects[p], reported[p]) for p in PROVIDERS} == work
            # Unregistering a Project drops its panels from the registry and
            # leaves the other Project's.
            leave(projects[second]["id"])
            source = (ROOT / "projects.sqlite").as_uri() + "?mode=ro"
            with contextlib.closing(sqlite3.connect(source, uri=True)) as db:
                stored = dict(db.execute("SELECT project, count(*) FROM scoped_surfaces GROUP BY project").fetchall())
            assert stored == {projects[first]["id"]: 3, **{projects[p]["id"]: 4 for p in rest}}, stored
            assert kept(projects[first]["id"]) == after[first]
            # The tasks stay with the folder: registered again, it has them.
            again = daemon_json("/api/projects", accepted({"directory": str(ROOT / f"attention-{second}")}))
            assert again["id"] != projects[second]["id"]
            [found] = daemon_json(f"/api/work?project={again['id']}")["projects"]
            assert [t["id"] for t in found["tasks"]] == [t["id"] for t in work[second]["tasks"]], found
            assert [n["id"] for n in found["notes"]] == [n["id"] for n in work[second]["notes"]], found
            print(
                f"Every Native provider ({len(PROVIDERS)}) published table, review, chart panel and mixed form; owning tools received one browser answer, reports survived restart."
            )
            print(
                f"Every Native provider ({len(PROVIDERS)}) filled Workspace and Project slots (revisions, last writer, agent removal); the browser pressed a button,"
                " answered a panel form by each route once and removed a slot (the routes for a third Provider); panels survived restarts and left with their Project."
            )
            print(
                f"Every Native provider ({len(PROVIDERS)}) listed and read a task, reported on it, was refused to call it done, proposed one,"
                " and wrote and found a note; all of it survived a restart and the registration of the folder."
            )
        finally:
            model.shutdown()
            thread.join()


if __name__ == "__main__":
    main()
