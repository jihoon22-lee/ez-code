#!/usr/bin/env python3
"""Live acceptance check. Only terminate the verified development gateway."""

import json
import os
import signal
import subprocess
import time
from pathlib import Path

from instance import ROOT as root, ISOLATED

control = Path(__file__).with_name("dev")
if not ISOLATED:
    raise SystemExit("Use make smoke to run in a private test instance")
binary = root / "build/ez-code"


def api(path, body=None):
    args = [
        "curl",
        "-fsS",
        "--max-time",
        "25",
        "--unix-socket",
        root / "daemon.sock",
        "http://daemon" + path,
    ]
    if body is not None:
        args += ["-H", "Content-Type: application/json", "--data-binary", "@-"]
    data = subprocess.check_output(
        args, input=json.dumps(body).encode() if body is not None else None
    )
    return json.loads(data) if data else None


def wait_until(check, timeout=18):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        result = check()
        if result:
            return result
        time.sleep(0.12)
    raise AssertionError("Expected observation did not arrive")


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


def check():
    providers = api("/api/state")["providers"]
    assert len(providers) == 2 and all(
        p["health"]["api"] and p["health"]["stream"] for p in providers
    )
    for p in providers:
        before = identities()
        count = api("/ipc")["modelRequests"]
        key = api(
            "/api/sessions",
            {
                "provider": p["id"],
                "agent": p["agents"][0],
                "model": p["models"][0],
                "title": "연결 복구 검증 · " + p["version"],
            },
        )["key"]
        url = "/api/sessions/" + key
        api(url + "/prompt", {"text": "로컬 스트리밍과 Gateway 복구를 확인해 줘."})

        def partial():
            msgs = api(url)["messages"]
            return any(
                m["role"] == "assistant"
                and m["text"]
                and "완료했습니다." not in m["text"]
                for m in msgs
            )

        wait_until(partial)
        seq = api("/api/state")["revision"]
        assert api("/ipc")["modelRequests"] == count + 1
        kill_gateway()
        try:
            wait_until(lambda: api("/api/state")["revision"] > seq)
            wait_until(
                lambda: any("완료했습니다." in m["text"] for m in api(url)["messages"])
            )
        finally:
            subprocess.run([control, "restart"], check=True, stdout=subprocess.DEVNULL)
        assert before == identities()
        wait_until(
            lambda: (
                api(url + "/surface")[-1]["updateDataModel"]["value"]
                in ("대기", "완료")
            )
        )
        assert api("/ipc")["modelRequests"] == count + 1
        print(
            f"{p['id']}: native stream, gateway SIGKILL, cursor {seq} → {api('/api/state')['revision']}, unchanged daemon/provider epochs, exactly one model request"
        )

        api(url + "/prompt", {"text": "중단 동작을 확인해 줘."})
        wait_until(partial)
        api(url + "/interrupt", {})
        wait_until(
            lambda: (
                api(url + "/surface")[-1]["updateDataModel"]["value"]
                in ("대기", "중단")
            )
        )
        assert api("/ipc")["modelRequests"] == count + 2
        print(p["id"], "native interrupt verified")


if __name__ == "__main__":
    check()
