"""Build and switch local ez-code releases without changing Native profiles."""

import contextlib
import fcntl
import hashlib
import http.client
import json
import os
import platform
import re
import secrets
import shutil
import signal
import sqlite3
import stat
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from provider_registry import PRESETS, RELEASES, selected_versions
from instance import ISOLATED, daemon_json, daemon_request

SELECTED = object()
PROVIDER_VERSIONS = selected_versions("dual-v2")
# A control program verifies the release each role runs from, and after an
# update or a rollback that release can be newer than the control program
# (the supervisor unit runs its own copy of these scripts). "runtimes" in a
# manifest therefore stays one of the lists published control programs accept;
# "pins" names what the release itself pins.
LEGACY_RUNTIMES = (
    list(PROVIDER_VERSIONS.values()),
    ["1.19.6", *PROVIDER_VERSIONS.values()],
)
PIN = re.compile(r"\d+\.\d+\.\d+")
VERSION = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]{0,63}\Z")
DIGEST = re.compile(r"[0-9a-f]{64}\Z")
JOURNAL = "release-transaction.json"


def require(test, message):
    if not test:
        raise RuntimeError(message)


def safe_version(value):
    require(
        isinstance(value, str) and VERSION.fullmatch(value), "Invalid release version"
    )
    return value


def read(path):
    with path.open() as file:
        return json.load(file)


def sync_directory(path):
    fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def sync_tree(path):
    """Flush every file and directory below path, so that a rename of path
    never becomes durable ahead of what it holds."""
    for directory, _, files in os.walk(path, topdown=False):
        for name in files:
            file = os.path.join(directory, name)
            if os.path.islink(file):
                continue
            fd = os.open(file, os.O_RDONLY | os.O_NOFOLLOW)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)
        sync_directory(directory)


def atomic_text(path, text, mode=None):
    fd, name = tempfile.mkstemp(prefix=".release-", dir=path.parent)
    temporary = Path(name)
    try:
        with os.fdopen(fd, "w") as file:
            file.write(text)
            file.flush()
            if mode is not None:
                os.fchmod(file.fileno(), mode)
            os.fsync(file.fileno())
        temporary.replace(path)
        sync_directory(path.parent)
    finally:
        temporary.unlink(missing_ok=True)


def atomic_json(path, value):
    atomic_text(path, json.dumps(value, indent=2, sort_keys=True) + "\n")


def durable_directory(path):
    """Create a directory whose name survives a power loss as its files do."""
    if not path.is_dir():
        path.mkdir(exist_ok=True)
        sync_directory(path.parent)
    return path


class Interrupted(BaseException):
    """SIGTERM or SIGHUP arrived while a release command was running."""

    def __init__(self, number):
        super().__init__(signal.Signals(number).name)
        self.number = number


# A switch that is told to end must put the previous release back first, and
# the recovery it then runs must not be ended by a second signal. While
# `shielded` is active a signal is only noted and takes effect afterwards.
# The signals are caught, never blocked or ignored: a Daemon or Gateway
# started from here would inherit a blocked or ignored SIGTERM and could no
# longer be stopped.
# How long a started Daemon is given to bring its Providers up, and how long
# one that was just started is given to answer at all.
READY_WAIT = 65
ANSWER_WAIT = 20
# How long a role that was told to end is given. The Daemon ends its Providers
# one after another, up to 3 s each, and writes its registry last; on a host
# with a busy disk that has taken 13 s.
STOP_WAIT = 60
# A Provider the Daemon starts again by itself, after a start that failed or
# an unexpected end, shows as "restarting" until an attempt works or the
# Daemon gives up on it. Its attempts follow each other 1 to 16 s apart, and
# one can take over a minute, so while a Provider is restarting the wait goes
# on, READY_WAIT past the last time it was seen so, but no longer in all than
# the ten minutes within which the Daemon gives up. RETRY_LOOK is how often
# the Providers are looked at meanwhile.
RETRY_WAIT = 600
RETRY_LOOK = 2

_shield = 0
_noted = []
_ending = False


def _signalled(number, _frame):
    global _ending
    if number == signal.SIGHUP:
        # The terminal is gone, and a message written to it would fail and
        # end the recovery part-way.
        quiet = os.open(os.devnull, os.O_WRONLY)
        os.dup2(quiet, 1)
        os.dup2(quiet, 2)
        os.close(quiet)
    if _shield:
        _noted.append(number)
        return
    if _ending:
        # The command is already ending for an earlier signal. A second one
        # (a closed terminal sends SIGHUP, then SIGTERM) would otherwise
        # arrive in the handler that is about to start the recovery.
        return
    _ending = True
    if number == signal.SIGINT:
        raise KeyboardInterrupt
    raise Interrupted(number)


def catch_signals():
    for number in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(number, _signalled)


@contextlib.contextmanager
def shielded():
    global _shield, _ending
    _shield += 1
    try:
        yield
    except BaseException:
        # The failure is what the caller must see; a signal noted meanwhile
        # asked for nothing more than the end this already is.
        _shield -= 1
        if not _shield:
            _noted.clear()
        raise
    _shield -= 1
    if not _shield and _noted:
        number = _noted[0]
        _noted.clear()
        if _ending:
            return
        _ending = True
        if number == signal.SIGINT:
            raise KeyboardInterrupt
        raise Interrupted(number)


def role_selection(root, role):
    path = root / f"release-{role}.json"
    if not path.exists():
        return {"current": None, "previous": None}
    selection = read(path)
    for field in ("current", "previous"):
        if selection.get(field) is not None:
            safe_version(selection[field])
    return selection


def valid_role_executable(root, fallback, actual):
    if actual == fallback:
        return True
    return (
        len(actual.parts) == len(root.parts) + 3
        and actual.parent.parent == root / "releases"
        and VERSION.fullmatch(actual.parent.name)
        and actual.name == "ez-code"
    )


def digest(path):
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()


def regular(path):
    return stat.S_ISREG(path.lstat().st_mode)


def payload_files(directory):
    require(
        directory.is_dir() and not directory.is_symlink(), "Invalid release directory"
    )
    frontend = directory / "web"
    require(frontend.is_dir() and not frontend.is_symlink(), "Missing frontend")
    files = {"ez-code": directory / "ez-code"}
    require(
        set(p.name for p in directory.iterdir()) <= {"ez-code", "web", "manifest.json"},
        "Unexpected release content",
    )
    for path in frontend.rglob("*"):
        require(not path.is_symlink(), "Release contains a symbolic link")
        if not path.is_dir():
            files[path.relative_to(directory).as_posix()] = path
    require("web/index.html" in files, "Missing frontend index")
    require(
        all(regular(path) for path in files.values()),
        "Release payload must contain regular files",
    )
    require(os.access(files["ez-code"], os.X_OK), "Release binary is not executable")
    return files


def contract(binary):
    info = json.loads(subprocess.check_output([binary, "ipc-contract"], timeout=8))
    require(
        type(info.get("version")) is int and info["version"] > 0,
        "Invalid IPC protocol version",
    )
    for key in ("provides", "requires"):
        values = info.get(key)
        require(
            isinstance(values, list)
            and all(isinstance(value, str) and value for value in values),
            "Invalid IPC feature list",
        )
        require(len(values) == len(set(values)), "Duplicate IPC feature")
    return info


def verify(directory):
    files = payload_files(directory)
    manifest_path = directory / "manifest.json"
    require(regular(manifest_path), "Release manifest must be a regular file")
    manifest = read(manifest_path)
    safe_version(manifest.get("version"))
    require(
        manifest.get("format") in (1, 2)
        and manifest.get("platform") == [platform.system(), platform.machine()],
        "Incompatible release format or platform",
    )
    for name in ("commit", "tree"):
        require(
            re.fullmatch(r"[0-9a-f]{40,64}", manifest.get(name, "")),
            "Invalid Git origin in release manifest",
        )
    require(manifest.get("runtimes") in LEGACY_RUNTIMES, "Unexpected Native runtime pins")
    pins = manifest.get("pins", manifest["runtimes"])
    require(
        isinstance(pins, list)
        and pins
        and all(isinstance(pin, str) and PIN.fullmatch(pin) for pin in pins)
        and len(set(pins)) == len(pins),
        "Invalid Native runtime pins",
    )
    require(
        manifest.get("files") == {name: digest(path) for name, path in files.items()},
        "Release file checksum mismatch",
    )
    require(
        manifest.get("ipc") == contract(files["ez-code"]),
        "Release IPC contract does not match binary",
    )
    return manifest


def installed(root, version):
    folder = root / "releases" / safe_version(version)
    manifest = verify(folder)
    require(
        manifest["version"] == version, "Release directory and manifest name differ"
    )
    return folder


def wait(check, timeout, message):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        try:
            result = check()
            if result:
                return result
        except (OSError, RuntimeError) as error:
            last = str(error)
        time.sleep(0.2)
    raise RuntimeError(message + (f": {last}" if last else ""))


def write_go_notices(source, web):
    goroot = Path(
        subprocess.check_output(["go", "env", "GOROOT"], cwd=source, text=True).strip()
    )
    modules = subprocess.check_output(
        [
            "go",
            "list",
            "-deps",
            "-f",
            "{{with .Module}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}",
            "./cmd/ez-code",
        ],
        cwd=source,
        text=True,
    ).splitlines()
    with (web / "go-third-party-licenses.txt").open("w", encoding="utf-8") as out:
        out.write("Go standard library\n\n" + (goroot / "LICENSE").read_text() + "\n")
        for module in sorted(set(filter(None, modules))):
            name, version, folder = module.split("|", 2)
            if not version:
                continue
            sources = sorted(
                file
                for file in Path(folder).iterdir()
                if file.is_file()
                and file.name.lower().startswith(
                    ("license", "copying", "notice", "patents")
                )
            )
            require(sources, f"No packaged license found for {name} {version}")
            for file in sources:
                out.write(f"\n{name} {version} — {file.name}\n\n")
                out.write(file.read_text(encoding="utf-8", errors="replace") + "\n")


def checkout_commit(repo, commit, source):
    # Branch cloning omits a detached or otherwise unadvertised local commit
    # when the input repository is shallow. Fetch the verified object itself.
    subprocess.run(["git", "init", "--quiet", "--", source], check=True)
    git = ["git", "-c", "core.hooksPath=/dev/null", "-C", source]
    subprocess.run(
        [
            *git,
            "fetch",
            "--quiet",
            "--depth=1",
            "--no-tags",
            "--no-recurse-submodules",
            "--",
            repo,
            commit,
        ],
        check=True,
    )
    subprocess.run([*git, "checkout", "--quiet", "--detach", commit], check=True)


def build(repo, args):
    version = safe_version(args.version)
    output = Path(args.output).resolve()
    require(
        not output.exists() and not output.is_symlink(), "Choose a new output directory"
    )
    commit = subprocess.check_output(
        [
            "git",
            "-C",
            repo,
            "rev-parse",
            "--verify",
            "--end-of-options",
            f"{args.commit}^{{commit}}",
        ],
        text=True,
    ).strip()
    tree = subprocess.check_output(
        ["git", "-C", repo, "rev-parse", commit + "^{tree}"], text=True
    ).strip()
    with tempfile.TemporaryDirectory(prefix="ez-release-source-") as private:
        private = Path(private)
        source = private / "source"
        checkout_commit(repo, commit, source)
        require(
            subprocess.check_output(["git", "-C", source, "status", "--porcelain"])
            == b"",
            "The isolated source checkout is not clean",
        )
        env = os.environ.copy()
        env.pop("EZ_CODE_RELEASE_HOLD", None)
        with tempfile.TemporaryDirectory(
            prefix=".release-build-", dir=output.parent
        ) as staging:
            artifact = Path(staging) / "artifact"
            artifact.mkdir()
            subprocess.run(
                [
                    "go",
                    "build",
                    "-tags", "sqlite_fts5",
                    "-trimpath",
                    "-buildvcs=true",
                    "-o",
                    artifact / "ez-code",
                    "./cmd/ez-code",
                ],
                cwd=source,
                env=env,
                check=True,
            )
            subprocess.run(
                [
                    "pnpm",
                    "-C",
                    "web",
                    "install",
                    "--frozen-lockfile",
                    "--ignore-scripts",
                    "--store-dir",
                    private / "pnpm-store",
                ],
                cwd=source,
                env=env,
                check=True,
            )
            subprocess.run(
                ["pnpm", "-C", "web", "exec", "tsc", "--noEmit"],
                cwd=source,
                env=env,
                check=True,
            )
            subprocess.run(
                [
                    "pnpm",
                    "-C",
                    "web",
                    "exec",
                    "vite",
                    "build",
                    "--outDir",
                    artifact / "web",
                ],
                cwd=source,
                env=env,
                check=True,
            )
            write_go_notices(source, artifact / "web")
            files = payload_files(artifact)
            source_pins = source / "internal/ade/native_releases.json"
            pins = list(read(source_pins)) if source_pins.is_file() else None
            atomic_json(
                artifact / "manifest.json",
                {
                    "format": 2 if pins is not None else 1,
                    "version": version,
                    "commit": commit,
                    "tree": tree,
                    "platform": [platform.system(), platform.machine()],
                    "runtimes": pins if pins in LEGACY_RUNTIMES else LEGACY_RUNTIMES[0],
                    **({"pins": pins} if pins is not None else {}),
                    "ipc": contract(files["ez-code"]),
                    "files": {name: digest(path) for name, path in files.items()},
                },
            )
            verify(artifact)
            publish(artifact, output)
    print(output)


def publish(source, destination):
    require(
        not destination.exists() and not destination.is_symlink(),
        "Release version already exists",
    )
    for path in source.rglob("*"):
        if path.is_file():
            with path.open("rb") as file:
                os.fsync(file.fileno())
    for path in sorted((p for p in source.rglob("*") if p.is_dir()), reverse=True):
        sync_directory(path)
    sync_directory(source)
    source.rename(destination)
    sync_directory(destination.parent)


def stage(root, directory):
    source = Path(directory).resolve(strict=True)
    manifest = verify(source)
    parent = durable_directory(root / "releases")
    destination = parent / manifest["version"]
    if destination.exists():
        require(
            verify(destination) == manifest,
            "Different artifact already has that version",
        )
        return manifest["version"]
    with tempfile.TemporaryDirectory(prefix=".stage-", dir=parent) as temporary:
        target = Path(temporary) / "artifact"
        shutil.copytree(source, target, symlinks=True)
        require(verify(target) == manifest, "Release changed during staging")
        publish(target, destination)
    return manifest["version"]


def link_pinned_runtimes(root, source, selected):
    runtimes = durable_directory(root / "runtimes")
    for version in selected.values():
        name = f"opencode-v{version}"
        runtime = (source / name).resolve(strict=True)
        receipt = runtime / "release.json"
        require(regular(receipt), f"Missing pinned Native receipt for {name}")
        entry = read(receipt)
        require(
            re.fullmatch(r"sha256:[0-9a-f]{64}", entry.get("digest", "")),
            f"Invalid Native release receipt for {name}",
        )
        files = entry.get("files") or {}
        require(
            isinstance(files, dict) and entry.get("binary") in files,
            f"Missing pinned Native release files for {name}",
        )
        for filename, checksum in files.items():
            path = runtime / filename
            require(
                not filename.startswith("/")
                and path.resolve(strict=True).is_relative_to(runtime),
                "Invalid Native runtime manifest path",
            )
            require(
                DIGEST.fullmatch(checksum)
                and regular(path)
                and digest(path) == checksum,
                f"Native runtime checksum mismatch for {name}",
            )
        pin = RELEASES[version].get(entry.get("asset"))
        require(
            pin
            and entry["digest"] == pin["archive"]
            and entry["binary"] == "opencode"
            and files == {"opencode": pin["executable"]},
            f"Unrecognized official Native asset for {name}",
        )
        link = runtimes / name
        if link == runtime:
            continue
        if link.is_symlink():
            require(
                link.resolve(strict=True) == runtime, "Existing runtime link differs"
            )
        else:
            link.symlink_to(runtime, target_is_directory=True)
    sync_directory(runtimes)


def install(dev, args):
    require(
        os.environ.get("EZ_CODE_INSTANCE_ROOT"),
        "Install requires an explicit dedicated EZ_CODE_INSTANCE_ROOT",
    )
    root = dev.root
    allowed = {"control.lock", "release-install.json"}
    marker = root / "release-install.json"
    require(
        marker.exists() or set(item.name for item in root.iterdir()) <= allowed,
        "Install requires a fresh dedicated instance root",
    )
    require(
        not dev.owned("daemon") and not dev.owned("gateway"), "This instance is running"
    )
    manifest = verify(Path(args.artifact).resolve(strict=True))
    target = manifest["version"]
    source = Path(args.runtimes).resolve(strict=True) if args.runtimes else None
    request = {
        "release": target,
        "runtimes": str(source) if source is not None else None,
        "providers": args.providers,
    }
    selected = selected_versions(args.providers) if args.providers != "external" else {}
    require(
        set(selected.values()) <= set(manifest.get("pins", manifest["runtimes"])),
        "Provider selection exceeds release runtime pins",
    )
    require(args.providers != "external" or manifest["format"] == 2,"External registration requires the new release format")
    if marker.exists():
        recorded = read(marker)
        recorded.setdefault("providers", "dual-v2")
        require(
            recorded == request,
            "An incomplete installation has different inputs",
        )
    atomic_json(marker, request)
    if source is not None:
        link_pinned_runtimes(root, source, selected)
    stage(root, args.artifact)
    if selected:
        subprocess.run(
            [
                dev.repo / "scripts/setup-dev-providers.py",
                "--providers",
                args.providers,
            ],
            check=True,
        )
        config = read(root / "providers.json")
        require(
            sorted(item.get("version") for item in config) == sorted(selected.values()),
            "Installed Provider registrations differ from the selected runtimes",
        )
    else:
        registry = root / "providers.json"
        if registry.exists():
            require(read(registry) == [], "An incomplete external installation has existing registrations")
        else:
            atomic_json(registry, [])
    for role in ("daemon", "gateway"):
        atomic_json(
            root / f"release-{role}.json", {"current": target, "previous": None}
        )
    marker.unlink()
    sync_directory(root)
    print(f"Installed {target}. Start it with scripts/dev start.")


def pending(root):
    return (root / JOURNAL).exists()


# A disposable instance can end a switch at a named point to rehearse
# recovery: EZ_CODE_TEST_RELEASE_INTERRUPT=<role>:<point>:<KILL|TERM|HUP|INT>.
# The points are the journal phases plus "drained" (ready, before freeze),
# "started" (candidate Daemon is up but
# not yet accepted) and, in a recovery, "resumed" (previous Daemon is up and
# frozen) and "thawed" (it admits work, the journal is still there). The
# phase "restored" is written by a recovery: the registry is back, no Daemon
# runs yet. KILL at a
# point inside a recovery is the only signal that ends it there. The operating
# root ignores the variable.
def test_interrupt(role, point):
    spec = os.environ.get("EZ_CODE_TEST_RELEASE_INTERRUPT")
    if not spec or not ISOLATED:
        return
    want_role, want_point, name = spec.split(":")
    if (want_role, want_point) == (role, point):
        os.kill(
            os.getpid(),
            {
                "KILL": signal.SIGKILL,
                "TERM": signal.SIGTERM,
                "HUP": signal.SIGHUP,
                "INT": signal.SIGINT,
            }[name],
        )


def save_transaction(root, transaction, phase):
    transaction["phase"] = phase
    atomic_json(root / JOURNAL, transaction)
    test_interrupt(transaction["role"], phase)


def clear_transaction(root):
    (root / JOURNAL).unlink(missing_ok=True)
    sync_directory(root)


def running(dev, role):
    if not dev.owned(role):
        return False
    binary = dev.role_paths(role)[0]
    recorded = Path(dev.read(role + ".pid").get("exe", dev.exe))
    require(recorded == binary, f"Running {role} differs from the selected release")
    return True


def read_daemon(dev):
    identity = daemon_json("/ipc", timeout=4)
    require(
        dev.owned("daemon") == identity["pid"],
        "Daemon IPC is not owned by this instance",
    )
    return identity


def require_compatible(gateway, daemon):
    require(
        gateway["version"] == daemon["version"],
        "Candidate and Gateway use different IPC versions",
    )
    missing = set(gateway["requires"]) - set(daemon["provides"])
    require(
        not missing,
        "Daemon lacks Gateway IPC features: " + ", ".join(sorted(missing)) + ". Put the Gateway back first.",
    )


def preflight_daemon(dev, version):
    current = read_daemon(dev)
    binary, _ = dev.role_paths("daemon", version)
    provides = contract(binary)
    require(
        "release-admission" in provides["provides"],
        "Candidate Daemon lacks coordinated update admission",
    )
    require(
        "release-admission" in current["features"],
        "Running Daemon lacks update admission. Coordinated replacement is unavailable.",
    )
    selected_gateway, _ = dev.role_paths("gateway")
    try:
        needs = contract(selected_gateway)
    except subprocess.CalledProcessError:
        # The legacy Gateway negotiated with this running Daemon. Require
        # the whole legacy feature offer if it cannot describe its subset.
        subprocess.run([selected_gateway, "check-ipc"], check=True, timeout=10)
        needs = {"version": current["version"], "requires": current["features"]}
    require_compatible(needs, provides)
    return provides


def observe_gateway(dev, cfg, version):
    _, web = dev.role_paths("gateway", version)
    require(dev.owned("gateway"), "Gateway is not running from the selected instance")
    # Use a single direct loopback HTTPConnection (bypasses HTTP_PROXY and reuses keep-alive).
    conn = http.client.HTTPConnection("127.0.0.1", cfg["Local"], timeout=5)
    try:
        def fetch_digest(path):
            conn.request("GET", path)
            with conn.getresponse() as response:
                body = response.read()
                require(response.status == 200, f"Gateway returned HTTP {response.status} for {path}")
                return hashlib.sha256(body).hexdigest()

        require(
            fetch_digest("/") == digest(web / "index.html"), "Gateway served a different frontend"
        )
        # Check the initial JS payload as well as the index to detect stale bundles.
        assets = sorted((web / "assets").glob("*.js"))
        for asset in assets:
            require(
                fetch_digest(f"/assets/{asset.name}") == digest(asset),
                "Gateway served a different frontend asset",
            )
    finally:
        conn.close()


def gateway_switch(dev, version):
    previous = role_selection(dev.root, "gateway")
    old = previous["current"]
    require(
        old != version and running(dev, "gateway"),
        "Start the current Gateway before switching to a different release",
    )
    live = read_daemon(dev)
    binary, _ = dev.role_paths("gateway", version)
    subprocess.run([binary, "check-ipc"], check=True, timeout=10)
    require(
        read_daemon(dev)["epoch"] == live["epoch"],
        "Daemon changed during Gateway preflight",
    )
    transaction = {"role": "gateway", "old": previous, "new": version}
    cfg = dev.access()
    try:
        save_transaction(dev.root, transaction, "prepared")
        dev.stop("gateway")
        dev.start("gateway", cfg, version=version)
        observe_gateway(dev, cfg, version)
        require(
            read_daemon(dev)["epoch"] == live["epoch"],
            "Daemon changed during Gateway activation",
        )
        atomic_json(
            dev.root / "release-gateway.json",
            {"current": version, "previous": old, "rollbackAvailable": True},
        )
        clear_transaction(dev.root)
    except BaseException:
        recover(dev)
        raise


def admission(action, token):
    status, _ = daemon_request(
        "/ipc/update/admission", {"action": action, "token": token}, timeout=4
    )
    if status == 409:
        return False
    require(status == 204, f"Daemon refused {action} (HTTP {status})")
    return True


def checkpoint():
    row = daemon_json("/ipc/update/admission", timeout=4)
    require(
        type(row.get("watermark")) is int and row["watermark"] >= 0,
        "Invalid Daemon activity watermark",
    )
    return row


def update_ready(allow_detached=False):
    path = "/ipc/update-readiness"
    if allow_detached:
        path += "?allowDetachedTerminals=1"
    ready = daemon_json(path, timeout=25)
    if not ready["ready"]:
        raise RuntimeError("Daemon update blocked: " + "; ".join(ready["blockers"]))
    return True


def drain_control(action, token):
    status, _ = daemon_request(
        "/ipc/update/drain", {"action": action, "token": token}, timeout=4
    )
    if status == 409:
        return False
    require(status == 204, f"Daemon refused drain {action} (HTTP {status})")
    return True


def drain_until_ready(token, timeout_sec, allow_detached=False):
    require(drain_control("start", token), "Daemon is already draining for another update")
    path = "/ipc/update/drain" + ("?allowDetachedTerminals=1" if allow_detached else "")
    deadline = time.monotonic() + max(1, timeout_sec)
    last_msg = None
    while True:
        info = daemon_json(path, timeout=25)
        if info.get("ready"):
            return
        blockers = info.get("blockers") or []
        msg = "Drain waiting for active work: " + "; ".join(blockers)
        if msg != last_msg:
            print(msg, flush=True)
            last_msg = msg
        if time.monotonic() >= deadline:
            raise RuntimeError("Daemon drain timed out: " + "; ".join(blockers))
        time.sleep(1)


def provider_states():
    """The Providers as the Daemon describes them; [] when it does not say."""
    try:
        providers = daemon_json("/api/state", timeout=4)["providers"]
        return [p for p in providers if isinstance(p, dict) and p.get("id")]
    except (OSError, RuntimeError, ValueError, KeyError, TypeError):
        return []


def provider_reasons():
    """What each Provider that is not running says about itself.

    The reason a Provider gives ends with the last line of its own log. A
    Daemon that is not accepted is ended next, and a Daemon of a release
    before v0.9.1 does not start a Provider whose first start failed again,
    so this can be the only moment the reason can be read. "" when the Daemon
    does not say.
    """
    return "; ".join(
        f"{p.get('name') or p['id']}: {p.get('lifecycle')}" + (f" ({p['error']})" if p.get("error") else "")
        for p in provider_states()
        if p.get("lifecycle") != "running"
    )


def wait_ready(message):
    """Wait until the Daemon could be updated, or say what its Providers gave as the reason.

    While the Daemon starts a Provider again by itself, the wait goes on (see
    RETRY_WAIT) and says once for each reason why the Provider is being
    started again: the Daemon drops the reason as soon as an attempt works,
    and a switch that then succeeds would leave no trace of it.
    """
    began = time.monotonic()
    deadline = began + READY_WAIT
    looked = None
    told = set()
    last = None
    while True:
        try:
            if update_ready():
                return True
        except (OSError, RuntimeError) as error:
            last = str(error)
        now = time.monotonic()
        if looked is None or now - looked >= RETRY_LOOK:
            looked = now
            restarting = [p for p in provider_states() if p.get("lifecycle") == "restarting"]
            for p in restarting:
                said = (p["id"], p.get("error") or "")
                if said not in told:
                    told.add(said)
                    reason = f": {p['error']}" if p.get("error") else ""
                    print(f"{p.get('name') or p['id']} is being started again by the Daemon{reason}", flush=True)
            if restarting:
                deadline = min(began + RETRY_WAIT, max(deadline, now + READY_WAIT))
        if now >= deadline:
            break
        time.sleep(0.2)
    error = message + (f": {last}" if last else "")
    reasons = provider_reasons()
    raise RuntimeError(f"{error}. Providers: {reasons}" if reasons else error)


@contextlib.contextmanager
def database_exclusion(root):
    with (root / "daemon.lock").open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as error:
            raise RuntimeError("Daemon still owns the registry database") from error
        yield


def sqlite_copy(source, destination):
    require(regular(source), "Registry backup source is not a regular file")
    fd, name = tempfile.mkstemp(prefix=".registry-", dir=destination.parent)
    os.close(fd)
    temporary = Path(name)
    try:
        with (
            contextlib.closing(
                sqlite3.connect(source.as_uri() + "?mode=ro", uri=True)
            ) as original,
            contextlib.closing(sqlite3.connect(temporary)) as target,
        ):
            original.backup(target)
            require(
                target.execute("PRAGMA integrity_check").fetchall() == [("ok",)],
                "Registry SQLite integrity check failed",
            )
            target.execute("PRAGMA journal_mode=DELETE").fetchall()
        with temporary.open("rb") as file:
            os.fsync(file.fileno())
        temporary.replace(destination)
        sync_directory(destination.parent)
    finally:
        temporary.unlink(missing_ok=True)


def restore(root, snapshot):
    database = root / "projects.sqlite"
    with tempfile.TemporaryDirectory(prefix=".restore-", dir=root) as directory:
        repaired = Path(directory) / "projects.sqlite"
        sqlite_copy(snapshot, repaired)
        # The existing copy was already backed up, and the daemon.lock is held.
        # Detach its WAL/SHM before binding the restored main database to this name.
        for suffix in ("-wal", "-shm", "-journal"):
            (root / (database.name + suffix)).unlink(missing_ok=True)
        repaired.replace(database)
        sync_directory(root)


def backup_path(root, name):
    require(
        isinstance(name, str) and re.fullmatch(r"[0-9a-f]{32}\.sqlite", name),
        "Invalid registry backup name",
    )
    return root / "release-backups" / name


KEPT_BACKUPS = 3


def prune_backups(root):
    """Delete registry backups that no receipt or journal can use any more.

    Every Daemon switch adds one copy of the registry. The copy named by the
    current rollback receipt or by an interrupted switch is never touched, and
    the newest KEPT_BACKUPS of the rest stay for manual recovery.
    """
    folder = root / "release-backups"
    if pending(root) or not folder.is_dir():
        return []
    receipt = role_selection(root, "daemon").get("rollback")
    referenced = receipt.get("backup") if isinstance(receipt, dict) else None
    candidates = sorted(
        (
            item
            for item in folder.iterdir()
            if re.fullmatch(r"[0-9a-f]{32}\.sqlite", item.name)
            and item.name != referenced
            and regular(item)
        ),
        key=lambda item: (item.stat().st_mtime_ns, item.name),
        reverse=True,
    )
    removed = []
    for item in candidates[KEPT_BACKUPS:]:
        item.unlink()
        removed.append(item.name)
    if removed:
        sync_directory(folder)
    return removed


def remove_release(folder, name):
    """Remove the release directory folder/name, and nothing else.

    Only a real directory that is a direct child of folder is removed: it is
    first renamed to a name no version can have, so that a removal cut short
    never leaves something that looks like an installed release, and the tree
    is then removed without following any symbolic link in it.
    """
    require(isinstance(name, str) and VERSION.fullmatch(name), "Invalid release version")
    path = folder / name
    require(path.parent == folder, "Not a release directory")
    require(stat.S_ISDIR(os.lstat(path).st_mode), f"{path} is not a directory")
    scratch = folder / f".prune-{name}-{secrets.token_hex(4)}"
    os.rename(path, scratch)
    sync_directory(folder)
    remove_scratch(scratch)


def remove_scratch(path):
    require(shutil.rmtree.avoids_symlink_attacks, "This platform cannot remove a tree safely")
    shutil.rmtree(path)


def prune_releases(root):
    """Delete release directories that no selection can return to.

    Kept: the current and previous release of each role, and any release a
    rollback receipt names. Nothing is removed while a switch or an
    installation is unfinished (its journal or marker may name any release).
    `stage` and `install` write under a dot name and hold the control lock,
    as the caller does. Symbolic links, files and other names are left alone.
    Returns the versions removed.
    """
    folder = root / "releases"
    if pending(root) or (root / "release-install.json").exists():
        return []
    try:
        if not stat.S_ISDIR(os.lstat(folder).st_mode):
            return []
    except FileNotFoundError:
        return []
    keep = set()
    for role in ("daemon", "gateway"):
        selection = role_selection(root, role)
        keep.update(selection.get(field) for field in ("current", "previous"))
        receipt = selection.get("rollback")
        if isinstance(receipt, dict):
            keep.update(receipt.get(field) for field in ("from", "to"))
    doomed, leftovers = [], []
    with os.scandir(folder) as entries:
        for entry in entries:
            if not entry.is_dir(follow_symlinks=False):
                continue
            if entry.name.startswith(".prune-"):
                leftovers.append(entry.name)
            elif VERSION.fullmatch(entry.name) and entry.name not in keep:
                doomed.append(entry.name)
    for name in leftovers:
        # A removal of an earlier run that was cut short.
        remove_scratch(folder / name)
    for name in sorted(doomed):
        remove_release(folder, name)
    return sorted(doomed)


# The copy of the control scripts a supervisor unit runs (<root>/control) is
# complete when control.json is there and every file it lists has the
# recorded checksum. It is written last, after the files.
CONTROL_MARKER = "control.json"
ORDERED = re.compile(r"v?(\d+)\.(\d+)\.(\d+)\Z")


def control_digest(files):
    """One checksum over the names and checksums of the copied files."""
    whole = hashlib.sha256()
    for name in sorted(files):
        whole.update(f"{name}\0{files[name]}\n".encode())
    return whole.hexdigest()


def control_marker(control):
    """The marker of a complete control copy, or None.

    None also for a copy without a marker (written by an older program, or
    one whose writing was cut short) and for one whose files differ from it.
    """
    try:
        marker = read(control / CONTROL_MARKER)
    except (OSError, ValueError):
        return None
    files = marker.get("files") if isinstance(marker, dict) else None
    if not isinstance(files, dict) or not files:
        return None
    for name, checksum in files.items():
        if not (
            isinstance(checksum, str)
            and DIGEST.fullmatch(checksum)
            and not Path(name).is_absolute()
            and ".." not in Path(name).parts
        ):
            return None
    if marker.get("digest") != control_digest(files):
        return None
    for name, checksum in files.items():
        try:
            if not regular(control / name) or digest(control / name) != checksum:
                return None
        except OSError:
            return None
    return marker


def write_control(root, source, names, origin):
    """Copy the control scripts from source into <root>/control.

    Every file is written through and renamed into place, and the marker is
    removed first and written last, so a reader never takes a copy that is
    half old and half new for a finished one. Returns the marker.
    """
    control = root / "control"
    for name in names:
        require((source / name).is_file(), f"{source / name} is missing, so the control scripts cannot be copied")
    with shielded():
        durable_directory(control)
        (control / CONTROL_MARKER).unlink(missing_ok=True)
        sync_directory(control)
        files = {}
        for name in names:
            target = control / name
            if source.resolve() != control.resolve():
                # Each level in turn, so every new directory name is flushed.
                for level in reversed([p for p in target.parents if root in p.parents]):
                    durable_directory(level)
                atomic_text(target, (source / name).read_text())
                if name == "scripts/dev":
                    target.chmod(0o700)
            files[name] = digest(target)
        marker = {"files": files, "digest": control_digest(files), "version": origin}
        atomic_json(control / CONTROL_MARKER, marker)
    return marker


def release_order(label):
    """(major, minor, patch) of a published release label, else None.

    Labels are chosen by whoever builds a release ("v0.9.0", but also
    "candidate" or "development"); only the published form has an order.
    """
    match = ORDERED.fullmatch(label) if isinstance(label, str) else None
    return tuple(int(part) for part in match.groups()) if match else None


def control_downgrade(acting, copied, running):
    """Why the control program `acting` must not replace a copy that came
    from `copied` while the roles run the releases `running`; None if it may.

    A newer control program can supervise an older release (it accepts the
    older manifests), never the other way round. Where either label has no
    order the versions say nothing, and the copy follows the program that
    just switched (that program has just read every selected release).
    """
    mine = release_order(acting)
    if mine is None:
        return None
    for label in running:
        if (release_order(label) or mine) > mine:
            return f"release {label} runs, which is newer than this control program ({acting})"
    if (release_order(copied) or mine) > mine:
        return f"the copy came from {copied}, which is newer than this control program ({acting})"
    return None


def upkeep(dev):
    """Bring the instance in line after a switch that succeeded.

    The control copy, the supervisor unit and the release directories. None
    of this can undo the switch: a step that fails is reported on stderr and
    the others still run. Returns the steps that failed.
    """
    steps = (
        ("the control scripts in control/", dev.refresh_control),
        ("the supervisor unit", dev.maintain_unit),
        ("old release directories", lambda: removed_releases(dev.root)),
    )
    failed = []
    for what, step in steps:
        try:
            line = step()
        except (OSError, RuntimeError, ValueError, KeyError, TypeError, subprocess.SubprocessError) as error:
            print(f"Warning: {what} could not be brought up to date: {error}", file=sys.stderr, flush=True)
            failed.append(what)
        else:
            if line:
                print(line, flush=True)
    return failed


def removed_releases(root):
    removed = prune_releases(root)
    if removed:
        return "Removed release directories no selection returns to: " + ", ".join(removed)
    return None


def rollback_outlook(root, role, selection):
    """Whether a rollback of this role can start, and what stops it if not.

    The stored flag only says that a switch happened. The release it would
    return to may have been removed since, and a Daemon rollback also needs its
    registry backup and an unchanged activity watermark.
    """
    previous = selection.get("previous")
    if not selection.get("rollbackAvailable") and previous is None:
        return None
    if previous is not None and not (root / "releases" / previous).is_dir():
        return (
            f"Release {previous} is no longer installed. Stage it again with "
            "scripts/dev release stage before rolling back."
        )
    if role != "daemon":
        return ""
    receipt = selection.get("rollback")
    if not isinstance(receipt, dict):
        return "No compatible rollback checkpoint"
    try:
        backup = backup_path(root, receipt["backup"])
    except (KeyError, RuntimeError):
        return "No compatible rollback checkpoint"
    if backup.is_symlink() or not backup.is_file():
        return "The registry backup of the rollback checkpoint is missing"
    try:
        live = daemon_json("/ipc/update/admission", timeout=4)
    except (OSError, RuntimeError, ValueError):
        # Whether newer activity was recorded is the Daemon's to say, and a
        # rollback starts from a running Daemon in any case.
        return "The Daemon is not running, so activity since the checkpoint cannot be checked. Start it first."
    if live.get("watermark") != receipt.get("watermark"):
        return "Newer activity was recorded. Keep this release and apply a forward fix."
    return ""


def start_held(dev, cfg, version, token, watermark, ipc, ready=True, moved=False):
    """Start a Daemon that admits nothing yet and check that it is the one.

    A candidate must also show that its Providers are ready before it is
    accepted. Putting a Daemon back does not wait for that: a Provider that
    never becomes ready would otherwise keep every recovery from finishing.

    `moved` is for a Daemon that may have admitted work before it ended: its
    activity watermark can only have grown.
    """
    dev.start("daemon", cfg, version=version, hold=token)
    hello = read_daemon(dev)
    require(
        hello["version"] == ipc["version"]
        and set(hello["features"]) == set(ipc["provides"]),
        "Candidate Daemon IPC differs from exact release contract",
    )
    current = checkpoint()
    require(
        current["frozen"] is True
        and (current["watermark"] >= watermark if moved else current["watermark"] == watermark),
        "Candidate Daemon did not preserve the frozen activity watermark",
    )
    if ready:
        wait_ready("Candidate Daemon did not become ready")


def report_readiness(what):
    """Wait for the Providers as a switch does, but only say what is missing.

    The journal is closed by now and the Daemon admits work. A Provider that
    never becomes ready is something to repair in the running instance, not a
    reason to leave the instance between two releases.
    """
    try:
        wait_ready(f"{what} is running again, but is not idle yet")
    except RuntimeError as error:
        print(error, flush=True)


def activate_daemon(
    dev,
    version,
    rollback=False,
    drain=False,
    drain_timeout=300,
    strict_terminals=False,
):
    root = dev.root
    previous = role_selection(root, "daemon")
    old = previous["current"]
    require(
        old != version and running(dev, "daemon"),
        "Start the selected Daemon before switching to a different release",
    )
    if dev.owned("gateway"):
        running(dev, "gateway")
    ipc = preflight_daemon(dev, version)
    current_ipc = contract(dev.role_paths("daemon")[0])
    old_identity = read_daemon(dev)
    require(
        old_identity["version"] == current_ipc["version"]
        and set(old_identity["features"]) == set(current_ipc["provides"]),
        "Running Daemon IPC differs from the current release contract",
    )
    read_before = checkpoint()
    require(not read_before["frozen"], "Daemon admission is already frozen")
    allow_detached = (
        not strict_terminals
        and "detached-pty-v1" in current_ipc["provides"]
        and "detached-pty-v1" in ipc["provides"]
    )
    token = secrets.token_hex(32)
    draining = drain and "update-drain-v1" in current_ipc["provides"]
    if not draining:
        update_ready(allow_detached=allow_detached)
    if rollback:
        receipt = previous.get("rollback")
        require(
            isinstance(receipt, dict)
            and receipt["from"] == old
            and receipt["to"] == version,
            "No compatible rollback checkpoint",
        )
        source = backup_path(root, receipt["backup"])
        require(
            regular(source) and digest(source) == receipt["digest"],
            "Rollback checkpoint failed checksum verification",
        )
        require(
            read_before["watermark"] == receipt["watermark"],
            "Newer activity was recorded. Keep this release and apply a forward fix.",
        )
    durable_directory(root / "release-backups")
    backup = secrets.token_hex(16) + ".sqlite"
    transaction = {
        "role": "daemon",
        "old": previous,
        "new": version,
        "token": token,
        "backup": backup,
        "oldIPC": current_ipc,
        "newIPC": ipc,
        "rollback": rollback,
    }
    cfg = dev.access()
    try:
        # Persist the owner before even starting to wait. If the command
        # ends between the two readiness checks, recovery must still be
        # able to release its drain without asking a browser to override it.
        transaction["drain"] = draining
        save_transaction(root, transaction, "draining")
        if draining:
            drain_until_ready(token, drain_timeout, allow_detached=allow_detached)
            test_interrupt("daemon", "drained")
            update_ready(allow_detached=allow_detached)
        wait(
            lambda: admission("freeze", token),
            12,
            "Daemon did not drain admitted requests",
        )
        frozen = checkpoint()
        require(
            frozen["frozen"] and read_daemon(dev)["epoch"] == old_identity["epoch"],
            "Daemon changed during drain",
        )
        if rollback:
            require(
                frozen["watermark"] == receipt["watermark"],
                "Newer activity was recorded after the rollback checkpoint",
            )
        transaction["watermark"] = frozen["watermark"]
        update_ready(allow_detached=allow_detached)
        save_transaction(root, transaction, "stopping")
        dev.stop("daemon")
        with database_exclusion(root):
            sqlite_copy(root / "projects.sqlite", backup_path(root, backup))
            transaction["backupDigest"] = digest(backup_path(root, backup))
            save_transaction(root, transaction, "backed-up")
            if rollback:
                restore(root, source)
        save_transaction(root, transaction, "starting")
        start_held(dev, cfg, version, token, transaction["watermark"], ipc)
        test_interrupt("daemon", "started")
        selected = {
            "current": version,
            "previous": old,
            "rollbackAvailable": not rollback,
        }
        if not rollback:
            selected["rollback"] = {
                "from": version,
                "to": old,
                "backup": backup,
                "digest": transaction["backupDigest"],
                "watermark": transaction["watermark"],
            }
        transaction["selected"] = selected
        # From this point recovery finishes activating the verified candidate.
        # A response lost during thaw must never initiate a database restore.
        save_transaction(root, transaction, "accept")
        finish_activation(dev, transaction)
    except BaseException:
        recover(dev)
        raise


def finish_activation(dev, transaction):
    root = dev.root
    if not dev.owned("daemon"):
        # The candidate was ready when it was accepted. An earlier attempt
        # may have let it admit work before it ended.
        start_held(
            dev,
            dev.access(),
            transaction["new"],
            transaction["token"],
            transaction["watermark"],
            transaction["newIPC"],
            ready=False,
            moved=True,
        )
    else:
        require(
            Path(dev.read("daemon.pid").get("exe", dev.exe))
            == dev.role_paths("daemon", transaction["new"])[0],
            "Unexpected Daemon in activation recovery",
        )
        hello = read_daemon(dev)
        ipc = transaction["newIPC"]
        require(
            hello["version"] == ipc["version"]
            and set(hello["features"]) == set(ipc["provides"]),
            "Daemon recovery found a different IPC contract",
        )
    state = checkpoint()
    require(
        not state["frozen"] or state["watermark"] >= transaction["watermark"],
        "Frozen Daemon recovery found an earlier activity watermark",
    )
    atomic_json(root / "release-daemon.json", transaction["selected"])
    if state["frozen"]:
        wait(
            lambda: admission("thaw", transaction["token"]),
            12,
            "Candidate Daemon remains frozen",
        )
    clear_transaction(root)


def recover(dev):
    # Whatever ends the command now would leave the instance between two
    # releases a second time.
    with shielded():
        restored = recover_switch(dev)
    # Past the journal nothing is left to protect, so this wait can be ended.
    if restored and not _ending:
        report_readiness(restored)


def ended(dev):
    """Whether the Daemon an interrupted switch may have told to end is gone.

    Such a Daemon closes its socket first and ends its Providers after that:
    for a while it is still owned and answers nobody.
    """
    settled = wait(
        lambda: not dev.owned("daemon") or read_daemon(dev),
        STOP_WAIT,
        "The previous Daemon neither answers nor ends. End its process "
        f"({dev.owned('daemon')}) and run the recovery again",
    )
    return settled is True


def recover_switch(dev):
    root = dev.root
    if not pending(root):
        return
    tx = read(root / JOURNAL)
    role = tx["role"]
    if role == "gateway":
        old = tx["old"]
        dev.stop(role)
        dev.start(role, dev.access(), version=old["current"])
        observe_gateway(dev, dev.access(), old["current"])
        atomic_json(root / "release-gateway.json", old)
        clear_transaction(root)
        return
    require(role == "daemon", "Unrecognized release recovery journal")
    if tx["phase"] == "accept":
        finish_activation(dev, tx)
        return "The accepted Daemon"
    old = tx["old"]
    previous = dev.role_paths("daemon", old["current"])[0]

    def thaw(message):
        if checkpoint()["frozen"]:
            wait(lambda: admission("thaw", tx["token"]), 12, message)

    if tx["phase"] in ("draining", "stopping") and not ended(dev):
        require(
            Path(dev.read("daemon.pid").get("exe", dev.exe)) == previous,
            "Daemon no longer matches the previous release",
        )
        thaw("Previous Daemon remains frozen")
        if tx.get("drain") and checkpoint().get("draining"):
            # The owner is checked by the old Daemon. A different owner
            # keeps control of its own update.
            drain_control("stop", tx["token"])
        clear_transaction(root)
        return
    if tx["phase"] == "restored":
        # An earlier recovery put the registry back and recorded it. From then
        # on the previous Daemon may have run, admitted work and ended again,
        # so the registry is never restored a second time.
        if dev.owned("daemon"):
            require(
                Path(dev.read("daemon.pid").get("exe", dev.exe)) == previous,
                "Daemon no longer matches the previous release",
            )
            # It is checked as the first attempt checked the one it started.
            hello = answering(dev, "The previous Daemon does not answer")
            require(
                hello["version"] == tx["oldIPC"]["version"]
                and set(hello["features"]) == set(tx["oldIPC"]["provides"]),
                "Daemon recovery found a different IPC contract",
            )
            state = checkpoint()
            require(
                not state["frozen"] or state["watermark"] >= tx["watermark"],
                "Frozen Daemon recovery found an earlier activity watermark",
            )
        else:
            start_held(
                dev,
                dev.access(),
                old["current"],
                tx["token"],
                tx["watermark"],
                tx["oldIPC"],
                ready=False,
                moved=True,
            )
        test_interrupt("daemon", "resumed")
        thaw("Recovered Daemon remains frozen")
        test_interrupt("daemon", "thawed")
        atomic_json(root / "release-daemon.json", old)
        clear_transaction(root)
        return "The previous Daemon"
    if tx["phase"] in ("backed-up", "starting"):
        old_copy = backup_path(root, tx["backup"])
        require(
            regular(old_copy) and digest(old_copy) == tx["backupDigest"],
            "Registry recovery checkpoint is unavailable",
        )
        if dev.owned("daemon"):
            # A frozen Daemon refuses every request that changes something,
            # and the unchanged watermark shows that none was admitted. That
            # is all stopping the candidate needs: its Providers may be the
            # reason for this recovery and never become ready. A candidate
            # that was started a moment ago may not answer yet.
            hello = answering(
                dev,
                "The candidate Daemon does not answer. End its process "
                f"({dev.owned('daemon')}) and run the recovery again",
            )
            cp = checkpoint()
            require(
                hello["pid"] == dev.owned("daemon")
                and cp.get("frozen") is True
                and cp.get("watermark") == tx["watermark"],
                "Candidate may have admitted new work; preserve the current database",
            )
            dev.stop("daemon")
        with database_exclusion(root):
            restore(root, old_copy)
            # Recorded while nothing can run on the registry: whatever ends
            # this recovery from here on, the next one must not restore again.
            save_transaction(root, tx, "restored")
        return recover_switch(dev)
    if "watermark" in tx:
        # The registry was never replaced in these phases. A Daemon that an
        # earlier recovery started may have admitted work before it ended.
        start_held(
            dev,
            dev.access(),
            old["current"],
            tx["token"],
            tx["watermark"],
            tx["oldIPC"],
            ready=False,
            moved=True,
        )
        thaw("Recovered Daemon remains frozen")
    else:
        dev.start("daemon", dev.access(), version=old["current"])
    atomic_json(root / "release-daemon.json", old)
    clear_transaction(root)
    return "The previous Daemon"


def answering(dev, message):
    """The identity of the owned Daemon, given a moment to come up."""
    return wait(lambda: read_daemon(dev), ANSWER_WAIT, message)


def add_commands(commands):
    top = commands.add_parser(
        "release", help="build and switch versioned local releases"
    )
    actions = top.add_subparsers(dest="action", required=True)
    build_parser = actions.add_parser("build")
    build_parser.add_argument("version")
    build_parser.add_argument("--commit", default="HEAD")
    build_parser.add_argument("--output", required=True)
    install_parser = actions.add_parser("install")
    install_parser.add_argument("artifact")
    install_parser.add_argument(
        "--runtimes", help="reuse verified pins from this directory (default: download into the instance)"
    )
    install_parser.add_argument(
        "--providers",
        choices=(*PRESETS, "external"),
        default="dual-v2",
        help="Native Providers for the new instance (default: both)",
    )
    actions.add_parser("stage").add_argument("artifact")
    actions.add_parser("status")
    actions.add_parser("recover")
    for action in ("activate", "rollback"):
        operation = actions.add_parser(action)
        operation.add_argument("role", choices=("gateway", "daemon"))
        if action == "activate":
            operation.add_argument("version")
        operation.add_argument(
            "--drain",
            action="store_true",
            help="reject new work and wait for active runs to finish before switching the Daemon",
        )
        operation.add_argument(
            "--drain-timeout",
            type=int,
            default=300,
            help="seconds to wait for active runs during --drain (default: 300)",
        )
        operation.add_argument(
            "--strict-terminals",
            action="store_true",
            help="block Daemon updates when detached terminals are running",
        )


def run(dev, args):
    root = dev.root
    if args.action != "status":
        catch_signals()
    if args.action == "status":
        report = {}
        for role in ("daemon", "gateway"):
            selection = role_selection(root, role)
            blocked = rollback_outlook(root, role, selection)
            report[role] = {**selection, "pid": dev.owned(role)}
            # The stored flag records that a switch happened, not that going
            # back is still possible.
            report[role]["rollbackAvailable"] = blocked == ""
            if blocked:
                report[role]["rollbackBlocked"] = blocked
        print(json.dumps(report, indent=2))
        if pending(root):
            print(
                "An incomplete release switch requires scripts/dev release recover.",
                flush=True,
            )
        return
    if args.action == "recover":
        recover(dev)
        return
    require(
        not pending(root),
        "Complete the interrupted switch with scripts/dev release recover",
    )
    if args.action == "install":
        install(dev, args)
        return
    if args.action == "stage":
        print(stage(root, args.artifact))
        return
    require(
        not (root / "release-install.json").exists(),
        "Complete installation by repeating scripts/dev release install",
    )
    previous = role_selection(root, args.role)
    rollback = args.action == "rollback"
    if rollback:
        version = previous.get("previous")
        require(
            previous.get("rollbackAvailable") or version is not None,
            "No previous role release",
        )
        require(
            version is None or (root / "releases" / version).is_dir(),
            f"Release {version} is no longer installed. Stage it again with "
            "scripts/dev release stage before rolling back.",
        )
    else:
        version = safe_version(args.version)
    if args.role == "gateway":
        gateway_switch(dev, version)
    else:
        activate_daemon(
            dev,
            version,
            rollback,
            drain=getattr(args, "drain", False),
            drain_timeout=getattr(args, "drain_timeout", 300),
            strict_terminals=getattr(args, "strict_terminals", False),
        )
        try:
            removed = prune_backups(root)
        except OSError as error:
            # The switch is complete. Old copies only cost disk space.
            print(f"Old registry backups were not removed: {error}", flush=True)
        else:
            if removed:
                print(f"Removed {len(removed)} superseded registry backup(s)")
    # The switch is complete from here on; what follows never undoes it, and
    # a step that fails leaves the exit status at 0 (see upkeep).
    failed = upkeep(dev)
    print(f"{args.role}: {version or 'legacy development build'}")
    if failed:
        print(f"The switch is complete, but {len(failed)} follow-up step(s) failed; see the warnings above.", flush=True)
