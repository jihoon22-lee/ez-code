#!/usr/bin/env python3
"""From a task to a merged pull request, with a real OpenCode binary and a
stand-in for GitHub (scripts/github_fixture.py).

Run through ./scripts/test-stack flow, in a root without providers.json:

    flow-test.py <opencode>

Set EZ_CODE_TEST_GITHUB_ENTERPRISE=1 to exercise a registered Enterprise
domain with the same fixture, including both browser sizes.

The binary is registered the way an operator does (--external). A fixture
model on the loopback writes the code, and the instance finds a `gh` and an
`ssh` of the fixture first: no account, no real model, and no way to the real
GitHub. Over the API of the Daemon:

  a. a task is given to a session in a Worktree of its own. The session gets
     the task only when the Worktree is prepared
  b. the check fails on what the agent wrote. The prompt about it has the end
     of its output, set apart as such, and not the script. It passes on what
     the agent wrote then; a change after that makes the result an old one
  c. the pull request commits and pushes the work, and the task is tied to it;
     making it again does not make a second one
  d. its check fails on GitHub. The prompt about it has the end of the log,
     set apart as outside text; the next push makes it pass
  e. the pull request is merged as the user looked at it, not as it became
     since; the task stays open until the user completes it, and the Worktree
     is put away with nothing lost, whatever goes on in the source
  f. a check that runs while the Daemon ends is told as cut off, not as failed,
     and runs again
  g. once the pull request is merged GitHub is left alone

Last, the browser half (web/tests/flow-live.pw.ts): the same way with the
screens alone, on a desktop and on a phone. Then a second task there, which
ez-code carries on by itself as far as the user let it: a role for the
session, the failed check sent back to it, a review against the criteria and
a note for the session after it. And once more without a task, from the first
screen of a new browser to the end: a new session starts in a Worktree of its
own, its first message waits until that is prepared, another Project is allowed
once and used from then on, commands stop asking once the user says so, and one
line above the conversation says what comes next up to the end of the Worktree.
Then a repository with Git hooks: a commit goes without them and says so, the
user has them run with the push, what they refuse goes to the session, and the
next commit and the pull request go through them.
"""

import importlib.util
import json
import os
import subprocess
import sys
import time
import uuid
from pathlib import Path
from urllib.parse import quote

SCRIPTS = Path(__file__).resolve().parent
REPO = SCRIPTS.parent
sys.path.insert(0, str(SCRIPTS))
import journey_model as fixture  # noqa: E402
from github_fixture import OWNER, GitHub  # noqa: E402
from instance import ISOLATED, ROOT, accepted, daemon_request, wait_until  # noqa: E402
from instance import daemon_json as api  # noqa: E402

spec = importlib.util.spec_from_file_location("journey_test", SCRIPTS / "journey-test.py")
journey = importlib.util.module_from_spec(spec)
spec.loader.exec_module(journey)

PROVIDER, MODEL = "flow", "fixture/local"
HOST = "git.corp.example" if os.getenv("EZ_CODE_TEST_GITHUB_ENTERPRISE") == "1" else "github.com"
READY = ".cache/ready"
PREPARE = f"echo 'getting ready'; {{until}}; mkdir -p .cache; date > {READY}; echo 'ready'"
# What a preparation waits for that has to go on until the test has looked. A
# length of time can be over before that on a slow machine.
GO = ".cache/go"
TOLD = f"until [ -e {GO} ]; do sleep 0.1; done"
# What the check says of the first go, and of the others. A session that is
# sent the first one by ez-code does the second.
WRONG, RIGHT = "not ok 1 - ten are allowed", "ok 1 - ten are allowed"
MEND = fixture.prompt("fix", "second")
CHECK = f"test -f {READY} || {{ echo 'not prepared'; exit 3; }}; if grep -q 'count <= 10' {fixture.FIX_FILE}; then echo '{RIGHT}'; else echo '{WRONG}'; echo '{MEND}'; exit 1; fi"
LONG_CHECK = "echo started; sleep 60; echo ended"
# What the hooks of a repository say. Before a push they look for what CI would
# not take, and a commit waits for them long enough to load the page again.
HOOK_LOOKS, HOOK_SAYS = "looking at the staged files", f"{fixture.FIX_FILE}:2: a debugger statement"
HOOKS = {
    "pre-commit": f"echo pre-commit >> .git/hook-log\necho '{HOOK_LOOKS}'\nsleep 8\n",
    "pre-push": f"echo pre-push >> .git/hook-log\nif git grep -q debugger HEAD -- src; then echo '{HOOK_SAYS}'; echo '{fixture.prompt('fix', 'third')}'; exit 1; fi\n",
}
HOOK_BRANCH = "feat/hooks"
# "CI" does not take a debugger statement, which the check here says nothing of.
CI_SAYS = "Unexpected 'debugger' statement"
CI = [{"name": "lint", "workflow": "CI", "queue": 0.5, "seconds": 2, "path": fixture.FIX_FILE, "fails": "debugger", "failure": [f"{fixture.FIX_FILE}:2:3", f"  error  {CI_SAYS}  no-debugger", "1 problem"]},
      {"name": "test", "workflow": "CI", "queue": 0.5, "seconds": 1}]


def project_path(project, rest):
    return f"/api/projects/{quote(project['id'], safe='')}/{rest}"


def repository_key(name):
    prefix = "" if HOST == "github.com" else HOST + "/"
    return f"{prefix}{OWNER}/{name}"


def workspace_path(ws, rest):
    if HOST != "github.com" and rest.startswith("pull"):
        # Pin the origin that the flow card showed, as the browser does.
        repository = flow_of(ws)["repository"]
        assert repository.startswith(HOST + "/")
        rest += ("&" if "?" in rest else "?") + "repository=" + quote(repository, safe="")
    return f"/api/workspaces/{quote(ws, safe='')}/{rest}"


def hosted(hub, name, until="sleep 3"):
    """A Project whose origin is a repository of the stand-in, with its commands registered by the user.

    The command that prepares a Worktree of it goes on until that one is over."""
    hub.repository(name, {fixture.FIX_FILE: fixture.FIX_START, "README.md": f"# {name}\n", ".gitignore": ".cache/\n"}, ci=CI)
    directory = ROOT / "workspaces" / name
    directory.parent.mkdir(parents=True, exist_ok=True)
    hub.clone(name, directory)
    hub.git(directory, "config", "user.name", "Flow")
    hub.git(directory, "config", "user.email", "flow@example.invalid")
    project = api("/api/projects", accepted({"directory": str(directory)}))
    now = api(project_path(project, "commands"))
    assert now["commands"] == [], now
    saved = api(project_path(project, "commands"), {"version": now["version"], "commands": [
        {"id": "", "kind": "prepare", "name": "", "script": PREPARE.format(until=until), "minutes": 5},
        {"id": "", "kind": "check", "name": "시험", "script": CHECK, "minutes": 5}]}, method="PUT")
    return project, saved


def hooked(hub, name):
    """A Project of that kind with Git hooks, on a branch of its own."""
    project, _ = hosted(hub, name, until="true")
    directory = Path(project["workspaces"][0]["directory"])
    for hook, body in HOOKS.items():
        path = directory / ".git" / "hooks" / hook
        path.parent.mkdir(exist_ok=True)
        path.write_text(f"#!/bin/sh\n{body}")
        path.chmod(0o755)
    hub.git(directory, "switch", "-q", "-c", HOOK_BRANCH)
    return directory


def task_of(project, number):
    return api(project_path(project, f"tasks/{number}"))


def flow_of(ws):
    return api(workspace_path(ws, "flow"))


def run_check(ws, state, what):
    """Starts the check named 시험 and waits for its end, as the flow tells it."""
    (check,) = (c for c in flow_of(ws)["checks"] if c["name"] == "시험")
    started = api(workspace_path(ws, f"commands/{check['id']}/run"), {})

    def ended():
        (now,) = (c for c in flow_of(ws)["checks"] if c["name"] == "시험")
        return now if now["run"]["id"] == started["id"] and now["run"].get("ended") else None

    now = wait_until(ended, timeout=60, message=f"{what}: the check did not end")
    assert now["run"]["state"] == state and not now.get("stale"), (what, now)
    return api(f"/api/command-runs/{started['id']}")["output"]


def say(key, text):
    """A prompt and the end of its turn."""
    journey.turn(key, text)


def pull_of(ws, check, message, timeout=60):
    """The pull request as GitHub has it once the check holds."""
    last = []

    def asked():
        update = api(workspace_path(ws, "pull?fresh=1"))
        last[:] = [update]
        pull = update["pulls"][0].get("pull") if update["pulls"] else None
        return pull if pull and check(pull) else None

    try:
        return wait_until(asked, timeout=timeout, message="")
    except AssertionError:
        raise AssertionError(f"{message}: {last}") from None


def step_given(ctx, title, first="first"):
    """a. The task goes to a session in a Worktree of its own, once that is prepared."""
    project = ctx["project"]
    draft = {"title": title, "body": fixture.prompt("fix", first), "criteria": ["열 개까지 허용한다"], "status": "todo"}
    task = api(project_path(project, "tasks"), draft)
    home = project["workspaces"][0]
    given = api(project_path(project, f"tasks/{task['id']}/assign"), {
        "requestId": uuid.uuid4().hex, "provider": PROVIDER, "agent": "build", "model": MODEL, "variant": "",
        "workspace": home["id"], "worktree": {"branch": ""}, "text": ""})
    key = given["session"]
    (tree,) = (t for t in api(project_path(project, "worktrees")) if t.get("task", {}).get("id") == task["id"])
    ws, directory = tree["workspace"], Path(tree["directory"])
    flow = flow_of(ws)
    assert flow["prepare"]["state"] in ("waiting", "running"), flow.get("prepare")
    assert not journey.runs(key) and not (directory / READY).exists(), "the session did not wait for the Worktree"
    code, data = daemon_request(f"{journey.session_path(key)}/prompt", {"text": "이른 요청", "requestID": uuid.uuid4().hex})
    assert code == 409, (code, data)
    progress = api("/api/state")["progress"][key]
    assert progress["state"] == "waiting", progress
    (directory / GO).parent.mkdir()
    (directory / GO).touch()
    run = journey.wait_run_end(key, set(), timeout=120)
    assert run["status"] == "succeeded", run
    assert (directory / READY).exists() and flow_of(ws)["prepare"]["state"] == "passed"
    assert (directory / fixture.FIX_FILE).read_text() == fixture.FIXES[first]
    assert (Path(home["directory"]) / fixture.FIX_FILE).read_text() == fixture.FIX_START, "the task was worked on outside its Worktree"
    wait_until(lambda: task_of(project, task["id"])["status"] == "review", timeout=30, message="the task did not go to 확인 필요")
    print(f"given: '{title}' waited for its Worktree ({tree['branch']}) and was then worked on there", flush=True)
    return task, key, ws, directory, tree


def step_checked(key, ws, directory):
    """b. A failed check, the prompt about it, the fix, a passed one, and what a later change makes of it."""
    def about():
        (check,) = flow_of(ws)["checks"]
        return daemon_request(f"/api/command-runs/{check['run']['id']}/failure")

    assert WRONG in run_check(ws, "failed", "the first go")
    code, data = about()
    assert code == 200, (code, data)
    failure = json.loads(data)
    text = failure["text"]
    opened = text.index("<check-output-")
    name = text[opened + 1 : text.index(">", opened)]
    assert opened < text.index(WRONG) < text.index(f"</{name}>"), "the output is not inside its marks"
    assert failure["log"] and not failure.get("cut") and "grep -q" not in text, failure
    say(key, text)  # the check has printed what the model goes by
    flow = flow_of(ws)
    assert flow["checks"][0]["stale"] and flow["open"]["files"] == 1 and not flow.get("ahead"), flow
    assert RIGHT in run_check(ws, "passed", "the second go")
    code, data = about()
    assert code == 409, ("a prompt about a check that passed", code, data)
    (directory / "note.txt").write_text("later\n")
    assert flow_of(ws)["checks"][0]["stale"], "a change after the check left its result as it was"
    (directory / "note.txt").unlink()
    assert not flow_of(ws)["checks"][0].get("stale"), "the same files again are those the check ran on"
    print("checked: failed on the first go, its output went into a prompt, passed on the second, and is an old result as soon as a file changes", flush=True)


def step_pull(ctx, task, ws, title):
    """c. Commit, push and pull request in one go, and only one of them."""
    draft = {"title": title, "body": "열 개까지 허용합니다.", "base": "main", "draft": False, "commit": title}
    (view,) = api(workspace_path(ws, "pull"), draft)["pulls"]
    pull = view["pull"]
    flow = flow_of(ws)
    assert pull["state"] == "open" and pull["head"] == flow["head"] == flow["pushed"] and flow["open"].get("files", 0) == 0, (pull, flow)
    (again,) = api(workspace_path(ws, "pull"), {**draft, "commit": ""})["pulls"]
    assert again["pull"]["number"] == pull["number"], again
    links = [(link["kind"], link["target"]) for link in task_of(ctx["project"], task["id"])["links"]]
    assert pull["repository"] == repository_key(ctx["name"])
    assert ("pr", f"{repository_key(ctx['name'])}#{pull['number']}") in links, links
    print(f"pull request: #{pull['number']} has the commit, the task is tied to it, and a second one is not made", flush=True)
    return pull


def step_failed(key, ws, pull):
    """d. The failed check on GitHub, the prompt about it, and the push that makes it pass."""
    number = pull["number"]
    failed = pull_of(ws, lambda p: p.get("checks") == "failed", "the check on GitHub did not fail")
    (lint,) = (run for run in failed["runs"] if run["state"] == "failed")
    failure = api(workspace_path(ws, f"pull/failure?number={number}&job={lint['job']}"))
    text = failure["text"]
    assert failure["log"] and CI_SAYS in text, failure
    opened = text.index("<ci-log-")
    name = text[opened + 1 : text.index(">", opened)].split()[0]
    assert opened < text.index(CI_SAYS) < text.index(f"</{name}>"), "the log is not inside its marks"
    say(key, text + "\n\n" + fixture.prompt("fix", "third"))
    assert "debugger" not in run_check(ws, "passed", "the third go")
    draft = {"title": "x", "body": "", "base": "main", "draft": False, "commit": "fix: 남은 debugger 문 제거"}
    (view,) = api(workspace_path(ws, "pull"), draft)["pulls"]
    assert view["pull"]["number"] == number and view["pull"]["title"] == pull["title"], view
    passed = pull_of(ws, lambda p: p.get("checks") == "passed" and p.get("merge") == "ready", "the check on GitHub did not pass")
    assert passed["head"] != pull["head"], passed
    print(f"GitHub: the check of #{number} failed, its log went into a prompt as outside text, and passed after the next push", flush=True)
    return passed


def step_merged(ctx, task, ws, directory, tree, old, pull):
    """e. Merge what was looked at, complete the task, put the Worktree away."""
    project = ctx["project"]
    merge = {"number": pull["number"], "method": "squash", "deleteBranch": True}
    code, data = daemon_request(workspace_path(ws, "pull/merge"), {**merge, "head": old["head"]})
    assert code == 409, ("a merge of an older commit", code, data)
    (view,) = api(workspace_path(ws, "pull/merge"), {**merge, "head": pull["head"]})["pulls"]
    assert view["pull"]["state"] == "merged", view
    merged = ctx["hub"].git(ctx["hub"].bare(ctx["name"]), "show", f"main:{fixture.FIX_FILE}")
    assert merged.strip() == fixture.FIXES["third"].strip(), merged
    # A run counts as over for good a few seconds after its end.
    wait_until(lambda: task_of(project, task["id"])["status"] != "doing", message="the task did not follow the end of the run")
    now = task_of(project, task["id"])
    assert now["status"] == "review", ("only the user completes a task", now["status"])
    done = api(project_path(project, f"tasks/{task['id']}"), {"revision": now["revision"], "status": "done"}, method="PATCH")
    assert done["status"] == "done", done
    kinds = [entry["kind"] for entry in done["history"]]
    assert kinds.count("check") >= 3, kinds
    managed = workspace_path(tree["source"], f"managed-worktrees/{tree['id']}")
    review = api(f"{managed}/review")
    terminals = workspace_path(tree["source"], "terminals")
    terminal = api(terminals, {"cols": 80, "rows": 24})
    assert api(f"{managed}/reclaim", {"revision": review["revision"]})["status"] == "archived"
    (still,) = api(terminals)["items"]
    assert still["id"] == terminal["id"] and still["status"] == terminal["status"], still
    code, data = daemon_request(f"{terminals}/{terminal['id']}?epoch={terminal['epoch']}", method="DELETE")
    assert code == 204, data
    (row,) = (t for t in api(project_path(project, "worktrees")) if t["id"] == tree["id"])
    assert row["status"] == "archived" and not row.get("workspace"), row
    assert ws not in [w["id"] for p in api("/api/state")["projects"] for w in p["workspaces"]]
    print("merged: refused for an older commit, done for the one looked at; the task is completed by the user, the Worktree put away", flush=True)


def start(hub):
    subprocess.run([SCRIPTS / "dev", "start"], check=True, stdout=subprocess.DEVNULL, env={**os.environ, **hub.env(os.environ["PATH"])})
    journey.ready(PROVIDER, MODEL)


def step_cut_off(ctx):
    """f. A check the end of the Daemon cuts off."""
    project, home = ctx["project"], ctx["project"]["workspaces"][0]["id"]
    now = api(project_path(project, "commands"))
    now["commands"].append({"id": "", "kind": "check", "name": "긴 검사", "script": LONG_CHECK, "minutes": 5})
    saved = api(project_path(project, "commands"), {"version": now["version"], "commands": now["commands"]}, method="PUT")
    (command,) = (c for c in saved["commands"] if c["name"] == "긴 검사")
    run = api(workspace_path(home, f"commands/{command['id']}/run"), {})
    wait_until(lambda: "started" in api(f"/api/command-runs/{run['id']}")["output"], timeout=20, message="the long check did not start")
    subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
    start(ctx["hub"])
    after = api(f"/api/command-runs/{run['id']}")["run"]
    assert after["state"] == "interrupted" and after.get("ended"), after
    again = api(workspace_path(home, f"commands/{command['id']}/run"), {})
    assert again["id"] != run["id"], again
    wait_until(lambda: api(f"/api/command-runs/{again['id']}")["run"]["state"] == "running", timeout=20, message="the check did not run again")
    api(f"/api/command-runs/{again['id']}/stop", {})
    wait_until(lambda: api(f"/api/command-runs/{again['id']}")["run"]["state"] == "cancelled", timeout=20, message="the check did not stop")
    kept = [c for c in saved["commands"] if c["name"] != "긴 검사"]
    api(project_path(project, "commands"), {"version": saved["version"], "commands": kept}, method="PUT")
    print("cut off: a check that ran while the Daemon ended is told so, ran again and was stopped", flush=True)


def step_sparing(hub):
    """g. The steps above asked GitHub each time; the Daemon by itself has no reason to now."""
    before = len(hub.calls())
    time.sleep(10)
    after = len(hub.calls())
    assert after == before, hub.calls()[before:]
    print(f"GitHub: asked {before} times on the way, and not once more in 10 s after the merge", flush=True)


def for_browser(hooks):
    """What the browser half is told of the Projects with hooks."""
    return {"projects": {size: directory.name for size, directory in hooks.items()}, "looks": HOOK_LOOKS, "says": HOOK_SAYS}


def in_browser(hub, projects, lines, hooks, other):
    # The external registration here has no opt-in. Every pinned binary must
    # offer read-only review; an unpinned binary must keep it disabled.
    provider = journey.provider_row(PROVIDER)
    review = provider["version"] in journey.PINNED
    assert provider["capabilities"]["readOnlyGitReview"] is review
    live = {
        "review": review,
        "provider": PROVIDER, "model": MODEL, "file": fixture.FIX_FILE, "wrong": WRONG, "right": RIGHT, "says": CI_SAYS,
        "projects": {size: {"id": p["id"], "name": name, "repository": repository_key(name)} for size, (name, p) in projects.items()},
        "lines": lines,
        "other": {"name": other["name"], "file": str(Path(other["workspaces"][0]["directory"]) / "README.md")},
        "hooks": for_browser(hooks),
    }
    subprocess.run(["pnpm", "-C", "web", "exec", "playwright", "test", "tests/flow-live.pw.ts", "--output", str(ROOT / "playwright")],
                   cwd=REPO, env=dict(os.environ, EZ_CODE_TEST_FLOW="1", EZ_FLOW_LIVE=json.dumps(live)), check=True)
    for name in [*(name for name, _ in projects.values()), *lines.values()]:
        assert [pull["title"] for pull in hub.pulls(name) if pull.get("merged")], (name, hub.pulls(name))
    for name in lines.values():
        allowed(name, other)
    hooks_ran(hub, hooks)


def allowed(name, other):
    """What the user said on the way holds for that Project, one way, and for nothing else."""
    rows = {p["name"]: p for p in api("/api/state")["projects"]}
    given = {p: api(project_path(rows[p], "access")) for p in (name, other["name"])}
    assert [(a["target"], a["kind"]) for a in given[name]["access"]] == [(other["id"], "use")], given[name]
    assert rows[name].get("auto") and given[name]["unknown"], (rows[name], given[name])
    assert not rows[other["name"]].get("auto") and not given[other["name"]]["access"] and not given[other["name"]]["unknown"], given[other["name"]]


def hooks_ran(hub, hooks):
    for directory in hooks.values():
        ran = (directory / ".git" / "hook-log").read_text().split()
        assert ran == ["pre-push", "pre-commit", "pre-push"], (directory.name, ran)
        pushed = hub.git(hub.bare(directory.name), "show", f"{HOOK_BRANCH}:{fixture.FIX_FILE}")
        assert pushed.strip() == fixture.FIXES["third"].strip(), (directory.name, pushed)
        assert [pull["title"] for pull in hub.pulls(directory.name)] == ["feat: 열 개까지 허용"], hub.pulls(directory.name)
    print("hooks: left out of the first commit, asked about by the push, and run by everything after that", flush=True)


def main():
    if not ISOLATED:
        raise SystemExit("Run in a fresh isolated instance: EZ_CODE_INSTANCE_ROOT=$(mktemp -d)")
    assert not (ROOT / "providers.json").exists(), "the suite starts from a root without providers.json"
    if len(sys.argv) != 2:
        raise SystemExit("usage: flow-test.py <opencode binary>")
    binary = Path(sys.argv[1]).resolve(strict=True)
    os.umask(0o077)
    began = time.monotonic()
    hub, passed = GitHub(ROOT / "github").install(HOST), False
    with fixture.JourneyModel() as model:
        owned = ROOT / "owned"
        owned.mkdir(mode=0o700)
        (owned / "flow.json").write_text(json.dumps(journey.fixture_config(model, PROVIDER)))
        subprocess.run([SCRIPTS / "setup-dev-providers.py", "--external", PROVIDER, "--name", "OpenCode", "--executable", binary,
                        "--native-version", journey.binary_version(binary), "--protocol", "v2", "--config", owned / "flow.json", "--startup", "auto"],
                       cwd=REPO, check=True, stdout=subprocess.DEVNULL)
        try:
            start(hub)
            if HOST != "github.com":
                assert api("/api/github/hosts", {"host": HOST})["host"] == HOST
                assert api(f"/api/github/hosts/{HOST}/check", {})["ok"]
            project, _ = hosted(hub, "flow-api", until=TOLD)
            ctx = {"hub": hub, "name": "flow-api", "project": project}
            task, key, ws, directory, tree = step_given(ctx, "열 개까지 허용")
            step_checked(key, ws, directory)
            old = step_pull(ctx, task, ws, "feat: 열 개까지 허용")
            pull = step_failed(key, ws, old)
            step_merged(ctx, task, ws, directory, tree, old, pull)
            step_cut_off(ctx)
            step_sparing(hub)
            sizes = ("desktop", "mobile")
            lines = {size: f"line-{size}" for size in sizes}
            for name in lines.values():
                hosted(hub, name, until="sleep 8")  # the screen has to show that the message waits
            hooks = {size: hooked(hub, f"hooks-{size}") for size in sizes}
            in_browser(hub, {size: (f"flow-{size}", hosted(hub, f"flow-{size}")[0]) for size in sizes}, lines, hooks, project)
            passed = True
        finally:
            if not passed:
                if model.missing:
                    print(f"fixture: tools that were not offered: {sorted(set(map(str, model.missing)))}; offered: {model.offered}", flush=True)
                if (ROOT / "daemon.log").exists():
                    print("daemon.log (last lines):", *(line[:400] for line in (ROOT / "daemon.log").read_text(errors="replace").splitlines()[-25:]), sep="\n  ", flush=True)
            subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
    print(f"flow: passed in {time.monotonic() - began:.0f}s", flush=True)


if __name__ == "__main__":
    main()
