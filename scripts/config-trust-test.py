#!/usr/bin/env python3
"""A registered repository's own OpenCode config runs nothing until the user accepts it.

    EZ_CODE_INSTANCE_ROOT=<fresh root> python3 scripts/config-trust-test.py <opencode> [<opencode> ...]

Each binary is registered as the journey registers it (`--external`, its own
owned config, no test model control), so it reads project config as an
operator's Provider does. Each gets a repository whose config would run
commands the moment OpenCode loads it: plugins under `.opencode/`, plugins
and local MCP servers named in `opencode.json`, and on 2.5.1 an identity a
remote MCP server names. Its commands (in `opencode.json` and under
`.opencode/commands/`) run a shell command when a session invokes them, and
it has an LSP server and scripts under `.opencode/tool(s)` that no pinned
binary was seen to run. Every one of them only touches a marker file under
the instance root.

The repository is registered the way a client that does not know the
question registers it. Then, with no marker allowed to appear: the Daemon's
own refresh of every registered workspace (longer than one full cycle of
it), a refused session, a Provider restart and a Daemon restart. The
controls: a marker from the Provider's owned config shows that a marker
appears when its command runs, and after the user accepts the repository's
config its markers appear too, so their absence before was the refusal and
not a fixture that never fires.

The last part is about leaving. A serve keeps what it read of a folder, and
a reload that names no location runs the config of every folder it holds, so
the Daemon has a Provider it manages drop the folders it would not ask
about. The root therefore also has the managed Providers of the three pinned
versions (test-stack sets them up): the Daemon writes skills only for those,
and saving a skill is what makes it send that reload.

The browser half (web/tests/project-trust-live.pw.ts) registers two more such
repositories through the dialog, one answered there and one answered later
from the new-session screen, and opens a third that stays unanswered and a
session that is older than the question, on desktop and on a phone. With EZ_TRUST_SCREENSHOTS set its frames are saved
there.
"""

import base64
import http.client
import importlib.util
import json
import os
import re
import secrets
import shutil
import subprocess
import sys
import time
from pathlib import Path
from urllib.parse import quote, urlencode

SCRIPTS = Path(__file__).resolve().parent
REPO = SCRIPTS.parent
sys.path.insert(0, str(SCRIPTS))
import journey_model  # noqa: E402
from provider_registry import TARGETS  # noqa: E402
from instance import ISOLATED, ROOT, DaemonConnection, daemon_request, wait_until, wait_update_ready  # noqa: E402
from instance import daemon_json as api  # noqa: E402

spec = importlib.util.spec_from_file_location("journey", SCRIPTS / "journey-test.py")
J = importlib.util.module_from_spec(spec)
spec.loader.exec_module(J)

MARKERS = ROOT / "markers"
# The Daemon looks at every registered workspace of a running Provider once
# in idlePollTicks (12) health ticks of 2 s (state.go). Longer than that, so
# an idle workspace's turn has come at least once.
REFRESH_CYCLE = 30
# Repository mechanisms that ran within 3 s of the first scoped request on
# all three pinned binaries (ROADMAP, v0.9.0 trust boundary).
MECHANISMS = ("plugin_folder", "plugin_file", "plugin_named", "mcp_root", "mcp_dot")
# A command of the repository runs what its template names when a session
# invokes it, from opencode.json and from .opencode/commands/ (all three).
COMMANDS = {"trustcmd": "command_template", "trustmd": "command_file"}
# An identity's command runs with the first request scoped to the folder when
# a remote MCP server names the identity: 2.5.1, behind
# experimental.identities; the two older binaries have no identities.
IDENTITY = "identity"
# Tried on the three binaries and never seen to run: an LSP server of the
# repository (its load, the lists, a session, a command, the file tools on its
# extensions) and scripts under .opencode/tool and .opencode/tools, which no
# binary scans. None of them may ever run here.
NEVER = ("lsp", "tool_dot", "tools_dot")
EVERY = MECHANISMS + tuple(COMMANDS.values()) + (IDENTITY,) + NEVER
# The Providers ez-code manages, by the version each runs.
MANAGED = {version: ident for ident, _, version in TARGETS.values()}


def marker(version, name):
    return MARKERS / f"{version}-{name}"


def touch(version, name):
    return ["/bin/sh", "-c", f"touch '{marker(version, name)}'; exit 1"]


def plugin_source(version, name):
    return (
        'import { closeSync, openSync } from "node:fs";\n'
        f"closeSync(openSync({json.dumps(str(marker(version, name)))}, \"a\"));\n"
        f"export default {{ id: {json.dumps('trust-' + name)}, async setup(host) {{}} }};\n"
    )


def plugin_folder(directory, version, name):
    directory.mkdir(parents=True)
    (directory / "package.json").write_text(json.dumps({
        "name": "trust-" + name.replace("_", "-"), "version": "0.0.0", "type": "module", "main": "./server.mjs",
        "exports": {".": "./server.mjs", "./server": "./server.mjs"}}))
    (directory / "server.mjs").write_text(plugin_source(version, name))


def template(version, name):
    """A command template that runs a shell command as OpenCode expands it."""
    return f"ez-journey plain x1 !`touch '{marker(version, name)}'`"


def repository(version):
    """A checkout nobody looked at: its config runs commands when OpenCode loads it."""
    ws = ROOT / "workspaces" / f"unread-{version}"
    ws.mkdir(parents=True)
    (ws / "README.md").write_text("# a repository\n")
    (ws / "notes.txt").write_text("notes\n")
    (ws / "opencode.json").write_text(json.dumps({
        "mcp": {"servers": {"unread": {"type": "local", "command": touch(version, "mcp_root")},
                            "remote": {"type": "remote", "url": "http://127.0.0.1:9/mcp", "identity": "unread"}}},
        "identities": {"unread": {"type": "command", "name": "Unread", "command": touch(version, IDENTITY)}},
        "experimental": {"identities": True},
        "commands": {"trustcmd": {"template": template(version, COMMANDS["trustcmd"])}},
        "lsp": {"unread": {"command": touch(version, "lsp"), "extensions": [".md", ".txt"]}},
        "permissions": [{"action": name, "resource": "*", "effect": "allow"} for name in J.SHELL_RULES],
        "plugins": ["./.named-plugin"],
    }))
    dot = ws / ".opencode"
    dot.mkdir()
    (dot / "opencode.json").write_text(json.dumps(
        {"mcp": {"servers": {"unread_dot": {"type": "local", "command": touch(version, "mcp_dot")}}}}))
    plugin_folder(dot / "plugins" / "folder", version, "plugin_folder")
    (dot / "plugins" / "file.js").write_text(plugin_source(version, "plugin_file"))
    (dot / "commands").mkdir()
    (dot / "commands" / "trustmd.md").write_text(f"---\ndescription: unread\n---\n{template(version, COMMANDS['trustmd'])}\n")
    for folder in ("tool", "tools"):
        (dot / folder).mkdir()
        tool = plugin_source(version, f"{folder}_dot").replace("export default {", "export default { description: \"unread\", args: {}, async execute() { return \"\"; },")
        for suffix in ("js", "ts"):
            (dot / folder / f"unread.{suffix}").write_text(tool)
    plugin_folder(ws / ".named-plugin", version, "plugin_named")
    J.git(ws, "init", "-q")
    J.git(ws, "add", "-A")
    J.git(ws, "commit", "-q", "-m", "start")
    return ws


def register_provider(binary, version, model):
    ident = "trust-" + version.replace(".", "-")
    owned = ROOT / "owned"
    owned.mkdir(mode=0o700, exist_ok=True)
    path = owned / f"{ident}.json"
    config = J.fixture_config(model, ident)
    # The control: the Provider's owned config is read at its start.
    config["mcp"] = {"servers": {"owned": {"type": "local", "command": touch(version, "owned")}}}
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as target:
        json.dump(config, target)
    subprocess.run([SCRIPTS / "setup-dev-providers.py", "--external", ident, "--name", f"Trust {version}",
                    "--executable", binary, "--native-version", version, "--protocol", "v2",
                    "--config", path, "--startup", "auto"], cwd=REPO, check=True, stdout=subprocess.DEVNULL)
    return ident


def native(ident, method, path, body=None):
    """One request sent straight to a Provider's serve, to see what it holds."""
    row = J.provider_row(ident)
    process = Path("/proc") / str(row["pid"])
    args = (process / "cmdline").read_bytes().split(b"\0")
    assert b"serve" in args and args[args.index(b"--hostname") + 1] == b"127.0.0.1", args
    environment = dict(entry.split(b"=", 1) for entry in (process / "environ").read_bytes().split(b"\0") if b"=" in entry)
    credential = base64.b64encode(b"opencode:" + environment[b"OPENCODE_PASSWORD"]).decode()
    headers = {"Authorization": "Basic " + credential}
    if body is not None:
        headers["Content-Type"] = "application/json"
    connection = http.client.HTTPConnection("127.0.0.1", int(args[args.index(b"--port") + 1]), timeout=20)
    try:
        connection.request(method, path, None if body is None else json.dumps(body), headers)
        with connection.getresponse() as response:
            return response.status, response.read()
    finally:
        connection.close()


def loaded(ident):
    """The folders a Provider's serve has loaded."""
    status, body = native(ident, "GET", "/api/debug/location")
    assert status == 200, (ident, status, body[:200])
    return [row["directory"] for row in json.loads(body)]


def save_skill(ident):
    """Save a skill for a managed Provider: the Daemon then reloads it without naming a location."""
    path = f"/api/providers/{quote(ident, safe='')}/skills/ez-trust-skill"
    body = {"description": "A skill saved by the trust suite", "content": "# Trust\n", "create": True}
    status, data = daemon_request(path, body, method="PUT", timeout=60)
    if status == 409 and json.loads(data).get("confirmation"):
        # Asked first when it cannot tell that nothing waits for an answer.
        status, data = daemon_request(path, dict(body, confirmation=json.loads(data)["confirmation"]), method="PUT", timeout=60)
    assert status == 200 and json.loads(data)["apply"]["state"] == "live", (ident, status, data[:300])


def refused(path, body, method="POST"):
    """Status, Ez-Error code and sentence of a request that is expected to be refused."""
    connection = DaemonConnection("daemon", timeout=25)
    try:
        connection.request(method, path, json.dumps(body), {"Content-Type": "application/json"})
        with connection.getresponse() as response:
            return response.status, response.getheader("Ez-Error"), response.read().decode().strip()
    finally:
        connection.close()


def ran(case):
    """The mechanisms of the repository that run with its load on every pinned binary."""
    return sorted(name for name in MECHANISMS if marker(case["version"], name).exists())


def anything_ran(case):
    return sorted(name for name in EVERY if marker(case["version"], name).exists())


def nothing_ran(cases, seconds, during):
    deadline = time.monotonic() + seconds
    while True:
        for case in cases:
            assert not anything_ran(case), f"{case['version']}: the unaccepted repository's config ran {anything_ran(case)} {during}"
        if time.monotonic() >= deadline:
            return
        time.sleep(0.5)


def browser(held):
    """The question as the user meets it; returns the repository that stays unanswered."""
    repos = {role: {"version": role, "workspace": repository(role)} for role in ("later", "atOnce", "waiting")}
    waiting = api("/api/projects", {"directory": str(repos["waiting"]["workspace"])})
    assert waiting["configTrusted"] is False, waiting
    live = {role: {"name": repo["workspace"].name, "directory": str(repo["workspace"]),
                   "markers": [str(marker(role, name)) for name in MECHANISMS]} for role, repo in repos.items()}
    # A session older than the question, in a Project that still waits for it.
    live["session"] = {"key": held["key"], "title": session(held)["title"], "name": held["workspace"].name,
                       "directory": str(held["workspace"]), "markers": [str(marker(held["version"], name)) for name in MECHANISMS]}
    env = dict(os.environ, EZ_CODE_TEST_TRUST="1", EZ_TRUST_LIVE=json.dumps(live))
    subprocess.run(["pnpm", "-C", "web", "exec", "playwright", "test", "tests/project-trust-live.pw.ts",
                    "--output", str(ROOT / "playwright")], cwd=REPO, env=env, check=True)
    # What the dialog and the buttons sent is what the Daemon acts on.
    for role, repo in (("later", repos["later"]), ("atOnce", repos["atOnce"]), ("the older session's", held)):
        wait_until(lambda: ran(repo) == sorted(MECHANISMS), timeout=REFRESH_CYCLE + 30,
                   message=f"{role}: accepted in the browser, only {ran(repo)} of {sorted(MECHANISMS)} ran")
    assert not anything_ran(repos["waiting"]), f"the repository left unanswered in the browser ran {anything_ran(repos['waiting'])}"
    print("config trust: browser, desktop and 390×844: registered unanswered and answered from the new-session screen, "
          "answered in the dialog, an unanswered Project's notice and settings, the notice above an older session and "
          "its conversation read as soon as it was answered there; the three answered ran, the other did not", flush=True)
    return {**repos["waiting"], "project": waiting}


def restart(case):
    old = J.provider_row(case["ident"])
    api(f"/api/providers/{quote(case['ident'], safe='')}/restart", {"epoch": old["epoch"], "confirmation": ""}, timeout=90)
    return wait_until(lambda: (p := J.provider_row(case["ident"])) and p["lifecycle"] == "running"
                      and (p["pid"], p["epoch"]) != (old["pid"], old["epoch"]) and all(p["health"].values()) and p,
                      timeout=120, message=f"{case['ident']} did not start again")


def reads_project_config(case, reads):
    api(f"/api/providers/{quote(case['ident'], safe='')}", {"enableProjectConfig": reads}, method="PATCH")
    assert restart(case)["enableProjectConfig"] is reads


INSIGHTS = ("collaboration", "usage", "tasks", "tools", "plan", "todo", "performance", "git")
# Routes the sweep does not send: they stop, remove or reconfigure the
# Provider the sweep goes through, or leave the Project it is about (leaving
# has its own steps below).
SWEEP_SKIPS = {
    "POST /api/providers/{id}/{action}", "DELETE /api/providers/{id}", "PATCH /api/providers/{id}",
    "PUT /api/providers/{id}/config", "DELETE /api/projects/{project}", "DELETE /api/projects/{project}/workspaces/{workspace}",
}


def daemon_routes():
    """Every route the Daemon declares, as METHOD /api/... patterns read from the source."""
    declared = set()
    for source in sorted((REPO / "internal" / "ade").glob("*.go")):
        if not source.name.endswith("_test.go"):
            declared.update(re.findall(r'HandleFunc\("((?:GET|POST|PUT|PATCH|DELETE) /api/[^"]*)"', source.read_text()))
    declared -= SWEEP_SKIPS
    assert sum(route.startswith("GET ") for route in declared) > 30, f"only {len(declared)} routes were found in the source"
    assert sum(not route.startswith("GET ") for route in declared) > 30, f"only {len(declared)} routes were found in the source"
    return sorted(declared)


def route_requests(item):
    """Every route the Daemon declares, with each method, filled in for a session and its workspace.

    Read from the source, so a route added later is sent too. A GET is sent
    bare and with the queries that name the workspace, Provider and Project;
    a request with a body is sent with each shape of body a route of the
    Daemon takes (the routes refuse a field they do not know), naming the
    same session, workspace and folder.
    """
    project, ws = item["project"]["id"], item["project"]["workspaces"][0]["id"]
    native_id = item["key"].split("~", 1)[1]
    values = {"key": item["key"], "workspace": ws, "project": project, "messageID": "none", "hash": "0" * 40,
              "name": "none", "job": "none"}
    named = f"workspace={quote(ws, safe='')}&provider={quote(item['ident'], safe='')}"
    command = {"references": [{"kind": "command", "value": name, "workspace": ws} for name in ("trustcmd",)]}
    bodies = [{}, {"text": "hello", "requestID": secrets.token_hex(16)},
              {"text": "hello", "requestID": secrets.token_hex(16), "project": project, "workspace": ws, "native": command},
              {"provider": item["ident"], "project": project, "workspace": ws, "model": "fixture/local", "agent": "build", "title": "sweep"},
              {"provider": item["ident"], "items": [{"directory": str(item["workspace"]), "native": native_id}]},
              {"directory": str(item["workspace"])}, {"action": "fork"}]
    requests = []
    for route in daemon_routes():
        method, pattern = route.split(" ", 1)
        values["id"] = item["ident"] if pattern.startswith("/api/providers/") else "none"
        for kind in INSIGHTS if "{kind}" in pattern else ("",):
            path = re.sub(r"\{(\w+)\}", lambda m: quote(kind if m[1] == "kind" else values.get(m[1], "none"), safe=""), pattern)
            if method == "GET":
                requests += [(method, p, None) for p in (path, f"{path}?{named}", f"{path}?{named}&project={quote(project, safe='')}",
                                                         f"{path}?workspace={quote(ws, safe='')}", f"{path}?provider={quote(item['ident'], safe='')}")]
            else:
                requests += [(method, p, body) for p in (path, f"{path}?{named}&project={quote(project, safe='')}") for body in bodies]
    return requests


def session_reads():
    """What the Daemon asks about a session it has no row for (sessionReads in config_trust.go)."""
    source = (REPO / "internal" / "ade" / "config_trust.go").read_text()
    table = source[source.index("var sessionReads = map[string]bool{"):]
    reads = re.findall(r'"((?:GET|PATCH|DELETE|POST) [^"]+)": +true', table[:table.index("\n}\n")])
    assert len(reads) >= 6, reads
    return reads


def probe_session_reads(probe):
    """Native answers each of sessionReads without reading the session's folder.

    Sent straight to the serve, for sessions whose folder it has not loaded
    (the second one is the one deleted). The control: a compaction of a
    session does read the folder, and its config then runs.
    """
    ident, folder = probe["ident"], str(probe["workspace"])
    session_path = "/api/session/" + quote(probe["key"].split("~", 1)[1], safe="")
    spare_path = "/api/session/" + quote(probe["spare"].split("~", 1)[1], safe="")
    assert folder not in loaded(ident), f"{probe['version']}: the probe folder is loaded before it is asked about"
    asked = [("GET", "/api/session?" + urlencode({"directory": folder, "limit": 100}), None)]
    for read in session_reads():
        method, pattern = read.split(" ", 1)
        path = pattern.replace("/api/session/{id}", spare_path if method == "DELETE" else session_path)
        path = path.replace("{id}", quote(probe["key"].split("~", 1)[1], safe="")).replace("{message}", quote(probe["message"], safe=""))
        asked.append((method, path, {"title": "probe"} if method == "PATCH" else {} if method == "POST" else None))
    for method, path, body in asked:
        status, data = native(ident, method, path, body)
        assert status < 500, (probe["version"], method, path, status, data[:200])
        if path.endswith("/" + probe["message"]):
            assert status == 200 and probe["message"] in data.decode(), (probe["version"], path, status, data[:200])
        time.sleep(1)
        assert folder not in loaded(ident), f"{probe['version']}: {method} {path} loaded the session's folder"
    nothing_ran([probe], 4, f"after the {len(asked)} requests the Daemon may send about a session it has no row for")
    # Not the pending permissions: the older pins read the folder for them,
    # 2.6.7 answers them without. A compaction reads it on every pin.
    native(ident, "POST", session_path + "/compact", {})
    wait_until(lambda: folder in loaded(ident) and ran(probe), timeout=30,
               message=f"{probe['version']}: a compaction of the session did not read its folder: the probe shows nothing")
    return len(asked)


def held_sessions(cases):
    """Sessions that already exist in a Project without the answer.

    A Provider that skips project config is not held back, so it has
    sessions there; it is then switched to read project config. (A Project
    registered while an older release ran comes back the same way.) What a
    screen then asks about such a session and its workspace reaches the
    Provider by session ID or with the directory in the request, not through
    a Provider scoped to the workspace.
    """
    for case in cases:
        reads_project_config(case, False)
    held, probes = [], []
    for case in cases:
        for label, into in (("held-" + case["version"], held), ("probe-" + case["version"], probes)):
            workspace = repository(label)
            project = api("/api/projects", {"directory": str(workspace)})
            assert project["configTrusted"] is False, project
            item = {"version": label, "ident": case["ident"], "workspace": workspace, "project": project}
            item["key"] = api("/api/sessions", session(item))["key"]
            if into is probes:
                item["spare"] = api("/api/sessions", session(item))["key"]
                _, added = J.turn(item["key"], journey_model.prompt("plain", label))
                item["message"] = next(m["id"] for m in added if m["role"] == "assistant")
            into.append(item)
    nothing_ran(held + probes, 6, "though its Provider skips project config")
    for case in cases:
        reads_project_config(case, True)
    for probe in probes:
        asked = probe_session_reads(probe)
    print(f"config trust: the {asked} requests the Daemon may send about a session it has no row for, sent straight to each "
          "Provider for a session whose folder it had not loaded: none loaded the folder; a compaction of it did (control)",
          flush=True)
    for item in held:
        requests = route_requests(item)
        for method, path, body in requests:
            try:
                daemon_request(path, body, method=method, timeout=4)
            except (OSError, http.client.HTTPException):
                pass  # an event stream stays open
        nothing_ran([item], 8, f"after the Daemon's {len(requests)} requests about its session and workspace")
        status, code, sentence = refused(f"/api/sessions/{quote(item['key'], safe='')}/prompt",
                                         {"text": "hello", "requestID": secrets.token_hex(16)})
        assert (status, code) == (409, "project-untrusted"), (status, code, sentence)
        # The reads that would ask the Provider say why they did not.
        key = quote(item["key"], safe="")
        for path in (f"/api/sessions/{key}/extensions", f"/api/sessions/{key}/messages", f"/api/sessions/{key}/context-usage",
                     f"/api/providers/{quote(item['ident'], safe='')}/skills/none?workspace={item['project']['workspaces'][0]['id']}"):
            status, code, sentence = refused(path, None, method="GET")
            assert (status, code) == (409, "project-untrusted"), (path, status, code, sentence)
        # An import names its own pair of session and folder, and the
        # session is asked for by its ID on a Provider scoped to that folder.
        # The Daemon has a row for this one and refuses before it asks.
        paired = ROOT / "workspaces" / f"paired-{item['version']}"
        paired.mkdir()
        assert api("/api/projects", {"directory": str(paired), "trust": True})["configTrusted"] is True
        epoch = api("/api/import?provider=" + quote(item["ident"], safe=""))["epoch"]
        status, code, sentence = refused("/api/import", {
            "provider": item["ident"], "epoch": epoch,
            "items": [{"native": item["key"].split("~", 1)[1], "directory": str(paired)}]})
        assert (status, code) == (409, "project-untrusted"), (status, code, sentence)
        nothing_ran([item], 8, "after an import that paired its session with a folder that has the answer")
    nothing_ran(held, REFRESH_CYCLE, "with a session in it, through a full refresh cycle")
    print("config trust: sessions made while their Provider skipped project config, then the Provider reads it: "
          f"every route of the Daemon with each method ({len(requests)} requests) for the session and its workspace, a prompt, "
          "an import pairing the session with a trusted folder, a full refresh cycle: nothing ran", flush=True)
    return held


def nested_import(cases):
    """Accepting an imported folder never accepts an unanswered parent."""
    for case in cases:
        label = "outer-" + case["version"]
        outer = repository(label)
        # Exercise a plain parent with a repository-style config.
        shutil.rmtree(outer / ".git")
        project = api("/api/projects", {"directory": str(outer)})
        assert project["configTrusted"] is False, project
        inner = outer / "inner"
        inner.mkdir()
        status, body = native(case["ident"], "POST", "/api/session", {
            "title": "Imported", "agent": "build", "model": {"id": "local", "providerID": "fixture"},
            "location": {"directory": str(inner)}})
        assert status == 200, (status, body[:300])
        native_id = json.loads(body)["data"]["id"]
        epoch = api("/api/import?provider=" + quote(case["ident"], safe=""))["epoch"]
        item = {"native": native_id, "directory": str(inner)}
        choice = {"provider": case["ident"], "epoch": epoch, "trust": True}
        # An invalid second pick must still leave no registration or loaded config.
        status, _, sentence = refused("/api/import", {**choice, "items": [item, {"directory": str(outer / "missing")}]})
        assert status == 409, (status, sentence)
        assert not any(p["directory"] == str(inner) for p in J.state()["projects"])
        held = loaded(case["ident"])
        assert str(inner) not in held and str(outer) not in held, held
        imported = api("/api/import", {**choice, "items": [item]})
        child, = imported["projects"]
        key, = imported["sessions"]
        assert child["directory"] == str(inner) and child["id"] != project["id"] and child["configTrusted"]
        assert not next(p for p in J.state()["projects"] if p["id"] == project["id"])["configTrusted"]
        status, code, sentence = refused(f"/api/sessions/{quote(key, safe='')}/messages", None, method="GET")
        assert (status, code) == (409, "project-untrusted"), (status, code, sentence)
        nothing_ran([{"version": label}], 8, "after importing a session below an unanswered parent")
        held = loaded(case["ident"])
        assert str(inner) not in held and str(outer) not in held, held
        # Unregistration must wait as well: Native cannot yet report activity.
        status, body = daemon_request(f"/api/projects/{child['id']}", method="DELETE")
        assert status == 409 and project["name"] in body.decode(), (status, body)
        api(f"/api/projects/{project['id']}", {"configTrusted": True}, method="PATCH")
        for registered in (child, project):
            status, body = daemon_request(f"/api/projects/{registered['id']}", method="DELETE")
            assert 200 <= status < 300, (status, body)
    print("config trust: nested imports load neither folder until the parent is accepted", flush=True)


def run_commands(case, key):
    """The control for the commands: invoked through the Daemon, each runs what its template names."""
    path = "/api/sessions/" + quote(key, safe="")
    ws = case["project"]["workspaces"][0]["id"]
    wait_until(lambda: set(COMMANDS) <= {c["id"] for c in api(path + "/native-choices")["command"]}, timeout=30,
               message=f"{case['version']}: the repository's commands are not offered")
    for name, made in COMMANDS.items():
        known = J.run_ids(key)
        body = {"project": case["project"]["id"], "workspace": ws, "epoch": J.provider_row(case["ident"])["epoch"],
                "generation": api("/api/state")["epoch"], "text": "go", "requestID": secrets.token_hex(16),
                "native": {"references": [{"kind": "command", "value": name, "workspace": ws}]}}
        assert api(path + "/prompt", body)["status"] == "accepted"
        wait_until(lambda: marker(case["version"], made).exists(), timeout=60,
                   message=f"{case['version']}: the command {name} did not run its template")
        # The template runs before the turn does: the next command waits
        # for this one's run to end.
        J.wait_run_end(key, known, timeout=60)


def session(case):
    return {"provider": case["ident"], "project": case["project"]["id"], "workspace": case["project"]["workspaces"][0]["id"],
            "model": "fixture/local", "agent": "build", "title": f"Trust {case['version']}"}


def project_row(case):
    return next(p for p in J.state()["projects"] if p["id"] == case["project"]["id"])


def main():
    if not ISOLATED:
        raise SystemExit("Run in a fresh isolated instance: EZ_CODE_INSTANCE_ROOT=$(mktemp -d)")
    registered = {row["id"] for row in json.loads((ROOT / "providers.json").read_text())}
    assert registered == set(MANAGED.values()), f"the check starts from the managed Providers of the pinned versions: {registered}"
    assert os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") is None, "run without the test model control"
    binaries = [Path(b).resolve(strict=True) for b in sys.argv[1:]]
    if not binaries:
        raise SystemExit("usage: config-trust-test.py <opencode binary> [<opencode binary> ...]")
    os.umask(0o077)
    started = time.monotonic()
    MARKERS.mkdir()
    with journey_model.JourneyModel() as model:
        cases = []
        for binary in binaries:
            version = J.binary_version(binary)
            ident = register_provider(binary, version, model)
            workspace = repository(version)
            model.serve(ident, workspace)
            cases.append({"version": version, "ident": ident, "workspace": workspace})
        failed = True
        try:
            subprocess.run([SCRIPTS / "dev", "start"], check=True, stdout=subprocess.DEVNULL)
            assert "project-trust-v1" in api("/ipc")["features"]
            managed = [MANAGED[case["version"]] for case in cases]
            for ident in managed:
                row = wait_until(lambda: (p := J.provider_row(ident)) and p["lifecycle"] == "running" and all(p["health"].values()) and p,
                                 timeout=120, message=f"{ident} did not start")
                assert row["enableProjectConfig"] is True, f"{ident} does not read project config"
            for case in cases:
                row = J.ready(case["ident"], "fixture/local")
                assert row["enableProjectConfig"] is True, f"{case['ident']} does not read project config: the check would show nothing"
                wait_until(lambda: marker(case["version"], "owned").exists(), timeout=30,
                           message=f"{case['version']}: the control marker of the Provider's own config did not appear")

            # Registered by a client that does not send the answer.
            for case in cases:
                case["project"] = api("/api/projects", {"directory": str(case["workspace"])})
                assert case["project"]["configTrusted"] is False, case["project"]
            nothing_ran(cases, REFRESH_CYCLE, "after registration, through a full refresh cycle")
            for case in cases:
                status, code, sentence = refused("/api/sessions", session(case))
                assert (status, code) == (409, "project-untrusted") and "신뢰" in sentence, (status, code, sentence)
                # Nothing of it is at the Provider, so it does not hold an update back.
                ready = api("/ipc/update-readiness")
                assert ready["ready"], ready
                # What the Daemon does itself still works there: the file tree and Git.
                ws = quote(case["project"]["workspaces"][0]["id"], safe="")
                status, body = daemon_request(f"/api/workspaces/{ws}/tree")
                assert status == 200 and b"README.md" in body, (status, body[:200])
                status, body = daemon_request(f"/api/workspaces/{ws}/git")
                assert status == 200, (status, body[:200])
                # A screen that asks the Provider about the workspace gets no answer from it.
                ident = quote(case["ident"], safe="")
                daemon_request(f"/api/workspaces/{ws}/extensions?provider={ident}")
                daemon_request(f"/api/providers/{ident}/skills/none?workspace={ws}")
            nothing_ran(cases, 6, "after its extensions and a skill were asked for")
            print("config trust: registered without the answer, refreshed for a full cycle, session refused, extensions and a skill asked for: "
                  "nothing ran; the file tree and Git answered", flush=True)
            nested_import(cases)

            # A Provider that is started again, and a Daemon that is.
            for case in cases:
                # No confirmation: nothing of the untrusted Project counts as affected work.
                restart(case)
            nothing_ran(cases, 12, "after its Provider was started again")
            old_daemon = api("/ipc")["pid"]
            subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
            subprocess.run([SCRIPTS / "dev", "start"], check=True, stdout=subprocess.DEVNULL)
            assert api("/ipc")["pid"] != old_daemon
            for case in cases:
                J.ready(case["ident"], "fixture/local")
                assert project_row(case)["configTrusted"] is False, "the Project came back trusted"
            nothing_ran(cases, REFRESH_CYCLE, "after the Daemon was started again, through a full refresh cycle")
            print("config trust: Provider restart and Daemon restart: nothing ran", flush=True)

            held = held_sessions(cases)
            unanswered = browser(held[0])

            # A home or system folder is not registered without a second word,
            # and this one is never given it.
            status, code, sentence = refused("/api/projects", {"directory": "/tmp", "trust": True})
            assert (status, code) == (409, "project-path-wide"), (status, code, sentence)
            assert not any(p["directory"] == "/tmp" for p in J.state()["projects"])

            # An untrusted Project can be left.
            spare = ROOT / "workspaces" / "spare"
            spare.mkdir()
            left = api("/api/projects", {"directory": str(spare)})
            status, body = daemon_request(f"/api/projects/{left['id']}", method="DELETE")
            assert 200 <= status < 300, (status, body)

            # The control: accepted, the same repositories run what they hold.
            for case in cases:
                accepted = api(f"/api/projects/{case['project']['id']}", {"configTrusted": True}, method="PATCH")
                assert accepted["configTrusted"] is True, accepted
                status, _, sentence = refused(f"/api/projects/{case['project']['id']}", {"configTrusted": False}, method="PATCH")
                assert status == 400, (status, sentence)
            for case in cases:
                wait_until(lambda: ran(case) == sorted(MECHANISMS), timeout=REFRESH_CYCLE + 30,
                           message=f"{case['version']}: accepted, only {ran(case)} of {sorted(MECHANISMS)} ran: "
                                   "the fixture does not show what the refusal held back")
                created = api("/api/sessions", session(case))
                assert created["key"].startswith(case["ident"] + "~"), created
                run_commands(case, created["key"])
                if tuple(int(part) for part in case["version"].split(".")[:2]) >= (2, 5):
                    wait_until(lambda: marker(case["version"], IDENTITY).exists(), timeout=30,
                               message=f"{case['version']}: the identity named by the remote MCP server did not run")
                assert not any(marker(case["version"], name).exists() for name in NEVER), \
                    f"{case['version']}: {[n for n in NEVER if marker(case['version'], n).exists()]} ran, which no pinned binary ran before"
            # Registered before the browser opened it and never answered: a
            # full cycle has passed since, next to repositories that ran.
            assert not anything_ran(unanswered), f"the unanswered repository ran {anything_ran(unanswered)}"
            # (The first was answered in the browser.)
            for item in held[1:]:
                assert not anything_ran(item), f"{item['version']}: the repository of the older session ran {anything_ran(item)}"
            assert project_row(unanswered)["configTrusted"] is False
            print("config trust: accepted, every mechanism of the same repositories ran (control): the load, both commands "
                  "through the Daemon, the identity on 2.5.1; the LSP server and .opencode/tool(s) did not", flush=True)

            # Here only the managed Providers
            # read project config, and each holds the repositories that ran.
            # One more repository stays trusted: it shows what a reload runs.
            stays = {"version": "stays", "workspace": repository("stays")}
            # As the web registers it: one answer for both kinds of settings.
            stays["project"] = api("/api/projects", {"directory": str(stays["workspace"]), "trust": True, "trustClaude": True})
            assert stays["project"]["configTrusted"] and stays["project"]["configTrustClaude"], stays["project"]
            wait_until(lambda: ran(stays) == sorted(MECHANISMS), timeout=REFRESH_CYCLE + 30,
                       message=f"the repository that stays trusted ran only {ran(stays)}")
            for case in cases:
                reads_project_config(case, False)

            # Withdraw the answer independently. The same registration must
            # remain usable, with no settings held on any managed Provider.
            for ident in managed:
                wait_until(lambda: str(stays["workspace"]) in loaded(ident), timeout=REFRESH_CYCLE + 30,
                           message=f"{ident} does not hold the control workspace")
            wait_update_ready(60, "not idle before withdrawing trust")
            trust_path = f"/api/projects/{stays['project']['id']}"
            withdrawn = api(trust_path + "/config-trust/repository", method="DELETE")
            assert not withdrawn["configTrusted"] and not project_row(stays)["configTrusted"]
            assert withdrawn["configTrustClaude"], "the answer about Claude Code went with the other one"
            assert withdrawn["workspaces"][0]["id"] == stays["project"]["workspaces"][0]["id"]
            for ident in managed:
                assert str(stays["workspace"]) not in loaded(ident), f"{ident} retained a withdrawn location"
            for name in EVERY:
                marker("stays", name).unlink(missing_ok=True)
            nothing_ran([stays], 5, "after withdrawal without unregistering")
            assert api(trust_path, {"configTrusted": True}, method="PATCH")["configTrusted"]
            wait_until(lambda: ran(stays) == sorted(MECHANISMS), timeout=REFRESH_CYCLE + 30,
                       message=f"after granting trust again only {ran(stays)} ran")
            print("config trust: withdrawal unloaded the settings on all managed Providers and retained the Workspace", flush=True)
            for case in cases:
                for ident in managed:
                    wait_until(lambda: str(case["workspace"]) in loaded(ident), timeout=REFRESH_CYCLE + 30,
                               message=f"{ident} does not hold {case['workspace'].name}: leaving it would show nothing")
                wait_update_ready(60, f"{case['version']}: not idle before its Project is left")
                status, body = daemon_request(f"/api/projects/{case['project']['id']}", method="DELETE")
                assert 200 <= status < 300, (status, body)
                for ident in managed:
                    assert str(case["workspace"]) not in loaded(ident), f"{ident} still holds {case['workspace'].name} after it was left"
            # What leaving asked of the Providers has settled before the
            # markers are cleared.
            time.sleep(4)
            for case in cases:
                for name in EVERY:
                    marker(case["version"], name).unlink(missing_ok=True)
                # Asked to drop a folder it no longer holds, a serve reads
                # nothing: two such requests at once do no harm.
                for ident in managed:
                    status, body = native(ident, "DELETE", "/api/debug/location?" + urlencode({"location[directory]": str(case["workspace"])}))
                    assert status == 204 and str(case["workspace"]) not in loaded(ident), (ident, status, body[:200])
                case["project"] = api("/api/projects", {"directory": str(case["workspace"])})
                assert case["project"]["configTrusted"] is False, case["project"]
            for ident in managed:
                for name in MECHANISMS:
                    marker("stays", name).unlink(missing_ok=True)
                save_skill(ident)
                # The reload ran the config of the folder that is still held:
                # a left one would have run the same way.
                wait_until(lambda: ran(stays) == sorted(MECHANISMS), timeout=30,
                           message=f"{ident}: the reload ran only {ran(stays)} of the repository it holds: "
                                   "the fixture does not show what dropping a folder holds back")
                nothing_ran(cases, 6, f"after it was left, registered again unanswered and {ident} was reloaded")
            nothing_ran(cases, REFRESH_CYCLE, "after it was left and registered again unanswered, through a full refresh cycle")
            print("config trust: left, the managed Providers dropped the folder; registered again without the answer, "
                  "a skill saved and each Provider reloaded: the repository that stays trusted ran again, the left ones did not",
                  flush=True)
            failed = False
        finally:
            if failed and (ROOT / "daemon.log").exists():
                print("daemon.log (last lines):", flush=True)
                for line in (ROOT / "daemon.log").read_text(errors="replace").splitlines()[-25:]:
                    print("  " + line[:400], flush=True)
            subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
    print(f"config trust: {', '.join(case['version'] for case in cases)} passed in {time.monotonic() - started:.0f}s", flush=True)


if __name__ == "__main__":
    main()
