#!/usr/bin/env python3
"""Live acceptance check. Only terminate the verified development gateway."""

import http.client
import json
import os
import signal
import subprocess
import time
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import ISOLATED, wait_until
from instance import ROOT as root
from instance import daemon_json as api

control = Path(__file__).with_name("dev")
if not ISOLATED:
    raise SystemExit("Use make smoke to run in a private test instance")
binary = root / "build/ez-code"


def identities():
    ipc = api("/ipc")
    return (
        ipc["pid"],
        ipc["epoch"],
        [(p["id"], p["pid"], p["epoch"]) for p in api("/api/state")["providers"]],
    )


def kill_gateway():
    item = json.loads((root / "gateway.pid").read_text())
    pid = item["pid"]
    process = Path("/proc") / str(pid)
    assert process.joinpath("cmdline").read_bytes().split(b"\0")[:2] == [
        os.fsencode(binary),
        b"gateway",
    ]
    assert (
        process.joinpath("stat").read_text().rsplit(")", 1)[1].split()[19]
        == item["start"]
    )
    os.kill(pid, signal.SIGKILL)


def gateway():
    access = json.loads((root / "access.json").read_text())
    assert not access.get("Public"), "Smoke requires a loopback-only Gateway"
    return http.client.HTTPConnection("127.0.0.1", access["Local"], timeout=10)


def gateway_cookie():
    return "ez_session=" + (root / "gateway-cookie").read_text().strip()


def gateway_json(path):
    conn = gateway()
    try:
        conn.request("GET", path, headers={"Cookie": gateway_cookie()})
        response = conn.getresponse()
        assert response.status == 200, (path, response.status)
        return json.loads(response.read())
    finally:
        conn.close()


def observe_event(key, kind, cursor="", matches=lambda _: True):
    conn = gateway()
    try:
        conn.request(
            "GET",
            "/api/events?" + urlencode({"session": key}),
            headers={"Last-Event-ID": cursor, "Cookie": gateway_cookie()},
        )
        with conn.getresponse() as response:
            assert response.status == 200, response.status
            frames = {}
            deadline = time.monotonic() + 10
            while time.monotonic() < deadline:
                line = response.readline()
                if not line:
                    break
                line = line.decode().rstrip()
                if not line and frames:
                    if frames["event"] == kind and matches(json.loads(frames["data"])):
                        return frames["id"]
                    frames = {}
                elif line and not line.startswith(":"):
                    name, value = line.split(": ", 1)
                    frames[name] = value
        raise AssertionError(f"SSE {kind} did not arrive through the Gateway")
    finally:
        conn.close()


def model_count():
    return api("/ipc")["modelRequests"]


def create_session(provider, project, label):
    key = api(
        "/api/sessions",
        {
            "provider": provider["id"],
            "project": project["id"],
            "workspace": project["workspaces"][0]["id"],
            "agent": provider["agents"][0],
            "model": "demo/demo",
            "title": label + " · " + provider["version"],
        },
    )["key"]
    return key, "/api/sessions/" + quote(key, safe="")


def execution(url, items_kind, status):
    return next(
        (
            item
            for item in api(url + "/execution")["items"]
            if item["kind"] == items_kind and item["status"] == status
        ),
        None,
    )


def wait_for_run(url, status):
    return wait_until(
        lambda: execution(url, "run", status),
        message=f"{url} never reported execution status {status}",
    )


def assistant_text(url):
    return "".join(
        message["text"]
        for message in api(url)["messages"]
        if message["role"] == "assistant"
    )


def check_provider(p, expected):
    before = identities()
    count = model_count()
    folder = root / ("execution-" + p["version"])
    folder.mkdir()
    project = api("/api/projects", {"directory": str(folder)})
    key, url = create_session(p, project, "연결 복구 검증")
    api("/ipc/test-model/hold", method="POST")
    try:
        api(url + "/prompt", {"text": "로컬 스트리밍과 Gateway 복구를 확인해 줘."})
        wait_until(lambda: assistant_text(url))
        active = wait_for_run(url, "running")
        assert "완료했습니다." not in assistant_text(url)
        assert model_count() == count + 1
        cursor = observe_event(key, "snapshot")
        kill_gateway()
        try:
            api("/ipc/test-model/release", method="POST")
            wait_until(
                lambda: "완료했습니다." in assistant_text(url),
                message="The original model request did not finish during the Gateway outage",
            )
            terminal = wait_for_run(
                url, "unknown" if p["version"].startswith("1.") else "succeeded"
            )
        finally:
            subprocess.run([control, "restart"], check=True, stdout=subprocess.DEVNULL)
    finally:
        api("/ipc/test-model/release", method="POST")
    assert before == identities()
    assert terminal["id"] == active["id"], (terminal, active)
    observe_event(key, "execution", cursor, lambda event: event["session"] == key)
    observe_event(key, "snapshot", "expired:0")
    assert terminal in gateway_json(url + "/execution")["items"]
    assert model_count() == count + 1
    expected[key] = terminal
    print(
        f"{p['id']}: {terminal['status']} with {terminal['source']}, "
        "Gateway outage and replay without an additional model request",
        flush=True,
    )

    key, url = create_session(p, project, "출력 없는 실행과 중단 검증")
    api("/ipc/test-model/hold", method="POST")
    try:
        api(url + "/prompt", {"text": "[ez-code fixture: wait before output]"})
        active = wait_for_run(url, "running")
        wait_until(lambda: model_count() == count + 2)
        # The provider health loop runs every five seconds.
        time.sleep(5.5)
        assert execution(url, "run", "running")["id"] == active["id"]
        assert not assistant_text(url)
        api(url + "/interrupt", {})
        terminal = wait_for_run(url, "interrupted")
        assert terminal["id"] == active["id"], (terminal, active)
    finally:
        api("/ipc/test-model/release", method="POST")
    assert model_count() == count + 2
    expected[key] = terminal
    print(
        f"{p['id']}: output-free activity and native interruption verified",
        flush=True,
    )

    key, url = create_session(p, project, "모델 오류 검증")
    api(url + "/prompt", {"text": "[ez-code fixture: reject model request]"})
    expected[key] = wait_for_run(url, "failed")
    assert model_count() == count + 3
    print(
        f"{p['id']}: native failure with {expected[key]['source']}",
        flush=True,
    )


def check():
    providers = api("/api/state")["providers"]
    assert len(providers) == 2 and all(
        p["health"]["api"] and p["health"]["stream"] for p in providers
    )
    expected = {}
    for provider in providers:
        check_provider(provider, expected)

    tasks = gateway_json("/api/tasks?offset=0&limit=512")
    assert tasks["total"] == len(tasks["items"])
    first_page = gateway_json("/api/tasks?offset=0&limit=1")
    assert first_page["items"] == tasks["items"][:1]
    assert first_page["nextOffset"] == 1
    assert gateway_json("/api/tasks?offset=1&limit=1")["items"] == tasks["items"][1:2]
    assert (
        len({(item["session"], item["epoch"], item["id"]) for item in tasks["items"]})
        == tasks["total"]
    )
    projects = {item["project"] for item in expected.values()}
    assert len(projects) == 2
    for key, run in expected.items():
        items = gateway_json("/api/sessions/" + quote(key, safe="") + "/execution")[
            "items"
        ]
        assert run in items and run in tasks["items"]
        assert all(
            item["session"] == key
            and item["project"] == run["project"]
            and item["provider"] == run["provider"]
            and item["observed"] > 0
            and item["source"]
            and item["epoch"]
            for item in items
        )
    print("Cross-project tasks and session-scoped execution items verified", flush=True)
    for project in projects:
        api("/api/projects/" + quote(project, safe=""), method="DELETE")


if __name__ == "__main__":
    check()
