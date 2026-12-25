#!/usr/bin/env python3
"""Put the registry of the isolated instance in the two bad states the diagnostics screen shows.

  refused   On every registered Provider: with the registry's writes refused
            (the test model's control), a change is refused with the Daemon's
            sentence, a running turn is still interrupted, the store reports
            the refused write and `store.unsaved`; once writes are let through
            the same change succeeds. Writes the session pair the browser step
            uses next (store-refused-browser.json).
  damage    Stops the Daemon, keeps a copy of the registry, overwrites pages of
            a table added for the purpose (as store_health_test.go does) and
            starts the Daemon: the integrity check reports the file damaged
            and `store.damaged` once.
  restore   Stops the Daemon, puts the copy back and starts it: the check
            reports the file intact.
"""

import contextlib
import json
import os
import secrets
import shutil
import sqlite3
import subprocess
import sys
import time
from pathlib import Path
from urllib.parse import quote

from instance import ISOLATED, ROOT, accepted, daemon_request, registered_providers, wait_until
from instance import daemon_json as api

REGISTRY = ROOT / "projects.sqlite"
COPY = ROOT / "store-fault-copy.sqlite"
REFUSED_BROWSER = ROOT / "store-refused-browser.json"
DAMAGED_BROWSER = ROOT / "store-damaged-browser.json"
CONTROL = "/ipc/test-model/store-writes"
REFUSED = "Daemon 작업 요청을 저장하지 못했습니다."
UNSAVED = "저장소에 기록하지 못한 채 멈춤 요청을 받았습니다."


def dev(*args):
    subprocess.run([str(Path(__file__).with_name("dev")), *args], check=True, timeout=180)


def ready_providers():
    registered = registered_providers()

    def ready():
        rows = api("/api/state")["providers"]
        if len(rows) == len(registered) and all(
            p["lifecycle"] == "running" and all(p["health"].values()) and p["models"] for p in rows
        ):
            return rows
        return None

    return wait_until(ready, timeout=90, message="Native providers were not ready")


def store():
    return api("/api/diagnostics")["store"]


def checked():
    """The integrity check's result once the Daemon has one; it starts with none, then checking."""
    integrity = store()["integrity"]
    return integrity if integrity["state"] in ("ok", "damaged", "unreadable") else None


def events(code):
    return [e for e in api("/api/diagnostics")["events"] if e["code"] == code]


def refuse(on):
    code, detail = daemon_request(CONTROL, {"refuse": on})
    assert code == 204, (on, code, detail)


def control_model(action):
    code, detail = daemon_request(f"/ipc/test-model/{action}", method="POST")
    assert code == 204, (action, code, detail)


def refused():
    providers = sorted(ready_providers(), key=lambda p: p["version"])
    assert store().get("writeRefused") is None, store()
    pairs = []
    for provider in providers:
        version = provider["version"]
        directory = ROOT / "test-workspaces" / f"store-{version}"
        directory.mkdir(parents=True)
        project = api("/api/projects", accepted({"directory": str(directory)}))
        workspace = project["workspaces"][0]["id"]

        def owner():
            state = api("/api/state")
            epoch = next(p["epoch"] for p in state["providers"] if p["id"] == provider["id"])
            return {"project": project["id"], "workspace": workspace, "epoch": epoch, "generation": state["epoch"]}

        def session(title):
            row = api("/api/sessions", {
                "project": project["id"], "workspace": workspace, "provider": provider["id"],
                "model": "demo/demo", "agent": "build", "title": title,
            })
            return row, "/api/sessions/" + quote(row["key"], safe="")

        def rename(path, title):
            return daemon_request(path + "/manage", {**owner(), "action": "rename", "title": title})

        def status(path):
            return api(path)["session"]["status"]

        # Desktop and mobile must not share a pair. The first successful
        # rename would make the second browser submit an unchanged title.
        _, renamed = session(f"Store rename {version}")
        _, stopped = session(f"Store stop {version}")
        labels = (version, f"{version} 모바일") if len(providers) == 1 else (version,)
        for label in labels:
            rename_title, stop_title = f"저장소 이름 {label}", f"저장소 중단 {label}"
            browser_rename, _ = session(rename_title)
            browser_stop, _ = session(stop_title)
            pairs.append({"provider": provider["id"], "version": version, "rename": browser_rename["key"], "stop": browser_stop["key"],
                          "renameTitle": rename_title, "stopTitle": stop_title})

        unsaved = len(events("store.unsaved"))
        before = int(time.time() * 1000)
        control_model("hold")
        try:
            code, detail = daemon_request(stopped + "/prompt", {**owner(), "requestID": secrets.token_hex(16), "text": "Store stop"})
            assert code == 202, (version, code, detail)
            wait_until(lambda: status(stopped) == "running", timeout=30, message=f"{version}: the held turn did not run")
            refuse(True)
            try:
                code, detail = rename(renamed, f"Store renamed {version}")
                assert code == 503 and detail.decode().strip() == REFUSED, (version, code, detail)
                held = owner()
                code, detail = daemon_request(stopped + "/interrupt", {"epoch": held["epoch"], "generation": held["generation"]})
                assert code == 204, (version, code, detail)
                wait_until(lambda: status(stopped) != "running", timeout=30, message=f"{version}: the interrupted turn kept running")
                shown = store().get("writeRefused") or {}
                assert shown.get("kind") == "readonly" and shown.get("at", 0) >= before, (version, shown)
                wait_until(lambda: len(events("store.unsaved")) > unsaved, timeout=10, message=f"{version}: no store.unsaved")
                assert events("store.unsaved")[0]["message"] == UNSAVED, events("store.unsaved")
            finally:
                refuse(False)
        finally:
            control_model("release")
        code, detail = rename(renamed, f"Store renamed {version}")
        assert 200 <= code < 300, (version, code, detail)
        assert api(renamed)["session"]["title"] == f"Store renamed {version}", version
        print(f"{version}: with the registry's writes refused a rename is refused with the Daemon's sentence, "
              "a running turn is interrupted, the store reports a refused write (readonly) and store.unsaved; "
              "with writes let through the rename succeeds", flush=True)
    REFUSED_BROWSER.write_text(json.dumps({"sessions": pairs}, ensure_ascii=False))


def checkpoint(path):
    with contextlib.closing(sqlite3.connect(path)) as db:
        db.execute("PRAGMA wal_checkpoint(TRUNCATE)").fetchall()


def damage():
    ready_providers()
    dev("stop-daemon")
    # The Daemon closed the registry; fold what its log still holds into the
    # file so that the copy is the whole registry.
    checkpoint(REGISTRY)
    wal = Path(str(REGISTRY) + "-wal")
    assert not wal.exists() or wal.stat().st_size == 0, wal.stat().st_size
    shutil.copy2(REGISTRY, COPY)
    os.chmod(COPY, 0o600)
    # As store_health_test.go does: a table of its own, then a run of its
    # pages overwritten, away from the header, the schema and the tables the
    # Daemon reads. The pages are leaves of the table's index: SQLite's check
    # walks past them and lists what it found. (Overwriting leaves of the
    # table itself makes the check stop at the first with SQLITE_CORRUPT; the
    # Daemon then reports the file damaged without a count of findings.)
    with contextlib.closing(sqlite3.connect(REGISTRY)) as db:
        page_size = db.execute("PRAGMA page_size").fetchone()[0]
        db.execute("CREATE TABLE store_fault_filler(id INTEGER PRIMARY KEY, body TEXT)")
        db.execute("CREATE INDEX store_fault_filler_body ON store_fault_filler(body)")
        db.executemany("INSERT INTO store_fault_filler(body) VALUES(?)", [(chr(ord("a") + i % 26) * 300,) for i in range(400)])
        db.commit()
        db.execute("PRAGMA wal_checkpoint(TRUNCATE)").fetchall()
        leaves = [row[0] for row in db.execute(
            "SELECT pageno FROM dbstat WHERE name='store_fault_filler_body' AND pagetype='leaf' ORDER BY pageno"
        )]
    assert len(leaves) >= 8, leaves
    pages = leaves[2:8]
    with open(REGISTRY, "r+b") as file:
        for page in pages:
            file.seek((page - 1) * page_size)
            file.write(b"\xa5" * page_size)
    with contextlib.closing(sqlite3.connect(REGISTRY.as_uri() + "?mode=ro", uri=True)) as db:
        found = [row[0] for row in db.execute("PRAGMA quick_check(64)")]
        tables = db.execute("SELECT count(*) FROM projects").fetchone()[0]
    assert found and found != ["ok"], found
    print(f"registry damaged: index pages {pages} overwritten; quick_check reports {len(found)} findings; "
          f"{tables} Projects still read", flush=True)
    dev("start")
    ready_providers()
    integrity = wait_until(checked, timeout=60, message="the integrity check did not finish")
    assert integrity["state"] == "damaged" and integrity.get("findings", 0) > 0, integrity
    time.sleep(6)
    damaged = events("store.damaged")
    assert len(damaged) == 1 and damaged[0]["level"] == "error", damaged
    report = json.dumps(api("/api/diagnostics"), ensure_ascii=False)
    assert str(ROOT) not in report, "the diagnostics answer names the instance root"
    DAMAGED_BROWSER.write_text(json.dumps({"findings": integrity["findings"], "message": damaged[0]["message"]}, ensure_ascii=False))
    print(f"the Daemon started on the damaged registry: integrity damaged with {integrity['findings']} findings, "
          "one store.damaged event", flush=True)


def restore():
    dev("stop-daemon")
    for suffix in ("-wal", "-shm"):
        with contextlib.suppress(FileNotFoundError):
            os.remove(str(REGISTRY) + suffix)
    os.replace(COPY, REGISTRY)
    dev("start")
    ready_providers()
    integrity = wait_until(checked, timeout=60, message="the integrity check did not finish")
    assert integrity["state"] == "ok" and "findings" not in integrity, integrity
    assert not events("store.damaged"), events("store.damaged")
    print("the registry put back: integrity ok, no store.damaged event", flush=True)


if __name__ == "__main__":
    assert ISOLATED and os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") == "1"
    steps = {"refused": refused, "damage": damage, "restore": restore}
    if len(sys.argv) != 2 or sys.argv[1] not in steps:
        sys.exit(f"usage: {sys.argv[0]} {'|'.join(steps)}")
    steps[sys.argv[1]]()
