#!/usr/bin/env python3
"""Send the usage export to the official OpenTelemetry Collector, and end Native in the middle of a response.

The Collector is otelcol 0.167.0 of the core distribution for linux/amd64,
pinned by the SHA-256 its release publishes for the archive and by that of
the binary in it. It is downloaded into the instance root (or read from the
archive EZ_CODE_TEST_OTELCOL names, checked against the same hash) and runs
on 127.0.0.1 with its OTLP/HTTP receiver and a file exporter for each signal.
With the export pointed at it, on every pinned Native binary:

- a fixture turn reaches the Collector as the spans the ledger owes, decoded
  by the Collector itself: the response's GenAI inference span under the
  turn's invoke_agent span;
- a second turn is cut: the fixture model calls Native's read tool, then
  holds its answer after the first words while a browser read stores the open
  response. The finished tool-call response's span reaches the Collector, the
  turn's does not. The Native serve process is then killed (after checking it
  is the one this instance recorded) and the Daemon starts it again. No pinned
  binary finishes the cut answer after that, so its ledger row stays open
  with no usage; the Daemon reads the run as cut, and once the session is
  known idle and has settled the turn's span goes out once, ending at the
  tool-call response, with the read call's execute_tool span under it and no
  span for the cut answer;
- the Collector writes no metrics or logs (the export sends traces only), the
  Daemon counts exactly the spans the Collector wrote as exported, and nothing
  a prompt, path or tool argument holds reaches it.
"""

import hashlib
import importlib.util
import json
import os
import platform
import signal
import socket
import subprocess
import tarfile
import time
import urllib.request
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import ISOLATED, ROOT, accepted, daemon_json, wait_until

SCRIPTS = Path(__file__).resolve().parent


def load(name, filename):
    spec = importlib.util.spec_from_file_location(name, SCRIPTS / filename)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


usage_test = load("usage_test", "usage-test.py")
recovery = load("self_recovery_test", "self-recovery-test.py")
Native = usage_test.Native
otlp_id = usage_test.otlp_id
registry_rows = usage_test.registry_rows

OTELCOL_VERSION = "0.167.0"
OTELCOL_ARCHIVE = f"otelcol_{OTELCOL_VERSION}_linux_amd64.tar.gz"
OTELCOL_URL = f"https://github.com/open-telemetry/opentelemetry-collector-releases/releases/download/v{OTELCOL_VERSION}/{OTELCOL_ARCHIVE}"
# The release's own otelcol_0.167.0_linux_amd64.tar.gz.sha256, and the binary in that archive.
OTELCOL_ARCHIVE_SHA256 = "e8a6ff7207221f7db70772c3eb9fdacee8d90153c8809fb34cfc2bf3037b02b2"
OTELCOL_BINARY_SHA256 = "dff957fc7b30ba9dbd778cb2703338c8fdf002b31b07d5b4b5fdc5b79f99d449"
OTELCOL_ARCHIVE_LIMIT = 128 << 20

FIRST_WORDS = "데모 작업을 시작했습니다"  # the fixture model's first chunk


def sha256(path):
    digest = hashlib.sha256()
    with open(path, "rb") as source:
        for block in iter(lambda: source.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


def collector_binary(directory):
    """otelcol from the pinned release archive, checked before and after it is unpacked."""
    assert platform.system() == "Linux" and platform.machine() in ("x86_64", "amd64"), (
        "The pinned Collector is the linux/amd64 build",
        platform.machine(),
    )
    named = os.environ.get("EZ_CODE_TEST_OTELCOL")
    if named:
        archive = Path(named)
    else:
        archive = directory / OTELCOL_ARCHIVE
        started = time.monotonic()
        with urllib.request.urlopen(OTELCOL_URL, timeout=60) as response, open(archive, "xb") as target:
            size = 0
            while block := response.read(1 << 20):
                size += len(block)
                assert size <= OTELCOL_ARCHIVE_LIMIT, "The Collector archive is larger than any release of it"
                target.write(block)
        print(f"otelcol: downloaded {OTELCOL_ARCHIVE} ({size} bytes) in {time.monotonic() - started:.0f}s", flush=True)
    assert sha256(archive) == OTELCOL_ARCHIVE_SHA256, f"{archive} is not the pinned Collector release"
    binary = directory / "otelcol"
    with tarfile.open(archive, "r:gz") as bundle:
        member = bundle.getmember("otelcol")
        assert member.isfile(), member
        with bundle.extractfile(member) as source, open(binary, "xb") as target:
            while block := source.read(1 << 20):
                target.write(block)
    binary.chmod(0o700)
    assert sha256(binary) == OTELCOL_BINARY_SHA256, "The unpacked Collector is not the pinned binary"
    if not named:
        archive.unlink()
    return binary


class Collector:
    """The official Collector, receiving OTLP/HTTP on loopback and writing each signal to a file."""

    def __init__(self, binary, directory):
        self.files = {signal_: directory / f"{signal_}.jsonl" for signal_ in ("traces", "metrics", "logs")}
        self.log = directory / "otelcol.log"
        self.process = None
        for _ in range(3):
            with socket.socket() as probe:
                probe.bind(("127.0.0.1", 0))
                self.port = probe.getsockname()[1]
            config = directory / "config.yaml"
            config.write_text(self.config())
            with open(self.log, "ab") as log:
                # No environment of the harness: nothing in the config refers to one.
                self.process = subprocess.Popen(
                    [str(binary), "--config=file:" + str(config)], stdin=subprocess.DEVNULL, stdout=log, stderr=log, env={}, cwd=directory
                )
            try:
                started = wait_until(self.started, timeout=30, message="The Collector did not start")
            except AssertionError:
                self.stop()
                raise
            if started == "ready":
                return
            # It ended, as when another program took the port first: try another.
        raise AssertionError("The Collector did not start: " + self.log.read_text()[-2000:])

    def config(self):
        exporters = "".join(f"  file/{name}:\n    path: {json.dumps(str(path))}\n" for name, path in self.files.items())
        pipelines = "".join(f"    {name}:\n      receivers: [otlp]\n      exporters: [file/{name}]\n" for name in self.files)
        return (
            "receivers:\n  otlp:\n    protocols:\n      http:\n"
            f"        endpoint: 127.0.0.1:{self.port}\n"
            "exporters:\n" + exporters + "service:\n"
            # Its own metrics would listen on another port; nothing reads them.
            "  telemetry:\n    metrics:\n      level: none\n"
            "  pipelines:\n" + pipelines
        )

    def started(self):
        if self.process.poll() is not None:
            return "ended"
        return "Everything is ready" in self.log.read_text() and "ready"

    def stop(self):
        if self.process and self.process.poll() is None:
            self.process.send_signal(signal.SIGTERM)
            try:
                self.process.wait(timeout=30)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait(timeout=10)
                raise AssertionError("The Collector did not stop on SIGTERM") from None
        return self.process.returncode if self.process else None

    def lines(self, name):
        """The complete JSON lines the Collector wrote for a signal."""
        try:
            raw = self.files[name].read_bytes()
        except FileNotFoundError:
            return [], b""
        complete = raw[: raw.rfind(b"\n") + 1]
        return [json.loads(line) for line in complete.splitlines() if line.strip()], complete

    def spans(self):
        found = []
        for batch in self.lines("traces")[0]:
            for resource in batch["resourceSpans"]:
                names = {a["key"]: a["value"]["stringValue"] for a in resource["resource"]["attributes"]}
                assert names["service.name"] == "ez-code" and set(names) == {"service.name", "service.version"}, names
                for scope in resource["scopeSpans"]:
                    assert scope["scope"]["name"] == "ez-code", scope["scope"]
                    for span in scope["spans"]:
                        # The Collector writes an empty status on every span
                        # it was sent without one.
                        if span.get("status") == {}:
                            span = {key: value for key, value in span.items() if key != "status"}
                        found.append(span)
        return found


def span_ids(collector):
    return {span["spanId"] for span in collector.spans()}


def telemetry_status():
    return daemon_json("/api/diagnostics")["telemetry"]


def answer_permissions(key, answered):
    for item in daemon_json("/api/attention?" + urlencode({"session": key}))["items"]:
        if item["kind"] == "permission" and item["id"] not in answered and item["status"] == "pending" and "once" in item["decisions"]:
            path = f"/api/sessions/{quote(key, safe='')}/attention/permission/{quote(item['id'], safe='')}"
            daemon_json(path, {"epoch": item["epoch"], "version": item["version"], "action": "once"})
            answered.append(item["id"])


def native_items(native, key):
    """The session's messages as Native keeps them, oldest first."""
    sid = key.split("~", 1)[1]
    return list(reversed(native.request("GET", native.messages(sid) + "?limit=100&order=desc")))


def ledger(key):
    rows = registry_rows(
        "SELECT message_id, parent_message, completed, input+output+reasoning+cache_read+cache_write FROM usage_ledger WHERE session = ?", key
    )
    return {message: {"parent": parent, "completed": completed, "tokens": tokens} for message, parent, completed, tokens in rows}


def expected_turn(session, turn):
    """The invoke_agent span the Daemon owes for a turn whose responses may
    still be open: times, conversation and agent from the completed rows,
    the end from the latest completion (internal/ade/telemetry.go turnsOwed)."""
    members = [
        row
        for row in registry_rows("SELECT message_id, parent_message, native, agent, created, completed FROM usage_ledger WHERE session = ?", session)
        if (row[1] or row[0]) == turn
    ]
    done = [row for row in members if row[5] > 0]
    assert done, (session, turn, members)
    agents = {row[3] for row in done}
    agent = agents.pop() if len(agents) == 1 else ""
    created = min(row[4] for row in done)
    attributes = {"gen_ai.operation.name": "invoke_agent", "gen_ai.conversation.id": max(row[2] for row in done)}
    name = "invoke_agent"
    if agent:
        name += " " + agent
        attributes["gen_ai.agent.name"] = agent
    return {
        "traceId": otlp_id(16, "trace", session, turn),
        "spanId": otlp_id(8, "turn", session, turn),
        "name": name,
        "kind": 1,
        "startTimeUnixNano": str(created * 1_000_000),
        "endTimeUnixNano": str(max(max(row[5] for row in members), created) * 1_000_000),
        "attributes": attributes,
    }


def start_cut_turn(entry):
    """Ask for a read call and an answer the held model starts but does not finish."""
    key, workspace = entry["key"], entry["workspace"]
    target = workspace / "collector-cut-fixture.txt"
    target.write_text("usage-collector-test cut fixture\n")
    entry["before"] = {item["id"] for item in native_items(entry["native"], key)}
    entry["text"] = usage_test.TOOL_MARKER + str(target)
    entry["hidden"] = [entry["text"], str(target), str(workspace)]
    entry["answered"] = []
    daemon_json("/api/sessions/" + quote(key, safe="") + "/prompt", {"text": entry["text"]})


def mid_answer(entry):
    """The read call ended and the next response is open with its first words streamed."""
    key, version = entry["key"], entry["provider"]["version"]
    answer_permissions(key, entry["answered"])
    items = [item for item in native_items(entry["native"], key) if item["id"] not in entry["before"]]
    users = [item for item in items if item.get("type") == "user"]
    responses = [item for item in items if item.get("type") == "assistant"]
    calls = [(item, part) for item in responses for part in item.get("content") or [] if part.get("type") == "tool"]
    open_ = [item for item in responses if not (item.get("time") or {}).get("completed")]
    if len(users) != 1 or len(calls) != 1 or len(open_) != 1:
        return None
    called, part = calls[0]
    if (part.get("state") or {}).get("status") not in ("completed", "error") or open_[0]["id"] == called["id"]:
        return None
    live = daemon_json("/api/sessions/" + quote(key, safe=""))["messages"]
    if not any(m["id"] == open_[0]["id"] and FIRST_WORDS in (m.get("text") or "") for m in live):
        return None
    assert part["name"] == "read", (version, part)
    return {"user": users[0]["id"], "called": called["id"], "call": part["id"], "failed": part["state"]["status"] == "error", "cut": open_[0]["id"]}


def main():
    assert ISOLATED and os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") == "1", "Run an isolated test-stack usage mode"
    began = time.monotonic()
    directory = ROOT / "otelcol"
    directory.mkdir()
    collector = Collector(collector_binary(directory), directory)
    try:
        run(collector)
    finally:
        daemon_json("/ipc/test-model/release", method="POST")
        code = collector.stop()
    assert code == 0, ("The Collector did not exit cleanly", code, collector.log.read_text()[-2000:])
    print(f"Collector stopped cleanly; the check took {time.monotonic() - began:.0f}s", flush=True)


def run(collector):
    configs = json.loads((ROOT / "providers.json").read_text())
    configs.sort(key=lambda c: tuple(int(p) for p in c["version"].split(".")))
    providers = {p["id"]: p for p in daemon_json("/api/state")["providers"]}
    before = telemetry_status()
    settings = daemon_json("/api/telemetry", {"enabled": True, "endpoint": f"http://127.0.0.1:{collector.port}", "headers": []}, method="PUT")
    assert settings["enabled"] and settings["headers"] == [], settings
    since = settings["since"]
    print(f"otelcol {OTELCOL_VERSION} (sha256 {OTELCOL_BINARY_SHA256[:12]}…) receives the export on 127.0.0.1:{collector.port}", flush=True)

    # A finished fixture turn on each binary; its session then runs the cut turn.
    entries = []
    for config in configs:
        provider = providers[config["id"]]
        workspace = ROOT / "test-workspaces" / ("collector-" + config["id"])
        workspace.mkdir()
        project = daemon_json("/api/projects", accepted({"directory": str(workspace)}))
        native = Native(provider, config, workspace)
        key, _ = usage_test.fixture_run(provider, project, native)
        entries.append({"provider": provider, "config": config, "project": project, "workspace": workspace, "native": native, "key": key})

    # The cut turns, side by side: the model holds every answer after its first words.
    daemon_json("/ipc/test-model/hold", method="POST")
    for entry in entries:
        start_cut_turn(entry)
    for entry in entries:
        version = entry["provider"]["version"]
        entry["turn"] = wait_until(lambda entry=entry: mid_answer(entry), timeout=90, message=f"{version}: the cut turn never reached its answer")
        turn = entry["turn"]
        key = entry["key"]

        # Only a browser read stores rows while a run goes on; it gives way to
        # another write, so it is read again until the open row is there.
        def stored(key=key, turn=turn):
            daemon_json("/api/sessions/" + quote(key, safe="") + "/messages?limit=60&timeline=1")
            rows = ledger(key)
            called, cut = rows.get(turn["called"]), rows.get(turn["cut"])
            return called and cut and called["completed"] > 0 and cut["completed"] == 0 and (called, cut)

        called, cut = wait_until(stored, timeout=30, message=f"{version}: a browser read did not store the open response")
        assert called["parent"] == cut["parent"] == turn["user"] and called["tokens"] > 0 and cut["tokens"] == 0, (called, cut)
        queued = wait_until(
            lambda key=key, turn=turn: registry_rows("SELECT status FROM usage_tool_export WHERE session = ? AND call_id = ?", key, turn["call"]),
            timeout=30,
            message=f"{version}: the ended read call was not queued for the export",
        )
        assert queued == [("failed" if turn["failed"] else "succeeded",)], queued
    for entry in entries:
        key, turn = entry["key"], entry["turn"]
        wait_until(
            lambda key=key, turn=turn: otlp_id(8, "span", key, turn["called"]) in span_ids(collector),
            timeout=30,
            message=f"{entry['provider']['version']}: the finished tool-call response was not sent while its turn ran",
        )
    for entry in entries:
        key, turn = entry["key"], entry["turn"]
        held = {otlp_id(8, "turn", key, turn["user"]), otlp_id(8, "tool", key, turn["call"]), otlp_id(8, "span", key, turn["cut"])}
        assert not held & span_ids(collector), (entry["provider"]["version"], "the running turn's span went out")
    print("cut turns: read called, the answer open after its first words and stored open by a browser read; "
          "the tool-call responses reached the Collector, their turns did not", flush=True)  # fmt: skip

    # Native ends in the middle of the answers; the Daemon starts it again.
    killed = {}
    try:
        for entry in entries:
            killed[entry["provider"]["id"]] = recovery.signal_provider(entry["provider"]["id"], signal.SIGKILL)
    finally:
        daemon_json("/ipc/test-model/release", method="POST")
    for entry in entries:
        ident, version = entry["provider"]["id"], entry["provider"]["version"]
        back = recovery.running(ident, other_than=killed[ident]["pid"], timeout=60)
        assert recovery.stat(killed[ident]["pid"]) is None and back["epoch"] != killed[ident]["epoch"], (back, killed[ident])
        entry["native"] = Native(back, entry["config"], entry["workspace"])
        entry["status"] = wait_until(
            lambda key=entry["key"]: (s := usage_test.session_status(key)) and s["status"] not in ("running", "busy", "retry") and s,
            timeout=60,
            message=f"{version}: the cut session did not settle after the restart",
        )

    # No pinned binary finishes an answer its process ended in: after the
    # restart Native still holds it open (no completion, error or usage), and
    # the ledger, reading it again, keeps its row open. The Daemon reads the
    # run as cut. The turn closes once the session is known idle and has
    # settled, its span ending at the last completed response.
    for entry in entries:
        key, turn, version, status = entry["key"], entry["turn"], entry["provider"]["version"], entry["status"]
        assert status["status"] == "interrupted" and status.get("cut"), (version, status)
        wait_until(lambda project=entry["project"]: usage_test.coverage_complete(project), timeout=60, message=f"{version}: the cut session was not read again")
        cut = next(item for item in native_items(entry["native"], key) if item["id"] == turn["cut"])
        assert not (cut.get("time") or {}).get("completed") and not cut.get("error") and not any(usage_test.native_tokens(cut).values()), (
            f"{version}: Native finished the cut answer after the restart, which the pinned binaries do not do. "
            "Check how the ledger and the turn close it, then change this check",
            cut,
        )
        assert ledger(key)[turn["cut"]] == {"parent": turn["user"], "completed": 0, "tokens": 0}, (version, ledger(key)[turn["cut"]])

    for entry in entries:
        key, turn = entry["key"], entry["turn"]
        wait_until(
            lambda key=key, turn=turn: {otlp_id(8, "turn", key, turn["user"]), otlp_id(8, "tool", key, turn["call"])} <= span_ids(collector),
            timeout=60 + 2 * usage_test.TURN_SETTLE,
            message=f"{entry['provider']['version']}: the cut turn's span did not go out after the restart",
        )
    wait_until(lambda: telemetry_status()["pending"] == 0, timeout=60 + 2 * usage_test.TURN_SETTLE, message="Usage was still waiting to be exported")
    # The file exporter writes what it took once a second.
    wait_until(
        lambda: len(collector.spans()) >= telemetry_status()["exported"] - before["exported"],
        timeout=15,
        message="The Collector did not write every span the Daemon sent",
    )
    counts = check_collected(collector, since, entries)
    for entry in entries:
        print(
            f"{entry['provider']['version']}: Native left the cut answer open after the restart and the ledger kept its row open "
            "with no usage; the session reads interrupted (cut); the turn's span went out once, after the restart, ending at the "
            "tool-call response, with the read call under it and no span for the cut answer",
            flush=True,
        )

    status = telemetry_status()
    assert status["rejected"] == before["rejected"] and "lastError" not in status, status
    assert status["exported"] - before["exported"] == sum(counts.values()), (before, status, counts)
    daemon_json("/api/telemetry", {"enabled": False, "endpoint": f"http://127.0.0.1:{collector.port}", "headers": []}, method="PUT")
    print(
        f"OTLP export to the official Collector: {counts['chat']} response, {counts['turn']} turn and {counts['tool']} tool span(s) "
        "written once each as the ledger owes them; the Daemon counted them all as exported, none rejected; no metrics or logs",
        flush=True,
    )


def check_collected(collector, since, entries):
    """What the Collector wrote is what the ledger owes, each span once."""
    spans = collector.spans()
    ids = [span["spanId"] for span in spans]
    assert len(ids) == len(set(ids)), "a span was written twice"
    _, raw = collector.lines("traces")
    for entry in entries:
        for secret in entry["hidden"]:
            assert secret.encode() not in raw, ("conversation content reached the Collector", secret)
    for name in ("metrics", "logs"):
        assert collector.lines(name) == ([], b""), (name, collector.lines(name))
    rows = usage_test.exportable_rows(since)
    assert rows and all(row[4] == "demo/demo" for row in rows), rows
    chats = {span["spanId"]: span for span in map(usage_test.expected_span, rows)}
    turns = {}
    for session, message, parent, *_ in rows:
        turn = expected_turn(session, parent or message)
        turns[turn["spanId"]] = turn
    tools = {}
    for entry in entries:
        key, turn = entry["key"], entry["turn"]
        attributes = {"gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": "read", "gen_ai.tool.call.id": turn["call"]}
        if turn["failed"]:
            attributes["error.type"] = "tool_error"
        tools[otlp_id(8, "tool", key, turn["call"])] = {
            "traceId": otlp_id(16, "trace", key, turn["user"]),
            "parentSpanId": otlp_id(8, "turn", key, turn["user"]),
            "name": "execute_tool read",
            "kind": 1,
            "attributes": attributes,
            "failed": turn["failed"],
        }
        # The cut answer is no span, and its turn ends with the tool-call response.
        assert otlp_id(8, "span", key, turn["cut"]) not in chats, entry["provider"]["version"]
        ended = turns[otlp_id(8, "turn", key, turn["user"])]["endTimeUnixNano"]
        assert ended == str(ledger(key)[turn["called"]]["completed"] * 1_000_000), (entry["provider"]["version"], ended)
    seen = {"chat": set(), "turn": set(), "tool": set()}
    for span in spans:
        got = usage_test.received_span(span)
        if got["name"].startswith("chat "):
            seen["chat"].add(got["spanId"])
            assert got == chats[got["spanId"]], (got, chats.get(got["spanId"]))
        elif got["name"].startswith("invoke_agent"):
            seen["turn"].add(got["spanId"])
            assert "parentSpanId" not in got and got == turns[got["spanId"]], (got, turns.get(got["spanId"]))
        else:
            seen["tool"].add(got["spanId"])
            want = tools[got["spanId"]]
            assert got.pop("status", None) == ({"code": 2} if want["failed"] else None), got
            assert int(got["startTimeUnixNano"]) <= int(got["endTimeUnixNano"]), got
            for key in ("traceId", "parentSpanId", "name", "kind", "attributes"):
                assert got[key] == want[key], (key, got, want)
    assert seen == {"chat": set(chats), "turn": set(turns), "tool": set(tools)}, (seen, set(chats), set(turns), set(tools))
    for chat in chats.values():
        assert turns[chat["parentSpanId"]]["traceId"] == chat["traceId"], chat
    return {kind: len(found) for kind, found in seen.items()}


if __name__ == "__main__":
    main()
