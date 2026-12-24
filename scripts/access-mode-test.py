"""Exercise optional mobile access without configuring the host tailnet."""
import contextlib
import io
import runpy
import socket
import tempfile
from pathlib import Path
from unittest.mock import Mock, patch

import unused_root  # noqa: F401  Before the launcher is loaded.

scope = runpy.run_path(str(Path(__file__).with_name("dev")))["access"].__globals__

# The port is kept for good, so no outgoing connection may be given it.
free_port = scope["free_port"]
low, high = map(int, scope["KERNEL_PORTS"].read_text().split())
for _ in range(50):
    port = free_port()
    assert 20000 <= port < 49152 and not low <= port <= high, port
with tempfile.TemporaryDirectory() as directory:
    ports = Path(directory) / "ports"
    with patch.dict(scope, KERNEL_PORTS=ports):
        assert 20000 <= free_port() < 32768  # the range cannot be read
        ports.write_text("20001\t65535\n")
        with socket.socket() as other:
            with contextlib.suppress(OSError):
                other.bind(("127.0.0.1", 20000))
            assert free_port() > 20000  # the only other port is taken

with tempfile.TemporaryDirectory() as directory, contextlib.redirect_stdout(io.StringIO()):
    root = Path(directory)
    calls = Mock(side_effect=AssertionError("Local mode must not require tailscaled"))
    with patch.dict(scope, root=root, ISOLATED=False, get_json=calls):
        first = scope["access"]()
        assert first["Public"] == 0 and first["Local"] > 0
        calls.assert_not_called()
        state = {"Self": {"Online": True, "DNSName": "fixture.example.",
                          "UserID": 1}, "User": {"1": {"LoginName": "fixture"}}}
        events = []
        def start(role, config):
            assert role == "gateway"
            events.append(("start", config["Public"]))
        def stop(role):
            assert role == "gateway"
            events.append(("stop", 0))
        with patch.dict(scope, get_json=lambda *a: state, serve_status=lambda: {},
                        owned=lambda role: role == "gateway", stop=stop, start=start,
                        role_paths=lambda role: ("/unused", root)), patch("subprocess.run"):
            scope["change_access"]("tailscale")
            https = scope["access"]()
            assert https["Local"] == first["Local"] and https["Public"] > 0
            scope["change_access"]("tailscale")
            assert len(events) == 2
            scope["change_access"]("local")
            assert len(events) == 4 and scope["access"]() == first
            def fail_remote(role, config):
                if config["Public"]:
                    raise RuntimeError("fixture address unavailable")
            with patch.dict(scope, start=fail_remote):
                try:
                    scope["change_access"]("tailscale")
                except RuntimeError:
                    pass
                else:
                    raise AssertionError("Remote startup failure must be visible")
                assert scope["access"]() == first
print("Local-first startup and isolated Tailscale transitions passed.")
