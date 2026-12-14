"""Check scripts/dev diagnose against stand-in instances.

Nothing here starts a Daemon, a Gateway or a Provider. A fake Daemon answers
on a Unix socket in a temporary root, and every file lives in a temporary
directory. Each bundle is opened and the decoded text of every member is
searched for what must never be in it, and the same search is shown to find
each of those strings in what the bundle was made from. An audit hook notes
every file diagnose opens, every socket it connects to and every process or
database it would start or open.
"""
import contextlib
import datetime
import http.server
import io
import json
import os
import re
import runpy
import socket
import socketserver
import stat
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).parent))
import unused_root  # noqa: F401  Before the launcher is loaded.
import instance
import release

scope = runpy.run_path(str(Path(__file__).with_name("dev")))["start"].__globals__

# Provider IDs are the user's to choose and can read like an account.
ACCOUNT = "someone@example.com"
TEAM = "team-acme-prod"
SOLO = "solo.dev.example.org"  # Named only in a log, by a Provider removed since.
COUNTED = "counted.only@example.net"  # Named only by the Native event counts.
ENDPOINT = "https://otel.acme-tenant-4711.example/v1/traces"
TENANT = "acme-tenant-4711"
HEADER_NAMES = ("Authorization", "X-Acme-Tenant-Key")
BACKUP = "0123456789abcdef0123456789abcdef.sqlite"
LOGGED_AT = "2026-12-10T22:00:00.123456789+09:00"
DAEMON_PID = 1906233
BUNDLE_NAME = re.compile(r"ez-code-diagnostics-\d{8}T\d{6}Z\.tar\.gz\Z")
MEMBERS = {"manifest.json", "diagnostics.json", "ipc.json", "release.json", "supervisor.json", "processes.json", "events.jsonl", "crashes.json"}
# What diagnose must never open, whatever the list of names it reads says.
NEVER = {
    "projects.sqlite", "projects.sqlite-wal", "projects.sqlite-shm", "providers.json", "access.json", "pair-code",
    "telemetry.json", "push.json", "supervisor.env", "gateway-sessions.sqlite", "release-install.json", "control.lock",
}  # fmt: skip
REAL_HOME = os.path.expanduser("~")
BOOT = Path("/proc/sys/kernel/random/boot_id").read_text().strip()

# ---------------------------------------------------------------------------
# What diagnose touches, seen from the interpreter itself.

AUDIT = {"active": False, "events": []}
STARTS = {"subprocess.Popen", "os.fork", "os.forkpty", "os.posix_spawn", "os.exec", "os.system", "os.spawn", "sqlite3.connect"}


def audit(event, args):
    if not AUDIT["active"]:
        return
    if event == "open":
        AUDIT["events"].append(("open", args[0]))
    elif event == "socket.connect":
        AUDIT["events"].append(("connect", args[1]))
    elif event in ("os.listdir", "os.scandir"):
        AUDIT["events"].append(("list", args[0]))
    elif event in STARTS:
        AUDIT["events"].append((event, None))


sys.addaudithook(audit)


def inside(path, folder):
    path, folder = os.fspath(path), os.fspath(folder)
    return path == folder or path.startswith(folder + os.sep)


def check_access(events, root, folder="diagnostics"):
    """Every file diagnose opened in the root is on its list; it connected to
    this root's daemon.sock only, listed no directory there and started
    nothing. Returns the names it opened in the root."""
    readable = scope["DIAGNOSE_READABLE"]
    default = os.fspath(instance.DEFAULT)
    opened = set()
    for event, target in events:
        if isinstance(target, (str, bytes, os.PathLike)):
            target = os.fsdecode(os.fspath(target))
        if event == "open":
            if isinstance(target, int):
                continue
            if not os.path.isabs(target):
                # Opened beside a directory descriptor: the bundle directory
                # and the bundle itself, nothing else.
                assert target == folder or BUNDLE_NAME.fullmatch(target), f"diagnose opened {target}"
                continue
            assert not inside(target, default), f"diagnose opened {target} in the default instance"
            if inside(target, root):
                name = os.path.relpath(target, root)
                assert name == "." or name in readable, f"diagnose opened {name}"
                assert name not in NEVER and not name.endswith(".sqlite"), f"diagnose opened {name}"
                opened.add(name)
        elif event == "connect":
            assert target == os.fspath(root / "daemon.sock"), f"diagnose connected to {target}"
        elif event == "list":
            assert not isinstance(target, str) or not (inside(target, root) or inside(target, default)), f"diagnose listed {target}"
        else:
            raise AssertionError(f"diagnose raised {event}")
    return opened


# ---------------------------------------------------------------------------
# Stand-in Daemons.


class FakeDaemon:
    """Answers GET requests from a table over HTTP/1.1 and notes every
    request it gets. `chunked` sends each answer in chunks, as the Daemon's
    HTTP server does with a larger one. A path in `stall` is held without an
    answer until the test ends.
    """

    def __init__(self, path, answers, stall=(), chunked=False):
        self.seen = []
        self.release = threading.Event()
        seen, release_stall = self.seen, self.release

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *_):
                pass  # client_address is empty on a Unix socket.

            def respond(self):
                seen.append((self.command, self.path))
                if self.command != "GET":
                    self.send_error(405)
                    return
                if self.path in stall:
                    release_stall.wait(30)
                    return
                if self.path not in answers:
                    self.send_error(404)
                    return
                data = json.dumps(answers[self.path], ensure_ascii=False).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                if not chunked:
                    self.send_header("Content-Length", str(len(data)))
                    self.end_headers()
                    self.wfile.write(data)
                    return
                self.send_header("Transfer-Encoding", "chunked")
                self.end_headers()
                for part in (data[: len(data) // 2], data[len(data) // 2 :]):
                    self.wfile.write(b"%x\r\n%s\r\n" % (len(part), part))
                self.wfile.write(b"0\r\n\r\n")

            do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = do_HEAD = do_OPTIONS = respond

        self.server = socketserver.ThreadingUnixStreamServer(os.fspath(path), Handler)
        self.server.daemon_threads = True
        self.thread = threading.Thread(target=self.server.serve_forever, kwargs={"poll_interval": 0.05}, daemon=True)
        self.thread.start()

    def close(self):
        self.release.set()
        self.server.shutdown()
        self.server.server_close()


class HungDaemon:
    """Accepts every connection on the socket and never answers."""

    def __init__(self, path):
        self.listener = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.listener.bind(os.fspath(path))
        self.listener.listen(16)
        self.listener.settimeout(0.05)
        self.held = []
        self.stopped = threading.Event()
        self.thread = threading.Thread(target=self.accept, daemon=True)
        self.thread.start()

    def accept(self):
        while not self.stopped.is_set():
            try:
                connection, _ = self.listener.accept()
            except TimeoutError:
                continue
            except OSError:
                return
            self.held.append(connection)

    def close(self):
        self.stopped.set()
        self.thread.join()
        for connection in self.held:
            connection.close()
        self.listener.close()


# ---------------------------------------------------------------------------
# Stand-in instances.


class Instance:
    """An instance root inside a home directory, both temporary."""

    def __init__(self, base):
        self.base = base
        self.home = base / "home"
        self.root = self.home / "root"
        self.root.mkdir(parents=True)
        self.sentinels = []

    def secret(self, label):
        value = f"SENTINEL-{label}-{len(self.sentinels)}"
        self.sentinels.append(value)
        return value

    def write(self, name, content):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content.encode() if isinstance(content, str) else content)
        return path


def logged(code, msg, *, role="daemon", level="WARN", **extra):
    """A diagnostics event line as the roles' slog JSON handler writes it."""
    return json.dumps({"time": LOGGED_AT, "level": level, "msg": msg, "role": role, "event": code, **extra}, ensure_ascii=False)


def start_ticks(pid):
    return Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[19]


def full_instance(base, live, dead):
    """An instance with every kind of file diagnose meets, and text in each
    that must not reach the bundle."""
    box = Instance(base)
    root, home, s = box.root, box.home, box.secret
    # Never opened at all.
    box.write("providers.json", json.dumps([{"id": ACCOUNT, "profile": f"{root}/profiles/a", "apiKey": s("PROVIDERS")}]))
    box.write("access.json", json.dumps({"Local": 18080, "Public": 0, "Owner": s("ACCESS")}))
    box.write("pair-code", s("PAIR"))
    box.write(
        "telemetry.json",
        json.dumps({"enabled": True, "endpoint": ENDPOINT, "headers": {"Authorization": "Bearer " + s("TELEMETRY"), "X-Acme-Tenant-Key": s("TENANT-KEY")}}),
    )
    # The push signing key and the contact sent with it.
    box.write(
        "push.json",
        json.dumps({"vapid": {"private": s("PUSH-VAPID-PRIVATE"), "public": s("PUSH-VAPID-PUBLIC")}, "contact": f"mailto:{s('PUSH-CONTACT')}@example.com", "created": 1796912400000}),
    )
    box.write("supervisor.env", f"GITHUB_TOKEN={s('SUPERVISOR-ENV')}\n")
    box.write("projects.sqlite", b"SQLite format 3\x00" + s("SQLITE").encode())
    box.write("projects.sqlite-wal", s("SQLITE-WAL"))
    box.write("projects.sqlite-shm", s("SQLITE-SHM"))
    box.write("gateway-sessions.sqlite", s("BROWSER-SESSIONS"))
    box.write("profiles/x/config", s("PROFILE"))
    box.write(f"release-backups/{BACKUP}", s("BACKUP-DB"))
    box.write("releases/0.7.1/manifest.json", json.dumps({"version": "0.7.1", "note": s("RELEASE-MANIFEST")}))
    box.write("release-install.json", json.dumps({"release": "0.8.0", "runtimes": s("INSTALL"), "providers": "dual-v2"}))
    # Read, and only some of it kept.
    box.write(
        "daemon.log.1",
        "\n".join(
            [
                f"panic: {s('PLAIN')} runtime error: index out of range",
                "goroutine 1 [running]:",
                json.dumps({"time": LOGGED_AT, "level": "WARN", "msg": "crash record unavailable: " + s("NO-EVENT"), "role": "daemon"}),
                logged(
                    "provider.ended", "Provider가 예기치 않게 종료되었습니다. #S", provider=SOLO, session=f"{SOLO}~ses_solo",
                    detail=s("DETAIL"), extra={"inner": s("NESTED")}, status={"code": s("STATUS-OBJECT")},
                ),  # fmt: skip
                logged("daemon.crashed", f"이전 Daemon이 비정상 종료됐습니다. 기록: {root}/daemon-crash.log.1 #R", level="ERROR"),
            ]
        )
        + "\n",
    )
    box.write(
        "daemon.log",
        "\n".join(
            [
                f"fatal error: {s('PLAIN')}",
                logged("native.request", "Provider 요청이 실패했습니다 (HTTP 500) #A", provider=ACCOUNT, session=f"{ACCOUNT}~ses_abc", status=500, body=s("BODY")),
                json.dumps(["event", s("ARRAY")]),
                json.dumps({"time": LOGGED_AT, "level": "INFO", "msg": "listening", "role": "daemon", "eventual": s("EVENTUAL")}),
                logged("provider.restart", f"4s 뒤 다시 시작합니다. 설정: {home}/.config/opencode #T", provider=TEAM, level="INFO"),
                logged("not a code", s("BAD-CODE")),
            ]
        )
        + "\n",
    )
    box.write(
        "gateway.log.1",
        "\n".join(
            [
                f"2026/12/10 22:00:00 http: TLS handshake error from 100.64.0.9:5555: {s('PLAIN')}",
                logged("gateway.crashed", "이전 Gateway가 비정상 종료됐습니다. 기록: gateway-crash.log.1 #G", role="gateway", level="ERROR", remote=s("REMOTE")),
            ]
        )
        + "\n",
    )
    # Ends without a newline, lines end in CRLF.
    box.write(
        "gateway.log",
        "\r\n".join(
            [
                json.dumps({"time": LOGGED_AT, "level": "INFO", "msg": "listening on " + s("ADDRESS"), "role": "gateway"}),
                logged("daemon.unreachable", "Daemon에 연결하지 못했습니다. #U", role="gateway", path=s("PATH")),
            ]
        ),
    )
    box.write("daemon-crash.log", f"2026-12-10T10:00:00.5+09:00 pid 4242: handler panic: {s('CRASH')}\nrequest: GET /api/x\n\npanicking goroutine:\n")
    box.write("daemon-crash.log.1", f"2026-12-09T23:59:59Z pid 4100: state lock held for 31 s {s('CRASH')}\n\ngoroutine 1 [running]:\n")
    runtime = box.write("gateway-crash.log", f"fatal error: concurrent map writes {s('CRASH')}\n\ngoroutine 7 [running]:\n")
    os.utime(runtime, ns=(1796900000250000000, 1796900000250000000))
    box.write("gateway-crash.log.1", "")
    box.write(
        "supervisor.json",
        json.dumps(
            {
                "pid": 99, "start": s("SUPERVISOR-START"), "updated": 1796912499.5, "daemonAnswers": False,
                "roles": {"daemon": f"did not start: daemon exited. See {root}/daemon.log", "gateway": f"did not start: {home}/bin/opencode", s("ROLE"): "x"},
                "standingBy": f"could not look: OSError: {root}/control.lock", "secret": s("SUPERVISOR"),
            }  # fmt: skip
        ),
    )
    box.write("run-intent.json", json.dumps({"daemon": "running", "gateway": "stopped", "at": 1.0, "note": s("INTENT")}))
    box.write("daemon.pid", json.dumps({"pid": live.pid, "start": start_ticks(live.pid), "exe": f"{root}/build/ez-code {s('EXE')}"}))
    box.write("daemon.ended.json", json.dumps({"pid": live.pid, "start": "another", "boot": BOOT}))
    box.write("gateway.pid", json.dumps({"pid": dead, "start": "1", "exe": s("EXE")}))
    box.write("gateway.ended.json", json.dumps({"pid": dead, "start": "1", "boot": BOOT}))
    box.write(
        "native-processes.json",
        json.dumps(
            {
                "boot": BOOT,
                "processes": [
                    {"provider": ACCOUNT, "profile": f"{root}/profiles/{s('NATIVE-PROFILE')}", "pid": live.pid, "start": start_ticks(live.pid)},
                    {"provider": TEAM, "profile": s("NATIVE-PROFILE"), "pid": dead, "start": "1"},
                ],
            }
        ),
    )
    box.write(
        "release-daemon.json",
        json.dumps(
            {
                "current": "0.8.0", "previous": "0.7.1", "rollbackAvailable": True,
                "rollback": {"from": "0.8.0", "to": "0.7.1", "backup": BACKUP, "digest": s("DIGEST"), "watermark": 7},
            }  # fmt: skip
        ),
    )
    box.write("release-gateway.json", json.dumps({"current": "0.8.0", "previous": "0.7.1", "rollbackAvailable": True}))
    box.write(
        release.JOURNAL,
        json.dumps({"role": "daemon", "phase": "draining", "token": s("JOURNAL-TOKEN"), "old": {"current": "0.7.1"}, "new": "0.8.0", "backup": s("JOURNAL-BACKUP")}),
    )
    return box


def daemon_answers(box, features=None):
    """The Daemon's GET answers: /api/diagnostics as diag-sample.json of the
    Phase 7 Daemon shows it, with account-like Provider IDs, a collector
    address that names a tenant, and paths in ez-code's own words."""
    root, home = box.root, box.home
    diagnostics = {
        "activity": {"attention": {"permissions": 0, "questions": 0}, "jobs": 0, "queue": {}, "sessions": {}, "surfaceInput": False, "terminals": 0},
        "crashes": [{"at": 1796905299696, "kind": "lock-stall", "role": "daemon"}],
        "daemon": {"goVersion": "go1.27.4", "isolated": True, "pid": DAEMON_PID, "startedAt": 1796901699696, "version": "development"},
        "events": [
            {"at": 1796912499696, "code": "native.request", "level": "error", "message": "Provider 요청이 실패했습니다: POST /api/session/{}/message (HTTP 500)", "provider": ACCOUNT, "status": 500},
            {"at": 1796912499696, "code": "receipt.unconfirmed", "level": "warn", "message": "프롬프트 전달을 확인하지 못했습니다.", "provider": ACCOUNT, "session": f"{ACCOUNT}~ses_abc"},
            {"at": 1796912499696, "code": "provider.restart", "level": "info", "message": f"4s 뒤 다시 시작합니다 (10분 안 2번째). 기록: {root}/daemon.log", "provider": TEAM},
            {"at": 1796912499696, "code": "provider.ended", "level": "warn", "message": f"Provider가 예기치 않게 종료되었습니다. 설정: {home}/.config/opencode", "provider": TEAM},
        ],
        "generatedAt": 1796912499697,
        # Names and numbers only. Each registered Provider has an entry, so
        # one could be named here and nowhere else in the answer.
        "nativeEvents": {
            "since": 1796901699696,
            "providers": [
                {
                    "provider": ACCOUNT, "total": 14, "untyped": 1, "overflow": 0, "unparsable": 2, "types": [
                        {"type": "session.text.delta", "handling": "handled", "count": 10, "first": 1796901700000, "last": 1796912499000},
                        {"type": "question.asked", "handling": "unknown", "count": 1, "first": 1796912000000, "last": 1796912000000},
                    ],
                },
                {"provider": COUNTED, "total": 0, "untyped": 0, "overflow": 0, "unparsable": 0, "types": []},
                {"provider": TEAM, "total": 0, "untyped": 0, "overflow": 0, "unparsable": 0, "types": []},
            ],
        },  # fmt: skip
        "providers": [
            {"catalogState": "empty", "health": {"api": True, "process": True, "stream": True}, "id": ACCOUNT, "lastSeen": 1796912497696, "lifecycle": "running", "restarts": 1, "version": "2.4.3"},
            {
                "catalogState": "unavailable", "health": {"api": False, "process": False, "stream": False}, "id": TEAM, "lastSeen": 1796912459696,
                "lifecycle": "restarting", "nextRestartAt": 1796912503696, "restarts": 2, "version": "2.2.5",
            },  # fmt: skip
        ],
        "supervisor": {"daemonAnswers": True, "roles": {"daemon": "running", "gateway": f"ended. See {root}/gateway.log"}, "updated": 1796912499500},
        "telemetry": {
            "enabled": True, "endpoint": ENDPOINT, "experimental": True, "exported": 42, "headers": list(HEADER_NAMES),
            "lastError": "수신기에 연결하지 못했습니다.", "lastErrorAt": 1796912494696, "lastExportAt": 1796912469696,
            "pending": 0, "rejected": 0, "retryAt": 1796912509696, "since": 1796908899696,
        },  # fmt: skip
    }
    ipc = {
        "version": 1,
        "features": features or ["session", "sse", "release-admission", "health-v1", "diagnostics-v1", "telemetry-otlp-v1"],
        "epoch": "0123456789abcdef",
        "pid": DAEMON_PID,
        "modelRequests": 17,
    }
    return {"/ipc": ipc, "/api/diagnostics": diagnostics, "/ipc/update/admission": {"frozen": False, "watermark": 7}}


# ---------------------------------------------------------------------------
# Running diagnose and reading what it wrote.


def forbidden(name):
    def call(*_, **__):
        raise AssertionError(f"diagnose used {name}")

    return call


@contextlib.contextmanager
def instance_scope(box):
    """The launcher pointed at the stand-in root and home. What reaches the
    instance root of instance.py (the default one, when EZ_CODE_INSTANCE_ROOT
    is unset) or runs an executable fails the test."""
    with contextlib.ExitStack() as stack:
        stack.enter_context(
            patch.dict(
                scope,
                root=box.root,
                ISOLATED=True,
                **{name: forbidden(name) for name in ("daemon_json", "daemon_request", "owned", "role_paths", "supervised_release", "start", "stop")},
            )
        )
        for module, names in ((release, ("daemon_json", "daemon_request", "contract")), (instance, ("daemon_json", "daemon_request"))):
            for name in names:
                stack.enter_context(patch.object(module, name, forbidden(f"{module.__name__}.{name}")))
        stack.enter_context(patch.dict(os.environ, {"HOME": os.fspath(box.home)}))
        yield


def run_diagnose(box, output=None, timeout=None, call=None):
    """Run diagnose under the audit hook and a permissive umask (loading
    scripts/dev left 077, which would hide the modes diagnose sets)."""
    printed = io.StringIO()
    AUDIT["events"] = []
    previous = os.umask(0o022)
    began = time.monotonic()
    try:
        with instance_scope(box), contextlib.redirect_stdout(printed), contextlib.ExitStack() as stack:
            if timeout is not None:
                stack.enter_context(patch.dict(scope, DIAGNOSE_TIMEOUT=timeout))
            AUDIT["active"] = True
            try:
                path = call() if call else scope["diagnose"](None if output is None else os.fspath(output))
            finally:
                AUDIT["active"] = False
    finally:
        os.umask(previous)
    elapsed = time.monotonic() - began
    lines = printed.getvalue().splitlines()
    opened = check_access(AUDIT["events"], box.root, "diagnostics" if output is None else Path(output).name)
    if path is None:
        path = lines[-1]
    assert lines and lines[-1] == path, lines
    return Path(path), lines, elapsed, opened


def mode(path):
    return stat.S_IMODE(os.lstat(path).st_mode)


def open_bundle(path):
    """The members of a bundle, checked for owner-only modes and no names."""
    raw = path.read_bytes()
    assert raw[:2] == b"\x1f\x8b" and not raw[3] & 0x08, "the gzip header names a file"
    assert mode(path) == 0o600, oct(mode(path))
    members = {}
    with tarfile.open(path, "r:gz") as archive:
        for info in archive.getmembers():
            assert info.isreg() and "/" not in info.name, info.name
            assert info.mode == 0o600 and (info.uid, info.gid, info.uname, info.gname) == (0, 0, "", ""), (info.name, info.mode, info.uid, info.gid, info.uname, info.gname)
            assert not info.pax_headers, info.pax_headers
            members[info.name] = archive.extractfile(info).read()
    return members


def documents(members):
    """Each member decoded: JSON members whole, events.jsonl a line at a time."""
    out = {}
    for name, data in members.items():
        text = data.decode("utf-8")
        out[name] = [json.loads(line) for line in text.splitlines()] if name.endswith(".jsonl") else json.loads(text)
    return out


def strings(value):
    """Every key and string in a JSON value."""
    if isinstance(value, str):
        yield value
    elif isinstance(value, dict):
        for key, item in value.items():
            yield key
            yield from strings(item)
    elif isinstance(value, list):
        for item in value:
            yield from strings(item)


def bundle_texts(members):
    """The text of every member and every string decoded from it, so that an
    escaped character cannot hide a match."""
    texts = [data.decode("utf-8") for data in members.values()]
    for value in documents(members).values():
        texts.extend(strings(value))
    return texts


def source_texts(box, answers=None):
    texts = [path.read_bytes().decode("utf-8", "replace") for path in box.root.rglob("*") if path.is_file() and not path.is_symlink()]
    if answers is not None:
        texts.append(json.dumps(answers, ensure_ascii=False))
    return texts


def found(needles, texts):
    return sorted({needle for needle in needles for text in texts if needle in text})


def private(box):
    """What must never be in a bundle of this instance."""
    values = [*box.sentinels, os.fspath(box.root), os.fspath(box.home), ACCOUNT, TEAM, SOLO, ENDPOINT, TENANT, *HEADER_NAMES]
    return values


def check_private(box, members, sources):
    needles = private(box)
    # The search finds each of them where the bundle was made from.
    missing = [needle for needle in needles if needle not in found(needles, sources)]
    assert not missing, f"the stand-in instance lacks {missing}: the search would prove nothing"
    leaked = found(needles + ([REAL_HOME] if len(REAL_HOME) > 1 else []), bundle_texts(members))
    assert not leaked, f"the bundle holds {leaked}"


def at_ms(text):
    return int(datetime.datetime.fromisoformat(text).timestamp() * 1000)


# ---------------------------------------------------------------------------
# Checks.


def check_full_bundle(live, dead):
    """A Daemon that answers, and every kind of file in the root."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = full_instance(Path(directory), live, dead)
        answers = daemon_answers(box)
        sources = source_texts(box, answers)
        daemon = FakeDaemon(box.root / "daemon.sock", answers, chunked=True)
        try:
            bundle, lines, _, opened = run_diagnose(box)
        finally:
            daemon.close()
        assert daemon.seen and all(method == "GET" for method, _ in daemon.seen), daemon.seen
        assert [path for _, path in daemon.seen] == ["/ipc", "/api/diagnostics", "/ipc/update/admission"], daemon.seen
        # The audit hook saw the reads, so its silence about other files counts.
        assert {"daemon.log", "gateway.log.1", "supervisor.json", "native-processes.json", "daemon-crash.log"} <= opened, opened
        assert not NEVER & scope["DIAGNOSE_READABLE"] and not any(name.endswith(".sqlite") for name in scope["DIAGNOSE_READABLE"])
        # The default place, owner-only whatever the umask.
        assert bundle.parent == box.root / "diagnostics" and mode(bundle.parent) == 0o700, (bundle, oct(mode(bundle.parent)))
        assert lines == [os.fspath(bundle)], lines
        members = open_bundle(bundle)
        assert set(members) == MEMBERS, set(members)
        check_private(box, members, sources)
        # Named by the Daemon's answer alone: found where the bundle came from, not in it.
        assert found([COUNTED], sources) == [COUNTED] and not found([COUNTED], bundle_texts(members))
        docs = documents(members)

        manifest = docs["manifest.json"]
        assert manifest["toolVersion"] == "development" and re.fullmatch(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ", manifest["createdAt"]), manifest
        assert all(manifest["members"][name]["included"] for name in MEMBERS), manifest["members"]
        assert [(item["method"], item["path"], item["result"]) for item in manifest["requests"]] == [
            ("GET", "/ipc", "answered"), ("GET", "/api/diagnostics", "answered"), ("GET", "/ipc/update/admission", "answered"),
        ], manifest["requests"]  # fmt: skip

        # Provider IDs become provider-N, the same one in every member and
        # inside session keys.
        diagnostics = docs["diagnostics.json"]
        alias = {ACCOUNT: diagnostics["providers"][0]["id"], TEAM: diagnostics["providers"][1]["id"]}
        assert all(re.fullmatch(r"provider-\d+", value) for value in alias.values()) and len(set(alias.values())) == 2, alias
        assert [event.get("provider") for event in diagnostics["events"]] == [alias[ACCOUNT], alias[ACCOUNT], alias[TEAM], alias[TEAM]]
        assert diagnostics["events"][1]["session"] == alias[ACCOUNT] + "~ses_abc", diagnostics["events"][1]
        assert "<root>/daemon.log" in diagnostics["events"][2]["message"] and "~/.config/opencode" in diagnostics["events"][3]["message"]
        assert diagnostics["telemetry"]["endpoint"] == "configured" and diagnostics["telemetry"]["headers"] == len(HEADER_NAMES), diagnostics["telemetry"]
        assert diagnostics["telemetry"]["exported"] == 42 and diagnostics["activity"]["terminals"] == 0 and len(diagnostics["providers"]) == 2
        # The event counts keep their type names and numbers; every Provider they
        # name, even one named nowhere else, is a pseudonym.
        counts = diagnostics["nativeEvents"]["providers"]
        assert [c["provider"] for c in counts][::2] == [alias[ACCOUNT], alias[TEAM]], counts
        assert re.fullmatch(r"provider-\d+", counts[1]["provider"]) and counts[1]["provider"] not in alias.values(), counts
        assert [(t["type"], t["handling"], t["count"]) for t in counts[0]["types"]] == [("session.text.delta", "handled", 10), ("question.asked", "unknown", 1)]
        assert counts[0]["untyped"] == 1 and counts[0]["unparsable"] == 2 and diagnostics["nativeEvents"]["since"] == 1796901699696, diagnostics["nativeEvents"]

        events = {event["msg"].rsplit("#", 1)[1]: event for event in docs["events.jsonl"]}
        assert sorted(events) == ["A", "G", "R", "S", "T", "U"], sorted(events)
        assert all(set(event) <= set(scope["EVENT_KEYS"]) for event in docs["events.jsonl"]), docs["events.jsonl"]
        assert [event["msg"][-1] for event in docs["events.jsonl"]] == ["S", "R", "A", "T", "G", "U"], "events are out of order"
        assert events["A"]["provider"] == alias[ACCOUNT] and events["A"]["session"] == alias[ACCOUNT] + "~ses_abc" and events["A"]["status"] == 500
        assert events["T"]["provider"] == alias[TEAM] and "~/.config/opencode" in events["T"]["msg"]
        solo = events["S"]["provider"]
        assert re.fullmatch(r"provider-\d+", solo) and solo not in alias.values() and events["S"]["session"] == solo + "~ses_solo", events["S"]
        assert "status" not in events["S"], "a status that is not a number was kept"
        assert "<root>/daemon-crash.log.1" in events["R"]["msg"] and events["G"]["role"] == "gateway", events

        processes = docs["processes.json"]
        assert processes["daemon"] == {"pid": live.pid, "alive": True, "endRequested": False, "intent": "running"}, processes
        assert processes["gateway"] == {"pid": dead, "alive": False, "endRequested": True, "intent": "stopped"}, processes
        assert processes["providers"] == [
            {"provider": alias[ACCOUNT], "pid": live.pid, "alive": True}, {"provider": alias[TEAM], "pid": dead, "alive": False},
        ], processes["providers"]  # fmt: skip

        assert docs["ipc.json"] == {"version": 1, "features": daemon_answers(box)["/ipc"]["features"], "epoch": "0123456789abcdef", "pid": DAEMON_PID}
        assert docs["release.json"] == {
            "daemon": {"current": "0.8.0", "previous": "0.7.1", "rollbackAvailable": True},
            "gateway": {"current": "0.8.0", "previous": "0.7.1", "rollbackAvailable": True},
            "journal": {"role": "daemon", "phase": "draining", "from": "0.7.1", "to": "0.8.0"},
            "installPending": True,
        }, docs["release.json"]
        assert docs["supervisor.json"] == {
            "updated": 1796912499500,
            "roles": {"daemon": "did not start: daemon exited. See <root>/daemon.log", "gateway": "did not start: ~/bin/opencode"},
            "standingBy": "could not look: OSError: <root>/control.lock",
            "daemonAnswers": False,
        }, docs["supervisor.json"]
        assert docs["crashes.json"] == sorted(
            [
                {"role": "daemon", "at": at_ms("2026-12-10T10:00:00.500+09:00"), "kind": "handler-panic"},
                {"role": "daemon", "at": at_ms("2026-12-09T23:59:59+00:00"), "kind": "lock-stall"},
                {"role": "gateway", "at": 1796900000250, "kind": "runtime"},
            ],
            key=lambda record: record["at"],
            reverse=True,
        ), docs["crashes.json"]


def check_without_daemon(live, dead):
    """No socket, a socket nobody listens on, and a file in its place: a
    bundle all the same, Provider IDs from the logs replaced, and the
    manifest says why the Daemon's members are missing."""
    for case, reason in (("absent", "no daemon.sock"), ("refused", "connection refused"), ("file", "daemon.sock is not a socket")):
        with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
            box = full_instance(Path(directory), live, dead)
            sources = source_texts(box)
            if case == "refused":
                stale = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
                stale.bind(os.fspath(box.root / "daemon.sock"))
                stale.close()
            elif case == "file":
                box.write("daemon.sock", "")
            bundle, lines, elapsed, _ = run_diagnose(box)
            assert elapsed < 5, (case, elapsed)
            members = open_bundle(bundle)
            assert set(members) == MEMBERS - {"diagnostics.json", "ipc.json"}, (case, set(members))
            check_private(box, members, sources)
            docs = documents(members)
            manifest = docs["manifest.json"]
            for name in ("diagnostics.json", "ipc.json"):
                assert manifest["members"][name] == {"included": False, "reason": f"daemon not answering: {reason}"}, (case, manifest["members"])
                assert f"{name} left out: daemon not answering: {reason}" in lines, lines
            assert [(item["path"], item["result"]) for item in manifest["requests"]] == [
                ("/ipc", reason), ("/api/diagnostics", "not sent"), ("/ipc/update/admission", "not sent"),
            ], manifest["requests"]  # fmt: skip
            assert docs["release.json"]["daemon"]["rollbackAvailable"] is False and "could not be checked" in docs["release.json"]["daemon"]["rollbackBlocked"]
            names = {event.get("provider") for event in docs["events.jsonl"]} - {None}
            assert len(names) == 3 and all(re.fullmatch(r"provider-\d+", name) for name in names), names


def check_hung_daemon(live, dead):
    """A Daemon that accepts and never answers, and one whose state lock
    holds up /api/diagnostics while GET /ipc still answers."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = full_instance(Path(directory), live, dead)
        hung = HungDaemon(box.root / "daemon.sock")
        try:
            bundle, _, elapsed, _ = run_diagnose(box, timeout=0.5)
        finally:
            hung.close()
        assert elapsed < 5, elapsed
        manifest = documents(open_bundle(bundle))["manifest.json"]
        assert manifest["members"]["ipc.json"]["reason"] == "daemon not answering: timed out", manifest["members"]
        assert [(item["path"], item["result"]) for item in manifest["requests"]] == [
            ("/ipc", "timed out"), ("/api/diagnostics", "not sent"), ("/ipc/update/admission", "not sent"),
        ], manifest["requests"]  # fmt: skip

    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = full_instance(Path(directory), live, dead)
        daemon = FakeDaemon(box.root / "daemon.sock", daemon_answers(box), stall={"/api/diagnostics"})
        try:
            bundle, _, elapsed, _ = run_diagnose(box, timeout=1.5)
        finally:
            daemon.close()
        assert elapsed < 8 and all(method == "GET" for method, _ in daemon.seen), (elapsed, daemon.seen)
        members = open_bundle(bundle)
        assert "ipc.json" in members and "diagnostics.json" not in members, set(members)
        reason = documents(members)["manifest.json"]["members"]["diagnostics.json"]["reason"]
        assert reason.startswith("daemon not answering: timed out") and "state may be locked" in reason, reason


def check_real_timeout(live, dead):
    """The 5-second wait that is used, with a hung Daemon: one request is
    sent, and the bundle follows soon after it times out."""
    assert scope["DIAGNOSE_TIMEOUT"] == 5.0, scope["DIAGNOSE_TIMEOUT"]
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = full_instance(Path(directory), live, dead)
        hung = HungDaemon(box.root / "daemon.sock")
        try:
            bundle, _, elapsed, _ = run_diagnose(box)
        finally:
            hung.close()
        assert 4.5 <= elapsed < 15, elapsed
        manifest = documents(open_bundle(bundle))["manifest.json"]
        assert [item["result"] for item in manifest["requests"]] == ["timed out", "not sent", "not sent"], manifest["requests"]
        assert 4500 <= manifest["requests"][0]["ms"] < 15000, manifest["requests"][0]


def check_older_daemon(live, dead):
    """A Daemon without diagnostics-v1 is not asked for /api/diagnostics."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = full_instance(Path(directory), live, dead)
        daemon = FakeDaemon(box.root / "daemon.sock", daemon_answers(box, features=["session", "sse", "release-admission"]))
        try:
            bundle, _, _, _ = run_diagnose(box)
        finally:
            daemon.close()
        assert [path for _, path in daemon.seen] == ["/ipc", "/ipc/update/admission"], daemon.seen
        manifest = documents(open_bundle(bundle))["manifest.json"]
        assert "diagnostics-v1" in manifest["members"]["diagnostics.json"]["reason"], manifest["members"]


def check_daemon_without_event_counts(live, dead):
    """A Daemon from before native-event-counts-v1, which a new launcher meets
    until the Daemon is restarted, answers without nativeEvents: the bundle is
    made all the same, with its Providers as pseudonyms."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = full_instance(Path(directory), live, dead)
        answers = daemon_answers(box)
        del answers["/api/diagnostics"]["nativeEvents"]
        daemon = FakeDaemon(box.root / "daemon.sock", answers)
        try:
            bundle, _, _, _ = run_diagnose(box)
        finally:
            daemon.close()
        manifest = documents(open_bundle(bundle))["manifest.json"]
        assert manifest["members"]["diagnostics.json"]["included"], manifest["members"]["diagnostics.json"]
        diagnostics = documents(open_bundle(bundle))["diagnostics.json"]
        assert "nativeEvents" not in diagnostics, diagnostics["nativeEvents"]
        assert all(re.fullmatch(r"provider-\d+", provider["id"]) for provider in diagnostics["providers"]), diagnostics["providers"]


def check_provider_named_like_a_word(live, dead):
    """A Provider ID can be a word of the event type names, such as session.
    In the Native event counts each provider field becomes its pseudonym and
    the type names keep their words; elsewhere the ID is replaced as text, as
    it always was."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = full_instance(Path(directory), live, dead)
        answers = daemon_answers(box)
        diagnostics = answers["/api/diagnostics"]
        diagnostics["providers"].append({**diagnostics["providers"][0], "id": "session"})
        word = {"type": "session.created", "handling": "handled", "count": 1, "first": 1796901700000, "last": 1796901700000}
        diagnostics["nativeEvents"]["providers"].append(
            {"provider": "session", "total": 2, "untyped": 0, "overflow": 0, "unparsable": 1, "types": [word]},
        )
        daemon = FakeDaemon(box.root / "daemon.sock", answers)
        try:
            bundle, _, _, _ = run_diagnose(box)
        finally:
            daemon.close()
        shared = documents(open_bundle(bundle))["diagnostics.json"]
        alias = shared["providers"][-1]["id"]
        assert re.fullmatch(r"provider-\d+", alias), shared["providers"]
        named = shared["nativeEvents"]["providers"][-1]
        assert named == {"provider": alias, "total": 2, "untyped": 0, "overflow": 0, "unparsable": 1, "types": [word]}, named
        # Another Provider's names keep the word as well.
        assert [t["type"] for t in shared["nativeEvents"]["providers"][0]["types"]] == ["session.text.delta", "question.asked"], shared["nativeEvents"]


def check_version_and_no_collector(live, dead):
    """The tool version comes from the manifest a release archive keeps in
    app/ beside scripts/, and only a valid label from a plain file counts.
    With no collector address the export reads "not configured"."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        base = Path(directory)
        box = full_instance(base / "instance", live, dead)
        answers = daemon_answers(box)
        answers["/api/diagnostics"]["telemetry"].update(enabled=False, endpoint="", headers=[])
        archive = base / "ez-code-v0.8.0-linux-amd64"
        (archive / "app").mkdir(parents=True)
        (base / "elsewhere.json").write_text(json.dumps({"version": "0.8.0"}))
        manifest = archive / "app/manifest.json"
        daemon = FakeDaemon(box.root / "daemon.sock", answers)
        try:
            for case, expected in (("0.8.0", "0.8.0"), ("../escape", "development"), ("link", "development"), ("missing", "development")):
                manifest.unlink(missing_ok=True)
                if case == "link":
                    manifest.symlink_to(base / "elsewhere.json")
                elif case != "missing":
                    manifest.write_text(json.dumps({"version": case, "format": 2}))
                with patch.dict(scope, repo=archive):
                    bundle, _, _, _ = run_diagnose(box, output=base / f"out-{len(case)}-{case.strip('./')}")
                docs = documents(open_bundle(bundle))
                assert docs["manifest.json"]["toolVersion"] == expected, (case, docs["manifest.json"]["toolVersion"])
                telemetry = docs["diagnostics.json"]["telemetry"]
                assert telemetry["endpoint"] == "not configured" and telemetry["headers"] == 0, telemetry
        finally:
            daemon.close()


def check_event_selection():
    """Only event lines, only their allowed keys, the last 500 of the logs
    read as daemon.log.1, daemon.log, gateway.log.1, gateway.log, also when
    every line crosses a chunk boundary."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = Instance(Path(directory))
        detail = box.secret("DETAIL")

        def numbered(n, role):
            return logged("provider.restart", f"seq {n}", role=role, level="INFO", provider=TEAM, detail=detail)

        older = []
        for n in range(300):
            older += [numbered(n, "daemon"), f"plain text {n}", json.dumps({"time": LOGGED_AT, "msg": f"noise {n}", "role": "daemon"})]
        box.write("daemon.log.1", "\n".join(older) + "\n")
        current = []
        for n in range(300, 500):
            current.append(numbered(n, "daemon"))
            if n == 400:
                # Longer than any event line: passed over, not cut up.
                current.append(logged("provider.restart", "OVERLONG " + "x" * 70_000))
        box.write("daemon.log", "\r\n".join(current) + "\r\n")
        box.write("gateway.log.1", "\n".join(numbered(n, "gateway") for n in range(500, 550)) + "\n")
        box.write("gateway.log", "\n".join(numbered(n, "gateway") for n in range(550, 580)))
        expected = [f"seq {n}" for n in range(80, 580)]
        for case, patched in (("default", {}), ("small chunks", {"LOG_CHUNK": 7, "LOG_LINE_LIMIT": 300})):
            with patch.dict(scope, patched):
                bundle, _, _, _ = run_diagnose(box, output=box.base / case.replace(" ", "-"))
            docs = documents(open_bundle(bundle))
            events = docs["events.jsonl"]
            assert [event["msg"] for event in events] == expected, (case, [event["msg"] for event in events][:3], len(events))
            assert all(set(event) == {"time", "level", "msg", "role", "event", "provider"} for event in events), (case, events[0])
            # The events share one time, so the Daemon's come first.
            assert {event["role"] for event in events[:420]} == {"daemon"} and {event["role"] for event in events[420:]} == {"gateway"}
            # "events" counts what the file gave to the merge, "kept" what is in the bundle.
            assert docs["manifest.json"]["logs"] == {
                "daemon.log.1": "events: 300 (220 kept)", "daemon.log": "events: 200 (200 kept)",
                "gateway.log.1": "events: 50 (50 kept)", "gateway.log": "events: 30 (30 kept)",
            }, (case, docs["manifest.json"]["logs"])  # fmt: skip
            assert not found([detail, TEAM, "noise", "plain text", "OVERLONG"], bundle_texts(open_bundle(bundle))), case
        # With one time for all events the Gateway's 600 win the tie, and each role's
        # own order stays. The Daemon logs are still read, up to their own limit.
        box.write("gateway.log", "\n".join(numbered(n, "gateway") for n in range(1000, 1600)) + "\n")
        bundle, _, _, opened = run_diagnose(box, output=box.base / "full")
        docs = documents(open_bundle(bundle))
        assert [event["msg"] for event in docs["events.jsonl"]] == [f"seq {n}" for n in range(1100, 1600)]
        assert {"daemon.log", "daemon.log.1", "gateway.log"} <= opened and "gateway.log.1" not in opened, opened
        assert docs["manifest.json"]["logs"] == {
            "daemon.log.1": "events: 300 (0 kept)", "daemon.log": "events: 200 (0 kept)",
            "gateway.log.1": "not read: gateway.log already gave the 500 events taken for the gateway",
            "gateway.log": "events: 500 (500 kept)",
        }, docs["manifest.json"]["logs"]  # fmt: skip


def stamped(seconds, msg, role):
    """An event line at a number of seconds after the start of the day."""
    moment = datetime.datetime(2026, 12, 10, tzinfo=datetime.timezone.utc) + datetime.timedelta(seconds=seconds)
    return logged("provider.restart", msg, role=role, level="INFO", time=moment.isoformat().replace("+00:00", "Z"))


def check_event_merge():
    """The newest 500 events of both roles by event time, the oldest first:
    a Gateway with 500 events does not push the Daemon's out."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = Instance(Path(directory))
        limit = scope["EVENT_LIMIT"]

        def write(role, name, seconds):
            box.write(name, "\n".join(stamped(second, f"{role} {second}", role) for second in seconds) + "\n")

        # The Gateway's last 500 events are the even seconds 1000..1998. The Daemon
        # has events before them (daemon.log.1, the start of daemon.log) and
        # between and after them (the rest of daemon.log), at odd seconds.
        gateway = list(range(1000, 2000, 2))
        daemon_old = list(range(1, 100, 2))
        daemon_new = list(range(501, 2100, 16))
        write("gateway", "gateway.log", gateway)
        write("gateway", "gateway.log.1", range(0, 20, 2))  # Not opened: gateway.log gave 500.
        write("daemon", "daemon.log.1", daemon_old)
        write("daemon", "daemon.log", daemon_new)
        everything = [(second, f"gateway {second}") for second in gateway]
        everything += [(second, f"daemon {second}") for second in daemon_old + daemon_new]
        assert len(everything) >= limit + 100
        expected = [message for _, message in sorted(everything)][-limit:]
        bundle, _, _, opened = run_diagnose(box, output=box.base / "merged")
        docs = documents(open_bundle(bundle))
        events = docs["events.jsonl"]
        assert [event["msg"] for event in events] == expected, [event["msg"] for event in events][:5]
        assert len(events) == limit
        assert {"daemon.log", "daemon.log.1", "gateway.log"} <= opened and "gateway.log.1" not in opened, opened
        assert f"daemon {daemon_new[-1]}" in expected and "daemon 1" not in expected, "the cut is not where the test means it"
        assert any(event["role"] == "daemon" for event in events) and any(event["role"] == "gateway" for event in events)
        kept_old = sum(f"daemon {second}" in expected for second in daemon_old)
        kept_new = sum(f"daemon {second}" in expected for second in daemon_new)
        assert docs["manifest.json"]["logs"] == {
            "daemon.log.1": f"events: {len(daemon_old)} ({kept_old} kept)",
            "daemon.log": f"events: {len(daemon_new)} ({kept_new} kept)",
            "gateway.log.1": "not read: gateway.log already gave the 500 events taken for the gateway",
            "gateway.log": f"events: 500 ({limit - kept_old - kept_new} kept)",
        }, docs["manifest.json"]["logs"]  # fmt: skip


def check_event_times():
    """An event whose time is missing or does not parse takes the time of the
    event before it in its role, or of the first later one, and never moves
    against its role's neighbours; a role with no usable time sorts first."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = Instance(Path(directory))

        def written(case, daemon, gateway):
            box.write("daemon.log", "\n".join(daemon) + "\n")
            box.write("gateway.log", "\n".join(gateway) + "\n")
            bundle, _, _, _ = run_diagnose(box, output=box.base / case)
            return [event["msg"] for event in documents(open_bundle(bundle))["events.jsonl"]]

        def bad(msg, role, value):
            return logged("provider.restart", msg, role=role, level="INFO", time=value)

        daemon = [bad("dA", "daemon", "yesterday"), stamped(10, "dB", "daemon"), bad("dC", "daemon", 12345), bad("dD", "daemon", "2026-13-40T00:00:00Z"), stamped(30, "dE", "daemon")]
        gateway = [stamped(20, "g1", "gateway"), bad("g2", "gateway", ""), stamped(40, "g3", "gateway")]
        # dA takes the first later time (10), dC and dD the one before; g2 is at 20.
        # On equal times the Daemon's event comes first.
        assert written("mixed", daemon, gateway) == ["dA", "dB", "dC", "dD", "g1", "g2", "dE", "g3"]
        # Times that go back inside a role are not sorted: the role's order stays.
        daemon = [stamped(50, "d1", "daemon"), stamped(5, "d2", "daemon")]
        assert written("backwards", daemon, [stamped(30, "g1", "gateway")]) == ["d1", "d2", "g1"]
        gateway = [bad("g1", "gateway", "x"), bad("g2", "gateway", "y")]
        assert written("untimed", [stamped(10, "d1", "daemon")], gateway) == ["g1", "g2", "d1"]


def check_links():
    """A link in place of a file diagnose reads is not followed, and a FIFO
    is not waited on. Each link leads to a file of the same kind outside the
    list, so following it would bring that file's sentinel into the bundle."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = Instance(Path(directory))
        elsewhere = box.write("profiles/x/state.log", logged("provider.ended", box.secret("LINKED-LOG"), provider=ACCOUNT) + "\n")
        (box.root / "daemon.log").symlink_to(elsewhere)
        record = box.write("profiles/x/supervisor.json", json.dumps({"updated": 1.0, "roles": {"daemon": box.secret("LINKED-RECORD")}}))
        (box.root / "supervisor.json").symlink_to(record)
        crash = box.write("profiles/x/crash.log", f"2026-12-10T10:00:00Z pid 1: handler panic: {box.secret('LINKED-CRASH')}\n")
        (box.root / "daemon-crash.log").symlink_to(crash)
        os.mkfifo(box.root / "gateway.log")
        box.write("gateway.log.1", logged("gateway.crashed", "이전 Gateway가 비정상 종료됐습니다.", role="gateway") + "\n")
        sources = source_texts(box)
        bundle, lines, elapsed, _ = run_diagnose(box)
        assert elapsed < 5, elapsed
        members = open_bundle(bundle)
        needles = [needle for needle in box.sentinels]
        assert found(needles, sources) == sorted(needles), found(needles, sources)
        assert not found(needles + [ACCOUNT], bundle_texts(members)), found(needles + [ACCOUNT], bundle_texts(members))
        docs = documents(members)
        logs = docs["manifest.json"]["logs"]
        assert logs["daemon.log"] == "a symbolic link" and logs["gateway.log"] == "not a regular file" and logs["gateway.log.1"] == "events: 1 (1 kept)", logs
        assert docs["manifest.json"]["members"]["supervisor.json"] == {"included": False, "reason": "supervisor.json is a symbolic link"}
        assert "supervisor.json left out: supervisor.json is a symbolic link" in lines, lines
        assert docs["crashes.json"] == [], docs["crashes.json"]


def check_scrub():
    """One pass, the longest ID first: a replacement is never replaced again,
    even where an ID reads like a pseudonym. Keys are replaced as values are."""
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        box = Instance(Path(directory))
        names = scope["Pseudonyms"]()
        for value in ("team-acme-prod", "provider-1", "", None, 7):
            names.add(value)
        names.add_session("provider-1-old~ses_x")
        names.add_session("no-session-key")
        assert names.names == {"team-acme-prod": "provider-1", "provider-1": "provider-2", "provider-1-old": "provider-3"}, names.names
        with instance_scope(box):
            scrub = scope["Scrub"](names)
        text = f"team-acme-prod provider-1 provider-1-old provider-1~ses_a {box.root}/daemon.log {box.home}/x"
        assert scrub(text) == "provider-1 provider-2 provider-3 provider-2~ses_a <root>/daemon.log ~/x", scrub(text)
        assert scrub({"team-acme-prod": ["provider-1-old", 3, None, True]}) == {"provider-1": ["provider-3", 3, None, True]}
        # The Native event counts go by their structure: a Provider named like
        # one of their fields or words leaves those as they are, and a field
        # they do not have is replaced as text.
        words = scope["Pseudonyms"]()
        words.add("count")
        with instance_scope(box):
            scrub = scope["Scrub"](words)
        counts = {"since": 1, "providers": [{"provider": "count", "total": 2, "types": [{"type": "count.updated", "handling": "handled", "count": 2}]}]}
        assert scrub.native_events(counts) == {"since": 1, "providers": [{"provider": "provider-1", "total": 2, "types": [{"type": "count.updated", "handling": "handled", "count": 2}]}]}
        assert scrub.native_events({"providers": [{"provider": "count", "note": f"count {box.root}"}]}) == {"providers": [{"provider": "provider-1", "note": "provider-1 <root>"}]}
        assert scrub({"count": "count.updated"}) == {"provider-1": "provider-1.updated"}


def check_output_locations():
    with tempfile.TemporaryDirectory(prefix="ez-diagnose-") as directory:
        base = Path(directory)
        # An existing directory is used as it is: not loosened, not tightened.
        box = Instance(base / "a")
        (box.root / "diagnostics").mkdir(mode=0o750)
        os.chmod(box.root / "diagnostics", 0o750)
        bundle, _, _, _ = run_diagnose(box)
        assert bundle.parent == box.root / "diagnostics" and mode(bundle.parent) == 0o750 and mode(bundle) == 0o600

        # --output: created owner-only when missing, used as it is when not.
        box = Instance(base / "b")
        elsewhere = base / "elsewhere"
        bundle, _, _, _ = run_diagnose(box, output=elsewhere)
        assert bundle.parent == elsewhere and mode(elsewhere) == 0o700 and mode(bundle) == 0o600, oct(mode(elsewhere))
        assert not (box.root / "diagnostics").exists(), "the default directory was made beside --output"
        shared = base / "shared"
        shared.mkdir()
        os.chmod(shared, 0o755)
        bundle, _, _, _ = run_diagnose(box, output=shared)
        assert bundle.parent == shared and mode(shared) == 0o755

        # A symbolic link is refused, as --output and in the default place.
        target = base / "target"
        target.mkdir()
        (base / "link").symlink_to(target, target_is_directory=True)
        box = Instance(base / "c")
        (box.root / "diagnostics").symlink_to(target, target_is_directory=True)
        for output in (base / "link", None):
            try:
                run_diagnose(box, output=output)
            except RuntimeError as error:
                assert "symbolic link" in str(error), error
            else:
                raise AssertionError(f"a bundle was written through the link {output}")
        assert list(target.iterdir()) == [], list(target.iterdir())

        # Two bundles in one second: the second waits for a name of its own.
        class Clock:
            monotonic = staticmethod(time.monotonic)
            gmtime = staticmethod(time.gmtime)
            strftime = staticmethod(time.strftime)

            def __init__(self, moment):
                self.moment, self.slept = moment, 0

            def time(self):
                return self.moment + self.slept

            def sleep(self, _):
                self.slept += 1

        clock = Clock(1796912499)
        with patch.dict(scope, time=clock):
            first, _, _, _ = run_diagnose(box, output=base / "twice")
            second, _, _, _ = run_diagnose(box, output=base / "twice")
        assert first.name == "ez-code-diagnostics-20261210T142139Z.tar.gz" and second.name == "ez-code-diagnostics-20261210T142140Z.tar.gz", (first, second)
        assert first.exists() and clock.slept == 1
        assert documents(open_bundle(second))["manifest.json"]["createdAt"] == "2026-12-10T14:21:40Z"

        # The command itself: the path is the last line, and the control lock
        # is neither taken nor created.
        box = Instance(base / "d")
        box.write("daemon.log", "")
        out = base / "command"
        with patch.object(sys, "argv", ["dev", "diagnose", "--output", os.fspath(out)]):
            bundle, lines, _, _ = run_diagnose(box, output=out, call=lambda: scope["main"]())
        assert bundle.parent == out and bundle.exists() and not (box.root / "control.lock").exists(), lines

        # No instance: nothing is created.
        missing = Instance(base / "e")
        missing.root.rmdir()
        with instance_scope(missing), patch.object(sys, "argv", ["dev", "diagnose"]), contextlib.redirect_stderr(io.StringIO()):
            try:
                scope["main"]()
            except SystemExit as error:
                assert error.code == 1, error.code
            else:
                raise AssertionError("diagnose ran without an instance")
        assert not missing.root.exists()

        # An empty root: nothing to report, and nothing is created in it, so
        # that release install can still use it.
        empty = Instance(base / "f")
        with instance_scope(empty), patch.object(sys, "argv", ["dev", "diagnose"]), contextlib.redirect_stderr(io.StringIO()):
            try:
                scope["main"]()
            except SystemExit as error:
                assert error.code == 1, error.code
            else:
                raise AssertionError("diagnose ran on an empty root")
        assert list(empty.root.iterdir()) == [], list(empty.root.iterdir())


live = subprocess.Popen(["sleep", "120"])
ended = subprocess.Popen(["true"])
ended.wait()
try:
    check_full_bundle(live, ended.pid)
    check_without_daemon(live, ended.pid)
    check_hung_daemon(live, ended.pid)
    check_older_daemon(live, ended.pid)
    check_daemon_without_event_counts(live, ended.pid)
    check_provider_named_like_a_word(live, ended.pid)
    check_version_and_no_collector(live, ended.pid)
    check_event_selection()
    check_event_merge()
    check_event_times()
    check_links()
    check_scrub()
    check_output_locations()
    check_real_timeout(live, ended.pid)
finally:
    live.kill()
    live.wait()

print("Diagnose checks passed.")
