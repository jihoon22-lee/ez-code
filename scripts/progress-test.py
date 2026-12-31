#!/usr/bin/env python3
"""What each session is at, as the Daemon tells it, from real OpenCode binaries.

Run through ./scripts/test-stack progress, in a root without providers.json:

    progress-test.py <opencode> [<opencode> …]

Every binary is registered the way an operator does (--external), with a
config that says nothing of a todo tool; the oldest and the newest once more
with that tool turned on in the registration, as the switch of the Provider's
card does. A fixture model on the loopback asks for the tools: no account, no
real model. For every registration, side by side:

  a. work: the summary names the command that runs, since when, and counts the
     calls and files; the last sign of life moves on while the command prints
  b. delegate: a session whose agents work on is at work, though OpenCode has
     ended its run (2.4.3 and later); it is done once, with their results; a
     prompt queued meanwhile waits for that, and no agent reads as news
  c. approval: the request is what the session waits for
  d. hand: the request of an agent shows at the session the user knows; a
     question shows in its own words, tied to the call that asked it
  e. refuse: the session failed, with the reason the model gave
  f. todo: how far the plan is, where there is a todo tool; none elsewhere,
     and the Provider says which of the two it is
  g. stop: stopping a session stops the agents it sent out, and what they
     leave does not begin it again; the next prompt runs as usual
  h. seen: what the user has looked at is no news

Then the time from what the Provider noted on the start and the end of a run
to the Daemon's word about it is measured, and the Daemon restarted: what the
user had not seen is still there. Last, the browser half
(web/tests/progress-live.pw.ts): what the overview and the conversation show
of such sessions, on a desktop and on a phone.
"""

import collections
import concurrent.futures
import http.client
import importlib.util
import json
import math
import os
import re
import secrets
import subprocess
import sys
import threading
import time
from pathlib import Path
from urllib.parse import quote, urlencode

SCRIPTS = Path(__file__).resolve().parent
REPO = SCRIPTS.parent
sys.path.insert(0, str(SCRIPTS))
import journey_model as fixture  # noqa: E402
from instance import ISOLATED, ROOT, DaemonConnection, accepted, daemon_request, registered_providers, wait_until  # noqa: E402
from instance import daemon_json as api  # noqa: E402

TARGET_MS = 500  # the release's target for a change to be on screen
ROUNDS = 12
MODEL = "fixture/local"


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), SCRIPTS / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


journey, history, latency = load("journey-test"), load("history-test"), load("progress-latency")


def wall_ms():
    return time.time_ns() / 1e6


class Board:
    """The summaries the Daemon sent, each with the time it arrived, and the queue's length."""

    def __init__(self):
        self.changed = threading.Condition()
        self.summaries = collections.defaultdict(list)
        self.queues = collections.defaultdict(list)
        self.runs = collections.defaultdict(list)
        self.brought = collections.defaultdict(set)  # by agents, and not taken up by the session yet
        self.left = set()  # sessions with a stopped run that did not take it up
        self.problems = []

    def from_daemon(self, kind, data, at):
        with self.changed:
            if kind == "progress":
                self.summaries[data["key"]].append((at, data["summary"]))
            elif kind == "queue":
                self.queues[data["session"]].append(data["count"])
            self.changed.notify_all()

    def from_provider(self, _, event, at):
        kind, data = event.get("type") or "", event.get("data") or {}
        state = latency.PROVIDER_EVENTS.get(kind)
        with self.changed:
            if state:
                self.runs[data["sessionID"]].append((state, event["created"]))
                self.changed.notify_all()
            elif kind == "session.inbox.enqueued" and data["item"]["type"] == "synthetic":
                self.brought[data["sessionID"]].add(data["inboxID"])
            elif kind in ("session.inbox.delivered", "session.inbox.cancelled"):
                self.brought[data["sessionID"]].discard(data["inboxID"])
            if kind == "session.execution.interrupted" and self.brought.pop(data["sessionID"], None):
                self.left.add(data["sessionID"])

    def wait(self, key, check, message, timeout=60):
        """The first summary from now on, or the latest one so far, that passes the check."""
        deadline = time.monotonic() + timeout
        with self.changed:
            at = max(0, len(self.summaries[key]) - 1)
            while True:
                for _, summary in self.summaries[key][at:]:
                    if check(summary):
                        return summary
                at = len(self.summaries[key])
                left = deadline - time.monotonic()
                assert left > 0, f"{message}; the last summary: {self.summaries[key][-1:]}"
                self.changed.wait(left)

    def states(self, key, since=0):
        """The states of a session one after the other, repeats left out."""
        out = []
        for _, summary in self.summaries[key][since:]:
            if not out or out[-1] != summary["state"]:
                out.append(summary["state"])
        return out


def register(binary, version, model, ident, todo):
    """As journey-test.py does, with commands allowed but the one it asks for."""
    config = journey.fixture_config(model, ident)
    config["permissions"] = [{"action": name, "resource": "*", "effect": "allow"} for name in (*journey.ALLOWED_RULES, *journey.SHELL_RULES, "question")] + [
        {"action": name, "resource": fixture.APPROVAL_COMMAND, "effect": "ask"} for name in journey.SHELL_RULES
    ]
    owned = ROOT / "owned"
    owned.mkdir(mode=0o700, exist_ok=True)
    path = owned / f"{ident}.json"
    path.write_text(json.dumps(config))
    subprocess.run([SCRIPTS / "setup-dev-providers.py", "--external", ident, "--name", ident, "--executable", binary,
                    "--native-version", version, "--protocol", "v2", "--config", path, "--startup", "auto"],
                   cwd=REPO, check=True, stdout=subprocess.DEVNULL)
    if todo:
        registry = ROOT / "providers.json"
        rows = json.loads(registry.read_text())
        next(row for row in rows if row["id"] == ident)["todoTool"] = True
        registry.write_text(json.dumps(rows))


class Checks:
    """The checks of one registration."""

    def __init__(self, board, model, project, ident, version, todo):
        self.board, self.model, self.project, self.ident, self.version, self.todo = board, model, project, ident, version, todo
        self.workspace, self.directory = project["workspaces"][0]["id"], Path(project["workspaces"][0]["directory"])
        self.kept = {}

    def session(self, title):
        return api("/api/sessions", {"provider": self.ident, "project": self.project["id"], "workspace": self.workspace,
                                     "model": MODEL, "agent": "build", "title": title})["key"]

    def text(self, scenario):
        return fixture.prompt(scenario, f"{self.ident}-{secrets.token_hex(4)}")

    def detail(self, key):
        return api(journey.session_path(key) + "/progress")

    def log(self, letter, text):
        print(f"[{self.ident}] ({letter}) {text}", flush=True)

    def done(self, key, message, agents=0, *, outcome="succeeded"):
        def finished(summary):
            # A list refresh can report idle before the execution event
            # supplies the outcome of this run. Keep the original deadline.
            if summary.get("outcome") in (None, "unknown"):
                return False
            if outcome == "failed" and summary["outcome"] == "failed" and not summary.get("note", {}).get("text"):
                return False
            return summary["state"] in ("done", "failed") and summary.get("agents", {}).get("done", 0) == agents

        end = self.board.wait(key, finished, message)
        assert end["outcome"] == outcome, (self.ident, outcome, end)
        return end

    def work(self):
        key, sent = self.session("Work"), wall_ms()
        journey.prompt(key, self.text("work"))
        at = self.board.wait(key, lambda s: s.get("tool", {}).get("target"), "no command showed")
        tool = at["tool"]
        assert (at["state"], at["phase"], tool["kind"], tool["target"]) == ("working", "tool", "shell", fixture.WORK_COMMAND), at
        assert sent - 5 <= at["started"] <= tool["started"] <= wall_ms(), (sent, at)
        # The command prints a line a second; nothing else happens.
        first = self.detail(key)["summary"]
        later = wait_until(lambda: (s := self.detail(key)["summary"])["signal"] >= first["signal"] + 1000 and s, timeout=10,
                           message=f"the command prints, and the last sign stays: {first}")
        assert later.get("tool") == first["tool"], (self.ident, first, later)
        end = self.done(key, "the work's outcome did not arrive")
        assert end["started"] == at["started"], (at, end)
        assert (end["state"], end["outcome"], end["calls"], end["files"]) == ("done", "succeeded", 2, 1), end
        assert end["ended"] - end["started"] >= 4000 and "tool" not in end and "plan" not in end, end
        detail = self.detail(key)
        assert detail["files"] == [fixture.WORK_FILE] and detail["calls"] == [] and detail["summary"]["state"] == "done", detail
        assert self.board.states(key) == ["working", "done"], self.board.states(key)
        self.kept["work"] = (key, end)
        self.log("a", f"work: {tool['target']!r} shown {tool['started'] - at['started']:.0f} ms into the run, its output moved the last sign by "
                      f"{later['signal'] - first['signal']} ms; done with 2 calls and 1 file")

    def delegate(self):
        key = self.session("Delegate")
        journey.prompt(key, self.text("delegate"))
        at = self.board.wait(key, lambda s: s.get("agents", {}).get("running") == 2, "the two agents never showed")
        queued = self.text("plain")
        journey.queue_add(self.ident, key, self.project, self.workspace, queued)
        self.board.wait(key, lambda s: s.get("queued") == 1, "the queued prompt never showed")
        # Each agent is at its command until that was seen, however late its session showed up in the lists.
        for agent in self.detail(key)["agents"]:
            told = self.board.wait(f"{self.ident}~{agent['session']}", lambda s: "echo errand" in s.get("tool", {}).get("target", ""), "an agent's command never showed")
            name = told["tool"]["target"].partition("-e ")[2].partition(" ")[0]
            assert re.fullmatch(r"\d+-(one|two)\.go", name), told
            (self.directory / name).touch()
        end = self.done(key, "the delegated work did not end", agents=2)
        assert end["state"] == "done" and self.model.turn_count(self.ident, queued) == 0, (end, "the queued prompt was sent before the work ended")
        # A run that ended with its agents at work told nobody it was done.
        runs = [state for state, _ in self.board.runs[key.partition("~")[2]]]
        assert self.board.states(key) == ["working", "done"], (self.board.states(key), runs)
        children = {agent["session"]: agent for agent in self.detail(key)["agents"]}
        assert len(children) == 2 and {agent["name"] for agent in children.values()} == {"Errand one", "Errand two"}, children
        for native in children:
            child = f"{self.ident}~{native}"
            assert not {"done", "failed"} & set(self.board.states(child)), (child, self.board.states(child))
        since = len(self.board.summaries[key])
        wait_until(lambda: self.model.turn_count(self.ident, queued) == 1, timeout=60, message="the queued prompt was not sent after the work")
        last = self.board.wait(key, lambda s: s["state"] == "done" and s.get("outcome") == "succeeded"
                               and s["started"] > end["ended"] and not s.get("queued"), "the queued prompt's outcome did not arrive")
        assert "agents" not in last, last
        wait_until(lambda: self.board.queues[key][-1:] == [0], timeout=10, message=f"the browsers were not told the queue is empty: {self.board.queues[key]}")
        self.kept["delegate"] = (key, last)
        self.log("b", f"delegate: at work from {len(runs)} runs of OpenCode with 2 agents since {at['since']}, done once after "
                      f"{end['ended'] - end['started']} ms; the queued prompt waited for it ({self.board.states(key, since)} after)")

    def approval(self):
        key = self.session("Approval")
        journey.prompt(key, self.text("approval"))
        ask = self.board.wait(key, lambda s: s["state"] == "reply", "the request never showed")["ask"]
        assert ask["kind"] == "permission" and fixture.APPROVAL_COMMAND in ask["text"] and not ask.get("agent"), ask
        journey.approve_once(key)
        self.done(key, "the approved run did not end")
        assert self.board.states(key) == ["working", "reply", "working", "done"], self.board.states(key)
        self.log("c", f"approval: waits for an answer to {ask['text']!r}, then works on")

    def hand(self):
        key = self.session("Hand")
        journey.prompt(key, self.text("hand"))
        waiting = self.board.wait(key, lambda s: s["state"] == "reply", "the agent's request never showed at the session")
        ask, agents = waiting["ask"], waiting["agents"]
        assert ask["kind"] == "permission" and fixture.APPROVAL_COMMAND in ask["text"] and agents == {"waiting": 1}, waiting
        journey.approve_once(f"{self.ident}~{ask['agent']}")
        self.done(key, "the work did not end after the agent's approval", agents=1)
        assert self.board.states(key) == ["working", "reply", "working", "done"], self.board.states(key)
        self.log("d", "hand: the request of an agent is what its session waits for")

    def question(self):
        key = self.session("Ask")
        journey.prompt(key, self.text("ask"))
        ask = self.board.wait(key, lambda s: s["state"] == "reply", "the question never showed")["ask"]
        assert (ask["kind"], ask["text"]) == ("question", fixture.QUESTION["question"]), ask
        (item,) = api("/api/attention?" + urlencode({"session": key}))["items"]
        asked = [(m["id"], part.get("call")) for m in journey.messages(key) for part in m.get("parts") or [] if part.get("name") == "question"]
        assert asked == [(item.get("message"), item.get("call"))], (asked, item)
        code, body = daemon_request(journey.session_path(key) + f"/attention/{item['kind']}/{quote(item['id'], safe='')}", {
            "epoch": item["epoch"], "version": item["version"], "action": "answer",
            "answers": {field["key"]: fixture.QUESTION["options"][0]["label"] for field in item["fields"] if field.get("required")}})
        assert code == 204, (code, body[:200], item["fields"])
        self.done(key, "the run did not go on after the answer")
        assert self.board.states(key) == ["working", "reply", "working", "done"], self.board.states(key)
        self.log("d", f"question: {ask['text']!r}, at the call that asked it; the run went on after the answer")

    def refuse(self):
        key = self.session("Refuse")
        journey.prompt(key, self.text("refuse"))
        end = self.done(key, "the refused run's failure did not arrive", outcome="failed")
        assert end["state"] == "failed" and fixture.REFUSAL in end["note"]["text"], end
        self.kept["refuse"] = (key, end)
        self.log("e", f"refuse: failed with {end['note']['text']!r}")

    def plan(self):
        says = journey.provider_row(self.ident)["capabilities"]
        assert says["todoTool"] == self.todo and bool(says["reasons"].get("todoTool")) != self.todo, (self.ident, says)
        key = self.session("Todo")
        journey.prompt(key, self.text("todo"))
        end = self.done(key, "the run with a list did not end")
        plans = []
        for _, summary in self.board.summaries[key]:
            if "plan" in summary and summary["plan"] not in plans:
                plans.append(summary["plan"])
        first, second = fixture.TODO
        want = [{"done": 0, "total": 2, "current": first}, {"done": 1, "total": 2, "current": second}, {"done": 2, "total": 2}]
        assert plans == (want if self.todo else []) and end["state"] == "done", (plans, end)
        self.log("f", "todo: " + (" → ".join(f"{p['done']}/{p['total']} {p.get('current', '')}".strip() for p in plans) if plans else "no such tool, no plan"))

    def stop(self):
        key = self.session("Stop")
        journey.prompt(key, self.text("linger"))
        self.board.wait(key, lambda s: s.get("agents", {}).get("running") == 2, "the two agents never showed")
        children = [f"{self.ident}~{agent['session']}" for agent in self.detail(key)["agents"]]
        for child in children:
            self.board.wait(child, lambda s: s.get("tool", {}).get("target") == fixture.SLEEP_COMMAND, "an agent never began its command")
        code, body = daemon_request(journey.session_path(key) + "/interrupt", {})
        assert code == 204, (code, body)
        for at in (key, *children):
            self.board.wait(at, lambda s: s["state"] == "idle", "it works on after the stop")
        # What an agent brings back begins the session again: a few ms later, or some seconds on a busy machine,
        # where the Daemon may also know of an agent's end long before this test does.
        native = key.partition("~")[2]

        def ended(child):
            runs = self.board.runs[child.partition("~")[2]]
            return bool(runs) and runs[-1][0] == "finished"
        wait_until(lambda: all(map(ended, children)), timeout=60, message="an agent's run never ended")

        def quiet():
            seen = len(self.board.runs[native])
            # What a stopped run leaves begins another soon, or only the next prompt takes it up.
            time.sleep(4 if native in self.board.left else 1.5)
            return seen % 2 == 0 and len(self.board.runs[native]) == seen and not self.board.brought[native]
        wait_until(quiet, timeout=60, message="what the agents left goes on")
        runs = [state for state, _ in self.board.runs[native]]
        states, agents = self.board.states(key), [agent["status"] for agent in self.detail(key)["agents"]]
        timeline = [(s["state"], s.get("outcome"), s.get("agents")) for _, s in self.board.summaries[key]]
        assert states == ["working", "idle"] and agents == ["interrupted"] * 2, (self.ident, timeline, agents, runs)
        said = [part.get("text") for part in journey.parts_of(journey.messages(key), "text")]
        assert fixture.REPLY not in said, (said, runs)
        journey.prompt(key, self.text("plain"))
        self.done(key, "the prompt after the stop did not run")
        self.log("g", f"stop: the session and its 2 agents stopped ({' '.join(states)}; its runs: {' '.join(runs)}), the next prompt ran")

    def seen(self):
        key, end = self.kept["work"]
        for ended, state in ((end["ended"] - 1, "done"), (end["ended"], "idle")):
            code, body = daemon_request(journey.session_path(key) + "/seen", {"ended": ended})
            assert code == 204 and self.detail(key)["summary"]["state"] == state, (code, body, state)
        self.board.wait(key, lambda s: s["state"] == "idle", "the browsers were not told")
        self.log("h", "seen: no news any more")

    def run(self):
        steps = [self.work, self.delegate, self.approval, self.hand, self.question, self.refuse, self.plan, self.stop]
        with concurrent.futures.ThreadPoolExecutor(3) as pool:
            for step in [pool.submit(step) for step in steps]:
                step.result()
        self.seen()

    def measure(self):
        """How long after the Provider noted a start or an end the Daemon told of it, per run."""
        key = self.session("Latency")
        native, late = key.partition("~")[2], []
        for _ in range(ROUNDS):
            since, runs = len(self.board.summaries[key]), len(self.board.runs[native])
            journey.prompt(key, self.text("plain"))
            wait_until(lambda runs=runs: len(self.board.runs[native]) >= runs + 2, timeout=30, message="a plain run did not end")
            end = self.board.runs[native][runs + 1][1]
            self.board.wait(key, lambda s, end=end: s["state"] == "done" and s["ended"] == end, "a plain run's end was not told")
            for state, created in self.board.runs[native][runs:runs + 2]:
                told = next((at for at, s in self.board.summaries[key][since:]
                             if (s["state"] == "working" and s["started"] == created if state == "running" else s.get("ended") == created)), None)
                late.append(told - created if told else math.inf)
        return late


def observe(board, providers, workspace):
    """Subscribes to the Daemon's events and to those of every Provider."""
    streams = [latency.Stream(board, "the Daemon's event stream", DaemonConnection("daemon", timeout=60),
                              "/api/events?multiplex=1&textDelta=1", {}, board.from_daemon)]
    rows = {row["id"]: row for row in registered_providers()}
    for provider in providers:
        native = history.Native(provider, rows[provider["id"]], workspace)
        streams.append(latency.Stream(board, f"the event stream of {provider['id']}", http.client.HTTPConnection("127.0.0.1", native.port, timeout=60),
                                      "/api/event", native.headers, board.from_provider))
    return streams


def restarted(checks):
    """What was news is still news after the Daemon was away, what was seen is not."""
    subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
    subprocess.run([SCRIPTS / "dev", "start"], check=True, stdout=subprocess.DEVNULL)
    for check in checks:
        journey.ready(check.ident, MODEL)
    told = api("/api/state")["progress"]
    for check in checks:
        for name, state in (("work", "idle"), ("refuse", "failed"), ("delegate", "done")):
            key, before = check.kept[name]
            after = told.get(key)
            assert after and (after["state"], after["started"], after["ended"], after["outcome"]) == \
                (state, before["started"], before["ended"], before["outcome"]), (check.ident, name, before, after)
    print(f"restart: {len(checks)} × an unseen failure and an unseen result are still there, what was seen is not news again", flush=True)


def in_browser(project, workspace, targets):
    plain = [ident for ident, _, todo in targets if not todo]
    live = {
        "project": project["id"], "workspace": project["workspaces"][0]["id"], "directory": str(workspace), "model": MODEL,
        # 2.4.3 is the first version whose agents work on after the run that sent them out.
        "plain": plain[min(1, len(plain) - 1)], "todo": [ident for ident, _, todo in targets if todo][-1],
        "question": fixture.QUESTION["question"], "answer": fixture.QUESTION["options"][0]["label"],
        "refusal": fixture.REFUSAL, "steps": fixture.TODO, "printed": fixture.HOLD_PRINTS,
    }
    subprocess.run(["pnpm", "-C", "web", "exec", "playwright", "test", "tests/progress-live.pw.ts", "--output", str(ROOT / "playwright")],
                   cwd=REPO, env=dict(os.environ, EZ_CODE_TEST_PROGRESS="1", EZ_PROGRESS_LIVE=json.dumps(live)), check=True)


def main():
    if not ISOLATED:
        raise SystemExit("Run in a fresh isolated instance: EZ_CODE_INSTANCE_ROOT=$(mktemp -d)")
    assert not (ROOT / "providers.json").exists(), "the suite starts from a root without providers.json"
    binaries = {journey.binary_version(path): path for path in (Path(b).resolve(strict=True) for b in sys.argv[1:])}
    if not binaries:
        raise SystemExit("usage: progress-test.py <opencode binary> [<opencode binary> ...]")
    os.umask(0o077)
    began = time.monotonic()
    versions = sorted(binaries, key=lambda v: tuple(map(int, v.split("."))))
    targets = [("plain-" + v.replace(".", "-"), v, False) for v in versions]
    targets += [("todo-" + v.replace(".", "-"), v, True) for v in sorted({versions[0], versions[-1]})]
    board, passed, streams = Board(), False, []
    with fixture.JourneyModel() as model:
        workspace = journey.scratch_repository("progress")
        for ident, version, todo in targets:
            register(binaries[version], version, model, ident, todo)
            model.serve(ident, workspace)
        try:
            subprocess.run([SCRIPTS / "dev", "start"], check=True, stdout=subprocess.DEVNULL)
            providers = [journey.ready(ident, MODEL) for ident, _, _ in targets]
            project = api("/api/projects", accepted({"directory": str(workspace)}))
            streams = observe(board, providers, workspace)
            checks = [Checks(board, model, project, *target) for target in targets]
            with concurrent.futures.ThreadPoolExecutor(len(checks)) as pool:
                for check in [pool.submit(check.run) for check in checks]:
                    check.result()
                late = sorted(ms for run in [pool.submit(check.measure) for check in checks] for ms in run.result())
            p95 = late[math.ceil(len(late) * 0.95) - 1]
            print(f"latency: {len(late)} starts and ends told {late[len(late) // 2]:.0f} ms after the Provider noted them at the median, "
                  f"{p95:.0f} ms at the 95th percentile, {late[-1]:.0f} ms at most", flush=True)
            assert p95 <= TARGET_MS, f"the target is {TARGET_MS} ms for 95%: {late}"
            assert not board.problems, board.problems
            for stream in streams:
                stream.closing = True
            restarted(checks)
            in_browser(project, workspace, targets)
            passed = True
        finally:
            for stream in streams:
                stream.closing = True
            if not passed:
                if model.missing:
                    print(f"fixture: tools that were not offered: {sorted(set(map(str, model.missing)))}; offered: {model.offered}", flush=True)
                if (ROOT / "daemon.log").exists():
                    print("daemon.log (last lines):", *(line[:400] for line in (ROOT / "daemon.log").read_text(errors="replace").splitlines()[-25:]), sep="\n  ", flush=True)
            subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
    print(f"progress: {', '.join(ident for ident, _, _ in targets)} passed in {time.monotonic() - began:.0f}s", flush=True)


if __name__ == "__main__":
    main()
