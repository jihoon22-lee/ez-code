#!/usr/bin/env python3
"""Inject model and Native faults on every pinned V2 server the instance registered and follow each prompt receipt."""

import base64
import contextlib
import json
import os
import re
import secrets
import sqlite3
import struct
import subprocess
import tarfile
import time
import zlib
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import accepted, ISOLATED, RETIRED_EVENTS, ROOT, daemon_request, registered_providers, wait_until
from instance import daemon_json as api

REPLY = "완료했습니다."
RUNNING = ("running", "busy", "retry", "queued")
TERMINAL = ("succeeded", "failed", "interrupted")
PROMPT_PATH = "^/api/session/[^/]+/prompt$"
COMMAND_PATH = "^/api/session/[^/]+/command$"
RETRY_EVENT = "session.retry.scheduled"

# Text that only reaches ez-code from outside: a prompt, a key in a Native
# error, an account name, a collector path that names a tenant, and a draft
# the Daemon keeps for the user's other browsers. The diagnostics bundle may
# hold none of it.
TAG = secrets.token_hex(4)
SECRET_PROMPT = f"PROMPT-SENTINEL-{TAG} please refactor the billing module"
SECRET_KEY = "sk-faults" + secrets.token_hex(12)
SECRET_ACCOUNT = f"someone.{TAG}@example.com"
SECRET_TENANT = f"acme-tenant-{TAG}"
SECRET_DRAFT = f"DRAFT-SENTINEL-{TAG} not sent yet, about the pricing page"
COLLECTOR = f"http://127.0.0.1:9/{SECRET_TENANT}/v1/traces"


def model_requests():
    return api("/ipc")["modelRequests"]


def clear_faults():
    for path in ("/ipc/test-model/fail", "/ipc/test-model/native-faults"):
        code, detail = daemon_request(path, method="DELETE")
        assert code == 204, (path, code, detail)


def stored_status(request_id):
    """The receipt as the Daemon stored it. Reading it over HTTP would itself look at Native."""
    source = (ROOT / "projects.sqlite").as_uri() + "?mode=ro"
    with contextlib.closing(sqlite3.connect(source, uri=True)) as db:
        row = db.execute(
            "SELECT status FROM prompt_receipts WHERE request_id=?", (request_id,)
        ).fetchone()
    return row[0] if row else None


def event_types(provider):
    query = urlencode({"provider": provider["id"]})
    return api("/ipc/test-model/native-event-samples?" + query)["types"]


def tiny_png():
    """A 1x1 PNG, for an image attachment."""

    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    header = struct.pack(">IIBBBBB", 1, 1, 8, 2, 0, 0, 0)
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header) + chunk(b"IDAT", zlib.compress(b"\x00\xff\x00\x00")) + chunk(b"IEND", b"")


def request_fields(provider, suffix):
    """The body fields the Provider's own API document lists for POST /api/session/{id}<suffix>, or None."""
    document = api("/ipc/native-contract?schema=" + quote(provider["id"], safe=""))

    def resolve(schema):
        seen = 0
        while "$ref" in schema and seen < 8:
            name = schema["$ref"].rsplit("/", 1)[-1]
            schema = document["components"]["schemas"][name]
            seen += 1
        fields = set(schema.get("properties", {}))
        for key in ("allOf", "anyOf", "oneOf"):
            for item in schema.get(key, []):
                fields |= resolve(item)
        return fields

    try:
        for route, item in document["paths"].items():
            if route.startswith("/api/session/") and route.endswith(suffix) and route.count("/") == 4 and "post" in item:
                content = item["post"].get("requestBody", {}).get("content", {})
                return sorted(resolve(content.get("application/json", {}).get("schema", {})))
    except (KeyError, TypeError, AttributeError):
        pass
    return None


def telemetry(enabled, value=None):
    header = {"name": "Authorization"}
    if value is not None:
        header["value"] = value
    return api("/api/telemetry", {"enabled": enabled, "endpoint": COLLECTOR, "headers": [header]}, method="PUT")


# The latest event of each Provider and code.
EVENTS = {}


def keep_events():
    """Take over what the API lists now: its latest 100 events are fewer than the faults of all versions leave."""
    for event in reversed(api("/api/diagnostics")["events"]):
        EVENTS[event.get("provider", ""), event["code"]] = event


def log_events(role):
    """The diagnostic event lines of a role's log. Other lines are skipped."""
    found = []
    for name in (role + ".log.1", role + ".log"):
        path = ROOT / name
        if not path.exists():
            continue
        for line in path.read_text(errors="replace").splitlines():
            if not line.startswith("{"):
                continue
            try:
                item = json.loads(line)
            except ValueError:
                continue
            if isinstance(item, dict) and "event" in item:
                found.append(item)
    return found


def secrets_in(text, provider_ids):
    words = [SECRET_PROMPT, "PROMPT-SENTINEL", SECRET_DRAFT, "DRAFT-SENTINEL", SECRET_KEY, SECRET_ACCOUNT, SECRET_TENANT, str(Path.home()), str(ROOT)]
    return [w for w in words + list(provider_ids) if w in text]


def check_diagnostics(providers):
    """Injected faults show with their reasons in the log, the API and the bundle; outside text does not.

    The scans for outside text run first, so that a change of wording or
    level elsewhere can never hide a leak.
    """
    ids = [p["id"] for p in providers]
    wanted = {(p["id"], "native.request") for p in providers} | {("", "telemetry.export")}

    def shown():
        keep_events()
        return wanted <= EVENTS.keys()

    wait_until(shown, timeout=60, message="the injected faults did not reach the diagnostics events")
    report = api("/api/diagnostics")
    leaked = secrets_in(json.dumps(report, ensure_ascii=False), [])
    assert not leaked, f"GET /api/diagnostics holds {leaked}"
    lines = log_events("daemon") + log_events("gateway")
    leaked = secrets_in(json.dumps(lines, ensure_ascii=False), [])
    assert not leaked, f"event lines of the role logs hold {leaked}"
    # A draft is text the user has not sent to anyone: no line of a role's
    # log holds it, event line or not.
    for name in ("daemon.log.1", "daemon.log", "gateway.log.1", "gateway.log"):
        if (ROOT / name).exists():
            assert "DRAFT-SENTINEL" not in (ROOT / name).read_text(errors="replace"), f"{name} holds a draft"

    # The bundle, read member by member after unpacking.
    out = ROOT / "diagnose-out"
    done = subprocess.run(
        [str(Path(__file__).with_name("dev")), "diagnose", "--output", str(out)],
        capture_output=True, text=True, timeout=60, check=False,
    )
    assert done.returncode == 0, (done.returncode, done.stdout, done.stderr)
    bundle = Path(done.stdout.strip().splitlines()[-1])
    assert bundle.parent == out and bundle.stat().st_mode & 0o777 == 0o600, bundle
    members = {}
    with tarfile.open(bundle, "r:gz") as archive:
        for member in archive.getmembers():
            assert member.isfile() and not member.uname and not member.gname, member.name
            members[member.name] = archive.extractfile(member).read().decode()
    for name in ("manifest.json", "diagnostics.json", "events.jsonl"):
        assert name in members, (name, sorted(members))
    for name, text in members.items():
        leaked = secrets_in(text, ids)
        assert not leaked, f"{name} in the bundle holds {leaked}"
    # The scan finds the same text where it really is, so its silence above means something.
    sources = {
        "the prompt in a transcript": (SECRET_PROMPT, RECORDED["transcript"]),
        "the account in the Native error the client saw": (SECRET_ACCOUNT, RECORDED["error"]),
        "the draft in the list the Daemon keeps for the browsers": (SECRET_DRAFT, RECORDED["draft"]),
        "the key in the collector settings": (SECRET_KEY, (ROOT / "telemetry.json").read_text()),
        "the tenant in the collector address": (SECRET_TENANT, json.dumps(api("/api/telemetry"))),
        "a Provider ID in the API": (ids[0], json.dumps(report, ensure_ascii=False)),
    }
    for what, (word, text) in sources.items():
        assert word in secrets_in(text, ids), f"the scan does not find {what}"
    print(f"diagnostics API, log event lines and bundle ({len(members)} members): no prompt, draft, key, account, tenant, path or Provider ID; "
          "no draft in any line of the role logs", flush=True)

    # The Native event counts: type names and numbers for every Provider, in
    # the API and, under pseudonyms, in the bundle.
    counts = {row["provider"]: row for row in report["nativeEvents"]["providers"]}
    assert sorted(counts) == sorted(ids), sorted(counts)
    counted = []
    for provider_id in ids:
        row = counts[provider_id]
        assert row["total"] > 0 and {t["handling"] for t in row["types"]} <= {"handled", "declared", "unknown"}, row
        busiest = max((t for t in row["types"] if t["handling"] == "handled"), key=lambda t: t["count"])
        counted.append({"provider": provider_id, "type": busiest["type"]})
    bundled_counts = json.loads(members["diagnostics.json"])["nativeEvents"]["providers"]
    assert len(bundled_counts) == len(ids) and all(re.fullmatch(r"provider-\d+", row["provider"]) for row in bundled_counts), bundled_counts
    print(f"Native event counts of {len(ids)} Providers in the API and the bundle: type names and numbers, Provider IDs as pseudonyms", flush=True)

    # Each fault with its reason, in the API and in the Daemon's log.
    picked = []
    for provider_id, code in sorted(wanted):
        event = EVENTS[provider_id, code]
        if code == "native.request":
            assert event["status"] == 500 and event["level"] == "error", event
            assert event["message"] == "Provider 요청이 실패했습니다: POST /api/session (HTTP 500)", event
        else:
            assert event["message"] == "사용량 내보내기: 수신기에 연결하지 못했습니다.", event
        picked.append({"code": code, "message": event["message"]})
    telemetry = report["telemetry"]
    assert telemetry["lastError"] == "수신기에 연결하지 못했습니다.", telemetry
    assert telemetry["configured"] is True and telemetry["headerCount"] == 1, telemetry
    assert "endpoint" not in telemetry and "headers" not in telemetry, telemetry
    daemon_lines = log_events("daemon")
    for provider_id, code in wanted:
        assert any(
            line["event"] == code and line.get("provider", "") == provider_id and line.get("msg") in [p["message"] for p in picked]
            for line in daemon_lines
        ), (provider_id, code, [line for line in daemon_lines if line["event"] == code])
    bundled = [json.loads(line) for line in members["events.jsonl"].splitlines() if line]
    assert {e["event"] for e in bundled} >= {"native.request", "telemetry.export"}, bundled
    print("each injected fault is an event with its reason in the API, daemon.log and the bundle", flush=True)

    (ROOT / "diagnostics-browser.json").write_text(
        json.dumps({"events": picked, "nativeEvents": counted, "absent": [SECRET_PROMPT, SECRET_KEY, SECRET_ACCOUNT]}, ensure_ascii=False)
    )


RECORDED = {"transcript": "", "error": "", "draft": ""}
# What did not hold for one kind of send on one version (5b), asserted after
# the last version.
KINDS_FAILED = []


def expect(ok, what):
    if not ok:
        KINDS_FAILED.append(what)
        print(f"NOT AS EXPECTED: {what}", flush=True)


def main():
    assert ISOLATED and os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") == "1"
    # The longer release check drops the reply repeatedly. Each trial
    # creates its own session, request ID and one-shot transport fault.
    losses = int(os.environ.get("EZ_CODE_TEST_LOST_REPLIES", "1"))
    if not 1 <= losses <= 100:
        raise ValueError("EZ_CODE_TEST_LOST_REPLIES must be between 1 and 100 per Provider")
    registered = registered_providers()

    def ready_providers():
        rows = api("/api/state")["providers"]
        if len(rows) == len(registered) and all(
            p["lifecycle"] == "running" and all(p["health"].values()) and p["models"]
            for p in rows
        ):
            return rows
        return None

    order = [r["id"] for r in registered]
    providers = sorted(
        wait_until(ready_providers, timeout=80, message="Native providers were not ready"),
        key=lambda p: order.index(p["id"]) if p["id"] in order else len(order),
    )
    assert [(p["id"], p["version"]) for p in providers] == [(r["id"], r["version"]) for r in registered], (
        [p["version"] for p in providers], [r["version"] for r in registered]
    )
    clear_faults()

    for provider in providers:
        version = provider["version"]
        directory = ROOT / "test-workspaces" / f"faults-{version}"
        directory.mkdir(parents=True)
        project = api("/api/projects", accepted({"directory": str(directory)}))
        workspace = project["workspaces"][0]["id"]

        def owner():
            state = api("/api/state")
            epoch = next(p["epoch"] for p in state["providers"] if p["id"] == provider["id"])
            return {
                "project": project["id"],
                "workspace": workspace,
                "epoch": epoch,
                "generation": state["epoch"],
            }

        def fresh(name):
            # A named session takes no Native title request, so each turn is
            # exactly one model request.
            row = api(
                "/api/sessions",
                {
                    "project": project["id"],
                    "workspace": workspace,
                    "provider": provider["id"],
                    "model": "demo/demo",
                    "agent": "build",
                    "title": f"Fault {name}",
                },
            )
            return "/api/sessions/" + quote(row["key"], safe="")

        def transcript(path):
            return json.dumps(api(path)["messages"], ensure_ascii=False)

        def runs(path):
            return [e for e in api(path + "/execution")["items"] if e["kind"] == "run"]

        def ended(path):
            # A fresh session has no earlier run, so any terminal run is this turn.
            return api(path)["session"]["status"] not in RUNNING and any(
                e["status"] in TERMINAL for e in runs(path)
            )

        def post(path, body):
            started = time.monotonic()
            code, data = daemon_request(path + "/prompt", body)
            elapsed = time.monotonic() - started
            assert code == 202, (version, code, data)
            return json.loads(data), elapsed

        def body(text):
            return {**owner(), "requestID": secrets.token_hex(16), "text": text}

        def arm(mode, **extra):
            api(
                "/ipc/test-model/native-faults",
                {
                    "provider": provider["id"],
                    "method": "POST",
                    "path": PROMPT_PATH,
                    "mode": mode,
                    "count": 1,
                    **extra,
                },
            )

        def rule(mode):
            rows = [
                r
                for r in api("/ipc/test-model/native-faults")["rules"]
                if r["provider"] == provider["id"] and r["mode"] == mode
            ]
            assert len(rows) == 1, (version, mode, rows)
            return rows[0]

        def restart():
            def ask(confirmation):
                current = next(
                    p for p in api("/api/state")["providers"] if p["id"] == provider["id"]
                )
                return daemon_request(
                    f"/api/providers/{provider['id']}/restart",
                    {"epoch": current["epoch"], "confirmation": confirmation},
                    timeout=90,
                )

            code, data = ask("")
            if code == 409:
                # A session that is still sending counts as affected work.
                code, data = ask(json.loads(data)["confirmation"])
            assert code == 200, (version, code, data)
            wait_until(
                ready_providers, timeout=80, message=f"{version}: no provider after its restart"
            )

        def settles(request_id, expected, timeout, what):
            """Wait for the stored receipt; it may not pass through any other closed status."""
            seen = set()

            def check():
                seen.add(stored_status(request_id))
                return expected in seen

            wait_until(check, timeout=timeout, message=f"{version}: {what}: stored receipt {seen}")
            assert seen <= {"uncertain", expected}, (version, what, seen)

        def unchanged_after_wait(expected, what):
            time.sleep(3)
            count = model_requests()
            assert count == expected, f"{version}: {what}: model requests {count}, expected {expected}"

        # 1. Baseline: one prompt, one model request, the fixture reply.
        path = fresh("baseline")
        before = model_requests()
        receipt, _ = post(path, body("Fault baseline"))
        assert receipt["status"] == "accepted", (version, receipt)
        wait_until(
            lambda: REPLY in transcript(path) and ended(path),
            timeout=60,
            message=f"{version}: the baseline turn did not settle with the fixture reply",
        )
        delta = model_requests() - before
        assert delta == 1, f"{version}: a baseline turn made {delta} model requests"
        print(f"{version}: baseline turn settled with the fixture reply after 1 model request", flush=True)

        # 2. The model fails twice, then answers.
        path = fresh("model failure")
        before = model_requests()
        retries_before = event_types(provider).get(RETRY_EVENT, {}).get("count", 0)
        try:
            code, detail = daemon_request("/ipc/test-model/fail", {"status": 503, "count": 2})
            assert code == 204, (version, code, detail)
            receipt, _ = post(path, body("Fault model failure"))
            wait_until(
                lambda: model_requests() > before,
                timeout=60,
                message=f"{version}: the provider never called the model",
            )
            wait_until(
                lambda: ended(path)
                and (
                    REPLY in transcript(path)
                    or any(e["status"] == "failed" for e in runs(path))
                ),
                timeout=120,
                message=f"{version}: the turn did not settle after model failures",
            )
            failures = api("/ipc/test-model/fail")
            assert failures["failed"] >= 1, (version, failures)
        finally:
            clear_faults()
        requests = model_requests() - before
        outcome = "ok" if REPLY in transcript(path) else "failed"
        types = event_types(provider)
        retries = types.get(RETRY_EVENT, {}).get("count", 0) - retries_before
        # Every pinned version tries again by itself: two retries announced,
        # and the third request answers (observed on 2.2.5, 2.4.3 and 2.5.1;
        # each sends session.retry.scheduled twice, attempt 2 then 3).
        assert (requests, outcome, retries) == (3, "ok", 2), (
            f"{version}: model 503 x2 -> {requests} model requests, outcome={outcome}, retry events={retries}"
        )
        print(
            f"{version}: model 503 x2 -> {requests} model requests, outcome={outcome}, retry events={retries}",
            flush=True,
        )

        # 2b. The model refuses the request outright: the run ends failed. A
        # failed run is where a server older than the pins sent the retired
        # session.error; the pinned version announces it its own way.
        path = fresh("model refusal")
        failed_before = event_types(provider).get("session.execution.failed", {}).get("count", 0)
        try:
            code, detail = daemon_request("/ipc/test-model/fail", {"status": 400, "count": 20})
            assert code == 204, (version, code, detail)
            receipt, _ = post(path, body("Fault model refusal"))
            assert receipt["status"] == "accepted", (version, receipt)
            wait_until(
                lambda: ended(path) and any(e["status"] == "failed" for e in runs(path)),
                timeout=120,
                message=f"{version}: the refused turn did not end failed",
            )
        finally:
            clear_faults()
        types = event_types(provider)
        failed = types.get("session.execution.failed", {}).get("count", 0) - failed_before
        assert failed >= 1 and not set(types) & RETIRED_EVENTS, (version, failed, sorted(types))
        print(f"{version}: model 400 -> the run ended failed with session.execution.failed x{failed}, no retired event", flush=True)

        # 3. The Daemon's prompt never reaches Native.
        path = fresh("reject")
        try:
            arm("reject", status=503)
            before = model_requests()
            receipt, _ = post(path, body("Fault reject"))
            assert receipt["status"] == "uncertain", (version, receipt)
            assert rule("reject")["hits"] == 1, (version, rule("reject"))
            unchanged_after_wait(before, "a rejected prompt reached the model")
        finally:
            clear_faults()
        # The Daemon closes the receipt itself once Native keeps answering
        # that it has no such message, and sends nothing on that result.
        lost = path + "/prompt-receipts/" + receipt["requestID"]
        wait_until(
            lambda: api(lost)["status"] == "rejected",
            timeout=45,
            message=f"{version}: the receipt of a prompt Native never saw stayed uncertain",
        )
        assert model_requests() == before, (version, model_requests() - before)
        assert REPLY not in transcript(path), f"{version}: the lost prompt was answered"
        # The session is usable again: a new prompt runs, and it can be removed.
        receipt, _ = post(path, body("Fault after reject"))
        assert receipt["status"] == "accepted", (version, receipt)
        wait_until(
            lambda: REPLY in transcript(path) and ended(path),
            timeout=60,
            message=f"{version}: the session did not run a prompt after the lost one was closed",
        )
        assert model_requests() == before + 1, (version, model_requests() - before)
        code, detail = daemon_request(
            path + "/manage", {**owner(), "action": "delete", "title": "Fault reject"}
        )
        assert 200 <= code < 300, (version, code, detail)
        print(
            f"{version}: a prompt Native never saw is closed as rejected without a resend, and the session runs and can be removed",
            flush=True,
        )

        # 4 and 5. Native takes the prompt, the Daemon sees a 503 or no answer.
        accepted_faults = [("replace", {"status": 503}, "a 503 after Native accepted")]
        accepted_faults.extend(("lose", {}, "a lost answer after Native accepted") for _ in range(losses))
        for mode, extra, label in accepted_faults:
            path = fresh(mode)
            try:
                arm(mode, **extra)
                before = model_requests()
                sent = body(f"Fault {mode}")
                receipt, _ = post(path, sent)
                assert receipt["status"] == "uncertain", (version, mode, receipt)
                assert rule(mode)["hits"] == 1, (version, rule(mode))
            finally:
                clear_faults()
            wait_until(
                lambda: model_requests() >= before + 1,
                timeout=60,
                message=f"{version}: {mode}: Native did not run the accepted prompt",
            )
            wait_until(
                lambda: REPLY in transcript(path) and ended(path),
                timeout=60,
                message=f"{version}: {mode}: the turn did not settle with the fixture reply",
            )
            assert model_requests() == before + 1, (version, mode, model_requests() - before)
            # The Daemon's own follow-up finds the message; nothing asked for it.
            settles(receipt["requestID"], "accepted", 60, f"{mode}: the follow-up")
            repeat, _ = post(path, sent)
            assert repeat["requestID"] == receipt["requestID"], (version, mode, repeat, receipt)
            assert repeat["messageID"] == receipt["messageID"], (version, mode, repeat, receipt)
            assert repeat["status"] == "accepted", (version, mode, repeat)
            unchanged_after_wait(before + 1, f"{mode}: the repeated POST called the model again")
            code, detail = daemon_request(
                path + "/manage", {**owner(), "action": "delete", "title": f"Fault {mode}"}
            )
            assert 200 <= code < 300, (version, mode, code, detail)
            print(
                f"{version}: {label} -> receipt uncertain, one model request, accepted by the follow-up, repeat POST reports accepted",
                flush=True,
            )

        # 5b. Sends other than plain text. Native keeps a prompt under the
        # message ID it was sent with, whatever the prompt carries, so the
        # Daemon's own follow-up accepts one that Native took and closes one
        # that Native never saw as rejected, as for plain text. A command
        # carries no message ID: what Native did with it cannot be looked up,
        # so its receipt stays uncertain and says that nothing follows it any
        # more. The outcomes are asserted after the last version, so that one
        # run reports every kind on every pinned version.
        failed_before = len(KINDS_FAILED)
        prompt_fields, command_fields = request_fields(provider, "/prompt"), request_fields(provider, "/command")
        print(f"{version}: body fields of POST …/prompt {prompt_fields}, of POST …/command {command_fields}", flush=True)
        expect(
            prompt_fields is not None and "id" in prompt_fields and command_fields is not None and "id" not in command_fields,
            f"{version}: the API document lists a message ID for POST …/prompt and none for POST …/command",
        )
        (directory / "sample.txt").write_text("Scoped text reference\n")

        def ref(kind, value):
            return {"kind": kind, "value": value, "workspace": workspace}

        probe = fresh("choices")
        choices = wait_until(
            lambda: (lambda c: c if all(c.get(k) for k in ("agent", "command", "skill")) else None)(
                api(probe + "/native-choices")
            ),
            timeout=25,
            message=f"{version}: no Native agents, commands or skills",
        )
        command = next((c["id"] for c in choices["command"] if c["id"] == "init"), choices["command"][0]["id"])
        text_file = base64.b64encode(b"Attached fixture text\n").decode()
        image_file = base64.b64encode(tiny_png()).decode()
        review_dir = ROOT / "test-workspaces" / f"faults-review-{version}"
        review_dir.mkdir()

        def git(*args):
            subprocess.check_output(
                ["git", "-C", str(review_dir), "-c", "user.name=Fixture", "-c", "user.email=fixture@localhost", *args]
            )

        git("init", "-q", "-b", "main", "--template=")
        (review_dir / "draft.txt").write_text("initial\n")
        git("add", "draft.txt")
        git("commit", "-qm", "base")
        (review_dir / "draft.txt").write_text("changed for review\n")
        review_project = api("/api/projects", accepted({"directory": str(review_dir)}))
        review_workspace = review_project["workspaces"][0]["id"]

        def review_session(name):
            base = {
                "project": review_project["id"],
                "workspace": review_workspace,
                "provider": provider["id"],
                "model": "demo/demo",
                "agent": "build",
                "title": f"Fault {name}",
            }
            source = api("/api/sessions", base)
            row = api("/api/sessions", {**base, "reviewSource": source["key"]})
            return "/api/sessions/" + quote(row["key"], safe="")

        def review_owner():
            return {**owner(), "project": review_project["id"], "workspace": review_workspace}

        kinds = [
            ("text attachment", fresh, {"attachments": [{"name": "note.txt", "mime": "text/plain", "data": text_file}]}, owner),
            ("image attachment", fresh, {"attachments": [{"name": "dot.png", "mime": "image/png", "data": image_file}]}, owner),
            ("file reference", fresh, {"native": {"references": [ref("file", "sample.txt")]}}, owner),
            ("skill reference", fresh, {"native": {"references": [ref("skill", choices["skill"][0]["id"])]}}, owner),
            ("agent reference", fresh, {"native": {"references": [ref("agent", choices["agent"][0]["id"])]}}, owner),
            ("read-only review", review_session, {}, review_owner),
            ("command", fresh, {"native": {"references": [ref("command", command)]}}, owner),
        ]

        def dispatch(case, payload):
            """POST the send while one fault is armed for it; Native takes it only under "replace"."""
            arm(case["mode"], status=503, path=COMMAND_PATH if case["kind"] == "command" else PROMPT_PATH)
            try:
                code, data = daemon_request(case["path"] + "/prompt", payload)
                case["hits"] = rule(case["mode"])["hits"]
            finally:
                clear_faults()
            case["text"] = payload["text"]
            if code == 202:
                case["receipt"] = json.loads(data)
            else:
                case["refused"] = (code, data.decode(errors="replace")[:200])

        def wanted(case):
            kind, mode = case["kind"], case["mode"]
            if kind == "command":
                return {"posted": True, "status": "uncertain", "unresolved": True}
            if mode == "replace":
                return {"posted": True, "status": "accepted", "held": True, "equal": True}
            want = {"posted": True, "status": "rejected", "held": False}
            if kind != "steering":
                # Nothing ran (the base turn of a steer is answered either way).
                want["answered"] = False
            return want

        def outcome(case):
            """What the Daemon stored for the send, and what Native shows of it."""
            got = {"posted": "receipt" in case and case.get("hits") == 1 and case["receipt"]["status"] == "uncertain"}
            if "receipt" not in case:
                return got
            got["status"] = stored_status(case["receipt"]["requestID"])
            if case["kind"] == "command":
                # Read over HTTP: the Daemon reports whether it still follows it.
                receipt = api(case["path"] + "/prompt-receipts/" + case["receipt"]["requestID"])
                got["unresolved"] = receipt.get("unresolved") is True
                return got
            messages = api(case["path"])["messages"]
            mine = next((m for m in messages if m.get("id") == case["receipt"]["messageID"]), None)
            got["held"] = mine is not None
            if mine is not None:
                got["equal"] = mine.get("text") == case["text"]
            got["answered"] = REPLY in json.dumps(messages, ensure_ascii=False)
            return got

        def settle_cases(cases, timeout=120):
            def matches(case):
                want, got = wanted(case), outcome(case)
                return {k: got.get(k) for k in want} == want, got

            def done(case):
                matched, got = matches(case)
                if not got["posted"]:
                    return True
                # A send that Native took is settled once its turn ended.
                return matched and (not got.get("held") or ended(case["path"]))

            deadline = time.monotonic() + timeout
            while time.monotonic() < deadline and not all(done(c) for c in cases):
                time.sleep(1)
            for case in cases:
                matched, got = matches(case)
                note = f" ({case['refused']})" if "refused" in case else ""
                print(f"{version}: {case['kind']}, {case['mode']}: {json.dumps(got)}{note}", flush=True)
                expect(matched, f"{version}: {case['kind']}, {case['mode']}: got {got}, want {wanted(case)}{note}")

        # Native never sees the send, and nothing reaches the model.
        before = model_requests()
        cases = []
        for kind, make, fields, who in kinds:
            case = {"kind": kind, "mode": "reject", "path": make(f"{kind} reject")}
            dispatch(case, {**who(), "requestID": secrets.token_hex(16), "text": f"Fault {kind} reject", **fields})
            cases.append(case)
        settle_cases(cases)
        expect(model_requests() == before, f"{version}: sends Native never saw made {model_requests() - before} model requests")

        # Native takes the send and the Daemon sees a 503.
        cases = []
        for kind, make, fields, who in kinds:
            case = {"kind": kind, "mode": "replace", "path": make(f"{kind} replace")}
            dispatch(case, {**who(), "requestID": secrets.token_hex(16), "text": f"Fault {kind} replace", **fields})
            cases.append(case)
        settle_cases(cases)

        # Steering, sent while a turn runs: the model holds the turn.
        cases = []
        api("/ipc/test-model/hold", method="POST")
        try:
            for mode in ("reject", "replace"):
                path = fresh(f"steering {mode}")
                post(path, body(f"Fault steering base {mode}"))
                cases.append({"kind": "steering", "mode": mode, "path": path})
            for case in cases:
                wait_until(
                    lambda case=case: any(e["status"] == "running" for e in runs(case["path"])),
                    timeout=30,
                    message=f"{version}: steering {case['mode']}: the first turn did not run",
                )
            for case in cases:
                dispatch(case, {**body(f"Fault steering {case['mode']}"), "native": {"delivery": "steer"}})
        finally:
            api("/ipc/test-model/release", method="POST")
        settle_cases(cases)
        if len(KINDS_FAILED) == failed_before:
            print(
                f"{version}: attachments, references, a review and steering are accepted when Native took them and "
                "rejected when it never saw them; a command stays uncertain and unresolved",
                flush=True,
            )

        # 6. A slow Native answer is still a normal turn.
        path = fresh("delay")
        try:
            arm("delay", delayMs=1500)
            receipt, elapsed = post(path, body("Fault delay"))
            assert elapsed >= 1.4, f"{version}: the delayed POST took {elapsed:.2f}s"
            assert receipt["status"] == "accepted", (version, receipt)
            assert rule("delay")["hits"] == 1, (version, rule("delay"))
        finally:
            clear_faults()
        wait_until(
            lambda: REPLY in transcript(path) and ended(path),
            timeout=60,
            message=f"{version}: the delayed turn did not settle with the fixture reply",
        )
        print(f"{version}: a {elapsed:.1f}s Native answer -> receipt accepted, turn settled", flush=True)

        # 7. Native restarts while a receipt is uncertain. Its follow-up ends
        # with the old process; the new one's history closes what was left.
        path = fresh("restart reject")
        try:
            arm("reject", status=503)
            before = model_requests()
            receipt, _ = post(path, body("Fault restart reject"))
            assert receipt["status"] == "uncertain", (version, receipt)
        finally:
            clear_faults()
        restart()
        settles(receipt["requestID"], "rejected", 60, "a prompt Native never saw, after a restart")
        assert model_requests() == before, (version, model_requests() - before)
        assert REPLY not in transcript(path), f"{version}: the lost prompt was answered"
        again, _ = post(path, body("Fault after restart"))
        assert again["status"] == "accepted", (version, again)
        wait_until(
            lambda: REPLY in transcript(path) and ended(path),
            timeout=60,
            message=f"{version}: the session did not run a prompt after the restart",
        )
        path = fresh("restart lose")
        try:
            arm("lose")
            receipt, _ = post(path, body("Fault restart lose"))
            assert receipt["status"] == "uncertain", (version, receipt)
        finally:
            clear_faults()
        restart()
        settles(receipt["requestID"], "accepted", 60, "a prompt Native took, after a restart")
        print(
            f"{version}: after a Native restart, a prompt it never saw is closed as rejected and one it took as accepted",
            flush=True,
        )

        # 8. A Native error whose answer holds outside text, and a prompt that
        # holds it; with the last version, while usage is sent to a collector
        # that does not answer (the browser step looks for that event too).
        code, detail = daemon_request(
            "/ipc/test-model/native-faults",
            {
                "provider": provider["id"],
                "method": "POST",
                "path": "^/api/session$",
                "mode": "reject",
                "status": 500,
                "body": json.dumps({"error": {"message": f"{SECRET_PROMPT} {SECRET_KEY} {SECRET_ACCOUNT}"}}),
            },
        )
        assert code == 204, (version, code, detail)
        try:
            code, detail = daemon_request(
                "/api/sessions",
                {
                    "project": project["id"],
                    "workspace": workspace,
                    "provider": provider["id"],
                    "model": "demo/demo",
                    "agent": "build",
                    "title": "Fault diagnostics",
                },
            )
        finally:
            clear_faults()
        assert code == 502 and SECRET_ACCOUNT in detail.decode(), (version, code, detail)
        RECORDED["error"] += detail.decode()
        keep_events()
        if provider is providers[-1]:
            telemetry(True, "Bearer " + SECRET_KEY)
        path = fresh("diagnostics")
        receipt, _ = post(path, body(SECRET_PROMPT))
        assert receipt["status"] == "accepted", (version, receipt)
        wait_until(
            lambda: REPLY in transcript(path) and ended(path),
            timeout=60,
            message=f"{version}: the turn with the prompt sentinel did not settle",
        )
        RECORDED["transcript"] += transcript(path)
        # A draft for the same session, as a browser hands it to the Daemon.
        code, detail = daemon_request(path + "/draft", {"text": SECRET_DRAFT}, method="PUT")
        assert code == 200, (version, code, detail)
        RECORDED["draft"] += json.dumps(api("/api/shared"), ensure_ascii=False)
        print(f"{version}: a Native error with outside text, a prompt sentinel and a draft sentinel were sent", flush=True)

        # 9. The Native event types this provider sent since the Daemon started.
        types = event_types(provider)
        print(f"{version} native event types: " + ", ".join(sorted(types)), flush=True)
        # Names of servers older than the pins (instance.RETIRED_EVENTS). A
        # pinned binary that sent one would mean the schema summaries are not
        # the whole of what it sends.
        legacy = sorted(set(types) & RETIRED_EVENTS)
        assert not legacy, f"{version} sent events its schema does not declare: {legacy}"
        print(f"{version}: {len(types)} event types, none of the {len(RETIRED_EVENTS)} retired names", flush=True)
        target = os.environ.get("EZ_FAULT_EVENT_SAMPLES")
        if target:
            Path(target, f"native-events-{version}.json").write_text(
                json.dumps(types, ensure_ascii=False, indent=2, sort_keys=True) + "\n"
            )

    try:
        check_diagnostics(providers)
    except BaseException:
        if api("/api/telemetry")["enabled"]:
            telemetry(False)
        raise
    assert not KINDS_FAILED, "sends other than plain text:\n" + "\n".join(KINDS_FAILED)
    # The export stays on with usage it could not send: the browser step
    # (diagnostics-live.pw.ts) sees it fail again after saving, then turns it off.
    print(f"Fault injection reached every registered provider: {', '.join(p['version'] for p in providers)}.", flush=True)


if __name__ == "__main__":
    main()
