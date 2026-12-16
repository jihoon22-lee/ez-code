"""Rehearse the supervisor against stand-in roles.

Nothing here starts a Daemon, a Gateway or a Provider. The launcher's process
functions are replaced and every file lives in a temporary directory.
"""
import contextlib
import fcntl
import hashlib
import io
import json
import os
import runpy
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).parent))
import unused_root  # noqa: F401  Before the launcher is loaded.
import release

scope = runpy.run_path(str(Path(__file__).with_name("dev")))["start"].__globals__


class Roles:
    """Stand-in processes: which roles are alive, and every start asked for."""

    def __init__(self):
        self.alive = {"daemon": False, "gateway": False}
        self.started = []
        self.failing = set()  # Roles whose start reports a failure.
        self.dying = set()  # Roles that start and are gone at the next look.
        self.now = 1000.0

    def owned(self, role):
        return 4242 if self.alive[role] else None

    def start(self, role, cfg, **_):
        self.started.append(role)
        if role in self.failing:
            raise RuntimeError(f"{role} exited. See the log")
        self.alive[role] = role not in self.dying

    def clock(self):
        return self.now


@contextlib.contextmanager
def instance(supervised=True):
    with tempfile.TemporaryDirectory(prefix="ez-supervise-") as directory:
        root = Path(directory)
        roles = Roles()
        with patch.dict(
            scope,
            root=root,
            ISOLATED=True,
            owned=roles.owned,
            start=roles.start,
            # The stand-in roles take no port: nothing is there to check.
            occupied=lambda role, cfg: None,
            access=lambda: {"Local": 1, "Public": 0},
            supervised_release=lambda: supervised,
        ):
            yield root, roles, scope["Watch"](clock=roles.clock)


def quiet(call, *args):
    with contextlib.redirect_stdout(io.StringIO()):
        return call(*args)


# Nothing is started until the operator has started something.
with instance() as (root, roles, watch):
    assert "recorded" in quiet(watch.round), "a supervisor without a record of intent acted"
    assert roles.started == []

# What the operator started is started again, the Daemon first.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=True)
    assert quiet(watch.round) is None
    assert roles.started == ["daemon", "gateway"], roles.started
    assert watch.notes == {"daemon": "restarted", "gateway": "restarted"}
    quiet(watch.round)
    assert roles.started == ["daemon", "gateway"], "running roles were started again"
    assert watch.notes == {"daemon": "running", "gateway": "running"}

# A Gateway is not started onto a Daemon that is not there.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=True)
    roles.failing = {"daemon"}
    quiet(watch.round)
    assert roles.started == ["daemon"], roles.started
    assert watch.notes["gateway"] == "waiting for the Daemon"

# What the operator stopped stays stopped.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=True)
    scope["intend"](gateway=False)
    quiet(watch.round)
    assert roles.started == ["daemon"], roles.started
    assert "operator" in watch.notes["gateway"]
    scope["intend"](daemon=False, gateway=False)
    roles.alive["daemon"] = False
    quiet(watch.round)
    assert roles.started == ["daemon"], "a role the operator stopped was started"

# A role the record does not name was never started by the operator.
with instance() as (root, roles, watch):
    (root / scope["INTENT"]).write_text(json.dumps({"at": 1, "daemon": "running"}))
    quiet(watch.round)
    assert roles.started == ["daemon"], roles.started
    assert "not started" in watch.notes["gateway"], watch.notes
    assert watch.notes["gateway"].code == "not-started-by-operator" and watch.notes["daemon"].code == "restarted", watch.notes

# A role that never became ready is ended by the launcher. The record it
# leaves on its way out is not an operator's stop: the supervisor tries again.
with instance() as (root, roles, watch):

    class Started:
        pid = 4242

        def poll(self):
            return None

    def ended(role, hard=False):
        (root / f"{role}.ended.json").write_text(json.dumps({"pid": Started.pid, "start": "1", "boot": "b"}))

    def unanswered(*_, **__):
        raise OSError("not listening yet")

    with patch.dict(scope, stop=ended, daemon_json=unanswered, time=type("T", (), {"sleep": staticmethod(lambda _: None)})):
        try:
            scope["await_role"]("daemon", {}, Started(), None, root / "daemon.pid", None)
        except RuntimeError as error:
            assert "readiness" in str(error), error
        else:
            raise AssertionError("a role that never answered was accepted")
    assert not (root / "daemon.ended.json").exists(), "the launcher's own stop was kept as the operator's"
    # A record of another process is left alone.
    (root / "daemon.ended.json").write_text(json.dumps({"pid": 7, "start": "1", "boot": "b"}))
    scope["forget_ended"]("daemon", Started.pid)
    assert (root / "daemon.ended.json").exists()

# A command that is at work owns the processes: the supervisor does not wait
# for it and does not act.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=True)
    with (root / "control.lock").open("a") as held:
        fcntl.flock(held, fcntl.LOCK_EX)
        assert "another command" in quiet(watch.round)
    assert roles.started == []
    quiet(watch.round)
    assert roles.started == ["daemon", "gateway"]

# A release switch that was killed left its journal. Whatever is or is not
# running then is for the recovery to decide.
for marker in (release.JOURNAL, "release-install.json"):
    with instance() as (root, roles, watch):
        scope["intend"](daemon=True, gateway=True)
        (root / marker).write_text("{}")
        reason = quiet(watch.round)
        assert reason and ("recover" in reason or "installation" in reason), reason
        assert roles.started == [], f"a role was started beside {marker}"
        (root / marker).unlink()
        quiet(watch.round)
        assert roles.started == ["daemon", "gateway"]

# After a rollback to a release whose scripts do not record intent, nothing
# is started: its stop commands would be undone.
with instance(supervised=False) as (root, roles, watch):
    scope["intend"](daemon=True, gateway=True)
    quiet(watch.round)
    assert roles.started == []
    assert "not supervised" in watch.notes["daemon"]

# A role that does not start is tried again after a growing wait, and left
# alone after the limit, until the window has passed or the operator acts.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=False)
    roles.failing = {"daemon"}
    waits = []
    for attempt in range(scope["RESTART_LIMIT"]):
        quiet(watch.round)
        assert roles.started.count("daemon") == attempt + 1, (attempt, roles.started)
        assert "did not start" in watch.notes["daemon"]
        if attempt == scope["RESTART_LIMIT"] - 1:
            break
        quiet(watch.round)
        assert roles.started.count("daemon") == attempt + 1, "started again without waiting"
        assert "waiting" in watch.notes["daemon"]
        wait = watch.retry_at["daemon"] - roles.now
        waits.append(wait)
        roles.now += wait - 0.01
        quiet(watch.round)
        assert roles.started.count("daemon") == attempt + 1, "started before the wait was over"
        roles.now += 0.02
    assert len(waits) == scope["RESTART_LIMIT"] - 1 and waits == sorted(waits), waits
    # The longest wait is reached before the supervisor gives up, and the
    # waits together leave minutes for whatever the role was missing.
    assert waits[0] < waits[-1] == scope["RESTART_DELAY_LIMIT"], waits
    assert sum(waits) >= 240, waits
    quiet(watch.round)
    assert roles.started.count("daemon") == scope["RESTART_LIMIT"], "started beyond the limit"
    assert "left stopped" in watch.notes["daemon"]
    roles.now += scope["RESTART_DELAY_LIMIT"] + 1
    quiet(watch.round)
    assert roles.started.count("daemon") == scope["RESTART_LIMIT"], "the limit ended with the wait"
    # The operator starts it again: the count is theirs to reset.
    roles.failing = set()
    scope["intend"](daemon=True)
    quiet(watch.round)
    assert roles.started.count("daemon") == scope["RESTART_LIMIT"] + 1
    assert watch.notes["daemon"] == "restarted"

# The limit also ends with the window.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=False)
    roles.dying = {"daemon"}
    for _ in range(scope["RESTART_LIMIT"] + 3):
        quiet(watch.round)
        roles.now += scope["RESTART_DELAY_LIMIT"] + 1
    assert roles.started.count("daemon") == scope["RESTART_LIMIT"], "a role that keeps ending was started without limit"
    roles.now += scope["RESTART_WINDOW"]
    quiet(watch.round)
    assert roles.started.count("daemon") == scope["RESTART_LIMIT"] + 1

# A role that ended because it was told to is left stopped, whoever told it:
# scripts that record no intent (an older checkout) or a plain kill. The role
# says so itself. A record from another boot is the machine shutting down, and
# a record of an earlier process says nothing about the one that ran last.
boot = Path("/proc/sys/kernel/random/boot_id").read_text().strip()
for ended, record, expected in (
    ({"pid": 77, "start": "5", "boot": boot}, {"pid": 77, "start": "5"}, []),
    ({"pid": 77, "start": "5", "boot": "another-boot"}, {"pid": 77, "start": "5"}, ["daemon"]),
    ({"pid": 77, "start": "5", "boot": boot}, {"pid": 78, "start": "9"}, ["daemon"]),
    ({"pid": 77, "start": "5", "boot": boot}, {"pid": 77, "start": "6"}, ["daemon"]),
    ("not a record", {"pid": 77, "start": "5"}, ["daemon"]),
    ({"pid": 77}, {"pid": 77, "start": "5"}, ["daemon"]),
):
    with instance() as (root, roles, watch):
        scope["intend"](daemon=True, gateway=False)
        (root / "daemon.ended.json").write_text(json.dumps(ended))
        (root / "daemon.pid").write_text(json.dumps(record))
        quiet(watch.round)
        assert roles.started == expected, (ended, record, roles.started)
        if not expected:
            assert "told to" in watch.notes["daemon"], watch.notes

# After a reboot the records name processes that are gone (or other programs
# that were given their PIDs): the roles the operator wanted are started.
with tempfile.TemporaryDirectory(prefix="ez-supervise-") as directory:
    root = Path(directory)
    roles = Roles()
    with patch.dict(scope, root=root, ISOLATED=True, start=roles.start, occupied=lambda role, cfg: None, access=lambda: {"Local": 1, "Public": 0}, supervised_release=lambda: True):
        scope["intend"](daemon=True, gateway=False)
        # PID 1 is alive, but it is not this instance's Daemon.
        (root / "daemon.pid").write_text(json.dumps({"pid": 1, "start": "0", "exe": str(scope["exe"])}))
        (root / "daemon.ended.json").write_text(json.dumps({"pid": 1, "start": "0", "boot": "the-boot-before"}))
        watch = scope["Watch"](clock=roles.clock)
        assert quiet(watch.round) is None
        assert roles.started == ["daemon"], roles.started

# What cannot be read is said in the report; the supervisor does not end.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=False)

    def unreadable():
        raise RuntimeError("releases/v9.9.9 is not a release")

    with patch.dict(scope, supervised_release=unreadable):
        assert quiet(watch.round) is None
    assert roles.started == [] and "could not be read" in watch.notes["daemon"], watch.notes
    assert watch.notes["daemon"].code == "release-unreadable", watch.notes["daemon"]
    (root / scope["INTENT"]).write_text("[]")
    assert "recorded" in quiet(watch.round)
    (root / scope["INTENT"]).write_text("{")
    assert "recorded" in quiet(watch.round)

    def broken(self):
        raise KeyError("pid")

    with patch.object(scope["Watch"], "round", broken):
        quiet(scope["supervise"], 0, 2)
    report = json.loads((root / scope["SUPERVISOR"]).read_text())
    assert "could not look" in report["standingBy"] and "KeyError" in report["standingBy"], report
    # The screens show the reason in their own language from a code the
    # supervisor writes next to the English sentence.
    assert report["standingByCode"] == "could-not-look", report
    assert report["roleCodes"] == {}, report
    for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, signal.SIG_DFL)
    release._ending = False

# The commands a person runs record what they want before they act on it.
with instance() as (root, roles, watch):
    seen = []

    def stop(role, hard=False):
        seen.append((role, json.loads((root / scope["INTENT"]).read_text())[role]))

    def start(role, cfg, **_):
        seen.append((role, json.loads((root / scope["INTENT"]).read_text())[role]))

    with patch.dict(scope, stop=stop, start=start, urls=lambda cfg: None):
        # Each command follows one that recorded the opposite, so every one
        # of them is seen writing its own record.
        for command, expected in (
            ("start", [("daemon", "running"), ("gateway", "running")]),
            ("stop", [("gateway", "stopped")]),
            ("start", [("daemon", "running"), ("gateway", "running")]),
            ("stop-daemon", [("daemon", "stopped")]),
            ("start", [("daemon", "running"), ("gateway", "running")]),
            ("stop-all", [("gateway", "stopped"), ("daemon", "stopped")]),
        ):
            seen.clear()
            with patch.object(sys, "argv", ["dev", command]):
                scope["main"]()
            assert seen == expected, (command, seen)
    for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, signal.SIG_DFL)
    release._ending = False
    intent = json.loads((root / scope["INTENT"]).read_text())
    assert intent["daemon"] == intent["gateway"] == "stopped" and intent["at"] > 0

# One supervisor an instance, and it says what it sees.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=True)
    with patch.dict(scope, daemon_json=lambda path, **_: {"ok": True, "pid": 4242}):
        quiet(scope["supervise"], 0, 1)
    report = json.loads((root / scope["SUPERVISOR"]).read_text())
    assert report["pid"] == os.getpid() and report["roles"] == {"daemon": "restarted", "gateway": "restarted"}, report
    assert report["daemonAnswers"] is True
    with (root / "supervisor.lock").open("a") as held:
        fcntl.flock(held, fcntl.LOCK_EX)
        try:
            quiet(scope["supervise"], 0, 1)
        except RuntimeError as error:
            assert "already running" in str(error)
        else:
            raise AssertionError("a second supervisor was allowed")
    # A Daemon that is there but does not answer is reported, not ended.
    with patch.dict(scope, daemon_json=lambda path, **_: (_ for _ in ()).throw(OSError("timed out"))):
        quiet(scope["supervise"], 0, 1)
    report = json.loads((root / scope["SUPERVISOR"]).read_text())
    assert report["daemonAnswers"] is False and roles.started == ["daemon", "gateway"], report
    assert report["roleCodes"] == {"daemon": "running", "gateway": "running"} and "standingByCode" not in report, report
    for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, signal.SIG_DFL)
    release._ending = False

class Daemon:
    """A Daemon that answers: what it announces and says of its own work."""

    def __init__(self, roles, root, features=("health-v1", "liveness-v1")):
        self.roles, self.root, self.features = roles, root, list(features)
        self.stalled = []  # What GET /ipc/liveness lists.
        self.pid = 4242
        self.asked = []
        self.stops = []  # (role, hard) of each stop asked for.
        self.stubborn = False  # Does not end on SIGTERM.

    def json(self, path, **_):
        self.asked.append(path)
        if not self.roles.alive["daemon"]:
            raise OSError("no daemon.sock")
        if path == "/ipc":
            return {"version": 1, "pid": self.pid, "features": self.features}
        if path == "/ipc/liveness":
            return {"pid": self.pid, "stalled": self.stalled}
        if path == "/ipc/health":
            return {"ok": True, "pid": self.pid}
        raise RuntimeError(f"{path} returned HTTP 404")

    def stop(self, role, hard=False):
        self.stops.append((role, hard))
        if self.stubborn and not hard:
            raise RuntimeError(f"{role} did not stop")
        # A Daemon that ends in order on SIGTERM says it was told to.
        (self.root / f"{role}.ended.json").write_text(json.dumps({"pid": self.pid, "start": "1", "boot": boot}))
        self.roles.alive[role] = False


STALLED = [{"work": "provider one refresh", "seconds": 700}]

# A Daemon that answers but says its own work stopped is ended once it has
# said so at STALL_LOOKS looks in a row, and started again like a role that
# ended: the start counts toward the limit. Its record of being told to end
# is the supervisor's own doing, not the operator's.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=True)
    roles.alive.update(daemon=True, gateway=True)
    daemon = Daemon(roles, root)
    daemon.stalled = STALLED
    with patch.dict(scope, daemon_json=daemon.json, stop=daemon.stop):
        for look in range(scope["STALL_LOOKS"] - 1):
            quiet(watch.round)
            assert daemon.stops == [] and roles.started == [], (look, daemon.stops, roles.started)
            assert "provider one refresh" in watch.notes["daemon"], watch.notes
        quiet(watch.round)
    assert daemon.stops == [("daemon", False)], daemon.stops
    assert roles.started == ["daemon"] and roles.alive["daemon"], roles.started
    assert not (root / "daemon.ended.json").exists(), "the supervisor's own stop was kept as the operator's"
    assert len(watch.attempts["daemon"]) == 1, watch.attempts
    assert "provider one refresh" in watch.notes["daemon"] and "restarted" in watch.notes["daemon"], watch.notes
    assert watch.notes["gateway"] == "running", watch.notes

# One that does not end on SIGTERM is ended with SIGKILL.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=False)
    roles.alive["daemon"] = True
    daemon = Daemon(roles, root)
    daemon.stalled, daemon.stubborn = STALLED, True
    with patch.dict(scope, daemon_json=daemon.json, stop=daemon.stop):
        for _ in range(scope["STALL_LOOKS"]):
            quiet(watch.round)
    assert daemon.stops == [("daemon", False), ("daemon", True)], daemon.stops
    assert roles.started == ["daemon"], roles.started

# Nothing is ended for a Daemon whose work goes on, for one that does not say
# (an older release without liveness-v1, one that does not answer, an answer
# about another process), nor when the looks that find the work stopped are
# not in a row.
for case in ("going on", "older release", "no answer", "another process", "not in a row"):
    with instance() as (root, roles, watch):
        scope["intend"](daemon=True, gateway=False)
        roles.alive["daemon"] = True
        daemon = Daemon(roles, root)
        daemon.stalled = [] if case == "going on" else STALLED
        if case == "older release":
            daemon.features = ["health-v1"]
        answers = daemon.json
        if case == "no answer":

            def answers(path, **_):
                raise OSError("timed out")

        if case == "another process":

            def answers(path, **_):
                found = daemon.json(path)
                return {**found, "pid": 7} if path == "/ipc/liveness" else found

        with patch.dict(scope, daemon_json=answers, stop=daemon.stop):
            for look in range(3 * scope["STALL_LOOKS"]):
                if case == "not in a row":
                    daemon.stalled = [] if look % scope["STALL_LOOKS"] == scope["STALL_LOOKS"] - 1 else STALLED
                quiet(watch.round)
        assert daemon.stops == [] and roles.started == [], (case, daemon.stops, roles.started)
        assert watch.notes["daemon"].startswith("running"), (case, watch.notes)
        if case == "older release":
            assert "/ipc/liveness" not in daemon.asked, "a Daemon that does not announce liveness-v1 was asked"

# A Daemon whose work stopped is not ended when it would not be started
# again at once: at the restart limit, while a restart waits, or with a
# selected release that is not supervised. That is said instead.
for case in ("limit", "waiting", "not supervised"):
    with instance(supervised=case != "not supervised") as (root, roles, watch):
        scope["intend"](daemon=True, gateway=False)
        roles.alive["daemon"] = True
        daemon = Daemon(roles, root)
        daemon.stalled = STALLED
        # The looks that see the record of intent are behind; it is not news.
        watch.seen = json.loads((root / scope["INTENT"]).read_text())["at"]
        if case == "limit":
            watch.attempts["daemon"] = [roles.now] * scope["RESTART_LIMIT"]
        if case == "waiting":
            watch.attempts["daemon"] = [roles.now]
            watch.retry_at["daemon"] = roles.now + 30
        with patch.dict(scope, daemon_json=daemon.json, stop=daemon.stop):
            for _ in range(scope["STALL_LOOKS"] + 1):
                quiet(watch.round)
        assert daemon.stops == [] and roles.started == [], (case, daemon.stops, roles.started)
        assert "provider one refresh" in watch.notes["daemon"] and "left running" in watch.notes["daemon"], (case, watch.notes)

# What the supervisor says of it reaches the diagnostics as it is.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=False)
    roles.alive["daemon"] = True
    daemon = Daemon(roles, root)
    daemon.stalled = STALLED
    with patch.dict(scope, daemon_json=daemon.json, stop=daemon.stop):
        quiet(scope["supervise"], 0, 1)
    for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, signal.SIG_DFL)
    release._ending = False
    summary = scope["supervisor_summary"]()
    assert "provider one refresh" in summary["roles"]["daemon"] and summary["daemonAnswers"] is True, summary

# Whether a release is supervised is read from its own Daemon.
with tempfile.TemporaryDirectory(prefix="ez-supervise-") as directory:
    root = Path(directory)
    binary = root / "ez-code"
    with patch.dict(scope, root=root, ISOLATED=True, role_paths=lambda role, version=None: (binary, root)):
        assert scope["supervised_release"]() is False, "a missing executable counted as supervised"
        for provides, expected in ((["session", "health-v1"], True), (["session"], False)):
            answer = json.dumps({"version": 1, "provides": provides, "requires": []})
            binary.write_text(f"#!/bin/sh\necho '{answer}'\n")
            binary.chmod(0o700)
            assert scope["supervised_release"]() is expected, provides

# The unit runs a copy of the scripts kept in the instance, and stopping it
# leaves the roles running.
with tempfile.TemporaryDirectory(prefix="ez-supervise-") as directory:
    root = Path(directory)
    environment = {"PATH": "/usr/local/bin:/usr/bin", "LANG": "C.UTF-8", "GOPATH": "/home/x/100%go", "OPENAI_API_KEY": "secret"}
    printed = io.StringIO()
    roles = Roles()
    roles.alive["daemon"] = True
    daemon = subprocess.Popen(
        ["sleep", "60"],
        env={"PATH": "/daemon/bin:/usr/bin", "LANG": "ko_KR.UTF-8", "CODEX_HOME": "/home/x/.codex", "RUSTUP_HOME": 'a"b', "GITHUB_TOKEN": "secret"},
    )
    try:
        with patch.dict(scope, root=root, ISOLATED=True, supervised_release=lambda: False), patch.dict(os.environ, environment, clear=True):
            # A release that records no intent is not given a unit, and the
            # instance stays as it was (release install wants an empty root).
            try:
                quiet(scope["supervisor_unit"])
            except RuntimeError as error:
                assert "v0.8.0" in str(error)
            else:
                raise AssertionError("a unit was printed for a release that records no intent")
            assert list(root.iterdir()) == [], list(root.iterdir())
        with patch.dict(scope, root=root, ISOLATED=True, supervised_release=lambda: True, owned=lambda role: None), patch.dict(os.environ, environment, clear=True):
            with contextlib.redirect_stdout(printed):
                scope["supervisor_unit"]()
        unit = printed.getvalue()
        for name in scope["CONTROL_FILES"]:
            assert (root / "control" / name).read_text() == (scope["repo"] / name).read_text(), name
        assert os.access(root / "control/scripts/dev", os.X_OK)
        assert f'ExecStart="{sys.executable}" "{root}/control/scripts/dev" supervise' in unit, unit
        assert "KillMode=process" in unit and "Restart=on-failure" in unit and "UMask=0022" in unit
        assert "SuccessExitStatus=143" in unit, "a supervisor told to end would count as failed"
        assert f'Environment="EZ_CODE_INSTANCE_ROOT={root}"' in unit
        assert 'Environment="PATH=/usr/local/bin:/usr/bin"' in unit and "the shell" in unit
        assert "secret" not in unit and "OPENAI" not in unit, "a variable outside the list reached the unit"
        assert "GOPATH" not in unit, "a value systemd would rewrite reached the unit"
        assert f"EnvironmentFile=-{root}/supervisor.env" in unit
        # Nothing was running and nothing had been recorded: nothing is wanted.
        intent = json.loads((root / scope["INTENT"]).read_text())
        assert (intent["daemon"], intent["gateway"]) == ("stopped", "stopped"), intent

        # With a Daemon running, the unit carries that Daemon's environment,
        # not the shell's: a restart must find what the operator's start found.
        (root / scope["INTENT"]).unlink()
        printed = io.StringIO()
        owned = lambda role: daemon.pid if role == "daemon" else None
        with patch.dict(scope, root=root, ISOLATED=True, supervised_release=lambda: True, owned=owned), patch.dict(os.environ, environment, clear=True):
            with contextlib.redirect_stdout(printed):
                scope["supervisor_unit"]()
        unit = printed.getvalue()
        assert 'Environment="PATH=/daemon/bin:/usr/bin"' in unit and "the running Daemon" in unit, unit
        assert 'Environment="LANG=ko_KR.UTF-8"' in unit and 'Environment="CODEX_HOME=/home/x/.codex"' in unit
        assert "/usr/local/bin" not in unit and "secret" not in unit and "GITHUB" not in unit and "RUSTUP_HOME" not in unit, unit
        # An instance updated from a release that recorded nothing: what runs
        # now is taken as wanted, so the supervisor has something to go by.
        intent = json.loads((root / scope["INTENT"]).read_text())
        assert (intent["daemon"], intent["gateway"]) == ("running", "stopped"), intent
        # A record that exists is the operator's and is not rewritten.
        with patch.dict(scope, root=root, ISOLATED=True, supervised_release=lambda: True, owned=owned):
            scope["intend"](daemon=False, gateway=False)
            quiet(scope["supervisor_unit"])
        assert json.loads((root / scope["INTENT"]).read_text())["daemon"] == "stopped"
    finally:
        daemon.kill()
        daemon.wait()

# A path systemd would rewrite is refused instead of printed.
with tempfile.TemporaryDirectory(prefix="ez-supervise-100%-") as directory:
    with patch.dict(scope, root=Path(directory), ISOLATED=True, supervised_release=lambda: True):
        try:
            quiet(scope["supervisor_unit"])
        except RuntimeError as error:
            assert "systemd" in str(error)
        else:
            raise AssertionError("a unit was printed for a path systemd reads specially")
        assert list(Path(directory).iterdir()) == []

# Neither command creates an instance where there is none.
with tempfile.TemporaryDirectory(prefix="ez-supervise-") as directory:
    missing = Path(directory) / "nothing-here"
    for command in ("supervise", "supervisor-unit"):
        with patch.dict(scope, root=missing, ISOLATED=True), patch.object(sys, "argv", ["dev", command]):
            try:
                with contextlib.redirect_stderr(io.StringIO()):
                    scope["main"]()
            except SystemExit as error:
                assert error.code == 1, error.code
            else:
                raise AssertionError(f"{command} ran without an instance")
        assert not missing.exists(), f"{command} created the instance directory"


def other_program(directory, note):
    """A copy of this program's control files that differs from it."""
    source = Path(directory) / ("program-" + note)
    for name in scope["CONTROL_FILES"]:
        (source / name).parent.mkdir(parents=True, exist_ok=True)
        (source / name).write_text((scope["repo"] / name).read_text())
    with (source / "scripts/dev").open("a") as dev:
        dev.write(f"# {note}\n")
    return source


# The control copy is complete only with its marker, written last, and only
# while every file has the checksum the marker records.
with tempfile.TemporaryDirectory(prefix="ez-supervise-") as directory:
    root = Path(directory) / "instance"
    root.mkdir()
    control = root / "control"
    files = scope["CONTROL_FILES"]
    marker = release.write_control(root, scope["repo"], files, "v0.9.0")
    assert release.control_marker(control) == marker and marker["version"] == "v0.9.0"
    assert all((control / name).read_bytes() == (scope["repo"] / name).read_bytes() for name in files)
    assert os.access(control / "scripts/dev", os.X_OK)
    assert scope["control_update"](control, marker["digest"]) is None, "the copy it runs counted as new"
    assert scope["control_update"](control, None) == marker, "a finished copy was not taken"
    newer = other_program(directory, "newer")
    whole = (newer / "scripts/dev").read_text()
    # Half-written: the marker is removed before the files are replaced.
    (control / release.CONTROL_MARKER).unlink()
    (control / "scripts/dev").write_text(whole[: len(whole) // 2])
    assert release.control_marker(control) is None and scope["control_update"](control, marker["digest"]) is None
    # Files replaced but the marker of the earlier copy left in place.
    atomic = release.atomic_json
    atomic(control / release.CONTROL_MARKER, marker)
    assert release.control_marker(control) is None, "a marker that does not match the files was taken"
    assert scope["control_update"](control, None) is None
    # A marker whose own checksum is wrong.
    (control / "scripts/dev").write_text((scope["repo"] / "scripts/dev").read_text())
    atomic(control / release.CONTROL_MARKER, {**marker, "digest": "0" * 64})
    assert release.control_marker(control) is None
    # A marker naming a file outside the copy.
    outside = {**marker["files"], "../escape": "0" * 64}
    atomic(control / release.CONTROL_MARKER, {**marker, "files": outside, "digest": release.control_digest(outside)})
    assert release.control_marker(control) is None
    finished = release.write_control(root, newer, files, "v0.9.1")
    assert finished["digest"] != marker["digest"] and scope["control_update"](control, marker["digest"]) == finished

# Which program a copy may come from: never one older than the copy or than
# a release a role runs. Labels without an order do not decide.
downgrade = release.control_downgrade
assert downgrade("v0.9.0", "v0.9.0", ["v0.9.0", "v0.8.1"]) is None
assert downgrade("v0.10.0", "v0.9.0", ["v0.8.1"]) is None, "a newer program may supervise an older release"
assert "v0.10.0" in downgrade("v0.9.0", "v0.10.0", ["v0.9.0"]), "a copy was downgraded"
assert "v0.10.0" in downgrade("v0.9.0", None, ["v0.10.0", "v0.9.0"]), "an older program was put over a newer release"
assert downgrade("development", "v0.10.0", ["v0.10.0"]) is None
assert downgrade("v0.9.0", "baseline", ["candidate"]) is None

# A switch refreshes the copy a unit runs, according to that rule.
with tempfile.TemporaryDirectory(prefix="ez-supervise-") as directory:
    root = Path(directory) / "instance"
    root.mkdir()
    control = root / "control"
    files = scope["CONTROL_FILES"]
    selected = {"daemon": "v0.9.0", "gateway": "v0.9.0"}

    def select(**roles):
        selected.update(roles)
        for role, version in selected.items():
            (root / f"release-{role}.json").write_text(json.dumps({"current": version, "previous": None}))

    select()
    verified = []
    acting = {"version": "v0.9.0"}
    with (
        patch.dict(scope, root=root, ISOLATED=True, tool_version=lambda: acting["version"]),
        patch.object(release, "installed", lambda root, version: verified.append(version)),
    ):
        refresh = scope["refresh_control"]
        assert refresh() is None and not control.exists(), "a copy was made where no unit runs one"
        # A copy written by a program that knew no marker (v0.8.x).
        old = other_program(directory, "v0.8.1")
        for name in files:
            (control / name).parent.mkdir(parents=True, exist_ok=True)
            (control / name).write_text((old / name).read_text())
        assert "Copied" in refresh()
        assert sorted(verified) == ["v0.9.0", "v0.9.0"], "the program did not read what the roles run"
        marker = release.control_marker(control)
        assert marker and marker["version"] == "v0.9.0"
        assert (control / "scripts/dev").read_bytes() == (scope["repo"] / "scripts/dev").read_bytes()
        assert refresh() is None, "an identical copy was written again"
        # A rollback by this program to an older release keeps its copy.
        select(daemon="v0.8.1", gateway="v0.8.1")
        assert refresh() is None and release.control_marker(control) == marker
        # A copy from a newer program is not replaced by an older one ...
        newer = other_program(directory, "newer")
        release.write_control(root, newer, files, "v0.10.0")
        acting["version"] = "v0.9.0"
        line = refresh()
        assert "left as they are" in line and "v0.10.0" in line, line
        assert release.control_marker(control)["version"] == "v0.10.0"
        # ... nor where a role runs a newer release than the program.
        release.write_control(root, old, files, "v0.8.1")
        select(gateway="v0.10.0")
        line = refresh()
        assert "left as they are" in line and "release v0.10.0" in line, line
        assert release.control_marker(control)["version"] == "v0.8.1"
        # A program that cannot read a selected release leaves the copy.
        select(gateway="v0.9.0")

        def unreadable(root, version):
            raise RuntimeError("Release file checksum mismatch")

        with patch.object(release, "installed", unreadable):
            try:
                refresh()
            except RuntimeError as error:
                assert "checksum" in str(error)
            else:
                raise AssertionError("a copy was written by a program that cannot read the selected release")
        assert release.control_marker(control)["version"] == "v0.8.1"
        assert "Copied" in refresh()
        # A copy that runs the command copies nothing.
        with patch.dict(scope, repo=control):
            release.write_control(root, old, files, "v0.8.1")
            assert refresh() is None and release.control_marker(control)["version"] == "v0.8.1"


class Exec(Exception):
    """Raised in the place of os.execve: what the supervisor would have run."""


def fake_exec(path, argv, env):
    raise Exec(path, argv, env)


def run_supervisor(root, roles, change, rounds=3):
    """supervise() for some rounds; `change` runs once, after the first report."""
    written = []

    def report(value):
        written.append(value)
        (root / scope["SUPERVISOR"]).write_text(json.dumps(value))
        if len(written) == 1:
            change()

    with patch.dict(scope, report=report), patch.object(os, "execve", fake_exec):
        try:
            quiet(scope["supervise"], 0, rounds)
            outcome = None
        except Exec as ran:
            outcome = ran.args
    for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, signal.SIG_DFL)
    release._ending = False
    return outcome, written


# A supervisor run from the instance's copy runs a new finished copy as the
# same process, and hands over its lock and its counts. A copy being written
# is not taken, and a supervisor run from elsewhere stays what it is.
with tempfile.TemporaryDirectory(prefix="ez-supervise-") as directory, instance() as (root, roles, watch):
    control = root / "control"
    files = scope["CONTROL_FILES"]
    first = release.write_control(root, scope["repo"], files, "v0.9.0")
    newer = other_program(directory, "newer")
    scope["intend"](daemon=True, gateway=True)
    with patch.dict(scope, repo=control):

        def half_written():
            (control / release.CONTROL_MARKER).unlink()
            for name in files:
                (control / name).write_text((newer / name).read_text())

        outcome, written = run_supervisor(root, roles, half_written)
        assert outcome is None, "a copy without its marker was run"
        assert [value["control"] for value in written] == [first["digest"]] * 3, written

        def mismatched():
            # The marker of the new copy, over files that are not (all) its own.
            theirs = {name: release.digest(newer / name) for name in files}
            release.atomic_json(control / release.CONTROL_MARKER, {"files": theirs, "digest": release.control_digest(theirs), "version": "v0.9.1"})
            (control / "scripts/dev").write_text((newer / "scripts/dev").read_text()[:100])

        release.write_control(root, scope["repo"], files, "v0.9.0")
        outcome, _ = run_supervisor(root, roles, mismatched)
        assert outcome is None, "a copy whose files differ from its marker was run"

        release.write_control(root, scope["repo"], files, "v0.9.0")
        mask = os.umask(0o077)
        os.umask(mask)
        outcome, written = run_supervisor(root, roles, lambda: release.write_control(root, newer, files, "v0.9.1"))
        assert outcome, "a finished new copy was not run"
        path, argv, env = outcome
        assert path == sys.executable and argv == [sys.executable, str(control / "scripts/dev"), "supervise"], argv
        handed = json.loads(env[scope["HANDOFF"]])
        assert handed["boot"] == boot and set(handed["watch"]) == {"attempts", "retryAt", "seen"}, handed
        assert handed["watch"]["seen"] == json.loads((root / scope["INTENT"]).read_text())["at"]
        assert scope["HANDOFF"] not in os.environ
        assert os.umask(mask) == mask, "the launcher's own mask was not put back after a failed exec"
        # Only one look: the change came after the first report.
        assert len(written) == 1, written

    # Run from a checkout, the same change is not followed.
    release.write_control(root, scope["repo"], files, "v0.9.0")
    outcome, written = run_supervisor(root, roles, lambda: release.write_control(root, newer, files, "v0.9.1"))
    assert outcome is None and "control" not in written[0], written

# The program a re-execution starts keeps the lock and the counts: a role at
# its restart limit stays at it, and the operator's record is not news.
with instance() as (root, roles, watch):
    scope["intend"](daemon=True, gateway=False)
    roles.failing = {"daemon"}
    # As the program before left it: the lock held on an inherited descriptor.
    held = os.open(root / "supervisor.lock", os.O_WRONLY | os.O_APPEND | os.O_CREAT)
    fcntl.flock(held, fcntl.LOCK_EX)
    now = time.monotonic()
    state = {
        "attempts": {"daemon": [now - 1] * scope["RESTART_LIMIT"], "gateway": []},
        "retryAt": {"daemon": now + 60, "gateway": 0.0},
        "seen": json.loads((root / scope["INTENT"]).read_text())["at"],
    }
    os.set_inheritable(held, True)
    handoff = json.dumps({"boot": boot, "lock": held, "watch": state})
    with patch.dict(os.environ, {scope["HANDOFF"]: handoff}):
        outcome, written = run_supervisor(root, roles, lambda: None, rounds=1)
        assert scope["HANDOFF"] not in os.environ, "the handed-over state would reach the roles"
    assert outcome is None and roles.started == [], ("a role at its limit was started after a re-execution", roles.started)
    assert "left stopped" in written[0]["roles"]["daemon"], written
    # Without it (another boot), the counts start from zero, as for a new supervisor.
    with patch.dict(os.environ, {scope["HANDOFF"]: json.dumps({"boot": "another", "lock": 99, "watch": state})}):
        outcome, written = run_supervisor(root, roles, lambda: None, rounds=1)
    assert roles.started == ["daemon"], roles.started
    assert "HANDOFF" not in str(scope["role_environment"]({scope["HANDOFF"]: "x"}, isolated=True, umask=0o22))


def no_process(*args, **kwargs):
    raise AssertionError(f"a process was started: {args}")


# The unit file: written and recorded with --write, kept in line by a switch
# only while it is as written, and never reloaded from here.
with tempfile.TemporaryDirectory(prefix="ez-supervise-") as directory:
    root = Path(directory) / "instance"
    root.mkdir()
    unit = Path(directory) / "units" / "ez-code-supervisor.service"
    unit.parent.mkdir()
    environment = {"PATH": "/usr/local/bin:/usr/bin", "LANG": "C.UTF-8"}
    common = dict(root=root, ISOLATED=True, supervised_release=lambda: True, owned=lambda role: None)
    with patch.dict(scope, common), patch.dict(os.environ, environment, clear=True):
        maintain = scope["maintain_unit"]
        assert maintain() is None, "a unit was looked for where no copy runs"
        printed = io.StringIO()
        with contextlib.redirect_stdout(printed):
            scope["supervisor_unit"]()
        assert not (root / "control" / scope["UNIT_RECORD"]).exists(), "printing the unit recorded a file"
        assert "not tracked" in maintain() and "--write" in maintain()
        said = io.StringIO()
        with contextlib.redirect_stdout(said):
            scope["supervisor_unit"](str(unit))
        assert unit.read_text() == printed.getvalue(), "the written unit differs from the printed one"
        assert unit.stat().st_mode & 0o777 == 0o644
        assert "daemon-reload" in said.getvalue()
        record = json.loads((root / "control" / scope["UNIT_RECORD"]).read_text())
        assert record["path"] == str(unit) and record["sha256"] == hashlib.sha256(unit.read_bytes()).hexdigest()
        assert record["generatedBy"] == scope["tool_version"]()
        before = unit.stat()
    # A switch run from another shell, with another Daemon environment, mask
    # and Python, makes the same text: nothing is rewritten.
    other = {"PATH": "/elsewhere/bin", "LANG": "ko_KR.UTF-8", "EZ_CODE_USER_UMASK": "027"}
    with (
        patch.dict(scope, common),
        patch.dict(os.environ, other, clear=True),
        patch.object(sys, "executable", "/opt/other/python3"),
        patch.object(subprocess, "run", no_process),
        patch.object(subprocess, "Popen", no_process),
        patch.object(subprocess, "check_output", no_process),
    ):
        assert maintain() is None
        assert unit.stat().st_ino == before.st_ino and unit.read_text() == printed.getvalue()
        # A unit this program would write differently (an earlier program's
        # text, recorded as written) is rewritten from the recorded values.
        earlier = printed.getvalue().replace("RestartSec=5", "RestartSec=10")
        unit.write_text(earlier)
        record["sha256"] = hashlib.sha256(earlier.encode()).hexdigest()
        release.atomic_json(root / "control" / scope["UNIT_RECORD"], record)
        line = maintain()
        assert "Rewrote" in line and "systemctl --user daemon-reload" in line, line
        assert unit.read_text() == printed.getvalue(), "the rewritten unit took this shell's environment"
        assert unit.stat().st_mode & 0o777 == 0o644
        assert json.loads((root / "control" / scope["UNIT_RECORD"]).read_text())["sha256"] == hashlib.sha256(unit.read_bytes()).hexdigest()
        assert maintain() is None
        # Changed by hand: left alone, and said so.
        unit.write_text(printed.getvalue() + "# mine\n")
        line = maintain()
        assert "changed after it was written" in line and str(unit) in line, line
        assert unit.read_text().endswith("# mine\n")
        # Removed: nothing is written in its place.
        unit.unlink()
        assert "is gone" in maintain() and not unit.exists()
        # A record that is not one is an error for the switch to report.
        (root / "control" / scope["UNIT_RECORD"]).write_text("[]")
        try:
            maintain()
        except RuntimeError as error:
            assert "not a unit record" in str(error)
        else:
            raise AssertionError("an unreadable unit record was accepted")

print("Supervisor checks passed.")
