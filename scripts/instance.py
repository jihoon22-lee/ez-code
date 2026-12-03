import http.client
import json
import os
import signal
import socket
import time
from pathlib import Path

DEFAULT = (Path.home() / ".local/share/ez-code-dev").resolve()
ROOT = Path(os.environ.get("EZ_CODE_INSTANCE_ROOT") or DEFAULT)
if not ROOT.is_absolute():
    raise ValueError("EZ_CODE_INSTANCE_ROOT must be absolute")
ROOT = ROOT.resolve()
ISOLATED = ROOT != DEFAULT


class DaemonConnection(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.settimeout(self.timeout)
        self.sock.connect(os.fspath(ROOT / "daemon.sock"))


def daemon_request(path, body=None, *, method=None, timeout=25):
    connection = DaemonConnection("daemon", timeout=timeout)
    try:
        if body is None:
            connection.request(method or "GET", path)
        else:
            connection.request(
                method or "POST",
                path,
                json.dumps(body),
                {"Content-Type": "application/json"},
            )
        with connection.getresponse() as response:
            return response.status, response.read()
    finally:
        connection.close()


def daemon_json(path, body=None, **options):
    status, data = daemon_request(path, body, **options)
    if not 200 <= status < 300:
        raise RuntimeError(f"{path} returned HTTP {status}: {data.decode().strip()}")
    return json.loads(data) if data else None


def wait_until(check, *, timeout=18, message="Expected observation did not arrive"):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        result = check()
        if result:
            return result
        time.sleep(0.12)
    raise AssertionError(message)


def identities():
    ipc = daemon_json("/ipc")
    return (
        ipc["pid"],
        ipc["epoch"],
        [
            (p["id"], p["pid"], p["epoch"])
            for p in daemon_json("/api/state")["providers"]
        ],
    )


def kill_gateway():
    if not ISOLATED:
        raise RuntimeError("Requires a private test instance")
    item = json.loads((ROOT / "gateway.pid").read_text())
    pid = item["pid"]
    process = Path("/proc") / str(pid)
    assert process.joinpath("cmdline").read_bytes().split(b"\0")[:2] == [
        os.fsencode(ROOT / "build/ez-code"),
        b"gateway",
    ]
    assert (
        process.joinpath("stat").read_text().rsplit(")", 1)[1].split()[19]
        == item["start"]
    )
    os.kill(pid, signal.SIGKILL)


def gateway():
    access = json.loads((ROOT / "access.json").read_text())
    assert not access.get("Public"), "Smoke requires a loopback-only Gateway"
    return http.client.HTTPConnection("127.0.0.1", access["Local"], timeout=10)


def gateway_cookie():
    if not ISOLATED:
        raise RuntimeError("Requires a private test instance")
    return "ez_session=" + (ROOT / "gateway-cookie").read_text().strip()


def gateway_json(path):
    conn = gateway()
    try:
        conn.request("GET", path, headers={"Cookie": gateway_cookie()})
        response = conn.getresponse()
        assert response.status == 200, (path, response.status)
        return json.loads(response.read())
    finally:
        conn.close()
