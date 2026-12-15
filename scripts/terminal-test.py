#!/usr/bin/env python3
"""Verify real workspace PTYs across a forced Gateway outage in an isolated instance."""

import base64
import json
import os
import subprocess
from pathlib import Path
from urllib.parse import urlencode

from instance import accepted, ISOLATED, ROOT, daemon_json as api, daemon_request, registered_providers, wait_until
from instance import gateway, gateway_cookie, gateway_json, identities, kill_gateway


def terminal_output(path, epoch, cursor=0):
    """Read retained bytes through the restarted Gateway until the terminal exit frame."""
    connection = gateway()
    headers = {"Cookie": gateway_cookie(), "Last-Event-ID": str(cursor)}
    try:
        connection.request(
            "GET", path + "/events?" + urlencode({"epoch": epoch}), headers=headers
        )
        with connection.getresponse() as response:
            assert response.status == 200
            frame = {}
            output = bytearray()
            for raw in response:
                line = raw.decode().rstrip("\r\n")
                if line and not line.startswith(":"):
                    key, value = line.split(":", 1)
                    frame[key] = value.lstrip(" ")
                if line or not frame:
                    continue
                event = frame.get("event")
                if event == "output":
                    output.extend(
                        base64.b64decode(
                            json.loads(frame["data"])["data"], validate=True
                        )
                    )
                elif event == "gap":
                    raise AssertionError(
                        "Small test output unexpectedly exceeded replay capacity"
                    )
                elif event == "status":
                    status = json.loads(frame["data"])
                    if status.get("exitCode") is not None:
                        return bytes(output), status["exitCode"]
                frame = {}
            raise AssertionError("Missing terminal exit status")
    finally:
        connection.close()


def main():
    if not ISOLATED:
        raise SystemExit("Use a private test instance")
    control = Path(__file__).with_name("dev")
    wait_until(
        lambda: (
            len(rows := api("/api/state")["providers"]) == len(registered_providers())
            and all(
                p["lifecycle"] == "running" and all(p["health"].values()) for p in rows
            )
        ),
        timeout=75,
        message="Native providers did not become ready before terminal test",
    )
    before = identities()
    terminals = []
    for index in (1, 2):
        directory = ROOT / "test-workspaces" / f"pty-{index}"
        project = api("/api/projects/new", accepted({"directory": str(directory)}))
        ws = project["workspaces"][0]["id"]
        base = f"/api/workspaces/{ws}/terminals"
        term = api(base, {"cols": 88, "rows": 25})
        path = base + "/" + term["id"]
        epoch = term["epoch"]

        def send(command):
            return api(
                path + "/input",
                {"epoch": epoch, "data": base64.b64encode(command.encode()).decode()},
            )

        send("stty -echo\n")
        api(path + "/resize", {"epoch": epoch, "cols": 90 + index, "rows": 29 + index})
        # The test owns these newly created directories. Files synchronize the test
        # with the shell without depending on prompt timing or the browser.
        send("pwd > cwd; stty size > size; echo $$ > shell-pid\n")
        wait_until(
            lambda: (
                (directory / "shell-pid").is_file()
                and (directory / "shell-pid").read_text().strip()
            )
        )
        assert Path((directory / "cwd").read_text().strip()).samefile(directory)
        assert (directory / "size").read_text().strip() == f"{29 + index} {90 + index}"
        shell = int((directory / "shell-pid").read_text())
        start_ticks = (
            Path(f"/proc/{shell}/stat").read_text().rsplit(")", 1)[1].split()[19]
        )
        send(
            f"while [ ! -f proceed ]; do sleep 0.05; done; echo completed-{index}; touch done; exit {index + 20}\n"
        )
        terminals.append(
            (directory, project["id"], base, path, epoch, shell, start_ticks)
        )
        status, reason = daemon_request(
            "/api/projects/" + project["id"], method="DELETE"
        )
        assert status == 409 and "터미널" in reason.decode()
    assert (
        daemon_request(
            terminals[0][2] + "/" + terminals[1][3].rsplit("/", 1)[1] + "/input",
            {"epoch": terminals[0][4], "data": "YQ=="},
        )[0]
        == 404
    )
    readiness = api("/ipc/update-readiness")
    assert not readiness["ready"] and "열린 터미널 2개" in readiness["blockers"]
    assert subprocess.run([control, "check-idle"], capture_output=True).returncode == 1
    kill_gateway()
    for directory, _, _, _, _, shell, ticks in terminals:
        assert (
            Path(f"/proc/{shell}/stat").read_text().rsplit(")", 1)[1].split()[19]
            == ticks
        )
        (directory / "proceed").touch()
    for directory, *_ in terminals:
        wait_until(
            lambda: (directory / "done").is_file(),
            message="PTY made no progress during Gateway outage",
        )
    assert before == identities()
    subprocess.run([control, "start"], check=True, stdout=subprocess.DEVNULL)
    for index, (directory, project, base, path, epoch, shell, _) in enumerate(
        terminals, 1
    ):
        output, code = terminal_output(path, epoch)
        assert code == index + 20 and f"completed-{index}".encode() in output
        assert f"completed-{3 - index}".encode() not in output
        assert any(
            t["id"] == path.rsplit("/", 1)[1] for t in gateway_json(base)["items"]
        )
        wait_until(lambda: not os.path.exists(f"/proc/{shell}"))
        # Dismissing the ended terminal removes it; closing a running one does too.
        api(path + "?" + urlencode({"epoch": epoch}), method="DELETE")
        assert all(t["id"] != path.rsplit("/", 1)[1] for t in api(base)["items"])
        running = api(base, {"cols": 80, "rows": 24})
        assert any(t["id"] == running["id"] for t in api(base)["items"])
        api(base + "/" + running["id"], method="DELETE")
        wait_until(
            lambda: all(t["id"] != running["id"] for t in api(base)["items"]),
            message="Closed running terminal stayed listed",
        )
        assert api(base)["items"] == []
        api("/api/projects/" + project, method="DELETE")
        assert (directory / "cwd").is_file()
    terminal_cwd()
    ended_terminals_leave_with_their_project()
    assert before == identities()
    print(
        "Two real project PTYs maintained identity, completed during SIGKILL outage and replayed separate bytes and exit codes;"
        " a new PTY started in a hostile-named workspace folder and an escaping folder was refused;"
        " the ended PTYs of a removed Project left with it."
    )


def ended_terminals_leave_with_their_project():
    """The ended terminals of a removed Project leave the Daemon with it.

    The Daemon keeps the 16 most recently ended terminals of all workspaces
    for replay, with their output. Those of a removed Project could no longer
    be read, and would still take places from the Projects that remain. Here
    twelve terminals end in a Project that stays, four in one that is then
    removed, and four more in the first: all sixteen of the first stay listed.
    """

    def project(name):
        directory = ROOT / "test-workspaces" / name
        registered = api("/api/projects/new", accepted({"directory": str(directory)}))
        return registered["id"], f"/api/workspaces/{registered['workspaces'][0]['id']}/terminals"

    def end(base, count):
        for _ in range(count):
            term = api(base, {"cols": 80, "rows": 24})
            api(
                base + "/" + term["id"] + "/input",
                {"epoch": term["epoch"], "data": base64.b64encode(b"exit 3\n").decode()},
            )
            wait_until(
                lambda: any(t["id"] == term["id"] and t["status"] == "exited" for t in api(base)["items"]),
                message="A terminal did not end",
            )

    kept, kept_base = project("pty-kept")
    removed, removed_base = project("pty-removed")
    end(kept_base, 12)
    end(removed_base, 4)
    api("/api/projects/" + removed, method="DELETE")
    end(kept_base, 4)
    # Left behind, the removed Project's four would push out four of the
    # first twelve: never more than thirteen would be listed.
    wait_until(
        lambda: len(api(kept_base)["items"]) == 16,
        message="The ended terminals of a removed Project pushed out those of a remaining one",
    )
    listed = api(kept_base)
    for term in listed["items"]:
        api(kept_base + "/" + term["id"] + "?" + urlencode({"epoch": listed["epoch"]}), method="DELETE")
    assert api(kept_base)["items"] == []
    api("/api/projects/" + kept, method="DELETE")


def terminal_cwd():
    """Start a PTY in a workspace folder by request field; the path is never typed."""
    directory = ROOT / "test-workspaces" / "pty-cwd"
    project = api("/api/projects/new", accepted({"directory": str(directory)}))
    base = f"/api/workspaces/{project['workspaces'][0]['id']}/terminals"
    name = "it's a\\back slash"
    nested = directory / "nested" / name
    nested.mkdir(parents=True)
    (directory / "outside-link").symlink_to(ROOT)
    cwd = "nested/" + name
    term = api(base, {"cols": 80, "rows": 24, "cwd": cwd})
    assert term["cwd"] == cwd
    assert [t["cwd"] for t in gateway_json(base)["items"]] == [cwd]
    path = base + "/" + term["id"]
    api(
        path + "/input",
        {
            "epoch": term["epoch"],
            "data": base64.b64encode(b"pwd -P > here; exit 0\n").decode(),
        },
    )
    output, code = terminal_output(path, term["epoch"])
    assert code == 0, output
    assert (nested / "here").read_text() == str(nested.resolve()) + "\n"
    api(path + "?" + urlencode({"epoch": term["epoch"]}), method="DELETE")
    for escape in ("../..", "/tmp", "outside-link", "nested/../.."):
        status, reason = daemon_request(base, {"cwd": escape})
        assert status == 400 and "터미널을 열 폴더" in reason.decode(), (
            escape,
            status,
        )
    assert api(base)["items"] == []
    api("/api/projects/" + project["id"], method="DELETE")


if __name__ == "__main__":
    main()
