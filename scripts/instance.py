import fcntl
import functools
import http.client
import subprocess
from http.cookies import SimpleCookie
import json
import os
import signal
import socket
import time
from pathlib import Path

DEFAULT = (Path.home() / ".local/share/ez-code-dev").resolve()
ROOT = Path(os.environ.get("EZ_CODE_INSTANCE_ROOT") or DEFAULT)
if not ROOT.is_absolute():
    raise ValueError("EZ_CODE_INSTANCE_ROOT must be absolute")
ROOT = ROOT.resolve()
ISOLATED = ROOT != DEFAULT


class DaemonConnection(http.client.HTTPConnection):
    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX)
        self.sock.settimeout(self.timeout)
        self.sock.connect(os.fspath(ROOT / "daemon.sock"))


def daemon_request(path, body=None, *, method=None, timeout=25):
    connection = DaemonConnection("daemon", timeout=timeout)
    try:
        if body is None:
            connection.request(method or "GET", path)
        else:
            connection.request(
                method or "POST",
                path,
                json.dumps(body),
                {"Content-Type": "application/json"},
            )
        with connection.getresponse() as response:
            return response.status, response.read()
    finally:
        connection.close()


def daemon_json(path, body=None, **options):
    status, data = daemon_request(path, body, **options)
    if not 200 <= status < 300:
        raise RuntimeError(f"{path} returned HTTP {status}: {data.decode().strip()}")
    return json.loads(data) if data else None


def wait_update_ready(timeout=60, message="The Daemon never became ready for an update"):
    """Wait until the Daemon reports that an update could start.

    When it never does, say what held it back: the blockers it names and each
    Provider's state with the reason it gives, which ends with the last line
    of the Provider's own log. (A Provider whose first start fails is not
    started again by itself, so the reason is all there is to go by.)
    """
    try:
        return wait_until(lambda: daemon_json("/ipc/update-readiness")["ready"], timeout=timeout)
    except AssertionError:
        report = daemon_json("/ipc/update-readiness")
        providers = [(p["id"], p.get("lifecycle"), p.get("error", "")) for p in daemon_json("/api/state")["providers"]]
        raise AssertionError(f"{message} after {timeout}s: {report}; providers: {providers}") from None


def accepted(body):
    """A registration by a test that owns the folder: its OpenCode config is accepted.

    The answer is sent only to a Daemon that asks for it (project-trust-v1);
    an earlier one refuses a field it does not know.
    """
    if "project-trust-v1" in daemon_json("/ipc")["features"]:
        return {**body, "trust": True}
    return body


def wait_until(check, *, timeout=18, message="Expected observation did not arrive"):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        result = check()
        if result:
            return result
        time.sleep(0.12)
    raise AssertionError(message)


# Event names of servers older than the pinned OpenCode releases. No pinned
# schema declares them; a pinned binary that sent one would mean the schema
# summaries under internal/ade/testdata are not the whole of what it sends.
RETIRED_EVENTS = frozenset({
    "session.updated", "session.error", "message.updated", "message.part.updated",
    "session.tool.started", "session.tool.updated", "session.tool.completed", "session.tool.error",
})
SCHEMA_SUMMARIES = Path(__file__).resolve().parents[1] / "internal/ade/testdata"


def check_native_event_types(label):
    """Read what each running Provider sent since the Daemon started.

    Needs the test model control (the samples with their content are kept
    only then). Fails on a retired event name and prints, without failing,
    any other type its pinned schema summary does not declare. The Daemon's
    own counts (GET /api/diagnostics, nativeEvents) are read after the
    samples and must have counted every sampled event of each type; the
    types they call unknown are printed. Returns {provider: {type: count}}.
    """
    seen = {}
    for provider in daemon_json("/api/state")["providers"]:
        if provider.get("lifecycle") != "running":
            continue
        query = "/ipc/test-model/native-event-samples?provider=" + provider["id"]
        types = {name: item["count"] for name, item in (daemon_json(query)["types"] or {}).items()}
        seen[provider["id"]] = types
        retired = sorted(set(types) & RETIRED_EVENTS)
        assert not retired, f"{label}: {provider['id']} ({provider['version']}) sent retired events {retired}"
        summary = SCHEMA_SUMMARIES / f"native-schema-v{provider['version']}.json"
        extra = sorted(set(types) - set(json.loads(summary.read_text())["events"])) if summary.exists() else ["(no summary)"]
        native = daemon_json("/api/diagnostics")["nativeEvents"]
        (counts,) = [row for row in native["providers"] if row["provider"] == provider["id"]]
        counted = {item["type"]: item for item in counts["types"]}
        behind = sorted(name for name, count in types.items() if counted.get(name, {}).get("count", 0) < count)
        assert not behind, f"{label}: {provider['id']} ({provider['version']}) counted fewer events than were sampled of {behind}"
        unknown = sorted(name for name, item in counted.items() if item["handling"] == "unknown")
        print(
            f"{label}: {provider['id']} ({provider['version']}) sent {sum(types.values())} events of {len(types)} types, "
            f"none retired; outside its schema summary: {', '.join(extra) or 'none'}; "
            f"the Daemon counted {counts['total']} ({counts['untyped']} untyped, {counts['unparsable']} unparsable) "
            f"and knows every type but: {', '.join(unknown) or 'none'}",
            flush=True,
        )
    return seen


def demo_project():
    """The Project of test-workspaces/demo, registered on first use.

    A fresh root lists no Project; setup-dev-providers.py creates this Git
    folder (where a test-model Daemon starts Native) and a suite that needs
    some Project registers it here.
    """
    directory = (ROOT / "test-workspaces/demo").resolve()
    for project in daemon_json("/api/state")["projects"]:
        if any(Path(w["directory"]).resolve() == directory for w in project["workspaces"]):
            return project
    # With the answer about its OpenCode config: a suite's Provider may read it.
    return daemon_json("/api/projects", accepted({"directory": str(directory)}))


def registry_row(row):
    """A row of providers.json with lower-case keys ("id", "version").

    setup-dev-providers.py writes lower-case keys; a Daemon that saved the
    registry since wrote its own ("ID", "Version"). The Daemon reads either.
    """
    return {"id" if key == "ID" else key[:1].lower() + key[1:]: value for key, value in row.items()}


def registered_providers():
    """The Providers this instance registered (providers.json), oldest version first.

    Suites compare /api/state with this rather than with a fixed list, so a
    preset with more pinned versions is checked on every one of them.
    """
    rows = [registry_row(row) for row in json.loads((ROOT / "providers.json").read_text())]
    return sorted(rows, key=lambda row: tuple(int(part) for part in row["version"].split(".")))


def supervisor_report(after=0.0):
    """supervisor.json once the supervisor has written it after `after`."""

    def fresh():
        try:
            report = json.loads((ROOT / "supervisor.json").read_text())
        except (OSError, ValueError):
            return None
        return report if report["updated"] > after else None

    return wait_until(fresh, timeout=30, message="The supervisor did not report")


def supervisor_rounds():
    """supervisor.json after the supervisor has looked twice from now."""
    return supervisor_report(supervisor_report(time.time())["updated"])


def identities():
    ipc = daemon_json("/ipc")
    return (
        ipc["pid"],
        ipc["epoch"],
        [
            (p["id"], p["pid"], p["epoch"])
            for p in daemon_json("/api/state")["providers"]
        ],
    )


def kill_gateway():
    if not ISOLATED:
        raise RuntimeError("Requires a private test instance")
    item = json.loads((ROOT / "gateway.pid").read_text())
    pid = item["pid"]
    process = Path("/proc") / str(pid)
    assert process.joinpath("cmdline").read_bytes().split(b"\0")[:2] == [
        os.fsencode(ROOT / "build/ez-code"),
        b"gateway",
    ]
    assert (
        process.joinpath("stat").read_text().rsplit(")", 1)[1].split()[19]
        == item["start"]
    )
    os.kill(pid, signal.SIGKILL)


def gateway():
    access = json.loads((ROOT / "access.json").read_text())
    assert not access.get("Public"), "Smoke requires a loopback-only Gateway"
    return http.client.HTTPConnection("127.0.0.1", access["Local"], timeout=10)


@functools.lru_cache(maxsize=1)
def gateway_cookie():
    if not ISOLATED:
        raise RuntimeError("Requires a private test instance")
    # Multiple monitors may pair while a new test Gateway is coming online.
    # Keep code issue and exchange together across fixture processes.
    with (ROOT / "test-pair.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        code = subprocess.check_output([Path(__file__).with_name("dev"), "pair"], text=True).strip()
        connection = gateway()
        try:
            origin = f"http://127.0.0.1:{connection.port}"
            connection.request(
                "POST", "/auth/pair", json.dumps({"code": code}),
                {"Content-Type": "application/json", "Origin": origin},
            )
            with connection.getresponse() as response:
                if response.status != 204:
                    raise RuntimeError("Isolated browser pairing failed")
                cookies = SimpleCookie()
                cookies.load(response.getheader("Set-Cookie", ""))
                return "ez_session=" + cookies["ez_session"].value
        finally:
            connection.close()


def gateway_json(path):
    conn = gateway()
    try:
        conn.request("GET", path, headers={"Cookie": gateway_cookie()})
        response = conn.getresponse()
        assert response.status == 200, (path, response.status)
        return json.loads(response.read())
    finally:
        conn.close()
