#!/usr/bin/env python3
"""Run the managed tool in both Native providers with an isolated local model."""

import collections
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from instance import ISOLATED, ROOT, daemon_json, wait_until, identities, kill_gateway

if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
    raise SystemExit("Requires an isolated test instance")
spec = importlib.util.spec_from_file_location(
    "fixture", Path(__file__).with_name("attention-test.py")
)
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)
PROVIDERS = fixture.fixture_providers()
records = collections.defaultdict(list)
gate = threading.Lock()
document = {
    "kind": "form",
    "title": "Pick a color",
    "fields": [{"id": "color", "label": "Color"}, {"id":"format","label":"Format","type":"select","options":["summary","full"]},{"id":"priority","label":"Priority","type":"radio","options":["normal","urgent"]},{"id":"reviewed","label":"Reviewed","type":"checkbox"}],
    "fallback": "Please select the color in the local app.",
}


class Model(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        protocol = self.path.split("/")[1]
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        scene = next(
            name
            for name in ("form", "review", "table", "panel", "cancel")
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
        if first and "ez_surface" in tools:
            args = {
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
                    {"kind":"series","label":"Build stages","unit":"ms","series":[
                        {"label":"Compile","points":[{"label":"Before","value":22},{"label":"After","value":15}]},
                        {"label":"Test","points":[{"label":"Before","value":12},{"label":"After","value":9}]}]},
                    {"kind":"checklist","label":"Checks","items":[{"label":"Compiled","done":True}]},
                    {"kind":"file","label":"Evidence file","path":"surface-evidence.txt"}]},
                "table": {
                    "kind": "table",
                    "title": "Fixture table",
                    "columns": ["Evidence"],
                    "rows": [["A local marker."]],
                    "fallback": "A local marker.",
                },
            }[scene]
            delta = {
                "tool_calls": [
                    {
                        "index": 0,
                        "id": f"call_{protocol}_{scene}",
                        "type": "function",
                        "function": {
                            "name": "ez_surface",
                            "arguments": json.dumps(args),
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


def main():
    with ThreadingHTTPServer(("127.0.0.1", 0), Model) as model:
        configure(model.server_port)
        thread = threading.Thread(target=model.serve_forever, daemon=True)
        thread.start()
        try:
            subprocess.run(["./scripts/dev", "start"], check=True)
            wait_until(fixture.providers_ready, timeout=80)
            keys = {p: {} for p in PROVIDERS}
            reports = {}
            for protocol in PROVIDERS:
                pr = daemon_json(
                    "/api/projects", {"directory": str(ROOT / f"attention-{protocol}")}
                )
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
            subprocess.run(["./scripts/dev", "stop-all"], check=True)
            subprocess.run(["./scripts/dev", "start"], check=True)
            wait_until(fixture.providers_ready, timeout=80)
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
            print(
                "Both Native providers published table, review, chart panel and mixed form; owning tools received one browser answer, reports survived restart."
            )
        finally:
            model.shutdown()
            thread.join()


if __name__ == "__main__":
    main()
