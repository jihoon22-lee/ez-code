"""Acceptance checks on every pinned V2 server, three projects and a local model."""

import concurrent.futures
import os
import subprocess
import secrets
import tempfile
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import (
    accepted,
    ROOT,
    ISOLATED,
    daemon_json as api,
    gateway_json,
    identities,
    kill_gateway,
    registered_providers,
    wait_until,
)


def sends_first_token(version):
    """2.2.5 is the one pinned version without session.step.first-token."""
    return version != "2.2.5"


def native_composer(provider):
    directory = Path(
        tempfile.mkdtemp(
            prefix="native-input-" + provider["version"], dir=ROOT / "test-workspaces"
        )
    )
    (directory / "sample.txt").write_text("Scoped text reference")
    project = api("/api/projects", accepted({"directory": str(directory)}))
    workspace = project["workspaces"][0]["id"]
    session = api(
        "/api/sessions",
        {
            "project": project["id"],
            "workspace": workspace,
            "provider": provider["id"],
            "agent": "build",
            "model": "demo/demo",
            "title": "Native inputs",
        },
    )
    path = "/api/sessions/" + quote(session["key"], safe="")

    def loaded_choices():
        choices = api(path + "/native-choices")
        return (
            choices if all(choices[k] for k in ("command", "agent", "skill")) else None
        )

    choices = wait_until(loaded_choices, timeout=25)
    owner = dict(
        project=project["id"],
        workspace=workspace,
        epoch=provider["epoch"],
        generation=api("/api/state")["epoch"],
    )

    def send(text, native):
        body = dict(**owner, text=text, requestID=secrets.token_hex(16), native=native)
        receipt = api(path + "/prompt", body)
        assert receipt["status"] == "accepted", receipt["status"]
        assert api(path + "/prompt", body) == receipt
        return receipt

    def ref(kind, value):
        return {"kind": kind, "value": value, "workspace": workspace}

    # Use one controlled invocation for each branch. A separate provider receives
    # no session IDs or content from this project.
    api("/ipc/test-model/hold", method="POST")
    try:
        send(
            "Read scoped fixture",
            {
                "references": [
                    ref("file", "sample.txt"),
                    ref("skill", choices["skill"][0]["id"]),
                ]
            },
        )
        wait_until(
            lambda: any(
                v["kind"] == "run" and v["status"] == "running"
                for v in api(path + "/execution")["items"]
            )
        )
        send("Keep the answer short", {"delivery": "steer"})
    finally:
        api("/ipc/test-model/release", method="POST")
    wait_until(
        lambda: any(
            m["text"] == "Keep the answer short" for m in api(path)["messages"]
        ),
        timeout=35,
    )
    wait_until(
        lambda: api(path)["session"]["status"] in ("idle", "succeeded"), timeout=35
    )
    assert api(path + "/insights/usage")["messages"]
    assert api(path + "/insights/tasks")["messages"]
    cmd = next(
        (c["id"] for c in choices["command"] if c["id"] == "init"),
        choices["command"][0]["id"],
    )
    send("Use the isolated fixture", {"references": [ref("command", cmd)]})
    print(
        provider["version"],
        "scoped catalog, Native file/skill, steering, Native command and usage Surface verified",
    )


def main():
    assert ISOLATED and os.environ.get("EZ_CODE_TEST_NATIVE_RECONNECT") == "1"
    registered = registered_providers()
    order = [r["id"] for r in registered]
    providers = sorted(api("/api/state")["providers"], key=lambda p: order.index(p["id"]))
    assert [(p["id"], p["version"]) for p in providers] == [(r["id"], r["version"]) for r in registered], providers
    batches = [[], []]
    for index in range(3):
        directory = ROOT / "test-workspaces" / f"project-{index}"
        directory.mkdir()
        project = api("/api/projects", accepted({"directory": str(directory)}))
        for slot, provider in enumerate(providers):
            assert provider["capabilities"]["manageSessions"]
            assert provider["capabilities"]["nativeInputs"]
            row = api(
                "/api/sessions",
                {
                    "provider": provider["id"],
                    "project": project["id"],
                    "workspace": project["workspaces"][0]["id"],
                    "title": "V2 recovery",
                    "model": "demo/demo",
                    "agent": "build",
                },
            )
            batches[(index + slot) % 2].append(
                ("/api/sessions/" + quote(row["key"], safe=""), provider)
            )
    for batch in batches:
        before = identities()
        count = api("/ipc")["modelRequests"]
        api("/ipc/test-model/hold", method="POST")
        try:
            with concurrent.futures.ThreadPoolExecutor() as pool:
                list(
                    pool.map(
                        lambda target: api(
                            target[0] + "/prompt", {"text": "Local V2 fixture"}
                        ),
                        batch,
                    )
                )
            wait_until(lambda: api("/ipc")["modelRequests"] == count + len(batch))
            # Disconnect only after first-output provenance was actually observed.
            for path, provider in batch:
                wait_until(
                    lambda: any(
                        e.get("firstOutputObserved")
                        and (
                            not sends_first_token(provider["version"]) or e.get("nativeFirstToken")
                        )
                        for e in api(path + "/execution")["items"]
                    )
                )
            for provider in providers:
                probe = "/ipc/test-model/native-events?" + urlencode(
                    {"provider": provider["id"], "epoch": provider["epoch"]}
                )
                previous = api(probe)
                api(probe, method="POST")

                def recovered():
                    current = api(probe)
                    return (
                        current["connected"]
                        and current["opens"] > previous["opens"]
                        and current["reconciliations"] > previous["reconciliations"]
                    )

                wait_until(recovered)
            kill_gateway()
            api("/ipc/test-model/release", method="POST")
            for path, _ in batch:
                wait_until(
                    lambda: any(
                        e["kind"] == "run" and e["status"] == "succeeded"
                        for e in api(path + "/execution")["items"]
                    )
                )
        finally:
            api("/ipc/test-model/release", method="POST")
            subprocess.run(["scripts/dev", "restart"], check=True)
        for path, provider in batch:
            assert any(
                m["role"] == "assistant" and m["text"]
                for m in gateway_json(path)["messages"]
            )
            steps = [
                e
                for e in gateway_json(path + "/execution")["items"]
                if e["kind"] == "step"
            ]
            assert any(e.get("firstOutputObserved") for e in steps), provider["version"]
            assert any(e.get("nativeFirstToken") for e in steps) == sends_first_token(
                provider["version"]
            ), provider["version"]
        assert identities() == before and api("/ipc")["modelRequests"] == count + len(batch)
    conversations = sum(len(batch) for batch in batches)
    print(
        f"{conversations} V2 conversations completed across three projects on {', '.join(p['version'] for p in providers)}, "
        f"every upstream stream reopened, two Gateway replacements, {conversations} model calls."
    )

    for provider in providers:
        native_composer(provider)


if __name__ == "__main__":
    main()
