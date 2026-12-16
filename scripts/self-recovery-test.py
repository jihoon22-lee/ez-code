#!/usr/bin/env python3
"""End real Providers and the real Daemon of a private instance and watch them come back.

Every process signalled here is one this instance recorded: a Provider from
native-processes.json, the Daemon from daemon.pid. Each is checked against the
recorded start time first, so a reused PID is never signalled.
"""

import json
import os
import re
import signal
import subprocess
import time
from pathlib import Path

from instance import ISOLATED, check_native_event_types, demo_project, gateway_json, one_serve_per_provider, registered_providers, supervisor_report, wait_until
from instance import ROOT as root
from instance import daemon_json as api

control = Path(__file__).with_name("dev")
complete = "완료했습니다."


def providers():
    return {p["id"]: p for p in api("/api/state")["providers"]}


def stat(pid):
    """(state, process group, start time) of a live process, else None."""
    try:
        fields = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()
    except (OSError, IndexError):
        return None
    if fields[0] in "ZX":
        return None
    return fields[0], int(fields[2]), fields[19]


def recorded():
    """The Native process groups the Daemon wrote down, by Provider."""
    record = json.loads((root / "native-processes.json").read_text())
    return {p["provider"]: p for p in record["processes"]}


def group(leader):
    """PIDs of the live processes in a process group."""
    found = []
    for entry in Path("/proc").iterdir():
        if entry.name.isdigit():
            seen = stat(int(entry.name))
            if seen and seen[1] == leader:
                found.append(int(entry.name))
    return found


def signal_provider(ident, signum):
    """Signal a Provider's leader after proving it is the recorded process."""
    view = providers()[ident]
    entry = recorded()[ident]
    assert entry["pid"] == view["pid"], (entry, view["pid"])
    seen = stat(entry["pid"])
    assert seen and seen[2] == entry["start"], "The recorded Provider process is not the running one"
    mark = f"XDG_RUNTIME_DIR={entry['profile']}/runtime".encode()
    assert mark in Path(f"/proc/{entry['pid']}/environ").read_bytes().split(b"\0")
    os.kill(entry["pid"], signum)
    return view


def running(ident, *, other_than, timeout):
    def ready():
        view = providers()[ident]
        if view["lifecycle"] == "running" and view.get("pid") not in (None, other_than) and all(view["health"].values()):
            return view

    return wait_until(ready, timeout=timeout, message=f"{ident} did not come back")


def answer(provider, title):
    """Run one prompt to completion and return the session key."""
    key = api(
        "/api/sessions",
        {"project": demo_project()["id"], "provider": provider["id"], "agent": provider["agents"][0], "model": "demo/demo", "title": title},
    )["key"]
    url = "/api/sessions/" + key
    api(url + "/prompt", {"text": "데모 응답을 확인해 줘."})
    wait_until(
        lambda: any(m["role"] == "assistant" and complete in m["text"] for m in api(url)["messages"]),
        message=f"{provider['id']} did not answer",
    )
    wait_until(lambda: api(url)["session"]["status"] in ("idle", "succeeded"))
    return key


def answered(key):
    return any(m["role"] == "assistant" and complete in m["text"] for m in api("/api/sessions/" + key)["messages"])


def check_provider_ends(ident, peers):
    """A Provider that is killed comes back by itself, and nothing else moves."""
    before = {pid: (p["pid"], p["epoch"]) for pid, p in peers.items()}
    earlier = answer(providers()[ident], "자동 재시작 전")
    old = signal_provider(ident, signal.SIGKILL)
    new = running(ident, other_than=old["pid"], timeout=60)
    assert new["epoch"] != old["epoch"]
    assert new.get("restarts", 0) >= 1, new
    assert stat(old["pid"]) is None
    entry = recorded()[ident]
    assert entry["pid"] == new["pid"], "The restarted Provider was not written down"
    assert answered(earlier), "The conversation from before the restart is gone"
    answer(new, "자동 재시작 후")
    now = providers()
    assert {pid: (now[pid]["pid"], now[pid]["epoch"]) for pid in before} == before, "Another Provider was disturbed"
    return new


def silence_ended(since, ident):
    """The seconds without an answer after which the Daemon ended ident's process.

    Read from what daemon.log gained after the byte offset since; exactly one
    such line is expected.
    """
    with (root / "daemon.log").open("rb") as log:
        log.seek(since)
        text = log.read().decode(errors="replace")
    found = re.findall(rf"provider {re.escape(ident)}: no answer for (?:(\d+)m)?(\d+)s, ending the process", text)
    assert len(found) == 1, f"{ident}: {len(found)} lines say why its process was ended"
    minutes, seconds = found[0]
    return int(minutes or 0) * 60 + int(seconds)


def check_providers_hang(registered):
    """Providers that stop answering are ended and started again.

    One Provider has a response running, held mid-answer by the test model.
    The Daemon gives a responding Provider a longer limit without an answer
    (EZ_CODE_TEST_PROVIDER_HANG_BUSY_SECONDS, which the recovery suite gives
    it in place of three minutes). First only the model stalls, for longer
    than that limit, while every Native process still answers: nothing is
    ended. Then every Provider is stopped at once: the responding one is
    ended after that limit, the idle ones after their three failed checks.
    """
    busy_limit = int(os.environ["EZ_CODE_TEST_PROVIDER_HANG_BUSY_SECONDS"])
    responding = next((r["id"] for r in registered if r["version"] == "2.4.3"), registered[0]["id"])
    views = providers()
    key = api(
        "/api/sessions",
        {"project": demo_project()["id"], "provider": responding, "agent": views[responding]["agents"][0], "model": "demo/demo", "title": "응답 중 멈춤"},
    )["key"]
    url = "/api/sessions/" + key
    api("/ipc/test-model/hold", method="POST")
    stopped = {}
    try:
        api(url + "/prompt", {"text": "응답하는 도중 멈추는 Provider를 확인해 줘."})
        wait_until(
            lambda: any(m["role"] == "assistant" and m["text"] for m in api(url)["messages"])
            and api(url)["session"]["status"] in ("running", "busy"),
            timeout=30,
            message="the held response did not start",
        )
        # The stream is silent while the model stalls, but the processes answer.
        mark = (root / "daemon.log").stat().st_size
        pids = {ident: view["pid"] for ident, view in providers().items()}
        stall = time.monotonic() + busy_limit + 10
        while time.monotonic() < stall:
            now = providers()
            assert {ident: view["pid"] for ident, view in now.items()} == pids and all(all(v["health"].values()) for v in now.values()), (
                "a Provider changed while only its model stalled", pids, now)
            time.sleep(5)
        with (root / "daemon.log").open("rb") as log:
            log.seek(mark)
            assert b"no answer for" not in log.read(), "the Daemon ended a Provider whose model stalled"
        assert api(url)["session"]["status"] in ("running", "busy"), api(url)["session"]
        mark = (root / "daemon.log").stat().st_size
        for ident in views:
            stopped[ident] = signal_provider(ident, signal.SIGSTOP)
        try:
            # Failed health checks of 20 s each until the limit is passed,
            # then the back-off.
            back = {ident: running(ident, other_than=view["pid"], timeout=busy_limit + 120) for ident, view in stopped.items()}
        finally:
            for ident, view in stopped.items():
                seen = stat(view["pid"])
                if seen and seen[2] == recorded().get(ident, {}).get("start"):
                    os.kill(view["pid"], signal.SIGCONT)
    finally:
        api("/ipc/test-model/release", method="POST")
    silent = {}
    for ident, view in stopped.items():
        assert stat(view["pid"]) is None, f"{ident}: the Provider that did not answer is still there"
        assert back[ident].get("restarts", 0) >= 1, back[ident]
        silent[ident] = silence_ended(mark, ident)
        if ident == responding:
            assert busy_limit <= silent[ident] < 180, (ident, silent[ident], busy_limit)
        else:
            assert 30 <= silent[ident] < busy_limit, (ident, silent[ident], busy_limit)
    # The response ended with its process and is not left running.
    status = wait_until(
        lambda: (s := api(url)["session"]["status"]) not in ("running", "busy", "retry") and s,
        timeout=60,
        message="the response of the ended process stayed running",
    )
    for ident in back:
        answer(back[ident], "응답 없음 뒤")
    return {ident: (views[ident]["version"], silent[ident]) for ident in stopped}, responding, status


def check_second_daemon_refused():
    """A second Daemon on the instance is refused before it changes anything."""
    daemon = json.loads((root / "daemon.pid").read_text())
    seen = stat(daemon["pid"])
    assert seen and seen[2] == daemon["start"], "The recorded Daemon is not the running one"
    before = {ident: (p["pid"], p["epoch"]) for ident, p in providers().items()}
    record = (root / "native-processes.json").read_bytes()
    # A healthy Daemon's crash record is empty, and an empty one is not
    # rotated; with a line in it, a second Daemon that opened the record
    # before the lock would move it aside.
    with (root / "daemon-crash.log").open("a") as written:
        written.write("crash record of the running Daemon\n")
    crash = {name: (root / name).read_bytes() for name in ("daemon-crash.log", "daemon-crash.log.1") if (root / name).exists()}
    # Started the way the running one was: same program, same environment.
    env = dict(
        entry.split(b"=", 1) for entry in Path(f"/proc/{daemon['pid']}/environ").read_bytes().split(b"\0") if b"=" in entry
    )
    second = subprocess.run(
        [daemon["exe"], "daemon"], env=env, stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=60
    )
    assert second.returncode != 0 and "already running" in second.stderr, (second.returncode, second.stderr)
    assert api("/ipc")["pid"] == daemon["pid"]
    assert api("/ipc/health")["ok"] is True
    now = providers()
    assert {ident: (now[ident]["pid"], now[ident]["epoch"]) for ident in before} == before, "A Provider was disturbed"
    assert (root / "native-processes.json").read_bytes() == record, "The Native process record was rewritten"
    after = {name: (root / name).read_bytes() for name in ("daemon-crash.log", "daemon-crash.log.1") if (root / name).exists()}
    assert after == crash, "The crash record of the running Daemon was rotated"
    (root / "daemon-crash.log").write_text("")


def check_daemon_ends():
    """A killed Daemon is started again, and what it left behind is ended first."""
    log = (root / "supervisor.log").open("ab")
    supervisor = subprocess.Popen([control, "supervise"], stdin=subprocess.DEVNULL, stdout=log, stderr=log, start_new_session=True)
    stopped_provider = None
    try:
        wait_until(lambda: supervisor_report()["roles"].get("daemon") == "running", timeout=30)
        assert supervisor_report().get("daemonAnswers") is True
        assert api("/ipc/health")["ok"] is True

        views = providers()
        earlier = {ident: answer(view, "Daemon 종료 전") for ident, view in views.items()}
        # The Daemon's event counts end with it.
        check_native_event_types("recovery, before the Daemon is killed")
        gateway_before = json.loads((root / "gateway.pid").read_text())

        # One Provider is stopped (SIGSTOP) when its Daemon dies. It does not
        # stay that way: its process group is orphaned with a stopped member,
        # so the kernel hangs it up and continues it, and the signal its
        # parent's death sends ends it within milliseconds. Whether it is
        # gone by then or not, nothing of it may be left once the next
        # Daemon runs its Providers (checked below). A Provider that really
        # outlives its Daemon is ended by the next one in the Go tests, with
        # processes that ignore the signals.
        hung = sorted(views)[0]  # provider-v2, 2.4.3
        stopped_provider = recorded()[hung]
        signal_provider(hung, signal.SIGSTOP)

        daemon = json.loads((root / "daemon.pid").read_text())
        assert api("/ipc")["pid"] == daemon["pid"]
        seen = stat(daemon["pid"])
        assert seen and seen[2] == daemon["start"], "The recorded Daemon is not the running one"
        assert os.path.samefile(f"/proc/{daemon['pid']}/exe", daemon["exe"])
        killed = time.time()
        os.kill(daemon["pid"], signal.SIGKILL)

        def restarted():
            try:
                return api("/ipc", timeout=2)["pid"] != daemon["pid"]
            except (OSError, RuntimeError, ValueError):
                return False

        wait_until(restarted, timeout=90, message="The supervisor did not start the Daemon again")
        for ident, view in views.items():
            new = running(ident, other_than=view["pid"], timeout=90)
            assert stat(view["pid"]) is None, f"{ident} of the killed Daemon is still running"
            assert not group(view["pid"]), f"Processes of {ident} of the killed Daemon are still running"
            assert answered(earlier[ident]), "The conversation from before the Daemon ended is gone"
            answer(new, "Daemon 재시작 후")
        assert {p["pid"] for p in recorded().values()} == {p["pid"] for p in providers().values()}
        one_serve_per_provider("after the Daemon was killed and started again")

        # The Gateway was never touched and reaches the new Daemon.
        assert json.loads((root / "gateway.pid").read_text()) == gateway_before
        assert {p["id"] for p in gateway_json("/api/state")["providers"]} == set(views)
        report = supervisor_report(after=killed)
        assert report["roles"]["gateway"] == "running", report

        # What the operator stops stays stopped.
        subprocess.run([control, "stop"], check=True)
        stopped = time.time()
        supervisor_report(after=supervisor_report(after=stopped)["updated"])
        report = supervisor_report()
        assert report["roles"]["gateway"] == "stopped by the operator", report
        assert stat(gateway_before["pid"]) is None
        subprocess.run([control, "start"], check=True, stdout=subprocess.DEVNULL)
        assert stat(json.loads((root / "gateway.pid").read_text())["pid"])

        # A Gateway ended by a plain signal, as an older release's stop does
        # without recording anything, is left stopped as well.
        gateway = json.loads((root / "gateway.pid").read_text())
        seen = stat(gateway["pid"])
        assert seen and seen[2] == gateway["start"], "The recorded Gateway is not the running one"
        assert os.path.samefile(f"/proc/{gateway['pid']}/exe", gateway["exe"])
        signalled = time.time()
        os.kill(gateway["pid"], signal.SIGTERM)
        wait_until(lambda: stat(gateway["pid"]) is None, timeout=30, message="The Gateway did not end")
        supervisor_report(after=supervisor_report(after=signalled)["updated"])
        report = supervisor_report()
        assert "told to" in report["roles"]["gateway"], report
        assert json.loads((root / "gateway.pid").read_text())["pid"] == gateway["pid"], "The Gateway was started again"
        subprocess.run([control, "start"], check=True, stdout=subprocess.DEVNULL)
        back = json.loads((root / "gateway.pid").read_text())
        assert back["pid"] != gateway["pid"] and stat(back["pid"]), back
        started = time.time()
        report = supervisor_report(after=supervisor_report(after=started)["updated"])
        assert report["roles"]["gateway"] == "running", report
    finally:
        supervisor.terminate()
        supervisor.wait(timeout=30)
        log.close()
        if stopped_provider:
            # Only when the check failed: no Daemon may be left to end it.
            seen = stat(stopped_provider["pid"])
            if seen and seen[2] == stopped_provider["start"]:
                os.kill(stopped_provider["pid"], signal.SIGKILL)
    # Ending the supervisor ends nothing else.
    assert api("/ipc/health")["ok"] is True
    assert stat(json.loads((root / "gateway.pid").read_text())["pid"])


def check_daemon_work_stops():
    """A Daemon that answers but says its work stopped is ended by the
    supervisor and started again; the Gateway stays."""
    log = (root / "supervisor.log").open("ab")
    supervisor = subprocess.Popen([control, "supervise"], stdin=subprocess.DEVNULL, stdout=log, stderr=log, start_new_session=True)
    try:
        wait_until(lambda: supervisor_report()["roles"].get("daemon") == "running", timeout=30)
        assert "liveness-v1" in api("/ipc")["features"]
        assert api("/ipc/liveness")["stalled"] == []
        views = providers()
        earlier = {ident: answer(view, "작업 정지 전") for ident, view in views.items()}
        daemon = json.loads((root / "daemon.pid").read_text())
        gateway_before = json.loads((root / "gateway.pid").read_text())
        # A step that never ends, past its limit of a second.
        api("/ipc/test-model/stall-work", {})
        wait_until(lambda: [w["work"] for w in api("/ipc/liveness")["stalled"]] == ["test stall"], timeout=30)
        # Still answers what needs its state: only the work says otherwise.
        assert api("/ipc/health")["ok"] is True

        def restarted():
            try:
                return api("/ipc", timeout=2)["pid"] != daemon["pid"]
            except (OSError, RuntimeError, ValueError):
                return False

        wait_until(restarted, timeout=90, message="The supervisor did not end the Daemon whose work stopped")
        assert stat(daemon["pid"]) is None, "The Daemon whose work stopped is still running"
        for ident, view in views.items():
            new = running(ident, other_than=view["pid"], timeout=90)
            assert answered(earlier[ident]), "The conversation from before the Daemon ended is gone"
            answer(new, "작업 정지 후")
        assert api("/ipc/liveness")["stalled"] == []
        assert json.loads((root / "gateway.pid").read_text()) == gateway_before
        assert {p["id"] for p in gateway_json("/api/state")["providers"]} == set(views)
        # Ended by the supervisor, not by the operator: it is running again
        # and supervised as before.
        wait_until(lambda: supervisor_report()["roles"].get("daemon") == "running", timeout=60)
        assert not (root / "daemon.ended.json").exists() or json.loads((root / "daemon.ended.json").read_text())["pid"] != daemon["pid"]
        log.flush()
        assert "its work stopped: test stall" in (root / "supervisor.log").read_text()
    finally:
        supervisor.terminate()
        supervisor.wait(timeout=30)
        log.close()
    assert api("/ipc/health")["ok"] is True


def main():
    if not ISOLATED:
        raise SystemExit("Use scripts/test-stack recovery to run in a private test instance")
    views = providers()
    registered = registered_providers()
    assert {ident: v["version"] for ident, v in views.items()} == {r["id"]: r["version"] for r in registered}, views
    assert all(v["lifecycle"] == "running" for v in views.values()), views
    for ident in sorted(views):
        check_provider_ends(ident, {pid: p for pid, p in providers().items() if pid != ident})
        print(ident, views[ident]["version"], "killed Provider restarted by the Daemon; earlier conversation kept, peers untouched")
    one_serve_per_provider("after each Provider was killed and restarted")
    # Every registered version is made to hang, as every one is killed above.
    silent, responding, status = check_providers_hang(registered)
    one_serve_per_provider("after the Providers that stopped answering were restarted")
    for ident, (version, seconds) in silent.items():
        state = f"with a response running (its session then read {status})" if ident == responding else "idle"
        print(ident, version, f"Provider that stopped answering {state} was ended after {seconds} s without an answer and restarted")
    check_second_daemon_refused()
    print("second Daemon refused; Providers, their record and the crash record unchanged")
    check_daemon_ends()
    print(
        "killed Daemon restarted by the supervisor; its stopped Provider was ended, the Gateway kept running, "
        "operator stop and a Gateway ended by a signal respected"
    )
    check_daemon_work_stops()
    print("Daemon that answered but said its work stopped was ended and restarted by the supervisor; the Gateway kept running")


if __name__ == "__main__":
    main()
