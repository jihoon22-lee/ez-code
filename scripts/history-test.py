#!/usr/bin/env python3
"""Exercise paginated history through the loopback Gateway and pinned providers."""

import base64
import http.client
import json
import os
import uuid
from pathlib import Path
from urllib.parse import quote, urlencode

from instance import accepted, ISOLATED, ROOT, daemon_json, every_pin_registered, gateway_cookie, wait_until

LIMIT = 40


class Native:
    def __init__(self, provider, config, workspace):
        self.config = config
        self.workspace = workspace
        self.protocol = config["protocol"]
        self.prefix = "/session" if self.protocol == "v1" else "/api/session"
        self.process = Path("/proc") / str(provider["pid"])
        self.start_time = self.process_time()
        args = (self.process / "cmdline").read_bytes().split(b"\0")
        assert b"serve" in args and args[args.index(b"--hostname") + 1] == b"127.0.0.1"
        assert (self.process / "exe").resolve() == Path(config["executable"]).resolve()
        profile = Path(config["profile"]).resolve()
        assert profile.is_relative_to(ROOT / "profiles")
        allowed = {
            b"HOME",
            b"XDG_DATA_HOME",
            b"OPENCODE_SERVER_PASSWORD"
            if self.protocol == "v1"
            else b"OPENCODE_PASSWORD",
        }
        environment = {}
        for entry in (self.process / "environ").read_bytes().split(b"\0"):
            key, sep, value = entry.partition(b"=")
            if sep and key in allowed:
                environment[key] = value
        assert os.fsdecode(environment[b"HOME"]) == str(profile / "home")
        assert os.fsdecode(environment[b"XDG_DATA_HOME"]) == str(profile / "data")
        credential_key = next(key for key in allowed if key.startswith(b"OPENCODE_"))
        credential = base64.b64encode(
            b"opencode:" + environment[credential_key]
        ).decode()
        self.headers = {
            "Authorization": "Basic " + credential,
            "Content-Type": "application/json",
        }
        if self.protocol == "v1":
            self.headers["x-opencode-directory"] = quote(str(workspace), safe="")
        self.port = int(args[args.index(b"--port") + 1])
        assert self.process_time() == self.start_time

    def process_time(self):
        return (self.process / "stat").read_text().rsplit(")", 1)[1].split()[19]

    def request(self, method, path, body=None):
        assert self.process_time() == self.start_time
        connection = http.client.HTTPConnection("127.0.0.1", self.port, timeout=15)
        try:
            connection.request(
                method, path, None if body is None else json.dumps(body), self.headers
            )
            with connection.getresponse() as response:
                content = response.read()
                assert 200 <= response.status < 300, (
                    self.protocol,
                    method,
                    path,
                    response.status,
                )
                if not content:
                    return None
                value = json.loads(content)
                return value if self.protocol == "v1" else value["data"]
        finally:
            connection.close()

    def messages(self, session):
        return self.prefix + "/" + quote(session, safe="") + "/message"

    def new_v1_user_message(self, session, text):
        return self.request(
            "POST",
            self.messages(session),
            {
                "noReply": True,
                "parts": [{"type": "text", "text": text}],
            },
        )


def gateway(path, status=200):
    access = json.loads((ROOT / "access.json").read_text())
    assert not access.get("Public"), "History requires the private loopback Gateway"
    connection = http.client.HTTPConnection("127.0.0.1", access["Local"], timeout=18)
    try:
        connection.request("GET", path, headers={"Cookie": gateway_cookie()})
        with connection.getresponse() as response:
            content = response.read()
            assert response.status == status, (path, response.status, status)
            return json.loads(content) if status == 200 else None
    finally:
        connection.close()


def export(session, query):
    access = json.loads((ROOT / "access.json").read_text())
    connection = http.client.HTTPConnection("127.0.0.1", access["Local"], timeout=60)
    try:
        connection.request(
            "GET",
            "/api/sessions/" + quote(session, safe="") + "/export?" + urlencode(query),
            headers={"Cookie": gateway_cookie()},
        )
        with connection.getresponse() as response:
            content = response.read()
            assert response.status == 200, (query, response.status, content[:200])
            return content.decode(), dict(response.getheaders())
    finally:
        connection.close()


NATIVE_PAGE = 100  # rows per Native history page the Daemon reads
RICH_PROMPT = "README 설치 절차를 정리해 줘"
RICH_REPLY = (
    "## 설치 절차\n\n1. 의존성 설치\n\n```bash\npnpm install\n```\n\n"
    "| 단계 | 명령 |\n| --- | --- |\n| 빌드 | `make build` |\n\n"
    "자세한 내용은 [설치 안내](https://example.com/install)를 보세요."
)
TOOL_ERROR = "fetch timed out after 30s"
REPLY_ERROR = "rate limited by the fixture provider"


LONG_MODEL = "demo-extended-reasoning-preview-2026-12-09"


def export_tokens(index):
    """Usage as Native reports it (TokenUsage.Info), so answer headers carry a token badge."""
    return {"input": 12000 + index, "output": 345, "reasoning": 0, "cache": {"read": 98000, "write": 0}}


def export_rows(tag):
    """330 Native rows (4 Native pages): every 10th hidden, a failing tool step
    and an errored reply in Session.StructuredError shape, a rich last turn."""
    rows = []
    for index in range(330):
        row = {"id": f"msg_export_{tag}_{index:04d}", "time": {"created": 10000 + index}}
        if index % 10 == 9:
            row.update({"type": "idle", "outcome": "succeeded"})
        elif index % 2 == 0:
            row.update({"type": "user", "text": f"export {tag} question {index:04d}"})
        else:
            row.update({"type": "assistant", "agent": "build", "finish": "stop",
                        "time": {"created": 10000 + index, "completed": 10000 + index},
                        "model": {"id": "demo", "providerID": "demo"}, "tokens": export_tokens(index),
                        "content": [{"type": "text", "text": f"export {tag} answer {index:04d}"}]})
        rows.append(row)
    failing = rows[323]
    failing["finish"] = "error"
    failing["error"] = {"type": "provider_error", "message": REPLY_ERROR}
    rows[328]["text"] = RICH_PROMPT
    rows[329] = {
        "id": f"msg_export_{tag}_0329", "type": "assistant", "agent": "build", "finish": "stop",
        "time": {"created": 10329, "completed": 10330}, "model": {"id": LONG_MODEL, "providerID": "demo"},
        "tokens": export_tokens(329),
        "content": [
            {"type": "text", "text": "먼저 확인해 볼게요."},
            {"type": "tool", "id": "prt_fetch", "name": "webfetch", "time": {"created": 10329, "ran": 10329, "completed": 10330},
             "state": {"status": "error", "input": {"url": "https://example.com/slow"},
                       "error": {"type": "tool_error", "message": TOOL_ERROR},
                       "content": [{"type": "text", "text": TOOL_ERROR}]}},
            {"type": "text", "text": RICH_REPLY},
        ],
    }
    return rows


def import_session(native, provider, project, workspace, rows, title):
    template = create(provider, project).split("~", 1)[1]
    info = native.request("GET", native.prefix + "/" + template)
    info["id"] = "ses_" + uuid.uuid4().hex
    info["title"] = title
    imported = native.request("POST", "/api/experimental/session/import",
                              {"info": info, "messages": rows, "location": {"directory": str(workspace)}})
    session = provider["id"] + "~" + imported["id"]
    wait_until(lambda: any(row["key"] == session for row in daemon_json("/api/state")["sessions"]),
               message="Imported export fixture did not appear")
    return session


def check_export(provider, config, tag):
    """The Daemon's export walks four Native pages (two re-read in the second
    pass) and agrees with the paged API; from/to straddle a Native page
    boundary; StructuredError tool and reply errors reach transcript and export."""
    workspace, project = registered_workspace(tag + "-export")
    native = Native(provider, config, workspace)
    rows = export_rows(tag)
    session = import_session(native, provider, project, workspace, rows, "Export fixture")
    sid = session.split("~", 1)[1]
    raw = native.request("GET", native.messages(sid) + "?" + urlencode({"limit": NATIVE_PAGE, "order": "desc"}))
    assert [r["id"] for r in raw] == [r["id"] for r in reversed(rows[-NATIVE_PAGE:])], "Native page 1 is not the newest 100 rows"

    paged, pages = flatten(session, page(session))
    visible = [r["id"] for r in rows if r["type"] != "idle"]
    assert [m["id"] for m in paged] == visible and len(rows) > 3 * NATIVE_PAGE
    body, headers = export(session, {"format": "json"})
    document = json.loads(body)
    assert document["omittedOlder"] == 0 and not document["truncated"]
    exported = [(m["id"], m["role"], m["text"]) for m in document["messages"]]
    assert exported == [(m["id"], m["role"], m["text"]) for m in paged], (len(exported), len(paged))
    assert headers["Content-Type"].startswith("application/json")

    # from/to on either side of the boundary between Native pages 2 and 1.
    boundary = len(rows) - NATIVE_PAGE
    older = [r["id"] for r in rows[boundary - 8:boundary] if r["type"] != "idle"]
    newer = [r["id"] for r in rows[boundary:boundary + 8] if r["type"] != "idle"]
    ranged = json.loads(export(session, {"format": "json", "from": older[0], "to": newer[-1]})[0])
    assert [m["id"] for m in ranged["messages"]] == older + newer

    markdown, headers = export(session, {"format": "markdown", "tools": "1"})
    disposition = headers["Content-Disposition"]
    assert disposition.startswith('attachment; filename="conversation-') and "filename*=UTF-8''Export%20fixture-" in disposition, disposition
    users = [m for m in paged if m["role"] == "user"]
    assert markdown.startswith("# Export fixture\n") and markdown.count("\n## 사용자") == len(users)
    positions = [markdown.index(m["text"] + "\n") for m in users]
    assert positions == sorted(positions), "Markdown export is out of order"
    assert f"> **도구** `webfetch` · 오류 · 1ms\n> 입력: `https://example.com/slow`\n> 오류: {TOOL_ERROR}" in markdown
    assert f"> **오류** provider_error: {REPLY_ERROR}" in markdown
    # Every reply on the real binaries is finished, so no "unfinished" marker,
    # and a failed call's message shows once (as the error, not again as output).
    assert "응답이 끝나지 않았습니다" not in markdown
    assert markdown.count(TOOL_ERROR) == 1, markdown.count(TOOL_ERROR)

    timeline = gateway(message_route(session) + "?" + urlencode({"limit": 10, "timeline": 1}))["messages"]
    tool = next(p for m in timeline for p in m.get("parts", []) if p["kind"] == "tool")
    reply = next(p for m in timeline for p in m.get("parts", []) if p["kind"] == "error")
    assert tool["error"] == TOOL_ERROR and tool["status"] == "error" and tool.get("durationMs") == 1 and not tool.get("output"), tool
    assert reply["name"] == "provider_error" and reply["error"] == REPLY_ERROR, reply
    print(
        f"V2 export ({tag}): {len(rows)} Native rows over 4 Native pages, {len(exported)} messages match the paged API in order; "
        f"from/to across the Native page boundary; StructuredError tool and reply errors in transcript and export",
        flush=True,
    )
    return {"key": session, "prompt": RICH_PROMPT, "toolError": TOOL_ERROR, "replyError": REPLY_ERROR}


def message_route(session):
    return "/api/sessions/" + quote(session, safe="") + "/messages"


def page(session, cursor=""):
    query = {"limit": LIMIT}
    if cursor:
        query["cursor"] = cursor
    data = gateway(message_route(session) + "?" + urlencode(query))
    assert isinstance(data["messages"], list) and not data.get("offline")
    return data


def flatten(session, first):
    pages = [first]
    seen = set()
    while cursor := pages[-1].get("older"):
        assert cursor not in seen and len(pages) <= 10, "older cursor failed to advance"
        seen.add(cursor)
        pages.append(page(session, cursor))
    return [
        message for result in reversed(pages) for message in result["messages"]
    ], pages


def registered_workspace(protocol):
    workspace = ROOT / "test-workspaces" / ("history-" + protocol)
    workspace.mkdir()
    project = daemon_json("/api/projects", accepted({"directory": str(workspace)}))
    return workspace, project


def create(provider, project):
    return daemon_json(
        "/api/sessions",
        {
            "provider": provider["id"],
            "project": project["id"],
            "workspace": project["workspaces"][0]["id"],
            "agent": "build",
            "model": "demo/demo",
            "title": "Pagination fixture",
        },
    )["key"]


def v1_history(provider, config):
    workspace, project = registered_workspace("v1")
    native = Native(provider, config, workspace)
    session = create(provider, project)
    sid = session.split("~", 1)[1]
    requests = daemon_json("/ipc")["modelRequests"]
    originals = [
        native.new_v1_user_message(sid, f"V1 fixture {index:03d}")
        for index in range(120)
    ]
    first = page(session)
    assert first["epoch"] == provider["epoch"] and len(first["messages"]) == LIMIT
    assert isinstance(first["older"], str) and first["older"]
    newly_added = native.new_v1_user_message(sid, "new V1 head message")["info"]["id"]
    chronological, pages = flatten(session, first)
    assert [message["id"] for message in chronological] == [
        m["info"]["id"] for m in originals
    ]
    assert [len(result["messages"]) for result in pages] == [40, 40, 40]
    assert page(session)["messages"][-1]["id"] == newly_added
    assert daemon_json("/ipc")["modelRequests"] == requests

    old = originals[0]
    message_id = old["info"]["id"]
    appended = {
        **old["parts"][0],
        "id": "prt_" + uuid.uuid4().hex,
        "text": "appended old part",
    }
    native.request(
        "PATCH",
        native.messages(sid)
        + "/"
        + quote(message_id, safe="")
        + "/part/"
        + appended["id"],
        appended,
    )
    refreshed = gateway(message_route(session) + "/" + quote(message_id, safe=""))
    assert refreshed["epoch"] == provider["epoch"]
    assert refreshed["message"]["id"] == message_id
    assert "appended old part" in refreshed["message"]["text"]
    assert "V1 fixture 000" in refreshed["message"]["text"]
    assert chronological[0]["text"] != refreshed["message"]["text"]
    print(
        "V1 history: 120 ordered unique records, stable older cursor during new append, same message ID after late part",
        flush=True,
    )
    return first["older"], {"key": session, "earliest": refreshed["message"]["text"]}


def v2_history(provider, config, foreign_cursor=None, label=None):
    tag = label or config["id"]
    workspace, project = registered_workspace(tag)
    native = Native(provider, config, workspace)
    template = create(provider, project).split("~", 1)[1]
    info = native.request("GET", native.prefix + "/" + template)
    info["id"] = "ses_" + uuid.uuid4().hex
    rows = []
    for index in range(180):
        # Equal timestamps and descending IDs ensure that only Native sequence
        # order produces the correct result, even across filtered idle rows.
        row = {
            "id": f"msg_history_fixture_{180 - index:04}",
            "time": {"created": 5000},
            "type": "idle",
            "outcome": "succeeded",
        }
        if index % 3 == 0:
            row.update({"type": "user", "text": f"V2 {tag} fixture {index:03d}"})
            del row["outcome"]
        elif index % 3 == 1:
            row.update(
                {
                    "time": {"created": 5000, "completed": 5000},
                    "type": "assistant",
                    "agent": "build",
                    "model": {"id": "demo", "providerID": "demo"},
                    "finish": "stop",
                    "content": [{"type": "text", "text": f"V2 {tag} fixture {index:03d}"}],
                }
            )
            del row["outcome"]
        rows.append(row)
    imported = native.request(
        "POST",
        "/api/experimental/session/import",
        {
            "info": info,
            "messages": rows,
            "location": {"directory": str(workspace)},
        },
    )
    sid = imported["id"]
    session = provider["id"] + "~" + sid
    wait_until(
        lambda: any(
            row["key"] == session and row["project"] == project["id"]
            for row in daemon_json("/api/state")["sessions"]
        ),
        message="Native imported history did not appear in the registered workspace",
    )
    wait_until(
        lambda: any(hit["session"] == session for hit in
                    (gateway("/api/search?" + urlencode({"q": f"V2 {tag} fixture 000"})).get("messages") or [])),
        timeout=40, message="Unread Native history did not reach the background search index",
    )
    if foreign_cursor:
        gateway(message_route(session) + "?" + urlencode({"cursor": foreign_cursor}), 409)
    hidden_head = gateway(message_route(session) + "?limit=1")
    assert hidden_head["messages"] == [] and hidden_head["older"]
    after_hidden = gateway(
        message_route(session)
        + "?"
        + urlencode({"limit": 1, "cursor": hidden_head["older"]})
    )
    assert [message["id"] for message in after_hidden["messages"]] == [rows[-2]["id"]]
    first = page(session)
    assert first["epoch"] == provider["epoch"] and first["older"]
    prior_older = page(session, first["older"])
    requests = daemon_json("/ipc")["modelRequests"]
    daemon_json("/ipc/test-model/hold", method="POST")
    try:
        daemon_json(
            "/api/sessions/" + quote(session, safe="") + "/prompt",
            {"text": "Continue the isolated history."},
        )

        def current_assistant():
            newest = page(session)["messages"]
            return next(
                (
                    m
                    for m in newest
                    if m["role"] == "assistant"
                    and not m["id"].startswith("msg_history_fixture_")
                ),
                None,
            )

        live = wait_until(
            current_assistant, message="No assistant row while local stream was held"
        )
        live_route = message_route(session) + "/" + quote(live["id"], safe="")
        before_finish = gateway(live_route)
        # Native's copy of the message while the model is held: empty on
        # 2.2.5 and 2.4.3, the text streamed so far on 2.5.1. The finished
        # message continues it under the same ID.
        held_text = before_finish["message"]["text"]
        assert before_finish["epoch"] == provider["epoch"]
        during = page(session, first["older"])
        assert prior_older["messages"] == during["messages"]
    finally:
        daemon_json("/ipc/test-model/release", method="POST")

    def completed():
        result = gateway(live_route)
        return result if "완료했습니다." in result["message"]["text"] else None

    final = wait_until(
        completed, message="Canonical single-message update did not arrive"
    )
    assert final["message"]["id"] == live["id"] and final["message"]["text"].startswith(held_text), (held_text, final)
    assert daemon_json("/ipc")["modelRequests"] == requests + 1
    chronological, pages = flatten(session, first)
    expected = [row["id"] for row in rows if row["type"] in ("user", "assistant")]
    assert [message["id"] for message in chronological] == expected and len(
        expected
    ) == 120
    assert len(pages) == 5 and not pages[-1].get("older")
    print(
        f"V2 history ({tag}): 180 native rows / 120 visible IDs in order, cursor stable across a new streamed turn, same message ID updated "
        f"(while held, Native's copy held {len(held_text)} characters of it)",
        flush=True,
    )
    return first["older"], {"key": session, "earliest": chronological[0]["text"]}


def main():
    assert ISOLATED and os.environ.get("EZ_CODE_TEST_MODEL_CONTROL") == "1", (
        "Run an isolated test-stack history mode"
    )
    raw_configs = every_pin_registered()
    providers = {p["id"]: p for p in daemon_json("/api/state")["providers"]}
    values = [providers[c["id"]] for c in raw_configs]
    assert all(p["health"]["api"] and p["health"]["stream"] for p in values)
    # Every later version refuses the first one's cursor.
    fixtures, foreign = [], None
    for provider, config in zip(values, raw_configs, strict=True):
        if config["protocol"] == "v1":
            cursor, fixture = v1_history(provider, config)
        else:
            cursor, fixture = v2_history(provider, config, foreign)
        foreign = foreign or cursor
        fixtures.append(fixture)
    rich = [check_export(provider, config, config["id"]) for provider, config in zip(values, raw_configs, strict=True)]
    fd = os.open(ROOT / "copy-browser.json", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as output:
        json.dump(rich, output)
    fd = os.open(
        ROOT / "history-browser.json", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600
    )
    with os.fdopen(fd, "w") as output:
        json.dump(fixtures, output)


if __name__ == "__main__":
    main()
