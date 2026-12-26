"""Check the soak observer with local event fragments and a disposable process fixture."""
from io import BytesIO
import http.client
import json
import os
from pathlib import Path
import runpy
import socket
from tempfile import TemporaryDirectory
from threading import Event
from types import SimpleNamespace
from unittest.mock import Mock

soak = runpy.run_path(str(Path(__file__).with_name("native-soak.py")))


def observer():
    def convert(event, packet):
        return soak["app_projection"]({"first": "v2", "other": "v2-225"}, event, packet)

    return soak["SSEObserver"]("fixture", None, convert)


def frame(text, key="first", message="a", kind="text-delta"):
    packet = {"key": key, "id": message, "text" if kind == "text" else "delta": text}
    return f"event: {kind}\ndata: {json.dumps(packet)}\n\n".encode()


# Split one marker at each possible boundary. A replay may include it
# again. A different session, message, connection or snapshot cannot finish it.
marker = "FX000017|"
for i in range(1, len(marker)):
    left, right = frame(marker[:i]), marker[i:]
    stream = observer()
    stream.read(BytesIO(left + frame(right) + frame(marker, kind="text")))
    assert set(stream.markers["v2"]) == {17} and stream.split_markers == 1
    for continuation in (frame(right, key="other"), frame(right, message="b"), frame(right, kind="text")):
        stream = observer()
        stream.read(BytesIO(left + continuation))
        assert not any(stream.markers.values())
    stream = observer()
    stream.read(BytesIO(left))
    stream.read(BytesIO(frame(right)))
    assert not any(stream.markers.values())

# Native cannot replay after a timeout. An idle read must last until the
# controller closes the observer, even on a close-delimited HTTP response.
client, peer = socket.socketpair()
with client, peer:
    client.settimeout(30)
    conn = http.client.HTTPConnection("fixture")
    conn.sock = client
    observed = Event()

    def convert(kind, packet):
        observed.set()
        return soak["app_projection"]({"first": "v2"}, kind, packet)

    peer.sendall(b"HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Type: text/event-stream\r\n\r\n" + frame(marker))
    stream = soak["SSEObserver"]("fixture", lambda: (conn, "/events", {}), convert, native=True).start()
    try:
        assert observed.wait(5) and client.gettimeout() is None
    finally:
        stream.close()
        stream.thread.join(5)
    assert not stream.thread.is_alive()
    assert stream.opens == 1 and set(stream.markers["v2"]) == {17}

assert soak["text_gaps"]({0: 10, 2: 31010, 1: 31011}) == {"longest_text_gap_ms": 31000, "text_gaps_over_30s": 1}

# The first two ordinals arrived together. The third arrived later but was
# already sent before that first receipt. Only the final two are new output.
delivery = soak["browser_delivery"](
    {"2": 5001, "0": 5000, "1": 5000, "3": 5020, "4": 9500},
    {0: 10, 1: 20, 2: 4998, 3: 5010, 4: 5500},
)
assert delivery["first_receipt_ordinals"] == 2 and delivery["text_ordinals_observed"] == 5
assert delivery["model_emit_to_receipt_ms"] == soak["percentiles"]([4990, 4980, 3, 10, 4000])
assert delivery["emitted_after_first_receipt_ms"] == soak["percentiles"]([10, 4000])
assert soak["browser_delivery"]({"0": 100}, {0: 100})["emitted_after_first_receipt_ms"] == {"samples": 0}

with TemporaryDirectory() as directory:
    root = Path(directory)
    for role in ("daemon", "gateway"):
        (root / (role + ".pid")).write_text(json.dumps({"pid": os.getpid()}))
    fixture = SimpleNamespace(ROOT=root, daemon_json=Mock(side_effect=TimeoutError))
    identities = (os.getpid(), "daemon", [("v2", os.getpid(), "provider")])
    samples = soak["sample_processes"](fixture, identities)
    fixture.daemon_json.assert_not_called()
    assert set(samples) == {"daemon", "gateway", "v2"}
    assert soak["record_runtime"](fixture, "w", samples, {"gateway": observer()})
    fixture.daemon_json.assert_called_once_with("/api/workspaces/w/insights/performance?delta=1")
    row = json.loads((root / "measured.jsonl").read_text())
    assert row["error"] == "TimeoutError" and "heap_mib" not in row
    assert row["process"]["daemon"]["fds"] > 0 and "pid" not in row["process"]["daemon"]

print("Soak marker boundaries, replay and incomplete runtime samples passed")
