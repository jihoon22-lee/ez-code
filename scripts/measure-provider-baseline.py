#!/usr/bin/env python3
"""Measure local startup, idle RSS and prompt-to-first-text SSE on a private instance."""

import argparse
import concurrent.futures
import http.client
import json
import os
from pathlib import Path
import socket
import subprocess
import tempfile
import threading
import time
from urllib.parse import quote


class LocalHTTP(http.client.HTTPConnection):
    def __init__(self, root):
        super().__init__("daemon", timeout=40)
        self.path = str(root / "daemon.sock")

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.path)


def api(root, route, payload=None):
    conn = LocalHTTP(root)
    try:
        conn.request(
            "GET" if payload is None else "POST",
            route,
            body=None if payload is None else json.dumps(payload),
            headers={"Content-Type": "application/json"},
        )
        r = conn.getresponse()
        body = r.read()
        if r.status >= 300:
            raise RuntimeError(f"{route}: HTTP {r.status}")
        return json.loads(body) if body else None
    finally:
        conn.close()


def first_text(root, pid, barrier):
    # A fresh root lists no Project; the folder Native starts in is one.
    directory = str((root / "test-workspaces/demo").resolve())
    project = next(
        (p for p in api(root, "/api/state")["projects"] if p["directory"] == directory), None
    ) or api(root, "/api/projects", {"directory": directory})
    key = api(
        root,
        "/api/sessions",
        {"project": project["id"], "provider": pid, "agent": "build", "model": "demo/demo", "title": "지연 측정"},
    )["key"]
    conn = LocalHTTP(root)
    try:
        conn.request("GET", "/api/events?session=" + quote(key))
        events = conn.getresponse()
        if events.status != 200:
            raise RuntimeError("SSE unavailable")
        barrier.wait(timeout=30)
        start = time.monotonic()
        api(
            root,
            "/api/sessions/" + quote(key) + "/prompt",
            {"text": "두 Provider의 첫 응답을 측정합니다."},
        )
        while line := events.readline():
            if line.strip() == b"event: text":
                return round((time.monotonic() - start) * 1000)
        raise RuntimeError("SSE closed before first text")
    finally:
        conn.close()


def measure(repo, root):
    env = dict(os.environ, EZ_CODE_INSTANCE_ROOT=str(root))
    runtime = root / "runtimes"
    runtime.mkdir()
    for version in ("1.19.6", "2.4.3"):
        installed = (
            Path.home() / ".local/share/ez-code-dev/runtimes" / ("opencode-v" + version)
        )
        if installed.is_dir():
            (runtime / installed.name).symlink_to(installed)
    build = root / "build"
    (build / "web").mkdir(parents=True)
    (build / "web/index.html").write_text("ez-code local readiness probe")
    subprocess.run(
        ["go", "build", "-o", str(build / "ez-code"), "./cmd/ez-code"],
        cwd=repo,
        check=True,
    )
    subprocess.run(
        [repo / "scripts/setup-dev-providers.py"],
        env=env,
        cwd=repo,
        check=True,
        stdout=subprocess.DEVNULL,
    )

    def control(command):
        subprocess.run(
            [repo / "scripts/dev", command],
            cwd=repo,
            env=env,
            check=True,
            stdout=subprocess.DEVNULL,
        )

    try:
        start = time.monotonic()
        control("start")
        while True:
            providers = api(root, "/api/state")["providers"]
            if len(providers) == 2 and all(
                p["health"]["api"] and p["health"]["stream"] for p in providers
            ):
                break
            if time.monotonic() - start > 120:
                raise RuntimeError("providers did not become ready")
            time.sleep(0.1)
        startup = round(time.monotonic() - start, 2)
        time.sleep(2)
        pids = {
            role: json.loads((root / (role + ".pid")).read_text())["pid"]
            for role in ("daemon", "gateway")
        }
        pids.update({p["id"]: p["pid"] for p in providers})
        rss = {
            name: int(
                next(
                    l
                    for l in Path(f"/proc/{pid}/status").read_text().splitlines()
                    if l.startswith("VmRSS:")
                ).split()[1]
            )
            for name, pid in pids.items()
        }
        barrier = threading.Barrier(2)
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            streams = {
                p["id"]: pool.submit(first_text, root, p["id"], barrier)
                for p in providers
            }
            first = {key: f.result() for key, f in streams.items()}
        print(
            json.dumps(
                {"ready_seconds": startup, "idle_rss_KiB": rss, "first_text_ms": first},
                ensure_ascii=False,
            )
        )
    finally:
        control("stop-all")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--checkout", type=Path, default=Path(__file__).resolve().parents[1]
    )
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="ez-baseline-") as temp:
        measure(args.checkout.resolve(), Path(temp))
