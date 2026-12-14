#!/usr/bin/env python3
"""Prove the experimental read-only A2A endpoint on every pinned Native binary.

Two isolated Projects get fixture-model sessions; `scripts/dev a2a enable`
turns the endpoint on for the first only. Everything is then asked through
the loopback Gateway as an A2A client would: the Agent Card, ListTasks and
GetTask with the Project's bearer token, a run held by the test model seen as
TASK_STATE_WORKING and then TASK_STATE_COMPLETED on each binary, the other
Project's session and endpoint refused as if they did not exist, every
JSON-RPC error the endpoint promises, the Gateway's Origin and Host checks,
the body limit, the failure throttle (which never shuts out the right
token), token rotation and disable. Last, no
token reaches /api/state, the diagnostics, the role logs, a diagnose bundle
or the registry (which keeps only its SHA-256).
"""

import contextlib
import hashlib
import http.client
import json
import os
import re
import sqlite3
import subprocess
import tarfile
from pathlib import Path
from urllib.parse import quote

from instance import accepted, ISOLATED, ROOT, every_pin_registered, registered_providers, wait_until
from instance import daemon_json as api

SCRIPTS = Path(__file__).resolve().parent
CONTROL = SCRIPTS / "dev"
CARD_FIELDS = {
    "name", "description", "version", "supportedInterfaces", "capabilities",
    "defaultInputModes", "defaultOutputModes", "skills", "securitySchemes", "securityRequirements",
}  # fmt: skip
TASK_FIELDS = {"id", "contextId", "status", "metadata"}


def port():
    return json.loads((ROOT / "access.json").read_text())["Local"]


def gateway(method, path, body=None, headers=None):
    """One request to the loopback Gateway: (status, headers, body bytes).
    The headers answer to any spelling of a name, as HTTP has it."""
    connection = http.client.HTTPConnection("127.0.0.1", port(), timeout=20)
    try:
        if isinstance(body, (dict, list)):
            body = json.dumps(body).encode()
        connection.request(method, path, body, headers or {})
        with connection.getresponse() as response:
            return response.status, response.headers, response.read()
    finally:
        connection.close()


def a2a_path(project, card=False):
    path = "/a2a/" + quote(project, safe="")
    return path + "/.well-known/agent-card.json" if card else path


def card(project, token):
    headers = {"Authorization": "Bearer " + token} if token is not None else {}
    return gateway("GET", a2a_path(project, card=True), headers=headers)


def rpc(project, token, method, params=None, *, version="1.0", request_id=1, headers=None, raw=None):
    sent = {"Content-Type": "application/json"}
    if token is not None:
        sent["Authorization"] = "Bearer " + token
    if version is not None:
        sent["A2A-Version"] = version
    sent.update(headers or {})
    body = raw
    if body is None:
        body = {"jsonrpc": "2.0", "method": method}
        if request_id is not None:
            body["id"] = request_id
        if params is not None:
            body["params"] = params
    status, answer_headers, data = gateway("POST", a2a_path(project), body, sent)
    answer = json.loads(data) if status == 200 else data
    if status == 200:
        assert answer_headers.get("Content-Type") == "application/json", answer_headers
    return status, answer


def result(project, token, method, params=None):
    status, answer = rpc(project, token, method, params)
    assert status == 200 and "result" in answer and "error" not in answer, (method, params, status, answer)
    return answer["result"]


def error_code(project, token, method, params=None, **options):
    status, answer = rpc(project, token, method, params, **options)
    assert status == 200 and "error" in answer and "result" not in answer, (method, status, answer)
    return answer["error"]["code"]


def enable(project):
    done = subprocess.run([CONTROL, "a2a", "enable", project], capture_output=True, text=True, timeout=30, check=False)
    assert done.returncode == 0, (done.returncode, done.stderr)
    lines = dict(line.split(": ", 1) for line in done.stdout.splitlines() if ": " in line)
    token = lines["token"]
    assert re.fullmatch(r"[A-Za-z0-9_-]{43}", token), "the token is not 32 bytes of unpadded base64url"
    assert "shown only this once" in done.stderr, done.stderr
    return {
        "token": token,
        "endpoint": lines["endpoint (loopback)"],
        "card": lines["agent-card (loopback)"],
        "printed": done.stdout + done.stderr,
    }


def control(*args):
    done = subprocess.run([CONTROL, "a2a", *args], capture_output=True, text=True, timeout=30, check=False)
    return done.returncode, done.stdout + done.stderr


def providers_ready():
    rows = api("/api/state")["providers"]
    assert all(p["lifecycle"] != "failed" for p in rows), rows
    if len(rows) == len(registered_providers()) and all(p["lifecycle"] == "running" and all(p["health"].values()) and p["models"] for p in rows):
        return sorted(rows, key=lambda p: tuple(int(part) for part in p["version"].split(".")))
    return None


def register(name):
    folder = ROOT / "test-workspaces" / name
    folder.mkdir(parents=True)
    return api("/api/projects", accepted({"directory": str(folder)}))


def create(provider, project, title):
    return api(
        "/api/sessions",
        {
            "provider": provider["id"],
            "project": project["id"],
            "workspace": project["workspaces"][0]["id"],
            "agent": "build",
            "model": "demo/demo",
            "title": title,
        },
    )["key"]


def session_url(key):
    return "/api/sessions/" + quote(key, safe="")


def finished_run(key):
    return any(item["kind"] == "run" and item["status"] == "succeeded" for item in api(session_url(key) + "/execution")["items"])


def session_status(key):
    return next((s["status"] for s in api("/api/state")["sessions"] if s["key"] == key), None)


def check_card(project, enabled, other, foreign):
    unauthorized = []
    for token in (None, "", "wrong-" + enabled["token"][6:], foreign):
        status, headers, body = card(project["id"], token)
        unauthorized.append((status, headers.get("WWW-Authenticate"), body))
    status, headers, body = card(other["id"], enabled["token"])
    unauthorized.append((status, headers.get("WWW-Authenticate"), body))
    status, headers, body = card("not-a-project", enabled["token"])
    unauthorized.append((status, headers.get("WWW-Authenticate"), body))
    assert all(item == unauthorized[0] for item in unauthorized), unauthorized
    assert unauthorized[0][0] == 401 and unauthorized[0][1] == 'Bearer realm="ez-code-a2a"', unauthorized[0]

    status, headers, body = card(project["id"], enabled["token"])
    assert status == 200 and headers.get("Content-Type") == "application/json", (status, headers)
    shown = json.loads(body)
    assert set(shown) == CARD_FIELDS, sorted(shown)
    assert shown["name"] == "ez-code · " + project["name"], shown["name"]
    assert shown["supportedInterfaces"] == [{"url": enabled["endpoint"], "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}], shown["supportedInterfaces"]
    assert enabled["card"] == enabled["endpoint"] + "/.well-known/agent-card.json", enabled
    assert shown["capabilities"] == {"streaming": False, "pushNotifications": False, "extendedAgentCard": False}, shown["capabilities"]
    assert shown["defaultInputModes"] == shown["defaultOutputModes"] == ["application/json"], shown
    assert [skill["id"] for skill in shown["skills"]] == ["session-status"] and all(
        set(skill) == {"id", "name", "description", "tags"} for skill in shown["skills"]
    ), shown["skills"]
    assert shown["securitySchemes"] == {"bearer": {"httpAuthSecurityScheme": {"scheme": "Bearer", "bearerFormat": "opaque"}}}, shown
    assert shown["securityRequirements"] == [{"schemes": {"bearer": {"list": []}}}], shown
    print("agent card:", json.dumps(shown, ensure_ascii=False), flush=True)
    print(f"card: 401 alike for no, empty, wrong and another Project's token, another and an unknown Project; 200 with the token, endpoint {enabled['endpoint']}", flush=True)
    return unauthorized[0]


def tasks_of(project, token, **params):
    found, page_token = [], ""
    while True:
        query = dict(params, pageSize=params.get("pageSize", 100))
        if page_token:
            query["pageToken"] = page_token
        page = result(project["id"], token, "ListTasks", query)
        assert set(page) == {"tasks", "nextPageToken", "pageSize", "totalSize"}, page
        found += page["tasks"]
        page_token = page["nextPageToken"]
        if not page_token:
            assert page["totalSize"] == len(found), page
            return found


def check_tasks(project, token, keys, titles, providers):
    tasks = tasks_of(project, token)
    assert sorted(task["id"] for task in tasks) == sorted(keys), (tasks, keys)
    for task in tasks:
        assert set(task) == TASK_FIELDS and task["contextId"] == task["id"], task
        assert set(task["metadata"]) == {"title", "provider"} and task["metadata"]["title"] == titles[task["id"]], task
        assert task["metadata"]["provider"] in providers, task
        assert set(task["status"]) <= {"state", "timestamp"} and task["status"]["state"].startswith("TASK_STATE_"), task
    stamps = [task["status"].get("timestamp", "") for task in tasks]
    assert stamps == sorted(stamps, reverse=True), stamps
    return {task["id"]: task["status"]["state"] for task in tasks}


def check_runs(project, token, keys, other_key):
    """Held runs read as WORKING on each binary, then COMPLETED."""
    api("/ipc/test-model/hold", method="POST")
    try:
        for key in keys:
            api(session_url(key) + "/prompt", {"text": "A2A 조회 중 실행을 확인합니다."})
        working = wait_until(
            lambda: (found := tasks_of(project, token, status="TASK_STATE_WORKING")) and len(found) == len(keys) and found,
            timeout=40,
            message="the held runs were not seen as TASK_STATE_WORKING",
        )
        assert sorted(task["id"] for task in working) == sorted(keys), working
        for key in keys:
            got = result(project["id"], token, "GetTask", {"id": key})
            assert got["status"]["state"] == "TASK_STATE_WORKING", got
    finally:
        api("/ipc/test-model/release", method="POST")
    for key in keys:
        wait_until(lambda key=key: finished_run(key) and session_status(key) not in ("running", "busy", "retry"), timeout=60,
                   message=f"the run of {key} did not finish")  # fmt: skip
        wait_until(
            lambda key=key: result(project["id"], token, "GetTask", {"id": key, "historyLength": 0})["status"]["state"] == "TASK_STATE_COMPLETED",
            timeout=20,
            message=f"{key} did not read as TASK_STATE_COMPLETED",
        )
    completed = tasks_of(project, token, status="TASK_STATE_COMPLETED")
    assert {task["id"] for task in completed} >= set(keys) and other_key not in {t["id"] for t in completed}, completed
    print(f"runs: {len(keys)} held runs (one per binary) read TASK_STATE_WORKING through ListTasks and GetTask, then TASK_STATE_COMPLETED", flush=True)


def check_errors(project, other, token, other_key):
    pid = project["id"]
    missing = rpc(pid, token, "GetTask", {"id": "openai~ses_does_not_exist"})[1]["error"]
    theirs = rpc(pid, token, "GetTask", {"id": other_key})[1]["error"]
    assert missing["code"] == theirs["code"] == -32001 and missing["message"] == theirs["message"], (missing, theirs)
    for detail in (missing["data"][0], theirs["data"][0]):
        assert (detail["@type"], detail["reason"], detail["domain"]) == ("type.googleapis.com/google.rpc.ErrorInfo", "TASK_NOT_FOUND", "a2a-protocol.org"), detail
    assert theirs["data"][0]["metadata"]["taskId"] == other_key
    for method in ("ListTasks", "GetTask"):
        status, answer = rpc(other["id"], token, method, {"id": other_key})
        assert status == 401, (method, status, answer)
    assert error_code(pid, token, "ListTasks", version=None) == -32009
    assert error_code(pid, token, "ListTasks", version="0.3") == -32009
    for method in ("SendMessage", "CancelTask", "SendStreamingMessage", "SubscribeToTask", "GetExtendedAgentCard"):
        assert error_code(pid, token, method, {"message": {"role": "ROLE_USER", "parts": [{"text": "hi"}]}}) == -32004, method
    for method in ("CreateTaskPushNotificationConfig", "GetTaskPushNotificationConfig", "ListTaskPushNotificationConfigs", "DeleteTaskPushNotificationConfig"):
        assert error_code(pid, token, method, {}) == -32003, method
    assert error_code(pid, token, "tasks/list") == -32601
    for size in (0, 101):
        assert error_code(pid, token, "ListTasks", {"pageSize": size}) == -32602, size
    assert error_code(pid, token, "ListTasks", {"pageToken": "not-a-cursor"}) == -32602
    assert error_code(pid, token, "ListTasks", {"statusTimestampAfter": "yesterday"}) == -32602
    assert error_code(pid, token, "GetTask", {}) == -32602
    assert error_code(pid, token, "ListTasks", raw=b'{"jsonrpc":') == -32700
    assert error_code(pid, token, "ListTasks", raw=b'[{"jsonrpc":"2.0","id":1,"method":"ListTasks"}]') == -32600
    status, answer = rpc(pid, token, "SendMessage", {"message": {}}, request_id=None)
    assert status == 204 and answer == b"", (status, answer)
    print("errors: GetTask of the other Project's session = unknown key = -32001 TASK_NOT_FOUND; other endpoint with this token 401; "
          "-32009 without or with 0.3 A2A-Version; -32004, -32003, -32601, -32602, -32700, -32600 as promised; notification 204", flush=True)  # fmt: skip


def check_paging(project, token, keys):
    first = result(project["id"], token, "ListTasks", {"pageSize": 1})
    assert first["pageSize"] == 1 and first["totalSize"] == len(keys) and len(first["tasks"]) == 1 and first["nextPageToken"], first
    second = result(project["id"], token, "ListTasks", {"pageSize": 1, "pageToken": first["nextPageToken"]})
    assert second["tasks"][0]["id"] != first["tasks"][0]["id"], (first, second)
    last = result(project["id"], token, "ListTasks", {"pageSize": len(keys)})
    assert last["nextPageToken"] == "" and len(last["tasks"]) == len(keys), last
    one = result(project["id"], token, "ListTasks", {"contextId": keys[0]})
    assert [task["id"] for task in one["tasks"]] == [keys[0]] and one["totalSize"] == 1, one
    print("ListTasks (pageSize 1):", json.dumps(first, ensure_ascii=False), flush=True)


def check_gateway(project, token):
    path = a2a_path(project["id"])
    body = {"jsonrpc": "2.0", "id": 1, "method": "ListTasks"}
    headers = {"Authorization": "Bearer " + token, "A2A-Version": "1.0", "Content-Type": "application/json"}
    own = f"http://127.0.0.1:{port()}"
    assert gateway("POST", path, body, headers)[0] == 200
    assert gateway("POST", path, body, dict(headers, Origin=own))[0] == 200
    for origin in ("https://evil.example", "null"):
        assert gateway("POST", path, body, dict(headers, Origin=origin))[0] == 403, origin
        assert gateway("GET", a2a_path(project["id"], card=True), None, dict(headers, Origin=origin))[0] == 403, origin
    assert gateway("POST", path, body, dict(headers, Host=f"evil.example:{port()}"))[0] == 403
    # The control routes stay on the Daemon's socket.
    status, _, data = gateway("GET", "/ipc/a2a", None, headers)
    assert status != 200 or b'"projects"' not in data, status
    big = json.dumps({"jsonrpc": "2.0", "id": 1, "method": "ListTasks", "params": {"contextId": "x" * (64 << 10)}}).encode()
    status, _, _ = gateway("POST", path, big, headers)
    assert status == 413, status
    print("gateway: no Origin and its own Origin pass, foreign Origin and Host 403, no cookie needed, /ipc not reachable, >64 KiB 413", flush=True)


def check_throttle(other, reference):
    """Twenty failures a minute on a path, then 429 for the rest of it, alike
    for a registered Project that is off and for one that does not exist.
    Earlier checks may already have counted failures on these paths, and the
    minute may turn over meanwhile, so the 429 is awaited rather than counted
    to the request (the Go tests count it exactly)."""
    for project in (other["id"], "no-such-project"):
        refused = 0
        for _ in range(45):
            status, headers, body = card(project, "wrong")
            if status == 429:
                break
            assert (status, headers.get("WWW-Authenticate"), body) == reference, (project, status)
            refused += 1
        assert status == 429 and 1 <= int(headers["Retry-After"]) <= 60, (project, status, headers)
        assert refused <= 40, refused
    print("throttle: failures past 20 in a minute answered 429 with Retry-After, for a disabled and an unknown Project alike", flush=True)


def check_real_client(project, token):
    """Failures on a path never shut out the client that holds its token, and
    a lookup is not Daemon activity: the watermark a rollback compares stays
    where it was, whether the lookup was answered or refused."""
    before = api("/ipc/update/admission")["watermark"]
    for _ in range(3):
        for _ in range(45):
            if card(project["id"], "wrong")[0] == 429:
                break
        else:
            raise AssertionError("failed attempts were never throttled")
        status = card(project["id"], token)[0]
        tasks = result(project["id"], token, "ListTasks")["tasks"]
        refused = rpc(project["id"], "wrong", "ListTasks")[0]
        # The minute may have turned over between the requests; then try again.
        if refused == 429:
            break
    else:
        raise AssertionError("the throttled minute kept turning over")
    assert status == 200 and tasks, (status, tasks)
    assert api("/ipc/update/admission")["watermark"] == before, "A2A lookups were recorded as Daemon activity"
    print("throttled path: the right token still read the card and the tasks; lookups left the release watermark unchanged", flush=True)


def diagnose_bundle():
    out = ROOT / "a2a-diagnose"
    done = subprocess.run([str(CONTROL), "diagnose", "--output", str(out)], capture_output=True, text=True, timeout=60, check=False)
    assert done.returncode == 0, (done.returncode, done.stderr)
    bundle = Path(done.stdout.strip().splitlines()[-1])
    members = {}
    with tarfile.open(bundle, "r:gz") as archive:
        for member in archive.getmembers():
            members[member.name] = archive.extractfile(member).read().decode(errors="replace")
    return members


def check_privacy(tokens, printed):
    needles = {f"token {i + 1}": token for i, token in enumerate(tokens)}

    def found(text):
        return sorted(name for name, needle in needles.items() if needle in text)

    for what, text in (
        ("/api/state", json.dumps(api("/api/state"), ensure_ascii=False)),
        ("/api/diagnostics", json.dumps(api("/api/diagnostics"), ensure_ascii=False)),
        ("/ipc/a2a", json.dumps(api("/ipc/a2a"))),
        ("scripts/dev a2a status", control("status")[1]),
    ):
        assert not found(text), f"{what} holds {found(text)}"
    for name in ("daemon.log", "daemon.log.1", "gateway.log", "gateway.log.1"):
        path = ROOT / name
        # The rotated copies exist only once a log has grown past its limit.
        assert path.exists() or name.endswith(".1"), f"{name} is missing"
        if path.exists():
            assert not found(path.read_text(errors="replace")), f"{name} holds a token"
    for name, text in diagnose_bundle().items():
        assert not found(text), f"{name} in the diagnose bundle holds a token"
    for name in ("projects.sqlite", "projects.sqlite-wal"):
        path = ROOT / name
        if path.exists():
            raw = path.read_bytes()
            assert not any(token.encode() in raw for token in tokens), f"{name} holds a token"
    # The search finds them where they are, so its silence above means something.
    assert found(printed) == sorted(needles), "the enable output did not hold the tokens"
    events = {e["code"] for e in api("/api/diagnostics")["events"]}
    assert {"a2a.enabled", "a2a.disabled"} <= events, events
    print("privacy: no token in /api/state, diagnostics, /ipc/a2a, status, role logs, a diagnose bundle or projects.sqlite; enable/disable events noted", flush=True)


def main():
    if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
        raise SystemExit("Use ./scripts/test-stack a2a in a private test instance")
    assert "a2a-v1" in api("/ipc")["features"]
    pinned = [row["version"] for row in every_pin_registered()]
    providers = wait_until(providers_ready, timeout=80, message=f"The Providers of {pinned} must be ready")
    assert [p["version"] for p in providers] == pinned, [p["version"] for p in providers]
    alpha, beta = register("a2a-alpha"), register("a2a-beta")
    titles = {}
    alpha_keys = []
    for provider in providers:
        title = "A2A 조회 · " + provider["version"]
        key = create(provider, alpha, title)
        titles[key] = title
        alpha_keys.append(key)
    beta_key = create(providers[0], beta, "다른 프로젝트")
    api(session_url(beta_key) + "/prompt", {"text": "다른 프로젝트의 실행입니다."})
    wait_until(lambda: finished_run(beta_key), timeout=60, message="the other Project's run did not finish")

    code, text = control("status")
    assert code == 0 and "off for every Project" in text, text
    code, text = control("enable", "not-a-project")
    assert code != 0 and "not registered" in text, text
    enabled = enable(alpha["id"])
    printed = enabled["printed"]
    code, text = control("status")
    assert code == 0 and alpha["id"] in text and beta["id"] not in text and enabled["token"] not in text, text
    token = enabled["token"]
    with contextlib.closing(sqlite3.connect((ROOT / "projects.sqlite").as_uri() + "?mode=ro", uri=True)) as db:
        rows = db.execute("SELECT project, token_hash FROM a2a_tokens").fetchall()
    assert rows == [(alpha["id"], hashlib.sha256(token.encode()).hexdigest())], "the registry must keep only the token's SHA-256"

    reference = check_card(alpha, enabled, beta, "x" * 43)
    states = check_tasks(alpha, token, alpha_keys, titles, {p["id"] for p in providers})
    print("ListTasks before any run:", states, flush=True)
    check_runs(alpha, token, alpha_keys, beta_key)
    check_errors(alpha, beta, token, beta_key)
    check_paging(alpha, token, alpha_keys)
    check_gateway(alpha, token)

    rotated = enable(alpha["id"])
    printed += rotated["printed"]
    assert rotated["token"] != token
    assert card(alpha["id"], token)[0] == 401 and card(alpha["id"], rotated["token"])[0] == 200
    print("rotation: enabling again issued a new token; the old one answers 401 at once", flush=True)
    code, text = control("disable", alpha["id"])
    assert code == 0, text
    status, headers, body = card(alpha["id"], rotated["token"])
    assert (status, headers.get("WWW-Authenticate"), body) == reference, "a disabled Project must answer like any refusal"
    assert rpc(alpha["id"], rotated["token"], "ListTasks")[0] == 401
    code, text = control("status")
    assert "off for every Project" in text, text
    print("disable: the token answers 401; status lists nothing", flush=True)

    check_throttle(beta, reference)
    # Last, because it leaves the path throttled for the rest of the minute.
    again = enable(alpha["id"])
    printed += again["printed"]
    check_real_client(alpha, again["token"])
    check_privacy([token, rotated["token"], again["token"]], printed)
    print("A2A read-only endpoint verified on every pinned provider.", flush=True)


if __name__ == "__main__":
    main()
