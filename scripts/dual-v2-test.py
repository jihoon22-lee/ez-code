"""Acceptance checks on two pinned V2 servers, three projects and a local model."""

import concurrent.futures
import os
import subprocess
from urllib.parse import quote, urlencode

from instance import (
    ROOT,
    ISOLATED,
    daemon_json as api,
    gateway_json,
    identities,
    kill_gateway,
    wait_until,
)


def main():
    assert ISOLATED and os.environ.get("EZ_CODE_TEST_NATIVE_RECONNECT") == "1"
    providers = sorted(api("/api/state")["providers"], key=lambda p: p["version"])
    assert [p["version"] for p in providers] == ["2.2.5", "2.4.3"]
    batches = [[], []]
    for index in range(3):
        directory = ROOT / "test-workspaces" / f"project-{index}"
        directory.mkdir()
        project = api("/api/projects", {"directory": str(directory)})
        for slot, provider in enumerate(providers):
            assert provider["capabilities"]["manageSessions"]
            assert provider["capabilities"]["scopedReview"]["available"]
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
            wait_until(lambda: api("/ipc")["modelRequests"] == count + 3)
            # Disconnect only after first-output provenance was actually observed.
            for path, provider in batch:
                wait_until(
                    lambda: any(
                        e.get("firstOutputObserved")
                        and (
                            provider["version"] == "2.2.5" or e.get("nativeFirstToken")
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
            assert any(e.get("nativeFirstToken") for e in steps) == (
                provider["version"] == "2.4.3"
            ), provider["version"]
        assert identities() == before and api("/ipc")["modelRequests"] == count + 3
    print(
        "Six V2 conversations completed across three projects, both upstream streams reopened, two Gateway replacements, six model calls."
    )


if __name__ == "__main__":
    main()
