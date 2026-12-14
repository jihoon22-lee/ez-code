#!/usr/bin/env python3
"""Follow one session per native server from its first prompt to its permanent removal."""

import contextlib
import json
import os
import sqlite3
import subprocess
import uuid
from pathlib import Path
from urllib.parse import quote

from instance import accepted, ISOLATED, ROOT, daemon_request, every_pin_registered, wait_until
from instance import daemon_json as api

REPLY = "완료했습니다."
RUNNING = ("running", "busy", "retry", "queued")
# Rows the Daemon derives from a session and keeps in its own registry.
DERIVED = ("session_checkpoints", "prompt_queue", "session_archives", "session_plans")


def umask_of(pid):
    for line in (Path("/proc") / str(pid) / "status").read_text().splitlines():
        if line.startswith("Umask:"):
            return int(line.split()[1], 8)
    raise AssertionError(f"no umask for process {pid}")


def derived_rows(key):
    with contextlib.closing(
        sqlite3.connect((ROOT / "projects.sqlite").as_uri() + "?mode=ro", uri=True)
    ) as conn:
        return {
            table: conn.execute(
                f"SELECT count(*) FROM {table} WHERE session=?", (key,)
            ).fetchone()[0]
            for table in DERIVED
        }


def main():
    if not ISOLATED:
        raise SystemExit("Run this check in a disposable instance")
    registered = every_pin_registered()

    def configured_providers():
        rows = api("/api/state")["providers"]
        if len(rows) == len(registered) and all(
            p["lifecycle"] == "running"
            and all(p["health"].values())
            and p["models"]
            and p["agents"]
            for p in rows
        ):
            return rows
        return None

    providers = wait_until(
        configured_providers,
        timeout=80,
        message="Native model and agent catalogs were not ready",
    )
    # The roles write the user's files with the mask of the shell that started
    # them, not owner-only: the Daemon, and each native server it started.
    mask = umask_of(os.getpid())
    assert umask_of(api("/ipc")["pid"]) == mask, oct(umask_of(api("/ipc")["pid"]))
    for provider in providers:
        assert umask_of(provider["pid"]) == mask, (provider["id"], oct(umask_of(provider["pid"])))
    assert (ROOT.stat().st_mode & 0o777) == 0o700, oct(ROOT.stat().st_mode)
    for name in ("projects.sqlite", "daemon.sock", "daemon.log"):
        assert (ROOT / name).stat().st_mode & 0o077 == 0, (name, oct((ROOT / name).stat().st_mode))
    repo = ROOT / "test-workspaces" / "session-lifecycle"
    repo.mkdir(parents=True)
    git_env = {
        "PATH": os.environ["PATH"],
        "GIT_CONFIG_GLOBAL": "/dev/null",
        "GIT_CONFIG_NOSYSTEM": "1",
    }
    for words in (
        ("init", "-q"),
        (
            "-c",
            "user.name=fixture",
            "-c",
            "user.email=fixture@localhost",
            "commit",
            "--allow-empty",
            "-qm",
            "fixture",
        ),
    ):
        subprocess.run(["git", *words], env=git_env, cwd=repo, check=True)
    project = api("/api/projects", accepted({"directory": str(repo)}))
    workspace = project["workspaces"][0]["id"]
    note, extra = repo / "note.txt", repo / "extra.txt"

    for provider in providers:
        version = provider["version"]
        created = api(
            "/api/sessions",
            {
                "project": project["id"],
                "workspace": workspace,
                "provider": provider["id"],
                "model": provider["models"][0],
                "agent": provider["agents"][0],
            },
        )
        key = created["key"]
        path = "/api/sessions/" + quote(key, safe="")

        def session():
            return api(path)["session"]

        def settled():
            return session()["status"] not in RUNNING

        def transcript():
            return json.dumps(api(path)["messages"], ensure_ascii=False)

        def owner():
            state = api("/api/state")
            epoch = next(p["epoch"] for p in state["providers"] if p["id"] == provider["id"])
            return {
                "project": project["id"],
                "workspace": workspace,
                "epoch": epoch,
                "generation": state["epoch"],
            }

        def send(text):
            # The request the web client sends: a receipt ID and the owner it shows.
            code, detail = daemon_request(
                path + "/prompt",
                {**owner(), "requestId": uuid.uuid4().hex, "text": text},
            )
            assert code == 202, (code, detail)

        def prompt(text):
            seen = transcript().count(REPLY)
            send(text)
            wait_until(
                lambda: transcript().count(REPLY) > seen and settled(),
                timeout=40,
                message=f"{version}: no reply to {text!r}",
            )

        # A session opened without a name takes it from the first prompt it
        # accepts, cut at sixty UTF-16 units, and keeps it afterwards.
        assert session()["title"] == "새 세션", session()["title"]
        first = f"결제 모듈의 환불 경로를 {version} 서버에서 점검하고 실패하는 시험부터 고쳐 주세요. 그런 다음 변경 내용을 요약해 주세요."
        note.write_text("one\n")
        prompt(first)
        title = wait_until(
            lambda: session()["title"] != "새 세션" and session()["title"],
            message=f"{version}: the first prompt did not name the session",
        )
        assert first.startswith(title) and len(title.encode("utf-16-le")) // 2 <= 60, title
        assert len(title) >= 30, title
        prompt("두 번째 프롬프트")
        assert session()["title"] == title, session()["title"]

        # A restore first keeps what it replaces, and that copy can be put back.
        listed = api(path + "/checkpoints")["checkpoints"]
        assert len(listed) == 2, listed
        target = next(item for item in listed if item["label"].startswith(first[:20]))
        note.write_text("two\n")
        extra.write_text("added after the checkpoint\n")
        restored = api(path + f"/checkpoints/{target['id']}/restore", {})
        assert restored["ok"] and restored["id"] == target["id"], restored
        assert note.read_text() == "one\n" and not extra.exists()
        # The file the restore wrote back is as readable as one the user makes.
        assert note.stat().st_mode & 0o777 == 0o666 & ~mask, oct(note.stat().st_mode)
        undo = restored["undo"]
        after = api(path + "/checkpoints")["checkpoints"]
        assert [item["id"] for item in after] == [item["id"] for item in listed], after
        assert undo not in {item["id"] for item in after}
        reverted = api(path + f"/checkpoints/{undo}/restore", {})
        assert reverted["ok"], reverted
        assert note.read_text() == "two\n"
        assert extra.read_text() == "added after the checkpoint\n"
        extra.unlink()

        # A prompt queued behind a running turn is delivered once, after it.
        queued = f"대기열에서 전달된 프롬프트 {version}"
        item = uuid.uuid4().hex
        api("/ipc/test-model/hold", method="POST")
        try:
            seen = transcript().count(REPLY)
            send("실행 중인 차례")
            wait_until(
                lambda: not settled(),
                message=f"{version}: the held turn did not start",
            )
            code, detail = daemon_request(
                path + "/queue",
                {**owner(), "id": item, "text": queued, "action": "add", "revision": 0},
            )
            assert code == 204, (code, detail)
            waiting = api(path + "/queue")
            assert [(q["id"], q["state"]) for q in waiting] == [(item, "waiting")], waiting
            assert queued not in transcript()
            # Permanent removal waits for the turn and for the queue.
            code, _ = daemon_request(
                path + "/manage", {**owner(), "action": "delete", "title": title}
            )
            assert code == 409, code
        finally:
            api("/ipc/test-model/release", method="POST")
        wait_until(
            lambda: api(path + "/queue") == []
            and transcript().count(REPLY) >= seen + 2
            and settled(),
            timeout=60,
            message=f"{version}: the queued prompt was not delivered",
        )
        assert transcript().count(queued) == 1, transcript().count(queued)
        assert session()["title"] == title

        # Permanent removal takes the Daemon's derived rows with it.
        before = derived_rows(key)
        assert before["session_checkpoints"] >= 3, before
        code, _ = daemon_request(
            path + "/manage", {**owner(), "action": "delete", "title": "다른 이름"}
        )
        assert code == 409, code
        code, detail = daemon_request(
            path + "/manage", {**owner(), "action": "delete", "title": title}
        )
        assert code == 204, (code, detail)
        code, _ = daemon_request(path)
        assert code == 404, code
        code, _ = daemon_request(path + "/checkpoints")
        assert code == 404, code
        wait_until(
            lambda: not any(derived_rows(key).values()),
            message=f"{version}: rows of the deleted session remained: {derived_rows(key)}",
        )
        assert all(s["key"] != key for s in api("/api/state")["sessions"])
        print(f"{version}: first-prompt name, restore and undo, queued delivery, permanent removal verified")

    assert note.read_text() == "two\n"


if __name__ == "__main__":
    main()
