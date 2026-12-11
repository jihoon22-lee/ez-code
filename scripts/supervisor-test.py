"""Rehearse the supervisor against stand-in roles.

Nothing here starts a Daemon, a Gateway or a Provider. The launcher's process
functions are replaced and every file lives in a temporary directory.
"""
import contextlib
import fcntl
import io
import json
import os
import runpy
import signal
import subprocess
import sys
import tempfile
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
    with patch.dict(scope, root=root, ISOLATED=True, start=roles.start, access=lambda: {"Local": 1, "Public": 0}, supervised_release=lambda: True):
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
    for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, signal.SIG_DFL)
    release._ending = False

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

print("Supervisor checks passed.")
