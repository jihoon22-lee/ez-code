#!/usr/bin/env python3
"""How soon the start and the end of a run show on the session's row in the browser.

    python3 scripts/progress-latency.py <opencode> --output report.json

Runs an isolated instance (a new root under ~/.cache, removed at the end) with
this checkout's Daemon and web app or the ones given, one OpenCode registered
as the journey suite registers it, and that suite's local fixture model: no
account, no real model. Chromium has the overview open while short prompts go
to several sessions side by side. Per run, for its start and for its end:

  created   the time the Provider wrote into its own event
            (session.execution.started, .succeeded). Every latency counts
            from here: there is no earlier trace of the change.
  received  the arrival of that event on this script's own subscription to
            the Provider's event stream, which is the soonest that anybody
            outside the Provider can know
  daemon    the arrival of a session event at a local Daemon SSE subscriber
  page      the arrival of the Daemon's `session` event in the page
  row       the change of the session's row in the page's DOM

All are times of one machine's wall clock. The Provider, Daemon and page
subscribers are independent: under load one can run later than the next.
Compare cumulative times from creation, not one subscriber against another.
Afterwards a session with a queued
prompt stays open, and the page's reads of the queue are counted: behind a
running answer, and in an idle session whose folder is gone, which is when the
page of v0.11.0 asks again and again.

The script reports and holds no target. It fails when the numbers would mean
nothing: changes that never showed, an error in the page, clocks that differ,
a renamed session. Two runs check the measurement itself: with --hold-ms 300
the app gets every event that much later and the latencies have to grow by
it; with --running nothing no row can match and the run has to fail.
"""

import argparse
import collections
import concurrent.futures
import contextlib
import hashlib
import http.client
import importlib.util
import json
import math
import os
import queue
import random
import shutil
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parent
REPO = SCRIPTS.parent
sys.path.insert(0, str(SCRIPTS))

TARGET_MS = 500  # the release's target for a change to be on screen
PATIENCE = 10.0  # seconds; a change that has not shown by then is missed and counts as this slow
MISSED_ALLOWED = 0.01
PROVIDER_EVENTS = {
    "session.execution.started": "running",
    "session.execution.succeeded": "finished",
    "session.execution.failed": "finished",
    "session.execution.interrupted": "finished",
}
ROW_STATUS = {"running": "running", "busy": "running", "retry": "running", "succeeded": "finished", "failed": "finished", "interrupted": "finished"}
PHASES = (("start", "running"), ("finish", "finished"))
# Shorter than the 30 s after which the Daemon gives a prompt it cannot send up.
STALLED_SECONDS = 25


def arguments():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("opencode", type=lambda path: Path(path).resolve(strict=True), help="a pinned OpenCode executable")
    parser.add_argument("--binary", type=Path, help="a built ez-code (built from this checkout by default)")
    parser.add_argument("--web", type=Path, help="a built web app (built from this checkout by default)")
    parser.add_argument("--output", type=Path, help="write the report here")
    parser.add_argument("--samples", type=int, default=100, help="runs to measure; each has one start and one end")
    parser.add_argument("--sessions", type=int, default=5, help="sessions that work side by side")
    parser.add_argument("--run-seconds", type=float, default=1, help="how long the model answers")
    parser.add_argument("--queue-seconds", type=float, default=60, help="how long to watch the queue behind a running answer")
    parser.add_argument("--running", default="실행 중,작업 중", help="what a row says while its session runs, comma-separated")
    parser.add_argument("--finished", default="완료,오류,실패,중단됨", help="what it says after the run")
    parser.add_argument("--hold-ms", type=int, default=0, help="check: hand the app every event this much later")
    return parser.parse_args()


@contextlib.contextmanager
def private_root():
    """An instance root of its own. It stays only when its processes could not be stopped."""
    cache = Path.home() / ".cache"
    cache.mkdir(exist_ok=True)
    root = Path(tempfile.mkdtemp(prefix="ez-code-test-", dir=cache))
    # Read by scripts/instance.py when it is loaded, and by the launcher.
    os.environ["EZ_CODE_INSTANCE_ROOT"] = str(root)
    print(f"isolated instance: {root}", flush=True)
    try:
        yield root
    except BaseException:
        if (root / "daemon.log").exists():
            print("daemon.log (last lines):", *(root / "daemon.log").read_text(errors="replace").splitlines()[-25:], sep="\n  ", flush=True)
        raise
    finally:
        if (root / "daemon.pid").exists():
            subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
        shutil.rmtree(root)


def prepare(root, args):
    build = root / "build"
    build.mkdir()
    if args.web:
        (build / "web").symlink_to(args.web.resolve(strict=True), target_is_directory=True)
    else:
        subprocess.run(["pnpm", "-C", REPO / "web", "exec", "vite", "build", "--outDir", build / "web"], check=True)
    if args.binary:
        (build / "ez-code").symlink_to(args.binary.resolve(strict=True))
    else:
        subprocess.run(["go", "build", "-tags", "sqlite_fts5", "-o", build / "ez-code", "./cmd/ez-code"], cwd=REPO, check=True)


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace("-", "_"), SCRIPTS / f"{name}.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def wall_ms():
    return time.time_ns() / 1e6


class Board:
    """What the observers saw, each at the time it happened, and a way to wait for the next of it."""

    def __init__(self):
        self.changed = threading.Condition()
        self.seen = collections.defaultdict(list)
        self.requests = []
        self.daemon_events = collections.Counter()
        self.problems = []

    def add(self, where, session, state, at, received=None):
        with self.changed:
            self.seen[where, session].append({"state": state, "at": at, "received": received})
            self.changed.notify_all()

    def wait(self, where, session, state, after):
        """The first time `state` was seen there since `after`; None when it does not come."""
        deadline = time.monotonic() + PATIENCE
        with self.changed:
            while True:
                found = next((entry for entry in self.seen[where, session] if entry["state"] == state and entry["at"] >= after), None)
                left = deadline - time.monotonic()
                if found or left <= 0:
                    return found
                self.changed.wait(left)


class Stream(threading.Thread):
    """Reads a server-sent event stream and passes on every event with the time it arrived."""

    def __init__(self, board, name, connection, path, headers, take):
        super().__init__(daemon=True, name=name)
        self.board, self.connection, self.take, self.closing = board, connection, take, False
        connection.request("GET", path, headers=headers)
        self.response = connection.getresponse()
        assert self.response.status == 200, f"{name}: HTTP {self.response.status}"
        self.start()

    def run(self):
        fields = {}
        try:
            while line := self.response.readline():
                name, _, value = line.decode().rstrip("\r\n").partition(":")
                if name:
                    fields[name] = value.removeprefix(" ")
                elif not value:
                    if "data" in fields:
                        self.take(fields.get("event", ""), json.loads(fields["data"]), wall_ms())
                    fields = {}
        except (OSError, ValueError, http.client.HTTPException) as error:
            if not self.closing:
                self.board.problems.append(f"{self.name}: {error}")
            return
        if not self.closing:
            # Whatever was sent before a new subscription would be missing.
            self.board.problems.append(f"{self.name} ended")


class Page:
    """web/tests/progress-latency-browser.mjs, which describes the lines."""

    def __init__(self, board, settings):
        self.board, self.answers = board, queue.Queue()
        self.process = subprocess.Popen(
            ["node", "tests/progress-latency-browser.mjs"], cwd=REPO / "web", text=True, stdin=subprocess.PIPE, stdout=subprocess.PIPE
        )
        threading.Thread(target=self.read, daemon=True).start()
        self.chromium = self.ask(settings)

    def read(self):
        for line in self.process.stdout:
            entry = json.loads(line)
            if "row" in entry:
                self.board.add("row", entry["row"], entry["state"], entry["at"])
            elif "event" in entry:
                self.board.add("page", entry["key"], ROW_STATUS.get(entry["status"], entry["status"]), entry["at"])
            elif "request" in entry:
                self.board.requests.append(entry)
            elif "pageError" in entry:
                self.board.problems.append("page error: " + entry["pageError"])
            else:
                self.answers.put(entry)
        self.answers.put({"failed": "the browser is gone"})

    def ask(self, command):
        self.process.stdin.write(json.dumps(command) + "\n")
        self.process.stdin.flush()
        reply = self.answers.get(timeout=60)
        assert "failed" not in reply, f"{command.get('do', 'open the overview')}: {reply.get('failed')}"
        return reply["answer"]

    def clock(self):
        """How far the page's clock is from this one's, and how well that can be told."""
        before = wall_ms()
        there = self.ask({"do": "clock"})
        after = wall_ms()
        return {"offsetMs": round(there - (before + after) / 2, 1), "roundTripMs": round(after - before, 1)}

    def close(self):
        if self.process.poll() is None:
            self.process.stdin.close()
            try:
                self.process.wait(20)
            except subprocess.TimeoutExpired:
                self.process.kill()
                self.process.wait()


def drive(journey, board, session, rounds, seconds):
    """Sends prompts to one session, each once the run before has ended, and notes when each run showed."""
    samples = []
    # Always the same pauses, different ones per session: the runs drift apart.
    pause = random.Random(session["title"])
    for number in range(rounds):
        time.sleep(pause.uniform(0.2, 0.8))
        sent = wall_ms()
        journey.prompt(session["key"], session["prompts"].text("slow", cap=seconds))
        sample = {"session": session["title"], "round": number, "acceptedMs": round(wall_ms() - sent, 1)}
        # The end is the first one an observer sees after its own start: a row
        # read before the run can still arrive between the Provider's start
        # and the page's, and it says finished.
        since = dict.fromkeys(("provider", "daemon", "page", "row"), sent)
        for phase, state in PHASES:
            event = board.wait("provider", session["native"], state, since["provider"])
            assert event, f"{session['title']}: the Provider reported no {phase} of run {number}"
            created = since["provider"] = event["at"]
            sample[phase] = {"createdMs": round(created - sent, 1), "receivedMs": round(event["received"] - created, 1)}
            for where, name in (("daemon", session["key"]), ("page", session["key"]), ("row", session["title"])):
                shown = board.wait(where, name, state, since[where])
                since[where] = shown["at"] if shown else created
                sample[phase][where + "Ms"] = shown and round(shown["at"] - created, 1)
        samples.append(sample)
    return samples


def measure(journey, board, sessions, rounds, seconds):
    with concurrent.futures.ThreadPoolExecutor(len(sessions)) as pool:
        runs = [pool.submit(drive, journey, board, session, rounds, seconds) for session in sessions]
        return [sample for run in runs for sample in run.result()]


def percentiles(values):
    """Nearest rank, as in web/tests/performance-probe.ts. No samples give no numbers, never good ones."""
    ordered = sorted(values)
    rank = {"min": 0, "p50": math.ceil(len(ordered) * 0.5) - 1, "p95": math.ceil(len(ordered) * 0.95) - 1, "max": -1}
    return {"samples": len(ordered), **{name: ordered[at] if ordered else None for name, at in rank.items()}}


def latencies(samples, phase):
    changes = [sample[phase] for sample in samples]
    shown = [change["rowMs"] for change in changes if change["rowMs"] is not None]
    counted = shown + [PATIENCE * 1000] * (len(changes) - len(shown))
    both = [change for change in changes if change["rowMs"] is not None and change["pageMs"] is not None]
    daemon_row = [
        round(change["rowMs"] - change["daemonMs"], 1)
        for change in changes
        if change["rowMs"] is not None and change["daemonMs"] is not None and change["rowMs"] >= change["daemonMs"]
    ]
    return {
        **percentiles(counted), "missed": len(changes) - len(shown),
        "withinTarget": round(sum(ms <= TARGET_MS for ms in counted) / len(counted), 3) if counted else None,
        # The same way in steps.
        "created_received": percentiles([change["receivedMs"] for change in changes]),
        "created_daemon": percentiles([change["daemonMs"] for change in changes if change["daemonMs"] is not None]),
        "created_page": percentiles([change["pageMs"] for change in changes if change["pageMs"] is not None]),
        "page_row": percentiles([round(change["rowMs"] - change["pageMs"], 1) for change in both]),
        # Observational delta across independent subscribers (non-negative pairs only).
        "daemon_row_observed": percentiles(daemon_row),
    }


def watch_queue(board, page, session, queued, seconds):
    """The page's reads of the queue while it shows a session whose queue holds `queued`."""
    page.ask({"do": "open", "title": session["title"], "text": queued})
    since, events = wall_ms(), board.daemon_events.copy()
    time.sleep(seconds)
    reads = [round((r["at"] - since) / 1000, 1) for r in list(board.requests)
             if r["at"] >= since and r["method"] == "GET" and r["request"].endswith("/queue")]
    seen = board.daemon_events - events
    page.ask({"do": "overview"})
    return {"seconds": seconds, "reads": len(reads), "perMinute": round(len(reads) * 60 / seconds, 1), "readAtSeconds": reads,
            "daemonEvents": dict(sorted(seen.items()))}


def queue_reads(journey, board, page, ident, project, workspace, sessions, seconds):
    ws = project["workspaces"][0]["id"]

    def drained(session):
        path = journey.session_path(session["key"])
        journey.wait_until(lambda: journey.api(path + "/queue") == [] and journey.session_row(session["key"])["status"] == "succeeded",
                           timeout=60, message="the queued prompt was not sent")

    behind, stalled = sessions[0], sessions[1]
    known = journey.run_ids(behind["key"])
    journey.prompt(behind["key"], behind["prompts"].text("slow", cap=seconds + 15))
    journey.wait_running(behind["key"], known)
    queued = behind["prompts"].text("plain")
    journey.queue_add(ident, behind["key"], project, ws, queued)
    result = {"behindARun": watch_queue(board, page, behind, queued, seconds)}
    assert journey.session_row(behind["key"])["status"] == "running", "the answer ended before the queue was counted"
    drained(behind)

    queued = stalled["prompts"].text("plain")
    away = workspace.with_name(workspace.name + "-away")
    workspace.rename(away)
    try:
        journey.queue_add(ident, stalled["key"], project, ws, queued)
        result["idleButUnsendable"] = watch_queue(board, page, stalled, queued, STALLED_SECONDS)
    finally:
        away.rename(workspace)
    drained(stalled)
    return result


def cpu_times(cpus=None):
    """Busy and all ticks, as in Node's os.cpus(). Include the CPUs used by other work."""
    names = {"cpu"} if cpus is None else {f"cpu{n}" for n in cpus}
    busy, total = 0, 0
    for line in Path("/proc/stat").read_text().splitlines():
        name, *values = line.split(maxsplit=7)
        if name in names:
            user, nice, system, idle, _, irq = map(int, values[:6])
            busy += user + nice + system + irq
            total += user + nice + system + irq + idle
    return busy, total


def sha256(path):
    with path.open("rb") as file:
        return hashlib.file_digest(file, "sha256").hexdigest()[:16]


def report(args, journey, history, ident, version, model_name, workspace):
    instance = sys.modules["instance"]
    board = Board()
    provider = journey.ready(ident, model_name)
    project = journey.api("/api/projects", instance.accepted({"directory": str(workspace)}))
    sessions = []
    for number in range(args.sessions):
        title = f"Latency {number + 1}"
        key = journey.api("/api/sessions", {"provider": ident, "project": project["id"], "workspace": project["workspaces"][0]["id"],
                                            "model": model_name, "agent": "build", "title": title})["key"]
        sessions.append({"title": title, "key": key, "native": key.partition("~")[2], "prompts": journey.Prompts(version)})

    def from_provider(_, event, at):
        state = PROVIDER_EVENTS.get(event.get("type"))
        if state:
            board.add("provider", event["data"]["sessionID"], state, event["created"], received=at)

    def from_daemon(kind, event, at):
        board.daemon_events[kind] += 1
        if kind == "session":
            board.add("daemon", event["key"], ROW_STATUS.get(event["status"], event["status"]), at)

    native = history.Native(provider, instance.registered_providers()[0], workspace)
    streams = [
        Stream(board, "the Provider's event stream", http.client.HTTPConnection("127.0.0.1", native.port, timeout=60), "/api/event", native.headers, from_provider),
        # What the Daemon sends to every browser, also the events a page has no use for.
        Stream(board, "the Daemon's event stream", instance.DaemonConnection("daemon", timeout=60), "/api/events?multiplex=1&textDelta=1", {}, from_daemon),
    ]
    access = json.loads((instance.ROOT / "access.json").read_text())
    page = None
    try:
        page = Page(board, {
            "base": f"http://127.0.0.1:{access['Local']}", "cookie": instance.gateway_cookie().removeprefix("ez_session="),
            "titles": [session["title"] for session in sessions], "holdMs": args.hold_ms,
            "running": args.running.split(","), "finished": args.finished.split(","),
        })
        # The first prompt of a session is another case (its history is empty,
        # its model unused so far) and says whether the title stays.
        measure(journey, board, sessions, 1, args.run_seconds)
        renamed = [session["title"] for session in sessions if journey.session_row(session["key"])["title"] != session["title"]]
        assert not renamed, f"rows are found by title, and these sessions were renamed: {renamed}"

        # taskset can constrain this isolated process tree without loading
        # unrelated host CPUs. Keep both loads; one cannot stand for the other.
        affinity = os.sched_getaffinity(0)
        local_cpu = cpu_times(affinity)
        started, load, cpu, clocks = wall_ms(), os.getloadavg(), cpu_times(), [page.clock()]
        events, asked = board.daemon_events.copy(), len(board.requests)
        samples = measure(journey, board, sessions, math.ceil(args.samples / args.sessions), args.run_seconds)
        minutes = (wall_ms() - started) / 60_000
        clocks.append(page.clock())
        busy, total = (after - before for before, after in zip(cpu, cpu_times(), strict=True))
        active, ticks = (after - before for before, after in zip(local_cpu, cpu_times(affinity), strict=True))
        load_after = os.getloadavg()
        events = board.daemon_events - events
        requests = collections.Counter(f"{r['method']} {r['request']}" for r in board.requests[asked:])
        phases = {phase: latencies(samples, phase) for phase, _ in PHASES}
        queue_watched = queue_reads(journey, board, page, ident, project, workspace, sessions, args.queue_seconds) if args.queue_seconds else None
    finally:
        for stream in streams:
            # The servers end the streams when they stop.
            stream.closing = True
        if page:
            page.close()

    problems = list(board.problems)
    for phase, found in phases.items():
        for at in ("created_daemon", "created_page"):
            if found[at]["samples"] != found["samples"]:
                problems.append(f"{at} observed {found[at]['samples']} of {found['samples']} {phase}s")
        if found["missed"] == found["samples"]:
            states = {entry["state"] for (where, _), entries in board.seen.items() if where == "row" for entry in entries}
            problems.append(f"no row showed any of the {found['samples']} {phase}s; states seen: {sorted(states)}")
        elif found["missed"] > found["samples"] * MISSED_ALLOWED:
            problems.append(f"{found['missed']} of {found['samples']} {phase}s never showed")
    problems += [f"the page's clock differs: {clock}" for clock in clocks if abs(clock["offsetMs"]) > clock["roundTripMs"] / 2 + 2]
    return {
        "valid": not problems, "problems": problems, **({"holdMs": args.hold_ms} if args.hold_ms else {}),
        "latencyMs": phases,
        "queueReads": queue_watched,
        "daemonEventsPerRun": {kind: round(count / len(samples), 2) for kind, count in sorted(events.items())},
        "apiRequestsPerMinute": {path: round(count / minutes, 1) for path, count in sorted(requests.items())},
        "scenario": {"sessions": args.sessions, "runs": len(samples), "runSeconds": args.run_seconds, "minutes": round(minutes, 2)},
        "app": {
            "checkout": subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=REPO, text=True).strip(),
            "daemonSha256": sha256(instance.ROOT / "build/ez-code"), "indexSha256": sha256(instance.ROOT / "build/web/index.html"),
            "opencode": version, "opencodeSha256": sha256(args.opencode),
        },
        "machine": {
            "chromium": page.chromium, "cpus": os.cpu_count(), "cpuBusy": round(busy / max(1, total), 2),
            "allowedCpus": len(affinity), "allowedCpuBusy": round(active / max(1, ticks), 2),
            "loadBefore": [round(x, 2) for x in load], "loadAfter": [round(x, 2) for x in load_after], "clock": clocks,
        },
        "startedAt": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(started / 1000)),
        "samples": samples,
    }


def main():
    args = arguments()
    with private_root() as root:
        prepare(root, args)
        journey, history = load("journey-test"), load("history-test")
        with journey.journey_model.JourneyModel() as model:
            version = journey.binary_version(args.opencode)
            ident, model_name = journey.register(args.opencode, version, model)
            workspace = journey.scratch_repository(version)
            subprocess.run([SCRIPTS / "dev", "start"], check=True, stdout=subprocess.DEVNULL)
            result = report(args, journey, history, ident, version, model_name, workspace)
    if args.output:
        args.output.write_text(json.dumps(result, indent=2, ensure_ascii=False) + "\n")
    print("progress-latency: " + json.dumps({name: value for name, value in result.items() if name != "samples"}, ensure_ascii=False), flush=True)
    if result["problems"]:
        raise SystemExit("not a measurement: " + "; ".join(result["problems"]))


if __name__ == "__main__":
    main()
