"""Rehearse release recovery and launcher start-up against stand-in processes.

Nothing here starts a Daemon, a Gateway or a Provider: the launcher's process
functions and the Daemon's IPC answers are replaced, and every file lives in a
temporary directory.
"""
import contextlib
import fcntl
import io
import json
import os
import runpy
import signal
import socket
import sqlite3
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).parent))
import unused_root  # noqa: F401  Before the launcher is loaded.
import release

IPC = {"version": 1, "provides": ["a", "b"]}
# The stand-in Providers never become ready; do not wait a minute for them.
release.READY_WAIT = 0.3
release.ANSWER_WAIT = 3
release.STOP_WAIT = 3
release.RETRY_LOOK = 0.05


class Instance:
    """The parts of scripts/dev that recovery uses, and one stand-in Daemon."""

    def __init__(self, root):
        self.root = root
        self.exe = root / "build/ez-code"
        self.daemon = None  # {"version", "frozen", "watermark", "pid"}
        self.ready = False  # Providers never become ready in these rehearsals.
        self.events = []
        self.next_pid = 100
        self.features = IPC["provides"]
        self.watermark = 7  # What the registry holds when a Daemon starts on it.
        self.refusals = 0  # IPC calls a Daemon that is still coming up refuses.
        self.leaving = 0  # IPC calls a Daemon that is ending misses until it is gone.
        # What the Daemon says about its Providers. The reason of the one
        # that failed ends with the last line of its own log.
        self.state = {"providers": [
            {"id": "one", "name": "OpenCode 1", "lifecycle": "running"},
            {"id": "two", "name": "OpenCode 2", "lifecycle": "failed", "error": "could not start (last line of its log)"},
        ]}

    def role_paths(self, role, version=release.SELECTED):
        if version is None:
            return self.exe, self.root / "build/web"
        return self.root / "releases" / version / "ez-code", self.root / "web"

    def owned(self, role):
        return self.daemon["pid"] if role == "daemon" and self.daemon else None

    def read(self, name):
        assert name == "daemon.pid" and self.daemon
        return {"exe": str(self.role_paths("daemon", self.daemon["version"])[0])}

    def access(self):
        return {"Local": 1, "Public": 0}

    def stop(self, role):
        self.events.append(("stop", self.daemon and self.daemon["version"]))
        self.daemon = None

    def start(self, role, cfg, *, hold=None, version=release.SELECTED):
        assert role == "daemon" and self.daemon is None
        self.next_pid += 1
        self.events.append(("start", version, hold is not None))
        self.daemon = {
            "version": version,
            "frozen": hold is not None,
            "watermark": self.watermark,
            "pid": self.next_pid,
            "token": hold,
        }

    # The Daemon's side of the IPC.
    def json(self, path, body=None, **_):
        if self.daemon is None:
            raise ConnectionRefusedError("no Daemon")
        if self.refusals:
            self.refusals -= 1
            raise ConnectionRefusedError("not listening yet")
        if self.leaving:
            self.leaving -= 1
            if not self.leaving:
                self.daemon = None
            raise FileNotFoundError(2, "No such file or directory")
        if path == "/ipc":
            return {
                "pid": self.daemon["pid"],
                "version": IPC["version"],
                "features": self.features,
                "epoch": "e",
            }
        if path == "/ipc/update/admission":
            return {
                "frozen": self.daemon["frozen"],
                "draining": bool(self.daemon.get("drain")),
                "watermark": self.daemon["watermark"],
            }
        if path == "/ipc/update-readiness":
            ready = self.ready() if callable(self.ready) else self.ready
            return {"ready": ready, "blockers": [] if ready else ["provider 실행 상태 확인 필요"]}
        if path == "/api/state":
            state = self.state() if callable(self.state) else self.state
            if state is None:
                raise RuntimeError("/api/state returned HTTP 500")
            return state
        raise AssertionError(path)

    def request(self, path, body=None, **_):
        if path == "/ipc/update/drain":
            assert self.daemon and body["action"] == "stop"
            if self.daemon.get("drain") != body["token"]:
                return 409, b""
            self.daemon["drain"] = ""
            self.events.append(("drain-stop",))
            return 204, b""
        assert path == "/ipc/update/admission" and self.daemon
        if body["token"] != self.daemon["token"]:
            return 409, b""
        self.daemon["frozen"] = body["action"] == "freeze"
        self.events.append((body["action"],))
        return 204, b""


def registry(path, marker):
    with contextlib.closing(sqlite3.connect(path)) as db:
        db.execute("CREATE TABLE IF NOT EXISTS marker(value TEXT)")
        db.execute("DELETE FROM marker")
        db.execute("INSERT INTO marker VALUES(?)", (marker,))
        db.commit()


def marker(path):
    with contextlib.closing(sqlite3.connect(path)) as db:
        return db.execute("SELECT value FROM marker").fetchone()[0]


@contextlib.contextmanager
def interrupted_switch(phase):
    """An instance whose switch from "old" to "new" ended in the given phase."""
    with tempfile.TemporaryDirectory(prefix="ez-recover-") as directory:
        root = Path(directory)
        (root / "release-backups").mkdir()
        instance = Instance(root)
        backup = "0" * 32 + ".sqlite"
        registry(root / "release-backups" / backup, "before the switch")
        registry(root / "projects.sqlite", "migrated by the candidate")
        old = {"current": "old", "previous": None}
        journal = {
            "role": "daemon",
            "phase": phase,
            "old": old,
            "new": "new",
            "token": "t" * 64,
            "backup": backup,
            "backupDigest": release.digest(root / "release-backups" / backup),
            "oldIPC": IPC,
            "newIPC": IPC,
            "rollback": False,
            "watermark": 7,
            "selected": {"current": "new", "previous": "old", "rollbackAvailable": True},
        }
        (root / release.JOURNAL).write_text(json.dumps(journal))
        with (
            patch.object(release, "daemon_json", instance.json),
            patch.object(release, "daemon_request", instance.request),
            contextlib.redirect_stdout(io.StringIO()) as printed,
        ):
            instance.printed = printed
            yield instance


def held(instance, version):
    instance.start("daemon", None, hold="t" * 64, version=version)
    instance.events.clear()


# An interrupted wait has no freeze to undo yet. Release only its own pause.
for same in (True, False):
    with interrupted_switch("draining") as instance:
        held(instance, "old")
        instance.daemon["frozen"] = False
        instance.daemon["drain"] = ("t" if same else "u") * 64
        journal = instance.root / release.JOURNAL
        journal.write_text(json.dumps({**json.loads(journal.read_text()), "drain": True}))
        release.recover(instance)
        assert not journal.exists() and bool(instance.daemon["drain"]) != same
        assert instance.events == ([("drain-stop",)] if same else [])


# A candidate whose Providers never become ready is the usual reason a switch
# fails. Recovery must put the previous release back all the same.
with interrupted_switch("starting") as instance:
    held(instance, "new")
    release.recover(instance)
    assert instance.events == [("stop", "new"), ("start", "old", True), ("thaw",)], instance.events
    assert marker(instance.root / "projects.sqlite") == "before the switch"
    assert not release.pending(instance.root)
    assert release.role_selection(instance.root, "daemon") == {"current": "old", "previous": None}
    said = instance.printed.getvalue()
    assert "provider" in said, "recovery must say what is not ready"
    # And why: the Daemon that held the reason may be ended next, and one of
    # a release before v0.9.1 does not start a Provider whose first start
    # failed again by itself.
    assert "OpenCode 2: failed (could not start (last line of its log))" in said, said
    assert "OpenCode 1" not in said, said

# A candidate that is not accepted says the same before it is ended, and a
# Daemon that cannot say it does not change what the switch reports.
for state in ("told", None):
    with interrupted_switch("starting") as instance:
        if state is None:
            instance.state = None
        try:
            release.start_held(instance, None, "new", "t" * 64, 7, IPC)
        except RuntimeError as error:
            assert "Candidate Daemon did not become ready" in str(error) and "실행 상태 확인 필요" in str(error), error
            assert ("OpenCode 2: failed (could not start (last line of its log))" in str(error)) == (state == "told"), error
            assert "OpenCode 1" not in str(error), error
        else:
            raise AssertionError("a candidate whose Providers are not ready was accepted")


def restarting(until, then):
    """A stand-in Daemon whose second Provider is being started again by
    itself until the given time, and after that is `then`."""

    def state():
        two = {"id": "two", "name": "OpenCode 2", "lifecycle": "restarting", "error": "could not start (last line of its log)"}
        if time.monotonic() >= until:
            two = then
        return {"providers": [{"id": "one", "name": "OpenCode 1", "lifecycle": "running"}, two]}

    return state


AGAIN = "OpenCode 2 is being started again by the Daemon: could not start (last line of its log)"

# A Provider the Daemon starts again by itself is waited for past READY_WAIT,
# and the reason it was started again is said while it is: the Daemon drops
# it once an attempt works, and the switch then succeeds.
with interrupted_switch("starting") as instance:
    works = time.monotonic() + 4 * release.READY_WAIT
    instance.ready = lambda: time.monotonic() >= works
    instance.state = restarting(works, {"id": "two", "name": "OpenCode 2", "lifecycle": "running"})
    release.start_held(instance, None, "new", "t" * 64, 7, IPC)
    assert time.monotonic() >= works
    said = instance.printed.getvalue()
    assert said.count(AGAIN) == 1 and "OpenCode 1" not in said, said

# One the Daemon gives up on ends the wait READY_WAIT later, with the reason.
with interrupted_switch("starting") as instance:
    began = time.monotonic()
    gives_up = began + 3 * release.READY_WAIT
    instance.state = restarting(gives_up, {"id": "two", "name": "OpenCode 2", "lifecycle": "failed", "error": "gave up (could not start)"})
    try:
        release.start_held(instance, None, "new", "t" * 64, 7, IPC)
    except RuntimeError as error:
        took = time.monotonic() - began
        assert "Candidate Daemon did not become ready" in str(error) and "OpenCode 2: failed (gave up (could not start))" in str(error), error
        assert gives_up - began < took < gives_up - began + release.READY_WAIT + 1, took
    else:
        raise AssertionError("a candidate whose Provider was given up on was accepted")
    assert instance.printed.getvalue().count(AGAIN) == 1, instance.printed.getvalue()

# And the wait never goes on past RETRY_WAIT, however long the Daemon says
# it is still trying.
with interrupted_switch("starting") as instance:
    began = time.monotonic()
    instance.state = restarting(began + 3600, None)
    with patch.object(release, "RETRY_WAIT", 1.0):
        try:
            release.start_held(instance, None, "new", "t" * 64, 7, IPC)
        except RuntimeError as error:
            took = time.monotonic() - began
            assert "OpenCode 2: restarting (could not start (last line of its log))" in str(error), error
            assert 1.0 <= took < 2.0, took
        else:
            raise AssertionError("a candidate whose Provider never became ready was accepted")

# The candidate ended before it was up: nothing to stop.
with interrupted_switch("backed-up") as instance:
    release.recover(instance)
    assert instance.events == [("start", "old", True), ("thaw",)], instance.events
    assert marker(instance.root / "projects.sqlite") == "before the switch"
    assert not release.pending(instance.root)

# The candidate was started a moment ago and does not answer yet: a signal
# during its start-up runs the recovery at exactly this point.
with interrupted_switch("starting") as instance:
    held(instance, "new")
    instance.refusals = 3
    release.recover(instance)
    assert instance.events == [("stop", "new"), ("start", "old", True), ("thaw",)], instance.events
    assert marker(instance.root / "projects.sqlite") == "before the switch"
    assert not release.pending(instance.root)

# A recovery records that it put the registry back before it starts the
# previous Daemon. However it ends after that, the next one finds "restored"
# and leaves the registry alone: the Daemon may have taken work since ...
with interrupted_switch("restored") as instance:
    instance.start("daemon", None, version="old")
    registry(instance.root / "projects.sqlite", "work after the recovery")
    instance.events.clear()
    release.recover(instance)
    assert instance.events == [], instance.events
    assert marker(instance.root / "projects.sqlite") == "work after the recovery"
    assert not release.pending(instance.root)
    assert release.role_selection(instance.root, "daemon")["current"] == "old"

# ... and may have ended again (a reboot, a crash) before anyone recovered.
with interrupted_switch("restored") as instance:
    registry(instance.root / "projects.sqlite", "work after the recovery")
    instance.watermark = 9
    release.recover(instance)
    assert instance.events == [("start", "old", True), ("thaw",)], instance.events
    assert marker(instance.root / "projects.sqlite") == "work after the recovery"
    assert not release.pending(instance.root)

# It ended before the thaw: the Daemon is the right one and only needs that.
with interrupted_switch("restored") as instance:
    held(instance, "old")
    release.recover(instance)
    assert instance.events == [("thaw",)], instance.events
    assert marker(instance.root / "projects.sqlite") == "migrated by the candidate"
    assert not release.pending(instance.root)

# The same holds where the registry was never replaced, and for a candidate
# that was accepted, admitted work and ended.
with interrupted_switch("stopping") as instance:
    instance.watermark = 9
    release.recover(instance)
    assert instance.events == [("start", "old", True), ("thaw",)], instance.events
    assert marker(instance.root / "projects.sqlite") == "migrated by the candidate"
    assert not release.pending(instance.root)
# On a busy host the Daemon takes longer to end than the switch waited: its
# socket is gone and its process is not. Recovery waits for the end as well
# and then starts it again.
with interrupted_switch("stopping") as instance:
    held(instance, "old")
    instance.leaving = 3
    release.recover(instance)
    assert instance.events == [("start", "old", True), ("thaw",)], instance.events
    assert marker(instance.root / "projects.sqlite") == "migrated by the candidate"
    assert not release.pending(instance.root)
# One that never ends is named, and the recovery can be run again.
with interrupted_switch("stopping") as instance:
    held(instance, "old")
    instance.leaving = 1000
    try:
        release.recover(instance)
    except RuntimeError as error:
        assert f"({instance.daemon['pid']}) and run the recovery again" in str(error), error
    else:
        raise AssertionError("a Daemon that never ended was passed over")
    assert not instance.events and release.pending(instance.root)
# One that was never told to end still answers and only needs the thaw.
with interrupted_switch("stopping") as instance:
    held(instance, "old")
    release.recover(instance)
    assert instance.events == [("thaw",)], instance.events
    assert not release.pending(instance.root)
with interrupted_switch("accept") as instance:
    instance.watermark = 9
    release.recover(instance)
    assert instance.events == [("start", "new", True), ("thaw",)], instance.events
    assert release.role_selection(instance.root, "daemon")["current"] == "new"
    assert not release.pending(instance.root)

# The Daemon found there is checked as the first attempt checked the one it
# started: a second recovery must not accept what failed the first.
for fault in ("contract", "watermark", "candidate"):
    with interrupted_switch("restored") as instance:
        held(instance, "new" if fault == "candidate" else "old")
        if fault == "contract":
            instance.features = ["a"]
        elif fault == "watermark":
            instance.daemon["watermark"] = 6
        try:
            release.recover(instance)
        except RuntimeError as error:
            assert {
                "contract": "IPC contract",
                "watermark": "watermark",
                "candidate": "previous release",
            }[fault] in str(error), error
        else:
            raise AssertionError(f"a Daemon with a different {fault} was accepted")
        assert instance.events == [] and release.pending(instance.root)
        assert instance.daemon["frozen"]

# A candidate that admitted work is never stopped for a restore.
with interrupted_switch("starting") as instance:
    instance.start("daemon", None, version="new")
    instance.events.clear()
    try:
        release.recover(instance)
    except RuntimeError as error:
        assert "admitted new work" in str(error)
    else:
        raise AssertionError("a thawed candidate was replaced")
    assert instance.events == [] and release.pending(instance.root)
    assert marker(instance.root / "projects.sqlite") == "migrated by the candidate"

# An accepted candidate is finished, not undone, whether its Providers are
# ready this time or not.
with interrupted_switch("accept") as instance:
    release.recover(instance)
    assert instance.events == [("start", "new", True), ("thaw",)], instance.events
    assert marker(instance.root / "projects.sqlite") == "migrated by the candidate"
    assert release.role_selection(instance.root, "daemon")["current"] == "new"
    assert not release.pending(instance.root)

# Without a Daemon nobody can say whether newer activity was recorded.
with tempfile.TemporaryDirectory(prefix="ez-recover-") as directory:
    root = Path(directory)
    (root / "releases" / "old").mkdir(parents=True)
    (root / "release-backups").mkdir()
    (root / "release-backups" / ("1" * 32 + ".sqlite")).write_bytes(b"registry")
    selection = {
        "current": "new",
        "previous": "old",
        "rollbackAvailable": True,
        "rollback": {"backup": "1" * 32 + ".sqlite", "watermark": 3},
    }

    def offline(*_, **__):
        raise ConnectionRefusedError("no Daemon")

    with patch.object(release, "daemon_json", offline):
        assert "not running" in release.rollback_outlook(root, "daemon", selection)
    with patch.object(release, "daemon_json", lambda *_, **__: {"watermark": 3}):
        assert release.rollback_outlook(root, "daemon", selection) == ""

# What is flushed before a rename: every file below, links left alone.
with tempfile.TemporaryDirectory(prefix="ez-recover-") as directory:
    tree = Path(directory) / "runtime"
    (tree / "bin").mkdir(parents=True)
    (tree / "bin/opencode").write_bytes(b"binary")
    (tree / "release.json").write_text("{}")
    (tree / "dangling").symlink_to(tree / "missing")
    flushed = []
    with patch.object(os, "fsync", lambda fd: flushed.append(os.readlink(f"/proc/self/fd/{fd}"))):
        release.sync_tree(tree)
    assert flushed == [
        str(tree / "bin/opencode"),
        str(tree / "bin"),
        str(tree / "release.json"),
        str(tree),
    ], flushed

# SIGTERM and SIGHUP end a release command through its recovery; inside a
# recovery they wait. A process started meanwhile can still be told to stop.
@contextlib.contextmanager
def quiet():
    # SIGHUP points the real descriptors at /dev/null; keep ours.
    kept = os.dup(1), os.dup(2)
    try:
        with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            yield
    finally:
        os.dup2(kept[0], 1)
        os.dup2(kept[1], 2)
        os.close(kept[0])
        os.close(kept[1])


def signal_self(number):
    os.kill(os.getpid(), number)
    time.sleep(0.05)


release.catch_signals()
for number in (signal.SIGTERM, signal.SIGHUP):
    with quiet():
        release._ending = False
        try:
            signal_self(number)
        except release.Interrupted as stopped:
            assert stopped.number == number
            if number == signal.SIGHUP:
                # Its terminal is gone; what recovery prints must not fail.
                null = os.stat(os.devnull)
                assert all(
                    os.fstat(fd).st_rdev == null.st_rdev and os.fstat(fd).st_ino == null.st_ino
                    for fd in (1, 2)
                ), "output still goes to the closed terminal"
            # The command is ending. A second signal, before the recovery has
            # begun or during it, changes nothing more.
            signal_self(signal.SIGTERM)
            with release.shielded():
                signal_self(signal.SIGHUP)
        else:
            raise AssertionError(f"{signal.Signals(number).name} did not end the command")

        release._ending = False
        reached = []
        try:
            with release.shielded():
                signal_self(number)
                child = subprocess.Popen(["sleep", "30"], start_new_session=True)
                child.terminate()
                assert child.wait(timeout=5) == -signal.SIGTERM, "a child inherited a blocked signal"
                reached.append("end of recovery")
        except release.Interrupted as stopped:
            assert stopped.number == number and reached == ["end of recovery"]
        else:
            raise AssertionError("the signal noted during recovery was dropped")

        # A failure inside is what the caller sees, not the noted signal.
        release._ending = False
        try:
            with release.shielded():
                signal_self(number)
                raise RuntimeError("recovery failed")
        except RuntimeError:
            pass
        else:
            raise AssertionError("the failure inside the shielded block was dropped")

scope = runpy.run_path(str(Path(__file__).with_name("dev")))["start"].__globals__

# A role that is stopping is waited for before the signal takes effect.
with quiet():
    release._ending = False
    role = subprocess.Popen(
        ["sh", "-c", "trap 'sleep 0.4; exit 0' TERM; while :; do sleep 0.05; done"]
    )
    time.sleep(0.3)
    with patch.dict(scope, owned=lambda _role: role.pid if role.poll() is None else None):
        timer = threading.Timer(0.15, os.kill, (os.getpid(), signal.SIGTERM))
        timer.start()
        try:
            scope["stop"]("daemon")
        except release.Interrupted:
            assert role.poll() is not None, "the command ended while its role was stopping"
        else:
            raise AssertionError("the signal that arrived during the stop was dropped")
        finally:
            timer.join()
            role.kill()
            role.wait()
for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
    signal.signal(number, signal.SIG_DFL)
release._ending = False

# The launcher refuses to start a role whose port or lock is taken, and a role
# that ends at once leaves the earlier record as it was.
with tempfile.TemporaryDirectory(prefix="ez-recover-") as directory:
    root = Path(directory)
    with patch.dict(scope, root=root, ISOLATED=True):
        with socket.socket() as taken:
            taken.bind(("127.0.0.1", 0))
            taken.listen()
            port = taken.getsockname()[1]
            try:
                scope["occupied"]("gateway", {"Local": port})
            except RuntimeError as error:
                assert str(port) in str(error) and "in use" in str(error)
            else:
                raise AssertionError("a taken port was accepted")
        scope["occupied"]("gateway", {"Local": port})
        scope["occupied"]("daemon", {})
        with (root / "daemon.lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            try:
                scope["occupied"]("daemon", {})
            except RuntimeError as error:
                assert "did not start" in str(error)
            else:
                raise AssertionError("a second Daemon was allowed")

        # The tailnet listener is checked the same way, on each address the
        # Gateway binds (loopback stands in for the tailnet address), and a
        # start refuses before it starts the Daemon.
        tailnet = {"Self": {"TailscaleIPs": ["127.0.0.1"]}}
        with socket.socket() as free:
            free.bind(("127.0.0.1", 0))
            local = free.getsockname()[1]
        started = []
        with (
            patch.dict(
                scope,
                get_json=lambda *words: tailnet,
                owned=lambda role: False,
                access=lambda: {"Local": local, "Public": port},
                start=lambda role, cfg, **kw: started.append(role),
                urls=lambda cfg: None,
            ),
            socket.socket() as taken,
        ):
            taken.bind(("127.0.0.1", 0))
            taken.listen()
            port = taken.getsockname()[1]
            try:
                scope["occupied"]("gateway", {"Local": local, "Public": port})
            except RuntimeError as error:
                assert f"{port}" in str(error) and "사용 중" in str(error), error
            else:
                raise AssertionError("a taken tailnet port was accepted")
            with patch.object(sys, "argv", ["dev", "start"]):
                try:
                    scope["main"]()
                except RuntimeError as error:
                    assert f"{port}" in str(error) and "사용 중" in str(error), error
                else:
                    raise AssertionError("start went ahead on a taken tailnet port")
            assert started == [], started
        for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            signal.signal(number, signal.SIG_DFL)
        release._ending = False
        scope["occupied"]("gateway", {"Local": local, "Public": port})
        # An address Tailscale names but no interface here holds (Tailscale
        # stopped, IPv6 off) is not a taken port: the Gateway binds only the
        # interface's addresses, so the start goes ahead.
        absent = {"Self": {"TailscaleIPs": ["192.0.2.1", "2001:db8::1"]}}
        with patch.dict(scope, get_json=lambda *words: absent):
            scope["occupied"]("gateway", {"Local": local, "Public": port})

        failing = root / "role"
        failing.write_text("#!/bin/sh\nsleep 0.3\nexit 1\n")
        failing.chmod(0o700)
        earlier = json.dumps({"pid": 1, "start": "0", "exe": "/earlier"})
        (root / "gateway.pid").write_text(earlier)
        with (
            socket.socket() as free,
            patch.dict(scope, role_paths=lambda role, version=None: (failing, root)),
        ):
            free.bind(("127.0.0.1", 0))
            port = free.getsockname()[1]
        with patch.dict(scope, role_paths=lambda role, version=None: (failing, root)):
            try:
                scope["start"]("gateway", {"Local": port, "Public": 0})
            except RuntimeError as error:
                assert "exited" in str(error), error
            else:
                raise AssertionError("a role that ended was reported as started")
        assert json.loads((root / "gateway.pid").read_text()) == json.loads(earlier)
        (root / "gateway.pid").unlink()
        with patch.dict(scope, role_paths=lambda role, version=None: (failing, root)):
            try:
                scope["start"]("gateway", {"Local": port, "Public": 0})
            except RuntimeError:
                pass
        assert not (root / "gateway.pid").exists()

        # A role that cannot be recorded is not left running.
        lasting = root / "lasting"
        lasting.write_text(f"#!/bin/sh\necho $$ > {root}/started\nexec sleep 30\n")
        lasting.chmod(0o700)

        def unwritable(name, value):
            for _ in range(100):
                if (root / "started").exists() and (root / "started").read_text().strip():
                    break
                time.sleep(0.02)
            raise OSError(28, "No space left on device")

        with patch.dict(scope, role_paths=lambda role, version=None: (lasting, root), save=unwritable):
            try:
                scope["start"]("gateway", {"Local": port, "Public": 0})
            except OSError as error:
                assert error.errno == 28
            else:
                raise AssertionError("an unrecorded role was reported as started")
        unrecorded = int((root / "started").read_text())
        assert not Path(f"/proc/{unrecorded}").exists(), "a role runs that no command can stop"
        assert not (root / "gateway.pid").exists()

        # A held Daemon that is still coming up is waited for before a signal
        # ends the switch: its recovery needs a Daemon that answers. That
        # holds wherever the signal arrives, while the process is being
        # started and recorded or while it is not listening yet.
        record_role = scope["save"]

        def held_start(signal_at):
            (root / "started").unlink(missing_ok=True)
            (root / "daemon.pid").unlink(missing_ok=True)
            answers, sent = [], []

            def tell():
                if not sent:
                    sent.append(True)
                    os.kill(os.getpid(), signal.SIGTERM)

            def recording(name, value):
                if signal_at == "record":
                    tell()
                return record_role(name, value)

            def slow_daemon(path, *_, **__):
                pid = json.loads((root / "daemon.pid").read_text())["pid"]
                if signal_at == "wait":
                    tell()
                if time.monotonic() < ready_at:
                    raise ConnectionRefusedError("not listening yet")
                answers.append(pid)
                return {"pid": pid}

            release._ending = False
            ready_at = time.monotonic() + 0.8
            with patch.dict(scope, role_paths=lambda role, version=None: (lasting, root), daemon_json=slow_daemon, save=recording):
                try:
                    scope["start"]("daemon", {}, hold="t" * 64)
                except release.Interrupted:
                    assert sent, "the start ended for a signal nobody sent"
                    assert answers, f"the switch was ended while its Daemon was half-way up (signal during the {signal_at})"
                else:
                    raise AssertionError(f"the signal that arrived during the {signal_at} was dropped")
                finally:
                    os.kill(json.loads((root / "daemon.pid").read_text())["pid"], signal.SIGKILL)

        release.catch_signals()
        held_start("wait")
        held_start("record")
        for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            signal.signal(number, signal.SIG_DFL)
        release._ending = False

# After a switch, release directories no selection returns to are removed:
# only real directories directly in releases/ with a version name, and none
# while a switch or an installation is unfinished.
with tempfile.TemporaryDirectory(prefix="ez-release-prune-") as directory:
    base = Path(directory)
    root = base / "instance"
    folder = root / "releases"
    outside = base / "outside"
    outside.mkdir()
    (outside / "keep.txt").write_text("not the instance's")
    for version in ("v1", "v2", "v3", "v4", "v5", "v6", "v9"):
        (folder / version / "web").mkdir(parents=True)
        (folder / version / "ez-code").write_text(version)
    # Inside a release that goes: a link out of the instance, not followed.
    (folder / "v9" / "web" / "elsewhere").symlink_to(outside, target_is_directory=True)
    (folder / "v7").symlink_to(outside, target_is_directory=True)
    (folder / "v8").write_text("a stray file with a version's name")
    (folder / ".stage-abc" / "artifact").mkdir(parents=True)
    (folder / ".prune-v0-0000").mkdir()
    (root / "release-daemon.json").write_text(
        json.dumps({"current": "v1", "previous": "v2", "rollback": {"from": "v1", "to": "v2", "backup": "x"}})
    )
    (root / "release-gateway.json").write_text(json.dumps({"current": "v3", "previous": "v4", "rollbackAvailable": True}))
    listing = lambda: sorted(item.name for item in folder.iterdir())  # noqa: E731
    everything = listing()
    for unfinished in (release.JOURNAL, "release-install.json"):
        (root / unfinished).write_text("{}")
        assert release.prune_releases(root) == [] and listing() == everything, unfinished
        (root / unfinished).unlink()
    assert release.prune_releases(root) == ["v5", "v6", "v9"]
    assert listing() == [".stage-abc", "v1", "v2", "v3", "v4", "v7", "v8"], listing()
    assert (outside / "keep.txt").read_text() == "not the instance's", "a link was followed"
    assert release.prune_releases(root) == []
    # What a rollback needs is there.
    selection = json.loads((root / "release-gateway.json").read_text())
    assert release.rollback_outlook(root, "gateway", selection) == ""
    for name, why in (("../outside", "Invalid release version"), ("v7", "not a directory"), ("v8", "not a directory")):
        try:
            release.remove_release(folder, name)
        except RuntimeError as error:
            assert why in str(error), (name, error)
        else:
            raise AssertionError(f"{name} was removed")
    assert (outside / "keep.txt").exists() and (folder / "v7").is_symlink() and (folder / "v8").is_file()
    # A releases/ that is a link is not looked into.
    moved = base / "moved"
    folder.rename(moved)
    (moved / "v5").mkdir()
    folder.symlink_to(moved, target_is_directory=True)
    assert release.prune_releases(root) == [] and (moved / "v5").is_dir()

# A step after a switch that fails is reported and does not stop the others
# or the command.
with tempfile.TemporaryDirectory(prefix="ez-release-upkeep-") as directory:
    root = Path(directory)
    (root / "releases" / "gone").mkdir(parents=True)
    (root / "release-daemon.json").write_text(json.dumps({"current": None, "previous": None}))

    class Steps:
        def __init__(self):
            self.root = root

        def refresh_control(self):
            raise OSError("No space left on device")

        def maintain_unit(self):
            return "The supervisor unit file is not tracked"

    out, err = io.StringIO(), io.StringIO()
    with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
        failed = release.upkeep(Steps())
    assert failed == ["the control scripts in control/"], failed
    assert "No space left" in err.getvalue() and "not tracked" in out.getvalue(), (out.getvalue(), err.getvalue())
    assert "gone" in out.getvalue() and not (root / "releases" / "gone").exists()

print("Release recovery, signals and launcher start-up checks passed.")
