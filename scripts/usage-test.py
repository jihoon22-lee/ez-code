#!/usr/bin/env python3
"""Prove the usage ledger end to end on every pinned Native binary the instance registered.

Fixture runs report deterministic non-zero usage; the ledger must equal
Native's own per-message tokens within seconds of completion. Imported
multi-day history (with a sub-agent and a session deleted afterwards) must be
bucketed per UTC day, rolled up without double counting, kept after deletion,
and stay identical across a Daemon restart after a browser read it.
"""

import contextlib
import hashlib
import http.server
import importlib.util
import json
import os
import secrets
import sqlite3
import subprocess
import threading
import time
import uuid
from datetime import datetime, timedelta, timezone
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import accepted, ISOLATED, ROOT, check_native_event_types, daemon_json, wait_until

spec = importlib.util.spec_from_file_location("history_test", Path(__file__).with_name("history-test.py"))
history_test = importlib.util.module_from_spec(spec)
spec.loader.exec_module(history_test)
Native = history_test.Native

DAY = 86_400_000
FIELDS = ("input", "output", "reasoning", "cacheRead", "cacheWrite")


class Collector:
    """A local OTLP/HTTP receiver that keeps every request it is sent."""

    def __init__(self, port=0):
        self.requests = []
        self.lock = threading.Lock()
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                raw = self.rfile.read(int(self.headers.get("Content-Length") or 0))
                with outer.lock:
                    outer.requests.append({"path": self.path, "headers": self.headers, "body": json.loads(raw), "raw": raw})
                answer = b"{}"
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(answer)))
                self.end_headers()
                self.wfile.write(answer)

            def log_message(self, *args):
                pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", port), Handler)
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def stop(self):
        self.server.shutdown()
        self.server.server_close()

    def spans(self):
        with self.lock:
            return [
                (request, span)
                for request in self.requests
                for resource in request["body"]["resourceSpans"]
                for scope in resource["scopeSpans"]
                for span in scope["spans"]
            ]


SPAN_KEYS = {"traceId", "spanId", "name", "kind", "startTimeUnixNano", "endTimeUnixNano", "attributes"}
TOOL_MARKER = "[ez-code fixture: read file] "
TURN_SETTLE = 30  # seconds without a newly completed response before a turn span goes out


def otlp_id(size, kind, *parts):
    digest = hashlib.sha256(("ez-code " + kind + "\0" + "\0".join(parts)).encode()).digest()[:size]
    if digest == bytes(size):
        digest = digest[:-1] + b"\x01"
    return digest.hex()


def registry_rows(query, *args):
    source = (ROOT / "projects.sqlite").as_uri() + "?mode=ro"
    with contextlib.closing(sqlite3.connect(source, uri=True)) as db:
        return db.execute(query, args).fetchall()


def exportable_rows(since):
    """Ledger rows the export owes the collector, read the way the Daemon selects them."""
    return registry_rows(
        """SELECT session, message_id, parent_message, native, model, created, completed,
        first_token_at, first_text_at, tool_ms, timing_source,
        input, output, reasoning, cache_read, cache_write FROM usage_ledger
        WHERE completed >= ? AND completed > 0
        AND (input+output+reasoning+cache_read+cache_write > 0 OR cost > 0)""",
        since,
    )


def turn_of(parent, message):
    return parent or message


def expected_turns(rows):
    """The invoke_agent span of every turn with an exportable response, from all of its ledger rows."""
    owed = {(row[0], turn_of(row[2], row[1])) for row in rows}
    turns = {}
    for session in {session for session, _ in owed}:
        grouped = {}
        for message, parent, native, agent, created, completed in registry_rows(
            "SELECT message_id, parent_message, native, agent, created, completed FROM usage_ledger WHERE session = ?", session
        ):
            grouped.setdefault(turn_of(parent, message), []).append((native, agent, created, completed))
        for turn, members in grouped.items():
            if (session, turn) not in owed:
                continue
            assert all(completed > 0 for *_, completed in members), (session, turn, members)
            agents = {agent for _, agent, _, _ in members}
            natives = {native for native, *_ in members}
            agent = agents.pop() if len(agents) == 1 else ""
            attributes = {"gen_ai.operation.name": "invoke_agent", "gen_ai.conversation.id": max(natives)}
            name = "invoke_agent"
            if agent:
                name += " " + agent
                attributes["gen_ai.agent.name"] = agent
            span_id = otlp_id(8, "turn", session, turn)
            turns[span_id] = {
                "traceId": otlp_id(16, "trace", session, turn),
                "spanId": span_id,
                "name": name,
                "kind": 1,
                "startTimeUnixNano": str(min(m[2] for m in members) * 1_000_000),
                "endTimeUnixNano": str(max(max(m[3] for m in members), min(m[2] for m in members)) * 1_000_000),
                "attributes": attributes,
            }
    return turns


def tool_turn(session, message):
    """The turn a tool call's response belongs to, from the ledger."""
    rows = registry_rows("SELECT parent_message FROM usage_ledger WHERE session = ? AND message_id = ?", session, message)
    assert rows, ("the tool call's response is not in the ledger", session, message)
    return turn_of(rows[0][0], message)


def expected_span(row):
    session, message, parent, native, model, created, completed, first_token_at, first_text_at, tool_ms, timing_source, i, o, r, read, write = row
    provider, _, model_id = model.partition("/")
    attributes = {
        "gen_ai.operation.name": "chat",
        "gen_ai.provider.name": provider,
        "gen_ai.request.stream": True,
        "gen_ai.request.model": model_id,
        "gen_ai.conversation.id": native,
        "gen_ai.usage.input_tokens": i + read + write,
        "gen_ai.usage.output_tokens": o + r,
    }
    for key, value in (("reasoning.output_tokens", r), ("cache_read.input_tokens", read), ("cache_write.input_tokens", write)):
        if value:
            attributes["gen_ai.usage." + key] = value
    duration_ms = completed - created if created > 0 and completed > created else 0
    clamped_tool = min(max(tool_ms, 0), duration_ms) if duration_ms > 0 else max(tool_ms, 0)
    gen_tokens = o + r
    is_live = timing_source == "live" and first_token_at >= created > 0 and (completed == 0 or first_token_at <= completed)
    has_ttft = False
    has_tps = False
    if is_live:
        attributes["gen_ai.server.time_to_first_token"] = (first_token_at - created) / 1000.0
        has_ttft = True
        if first_text_at >= first_token_at and (completed == 0 or first_text_at <= completed):
            attributes["ez_code.performance.ttfa_seconds"] = (first_text_at - created) / 1000.0
        pure_gen = max(0, (completed - first_token_at) - clamped_tool) if duration_ms > 0 else 0
        if gen_tokens > 0 and pure_gen >= 50:
            attributes["ez_code.performance.tokens_per_second"] = round(gen_tokens / (pure_gen / 1000.0), 1)
            has_tps = True
        if has_ttft or has_tps:
            attributes["ez_code.performance.timing_source"] = "live"
    elif duration_ms > 0:
        model_ms = duration_ms - clamped_tool
        if gen_tokens > 0 and model_ms >= 50:
            attributes["ez_code.performance.tokens_per_second"] = round(gen_tokens / (model_ms / 1000.0), 1)
            attributes["ez_code.performance.timing_source"] = "estimated"
    if clamped_tool > 0:
        attributes["ez_code.performance.tool_duration_ms"] = clamped_tool
    return {
        "traceId": otlp_id(16, "trace", session, parent or message),
        "spanId": otlp_id(8, "span", session, message),
        "parentSpanId": otlp_id(8, "turn", session, parent or message),
        "name": "chat " + model_id,
        "kind": 3,
        "startTimeUnixNano": str(created * 1_000_000),
        "endTimeUnixNano": str(max(completed, created) * 1_000_000),
        "attributes": attributes,
    }


def received_span(span):
    keys = set(span) - {"parentSpanId", "status"}
    assert keys == SPAN_KEYS, span
    assert "status" not in span or span["name"].startswith("execute_tool "), span
    attributes = {}
    for item in span["attributes"]:
        value = item["value"]
        assert len(value) == 1 and set(value) <= {"stringValue", "intValue", "boolValue", "doubleValue"}, item
        assert item["key"] not in attributes, item
        if "intValue" in value:
            attributes[item["key"]] = int(value["intValue"])
        elif "doubleValue" in value:
            attributes[item["key"]] = float(value["doubleValue"])
        elif "boolValue" in value:
            assert isinstance(value["boolValue"], bool), item
            attributes[item["key"]] = value["boolValue"]
        else:
            attributes[item["key"]] = value["stringValue"]
    return {**span, "attributes": attributes}


def telemetry_status():
    return daemon_json("/api/diagnostics")["telemetry"]


def check_export(collectors, authorization, since, tools, hidden):
    """Every exportable ledger row reached a collector exactly once, as the GenAI
    inference span, under the invoke_agent span of its turn, which arrived once;
    every tool call the fixture model made arrived once as an execute_tool span
    under its turn; no request carried a prompt, a tool argument or a path."""
    wait_until(
        lambda: telemetry_status()["pending"] == 0,
        timeout=60 + 2 * TURN_SETTLE,
        message="Usage was still waiting to be exported",
    )
    rows = exportable_rows(since)
    assert rows and all(row[4] == "demo/demo" for row in rows), rows
    chats = {span["spanId"]: span for span in map(expected_span, rows)}
    turns = expected_turns(rows)
    expected_tools = {}
    for tool in tools:
        turn = tool_turn(tool["session"], tool["message"])
        attributes = {
            "gen_ai.operation.name": "execute_tool",
            "gen_ai.tool.name": tool["name"],
            "gen_ai.tool.call.id": tool["call"],
        }
        if tool["failed"]:
            attributes["error.type"] = "tool_error"
        span_id = otlp_id(8, "tool", tool["session"], tool["call"])
        expected_tools[span_id] = {
            "traceId": otlp_id(16, "trace", tool["session"], turn),
            "parentSpanId": otlp_id(8, "turn", tool["session"], turn),
            "name": "execute_tool " + tool["name"],
            "kind": 1,
            "attributes": attributes,
            "failed": tool["failed"],
        }
    received = [item for collector in collectors for item in collector.spans()]
    ids = [span["spanId"] for _, span in received]
    assert len(ids) == len(set(ids)), "a span was sent twice"
    by_kind = {"chat": set(), "turn": set(), "tool": set()}
    for request, span in received:
        assert request["path"] == "/v1/traces", request["path"]
        headers = request["headers"]
        assert headers["Authorization"] == authorization and headers["Content-Type"] == "application/json", dict(headers)
        assert headers["User-Agent"].startswith("ez-code/") and "Cookie" not in headers, dict(headers)
        resource = request["body"]["resourceSpans"][0]
        names = {a["key"]: a["value"]["stringValue"] for a in resource["resource"]["attributes"]}
        assert names["service.name"] == "ez-code" and set(names) == {"service.name", "service.version"}, names
        assert resource["scopeSpans"][0]["scope"]["name"] == "ez-code", resource["scopeSpans"][0]["scope"]
        for secret in hidden:
            assert secret.encode() not in request["raw"], ("conversation content reached the collector", secret)
        got = received_span(span)
        assert len(got["traceId"]) == 32 and len(got["spanId"]) == 16, got
        if got["name"].startswith("chat "):
            by_kind["chat"].add(got["spanId"])
            # Stage 1's span, now a child of its turn's span (checked below).
            assert got == chats[got["spanId"]], (got, chats.get(got["spanId"]))
        elif got["name"].startswith("invoke_agent"):
            by_kind["turn"].add(got["spanId"])
            assert "parentSpanId" not in got, got
            assert got == turns[got["spanId"]], (got, turns.get(got["spanId"]))
        else:
            assert got["name"].startswith("execute_tool "), got
            by_kind["tool"].add(got["spanId"])
            want = expected_tools[got["spanId"]]
            status = got.pop("status", None)
            assert status == ({"code": 2} if want["failed"] else None), (got, status)
            assert int(got["startTimeUnixNano"]) <= int(got["endTimeUnixNano"]), got
            for key in ("traceId", "parentSpanId", "name", "kind", "attributes"):
                assert got[key] == want[key], (key, got, want)
    assert by_kind["chat"] == set(chats), (sorted(by_kind["chat"]), sorted(chats))
    assert by_kind["turn"] == set(turns), (sorted(by_kind["turn"]), sorted(turns))
    assert by_kind["tool"] == set(expected_tools), (sorted(by_kind["tool"]), sorted(expected_tools))
    # Every chat span's parent is a turn span that arrived, in the same trace.
    turn_traces = {span_id: span["traceId"] for span_id, span in turns.items()}
    for span_id in by_kind["chat"]:
        assert turn_traces.get(chats[span_id]["parentSpanId"]) == chats[span_id]["traceId"], chats[span_id]
    for span_id in by_kind["tool"]:
        assert turn_traces.get(expected_tools[span_id]["parentSpanId"]) == expected_tools[span_id]["traceId"], expected_tools[span_id]
    # The fixture's numbers as every pinned binary reports them (observed the
    # same on 2.2.5, 2.4.3 and 2.5.1: input 400 + cache read 800, output 280 + reasoning 60).
    for _, span in received:
        if not span["name"].startswith("chat "):
            continue
        attributes = received_span(span)["attributes"]
        assert attributes["gen_ai.usage.input_tokens"] == 1200 and attributes["gen_ai.usage.output_tokens"] == 340, attributes
        assert attributes["gen_ai.usage.reasoning.output_tokens"] == 60, attributes
        assert attributes["gen_ai.usage.cache_read.input_tokens"] == 800, attributes
        assert "gen_ai.usage.cache_write.input_tokens" not in attributes, attributes
    return {kind: len(spans) for kind, spans in by_kind.items()}


def native_tokens(item):
    tokens = item.get("tokens") or {}
    cache = tokens.get("cache") or {}
    return {
        "input": int(tokens.get("input", 0)),
        "output": int(tokens.get("output", 0)),
        "reasoning": int(tokens.get("reasoning", 0)),
        "cacheRead": int(cache.get("read", 0)),
        "cacheWrite": int(cache.get("write", 0)),
    }


def add(total, tokens):
    for field in FIELDS:
        total[field] = total.get(field, 0) + tokens[field]
    total["total"] = sum(total[f] for f in FIELDS)
    total["turns"] = total.get("turns", 0) + 1
    return total


def usage_sessions(project, start, end, tz="UTC"):
    query = urlencode({"from": start, "to": end, "tz": tz, "project": project, "limit": 500})
    return {row["key"]: row for row in daemon_json("/api/usage/sessions?" + query)["rows"]}


def usage_summary(project, start, end, tz="UTC"):
    query = urlencode({"from": start, "to": end, "tz": tz, "project": project, "by": "model"})
    return daemon_json("/api/usage/summary?" + query)


def same(row, expected):
    return row is not None and all(row[f] == expected[f] for f in (*FIELDS, "total", "turns"))


def utc_day(ms):
    return datetime.fromtimestamp(ms / 1000, timezone.utc).date().isoformat()


def session_status(key):
    return next((s for s in daemon_json("/api/state")["sessions"] if s["key"] == key), None)


def fixture_run(provider, project, native):
    key = daemon_json(
        "/api/sessions",
        {
            "provider": provider["id"],
            "project": project["id"],
            "workspace": project["workspaces"][0]["id"],
            "agent": "build",
            "model": "demo/demo",
            "title": "Usage fixture run",
        },
    )["key"]
    daemon_json("/api/sessions/" + quote(key, safe="") + "/prompt", {"text": "Report fixture usage."})
    sid = key.split("~", 1)[1]

    def finished_items():
        items = native.request("GET", native.messages(sid) + "?limit=100&order=desc")
        done = any(i.get("type") == "assistant" and i.get("time", {}).get("completed") for i in items)
        return done and items

    raw = wait_until(finished_items, timeout=60, message="Fixture run did not finish on Native")
    finished = time.monotonic()
    wait_until(
        lambda: (s := session_status(key)) and s["status"] not in ("running", "busy", "retry"),
        timeout=30,
        message="Fixture session stayed running",
    )
    expected = {}
    for item in raw:
        if item.get("type") == "assistant" and item.get("time", {}).get("completed"):
            add(expected, native_tokens(item))
    assert expected.get("turns") and expected["input"] > 0 and expected["output"] > 0, (
        "Fixture usage did not reach Native",
        raw,
    )
    today = datetime.now(timezone.utc).date()
    start, end = (today - timedelta(days=1)).isoformat(), today.isoformat()
    row = wait_until(
        lambda: (r := usage_sessions(project["id"], start, end).get(key)) and same(r, expected) and r,
        timeout=20,
        message="Ledger did not match Native usage after the run",
    )
    print(
        f"{provider['version']}: fixture run recorded {row['total']} tokens "
        f"(input {row['input']}, output {row['output']}, reasoning {row['reasoning']}, cache read {row['cacheRead']}) "
        f"within {time.monotonic() - finished:.1f}s of completion",
        flush=True,
    )
    return key, expected


def tool_run(provider, project, native, workspace):
    """A turn in which the fixture model calls Native's read tool once on a file
    of the workspace, then answers. A permission request, if Native asks one,
    is answered once through the Daemon. Returns the call as Native reports it
    and the strings that must never reach the collector."""
    target = workspace / "telemetry-tool-fixture.txt"
    target.write_text("usage-test tool fixture\n")
    key = daemon_json(
        "/api/sessions",
        {
            "provider": provider["id"],
            "project": project["id"],
            "workspace": project["workspaces"][0]["id"],
            "agent": "build",
            "model": "demo/demo",
            "title": "Usage tool run",
        },
    )["key"]
    text = TOOL_MARKER + str(target)
    daemon_json("/api/sessions/" + quote(key, safe="") + "/prompt", {"text": text})
    sid = key.split("~", 1)[1]
    answered = []

    def finished():
        for item in daemon_json("/api/attention?" + urlencode({"session": key}))["items"]:
            if item["kind"] == "permission" and item["id"] not in answered and item["status"] == "pending" and "once" in item["decisions"]:
                path = f"/api/sessions/{quote(key, safe='')}/attention/permission/{quote(item['id'], safe='')}"
                daemon_json(path, {"epoch": item["epoch"], "version": item["version"], "action": "once"})
                answered.append(item["id"])
        items = native.request("GET", native.messages(sid) + "?limit=100&order=desc")
        calls = [
            (message["id"], part)
            for message in items
            if message.get("type") == "assistant"
            for part in message.get("content") or []
            if part.get("type") == "tool"
        ]
        answers = [
            m for m in items if m.get("type") == "assistant" and m.get("time", {}).get("completed") and m.get("finish") == "stop"
        ]
        status = session_status(key)
        idle = status and status["status"] not in ("running", "busy", "retry")
        ended = calls and all((part.get("state") or {}).get("status") in ("completed", "error") for _, part in calls)
        completed = {m["id"] for m in items if m.get("type") == "assistant" and m.get("time", {}).get("completed")}
        return idle and ended and answers and (calls, completed)

    calls, completed = wait_until(finished, timeout=90, message=f"{provider['version']}: the fixture's read call did not end")
    assert len(calls) == 1, calls
    # The turn is in the ledger before the export is checked: until then the
    # Daemon does not count its spans as owed.
    wait_until(
        lambda: completed
        <= {row[0] for row in registry_rows("SELECT message_id FROM usage_ledger WHERE session = ? AND completed > 0", key)},
        timeout=30,
        message=f"{provider['version']}: the tool turn did not reach the ledger",
    )
    message, part = calls[0]
    assert part["name"] == "read", part
    status = part["state"]["status"]
    print(
        f"{provider['version']}: the fixture model called read once ({status}; permission answered {len(answered)} time(s); "
        f"Native call ID {'is' if part['id'].startswith('call_ezfixture_') else 'is not'} the model's)",
        flush=True,
    )
    tool = {"session": key, "message": message, "call": part["id"], "name": "read", "failed": status == "error"}
    return tool, [text, str(target), str(workspace)]


def import_session(native, template, workspace, title, messages, parent=None):
    info = dict(template)
    info["id"] = "ses_" + uuid.uuid4().hex[:24]
    info["title"] = title
    if parent:
        info["parentID"] = parent
    created = messages[0]["time"]["created"]
    info["time"] = {**info.get("time", {}), "created": created, "updated": messages[-1]["time"]["created"]}
    imported = native.request(
        "POST",
        "/api/experimental/session/import",
        {"info": info, "messages": messages, "location": {"directory": str(workspace)}},
    )
    return imported["id"]


def turn(prefix, index, created, input_tokens, model=("anthropic", "claude-sonnet-4-5")):
    return [
        {"id": f"msg_{prefix}_{index:03d}_u", "time": {"created": created}, "type": "user", "text": f"{prefix} {index}"},
        {
            "id": f"msg_{prefix}_{index:03d}_a",
            "time": {"created": created + 1000, "completed": created + 9000},
            "type": "assistant",
            "agent": "build",
            "model": {"id": model[1], "providerID": model[0]},
            "finish": "stop",
            "content": [{"type": "text", "text": "ok"}],
            "tokens": {"input": input_tokens, "output": 40, "reasoning": 5, "cache": {"read": 300, "write": 11}},
            "cost": 0,
        },
    ]


def imported_history(provider, project, native, workspace, template):
    today = datetime.now(timezone.utc).replace(hour=0, minute=0, second=0, microsecond=0)
    midnight = int(today.timestamp() * 1000)
    # Parent: two turns two days ago (one near the UTC day boundary), one yesterday.
    parent_msgs = (
        turn("p", 1, midnight - 2 * DAY + 3_600_000, 1000)
        + turn("p", 2, midnight - DAY - 120_000, 2000)
        + turn("p", 3, midnight - DAY + 7_200_000, 3000, ("openai", "gpt-5"))
    )
    parent = import_session(native, template, workspace, "Usage import parent", parent_msgs)
    child = import_session(native, template, workspace, "Usage import child", turn("c", 1, midnight - DAY + 9_000_000, 500), parent)
    doomed = import_session(native, template, workspace, "Usage import deleted", turn("d", 1, midnight - 3 * DAY + 60_000, 700))
    keys = {name: provider["id"] + "~" + sid for name, sid in (("parent", parent), ("child", child), ("deleted", doomed))}
    expected = {name: {} for name in keys}
    days = {}
    for name, msgs in (("parent", parent_msgs), ("child", turn("c", 1, midnight - DAY + 9_000_000, 500)), ("deleted", turn("d", 1, midnight - 3 * DAY + 60_000, 700))):
        for item in msgs:
            if item["type"] == "assistant":
                tokens = native_tokens(item)
                add(expected[name], tokens)
                add(days.setdefault(utc_day(item["time"]["created"]), {}), tokens)
    start, end = (today - timedelta(days=6)).date().isoformat(), today.date().isoformat()
    wait_until(
        lambda: all(same(usage_sessions(project["id"], start, end).get(k), expected[n]) for n, k in keys.items()),
        timeout=40,
        message="Imported history did not reach the ledger",
    )
    sid = keys["deleted"].split("~", 1)[1]
    native.request("DELETE", native.prefix + "/" + quote(sid, safe=""))
    wait_until(lambda: session_status(keys["deleted"]) is None, timeout=30, message="Deleted session stayed listed")
    rows = usage_sessions(project["id"], start, end)
    root, kid, gone = rows[keys["parent"]], rows[keys["child"]], rows[keys["deleted"]]
    assert kid["parent"] == keys["parent"] and kid["depth"] == 1, kid
    assert root["rollup"]["total"] == expected["parent"]["total"] + expected["child"]["total"], root
    assert root["descendants"] == 1, root
    assert gone["state"] == "deleted" and same(gone, expected["deleted"]), gone
    summary = usage_summary(project["id"], start, end)
    by_day = {b["key"]: b["total"] for b in summary["buckets"]}
    assert len(by_day) == 7, by_day
    for day, total in days.items():
        fixture_today = day == end
        assert by_day[day] >= total["total"] if fixture_today else by_day[day] == total["total"], (day, by_day, days)
    models = {g["key"] for g in summary["breakdowns"]["model"]}
    assert {"anthropic/claude-sonnet-4-5", "openai/gpt-5"} <= models, models
    print(
        f"{provider['version']}: imported history bucketed per UTC day {sorted((d, t['total']) for d, t in days.items())}, "
        "sub-agent rolled up once, deleted session kept",
        flush=True,
    )
    return keys


def manage(key, action):
    state = daemon_json("/api/state")
    row = next(s for s in state["sessions"] if s["key"] == key)
    epoch = next(p for p in state["providers"] if p["id"] == row["provider"])["epoch"]
    body = {"action": action, "project": row["project"], "workspace": row["workspace"], "epoch": epoch, "generation": state["epoch"]}
    return daemon_json("/api/sessions/" + quote(key, safe="") + "/manage", body)


def project_total(project, tz="UTC"):
    today = datetime.now(timezone.utc).date()
    return usage_summary(project["id"], (today - timedelta(days=6)).isoformat(), today.isoformat(), tz)["totals"]


def forked_history(provider, project, native, key, expected):
    """A fork repeats its source's messages with their tokens; they were spent
    once, so totals stay unchanged until the fork runs a turn of its own."""
    before = project_total(project)
    fork = manage(key, "fork")["key"]
    fid = fork.split("~", 1)[1]
    copied = [i for i in native.request("GET", native.messages(fid) + "?limit=100&order=desc") if i.get("type") == "assistant"]
    assert copied and all(native_tokens(i)["input"] > 0 for i in copied), ("Native fork no longer copies usage", copied)
    wait_until(lambda: coverage_complete(project), timeout=40, message="Fork was not walked")
    after = project_total(project)
    assert after["total"] == before["total"] and after["turns"] == before["turns"], (before, after)
    today = datetime.now(timezone.utc).date()
    start, end = (today - timedelta(days=6)).isoformat(), today.isoformat()
    assert fork not in usage_sessions(project["id"], start, end), "Fork shows copied usage as its own"
    daemon_json("/api/sessions/" + quote(fork, safe="") + "/prompt", {"text": "Fork turn."})

    def own_turn():
        row = usage_sessions(project["id"], start, end).get(fork)
        return row and row["turns"] == 1 and row
    row = wait_until(own_turn, timeout=60, message="Fork's own turn did not reach the ledger")
    assert same(row, expected) and row["fork"] == key, row
    after = project_total(project)
    assert after["total"] == before["total"] + expected["total"] and after["turns"] == before["turns"] + 1, (before, after)
    print(
        f"{provider['version']}: fork copied {len(copied)} assistant message(s) with usage; totals unchanged until its own turn "
        f"(+{expected['total']})",
        flush=True,
    )
    return fork


def zones_agree(project):
    """A window that holds every row in any zone: totals match across zones and
    equal the sum of the day buckets (no row dropped or counted twice)."""
    today = datetime.now(timezone.utc).date()
    start, end = (today - timedelta(days=9)).isoformat(), (today + timedelta(days=1)).isoformat()
    seen = {}
    for tz in ("UTC", "Asia/Seoul", "540", "-480", "America/Santiago"):
        summary = usage_summary(project["id"], start, end, tz)
        totals = summary["totals"]
        assert sum(b["total"] for b in summary["buckets"]) == totals["total"], (tz, summary["buckets"])
        assert len(summary["buckets"]) == 11, (tz, len(summary["buckets"]))
        seen[tz] = (totals["total"], totals["turns"])
    assert len(set(seen.values())) == 1, seen
    seoul = usage_summary(project["id"], start, end, "Asia/Seoul")["buckets"]
    assert seoul == usage_summary(project["id"], start, end, "540")["buckets"], "IANA and offset zones disagree"


def coverage_complete(project):
    today = datetime.now(timezone.utc).date().isoformat()
    c = usage_summary(project["id"], today, today)["coverage"]
    return c["sessionsTotal"] > 0 and c["sessionsIngested"] == c["sessionsTotal"] and not c["inProgress"] and c


def main():
    assert ISOLATED and os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") == "1", "Run an isolated test-stack usage mode"
    assert "usage-ledger" in daemon_json("/ipc")["features"]
    configs = json.loads((ROOT / "providers.json").read_text())
    configs.sort(key=lambda c: tuple(int(p) for p in c["version"].split(".")))
    providers = {p["id"]: p for p in daemon_json("/api/state")["providers"]}
    assert {i: p["version"] for i, p in providers.items()} == {c["id"]: c["version"] for c in configs}, providers
    projects, browser, tools, hidden = [], [], [], []
    # Usage from here on is sent to a local collector. Imported history below
    # completed before this and must not be sent.
    collector = Collector()
    authorization = "Bearer usage-test-" + secrets.token_hex(8)
    settings = daemon_json(
        "/api/telemetry",
        {"enabled": True, "endpoint": f"http://127.0.0.1:{collector.port}", "headers": [{"name": "Authorization", "value": authorization}]},
        method="PUT",
    )
    assert settings["headers"] == ["Authorization"] and authorization not in json.dumps(settings), settings
    since = settings["since"]
    for config in configs:
        provider = providers[config["id"]]
        workspace = ROOT / "test-workspaces" / ("usage-" + config["id"])
        workspace.mkdir()
        project = daemon_json("/api/projects", accepted({"directory": str(workspace)}))
        native = Native(provider, config, workspace)
        key, expected = fixture_run(provider, project, native)
        template = native.request("GET", native.prefix + "/" + key.split("~", 1)[1])
        keys = imported_history(provider, project, native, workspace, template)
        c = wait_until(lambda: coverage_complete(project), timeout=40, message="Coverage did not reach the total")
        print(f"{provider['version']}: coverage {c['sessionsIngested']}/{c['sessionsTotal']}", flush=True)
        fork = forked_history(provider, project, native, key, expected)
        zones_agree(project)
        tool, secrets_ = tool_run(provider, project, native, workspace)
        tools.append(tool)
        hidden += secrets_
        projects.append(project)
        browser.append({"project": project["id"], "fixture": key, "parent": keys["parent"], "child": keys["child"], "deleted": keys["deleted"], "fork": fork})
        # A browser reads the fixture session's history before the restart.
        daemon_json("/api/sessions/" + quote(key, safe="") + "/messages?limit=60&timeline=1")

    today = datetime.now(timezone.utc).date()
    start, end = (today - timedelta(days=6)).isoformat(), today.isoformat()
    before = {p["id"]: usage_sessions(p["id"], start, end) for p in projects}
    sent = check_export([collector], authorization, since, tools, hidden)
    print(
        f"OTLP export: {sent['chat']} completed messages after it was turned on, one GenAI inference span each, "
        f"under {sent['turn']} invoke_agent turn span(s) sent once each; {sent['tool']} read call(s) as execute_tool spans "
        "under their turns; no prompt, path or tool argument in any request; imported history not sent",
        flush=True,
    )
    # The counts start again with the Daemon.
    check_native_event_types("usage")
    subprocess.run(["scripts/dev", "stop-all"], check=True)
    subprocess.run(["scripts/dev", "start"], check=True)
    wait_until(
        lambda: all(p["health"]["api"] for p in daemon_json("/api/state")["providers"]),
        timeout=60,
        message="Providers did not come back after the Daemon restart",
    )
    for project in projects:
        wait_until(lambda: coverage_complete(project), timeout=60, message="Coverage did not recover after restart")
        after = usage_sessions(project["id"], start, end)
        for key, row in before[project["id"]].items():
            assert same(after.get(key), row), (key, row, after.get(key))
    print("Daemon restart: every session's ledger totals unchanged (no double counting)", flush=True)
    # A new turn after the restart makes the sweep re-walk the session from its
    # newest page down to the previously newest message: exactly one turn more.
    for project, entry in zip(projects, browser, strict=True):
        key = entry["fixture"]
        old = before[project["id"]][key]
        daemon_json("/api/sessions/" + quote(key, safe="") + "/prompt", {"text": "After restart."})

        def one_more():
            row = usage_sessions(project["id"], start, end).get(key)
            return row and row["turns"] == old["turns"] + 1 and row
        row = wait_until(one_more, timeout=60, message="Turn after restart did not reach the ledger")
        assert row["total"] == old["total"] * 2 and row["input"] == old["input"] * 2, (old, row)
        wait_until(lambda: coverage_complete(project), timeout=40, message="Re-walk did not complete")
        rows = usage_sessions(project["id"], start, end)
        assert same(rows[key], row), (row, rows[key])
        for other, kept in before[project["id"]].items():
            if other != key:
                assert same(rows.get(other), kept), (other, kept, rows.get(other))
    print("Re-walk after restart: one new turn added once, every other session unchanged", flush=True)
    after_restart = check_export([collector], authorization, since, tools, hidden)
    assert after_restart["chat"] > sent["chat"] and after_restart["turn"] > sent["turn"], (sent, after_restart)
    print(
        f"OTLP export after the Daemon restart: settings kept, {after_restart['chat'] - sent['chat']} new response span(s) "
        f"and {after_restart['turn'] - sent['turn']} new turn span(s), nothing sent twice",
        flush=True,
    )

    # The collector goes away: turns still complete, the failure shows in
    # diagnostics, and the span goes out once the collector is back.
    port = collector.port
    collector.stop()
    key = browser[0]["fixture"]
    project = projects[0]
    old = usage_sessions(project["id"], start, end)[key]
    daemon_json("/api/sessions/" + quote(key, safe="") + "/prompt", {"text": "Collector down."})
    wait_until(
        lambda: (row := usage_sessions(project["id"], start, end).get(key)) and row["turns"] == old["turns"] + 1,
        timeout=60,
        message="A turn did not complete while the collector was down",
    )
    status = wait_until(
        lambda: (t := telemetry_status()).get("lastError") and t["pending"] >= 1 and t,
        timeout=30,
        message="Diagnostics did not show the export failure",
    )
    assert status["lastError"] == "수신기에 연결하지 못했습니다.", status
    events = [e for e in daemon_json("/api/diagnostics")["events"] if e["code"] == "telemetry.export"]
    assert events and events[0]["message"] == "사용량 내보내기: 수신기에 연결하지 못했습니다.", events
    back = Collector(port)
    total = check_export([collector, back], authorization, since, tools, hidden)
    late = [span for _, span in back.spans()]
    names = sorted(span["name"].split(" ")[0] for span in late)
    assert names == ["chat", "invoke_agent"], late
    assert total == {**after_restart, "chat": after_restart["chat"] + 1, "turn": after_restart["turn"] + 1}, (total, after_restart)
    chat = next(span for span in late if span["name"].startswith("chat "))
    turn = next(span for span in late if span["name"].startswith("invoke_agent"))
    assert chat["parentSpanId"] == turn["spanId"] and chat["traceId"] == turn["traceId"], late
    back.stop()
    print("Collector down: the turn completed, diagnostics showed the failure, its response and turn spans were sent once it came back", flush=True)
    daemon_json("/api/telemetry", {"enabled": False, "endpoint": f"http://127.0.0.1:{port}", "headers": [{"name": "Authorization"}]}, method="PUT")
    fd = os.open(ROOT / "usage-browser.json", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as output:
        json.dump(browser, output)


if __name__ == "__main__":
    main()
