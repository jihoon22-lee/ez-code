#!/usr/bin/env python3
"""Inject model and Native faults on two pinned V2 servers and follow each prompt receipt."""

import contextlib
import json
import os
import secrets
import sqlite3
import time
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import ISOLATED, ROOT, daemon_request, wait_until
from instance import daemon_json as api

REPLY = "완료했습니다."
RUNNING = ("running", "busy", "retry", "queued")
TERMINAL = ("succeeded", "failed", "interrupted")
PROMPT_PATH = "^/api/session/[^/]+/prompt$"
RETRY_EVENT = "session.retry.scheduled"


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


def main():
    assert ISOLATED and os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") == "1"

    def ready_providers():
        rows = api("/api/state")["providers"]
        if len(rows) == 2 and all(
            p["lifecycle"] == "running" and all(p["health"].values()) and p["models"]
            for p in rows
        ):
            return rows
        return None

    providers = sorted(
        wait_until(ready_providers, timeout=80, message="Native providers were not ready"),
        key=lambda p: p["version"],
    )
    assert {p["version"] for p in providers} == {"2.2.5", "2.4.3"}, [
        p["version"] for p in providers
    ]
    clear_faults()

    for provider in providers:
        version = provider["version"]
        directory = ROOT / "test-workspaces" / f"faults-{version}"
        directory.mkdir(parents=True)
        project = api("/api/projects", {"directory": str(directory)})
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
        print(
            f"{version}: model 503 x2 -> {requests} model requests, outcome={outcome}, retry events={retries}",
            flush=True,
        )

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
        for mode, extra, label in (
            ("replace", {"status": 503}, "a 503 after Native accepted"),
            ("lose", {}, "a lost answer after Native accepted"),
        ):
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

        # 8. The Native event types this provider sent since the Daemon started.
        types = event_types(provider)
        print(f"{version} native event types: " + ", ".join(sorted(types)), flush=True)
        target = os.environ.get("EZ_FAULT_EVENT_SAMPLES")
        if target:
            Path(target, f"native-events-{version}.json").write_text(
                json.dumps(types, ensure_ascii=False, indent=2, sort_keys=True) + "\n"
            )

    print("Fault injection reached both pinned providers.", flush=True)


if __name__ == "__main__":
    main()
