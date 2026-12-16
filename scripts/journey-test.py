#!/usr/bin/env python3
"""One user's journey, end to end, on externally registered OpenCode binaries.

    EZ_CODE_INSTANCE_ROOT=<fresh root> python3 scripts/journey-test.py <opencode> [<opencode> ...]

Each binary is registered the way an operator registers an in-house build
(`setup-dev-providers.py --external … --startup auto`, its own owned config)
in a root that has no providers.json yet. Each gets a scratch Git repository
under the instance root as its workspace. Then, per binary, through the
Daemon API the web uses: what the registration reports (a), a Project and a
session (b), a plain prompt (c), reasoning (d), an edit chain and its Git
review (e), parallel tool calls (f), an approval (g), a prompt queued after a
running one (h), an interrupt (i), a checkpoint restore (j), a terminal (k),
a long answer (l) and the context window usage (n). Then one Daemon restart
for all of them (m), with the cut answers looked at in the browser before they
are resumed (web/tests/journey-cut.pw.ts), and the browser half
(web/tests/journey-live.pw.ts) on desktop and phone.

Assertions are on structure only (how a run ended, which parts exist, files
on disk, API state), never on the model's wording.

The model is scripts/journey_model.py unless EZ_JOURNEY_NATIVE_CONFIG names
an opencode.json: then a 0600 copy of it, inside the instance root, is each
Provider's owned config (a real model). Its contents, and request and
response bodies, are never printed. Fixture-only checks are skipped then.
EZ_JOURNEY_ALLOW_ENV (comma-separated names) passes the environment the
model needs, such as its API key, as `--allow-env` (never printed).

A step that fails because the product is wrong is listed in KNOWN_DEFECTS
with the reason: it prints `KNOWN DEFECT: …` and the journey goes on. A listed
step that passes fails the run, so the list stays true.
"""

import base64
import json
import os
import re
import secrets
import subprocess
import sys
import time
from pathlib import Path
from urllib.parse import quote, urlencode

SCRIPTS = Path(__file__).resolve().parent
REPO = SCRIPTS.parent
sys.path.insert(0, str(SCRIPTS))
import journey_model  # noqa: E402
from instance import ISOLATED, ROOT, DaemonConnection, accepted, daemon_request, wait_until  # noqa: E402
from instance import daemon_json as api  # noqa: E402
from provider_registry import RELEASES as PINNED  # noqa: E402

# Steps that fail today because of the product, keyed by step letter (all
# binaries) or "<letter>@<version>". Each value says what is wrong and where.
KNOWN_DEFECTS = {}

REAL_CONFIG = os.environ.get("EZ_JOURNEY_NATIVE_CONFIG")
REAL = bool(REAL_CONFIG)
# A real model is slower and less predictable than the fixture.
SLOW = 6 if REAL else 1
TERMINAL = ("succeeded", "failed", "interrupted")
SHELL_RULES = ("bash", "shell")


def log(version, step, text):
    print(f"[{version}] ({step}) {text}", flush=True)


def step(version, letter, fn, *args):
    """Runs a step. A known defect is reported and skipped; anything else fails the run."""
    reason = KNOWN_DEFECTS.get(f"{letter}@{version}") or KNOWN_DEFECTS.get(letter)
    if not reason:
        return fn(*args)
    try:
        fn(*args)
    except (AssertionError, RuntimeError) as error:
        print(f"[{version}] ({letter}) KNOWN DEFECT: {reason} — observed: {str(error)[:300]}", flush=True)
        return None
    raise AssertionError(f"[{version}] ({letter}) passed but is listed in KNOWN_DEFECTS; remove it: {reason}")


# ---------------------------------------------------------------- set-up


def scratch_env():
    """An environment whose home and caches are inside the instance root."""
    home = ROOT / "journey-home"
    env = {"PATH": os.environ.get("PATH", "/usr/bin:/bin"), "LANG": "C.UTF-8"}
    for key, folder in {"HOME": "home", "XDG_CONFIG_HOME": "config", "XDG_DATA_HOME": "data",
                        "XDG_CACHE_HOME": "cache", "XDG_STATE_HOME": "state", "TMPDIR": "tmp"}.items():
        (home / folder).mkdir(parents=True, exist_ok=True)
        env[key] = str(home / folder)
    return env


def binary_version(binary):
    out = subprocess.check_output([binary, "--version"], env=scratch_env(), cwd=ROOT, text=True, timeout=30).strip()
    match = re.fullmatch(r"(?:opencode v)?(\d+\.\d+\.\d+)", out)
    assert match, f"unexpected --version output from {binary}"
    return match.group(1)


def git(directory, *args):
    env = {**scratch_env(), "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.devnull}
    subprocess.run(["git", "-c", "user.name=Journey", "-c", "user.email=journey@example.invalid",
                    "-c", "init.defaultBranch=main", "-c", "commit.gpgsign=false", *args],
                   cwd=directory, env=env, check=True, stdout=subprocess.DEVNULL)


def scratch_repository(version):
    directory = ROOT / "workspaces" / f"journey-{version}"
    directory.mkdir(parents=True)
    (directory / "README.md").write_text(f"# Journey {version}\n\nA scratch repository for the journey suite.\n")
    (directory / "notes.txt").write_text("first note\nsecond note\n")
    git(directory, "init", "-q")
    git(directory, "add", "-A")
    git(directory, "commit", "-q", "-m", "Journey start")
    return directory


ALLOWED_RULES = ("read", "write", "edit")


def permission_rules():
    """What the journey needs: reading and writing files allowed, a shell command asks."""
    return [{"action": name, "resource": "*", "effect": "allow"} for name in ALLOWED_RULES] + [
        {"action": name, "resource": "*", "effect": "ask"} for name in SHELL_RULES
    ]


def fixture_config(model, route):
    return {
        "model": "fixture/local",
        "update": "disable",
        "share": "disabled",
        "automations": False,
        "permissions": permission_rules(),
        "providers": {
            "fixture": {
                "name": "Journey fixture",
                # As the in-house model is declared: the AI SDK package name,
                # reasoning in `reasoning_content`, usage in the stream.
                "package": "@ai-sdk/openai-compatible",
                "settings": {"baseURL": model.base_url(route), "apiKey": "journey-fixture"},
                "models": {
                    "local": {
                        "name": "Journey fixture",
                        "compatibility": {"reasoningField": "reasoning_content", "streamUsage": True},
                        "capabilities": {
                            "tools": True,
                            "input": ["text"],
                            "output": ["text"],
                            "reasoning": {"supported": True, "effort": ["low", "medium", "high"]},
                        },
                        "limit": {"context": 200000, "output": 32000},
                    }
                },
            }
        },
    }


def real_config():
    """The user's config with the journey's permission rules added. Never printed."""
    source = json.loads(Path(REAL_CONFIG).read_text())
    assert isinstance(source, dict), "EZ_JOURNEY_NATIVE_CONFIG must hold a JSON object"
    config = dict(source)
    if isinstance(config.get("permission"), dict) and "permissions" not in config:
        config["permission"] = {**config["permission"], **{name: "allow" for name in ALLOWED_RULES},
                                **{name: "ask" for name in SHELL_RULES}}
    else:
        rules = config.get("permissions") if isinstance(config.get("permissions"), list) else []
        config["permissions"] = list(rules) + permission_rules()
    return config


def real_model(config):
    model = config.get("model")
    if isinstance(model, dict):
        model = f"{model.get('providerID')}/{model.get('model')}"
    assert isinstance(model, str) and "/" in model, "EZ_JOURNEY_NATIVE_CONFIG must name a model (\"provider/model\")"
    return model


def register(binary, version, model):
    ident = "journey-" + version.replace(".", "-")
    owned = ROOT / "owned"
    owned.mkdir(mode=0o700, exist_ok=True)
    path = owned / f"{ident}.json"
    config = real_config() if REAL else fixture_config(model, ident)
    # A real model's key reaches the Provider only through its allow list.
    allow_env = [arg for name in os.environ.get("EZ_JOURNEY_ALLOW_ENV", "").split(",") if name.strip()
                 for arg in ("--allow-env", name.strip())] if REAL else []
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as target:
        json.dump(config, target)
    subprocess.run([SCRIPTS / "setup-dev-providers.py", "--external", ident, "--name", f"Journey {version}",
                    "--executable", binary, "--native-version", version, "--protocol", "v2",
                    "--config", path, "--startup", "auto", *allow_env], cwd=REPO, check=True, stdout=subprocess.DEVNULL)
    return ident, (real_model(config) if REAL else "fixture/local")


# ---------------------------------------------------------------- Daemon views


def session_path(key):
    return "/api/sessions/" + quote(key, safe="")


def state():
    return api("/api/state")


def provider_row(ident):
    return next((p for p in state()["providers"] if p["id"] == ident), None)


def ready(ident, model):
    def check():
        p = provider_row(ident)
        assert not p or p["lifecycle"] != "failed", f"{ident} failed: {p and p.get('error')}"
        return p if p and p["lifecycle"] == "running" and all(p["health"].values()) and model in p["models"] else None

    return wait_until(check, timeout=120, message=f"{ident} did not become ready with {model}")


def session_row(key):
    return next((s for s in state()["sessions"] if s["key"] == key), None)


def runs(key):
    return [e for e in api(session_path(key) + "/execution")["items"] if e["kind"] == "run"]


def run_ids(key):
    return {r["id"] for r in runs(key)}


def wait_run_end(key, known, timeout=90):
    def ended():
        fresh = [r for r in runs(key) if r["id"] not in known and r["status"] in TERMINAL]
        return fresh[-1] if fresh else None

    return wait_until(ended, timeout=timeout * SLOW, message=f"no run of {key} ended")


def wait_running(key, known, timeout=60):
    def started():
        fresh = [r for r in runs(key) if r["id"] not in known]
        return fresh[-1] if fresh else None

    return wait_until(started, timeout=timeout * SLOW, message=f"no run of {key} started")


def messages(key):
    return api(session_path(key) + "/messages?" + urlencode({"timeline": 1, "limit": 100}))["messages"]


def new_messages(key, before):
    return [m for m in messages(key) if m["id"] not in before]


def parts_of(items, kind=None):
    return [p for m in items for p in (m.get("parts") or []) if kind is None or p.get("kind") == kind]


def message_ids(key):
    return {m["id"] for m in messages(key)}


def prompt(key, text):
    receipt = api(session_path(key) + "/prompt", {"text": text, "requestID": secrets.token_hex(16)})
    assert receipt["status"] == "accepted", receipt["status"]
    return receipt


def turn(key, text, timeout=90):
    """Sends a prompt and returns (the run it made, the messages it added)."""
    before, known = message_ids(key), run_ids(key)
    prompt(key, text)
    run = wait_run_end(key, known, timeout)
    # The run's end and its last message can arrive apart.
    added = wait_until(lambda: (m := new_messages(key, before)) and any(x["role"] == "assistant" for x in m) and m,
                       timeout=30 * SLOW, message="the answer did not reach the history")
    return run, added


# ---------------------------------------------------------------- prompts


class Prompts:
    def __init__(self, version):
        self.version = version

    def text(self, scenario, cap=None, nonce=None):
        nonce = nonce or secrets.token_hex(4)
        if not REAL:
            return journey_model.prompt(scenario, f"{self.version}-{nonce}", cap)
        return {
            # A model may answer even this with its shell, and then the run
            # waits for an approval these steps do not give.
            "plain": "Without using any tool, reply with one short sentence saying hello.",
            "reasoning": "Think step by step about whether 17 is prime, then answer in one short sentence.",
            "edit": f"Use your write tool to create {journey_model.EDIT_FILE} containing exactly the word hello, then read it back and reply with one short sentence.",
            "parallel": f"Use your read tool to read {journey_model.PARALLEL_FILES[0]} and {journey_model.PARALLEL_FILES[1]} (both at once if you can), then reply with one short sentence.",
            "approval": f"Use your bash tool to run `{journey_model.APPROVAL_COMMAND}` and reply with one short sentence.",
            # A model may reach for its shell (`seq`) to count, and then the run
            # waits for an approval these steps do not give.
            "long": "Without using any tool, write the numbers from 1 to 2000 yourself, one per line, with no other text.",
            "slow": "Without using any tool, write the numbers from 1 to 3000 yourself, one per line, with no other text.",
        }[scenario] + (f" ({nonce})" if scenario != "plain" else f" Reference {nonce}.")


# Prompts each binary sends in real-model mode, for the count printed first.
REAL_PROMPTS = {"c": 1, "d": 1, "e": 1, "f": 1, "g": 1, "h": 2, "i": 2, "m": 3}
# journey-live.pw.ts: plain, reasoning, edit and approval, on desktop and on the phone.
BROWSER_PROMPTS = 8


# ---------------------------------------------------------------- steps


CAPABILITIES = ("verifiedDistribution", "manageSessions", "nativeInputs", "nativeFirstToken", "compaction",
                "backgroundTools", "readOnlyGitReview", "jobs", "jobCancellation", "modelSpeed", "contextUsage")
SESSION_FEATURES = ("session-compact-v1", "session-background-v1", "session-activity-v1", "read-only-git-review",
                    "session-context-usage-v1")


def step_a(ident, version):
    p = provider_row(ident)
    caps = p["capabilities"]
    facts = {"management": p.get("management"), **{name: caps.get(name) for name in CAPABILITIES}}
    log(version, "a", "external registration reports " + json.dumps(facts, sort_keys=True))
    reasons = caps.get("reasons") or {}
    if reasons:
        log(version, "a", "reasons given for capabilities that are off: " + json.dumps(reasons, ensure_ascii=False, sort_keys=True))
    features = set(state()["features"])
    log(version, "a", "Daemon feature tokens (global, not per Provider): "
        + json.dumps({name: name in features for name in SESSION_FEATURES}, sort_keys=True))
    # What the code does today (internal/ade):
    #   verifiedDistribution: the executable's SHA-256 matches a pinned
    #     release asset (verifiedExecutable in native_distribution.go);
    #   compaction, backgroundTools: supportsSessionControls() =
    #     manageSessions && the features of the Provider's verified pin
    #     (Provider.verifiedPin in native_versions.go): its own row for the
    #     official file, else the row of the version an operator said to
    #     treat it as, while its schema agrees (the contract suite covers that);
    #   Native activity (retry and compaction rows, live shell output) uses
    #     the same predicate, so it is on exactly when compaction is;
    #   readOnlyGitReview: the official file of a pinned version, however it
    #     is registered (supportsReadOnlyReview in read_only_review.go);
    #   jobs, jobCancellation: on once a run has shown the Native's background
    #     Job API (executionJobs in execution_rest.go), so not asserted here
    #     (see the end of the journey); modelSpeed: no model reports speeds;
    #   contextUsage: on once Native served a session's context usage
    #     (context_usage.go), so asserted in step (n), not here.
    # The tokens in state()["features"] say what this Daemon can do at all
    # (the IPC contract); what one Provider offers is in its capabilities.
    official = version in PINNED
    assert p.get("management") == "external", p.get("management")
    assert caps["manageSessions"] is True and caps["nativeInputs"] is True and caps["nativeFirstToken"] is True, facts
    assert caps["verifiedDistribution"] is official, facts
    assert caps["compaction"] is official and caps["backgroundTools"] is official, facts
    assert caps["readOnlyGitReview"] is official, facts
    if not REAL:
        assert caps["modelSpeed"] is False, facts
    assert set(SESSION_FEATURES) <= features, sorted(set(SESSION_FEATURES) - features)
    log(version, "a", f"Native activity {'on' if caps['compaction'] else 'off'} (same predicate as compaction); "
        f"read-only review {'on' if caps['readOnlyGitReview'] else 'off'} under external registration "
        "(on for the official file of a pinned version)")


def step_b(ident, version, workspace, model):
    project = api("/api/projects", accepted({"directory": str(workspace)}))
    assert project["directory"] == str(workspace), project["directory"]
    listed = next((x for x in state()["projects"] if x["id"] == project["id"]), None)
    assert listed and listed["workspaces"][0]["directory"] == str(workspace), listed
    ws = project["workspaces"][0]["id"]
    session = api("/api/sessions", {"provider": ident, "project": project["id"], "workspace": ws,
                                    "model": model, "agent": "build", "title": f"Journey {version}"})
    row = session_row(session["key"])
    assert row and row["provider"] == ident and row["model"] == model, row
    log(version, "b", f"project registered ({len(project['workspaces'])} workspace), session created on {ident}")
    return project, ws, session["key"]


def step_c(key, version, prompts):
    run, added = turn(key, prompts.text("plain"))
    assert run["status"] == "succeeded", run
    texts = [p for m in added if m["role"] == "assistant" for p in m.get("parts") or [] if p.get("kind") == "text"]
    assert texts, [p.get("kind") for p in parts_of(added)]
    log(version, "c", f"plain prompt: run succeeded, {len(texts)} assistant text part(s)")


def step_d(key, version, prompts):
    run, added = turn(key, prompts.text("reasoning"))
    assert run["status"] == "succeeded", run
    kinds = [p.get("kind") for p in parts_of(added)]
    reasoning = [p for p in parts_of(added, "reasoning") if (p.get("detail") or "").strip()]
    if REAL:
        log(version, "d", f"reasoning prompt: run succeeded, reasoning part {'present' if reasoning else 'absent'} (real model)")
        return
    assert reasoning, kinds
    assert "text" in kinds, kinds
    log(version, "d", f"reasoning prompt: run succeeded, reasoning part present before text ({kinds})")


def step_e(key, version, prompts, workspace, ws):
    text = prompts.text("edit")
    run, added = turn(key, text)
    assert run["status"] == "succeeded", run
    target = workspace / journey_model.EDIT_FILE
    assert target.is_file() and target.read_text().strip(), f"{target.name} missing or empty"
    if not REAL:
        assert target.read_text() == journey_model.EDIT_CONTENT, "journey.txt content differs from the write call"
    tools = parts_of(added, "tool")
    names = [t.get("name") for t in tools]
    assert len(tools) >= 2 and all(t.get("status") == "completed" for t in tools), [(t.get("name"), t.get("status")) for t in tools]
    status = api(f"/api/workspaces/{ws}/git")
    changed = [c for c in status["changes"] if c["path"] == target.name]
    assert status["available"] and changed, status
    diff = api(f"/api/workspaces/{ws}/diff?" + urlencode({"path": target.name, "side": "unstaged"}))
    assert "@@" in diff["diff"] and len(diff.get("reviewed") or "") == 64, {k: diff.get(k) for k in ("path", "side", "binary", "truncated")}
    log(version, "e", f"edit chain: run succeeded, tools {names} completed, {target.name} on disk, "
        f"git change {changed[0]}, diff has a hunk")
    return text


def step_f(key, version, prompts):
    run, added = turn(key, prompts.text("parallel"))
    assert run["status"] == "succeeded", run
    tools = parts_of(added, "tool")
    calls = {t.get("call") for t in tools}
    assert len(tools) >= 2 and len(calls) == len(tools), [(t.get("name"), t.get("call")) for t in tools]
    assert all(t.get("status") == "completed" for t in tools), [(t.get("name"), t.get("status")) for t in tools]
    together = max(sum(1 for p in m.get("parts") or [] if p.get("kind") == "tool") for m in added)
    if not REAL:
        assert together >= 2, "the two calls were not in one assistant message"
    log(version, "f", f"parallel tool calls: {len(tools)} tool parts completed ({together} in one message), run succeeded")


def step_g(key, version, prompts):
    before, known = message_ids(key), run_ids(key)
    prompt(key, prompts.text("approval"))

    def pending():
        items = [i for i in api("/api/attention?" + urlencode({"session": key}))["items"] if i["status"] == "pending"]
        return items or None

    items = wait_until(pending, timeout=60 * SLOW, message="no approval request appeared")
    assert len(items) == 1 and items[0]["kind"] == "permission", [(i["kind"], i["status"]) for i in items]
    item = items[0]
    assert "once" in item["decisions"], item["decisions"]
    row = session_row(key)
    code, body = daemon_request(session_path(key) + f"/attention/{item['kind']}/{quote(item['id'], safe='')}",
                                {"epoch": item["epoch"], "version": item["version"], "action": "once"})
    assert code == 204, (code, body[:200])
    run = wait_run_end(key, known, 90)
    assert run["status"] == "succeeded", run
    added = new_messages(key, before)
    shells = [t for t in parts_of(added, "tool") if t.get("name") in SHELL_RULES]
    assert shells and all(t.get("status") == "completed" for t in shells), [(t.get("name"), t.get("status")) for t in parts_of(added, "tool")]
    assert not [i for i in api("/api/attention?" + urlencode({"session": key}))["items"] if i["status"] == "pending"]
    log(version, "g", f"approval: one permission request ({row and row.get('status')} while waiting), "
        f"approved once, shell tool completed, run succeeded")


def step_h(ident, key, version, prompts, project, ws, model):
    slow = prompts.text("slow", cap=6)
    queued = prompts.text("plain")
    known = run_ids(key)
    prompt(key, slow)
    running = wait_running(key, known)
    s = state()
    provider = next(p for p in s["providers"] if p["id"] == ident)
    qid = secrets.token_hex(16)
    code, body = daemon_request(session_path(key) + "/queue", {"id": qid, "project": project["id"], "workspace": ws,
                                                               "epoch": provider["epoch"], "generation": s["epoch"],
                                                               "action": "add", "text": queued})
    assert code == 204, (code, body[:200])
    listed = api(session_path(key) + "/queue")
    assert [q["id"] for q in listed] == [qid] and listed[0]["state"] == "waiting", [(q["id"], q["state"]) for q in listed]
    # Still the slow run: the queued prompt waits for it.
    assert not [r for r in runs(key) if r["id"] not in known and r["status"] in TERMINAL], "the slow run ended before the queue was checked"
    assert running["status"] in ("running", "queued", "retry"), running["status"]
    first = wait_run_end(key, known, 60)
    assert first["status"] == "succeeded", first
    after = known | {first["id"]}
    second = wait_run_end(key, after, 60)
    assert second["status"] == "succeeded", second
    assert second.get("started", 0) >= first.get("started", 0), "the queued prompt's run started before the running one"
    wait_until(lambda: api(session_path(key) + "/queue") == [], timeout=30, message="the queue did not empty")
    receipt = api(session_path(key) + f"/prompt-receipts/{qid}")
    assert receipt["status"] == "accepted", receipt["status"]
    if not REAL:
        count = model.turn_count(ident, queued)
        assert count == 1, f"the queued prompt reached the model {count} times"
    log(version, "h", "queue: added while running (state waiting), sent after the run ended, receipt accepted, "
        + ("one model call" if not REAL else "model calls not counted (real model)"))
    return qid


def step_i(ident, key, version, prompts, model):
    known = run_ids(key)
    dropped = model.disconnect_count(ident)
    prompt(key, prompts.text("slow"))
    running = wait_running(key, known)
    # Interrupt once this run's answer is streaming, as a user pressing stop would.
    wait_until(lambda: any(r.get("parent") == running["id"] and r.get("firstOutputObserved")
                           for r in api(session_path(key) + "/execution")["items"]),
               timeout=30 * SLOW, message="the slow answer did not start streaming")
    s = state()
    provider = next(p for p in s["providers"] if p["id"] == ident)
    code, body = daemon_request(session_path(key) + "/interrupt", {"epoch": provider["epoch"], "generation": s["epoch"]})
    assert code == 204, (code, body[:200])
    ended = wait_run_end(key, known, 60)
    assert ended["status"] == "interrupted", ended
    wait_until(lambda: session_row(key)["status"] not in ("running", "busy", "queued", "retry"), timeout=30,
               message="the session stayed busy after the interrupt")
    if not REAL:
        # The model request itself was dropped, not left streaming.
        wait_until(lambda: model.disconnect_count(ident) > dropped, timeout=30,
                   message="the interrupted model request was not closed")
    run, _ = turn(key, prompts.text("plain"))
    assert run["status"] == "succeeded", run
    log(version, "i", "interrupt: the streaming run ended interrupted"
        + (", its model request was closed" if not REAL else "") + ", the next prompt succeeded")


def approve_once(key):
    """Answers the session's one pending permission request with "once"."""
    def pending():
        items = [i for i in api("/api/attention?" + urlencode({"session": key}))["items"] if i["status"] == "pending"]
        return items or None

    items = wait_until(pending, timeout=60 * SLOW, message="no approval request appeared")
    assert len(items) == 1 and items[0]["kind"] == "permission", [(i["kind"], i["status"]) for i in items]
    item = items[0]
    code, body = daemon_request(session_path(key) + f"/attention/{item['kind']}/{quote(item['id'], safe='')}",
                                {"epoch": item["epoch"], "version": item["version"], "action": "once"})
    assert code == 204, (code, body[:200])


def step_o(ident, version, prompts, project, ws, model):
    """The user stops a run while its shell command is still running."""
    key = api("/api/sessions", {"provider": ident, "project": project["id"], "workspace": ws,
                                "model": model, "agent": "build", "title": f"Journey {version} stop"})["key"]
    known = run_ids(key)
    prompt(key, prompts.text("sleep"))
    approve_once(key)

    def shell(statuses):
        tools = [t for t in parts_of(messages(key), "tool") if t.get("name") in SHELL_RULES]
        return tools[-1] if tools and tools[-1].get("status") in statuses else None

    wait_until(lambda: shell(("running",)), timeout=60 * SLOW, message="the shell command did not start running")
    s = state()
    provider = next(p for p in s["providers"] if p["id"] == ident)
    code, body = daemon_request(session_path(key) + "/interrupt", {"epoch": provider["epoch"], "generation": s["epoch"]})
    assert code == 204, (code, body[:200])
    ended = wait_run_end(key, known, 60)
    assert ended["status"] == "interrupted", ended
    stopped = wait_until(lambda: shell(("error", "completed")), timeout=30 * SLOW,
                         message="the stopped shell command still reads running")
    # Native's closing words name a file under the instance root: the log keeps only the status.
    closing = (stopped.get("output") or "") + (stopped.get("error") or "")
    kept = not REAL and journey_model.SLEEP_PRINTS in closing
    log(version, "o", f"stop during a running shell command: the run ended interrupted, the tool part reads "
        f"{stopped.get('status')}" + (", with what the command printed before the stop" if kept else ""))
    item = {"version": version, "key": key, "kind": "stopped-tool"}
    if kept:
        # The card shows what Native kept of the command's output.
        item["printed"] = journey_model.SLEEP_PRINTS
    return item


def step_j(key, version, workspace, edit_prompt):
    listed = api(session_path(key) + "/checkpoints")["checkpoints"]
    # The label is the prompt, cut at 80 characters (checkpoints.go recordTurnCheckpoint).
    label = edit_prompt.strip()[:80]
    cp = next((c for c in listed if (c.get("label") or "").rstrip("…") == label), None)
    assert cp, f"no checkpoint for the edit prompt among {len(listed)}"
    target = workspace / journey_model.EDIT_FILE
    assert target.exists()
    result = api(session_path(key) + f"/checkpoints/{cp['id']}/restore", {}, method="POST")
    assert result.get("ok") and result.get("undo"), {k: result.get(k) for k in ("ok", "id")}
    assert not target.exists(), f"{target.name} still exists after restoring the checkpoint before the edit"
    assert (workspace / "README.md").is_file() and (workspace / "notes.txt").is_file()
    log(version, "j", f"checkpoint: {len(listed)} listed, restored the one before the edit chain, {target.name} gone")


def step_k(version, ws):
    base = f"/api/workspaces/{ws}/terminals"
    term = api(base, {"cols": 100, "rows": 30})
    path = base + "/" + term["id"]
    token = f"journey-{secrets.token_hex(6)}"
    try:
        api(path + "/input", {"epoch": term["epoch"], "data": base64.b64encode(f"echo {token}-$((40+2))\n".encode()).decode()})
        connection = DaemonConnection("daemon", timeout=20)
        try:
            connection.request("GET", path + "/events?" + urlencode({"epoch": term["epoch"]}), headers={"Last-Event-ID": "0"})
            response = connection.getresponse()
            assert response.status == 200, response.status
            output, frame, deadline = bytearray(), {}, time.monotonic() + 20
            while time.monotonic() < deadline:
                line = response.readline()
                if not line:
                    break
                line = line.decode().rstrip("\r\n")
                if line and not line.startswith(":"):
                    name, _, value = line.partition(":")
                    frame[name] = value.lstrip(" ")
                    continue
                if frame.get("event") == "output":
                    output.extend(base64.b64decode(json.loads(frame["data"])["data"]))
                    # The shell computes the suffix: only its output, not the echoed line, has it.
                    if f"{token}-42".encode() in output:
                        break
                frame = {}
            assert f"{token}-42".encode() in output, f"the command's output was not read back ({len(output)} bytes of output)"
        finally:
            connection.close()
    finally:
        daemon_request(path, method="DELETE")
    wait_until(lambda: not api(base)["items"], timeout=15, message="the terminal stayed open")
    log(version, "k", "terminal: opened in the workspace, echo read back, closed")


def step_l(key, version, prompts):
    run, added = turn(key, prompts.text("long"), timeout=120)
    assert run["status"] == "succeeded", run
    answer = [m for m in added if m["role"] == "assistant"][-1]
    full = api(session_path(key) + "/messages/" + quote(answer["id"], safe=""))
    text = full.get("text") if isinstance(full, dict) and "text" in full else (full.get("message") or {}).get("text", "")
    sent = len(journey_model.long_text())
    assert len(text) >= sent >= journey_model.LONG_SIZE, (len(text), sent, answer.get("truncated"))
    log(version, "l", f"long output: stored message has {len(text)} characters (sent {sent}), "
        f"history page truncated={bool(answer.get('truncated'))}")


# The context usage endpoint (GET /api/experimental/session/{id}/context/usage)
# first appears in OpenCode 2.5.1; the Daemon learns it from the first call.
CONTEXT_USAGE_SINCE = (2, 5, 1)
CONTEXT_USAGE_KEYS = {"session", "provider", "compacted", "compactionCount", "estimatedTotal", "window", "cache", "buckets"}


def serves_context_usage(version):
    return tuple(int(x) for x in version.split(".")) >= CONTEXT_USAGE_SINCE


def step_n(ident, key, version):
    """The session's context window usage: served and shown on 2.5.1, refused and off before it."""
    expected = serves_context_usage(version)
    # The route reads no query: a request for prompt text changes nothing.
    code, body = daemon_request(session_path(key) + "/context-usage?includeText=true&topItems=50")
    caps = wait_until(lambda: (c := provider_row(ident)["capabilities"]) and c.get("contextUsage") is expected and c,
                      timeout=10, message=f"contextUsage did not settle at {expected}")
    reasons = caps.get("reasons") or {}
    if not expected:
        assert code == 409, (code, body[:200])
        assert "contextUsage" in reasons, reasons
        again, _ = daemon_request(session_path(key) + "/context-usage")
        assert again == 409, again
        log(version, "n", f"context usage: refused with 409 twice, capability contextUsage=false ({reasons['contextUsage']})")
        return
    assert code == 200, (code, body[:200])
    usage = json.loads(body)
    assert set(usage) == CONTEXT_USAGE_KEYS, sorted(usage)
    assert usage["session"] == key and usage["provider"] == ident, (usage["session"], usage["provider"])
    window = usage["window"]
    assert set(window) <= {"measured", "limit", "compactionTrigger", "reserve", "model"}, sorted(window)
    assert all(set(b) == {"id", "tokens", "count"} for b in usage["buckets"]), usage["buckets"][:3]
    assert "contextUsage" not in reasons, reasons
    if not REAL:
        assert window["limit"] > 0 and window["measured"] > 0, window
    buckets = ", ".join(f"{b['id']} {b['tokens']}" for b in usage["buckets"][:4])
    log(version, "n", f"context usage: 200, measured {window['measured']} of limit {window['limit']}"
        f"{' (trigger ' + str(window['compactionTrigger']) + ')' if 'compactionTrigger' in window else ''}, "
        f"estimated {usage['estimatedTotal']}, compactions {usage['compactionCount']}, buckets [{buckets}]; "
        "capability contextUsage=true")


def queue_add(ident, key, project, ws, text):
    s = state()
    provider = next(p for p in s["providers"] if p["id"] == ident)
    qid = secrets.token_hex(16)
    code, body = daemon_request(session_path(key) + "/queue", {"id": qid, "project": project["id"], "workspace": ws,
                                                               "epoch": provider["epoch"], "generation": s["epoch"],
                                                               "action": "add", "text": text})
    assert code == 204, (code, body[:200])
    return qid


def step_m(journeys, model):
    """One Daemon restart while each session runs a slow answer with a prompt queued behind it."""
    before = {}
    for j in journeys:
        key = j["key"]
        known = run_ids(key)
        j["restart_prompt"] = j["prompts"].text("slow", cap=60)
        prompt(key, j["restart_prompt"])
        wait_running(key, known)
        # Slow under the test model, so that after the restart its run is
        # still under way when the next prompt arrives (after_restart).
        j["restart_queued"] = j["prompts"].text("plain" if REAL else "slow", cap=6)
        qid = queue_add(j["ident"], key, j["project"], j["ws"], j["restart_queued"])
        queue = api(session_path(key) + "/queue")
        assert [(q["id"], q["state"]) for q in queue] == [(qid, "waiting")], [(q["id"], q["state"]) for q in queue]
        receipt = api(session_path(key) + f"/prompt-receipts/{j['queued']}")["status"] if j.get("queued") else None
        before[key] = (message_ids(key), known, qid, receipt)
    # Fixture only: two more sessions whose answer is cut with a reasoning
    # step and a tool call still open.
    for j in [] if REAL else journeys:
        j["open_cuts"] = []
        for kind, scenario in (("reasoning", "slowthink"), ("tool", "slowtool")):
            key = api("/api/sessions", {"provider": j["ident"], "project": j["project"]["id"], "workspace": j["ws"],
                                        "model": j["model"], "agent": "build", "title": f"Journey {j['version']} cut {kind}"})["key"]
            text = j["prompts"].text(scenario, cap=60)
            known = run_ids(key)
            prompt(key, text)
            wait_running(key, known)
            wanted = "reasoning" if kind == "reasoning" else "tool"
            wait_until(lambda: parts_of(messages(key), wanted) or None, timeout=60 * SLOW,
                       message=f"the {kind} step did not open before the restart")
            j["open_cuts"].append({"version": j["version"], "key": key, "kind": kind})
    old = {p["id"]: (p["pid"], p["epoch"]) for p in state()["providers"]}
    old_daemon = api("/ipc")["pid"]
    subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
    subprocess.run([SCRIPTS / "dev", "start"], check=True, stdout=subprocess.DEVNULL)
    assert api("/ipc")["pid"] != old_daemon
    for j in journeys:
        step(j["version"], "m", cut_by_restart, j, before[j["key"]], old[j["ident"]])
    # While every cut session still reads interrupted: what its conversation shows.
    cut_in_browser(journeys)
    for j in journeys:
        step(j["version"], "m", after_cut, j, before[j["key"]], model)


def engines():
    """Chromium, then WebKit: Safari's engine runs the same browser steps.
    A developer machine without WebKit may leave it out (EZ_SKIP_WEBKIT=1;
    scripts/test-stack refuses that in CI). The real-model journey runs
    Chromium only, so its prompts are not paid for twice."""
    if REAL or os.environ.get("EZ_SKIP_WEBKIT") == "1":
        print("journey: WebKit was left out of this run" + (" (real model)" if REAL else " (EZ_SKIP_WEBKIT=1). CI runs it."), flush=True)
        return ("chromium",)
    return ("chromium", "webkit")


def run_spec(spec, env, engine):
    """One browser spec on one engine, with its own output directory (Playwright empties it first)."""
    env = dict(env, EZ_PLAYWRIGHT_BROWSER=engine)
    if engine != "chromium":
        # One set of review screenshots, from Chromium.
        env.pop("EZ_JOURNEY_SCREENSHOTS", None)
    subprocess.run(["pnpm", "-C", "web", "exec", "playwright", "test", spec, "--output", str(ROOT / "playwright" / engine)],
                   cwd=REPO, env=env, check=True)


def cut_in_browser(journeys):
    cut = [{"version": j["version"], "key": j["key"], "kind": "text"} for j in journeys if j.get("cut")]
    for j in journeys:
        for item in j.get("open_cuts") or []:
            wait_until(lambda: (r := session_row(item["key"])) and r["status"] == "interrupted" and r.get("cut"), timeout=60 * SLOW,
                       message=f"the session cut with an open {item['kind']} step does not read interrupted")
            cut.append(item)
        if j.get("stopped"):
            cut.append(j["stopped"])
    if not cut:
        return
    env = dict(os.environ, EZ_CODE_TEST_JOURNEY="1", EZ_JOURNEY_CUT=json.dumps(cut))
    ran = engines()
    for engine in ran:
        # Read only: each engine finds every session as the restart left it.
        run_spec("tests/journey-cut.pw.ts", env, engine)
    said = {
        "text": "the conversation ends with the notice that its answer was cut, under the last message, and nothing in it reads as running",
        "reasoning": "an answer cut with its reasoning step open: the cut notice, the step reads 생각 과정 (not 생각하는 중…)",
        "tool": "an answer cut with a tool call open: the cut notice, the tool card reads 끝나지 않음 (not 오류, not running) without Native's closing words",
        "stopped-tool": "a run stopped during its shell command: 중단됨, no cut notice, the tool card reads 중단됨 (not 오류, not running) without Native's closing words or the output file",
    }
    for item in cut:
        log(item["version"], "m" if item["kind"] != "stopped-tool" else "o",
            f"browser ({', '.join(ran)}), desktop and 390×844: " + said[item["kind"]])


def cut_by_restart(j, before, old):
    p = ready(j["ident"], j["model"])
    assert (p["pid"], p["epoch"]) != old, "the Provider was not started again"
    key = j["key"]
    row = wait_until(lambda: session_row(key), timeout=30, message="the session is gone after the restart")
    assert row["provider"] == j["ident"] and row["workspace"] == j["ws"], row
    ids, known, qid, receipt = before
    after = wait_until(lambda: (m := message_ids(key)) >= ids and m, timeout=60, message="messages were not restored")
    if receipt:
        assert api(session_path(key) + f"/prompt-receipts/{j['queued']}")["status"] == receipt
    # The answer in flight was cut by the stop. A run of the Provider's
    # previous epoch is reported "unknown" by design (execution.go advance).
    cut = wait_until(lambda: next((r for r in runs(key) if r["id"] not in known and r["status"] in TERMINAL + ("unknown",)), None),
                     timeout=90 * SLOW, message="the run cut by the restart did not end")
    # The Daemon cannot tell how the cut run ended and says "unknown"
    # (execution.go advance, source provider.epoch). Native's outcome for the
    # session is still that of the run before it, so the row says the last
    # answer was interrupted instead of repeating that outcome.
    assert (cut["status"], cut.get("source")) == ("unknown", "provider.epoch"), (cut["status"], cut.get("source"))
    cut_row = wait_until(lambda: (r := session_row(key)["status"]) == "interrupted" and r, timeout=30 * SLOW,
                         message=f"the session whose answer was cut reads {session_row(key)['status']}, not interrupted")
    # The row also says why: nobody stopped this run, its Provider process ended under it.
    assert session_row(key).get("cut") is True, "the row does not say its last run was cut with its Provider"
    j["cut"] = {"run": cut, "row": cut_row, "messages": len(after)}


def after_cut(j, before, model):
    key = j["key"]
    _, known, qid, _ = before
    cut, cut_row = j["cut"]["run"], j["cut"]["row"]
    # The prompt queued behind it survives the restart, stopped: a new
    # Daemon generation does not send it by itself (prompt_queue.go
    # sendQueueItem); the composer offers 다시 보내기, which is "resume".
    s = state()
    kept = api(session_path(key) + "/queue")
    assert [(q["id"], q["state"]) for q in kept] == [(qid, "waiting")], [(q["id"], q["state"]) for q in kept]
    assert kept[0]["generation"] != s["epoch"], "the queued prompt was not from the previous Daemon"
    if not REAL:
        assert model.turn_count(j["ident"], j["restart_queued"]) == 0, "the stopped prompt was sent without a resume"
    provider = next(p for p in s["providers"] if p["id"] == j["ident"])
    code, body = daemon_request(session_path(key) + "/queue", {"id": qid, "project": j["project"]["id"], "workspace": j["ws"],
                                                               "epoch": provider["epoch"], "generation": s["epoch"],
                                                               "action": "resume", "revision": kept[0]["revision"]})
    assert code == 204, (code, body[:200])
    wait_until(lambda: api(session_path(key) + "/queue") == [], timeout=60 * SLOW,
               message="the resumed prompt was not sent")
    queued = wait_until(lambda: (r := api(session_path(key) + f"/prompt-receipts/{qid}"))["status"] != "uncertain" and r,
                        timeout=60 * SLOW, message="the queued prompt's receipt did not settle")
    assert queued["status"] == "accepted", queued["status"]
    # A plain prompt sent while the resumed one is on its way or running is
    # refused: Native would answer both in one turn (two user messages, one
    # answer). The sender queues it, sends an immediate instruction, or sends
    # it again once the run has ended, which is what happens here.
    follow = j["prompts"].text("plain")
    if not REAL:
        wait_until(lambda: session_row(key)["status"] in ("running", "busy"), timeout=60 * SLOW,
                   message="the resumed prompt's run did not start")
        busy = daemon_request(session_path(key) + "/prompt", {"text": follow, "requestID": secrets.token_hex(16)})
        assert busy[0] == 409 and "실행 중" in busy[1].decode(), busy
        assert model.turn_count(j["ident"], follow) == 0, "the refused prompt reached the model"
    resumed = wait_run_end(key, known | {cut["id"]}, 90)
    assert resumed["status"] == "succeeded", resumed
    assert session_row(key)["status"] != "interrupted", "the row still reads interrupted after a later run"
    assert not session_row(key).get("cut"), "the row still says its run was cut after a later run"
    if not REAL:
        count = model.turn_count(j["ident"], j["restart_queued"])
        assert count == 1, f"the prompt queued across the restart reached the model {count} times"
    run, _ = turn(key, follow)
    assert run["status"] == "succeeded", run
    if not REAL:
        assert model.turn_count(j["ident"], follow) == 1, "the prompt sent after the run did not get a turn of its own"
    log(j["version"], "m", f"Daemon restart mid-answer: session and {j['cut']['messages']} messages restored, the cut run ended "
        f"{cut['status']} (session row then {cut_row}), the queued prompt was kept stopped, then resumed and sent once (receipt accepted), "
        f"{'a plain prompt during its run was refused (409), ' if not REAL else ''}"
        "Provider back with a new PID, the prompt sent after it got its own turn")


# ---------------------------------------------------------------- browser


def browser(journeys):
    ran = engines()
    for engine in ran:
        if engine != ran[0]:
            # The pass before edited and wrote files: each engine starts from
            # the committed scratch repository, so its diff review has a hunk.
            for j in journeys:
                git(j["workspace"], "checkout", "-q", "--", ".")
                git(j["workspace"], "clean", "-fdq")
        browser_pass(journeys, engine)
    for j in journeys:
        log(j["version"], "browser", f"{' and '.join(ran)}, desktop and 390×844 each: overview, session, composer reply, reasoning block, tool cards, "
            "approval card, Git tool and diff review hunk, "
            + ("network cut: skipped (fixture only), " if REAL else
               "on desktop (Chromium) a network cut during a streaming answer with the Git tool open (the answer, "
               "an idle session and a file written meanwhile shown after it, without a reload), ")
            + "terminal echo, context usage "
            + ("shown" if j["contextUsage"] else "absent") + " in the usage tool; on the phone each closed tool returned to the conversation")


def browser_pass(journeys, engine):
    shots = os.environ.get("EZ_JOURNEY_SCREENSHOTS")
    sessions = []
    for j in journeys:
        p = j["prompts"]
        sessions.append({
            "version": j["version"], "key": j["key"], "title": f"Journey {j['version']}",
            "project": j["project"]["name"], "real": REAL, "contextUsage": j["contextUsage"],
            "prompts": {name: p.text(name) for name in ("plain", "reasoning", "edit", "approval")},
            "mobile": {name: p.text(name) for name in ("plain", "reasoning", "edit", "approval")},
            # Streams for 8 s: the desktop run cuts the browser's network during it.
            "cut": p.text("slow", cap=8), "workspace": str(j["workspace"]),
        })
    env = dict(os.environ, EZ_CODE_TEST_JOURNEY="1", EZ_JOURNEY_LIVE=json.dumps({"sessions": sessions}))
    if shots:
        env["EZ_JOURNEY_SCREENSHOTS"] = shots
    run_spec("tests/journey-live.pw.ts", env, engine)


# ---------------------------------------------------------------- main


def journey(j, model):
    version, ident, key = j["version"], j["ident"], None
    prompts = j["prompts"]
    workspace = j["workspace"]
    step(version, "a", step_a, ident, version)
    project, ws, key = step_b(ident, version, workspace, j["model"])
    j.update(project=project, ws=ws, key=key)
    step(version, "c", step_c, key, version, prompts)
    step(version, "d", step_d, key, version, prompts)
    edit = step(version, "e", step_e, key, version, prompts, workspace, ws)
    step(version, "f", step_f, key, version, prompts)
    step(version, "g", step_g, key, version, prompts)
    j["queued"] = step(version, "h", step_h, ident, key, version, prompts, project, ws, model)
    if not j["queued"]:
        log(version, "m", "the restart step will not check the receipt of step (h): (h) did not finish")
    step(version, "i", step_i, ident, key, version, prompts, model)
    if edit:
        step(version, "j", step_j, key, version, workspace, edit)
    else:
        log(version, "j", "checkpoint: skipped, the edit chain (e) did not finish")
    step(version, "k", step_k, version, ws)
    if REAL:
        log(version, "l", "long output: skipped (fixture only)")
    else:
        step(version, "l", step_l, key, version, prompts)
    j["contextUsage"] = serves_context_usage(version)
    step(version, "n", step_n, ident, key, version)
    if REAL:
        log(version, "o", "stop during a running shell command: skipped (fixture only)")
    else:
        j["stopped"] = step(version, "o", step_o, ident, version, prompts, project, ws, j["model"])
    caps = provider_row(ident)["capabilities"]
    log(version, "a", f"after the journey: jobs={caps.get('jobs')} jobCancellation={caps.get('jobCancellation')}")


def main():
    if not ISOLATED:
        raise SystemExit("Run in a fresh isolated instance: EZ_CODE_INSTANCE_ROOT=$(mktemp -d)")
    assert not (ROOT / "providers.json").exists(), "the journey starts from a root without providers.json"
    binaries = [Path(b).resolve(strict=True) for b in sys.argv[1:]]
    if not binaries:
        raise SystemExit("usage: journey-test.py <opencode binary> [<opencode binary> ...]")
    os.umask(0o077)
    started = time.monotonic()
    if REAL:
        each = sum(REAL_PROMPTS.values())
        print(f"Real model mode: {len(binaries)} binaries × {each} prompts = {len(binaries) * each} prompts through the API, "
              f"plus {BROWSER_PROMPTS} per binary from the browser (desktop and phone)", flush=True)
    with journey_model.JourneyModel() as model:
        journeys = []
        for binary in binaries:
            version = binary_version(binary)
            ident, model_name = register(binary, version, model)
            workspace = scratch_repository(version)
            model.serve(ident, workspace)
            journeys.append({"version": version, "ident": ident, "model": model_name, "workspace": workspace,
                             "prompts": Prompts(version)})
        failed = True
        try:
            subprocess.run([SCRIPTS / "dev", "start"], check=True, stdout=subprocess.DEVNULL)
            for j in journeys:
                ready(j["ident"], j["model"])
            for j in journeys:
                journey(j, model)
            step_m(journeys, model)
            browser(journeys)
            failed = False
        finally:
            if model.missing:
                print(f"fixture: scenarios asked for tools that were not offered: {sorted(set(map(str, model.missing)))}; "
                      f"offered: {model.offered}", flush=True)
            if failed and (ROOT / "daemon.log").exists():
                print("daemon.log (last lines):", flush=True)
                for line in (ROOT / "daemon.log").read_text(errors="replace").splitlines()[-25:]:
                    print("  " + line[:400], flush=True)
            subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
    print(f"journey: {', '.join(j['version'] for j in journeys)} passed in {time.monotonic() - started:.0f}s", flush=True)


if __name__ == "__main__":
    main()
