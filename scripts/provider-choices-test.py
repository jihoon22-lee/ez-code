#!/usr/bin/env python3
"""Verify configured choices and actual model requests from both pinned Providers."""

import json
import os
import subprocess
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from queue import Queue
from threading import Thread

from instance import ISOLATED, wait_until
from instance import ROOT as root
from instance import daemon_json as api

control = Path(__file__).with_name("dev")
agent = "fixture-reader"
child_agent = "fixture-child"
answer = "Custom model fixture replied."
protocols = ("v1", "v2")


def system_prompt(protocol):
    return f"ez-code {protocol} primary agent fixture"


def model_name(protocol):
    return f"alternate-{protocol}"


class FixtureModel(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_POST(self):
        protocol = self.path.split("/", 2)[1]
        if protocol not in protocols or self.path != f"/{protocol}/v1/chat/completions":
            self.send_error(404)
            return
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if not body.get("stream"):
            self.send_error(400)
            return
        model = body["model"]
        system = [
            message["content"]
            for message in body["messages"]
            if message["role"] in ("system", "developer")
        ]
        self.server.observations.put(
            (protocol, model, system_prompt(protocol) in json.dumps(system))
        )
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        for delta, finish in [
            ({"role": "assistant", "content": answer}, None),
            ({}, "stop"),
        ]:
            chunk = {
                "id": "chatcmpl-ez-code-fixture",
                "object": "chat.completion.chunk",
                "created": 1,
                "model": model,
                "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
            }
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
        self.wfile.write(b"data: [DONE]\n\n")


def configure(port):
    registrations = root / "providers.json"
    configs = json.loads(registrations.read_text())
    assert {p["protocol"] for p in configs} == set(protocols)
    for item in configs:
        protocol = item["protocol"]
        base = f"http://127.0.0.1:{port}/{protocol}/v1"
        limit = {"context": 100000, "output": 4096}
        models = {name: {"limit": limit} for name in ("baseline", model_name(protocol))}
        prompt_key = "prompt" if protocol == "v1" else "system"
        agents = {
            agent: {"mode": "primary", prompt_key: system_prompt(protocol)},
            child_agent: {
                "mode": "subagent",
                "description": "Unselectable fixture agent",
            },
        }
        config = {"model": "fixture/baseline", "default_agent": "build"}
        if protocol == "v1":
            config.update(
                agent=agents,
                small_model="fixture/baseline",
                autoupdate=False,
                permission="deny",
                enabled_providers=["fixture"],
                provider={
                    "fixture": {
                        "npm": "@ai-sdk/openai-compatible",
                        "name": "Local fixture",
                        "options": {"baseURL": base, "apiKey": "local-fixture"},
                        "models": {
                            name: {"id": name, "name": name, **model}
                            for name, model in models.items()
                        },
                    }
                },
            )
        else:
            config.update(
                agents=agents,
                update="disable",
                automations=False,
                share="disabled",
                providers={
                    "fixture": {
                        "package": "@opencode/ai/providers/openai-compatible",
                        "name": "Local fixture",
                        "settings": {"baseURL": base},
                        "models": models,
                    }
                },
            )
        path = Path(item["profile"]) / "config/choice-fixture.json"
        assert path.resolve().is_relative_to(root / "profiles")
        with path.open("x") as target:
            json.dump(config, target)
        item["nativeConfig"] = path.name if protocol == "v1" else str(path)
    registrations.write_text(json.dumps(configs))


def wait_for_choices():
    def ready():
        available = {p["id"]: p for p in api("/api/state")["providers"]}
        for protocol in protocols:
            provider = available[f"provider-{protocol}"]
            assert provider["lifecycle"] != "failed", provider.get("error")
            if (
                provider["lifecycle"] != "running"
                or not all(provider["health"].values())
                or not {f"fixture/{model_name(protocol)}", "fixture/baseline"}.issubset(
                    provider["models"]
                )
                or agent not in provider["agents"]
            ):
                return None
            assert child_agent not in provider["agents"], provider["agents"]
            assert provider["demoProfile"] is False
            assert provider["nativeConfigFile"] == "choice-fixture.json"
            assert Path(provider["configRegistry"]) == root / "providers.json"
            assert Path(provider["configDirectory"]) == root / "profiles" / provider["id"] / "config"
        return available

    return wait_until(
        ready,
        timeout=75,
        message="Configured native model and agent choices did not appear",
    )


def verify_session(url, model):
    session = api(url)["session"]
    assert (session.get("model"), session["agent"]) == (model, agent), session


def verify_choices(server):
    sessions = {}
    available = wait_for_choices()
    for protocol in protocols:
        provider = available[f"provider-{protocol}"]
        model = "fixture/" + model_name(protocol)
        session = api(
            "/api/sessions",
            {
                "provider": provider["id"],
                "model": model,
                "agent": agent,
                "title": f"{protocol} custom choices",
            },
        )
        url = "/api/sessions/" + session["key"]
        verify_session(url, model)
        sessions[protocol] = (url, model)

    subprocess.run([control, "stop-daemon"], check=True)
    subprocess.run([control, "start"], check=True)
    wait_for_choices()
    for protocol, (url, model) in sessions.items():
        verify_session(url, model)
        api(
            url + "/prompt",
            {"text": f"Verify the chosen model and agent for {protocol}."},
        )
        wait_until(
            lambda url=url: any(
                m["role"] == "assistant" and m["text"] == answer
                for m in api(url)["messages"]
            ),
            message=f"{protocol} local model response did not arrive",
        )
        observation = server.observations.get_nowait()
        assert observation == (protocol, model_name(protocol), True), observation
        print(
            protocol,
            "native models/primary agents discovered, choices persisted, selected model and agent used by the prompt",
        )
    assert server.observations.empty()


def main():
    if not ISOLATED or os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") != "1":
        raise SystemExit(
            "Use ./scripts/test-stack choices to run in a private test instance"
        )
    os.umask(0o077)
    with ThreadingHTTPServer(("127.0.0.1", 0), FixtureModel) as server:
        server.observations = Queue()
        configure(server.server_port)
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            subprocess.run([control, "start"], check=True)
            verify_choices(server)
        finally:
            server.shutdown()
            thread.join()


if __name__ == "__main__":
    main()
