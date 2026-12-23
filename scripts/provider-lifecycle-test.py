#!/usr/bin/env python3
"""Exercise pinned native Providers in isolated single-provider and recovery instances."""

import argparse
import json
import subprocess
from pathlib import Path

from instance import ISOLATED, demo_project, wait_until
from instance import ROOT as root
from instance import daemon_json as api

control = Path(__file__).with_name("dev")
complete = "완료했습니다."
# The single-Provider presets: the default one and each later pinned version.
versions = {"v1": "1.19.6", "v2": "2.4.3", "v2-251": "2.5.1", "v2-263": "2.6.3", "v2-267": "2.6.7"}


def providers():
    return {p["id"]: p for p in api("/api/state")["providers"]}


def wait_for_provider(ident, lifecycle):
    def ready():
        provider = providers()[ident]
        if provider["lifecycle"] == lifecycle and (
            lifecycle != "running" or all(provider["health"].values())
        ):
            return provider

    return wait_until(ready, timeout=60, message=f"{ident} did not reach {lifecycle}")


def wait_for_session(url, *statuses):
    wait_until(
        lambda: api(url)["session"]["status"] in statuses,
        message=f"{url} did not reach any of {statuses}",
    )


def session_run(provider):
    count = api("/ipc")["modelRequests"]
    key = api(
        "/api/sessions",
        {
            "project": demo_project()["id"],
            "provider": provider["id"],
            "agent": provider["agents"][0],
            "model": "demo/demo",
            "title": "Provider 단독 실행 검증",
        },
    )["key"]
    url = "/api/sessions/" + key
    assert api(url)["session"]["key"] == key
    api(url + "/prompt", {"text": "데모 응답을 확인해 줘."})
    finished = wait_until(
        lambda: next(
            (
                m
                for m in api(url)["messages"]
                if m["role"] == "assistant" and complete in m["text"]
            ),
            None,
        )
    )
    wait_for_session(url, "idle", "succeeded")
    assert api("/ipc")["modelRequests"] == count + 1
    return key, finished["id"]


def hold_prompt(key, previous_id):
    url = "/api/sessions/" + key
    api("/ipc/test-model/hold", method="POST")
    api(url + "/prompt", {"text": "진행 중인 요청을 중단해 줘."})
    partial = wait_until(
        lambda: next(
            (
                m
                for m in api(url)["messages"]
                if m["role"] == "assistant" and m["id"] != previous_id and m["text"]
            ),
            None,
        )
    )
    assert complete not in partial["text"]


def check_single(protocol):
    (ident,) = providers()
    assert ident == f"provider-{protocol}"
    assert {
        path.name
        for path in (root / "profiles").iterdir()
        if path.name.startswith("provider-")
    } == {ident}
    assert {path.name for path in (root / "runtimes").iterdir()} == {
        f"opencode-v{versions[protocol]}"
    }
    listing = subprocess.check_output([control, "provider", "list"], text=True)
    assert listing.split()[:3] == [ident, versions[protocol], "running"]
    running = wait_for_provider(ident, "running")
    # A fresh root lists no Project until one is registered, the test
    # model's root included.
    assert api("/api/state")["projects"] == [], api("/api/state")["projects"]
    key, previous = session_run(running)
    url = "/api/sessions/" + key
    count = api("/ipc")["modelRequests"]
    try:
        hold_prompt(key, previous)
        wait_for_session(url, "running", "busy")
        unconfirmed = subprocess.run(
            [control, "provider", "stop", ident],
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            check=False,
        )
        assert (
            unconfirmed.returncode
            and key in unconfirmed.stderr
            and "--confirm " in unconfirmed.stderr
        )
        assert providers()[ident]["epoch"] == running["epoch"]
        api(url + "/interrupt", {})
        wait_for_session(url, "idle", "interrupted")
    finally:
        api("/ipc/test-model/release", method="POST")
    assert api("/ipc")["modelRequests"] == count + 1
    print(
        ident,
        "genuine single-provider installation, response and native interrupt verified",
    )


def recovery_executable():
    return root / "repair/native-opencode"


def recovery_targets():
    """The Provider whose start is made to fail, and every other registered one.

    provider-v2 (2.4.3) always stays healthy; the first other registration
    fails. With more than two registered, each peer must keep running.
    """
    configs = json.loads((root / "providers.json").read_text())
    ids = [p["id"] for p in configs]
    keep = "provider-v2" if "provider-v2" in ids else ids[-1]
    ident = next(pid for pid in ids if pid != keep)
    return ident, [pid for pid in ids if pid != ident]


def prepare_failure():
    path = root / "providers.json"
    configs = json.loads(path.read_text())
    ident, _ = recovery_targets()
    failed = next(p for p in configs if p["id"] == ident)
    executable = recovery_executable()
    executable.parent.mkdir()
    (executable.parent / "original-path").write_text(failed["executable"])
    failed["executable"] = str(executable)
    path.write_text(json.dumps(configs))


def check_recovery():
    ident, others = recovery_targets()
    failed = wait_for_provider(ident, "failed")
    assert failed["error"] and not failed.get("pid")
    healthy = {other: wait_for_provider(other, "running") for other in others}
    for peer in healthy.values():
        session_run(peer)
    assert providers()[ident]["lifecycle"] == "failed"
    assert api("/ipc/check", method="POST", timeout=60) == {
        "crud": True,
        "isolated": True,
    }

    executable = recovery_executable()
    config = root / "providers.json"
    old_config = config.read_bytes()
    executable.symlink_to((executable.parent / "original-path").read_text())
    api(f"/api/providers/{ident}/start", {"epoch": failed.get("epoch") or ""})
    repaired = wait_for_provider(ident, "running")
    assert repaired["epoch"] and repaired["epoch"] != failed.get("epoch")
    assert config.read_bytes() == old_config
    session_run(repaired)
    now = providers()
    for other, peer in healthy.items():
        assert (now[other]["pid"], now[other]["epoch"]) == (peer["pid"], peer["epoch"]), other
    print(
        ident,
        repaired["version"],
        "startup failure isolated and recovered by API using the same configured executable path;",
        "peers answered and kept running:",
        ", ".join(f"{other} {peer['version']}" for other, peer in healthy.items()),
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("test", choices=("v1", "v2", "v2-251", "v2-263", "v2-267", "prepare-failure", "recovery"))
    test = parser.parse_args().test
    if not ISOLATED:
        raise SystemExit("Use make smoke to run in a private test instance")
    if test == "prepare-failure":
        prepare_failure()
    elif test == "recovery":
        check_recovery()
    else:
        check_single(test)


if __name__ == "__main__":
    main()
