#!/usr/bin/env python3
"""Verify configured choices and actual model requests from every pinned Provider."""

import base64
import io
import json
import os
import subprocess
import uuid
import wave
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from queue import Queue
from threading import Thread
from urllib.parse import urlencode

from instance import ISOLATED, daemon_request, demo_project, every_pin_registered, wait_until
from instance import ROOT as root
from instance import daemon_json as api

control = Path(__file__).with_name("dev")
agent = "fixture-reader"
child_agent = "fixture-child"
answer = "Custom model fixture replied."
speech_bytes = b"ID3-voice-fixture"
# The pinned versions whose speech, transcription, automation and session asset
# contracts are verified (mediaContracts in internal/ade/native_versions.go).
MEDIA_VERSIONS = ("2.6.3", "2.6.7")
icon = Path(__file__).resolve().parents[1] / "web/public/icon-192.png"


def system_prompt(provider_id):
    return f"ez-code {provider_id} primary agent fixture"


def model_name(provider_id):
    return f"alternate-{provider_id}"


class FixtureModel(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def do_POST(self):
        parts = self.path.split("/", 2)
        provider_id = parts[1] if len(parts) > 1 else ""
        if provider_id in self.server.provider_ids and self.path in {
            f"/{provider_id}/v1/audio/speech", f"/{provider_id}/v1/audio/transcriptions"
        }:
            self.voice()
            return
        if (
            provider_id not in self.server.provider_ids
            or self.path != f"/{provider_id}/v1/chat/completions"
        ):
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
            (provider_id, model, system_prompt(provider_id) in json.dumps(system))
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

    def voice(self):
        data = self.rfile.read(int(self.headers["Content-Length"]))
        speech = self.path.endswith("/speech")
        model = "fixture-speech" if speech else "fixture-transcribe"
        if model.encode() not in data or (not speech and b"RIFF" not in data):
            self.send_error(400)
            return
        self.server.voice_calls.put(model)
        if speech:
            audio = base64.b64encode(speech_bytes).decode()
            payload = f'data: {{"type":"speech.audio.delta","audio":"{audio}"}}\n\ndata: {{"type":"speech.audio.done"}}\n\n'.encode()
        else:
            payload = json.dumps({"text": "녹음 확인"}).encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream" if speech else "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)


def configure(port):
    registrations = root / "providers.json"
    configs = json.loads(registrations.read_text())
    assert len(configs) == len(every_pin_registered()), configs
    provider_ids = []
    for item in configs:
        provider_id = item["id"]
        provider_ids.append(provider_id)
        protocol = item["protocol"]
        base = f"http://127.0.0.1:{port}/{provider_id}/v1"
        limit = {"context": 100000, "output": 4096}
        models = {name: {"limit": limit} for name in ("baseline", model_name(provider_id))}
        prompt_key = "prompt" if protocol == "v1" else "system"
        agents = {
            agent: {"mode": "primary", prompt_key: system_prompt(provider_id)},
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
        if item["version"] in MEDIA_VERSIONS:
            config["experimental"] = {"session_asset": True, "media_blob": True}
            config["providers"]["fixture"]["settings"]["apiKey"] = "local-fixture"
            for model, kind, package, first, last in (
                ("fixture-speech", "speech", "speech", "text", "audio"),
                ("fixture-transcribe", "transcription", "transcriptions", "audio", "text"),
            ):
                models[model] = {
                    "type": kind, "package": f"@opencode/ai/providers/openai-compatible/{package}",
                    "capabilities": {"input": [first], "output": [last]},
                }
            # Generation resolves its models in OpenCode's global config directory.
            profile = path.parent / "opencode/opencode.json"
            assert profile.resolve().is_relative_to(root / "profiles")
            profile.parent.mkdir(exist_ok=True)
            with profile.open("x") as target:
                json.dump(config, target)
        with path.open("x") as target:
            json.dump(config, target)
        item["nativeConfig"] = path.name if protocol == "v1" else str(path)
    registrations.write_text(json.dumps(configs))
    return tuple(provider_ids)


def wait_for_choices(provider_ids):
    def ready():
        available = {p["id"]: p for p in api("/api/state")["providers"]}
        for provider_id in provider_ids:
            provider = available[provider_id]
            assert provider["lifecycle"] != "failed", provider.get("error")
            if (
                provider["lifecycle"] != "running"
                or not all(provider["health"].values())
                or not {f"fixture/{model_name(provider_id)}", "fixture/baseline"}.issubset(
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


def verify_media(provider_id, url, server):
    session = api(url)["session"]
    scope = {k: session[k] for k in ("project", "workspace")}
    base = f"/api/providers/{provider_id}"
    query = "?" + urlencode(scope)
    # Automations stay disabled. Never schedule work in this suite.
    disabled = api(base + "/automations" + query)
    assert not disabled["supported"] and disabled["reason"] and not disabled["automations"]
    asset = wait_until(lambda: next(iter(api(url + "/assets")["assets"]), None))
    assert daemon_request(asset["contentUrl"]) == (200, icon.read_bytes())

    def voice_models_ready():
        models = api(base + "/audio/models" + query)
        return "fixture/fixture-speech" in models["speech"] and "fixture/fixture-transcribe" in models["transcription"]

    wait_until(voice_models_ready, message="The Native typed audio catalog did not load")
    audio = io.BytesIO()
    with wave.open(audio, "wb") as file:
        file.setnchannels(1)
        file.setsampwidth(2)
        file.setframerate(16000)
        file.writeframes(bytes(3200))
    speech = dict(scope, model="fixture/fixture-speech", text="테스트")
    transcription = dict(scope, model="fixture/fixture-transcribe", mime="audio/wav",
                         audio=base64.b64encode(audio.getvalue()).decode())
    for extra in (False, True):
        if extra:
            speech.update(format="mp3", voice="alloy")
            transcription.update(language="ko")
        assert daemon_request(base + "/audio/speech", speech) == (200, speech_bytes)
        assert api(base + "/audio/transcription", transcription)["text"] == "녹음 확인"
        assert server.voice_calls.get_nowait() == "fixture-speech"
        assert server.voice_calls.get_nowait() == "fixture-transcribe"
    assert daemon_request(base + "/audio/speech", dict(speech, model="fixture/baseline"))[0] == 409
    assert server.voice_calls.empty()
    print(provider_id, "speech, transcription, unavailable automations and session blob verified")


def verify_choices(server):
    sessions = {}
    available = wait_for_choices(server.provider_ids)
    for provider_id in server.provider_ids:
        provider = available[provider_id]
        model = "fixture/" + model_name(provider_id)
        session = api(
            "/api/sessions",
            {
                "project": demo_project()["id"],
                "provider": provider["id"],
                "model": model,
                "agent": agent,
                "title": f"{provider_id} custom choices",
            },
        )
        url = "/api/sessions/" + session["key"]
        verify_session(url, model)
        sessions[provider_id] = (url, model)

    subprocess.run([control, "stop-daemon"], check=True)
    subprocess.run([control, "start"], check=True)
    wait_for_choices(server.provider_ids)
    for provider_id, (url, model) in sessions.items():
        verify_session(url, model)
        prompt = {"text": f"Verify the chosen model and agent for {provider_id}."}
        media = available[provider_id]["version"] in MEDIA_VERSIONS
        if media:
            prompt["requestID"] = uuid.uuid4().hex
            prompt["attachments"] = [
                {"name": icon.name, "mime": "image/png", "data": base64.b64encode(icon.read_bytes()).decode()}
            ]
        api(url + "/prompt", prompt)
        wait_until(
            lambda url=url: any(
                m["role"] == "assistant" and m["text"] == answer
                for m in api(url)["messages"]
            ),
            message=f"{provider_id} local model response did not arrive",
        )
        observation = server.observations.get_nowait()
        assert observation == (provider_id, model_name(provider_id), True), observation
        if media:
            verify_media(provider_id, url, server)
        print(
            provider_id,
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
        server.voice_calls = Queue()
        server.provider_ids = configure(server.server_port)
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
