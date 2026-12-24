#!/usr/bin/env python3
"""A coding agent CLI that speaks ACP and does what the prompt names: no account, no model.

    acp_fixture.py --acp [--plain] --store <folder>

It stands in for a CLI a user registers with its arguments. With --plain it
offers neither models nor modes. Its sessions are files in the store, so that
they outlive the process. The first word of a prompt it knows decides:

  work   says its plan, asks before it changes a file, changes it, runs a command
  long   asks for a change of many lines
  ask    asks a question that takes one or two of its answers
  wait   works until it is stopped
  fail   ends with an error of the model's
"""

import difflib
import json
import os
import sys
import threading
import uuid
from pathlib import Path

VERSION = "0.4.2"
PLAN = ("설정 파일 확인", "제한 시간 변경", "변경 확인")
MODELS = {"swift": "Swift", "deep": "Deep"}
MODES = {"build": "Build", "plan": "Plan"}
LONG = 120
REGIONS = {"eu": "유럽", "us": "미국", "ap": "아시아"}


class Agent:
    def __init__(self, store, plain):
        self.store, self.plain = store, plain
        self.write = threading.Lock()
        self.asked = {}  # what it asked the client, by ID: the event and the answer
        self.sessions = {}
        self.stops = {}

    # --- the wire

    def send(self, **message):
        with self.write:
            sys.stdout.write(json.dumps({"jsonrpc": "2.0", **message}, ensure_ascii=False) + "\n")
            sys.stdout.flush()

    def ask(self, sid, method, params):
        """A request of the agent's own; None when the turn was stopped meanwhile."""
        ident = uuid.uuid4().hex
        done = threading.Event()
        self.asked[ident] = [done, None]
        self.send(id=ident, method=method, params={"sessionId": sid, **params})
        done.wait()
        return self.asked.pop(ident)[1]

    def update(self, sid, what, /, **fields):
        update = {"sessionUpdate": what, **fields}
        with (self.store / f"{sid}.jsonl").open("a") as f:  # what a later load tells again
            f.write(json.dumps(update, ensure_ascii=False) + "\n")
        self.send(method="session/update", params={"sessionId": sid, "update": update})

    def serve(self):
        for line in sys.stdin:
            message = json.loads(line)
            ident, method, params = message.get("id"), message.get("method"), message.get("params") or {}
            if method is None:
                if waiting := self.asked.get(ident):
                    waiting[1] = message.get("result")
                    waiting[0].set()
            elif method == "session/cancel":
                self.stops.get(params["sessionId"], threading.Event()).set()
            elif method == "session/prompt":
                threading.Thread(target=self.turn, args=(ident, params), daemon=True).start()
            else:
                self.answer(ident, method, params)

    def answer(self, ident, method, params):
        handler = getattr(self, "on_" + method.replace("/", "_"), None)
        if handler is None:
            self.send(id=ident, error={"code": -32601, "message": f"Method not found: {method}"})
            return
        try:
            self.send(id=ident, result=handler(params))
        except KeyError as unknown:
            self.send(id=ident, error={"code": -32602, "message": f"Unknown session or value: {unknown}"})

    # --- sessions

    def on_initialize(self, _):
        return {"protocolVersion": 1, "agentInfo": {"name": "fixture-agent", "version": VERSION},
                "agentCapabilities": {"loadSession": True, "promptCapabilities": {}, "mcpCapabilities": {"http": True},
                                      "sessionCapabilities": {"list": {}, "close": {}}}}

    def options(self, session):
        if self.plain:
            return {}
        return {"configOptions": [
            {"id": key, "name": key, "category": key, "type": "select", "currentValue": session[key],
             "options": [{"value": value, "name": name} for value, name in values.items()]}
            for key, values in (("model", MODELS), ("mode", MODES))]}

    def save(self, sid):
        (self.store / f"{sid}.json").write_text(json.dumps(self.sessions[sid], ensure_ascii=False))

    def on_session_new(self, params):
        sid = uuid.uuid4().hex
        self.sessions[sid] = {"cwd": params["cwd"], "model": "swift", "mode": "build", "title": ""}
        return {"sessionId": sid, **self.options(self.sessions[sid])}

    def on_session_load(self, params):
        sid = params["sessionId"]
        path = self.store / f"{sid}.json"
        if not path.is_file():
            raise KeyError(sid)
        self.sessions[sid] = json.loads(path.read_text())
        for line in (self.store / f"{sid}.jsonl").read_text().splitlines():
            self.send(method="session/update", params={"sessionId": sid, "update": json.loads(line)})
        return self.options(self.sessions[sid])

    def on_session_list(self, params):
        rows = {path.stem: json.loads(path.read_text()) for path in self.store.glob("*.json")}
        return {"sessions": [{"sessionId": sid, "cwd": row["cwd"], "title": row["title"]}
                             for sid, row in rows.items() if row["cwd"] == params.get("cwd")]}

    def on_session_close(self, params):
        self.sessions.pop(params["sessionId"], None)
        return {}

    def on_session_set_config_option(self, params):
        session = self.sessions[params["sessionId"]]
        if params["value"] not in {"model": MODELS, "mode": MODES}[params["configId"]]:
            raise KeyError(params["value"])
        session[params["configId"]] = params["value"]
        return self.options(session)

    # --- turns

    def turn(self, ident, params):
        sid = params["sessionId"]
        session = self.sessions[sid]
        text = "\n".join(block["text"] for block in params["prompt"] if block["type"] == "text")
        stop = self.stops[sid] = threading.Event()
        # A stopped turn leaves no question of its own open.
        threading.Thread(target=self.cancel_asks, args=(stop,), daemon=True).start()
        self.update(sid, "user_message_chunk", content={"type": "text", "text": text}, messageId=uuid.uuid4().hex)
        if not session["title"]:
            session["title"] = text.splitlines()[0][:60]
        self.save(sid)
        words = text.split()
        scene = next((getattr(self, "scene_" + w) for w in words if hasattr(self, "scene_" + w)), self.scene_say)
        try:
            scene(sid, Path(session["cwd"]), stop)
        except RuntimeError as failure:
            self.send(id=ident, error={"code": -32603, "message": str(failure)})
            return
        self.send(id=ident, result={"stopReason": "cancelled" if stop.is_set() else "end_turn"})
        stop.set()

    def cancel_asks(self, stop):
        stop.wait()
        for waiting in list(self.asked.values()):
            waiting[0].set()

    def say(self, sid, text):
        self.update(sid, "agent_message_chunk", content={"type": "text", "text": text}, messageId=uuid.uuid4().hex)

    def plan(self, sid, done):
        self.update(sid, "plan", entries=[
            {"content": step, "priority": "medium", "status": "completed" if i < done else "in_progress" if i == done else "pending"}
            for i, step in enumerate(PLAN)])

    def change(self, sid, path, new, stop):
        """Asks to write a file; whether it was."""
        old = path.read_text() if path.exists() else ""
        call = {"toolCallId": uuid.uuid4().hex, "title": f"{path.name} 수정", "kind": "edit", "locations": [{"path": str(path)}],
                "rawInput": {"path": str(path), "patch": "\n".join(difflib.unified_diff(old.splitlines(), new.splitlines(), lineterm="", n=1))}}
        self.update(sid, "tool_call", status="pending", **call)
        answer = self.ask(sid, "session/request_permission", {
            "toolCall": {**call, "content": [{"type": "diff", "path": str(path), "oldText": old, "newText": new}]},
            "options": [{"optionId": "once", "name": "Allow once", "kind": "allow_once"},
                        {"optionId": "folder", "name": f"Always allow edits in {path.parent.name}", "kind": "allow_always"},
                        {"optionId": "no", "name": "Reject", "kind": "reject_once"}]})
        allowed = not stop.is_set() and ((answer or {}).get("outcome") or {}).get("optionId") in ("once", "folder")
        if allowed:
            path.write_text(new)
        self.update(sid, "tool_call_update", toolCallId=call["toolCallId"], status="completed" if allowed else "failed",
                    content=[{"type": "diff", "path": str(path), "oldText": old, "newText": new}] if allowed else
                    [{"type": "content", "content": {"type": "text", "text": "사용자가 허용하지 않았습니다."}}])
        return allowed

    def scene_say(self, sid, _cwd, _stop):
        self.say(sid, "무엇을 할지 알려 주세요.")

    def scene_work(self, sid, cwd, stop):
        self.plan(sid, 0)
        self.say(sid, "설정 파일의 제한 시간을 30초로 바꾸겠습니다.")
        self.plan(sid, 1)
        path = cwd / "config.txt"
        if not self.change(sid, path, "timeout=30\n", stop):
            self.say(sid, "파일을 바꾸지 않고 마쳤습니다.")
            return
        self.plan(sid, 2)
        call = uuid.uuid4().hex
        self.update(sid, "tool_call", toolCallId=call, title="cat config.txt", kind="execute", status="in_progress", rawInput={"command": "cat config.txt"})
        self.update(sid, "tool_call_update", toolCallId=call, status="completed", rawOutput={"output": path.read_text()},
                    content=[{"type": "content", "content": {"type": "text", "text": path.read_text()}}])
        self.plan(sid, 3)
        self.say(sid, "제한 시간을 30초로 바꾸고 내용을 확인했습니다.")

    def scene_long(self, sid, cwd, stop):
        rows = "".join(f"rule-{i + 1:03} = allow\n" for i in range(LONG))
        done = self.change(sid, cwd / "rules.txt", rows, stop)
        self.say(sid, "규칙을 저장했습니다." if done else "규칙을 저장하지 않았습니다.")

    def scene_ask(self, sid, _cwd, _stop):
        answer = self.ask(sid, "elicitation/create", {"mode": "form", "message": "어느 지역에 배포할까요?", "requestedSchema": {
            "type": "object", "required": ["regions"], "properties": {"regions": {
                "type": "array", "title": "지역", "minItems": 1, "maxItems": 2,
                "items": {"anyOf": [{"const": value, "title": title} for value, title in REGIONS.items()]}}}}})
        chosen = ((answer or {}).get("content") or {}).get("regions") or []
        self.say(sid, "배포할 지역: " + ", ".join(REGIONS[value] for value in chosen) if chosen else "배포하지 않았습니다.")

    def scene_wait(self, sid, _cwd, stop):
        self.update(sid, "tool_call", toolCallId=uuid.uuid4().hex, title="tail -f app.log", kind="execute", status="in_progress", rawInput={"command": "tail -f app.log"})
        stop.wait()

    def scene_fail(self, _sid, _cwd, _stop):
        raise RuntimeError("model overloaded: try again later")


def main():
    if "--version" in sys.argv:
        print(f"fixture-agent {VERSION}")
        return
    if "--acp" not in sys.argv:
        sys.exit("usage: acp_fixture.py --acp [--plain] --store <folder>")
    store = Path(sys.argv[sys.argv.index("--store") + 1])
    store.mkdir(parents=True, exist_ok=True)
    Agent(store, "--plain" in sys.argv).serve()
    os._exit(0)  # a turn may still wait for an answer


if __name__ == "__main__":
    main()
