import http.client
import json
import os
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
