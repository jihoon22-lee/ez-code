#!/usr/bin/env python3
"""Drive Native permission and question requests using a loopback model fixture."""

import json
import os
import subprocess
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Lock, Thread

from instance import ISOLATED, ROOT, daemon_json, every_pin_registered, wait_until

SCRIPTS = Path(__file__).resolve().parent
def fixture_providers():
    return {
        row["id"]: row["protocol"]
        for row in json.loads((ROOT / "providers.json").read_text())
    }


MARKER = "ez attention fixture"
# An MCP server whose tool asks the user for a value. Native takes the dot out
# of its name in the tool's name, and the model calls the tool through execute.
ASK_SERVER = "ask.fixture"
ASK_TOOL = "ask_fixture.fixture_ask"
QUESTION = {
    "questions": [
        {
            "header": "Color",
            "question": "Pick a color",
            "multiple": False,
            "custom": False,
            "options": [
                {"label": "Blue", "description": "Blue choice"},
                {"label": "Red", "description": "Red choice"},
            ],
        }
    ]
}


class FixtureModel(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        protocol = self.path.split("/", 2)[1]
        if protocol not in self.server.providers or self.path != f"/{protocol}/v1/chat/completions":
            self.send_error(404)
            return
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        messages = body["messages"]
        scenario = next(
            (
                mode
                for mode in (
                    "permission-once",
                    "permission-reject",
                    "permission-always",
                    "question-answer",
                    "question-cancel",
                    "mcp-ready",
                    "mcp-input",
                )
                if any(
                    message["role"] == "user"
                    and f"{MARKER} {protocol} {mode}" in str(message["content"])
                    for message in messages
                )
            ),
            None,
        )
        if not body.get("stream") or scenario is None:
            self.send_error(400)
            return
        tools = {tool["function"]["name"] for tool in body.get("tools", [])}
        name = "read" if scenario.startswith("permission") else "execute" if scenario == "mcp-input" else "question"
        output = next(
            (
                str(message["content"])
                for message in messages
                if message["role"] == "tool"
            ),
            None,
        )
        # A server's tools are named in the system prompt once it answered.
        listed = any(ASK_TOOL.split(".")[0] in str(message["content"]) for message in messages if message["role"] == "system")
        emit_tool = output is None and name in tools and scenario != "mcp-ready"
        with self.server.observation_lock:
            sequence = self.server.sequence
            self.server.sequence += 1
            with (ROOT / "attention-model.ndjson").open("a") as log:
                log.write(
                    json.dumps(
                        {
                            "protocol": protocol,
                            "scenario": scenario,
                            "observation": "tool-call"
                            if emit_tool
                            else "tool-result"
                            if output is not None
                            else "missing-tool",
                            "blue": output is not None and "Blue" in output,
                            "red": output is not None and "Red" in output,
                            "read": output is not None
                            and "isolated attention file contents" in output,
                            "listed": listed,
                            "staging": output is not None and "staging" in output,
                        }
                    )
                    + "\n"
                )
        args = (
            {
                "filePath" if self.server.providers[protocol] == "v1" else "path": str(
                    ROOT / f"attention-{protocol}" / "fixture.txt"
                )
            }
            if name == "read"
            else {"code": f"return await tools.{ASK_TOOL}({{}});"}
            if name == "execute"
            else QUESTION
        )
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()

        def send(delta, finish=None):
            chunk = {
                "id": f"chatcmpl-attention-{sequence}",
                "object": "chat.completion.chunk",
                "created": 1,
                "model": body["model"],
                "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
            }
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())

        send({"role": "assistant"})
        if emit_tool:
            send(
                {
                    "tool_calls": [
                        {
                            "index": 0,
                            "id": f"call_attention_{sequence}",
                            "type": "function",
                            "function": {"name": name, "arguments": json.dumps(args)},
                        }
                    ]
                }
            )
            send({}, "tool_calls")
        else:
            send({"content": "The isolated attention fixture finished."})
            send({}, "stop")
        self.wfile.write(b"data: [DONE]\n\n")


def configure(port, *, route_by_protocol=False, every_pin=True, variants=()):
    """Points every registered Provider at the fixture model, which has the
    variants named (reasoning efforts).

    A suite runs on every pinned version. The performance runs measure a
    fixed pair (native-soak.py) and say so with every_pin=False.
    """
    registrations = ROOT / "providers.json"
    providers = json.loads(registrations.read_text())
    if every_pin:
        assert len(providers) == len(every_pin_registered())
    for provider in providers:
        protocol = provider["protocol"] if route_by_protocol else provider["id"]
        base = f"http://127.0.0.1:{port}/{protocol}/v1"
        workspace = ROOT / f"attention-{protocol}"
        workspace.mkdir()
        (workspace / "fixture.txt").write_text("isolated attention file contents\n")
        if provider["protocol"] == "v1":
            config = {
                "model": "fixture/local",
                "small_model": "fixture/local",
                "autoupdate": False,
                "enabled_providers": ["fixture"],
                "lsp": False,
                "formatter": False,
                "permission": {"*": "deny", "question": "allow", "read": "ask"},
                "provider": {
                    "fixture": {
                        "name": "Attention fixture",
                        "npm": "@ai-sdk/openai-compatible",
                        "options": {"baseURL": base, "apiKey": "local-fixture"},
                        "models": {
                            "local": {
                                "name": "Local fixture",
                                "limit": {"context": 100000, "output": 4096},
                            }
                        },
                    }
                },
            }
        else:
            config = {
                "model": "fixture/local",
                "update": "disable",
                "share": "disabled",
                "automations": False,
                "permissions": [
                    {"action": "question", "resource": "*", "effect": "allow"},
                    {"action": "read", "resource": "*", "effect": "ask"},
                ],
                "mcp": {
                    "servers": {
                        ASK_SERVER: {
                            "type": "local",
                            "command": [sys.executable, "-I", str(SCRIPTS / "mcp-fixture-server.py"), "--ask"],
                        }
                    }
                },
                "providers": {
                    "fixture": {
                        "name": "Attention fixture",
                        "package": "@opencode/ai/providers/openai-compatible",
                        "settings": {"baseURL": base},
                        "models": {"local": {"variants": [{"id": v, "settings": {"reasoningEffort": v}} for v in variants]} if variants else {}},
                    }
                },
            }
        path = Path(provider["profile"]) / "config/attention-fixture.json"
        assert path.resolve().is_relative_to(ROOT / "profiles")
        with path.open("x") as target:
            json.dump(config, target)
        provider["nativeConfig"] = path.name if provider["protocol"] == "v1" else str(path)
    registrations.write_text(json.dumps(providers))


def providers_ready(*, every_pin=True):
    providers = daemon_json("/api/state")["providers"]
    assert all(provider["lifecycle"] != "failed" for provider in providers)
    expected = every_pin_registered() if every_pin else json.loads((ROOT / "providers.json").read_text())
    return len(providers) == len(expected) and all(
        all(provider["health"].values()) and "fixture/local" in provider["models"]
        for provider in providers
    )


def main():
    if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
        raise SystemExit(
            "Use ./scripts/test-stack attention in a private test instance"
        )
    os.umask(0o077)
    with ThreadingHTTPServer(("127.0.0.1", 0), FixtureModel) as server:
        server.providers = fixture_providers()
        server.observation_lock = Lock()
        server.sequence = 0
        (ROOT / "attention-model.ndjson").touch()
        configure(server.server_port)
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            subprocess.run([SCRIPTS / "dev", "start"], check=True)
            wait_until(
                providers_ready,
                timeout=75,
                message="Both Native attention fixtures must be ready",
            )
            subprocess.run(
                [
                    "pnpm",
                    "-C",
                    "web",
                    "exec",
                    "playwright",
                    "test",
                    "attention-live.pw.ts",
                    "--output",
                    str(ROOT / "playwright"),
                ],
                check=True,
                env={**os.environ, "EZ_CODE_TEST_ATTENTION": "1"},
            )
        finally:
            server.shutdown()
            thread.join()


if __name__ == "__main__":
    main()
