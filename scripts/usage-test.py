#!/usr/bin/env python3
"""Prove the usage ledger end to end on both pinned Native binaries.

Fixture runs report deterministic non-zero usage; the ledger must equal
Native's own per-message tokens within seconds of completion. Imported
multi-day history (with a sub-agent and a session deleted afterwards) must be
bucketed per UTC day, rolled up without double counting, kept after deletion,
and stay identical across a Daemon restart after a browser read it.
"""

import importlib.util
import json
import os
import subprocess
import time
import uuid
from datetime import datetime, timedelta, timezone
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import ISOLATED, ROOT, daemon_json, wait_until

spec = importlib.util.spec_from_file_location("history_test", Path(__file__).with_name("history-test.py"))
history_test = importlib.util.module_from_spec(spec)
spec.loader.exec_module(history_test)
Native = history_test.Native

DAY = 86_400_000
FIELDS = ("input", "output", "reasoning", "cacheRead", "cacheWrite")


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
    projects, browser = [], []
    for config in configs:
        provider = providers[config["id"]]
        workspace = ROOT / "test-workspaces" / ("usage-" + config["id"])
        workspace.mkdir()
        project = daemon_json("/api/projects", {"directory": str(workspace)})
        native = Native(provider, config, workspace)
        key, expected = fixture_run(provider, project, native)
        template = native.request("GET", native.prefix + "/" + key.split("~", 1)[1])
        keys = imported_history(provider, project, native, workspace, template)
        c = wait_until(lambda: coverage_complete(project), timeout=40, message="Coverage did not reach the total")
        print(f"{provider['version']}: coverage {c['sessionsIngested']}/{c['sessionsTotal']}", flush=True)
        fork = forked_history(provider, project, native, key, expected)
        zones_agree(project)
        projects.append(project)
        browser.append({"project": project["id"], "fixture": key, "parent": keys["parent"], "child": keys["child"], "deleted": keys["deleted"], "fork": fork})
        # A browser reads the fixture session's history before the restart.
        daemon_json("/api/sessions/" + quote(key, safe="") + "/messages?limit=60&timeline=1")

    today = datetime.now(timezone.utc).date()
    start, end = (today - timedelta(days=6)).isoformat(), today.isoformat()
    before = {p["id"]: usage_sessions(p["id"], start, end) for p in projects}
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
    for project, entry in zip(projects, browser):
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
    fd = os.open(ROOT / "usage-browser.json", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as output:
        json.dump(browser, output)


if __name__ == "__main__":
    main()
