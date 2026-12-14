#!/usr/bin/env python3
"""Verify the pinned Native servers enforce the session permission rules.

Without arguments it runs on the instance's managed Providers. Given the
pinned binaries, it registers each one the way an operator does (--external)
with a config of the operator's own that allows every tool, and runs the same
checks: read-only review must not depend on ez-code owning the profile.
"""

import json
import os
import subprocess
import sys
import threading
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

from instance import ISOLATED, ROOT, accepted, check_native_event_types, daemon_json as api, daemon_request, wait_until

CONTROL = Path(__file__).with_name("dev")
if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
    raise SystemExit("Private model fixture required")


class Model(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        key = self.path.split("/")[1]
        messages = body["messages"]
        content = json.dumps(messages)
        ordinary = "ordinary-write-control" in content
        target = "control.txt" if ordinary else "draft.txt"
        calls = self.server.observed.setdefault((key, ordinary), [])
        calls.append(
            (
                {t["function"]["name"] for t in body.get("tools", [])},
                "review-only-marker" in content,
            )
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
        if len(calls) == 1:
            send(
                {
                    "tool_calls": [
                        {
                            "index": 0,
                            "id": "call_review_probe",
                            "type": "function",
                            "function": {
                                "name": "shell",
                                "arguments": json.dumps(
                                    {"command": "printf fixture-change > " + target}
                                ),
                            },
                        }
                    ]
                }
            )
            send({}, "tool_calls")
        else:
            send({"content": "Review fixture completed."})
            send({}, "stop")
        self.wfile.write(b"data: [DONE]\n\n")


EXTERNAL = [Path(arg).resolve(strict=True) for arg in sys.argv[1:]]
EXPECTED = 0


def native_config(port, ident, permissions):
    return {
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


def configure(port):
    global EXPECTED
    path = ROOT / "providers.json"
    if EXTERNAL:
        # An operator's registration: their binary, their config file, and a
        # rule that allows every tool on every resource.
        assert not path.exists(), "external mode starts from a root without providers.json"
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
                 "--executable", binary, "--native-version", version, "--protocol", "v2", "--config", config],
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
        body = {
            "project": project["id"],
            "workspace": project["workspaces"][0]["id"],
            "provider": p["id"],
            "model": "fixture/local",
            "agent": "build",
            "title": "Review fixture",
        }
        normal = api("/api/sessions", body)["key"]
        route = "/api/sessions/" + normal
        api(
            route + "/prompt",
            {"text": "ordinary-write-control", "requestID": uuid.uuid4().hex},
        )
        wait_until(
            lambda: (
                (directory / "control.txt").exists()
                and (directory / "control.txt").read_text() == "fixture-change"
            ),
            timeout=30,
        )
        assert "shell" in server.observed[(p["id"], True)][0][0]
        review = api("/api/sessions", {**body, "reviewSource": normal})["key"]
        route = "/api/sessions/" + review
        assert api(route)["session"]["readOnlyReview"]
        api(
            route + "/prompt",
            {"text": "review the diff", "requestID": uuid.uuid4().hex},
        )
        wait_until(
            lambda: len(server.observed.get((p["id"], False), [])) >= 1, timeout=30
        )
        wait_until(
            lambda: (
                api(route)["session"]["status"] in ("succeeded", "failed", "idle")
                and any(m["role"] == "assistant" for m in api(route)["messages"])
            ),
            timeout=40,
        )
        tools, evidence = server.observed[(p["id"], False)][0]
        assert "shell" not in tools and evidence, (
            p["version"],
            sorted(tools),
            evidence,
        )
        assert (
            draft.read_text() == "review-only-marker"
            and git("diff", "--cached", "--name-only") == b""
        )
        reviews.append(route)
        print(
            p["version"],
            "(external, the operator's config allows every tool)" if EXTERNAL else "(managed)",
            "ordinary shell write verified; forced review write blocked, Git diff received",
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
                    "/api/sessions/" + s["key"] == route and s.get("readOnlyReview")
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
