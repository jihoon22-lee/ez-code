#!/usr/bin/env python3
"""Provision pinned OpenCode archives into user-private development profiles."""

import argparse
import fcntl
import hashlib
import json
import os
import platform
import shutil
import subprocess
import tarfile
import tempfile
import urllib.request
from contextlib import contextmanager
from pathlib import Path

from profile_refresh import recover_v1_refresh, swap_v1_refresh

release_token = os.environ.pop("EZ_RELEASE_API_TOKEN", "")
os.umask(0o077)
from instance import ROOT as root

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument(
    "--providers",
    choices=("v1", "v2", "both"),
    help="install the selected releases; a fresh instance defaults to both and existing registrations are kept",
)
selection = parser.parse_args().providers
root.mkdir(mode=0o700, parents=True, exist_ok=True)
lock = (root / "setup.lock").open("a")
fcntl.flock(lock, fcntl.LOCK_EX)
config = root / "providers.json"
versions = {"v1": "1.19.6", "v2": "2.4.3"}
if selection is None and config.exists():
    registered = {
        (item.get("protocol"), item.get("version"))
        for item in json.loads(config.read_text())
    }
    protocols = [
        protocol
        for protocol, version in versions.items()
        if (protocol, version) in registered
    ]
else:
    protocols = [selection] if selection in versions else list(versions)
original = shutil.which("opencode")


def checksum(path):
    with open(path, "rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def original_state():
    return (os.path.realpath(original), checksum(original)) if original else None


def verify_version(binary, version, env, workspace):
    output = subprocess.check_output(
        [binary, "--version"], env=env, cwd=workspace, text=True
    )
    if output.strip() not in (version, f"opencode v{version}"):
        raise RuntimeError(f"Unexpected version output: {output!r}")
    return output.strip()


def package_metadata(path):
    try:
        value = json.loads(path.read_text())
    except (OSError, ValueError):
        return {}
    return value if isinstance(value, dict) else {}


@contextmanager
def v1_refresh_lock():
    with (root / "daemon.lock").open("a") as daemon_lock:
        try:
            fcntl.flock(daemon_lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as err:
            raise RuntimeError(
                "Stop the idle Daemon before refreshing the managed V1 plugin SDK"
            ) from err
        yield


def prepare_v1_dependencies(profile, env):
    # V1 installs its plugin SDK in the config directory on first use. Resolve it
    # before serving so cold dependency installation cannot block the event loop.
    source = Path(__file__).with_name("v1-profile")
    target = profile / "config/opencode"
    receipt = profile / "state/ez-code-v1-dependencies"
    if target.resolve() != target or receipt.parent.resolve() != receipt.parent:
        return
    target.mkdir(exist_ok=True)
    modules = target / "node_modules"
    stage = receipt.parent / "ez-code-v1-refresh"
    destinations = [
        ("node_modules", modules),
        ("package.json", target / "package.json"),
        ("package-lock.json", target / "package-lock.json"),
        ("receipt", receipt),
    ]
    if stage.is_symlink():
        raise RuntimeError("Managed V1 SDK refresh path is a symbolic link")
    if stage.exists():
        with v1_refresh_lock():
            recover_v1_refresh(stage, destinations)
    # Recognize the previous shipped profile without replacing user manifests.
    legacy = {
        "package.json": "c7a38fad99f6e0b88d15121be4bf7aa9930d39f3d194dd20bac6109079461001",
        "package-lock.json": "8879e00ad6d9a0ab35babb838587175122a289ef71b7d6bbe4516131f588106e",
    }
    # Native's original dependency-only manifest resolved the same SDK graph
    # before ez-code added its own package name. Match those exact files too.
    first_native = {
        "package.json": "1637175c728b04a5a3ed2168ea620d7e775f9aa92c302caaf50f725b26de8b52",
        "package-lock.json": "2a6e204e38db23c6010cab96a3608505362f44db3fea1344989a07fffec7f9b0",
    }
    checksums = {name: checksum(source / name) for name in legacy}
    previous_receipt = package_metadata(receipt) if not receipt.is_symlink() else {}
    for name in legacy:
        path = target / name
        if path.is_symlink() or (
            path.exists()
            and checksum(path)
            not in (
                legacy[name],
                first_native[name],
                checksums[name],
                previous_receipt.get(name),
            )
        ):
            return
    expected = json.loads((source / "package.json").read_text())["overrides"]
    expected.update({"@opencode-ai/plugin": "1.19.6", "@opencode-ai/sdk": "1.19.6"})
    if (
        previous_receipt == checksums
        and all(
            (target / name).is_file() and checksum(target / name) == value
            for name, value in checksums.items()
        )
        and all(
            package_metadata(modules / name / "package.json").get("version") == version
            for name, version in expected.items()
        )
    ):
        return
    npm = shutil.which("npm")
    node = shutil.which("node")
    if not npm or not node:
        raise RuntimeError("Node and npm are required for the V1 plugin SDK")
    npm_env = {
        **env,
        "PATH": str(Path(node).parent) + ":/usr/bin:/bin",
        "NPM_CONFIG_USERCONFIG": "/dev/null",
        "NPM_CONFIG_GLOBALCONFIG": str(profile / "config/npm-global.conf"),
    }
    with v1_refresh_lock():
        stage.mkdir(mode=0o700)
        try:
            for name in legacy:
                shutil.copyfile(source / name, stage / name)
            subprocess.run(
                [npm, "ci", "--ignore-scripts", "--no-audit", "--no-fund"],
                cwd=stage,
                env=npm_env,
                check=True,
            )
            (stage / "receipt").write_text(json.dumps(checksums) + "\n")
        except BaseException:
            shutil.rmtree(stage)
            raise
        swap_v1_refresh(stage, destinations)


before = original_state()
workspace = root / "test-workspaces/demo"
workspace.mkdir(parents=True, exist_ok=True)
if not (workspace / ".git").exists():
    subprocess.run(
        ["git", "-c", "init.templateDir=", "init", "-qb", "main", workspace], check=True
    )
    if not (workspace / "hello.txt").exists():
        (workspace / "hello.txt").write_text("ez-code 데모 워크스페이스\n")
git_env = {
    "HOME": str(root / "profiles/git-home"),
    "PATH": "/usr/bin:/bin",
    "GIT_CONFIG_NOSYSTEM": "1",
    "LANG": "C.UTF-8",
}
if subprocess.run(
    ["git", "rev-parse", "--verify", "HEAD"],
    cwd=workspace,
    env=git_env,
    stdout=subprocess.DEVNULL,
    stderr=subprocess.DEVNULL,
).returncode:
    subprocess.run(
        ["git", "add", "--", "hello.txt"], cwd=workspace, env=git_env, check=True
    )
    subprocess.run(
        [
            "git",
            "-c",
            "user.name=ez-code",
            "-c",
            "user.email=demo@localhost",
            "-c",
            "core.hooksPath=/dev/null",
            "commit",
            "-qm",
            "Initialize isolated demo",
        ],
        cwd=workspace,
        env=git_env,
        check=True,
    )
assert platform.system() == "Linux" and platform.machine() == "x86_64", (
    "Linux x86_64 required"
)
baseline = (
    "-baseline" if "avx2" not in Path("/proc/cpuinfo").read_text().split() else ""
)
asset = f"opencode-linux-x64{baseline}.tar.gz"
providers = []
for protocol in protocols:
    ident = f"provider-{protocol}"
    version = versions[protocol]
    profile = root / "profiles" / ident
    env = {
        "PATH": "/usr/bin:/bin",
        "LANG": "C.UTF-8",
        "OPENCODE_DISABLE_AUTOUPDATE": "1",
    }
    for key, folder in {
        "HOME": "home",
        "XDG_CONFIG_HOME": "config",
        "XDG_DATA_HOME": "data",
        "XDG_CACHE_HOME": "cache",
        "XDG_STATE_HOME": "state",
        "TMPDIR": "tmp",
        "XDG_RUNTIME_DIR": "runtime",
    }.items():
        path = profile / folder
        path.mkdir(parents=True, exist_ok=True)
        env[key] = str(path)
    if protocol == "v1":
        prepare_v1_dependencies(profile, env)
    dest = root / "runtimes" / f"opencode-v{version}"
    dest.parent.mkdir(exist_ok=True)
    receipt = dest / "release.json"
    if not receipt.is_file():
        release_url = (
            f"https://api.github.com/repos/anomalyco/opencode/releases/tags/v{version}"
        )
        request = urllib.request.Request(release_url)
        if release_token:
            request.add_header("Authorization", "Bearer " + release_token)
        with urllib.request.urlopen(request, timeout=30) as response:
            release = json.load(response)
        entry = next(a for a in release["assets"] if a["name"] == asset)
        with tempfile.TemporaryDirectory(dir=dest.parent) as temporary:
            stage = Path(temporary)
            archive = stage / asset
            subprocess.run(
                [
                    "curl",
                    "-fLsS",
                    "--retry",
                    "3",
                    "-o",
                    archive,
                    entry["browser_download_url"],
                ],
                check=True,
            )
            if "sha256:" + checksum(archive) != entry["digest"]:
                raise RuntimeError("Release archive SHA-256 mismatch")
            unpacked = stage / "runtime"
            unpacked.mkdir()
            with tarfile.open(archive) as package:
                package.extractall(unpacked, filter="data")
            (binary,) = (file for file in unpacked.rglob("opencode") if file.is_file())
            data = {
                "asset": asset,
                "digest": entry["digest"],
                "binary": str(binary.relative_to(unpacked)),
                "files": {
                    str(p.relative_to(unpacked)): checksum(p)
                    for p in unpacked.rglob("*")
                    if p.is_file()
                },
            }
            (unpacked / "release.json").write_text(json.dumps(data))
            verify_version(binary, version, env, workspace)
            unpacked.rename(dest)
    data = json.loads(receipt.read_text())
    if not all(checksum(dest / p) == digest for p, digest in data["files"].items()):
        raise RuntimeError(f"Installed files differ from receipt: {dest}")
    binary = dest / data["binary"]
    output = verify_version(binary, version, env, workspace)
    providers.append(
        dict(
            id=ident,
            name=f"OpenCode {version}",
            version=version,
            protocol=protocol,
            executable=str(binary),
            profile=str(profile),
        )
    )
    print(f"{ident}: {output.strip()} · {data['digest']}", flush=True)
if not config.exists():
    with tempfile.TemporaryDirectory(dir=root) as temporary:
        staged = Path(temporary) / config.name
        staged.write_text(json.dumps(providers, indent=2) + "\n")
        try:
            os.link(staged, config)
        except FileExistsError:
            pass  # Preserve registrations written while setup was running.
else:
    print("Existing Provider registrations kept")
if original_state() != before:
    raise RuntimeError("Original OpenCode changed")
print("Original OpenCode unchanged")
