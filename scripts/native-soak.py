#!/usr/bin/env python3
"""Prepare and measure a disposable pinned Native workload and prolonged SSE recovery."""
import argparse
import collections
import concurrent.futures
import contextlib
import fcntl
import hashlib
import http.client
import importlib.util
from itertools import pairwise
import json
import math
import os
from pathlib import Path
import re
import signal
import struct
import socket
import subprocess
import sys
import tempfile
import termios
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import quote, urlencode
import uuid


from provider_registry import selected_versions

VERSIONS = selected_versions("dual-v2")
LONG_TITLES = {"v2-225": "OpenCode 2.2.5 indexed history fixture", "v1": "V1 indexed history fixture", "v2": "V2 indexed history fixture"}
MARKERS = re.compile(r"FX(\d{6})\|")
MARKER_TAIL = len("FX000000|") - 1


def load_script(path, name):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class Measurements:
    def __init__(self, duration, pace, burst, native_reconnect, output_bytes):
        self.duration = duration
        self.pace = pace
        self.burst = burst
        self.native_reconnect = native_reconnect
        count = len(self.schedule())
        base = len(token_text(0).encode()) * count
        if output_bytes and not base <= output_bytes <= 256 << 10:
            raise ValueError(f"output-bytes must be between {base} and 262144 for this schedule")
        self.padding, self.extra = divmod(max(0, output_bytes - base), count)
        self.lock = threading.Lock()
        self.calls = collections.Counter()
        self.model = {}
        self.errors = []
        self.cancel = threading.Event()
        self.stream_start = None
        self.both_active = threading.Barrier(max(1, len(VERSIONS)), action=self.sync_clock)

    def output(self, ordinal):
        pad = self.padding + int(ordinal < self.extra)
        triples, singles = divmod(pad, 3)
        return token_text(ordinal).rstrip("\n") + "한" * triples + "." * singles + "\n"

    def sync_clock(self):
        self.stream_start = time.monotonic() + .2

    def capture_call(self, version):
        with self.lock:
            self.calls[version] += 1
            if self.calls[version] != 1:
                self.errors.append("unexpected repeated model call")
                return False
            self.model[version] = {"sent": {}, "start": time.monotonic(), "start_wall_ms": wall_ms()}
            return True

    def report(self, version, ordinal, ms):
        with self.lock:
            self.model[version]["sent"][ordinal] = ms
            if ordinal == 0:
                self.model[version]["first_output"] = time.monotonic()

    def finish(self, version):
        with self.lock:
            self.model[version]["complete"] = time.monotonic()

    def fail(self, message):
        with self.lock:
            self.errors.append(message)

    def schedule(self):
        duration = self.duration
        regular = [n * self.pace for n in range(math.floor(duration / self.pace)) if n * self.pace < duration]
        if self.native_reconnect:
            # Both HTTP model responses remain open throughout the Native
            # event reconnect. Leave replay verification an unambiguous gap.
            trigger = duration * .52
            regular = [offset for offset in regular if not trigger - 1 <= offset <= trigger + 7]
        burst_at = min(15, duration / 5)
        return sorted(regular + [burst_at + i * 0.025 for i in range(self.burst) if burst_at + i * 0.025 < duration] + [duration + .25])


def wall_ms():
    return time.time_ns() / 1_000_000


class FixtureModel(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        data = self.server.measurements
        version = self.path.split("/")[1]
        if version not in VERSIONS or self.path != f"/{version}/v1/chat/completions":
            self.send_error(404)
            return
        size = int(self.headers.get("Content-Length") or 0)
        if not 0 < size <= 24 << 20:
            data.fail("unexpected model request size")
            self.send_error(400)
            return
        body = json.loads(self.rfile.read(size))
        prompt = self.server.prompt[version]
        if not body.get("stream") or not any(
            row.get("role") == "user" and prompt in str(row.get("content")) for row in body.get("messages", [])
        ):
            data.fail("unexpected model prompt or model compaction")
            self.send_error(400)
            return
        if not data.capture_call(version):
            self.send_error(409)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()

        def send(delta, finish=None):
            chunk = {
                "id": "chatcmpl-perf-" + version, "object": "chat.completion.chunk", "created": 1,
                "model": body["model"], "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
            }
            self.wfile.write(f"data: {json.dumps(chunk)}\n\n".encode())
            self.wfile.flush()

        try:
            data.both_active.wait(timeout=30)
            start = data.stream_start
            send({"role": "assistant"})
            for ordinal, offset in enumerate(data.schedule()):
                if data.cancel.wait(max(0.0, start + offset - time.monotonic())):
                    return
                data.report(version, ordinal, wall_ms())
                send({"content": data.output(ordinal)})
            send({}, "stop")
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()
            data.finish(version)
        except (BrokenPipeError, ConnectionResetError, threading.BrokenBarrierError):
            if not data.cancel.is_set():
                data.fail("Native terminated the streaming model connection")


def token_text(ordinal):
    return f"FX{ordinal:06d}| reply.\n"


def prepare_root(args):
    cache = (Path.home() / ".cache").resolve()
    cache.mkdir(exist_ok=True)
    root = Path(tempfile.mkdtemp(prefix="ez-code-test-", dir=cache))
    os.environ["EZ_CODE_INSTANCE_ROOT"] = str(root)
    os.environ["EZ_CODE_TEST_MODEL_CONTROL"] = "1"
    os.environ["EZ_CODE_TEST_NATIVE_RECONNECT"] = "1" if args.native_reconnect else "0"
    sys.path.insert(0, os.fspath(args.checkout / "scripts"))
    print(f"Isolated fixture {root}", flush=True)
    builds = root / "build"
    builds.mkdir()
    (root / "browser-tmp").mkdir()
    if args.web:
        (builds / "web").symlink_to(args.web.resolve(), target_is_directory=True)
    elif args.browser_checkout:
        web = args.browser_checkout / "web"
        subprocess.run(["pnpm", "-C", web, "exec", "tsc", "--noEmit"], check=True)
        subprocess.run(["pnpm", "-C", web, "exec", "vite", "build", "--outDir", builds / "web"], check=True)
    else:
        (builds / "web").mkdir()
        (builds / "web/index.html").write_text("<!doctype html><title>Native fixture</title>")
    if args.binary:
        (builds / "ez-code").symlink_to(args.binary.resolve())
    else:
        subprocess.run(["go", "build", "-tags", "sqlite_fts5", "-o", builds / "ez-code", "./cmd/ez-code"], cwd=args.checkout, check=True)
    runtimes = root / "runtimes"
    runtimes.mkdir()
    for version in VERSIONS.values():
        dirname = "opencode-v" + version
        installed = Path(os.environ.get("EZ_CODE_TEST_RUNTIMES", Path.home() / ".local/share/ez-code-dev/runtimes")) / dirname
        if installed.is_dir():
            (runtimes / dirname).symlink_to(installed, target_is_directory=True)
    subprocess.run([args.checkout / "scripts/setup-dev-providers.py","--providers",args.providers], cwd=args.checkout, check=True)
    return root


def configure_model(root, port, helper):
    # A measured pair of versions, not a suite over every pinned one.
    helper.configure(port, every_pin=False)
    registrations = json.loads((root / "providers.json").read_text())
    for row in registrations:
        path = Path(row["profile"]) / "config/attention-fixture.json"
        config = json.loads(path.read_text())
        base = f"http://127.0.0.1:{port}/{row['id'].removeprefix('provider-')}/v1"
        if row["protocol"] == "v1":
            config["provider"]["fixture"]["options"]["baseURL"]=base
            model = config["provider"]["fixture"]["models"]["local"]
            config["permission"] = {"*": "deny"}
        else:
            config["providers"]["fixture"]["settings"]["baseURL"]=base
            model = config["providers"]["fixture"]["models"]["local"]
            config["permissions"] = [{"action": "*", "resource": "*", "effect": "deny"}]
        model["limit"] = {"context": 2_000_000, "output": 150_000}
        path.write_text(json.dumps(config))


def create_session(instance, provider, project, title):
    return instance.daemon_json("/api/sessions", {
        "provider": provider["id"], "project": project["id"], "workspace": project["workspaces"][0]["id"],
        "title": title, "agent": "build", "model": "fixture/local",
    })


def seed_native(root, instance, helper, providers, args):
    config = {row["id"].removeprefix("provider-"): row for row in json.loads((root / "providers.json").read_text())}
    scopes = {}
    for protocol in VERSIONS:
        w = root / "test-workspaces" / ("perf-" + protocol)
        w.mkdir()
        scopes[protocol] = w, instance.daemon_json("/api/projects", instance.accepted({"directory": str(w)}))
    for i in range(args.files):
        (scopes[next(iter(VERSIONS))][0] / f"entry-{i:04d}.md").write_text(f"# Indexed file {i:04d}\n\nDisposable workspace.\n")

    def seed(protocol):
        started = time.monotonic()
        provider = providers[protocol]
        workspace, project = scopes[protocol]
        native = helper.Native(provider, config[protocol], workspace)
        key = create_session(instance, provider, project, LONG_TITLES[protocol])["key"]
        session = key.split("~", 1)[1]
        count = args.messages
        expected_ids = []
        if protocol == "v1":
            for index in range(count):
                text = history_text(index)
                expected_ids.append(native.new_v1_user_message(session, text)["info"]["id"])
                if (index + 1) % 1000 == 0:
                    print(f"V1 seeded {index+1} projected messages", flush=True)
        else:
            info = native.request("GET", native.prefix + "/" + session)
            native.request("DELETE", native.prefix + "/" + session)
            info["id"] = "ses_" + uuid.uuid4().hex
            now = int(wall_ms())
            payload = []
            for index in range(count):
                ident = f"msg_perf_{index:06d}"
                now += 1
                expected_ids.append(ident)
                row = {"id": ident, "time": {"created": now}}
                if index % 2 == 0:
                    row.update(type="user", text=history_text(index))
                else:
                    row["time"]["completed"] = now
                    row.update(type="assistant", agent="build", model={"id": "local", "providerID": "fixture"},
                               finish="stop", content=[{"type": "text", "text": history_text(index)}])
                payload.append(row)
            result = native.request("POST", "/api/experimental/session/import", {
                "info": info, "messages": payload, "location": {"directory": str(workspace)},
            })
            session = result["id"]
            key = provider["id"] + "~" + session
        for index in range(args.sessions // 2 - 1):
            create_session(instance, provider, project, f"{protocol.upper()} fixture {index+1:02d}")
        print(f"{protocol.upper()} fixture seeded in {time.monotonic()-started:.2f}s", flush=True)
        return {"key": key, "title": LONG_TITLES[protocol], "ids": expected_ids, "epoch": provider["epoch"],
                "workspace": project["workspaces"][0]["id"], "seed_seconds": time.monotonic()-started, "native": native,
                "session": session}

    with concurrent.futures.ThreadPoolExecutor(2) as pool:
        seeded = dict(zip(VERSIONS, pool.map(seed, VERSIONS), strict=True))
    instance.wait_until(
        lambda: len(instance.daemon_json("/api/state")["sessions"]) == args.sessions and all(
            any(row["key"] == m["key"] for row in instance.daemon_json("/api/state")["sessions"])
            for m in seeded.values()), timeout=45, message="Fixture session registrations did not settle")
    descriptor = {
        "sessions": [{"key": m["key"], "title": m["title"], "slot": slot} for slot, m in seeded.items()],
        "knownSessionCount": args.sessions, "knownMessageCounts": [args.messages] * 2,
        "workspace": seeded[next(iter(VERSIONS))]["workspace"], "rootEntries": args.files,
        "sampleMs": args.sample_ms, "historyPages": args.history_pages, "treePages": args.tree_pages,
        "minimumTextEvents": 2, "cpuThrottleRate": 3, "typingSamples": 25,
    }
    (root / "performance.json").write_text(json.dumps(descriptor, indent=2) + "\n")
    return seeded


def history_text(index):
    return f"Indexed fixture {index:06d}\n\n**Status**: reviewed. See `src/fixture.go`.\n"


def percentiles(rows):
    result = {"samples": len(rows)}
    if rows:
        rows = sorted(rows)
        for name, q in (("p50", .50), ("p95", .95), ("p99", .99), ("max", 1)):
            result[name] = round(rows[math.ceil(q*len(rows))-1], 2)
    return result


def browser_delivery(received, sent):
    # Chromium starts after both replies. Its first event may contain the
    # whole burst so far. Keep it in the overall latency and also measure the
    # output produced after the browser's first receipt, including reconnects.
    first = min(received.values(), default=0)
    all_delays = []
    later = []
    for index, arrival in received.items():
        emitted = sent[int(index)]
        delay = max(0, arrival - emitted)
        all_delays.append(delay)
        if emitted > first:
            later.append(delay)
    return {
        "text_ordinals_observed": len(received),
        "first_receipt_ordinals": sum(t == first for t in received.values()),
        "model_emit_to_receipt_ms": percentiles(all_delays),
        "emitted_after_first_receipt_ms": percentiles(later),
    }


class SSEObserver:
    def __init__(self, name, connect, convert, *, native=False):
        self.name, self.connect, self.convert = name, connect, convert
        self.native = native
        self.reading = None
        self.stop = threading.Event()
        self.disconnect = threading.Event()
        self.ready = threading.Event()
        self.lock = threading.Lock()
        self.cursor = ""
        self.markers = collections.defaultdict(dict)
        self.message_ids = collections.defaultdict(set)
        self.opens = 0
        self.closed = 0
        self.interruptions = collections.Counter()
        self.split_markers = 0
        self.resets = 0
        self.revision = 0
        self.error = None
        self.thread = threading.Thread(target=self.listen, daemon=True, name=name)

    def start(self):
        self.thread.start()
        return self

    def close(self):
        self.stop.set()
        with self.lock:
            reading = self.reading
        if reading is not None:
            with contextlib.suppress(OSError):
                reading.shutdown(socket.SHUT_RDWR)

    def listen(self):
        while not self.stop.is_set():
            conn = None
            reason = "eof"
            try:
                conn, path, headers = self.connect()
                if self.cursor:
                    headers["Last-Event-ID"] = self.cursor
                conn.request("GET", path, headers=headers)
                # Keep the socket even if getresponse hands ownership to a
                # close-delimited response. Native cannot replay missed deltas.
                transport = conn.sock
                with conn.getresponse() as stream:
                    if stream.status != 200:
                        raise OSError(f"stream HTTP {stream.status}")
                    with self.lock:
                        if self.stop.is_set():
                            return
                        if self.native:
                            # Bound the handshake, then observe idle periods
                            # until the measurement ends or the peer closes.
                            transport.settimeout(None)
                            self.reading = transport
                        self.opens += 1
                    self.ready.set()
                    self.read(stream)
            except (OSError, http.client.HTTPException) as exc:
                reason = type(exc).__name__
            except (ValueError, KeyError, TypeError) as exc:
                self.error = type(exc).__name__
                return
            finally:
                if conn:
                    conn.close()
                with self.lock:
                    self.reading = None
                    self.closed += 1
                    if not self.stop.is_set():
                        self.interruptions["test" if self.disconnect.is_set() else reason] += 1
                if self.disconnect.is_set():
                    self.disconnect.clear()
            self.stop.wait(.15)

    def read(self, stream):
        packet = {}
        tails = {}
        while not self.stop.is_set() and not self.disconnect.is_set():
            line = stream.readline()
            if not line:
                return
            line = line.decode().rstrip("\r\n")
            if line:
                field, sep, value = line.partition(":")
                if sep and field in ("id", "event", "data"):
                    packet[field] = value.lstrip(" ")
                continue
            if "data" not in packet:
                packet.clear()
                continue
            now = wall_ms()
            cursor = packet.get("id")
            with self.lock:
                if cursor:
                    self.cursor = cursor
                    if cursor.rpartition(":")[2].isdigit():
                        self.revision = int(cursor.rpartition(":")[2])
                if packet.get("event") in ("snapshot", "resync"):
                    self.resets += 1
            event = packet.get("event")
            converted = self.convert(event, json.loads(packet["data"]))
            packet.clear()
            if converted:
                protocol, message, content = converted
                # A delta may end halfway through a marker. Never join two
                # sessions, messages, connections or a replacement snapshot.
                previous = "" if event == "text" else tails.get((protocol, message), "")
                content = previous + content
                tails[protocol, message] = content[-MARKER_TAIL:]
                # An initial or reset snapshot can include markers missed during disconnection.
                with self.lock:
                    self.message_ids[protocol].add(message)
                    for match in MARKERS.finditer(content):
                        self.split_markers += match.start() < len(previous)
                        self.markers[protocol].setdefault(int(match[1]), now)

    def counts(self):
        with self.lock:
            return {
                "opens": self.opens, "interruptions": dict(self.interruptions), "split": self.split_markers,
                "received": {p: len(items) for p, items in self.markers.items()},
            }

    def summary(self, model):
        with self.lock:
            return {
                "opens": self.opens, "disconnects": self.closed, "snapshots_or_resyncs": self.resets,
                "interruptions": dict(self.interruptions), "split_markers": self.split_markers,
                "providers": {
                    protocol: {
                        "text_ordinals_observed": len(self.markers[protocol]),
                        "assistant_ids": len(self.message_ids[protocol]),
                        **text_gaps(self.markers[protocol]),
                        "model_emit_to_receipt_ms": percentiles([
                            max(0, received - model[protocol]["sent"][ordinal])
                            for ordinal, received in self.markers[protocol].items()
                            if ordinal in model[protocol]["sent"]
                        ]),
                    } for protocol in VERSIONS if self.markers[protocol]
                },
            }


def text_gaps(markers):
    # First observations in arrival order, including batched output and replay.
    gaps = [b - a for a, b in pairwise(markers.values())]
    return {"longest_text_gap_ms": round(max(gaps, default=0), 2),
            "text_gaps_over_30s": sum(gap > 30_000 for gap in gaps)}


def native_projection(protocol, expected_session, event, packet):
    if protocol == "v1":
        packet = packet.get("payload", packet)
    fields = packet.get("properties", packet.get("data", {}))
    if packet.get("type") not in ("message.part.delta", "session.text.delta"):
        return None
    if fields.get("sessionID") != expected_session or fields.get("field", "text") != "text":
        return None
    message = fields.get("messageID", fields.get("assistantMessageID"))
    if not message:
        return None
    return protocol, message, fields.get("delta", "")


def app_projection(key_to_protocol, event, packet):
    if event not in ("text", "text-delta"):
        return None
    if packet.get("key") not in key_to_protocol:
        return None
    return key_to_protocol[packet["key"]], packet["id"], packet.get("delta", packet.get("text", ""))


class ConnectionFactory:
    def __init__(self, instance, seeded):
        self.instance = instance
        self.keys = {m["key"]: protocol for protocol, m in seeded.items()}
        self.path = "/api/events?" + urlencode([("multiplex", 1), ("textDelta", 1), *[("session", k) for k in self.keys]])
        access = json.loads((instance.ROOT / "access.json").read_text())
        assert access.get("Public") == 0, "SSE benchmark requires private loopback access"
        self.port = access["Local"]

    def gateway(self):
        return http.client.HTTPConnection("127.0.0.1", self.port, timeout=5), self.path, {
            "Cookie": self.instance.gateway_cookie(),
        }

    def daemon(self):
        return self.instance.DaemonConnection("daemon", timeout=5), self.path, {}

    @contextlib.contextmanager
    def stalled(self):
        conn, path, headers = self.gateway()
        response = None
        try:
            conn.connect()
            connection = conn.sock
            connection.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 4096)
            conn.request("GET", path, headers=headers)
            response = conn.getresponse()
            assert response.status == 200
            yield connection
        finally:
            if response is not None:
                response.close()
            conn.close()


def proc_sample(pid):
    proc = Path("/proc") / str(pid)
    stat = proc.joinpath("stat").read_text().rsplit(")", 1)[1].split()
    rss = next(line for line in proc.joinpath("status").read_text().splitlines() if line.startswith("VmRSS:"))
    pss = next(line for line in proc.joinpath("smaps_rollup").read_text().splitlines() if line.startswith("Pss:"))
    return {"pid": pid, "pss_kib": int(pss.split()[1]), "rss_kib": int(rss.split()[1]), "fds": len(list(proc.joinpath("fd").iterdir())),
            "cpu_ms": 1000 * (int(stat[11]) + int(stat[12])) / os.sysconf("SC_CLK_TCK")}


def sample_processes(instance, original):
    root = instance.ROOT
    identities = json.loads((root / "daemon.pid").read_text()), json.loads((root / "gateway.pid").read_text())
    # The Gateway is deliberately replaced. The Daemon and providers must
    # keep their original identities, which we also recheck over IPC at each
    # recovery and at the end. Don't fetch every session just to read a PID.
    assert identities[0]["pid"] == original[0], "Daemon changed during streaming"
    processes = {"daemon": identities[0]["pid"], "gateway": identities[1]["pid"]}
    processes.update({name: pid for name, pid, _ in original[2]})
    return {role: proc_sample(pid) for role, pid in processes.items()}


def record_runtime(instance, workspace, samples, observers):
    """Write counters only. Keep the series even if the long run is interrupted."""
    path = "/api/workspaces/" + quote(workspace, safe="") + "/insights/performance?delta=1"
    # Use the same busy/total tick definition as progress-latency.py.
    with Path("/proc/stat").open() as stats:
        user, nice, system, idle, _, irq = map(int, stats.readline().split()[1:7])
    busy = user + nice + system + irq
    measurement = {
        "timestamp": time.time(), "busy_ticks": busy, "total_ticks": busy + idle,
        "process": {role: {k: v for k, v in item.items() if k != "pid"} for role, item in samples.items()},
        "streams": {name: observer.counts() for name, observer in observers.items()},
    }
    try:
        rows = dict(instance.daemon_json(path)["messages"][-1]["updateDataModel"]["value"])
        measurement.update(goroutines=int(rows["Goroutine"]), heap_mib=float(rows["사용 중인 Go 힙"].split()[0]),
                           sessions=int(rows["전체 세션"]), events=int(rows["재생 버퍼 이벤트"]))
    except TimeoutError:
        # An optional sample must not end the stream before we can check
        # for data loss. Report the missing measurement, never a zero.
        measurement["error"] = "TimeoutError"
    with (instance.ROOT / "measured.jsonl").open("a") as telemetry:
        print(json.dumps(measurement), file=telemetry)
    return "error" in measurement


def summarize_samples(samples):
    return {role: {
        "rss_kib": percentiles([sample[role]["rss_kib"] for sample in samples]),
        "pss_kib": percentiles([sample[role]["pss_kib"] for sample in samples]),
        "peak_fds": max(sample[role]["fds"] for sample in samples),
        "cpu_ms_deltas": round(sum(
            max(0, new[role]["cpu_ms"] - old[role]["cpu_ms"])
            # Pairs of neighbours: the shifted copy is one shorter by design.
            for old, new in zip(samples, samples[1:], strict=False) if new[role]["pid"] == old[role]["pid"]
        ), 2),
    } for role in samples[0]}


def gateway_overflow(factory, old_cursor):
    conn, path, headers = factory.gateway()
    headers["Last-Event-ID"] = old_cursor
    try:
        conn.request("GET", path, headers=headers)
        stream = conn.getresponse()
        assert stream.status == 200
        for _ in range(4):
            line = stream.readline()
            if line.startswith(b"event: "):
                return line.strip().split()[1] == b"snapshot"
        return False
    finally:
        conn.close()


def reconnect_native_monitor(instance, factory, seeded):
    original = instance.identities()
    paths = {p: "/ipc/test-model/native-events?" + urlencode({
        "provider": row["key"].split("~", 1)[0], "epoch": row["epoch"],
    }) for p, row in seeded.items()}

    # The explicitly enabled test control is still Unix-only even for a
    # paired local client with a correct origin.
    connection, _, headers = factory.gateway()
    try:
        headers["Origin"] = f"http://127.0.0.1:{factory.port}"
        connection.request("POST", paths[next(iter(VERSIONS))], headers=headers)
        with connection.getresponse() as response:
            assert response.status != 204, "A Gateway client reached the IPC test route"
            response.read()
    finally:
        connection.close()

    def exercise(protocol):
        path = paths[protocol]
        before = instance.daemon_json(path)
        assert before["connected"] and before["opens"] > 0 and before["reconciliations"] > 0
        start = time.monotonic()
        status, _ = instance.daemon_request(path, method="POST")
        assert status == 204
        assert not instance.daemon_json(path)["connected"], "Native upstream subscription was not canceled"
        def recovered():
            now = instance.daemon_json(path)
            return now if now["connected"] and now["opens"] == before["opens"] + 1 and now["reconciliations"] > before["reconciliations"] else None
        now = instance.wait_until(recovered, timeout=6, message="Native upstream SSE and REST reconciliation did not recover")
        return {"reopen_and_rest_ms": round((time.monotonic()-start)*1000, 2),
                "opens_before": before["opens"], "opens_after": now["opens"],
                "reconciliations_before": before["reconciliations"], "reconciliations_after": now["reconciliations"]}

    with concurrent.futures.ThreadPoolExecutor(2) as pool:
        result = dict(zip(VERSIONS, pool.map(exercise, VERSIONS), strict=True))
    assert instance.identities() == original, "Native upstream reconnection changed a provider or Daemon identity"
    return result


def verify_history(instance, seeded, prompt, output):
    def verify(m):
        path = "/api/sessions/" + quote(m["key"], safe="") + "/messages"
        start = time.monotonic()
        pages = []
        seen = set()
        cursor = ""
        while True:
            params = {"limit": 100}
            if cursor:
                params["cursor"] = cursor
            result = instance.gateway_json(path + "?" + urlencode(params))
            assert result["epoch"] == m["epoch"] and not result.get("offline")
            pages.append(result["messages"])
            cursor = result.get("older", "")
            if not cursor:
                break
            assert cursor not in seen and len(pages) < len(m["ids"]) + 3
            seen.add(cursor)
        rows = [row for page in reversed(pages) for row in page]
        ids = [row["id"] for row in rows]
        assert ids[:-2] == m["ids"] and len(set(ids)) == len(m["ids"]) + 2, f"history ID sequence mismatch: {len(rows)} visible"
        assert rows[-2]["role"] == "user" and rows[-2]["text"] == prompt
        assert rows[-1]["role"] == "assistant" and rows[-1]["text"] == output, f"canonical output mismatch: {len(rows[-1]['text'])} characters"
        return {"visible_messages": len(rows), "pages": len(pages),
                "full_history_ms": round((time.monotonic() - start) * 1000, 2)}
    return verify


def observer_difference(before, after, protocol):
    earlier = before.markers[protocol]
    return percentiles([time - earlier[ordinal] for ordinal, time in after.markers[protocol].items() if ordinal in earlier])


def native_connection(item, protocol):
    u = item["native"]
    return http.client.HTTPConnection("127.0.0.1", u.port, timeout=30), (
        "/global/event" if protocol == "v1" else "/api/event"
    ), u.headers.copy()


def run_measurement(root, instance, seeded, data, model, args, control):
    factory = ConnectionFactory(instance, seeded)
    conversions = lambda kind, packet: app_projection(factory.keys, kind, packet)
    observers = {
        "daemon": SSEObserver("daemon", factory.daemon, conversions),
        "gateway": SSEObserver("gateway", factory.gateway, conversions),
        **{protocol: SSEObserver(
            protocol, lambda p=protocol: native_connection(seeded[p], p),
            lambda kind, packet, p=protocol: native_projection(p, seeded[p]["session"], kind, packet),
            native=True,
        ) for protocol in VERSIONS},
    }
    original = instance.identities()
    baseline = sample_processes(instance, original)
    terminal_path = lambda item: "/api/workspaces/" + quote(item["workspace"], safe="") + "/terminals"
    for item in seeded.values():
        assert not instance.daemon_json(terminal_path(item))["items"]
    children = []
    samples = []
    runtime_timeouts = 0
    app_gaps = []
    overload_observed = False
    stalled_bytes = 0
    outage = None
    direct_restart = False
    upstream_restart = None
    last_stats = -60
    try:
        for observer in observers.values():
            observer.start()
        for observer in observers.values():
            assert observer.ready.wait(16), f"{observer.name} first SSE connection unavailable"
        instance.wait_until(lambda: observers["gateway"].cursor, timeout=10, message="No initial Gateway cursor")
        old_cursor = observers["gateway"].cursor
        with factory.stalled() as slow_reader:
            # Native batches model deltas. Fill the replay window before measuring
            # the model so eviction does not depend on token or scheduler timing.
            project = next(row for row in instance.daemon_json("/api/state")["projects"]
                           if any(ws["id"] == seeded[next(iter(VERSIONS))]["workspace"] for ws in row["workspaces"]))
            for _ in range(32):
                for i in range(128):
                    instance.daemon_json("/api/projects/" + project["id"], {"favorite": bool(i % 2)}, method="PATCH")
                if gateway_overflow(factory, old_cursor):
                    overload_observed = True
                    break
            assert overload_observed, "Old Gateway cursor never returned a reset snapshot"
            stalled_bytes = struct.unpack("I", fcntl.ioctl(slow_reader, termios.FIONREAD, struct.pack("I", 0)))[0]
            assert stalled_bytes >= 1024, "Slow subscriber has no unread backlog"
            requests = {}
            def submit(protocol):
                start = wall_ms()
                key = quote(seeded[protocol]["key"], safe="")
                instance.daemon_json(f"/api/sessions/{key}/prompt", {"text": model.prompt[protocol]})
                requests[protocol] = {"start_wall_ms": start, "ack_ms": round(wall_ms()-start, 2)}
            with concurrent.futures.ThreadPoolExecutor(2) as pool:
                list(pool.map(submit, VERSIONS))
            instance.wait_until(lambda: len(data.model) == 2, timeout=45, message="Both Native model requests did not start")
            for observer in (observers["daemon"], observers["gateway"]):
                instance.wait_until(lambda o=observer: all(o.markers[p] for p in VERSIONS), timeout=30, message=f"Both streams missing on {observer.name}")
            if args.browser_checkout and not args.browser_soak_only:
                command = ["pnpm", "-C", str(args.browser_checkout / "web"), "exec", "playwright", "test", "performance.pw.ts", "--output", str(root / "playwright")]
                env = dict(os.environ, EZ_CODE_PERF="1", EZ_CODE_PERF_TRACE="1", TMPDIR=os.fspath(root / "browser-tmp"))
                if args.bounded:
                    env["EZ_CODE_PERF_EXPECT_BOUNDED"] = "1"
                with (root / "browser-performance.log").open("wb") as log:
                    children.append(subprocess.Popen(command, env=env, stdout=log, stderr=subprocess.STDOUT))
            probe = args.browser_checkout and (args.browser_checkout / "web/tests/native-soak-browser.mjs")
            if args.browser_soak:
                assert probe and probe.is_file(), "Browser soak driver is missing"
                with (root / "browser-soak.log").open("wb") as log:
                    env = dict(os.environ, TMPDIR=os.fspath(root / "browser-tmp"))
                    children.append(subprocess.Popen(["node", probe], cwd=probe.parents[1], env=env, stdout=log, stderr=subprocess.STDOUT))
            start = data.stream_start
            assert start is not None
            since = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(max(row["sent"][0] for row in data.model.values()) / 1000))
            print(f"Both original model responses active from {since}, target overlap {args.duration:.0f}s", flush=True)
            while not all("complete" in row for row in data.model.values()):
                now = time.monotonic()
                elapsed = now - start
                assert not data.errors, data.errors
                assert elapsed < args.duration + 45, "Streaming model exceeded verification deadline"
                if elapsed - last_stats >= args.telemetry_interval:
                    samples.append(sample_processes(instance, original))
                    if args.track_runtime:
                        if record_runtime(instance, seeded[next(iter(VERSIONS))]["workspace"], samples[-1], observers):
                            runtime_timeouts += 1
                            print(f"Daemon performance sample timed out at {elapsed:.1f}s", flush=True)
                    last_stats = elapsed
                if not direct_restart and elapsed >= args.duration * .38:
                    opens = observers["daemon"].opens
                    observers["daemon"].disconnect.set()
                    instance.wait_until(lambda: observers["daemon"].opens > opens, timeout=15, message="Daemon SSE resume missed")
                    direct_restart = True
                if args.native_reconnect and upstream_restart is None and elapsed >= args.duration * .52:
                    upstream_restart = reconnect_native_monitor(instance, factory, seeded)
                    print(f"Both Native upstream SSE monitors reopened and reconciled REST at {elapsed:.1f}s", flush=True)
                if outage is None and elapsed >= args.duration * .72:
                    if args.browser_soak:
                        assert (root / "browser-soak-ready").exists(), "Chromium split streams did not open before outage"
                    before = {p: len(observers["gateway"].markers[p]) for p in VERSIONS}
                    gateway_opens = observers["gateway"].opens
                    time_down = wall_ms()
                    instance.kill_gateway()
                    time.sleep(args.outage_seconds)
                    control("start")
                    instance.wait_until(lambda: observers["gateway"].opens > gateway_opens and
                        all(len(observers["gateway"].markers[p]) > before[p] for p in VERSIONS),
                        timeout=18, message="Gateway reconnect did not resume both sessions")
                    assert instance.identities() == original, "Provider/Daemon process identity changed during Gateway outage"
                    outage = {"elapsed_s": round(elapsed, 2), "through_first_resumed_stream_ms": round(wall_ms()-time_down, 2)}
                    print(f"Gateway resumed both streams at {elapsed:.1f}s", flush=True)
                if elapsed >= 0 and (not app_gaps or elapsed - app_gaps[-1]["time_s"] >= 60):
                    app_gaps.append({"time_s": round(elapsed, 2), "observed": {
                        p: len(observers["daemon"].markers[p]) for p in VERSIONS}})
                    print(f"Elapsed streaming {elapsed:.1f}s", flush=True)
                time.sleep(min(1, args.pace / 2))

            assert outage and direct_restart and overload_observed, "Recovery scenarios did not complete"
            assert not args.native_reconnect or upstream_restart, "Native upstream recovery did not complete"
        assert data.calls == dict.fromkeys(VERSIONS,1), "Native model invocations were duplicated"
        expected = len(data.schedule())
        ordinals = set(range(expected))
        result = "".join(data.output(i) for i in range(expected))
        def final_text_available():
            for p in VERSIONS:
                key = quote(seeded[p]["key"], safe="")
                rows = instance.gateway_json(f"/api/sessions/{key}/messages?limit=6")["messages"]
                if len(rows) < 2 or rows[-1]["text"] != result:
                    return False
            return True
        instance.wait_until(final_text_available, timeout=30, message="Final Native output not visible through Gateway")
        overlap = min(row["complete"] for row in data.model.values()) - max(row["first_output"] for row in data.model.values())
        assert overlap >= args.duration, "Both real Native streams did not overlap for the requested wall time"
        for p in VERSIONS:
            assert data.model[p]["sent"].keys() == ordinals, (p, "Model output schedule mismatch")
            assert data.model[p]["complete"] - data.model[p]["first_output"] >= args.duration, "Measured Native stream ran shorter than requested"
        assert instance.identities() == original and not data.errors
        with concurrent.futures.ThreadPoolExecutor(2) as pool:
            history = dict(zip(VERSIONS, pool.map(
                lambda p: verify_history(instance, seeded, model.prompt[p], result)(seeded[p]), VERSIONS), strict=True))
        (root / "browser-soak-stop").touch()
        for proc in children:
            assert proc.wait(timeout=40) == 0, "Browser benchmark failed"
        # Collect history and the browser's independent observations even
        # when an observer missed part of a long run. Log no payloads.
        for p in VERSIONS:
            for name in ("daemon", "gateway", p):
                observer = observers[name]
                assert not observer.error, (name, observer.error)
                assert len(observer.message_ids[p]) == 1, (name, p, "assistant ID changed")
                seen = set(observer.markers[p])
                assert seen == ordinals, (
                    name, p, "indexed stream text mismatch", observer.counts(), "expected", expected,
                    "first differences", sorted(seen ^ ordinals)[:20])
    finally:
        data.cancel.set()
        for observer in observers.values():
            observer.close()
        for observer in observers.values():
            if observer.thread.is_alive():
                observer.thread.join(timeout=32 if observer.name in VERSIONS else 12)
        for proc in children:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(8)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()
    time.sleep(12)
    assert instance.identities() == original, "Provider/Daemon changed after closing the streams"
    settled = sample_processes(instance, original)
    assert all(not observer.thread.is_alive() for observer in observers.values()), "A benchmark SSE subscription did not close"
    for item in seeded.values():
        assert not instance.daemon_json(terminal_path(item))["items"]
    for role in settled:
        assert settled[role]["fds"] <= baseline[role]["fds"] + args.fd_tolerance, (role, settled[role]["fds"], baseline[role]["fds"])
    summary = {
        "native_versions": VERSIONS,
        "schema": 1, "fixture": {"sessions": args.sessions, "messages_per_long_session": args.messages, "root_files": args.files},
        "cold_search_after_seed_seconds": args.cold_search,
        "stream_duration_seconds": {p: round(data.model[p]["complete"] - data.model[p]["first_output"], 3) for p in VERSIONS},
        "simultaneous_stream_duration_seconds": round(overlap, 3),
        "started_utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(max(row["sent"][0] for row in data.model.values()) / 1000)),
        "ended_utc": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(min(row["sent"][expected-1] for row in data.model.values()) / 1000)),
        "daemon_binary_sha256": file_sha256(root / "build/ez-code"),
        "stream": {"pace_seconds": args.pace, "burst_per_provider": args.burst, "tokens_per_provider": expected, "output_bytes": len(result.encode())},
        "outage": outage, "daemon_resume": direct_restart, "buffer_overflow_reset": overload_observed,
        "native_upstream_resume": upstream_restart,
        "slow_reader_unread_bytes_at_overflow": stalled_bytes, "idle_terminals_before_and_after": 0,
        "model_calls": dict(data.calls), "history": history, "resource_samples": len(samples), "resources": summarize_samples(samples),
        "runtime_timeouts": runtime_timeouts,
        "idle_fds_before": {role: sample["fds"] for role, sample in baseline.items()},
        "idle_fds_after": {role: sample["fds"] for role, sample in settled.items()},
        "seed_seconds": {p: round(seeded[p]["seed_seconds"], 2) for p in VERSIONS},
        "prompt": {p: {
            "ack_ms": requests[p]["ack_ms"],
            "to_model_ms": round(data.model[p]["start_wall_ms"]-requests[p]["start_wall_ms"], 2),
        } for p in VERSIONS},
        "subscriptions": {name: observer.summary(data.model) for name, observer in observers.items()},
        "progress": app_gaps,
    }
    summary["stage_observer_deltas_ms"] = {
        p: {
            "native_to_daemon": observer_difference(observers[p], observers["daemon"], p),
            "daemon_to_gateway": observer_difference(observers["daemon"], observers["gateway"], p),
        } for p in VERSIONS
    }
    if args.browser_checkout and not args.browser_soak_only:
        summary["browser_performance"] = json.loads((root / "browser-performance.json").read_text())
    browser = root / "browser-soak.json"
    if args.browser_soak:
        captured = json.loads(browser.read_text())
        for p in VERSIONS:
            seen = set(map(int, captured["received"][p]))
            assert seen == ordinals, (p, "Chromium stream marker mismatch", len(seen), expected)
        summary["browser_soak"] = {
            "opens": captured["opens"], "errors": captured["errors"], "providers": {
                p: browser_delivery(captured["received"][p], data.model[p]["sent"]) for p in VERSIONS
            }}
    (root / "native-soak-summary.json").write_text(json.dumps(summary, indent=2) + "\n")
    print(json.dumps(summary, indent=2), flush=True)


def record_owned_processes(instance):
    root = instance.ROOT
    processes = set()
    candidates = []
    for role in ("daemon", "gateway"):
        try:
            row = json.loads((root / (role + ".pid")).read_text())
        except FileNotFoundError:
            continue
        candidates.append(row["pid"])
    try:
        candidates.extend(p["pid"] for p in instance.daemon_json("/api/state")["providers"] if p["pid"] > 0)
    except (OSError, RuntimeError, http.client.HTTPException):
        pass
    for pid in candidates:
        try:
            start = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[19]
        except FileNotFoundError:
            continue
        processes.add((pid, start))
    return processes


def owned_processes_gone(processes):
    for pid, start in processes:
        try:
            stat = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()
        except FileNotFoundError:
            continue
        if stat[19] == start and stat[0] != "Z":
            return False
    return True


def file_sha256(path):
    with path.open("rb") as data:
        return hashlib.file_digest(data, "sha256").hexdigest()


def main(args):
    root = prepare_root(args)
    instance = load_script(args.checkout / "scripts/instance.py", "instance")
    sys.modules["instance"] = instance
    attention = load_script(args.checkout / "scripts/attention-test.py", "attention_fixture")
    history = load_script(args.checkout / "scripts/history-test.py", "history_fixture")
    measure = Measurements(args.duration, args.pace, args.burst, args.native_reconnect, args.output_bytes)
    if len(measure.schedule()) * len(token_text(0)) > 256 << 10:
        raise SystemExit("The configured output would exceed the Daemon 256 KiB live preview")
    def control(command):
        subprocess.run([args.checkout / "scripts/dev", command], cwd=args.checkout, check=True)
    model = ThreadingHTTPServer(("127.0.0.1", 0), FixtureModel)
    model.measurements = measure
    model.prompt = {p: f"Run isolated indexed streaming fixture {p}." for p in VERSIONS}
    configure_model(root, model.server_port, attention)
    thread = threading.Thread(target=model.serve_forever, daemon=True)
    thread.start()
    started = time.monotonic()
    processes = set()
    try:
        control("start")
        instance.wait_until(lambda: attention.providers_ready(every_pin=False), timeout=90,
                            message="Pinned Native providers did not become ready")
        processes.update(record_owned_processes(instance))
        print(f"Native providers ready in {time.monotonic()-started:.2f}s", flush=True)
        configs = {p["id"]: p["id"].removeprefix("provider-") for p in json.loads((root / "providers.json").read_text())}
        providers = {configs[p["id"]]: p for p in instance.daemon_json("/api/state")["providers"]}
        assert {p: item["version"] for p, item in providers.items()} == VERSIONS
        seeded = seed_native(root, instance, history, providers, args)
        search_start = time.monotonic()
        expected = {item["key"] for item in seeded.values()}
        def cold_matches():
            found = instance.daemon_json("/api/search?q=000000")
            return expected == {hit["session"] for hit in (found.get("messages") or [])}
        instance.wait_until(cold_matches, timeout=180, message="Unread oldest messages not searchable in both sessions")
        args.cold_search = round(time.monotonic()-search_start, 2)
        print(f"Oldest marker searchable on both Native histories after {args.cold_search}s (no browser history reads)", flush=True)
        run_measurement(root, instance, seeded, measure, model, args, control)
    finally:
        measure.cancel.set()
        try:
            try:
                processes.update(record_owned_processes(instance))
            finally:
                control("stop-all")
            if processes:
                instance.wait_until(lambda: owned_processes_gone(processes), timeout=12, message="A fixture process survived cleanup")
        finally:
            model.shutdown()
            model.server_close()
            thread.join(5)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--checkout", type=Path, default=Path(__file__).resolve().parents[1])
    parser.add_argument("--browser-checkout", type=Path)
    parser.add_argument("--native-reconnect", action="store_true", help="Test Provider event reconnect through private Daemon control")
    parser.add_argument("--output-bytes", type=int, default=0, help="Pad the indexed response with Korean text to the exact UTF-8 byte length")
    parser.add_argument("--browser-soak", action="store_true", help="Monitor actual app Chromium EventSource across Gateway outage")
    parser.add_argument("--browser-soak-only", action="store_true", help="Skip split input performance while running browser reconnect probe")
    parser.add_argument("--binary", type=Path)
    parser.add_argument("--web", type=Path)
    parser.add_argument("--duration", type=float, default=3600, help="actual monotonic duration for each active stream")
    parser.add_argument("--pace", type=float, default=2.0)
    parser.add_argument("--burst", type=int, default=520)
    parser.add_argument("--outage-seconds", type=float, default=4.0)
    parser.add_argument("--telemetry-interval", type=float, default=10)
    parser.add_argument("--track-runtime", action="store_true", help="Sample Daemon performance, process and host counters in measured.jsonl")
    parser.add_argument("--sessions", type=int, default=100)
    parser.add_argument("--messages", type=int, default=5000)
    parser.add_argument("--files", type=int, default=1100)
    parser.add_argument("--history-pages", type=int, default=12)
    parser.add_argument("--tree-pages", type=int, default=8)
    parser.add_argument("--sample-ms", type=int, default=3000)
    parser.add_argument("--fd-tolerance", type=int, default=8)
    parser.add_argument("--bounded", action="store_true")
    parser.add_argument("--providers", choices=("dual-v2", "v2"), default="dual-v2")
    args = parser.parse_args()
    VERSIONS = selected_versions(args.providers)
    args.checkout = args.checkout.resolve()
    if args.browser_checkout:
        args.browser_checkout = args.browser_checkout.resolve()
    assert not args.browser_soak or args.browser_checkout, "Browser soak requires --browser-checkout"
    assert args.duration >= 45 and .1 <= args.pace <= 5 and args.burst >= 300
    assert 2 <= args.sessions <= 100 and args.sessions % 2 == 0 and (2 <= args.messages <= 5000 and args.messages % 2 == 0)
    assert 0 < args.outage_seconds < args.duration * .12
    signal.signal(signal.SIGTERM, lambda *_: sys.exit("Terminated isolated fixture"))
    main(args)
