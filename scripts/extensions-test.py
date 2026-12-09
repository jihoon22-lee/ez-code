#!/usr/bin/env python3
"""Manage MCP servers and skills on both pinned V2 servers without restarting them."""

import hashlib
import json
import secrets
import sys
import tempfile
import time
from pathlib import Path
from urllib.parse import quote

from instance import ISOLATED, ROOT, daemon_json as api, daemon_request, wait_until

SCRIPTS = Path(__file__).resolve().parent
FIXTURE = SCRIPTS / "mcp-fixture-server.py"
SECRET = "fixture-secret-" + secrets.token_hex(8)


def request(method, path, body=None):
    status, data = daemon_request(path, body, method=method, timeout=60)
    text = data.decode()
    assert SECRET not in text, f"secret leaked by {method} {path}"
    return status, (json.loads(text) if text and text[0] in "[{" else text)


def ok(method, path, body=None):
    status, data = request(method, path, body)
    assert 200 <= status < 300, (method, path, status, data)
    return data


def provider(ident):
    return next(p for p in api("/api/state")["providers"] if p["id"] == ident)


def extensions(workspace, ident):
    status, data = request("GET", f"/api/workspaces/{workspace}/extensions?provider={quote(ident)}")
    assert status == 200, data
    return data


def server(workspace, ident, name):
    return next((m for m in extensions(workspace, ident)["mcp"] if m["name"] == name), None)


def wait_status(workspace, ident, name, status):
    return wait_until(
        lambda: (lambda m: m if m and m.get("status") == status else None)(server(workspace, ident, name)),
        timeout=25,
        message=f"{ident}: {name} did not become {status}",
    )


def restart(ident):
    current = provider(ident)
    body = {"epoch": current["epoch"], "confirmation": ""}
    status, data = request("POST", f"/api/providers/{ident}/restart", body)
    if status == 409 and isinstance(data, dict) and data.get("confirmation"):
        body["confirmation"] = data["confirmation"]
        status, data = request("POST", f"/api/providers/{ident}/restart", body)
    assert status == 200, (status, data)
    wait_until(lambda: provider(ident)["lifecycle"] == "running", timeout=60)


def session_flow(item, project, workspace):
    session = api(
        "/api/sessions",
        {
            "provider": item["id"],
            "project": project["id"],
            "workspace": workspace,
            "title": "Extension reload",
            "model": "demo/demo",
            "agent": "build",
        },
    )
    path = "/api/sessions/" + quote(session["key"], safe="")
    state = api("/api/state")
    owner = dict(project=project["id"], workspace=workspace, epoch=provider(item["id"])["epoch"], generation=state["epoch"])
    return path, owner


def check_provider(item):
    ident, version = item["id"], item["version"]
    (ROOT / "test-workspaces").mkdir(exist_ok=True)
    directory = Path(tempfile.mkdtemp(prefix=f"extensions-{version}-", dir=ROOT / "test-workspaces"))
    project = api("/api/projects", {"directory": str(directory)})
    workspace = project["workspaces"][0]["id"]
    managed = ROOT / "profiles" / ident / "config" / "opencode" / "opencode.json"

    # Native learns a new workspace location asynchronously.
    view = wait_until(lambda: (lambda v: v if not v["incomplete"] else None)(extensions(workspace, ident)), timeout=20)
    assert view["online"] and view["management"]["editable"], view["management"]
    assert view["plugins"], "plugins come from /api/plugin"
    assert any(s["origin"] == "builtin" and s["source"] for s in view["skills"]), view["skills"]

    # Add a local server: live without restarting the serve.
    pid = provider(ident)["pid"]
    definition = {
        "type": "local",
        "command": [sys.executable, "-I", str(FIXTURE)],
        "environment": {"FIXTURE_TOKEN": SECRET},
        "create": True,
    }
    added = ok("PUT", f"/api/providers/{ident}/mcp/fixture", definition)
    assert added["apply"]["state"] == "live", added
    assert added["definition"]["environment"] == ["FIXTURE_TOKEN"], added
    connected = wait_status(workspace, ident, "fixture", "connected")
    assert connected["origin"] == "managed" and connected["editable"] and connected["type"] == "local", connected
    assert provider(ident)["pid"] == pid, "adding a server must not restart the provider"
    # The profile is shared, so another loaded workspace gets the server too.
    other = next(w["id"] for p in api("/api/state")["projects"] for w in p["workspaces"] if w["id"] != workspace)
    wait_status(other, ident, "fixture", "connected")
    stored = json.loads(managed.read_text())["mcp"]["servers"]["fixture"]
    assert stored["environment"]["FIXTURE_TOKEN"] == SECRET and "enabled" not in stored, stored
    assert managed.stat().st_mode & 0o777 == 0o600

    # The Daemon lists tools itself (Native has no tool-list endpoint).
    tools = ok("POST", f"/api/providers/{ident}/mcp/fixture/tools", {})
    names = [t["name"] for t in tools["tools"]]
    assert names == ["fixture_echo", "fixture_add", "fixture_environment"], names
    assert "token present" in tools["tools"][2]["description"], "configured environment reaches the server"
    assert tools["serverInfo"]["name"] == "ez-fixture" and not tools["cached"], tools
    assert ok("POST", f"/api/providers/{ident}/mcp/fixture/tools", {})["cached"]

    # Toggle through the real file Native reads.
    ok("PATCH", f"/api/providers/{ident}/mcp/fixture", {"enabled": False})
    wait_status(workspace, ident, "fixture", "disabled")
    assert json.loads(managed.read_text())["mcp"]["servers"]["fixture"]["disabled"] is True
    ok("PATCH", f"/api/providers/{ident}/mcp/fixture", {"enabled": True})
    wait_status(workspace, ident, "fixture", "connected")

    # Persistence: an enabled server survives a provider restart.
    restart(ident)
    wait_status(workspace, ident, "fixture", "connected")

    # Connection test of an unsaved definition, then removal.
    tested = ok(
        "POST",
        f"/api/providers/{ident}/extensions/mcp-test",
        {"name": "draft", "definition": {"type": "local", "command": [sys.executable, "-I", str(FIXTURE)]}},
    )
    assert len(tested["tools"]) == 3, tested
    status, failed = request(
        "POST",
        f"/api/providers/{ident}/extensions/mcp-test",
        {"name": "broken", "definition": {"type": "local", "command": ["/nonexistent/mcp"], "environment": {"KEY": SECRET}}},
    )
    assert status == 502 and "시작할 수 없습니다" in failed, (status, failed)
    removed = ok("DELETE", f"/api/providers/{ident}/mcp/fixture")
    assert removed["apply"]["state"] == "live", removed
    wait_until(lambda: server(workspace, ident, "fixture") is None, timeout=20, message="removed server still listed")

    # A slow-starting server (npx/uvx download) is reported as starting, not failed.
    started = time.monotonic()
    slow = ok(
        "PUT",
        f"/api/providers/{ident}/mcp/slow",
        {"type": "local", "command": [sys.executable, "-I", str(FIXTURE), "--delay", "14"], "create": True},
    )
    elapsed = time.monotonic() - started
    assert slow["apply"]["state"] == "live" and "시작 중" in slow["apply"].get("message", ""), slow
    assert elapsed < 13, f"apply waited {elapsed:.1f}s for a slow server"
    wait_status(workspace, ident, "slow", "connected")
    ok("DELETE", f"/api/providers/{ident}/mcp/slow")
    wait_until(lambda: server(workspace, ident, "slow") is None, timeout=20, message="slow server still listed")

    # Skills: write, list, view, remove.
    skill = "ez-fixture-skill"
    saved = ok(
        "PUT",
        f"/api/providers/{ident}/skills/{skill}",
        {"description": "Fixture skill for the extensions suite", "content": "# Fixture\n\nFollow the steps.", "create": True},
    )
    assert saved["apply"]["state"] == "live", saved
    listed = wait_until(
        lambda: next((s for s in extensions(workspace, ident)["skills"] if s.get("id") == skill), None),
        timeout=15,
        message="new skill is not listed",
    )
    assert listed["origin"] == "managed" and listed["editable"], listed
    detail = ok("GET", f"/api/providers/{ident}/skills/{skill}")
    assert "Follow the steps." in detail["content"], detail
    builtin = next(s for s in extensions(workspace, ident)["skills"] if s["origin"] == "builtin")
    status, _ = request("DELETE", f"/api/providers/{ident}/skills/{builtin['id']}")
    assert status == 404, "built-in skills cannot be removed"

    # Reload while a run is held: the run, the event stream and queued work survive.
    path, owner = session_flow(item, project, workspace)
    api("/ipc/test-model/hold", method="POST")
    try:
        api(path + "/prompt", dict(**owner, text="held during reload", requestID=secrets.token_hex(16)))
        wait_until(
            lambda: any(v["kind"] == "run" and v["status"] == "running" for v in api(path + "/execution")["items"]),
            timeout=30,
        )
        queued = secrets.token_hex(16)
        api(
            path + "/queue",
            dict(id=queued, project=owner["project"], workspace=owner["workspace"], epoch=owner["epoch"],
                 generation=owner["generation"], text="queued during reload", action="add", revision=0),
        )
        removed = ok("DELETE", f"/api/providers/{ident}/skills/{skill}")
        assert removed["apply"]["state"] == "live", "a running session alone does not defer the reload"
        assert any(v["kind"] == "run" and v["status"] == "running" for v in api(path + "/execution")["items"])
        assert [q["id"] for q in api(path + "/queue")] == [queued]
    finally:
        api("/ipc/test-model/release", method="POST")
    wait_until(
        lambda: [m["text"] for m in api(path)["messages"] if m.get("role") == "user"] == ["held during reload", "queued during reload"]
        and api(path)["session"]["status"] in ("idle", "succeeded")
        and not api(path + "/queue"),
        timeout=60,
        message="held run or queued prompt did not complete after reload",
    )
    assert sum(1 for m in api(path)["messages"] if m.get("role") == "assistant") >= 2
    assert provider(ident)["health"]["stream"], "event stream must survive reload"
    assert all(s.get("id") != skill for s in extensions(workspace, ident)["skills"])
    assert provider(ident)["pid"] != pid  # the explicit restart above, not a reload
    print(version, "MCP add/tools/toggle/restart/remove, skill add/view/remove and reload during a held run verified")


def check_external():
    binary = ROOT / "runtimes" / "opencode-v2.4.3" / "opencode"
    owned = ROOT / "user-opencode.json"
    owned.write_text('{"mcp":{"servers":{"mine":{"type":"local","command":["true"]}}}}\n')
    before = hashlib.sha256(owned.read_bytes()).hexdigest()
    api(
        "/api/providers",
        {
            "id": "external-readonly",
            "name": "User OpenCode",
            "version": "2.4.3",
            "executable": str(binary.resolve()),
            "nativeConfig": str(owned),
            "management": "external",
            "startupPolicy": "manual",
        },
    )
    project = api("/api/state")["projects"][0]
    view = extensions(project["workspaces"][0]["id"], "external-readonly")
    assert not view["management"]["editable"] and view["management"]["reason"], view
    for method, path, body in (
        ("PUT", "/mcp/mine", {"type": "local", "command": ["false"]}),
        ("PATCH", "/mcp/mine", {"enabled": False}),
        ("DELETE", "/mcp/mine", None),
        ("PUT", "/skills/user-skill", {"description": "d", "content": "b"}),
    ):
        status, _ = request(method, "/api/providers/external-readonly" + path, body)
        assert status == 403, (method, path, status)
    assert hashlib.sha256(owned.read_bytes()).hexdigest() == before, "external config changed"
    print("external provider is read-only and its config is untouched")


def main():
    assert ISOLATED
    wait_until(
        lambda: all(p["lifecycle"] == "running" and p["health"]["api"] for p in api("/api/state")["providers"]),
        timeout=90,
        message="providers did not start",
    )
    providers = sorted(api("/api/state")["providers"], key=lambda p: p["version"])
    assert [p["version"] for p in providers] == ["2.2.5", "2.4.3"], providers
    for item in providers:
        check_provider(item)
    check_external()
    log = (ROOT / "daemon.log").read_text(errors="replace") if (ROOT / "daemon.log").exists() else ""
    assert SECRET not in log, "secret written to the daemon log"


if __name__ == "__main__":
    main()
