#!/usr/bin/env python3
"""A stand-in for GitHub on this machine: a `gh`, an `ssh` and the repositories
behind them.

A suite or a demo that works with pull requests must never reach the real
GitHub with the login of the person who runs it. An instance started with
GitHub.env() finds this `gh` first on its PATH, an empty folder as its GitHub
CLI configuration, a home of its own whose Git connects to github.com through
this `ssh` only, and no way out for any other HTTPS request.

The repositories are bare ones below the fixture's folder. "CI" is a list of
checks per repository: each runs for some seconds after a push, and fails while
a file of the pushed commit holds a given text. So a fix that is pushed makes it
pass, as it does on GitHub.
"""

import contextlib
import fcntl
import json
import os
import re
import subprocess
import sys
import time
import zlib
from pathlib import Path
from urllib.parse import parse_qsl, unquote, urlsplit

OWNER = "ez-code-fixture"
ME = "fixture-user"
GIT = "/usr/bin/git"


def iso(at):
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(at)) if at else None


class Answer(Exception):
    """What GitHub answers to a request it refuses."""

    def __init__(self, status, message, errors=()):
        super().__init__(message)
        self.status, self.body = status, {"message": message, **({"errors": list(errors)} if errors else {}), "status": str(status)}


class GitHub:
    def __init__(self, root):
        self.root = Path(root).resolve()
        self.host = (self.root / "host").read_text() if (self.root / "host").exists() else "github.com"

    # -------------------------------------------------------------- set-up

    def install(self, host="github.com"):
        """Makes the folder with the two programs and an empty state."""
        for folder in ("bin", "repos", "gh-config", "home"):
            (self.root / folder).mkdir(parents=True, exist_ok=True)
        if not re.fullmatch(r"[a-z0-9.-]+", host):
            raise ValueError("Expected a GitHub domain")
        self.host = host
        (self.root / "host").write_text(host)
        for name in ("gh", "ssh"):
            program = self.root / "bin" / name
            program.write_text(f'#!/bin/sh\nexec /usr/bin/python3 -I "{Path(__file__).resolve()}" {name} "{self.root}" "$@"\n')
            program.chmod(0o755)
        if not (self.root / "state.json").exists():
            self._save({"repositories": {}, "signedOut": False, "calls": []})
        (self.root / "home/.gitconfig").write_text(
            "[user]\n\tname = Fixture User\n\temail = fixture@example.invalid\n[init]\n\tdefaultBranch = main\n"
            f"[core]\n\tsshCommand = {self.root}/bin/ssh\n"
            f'[url "git@{self.host}:"]\n\tinsteadOf = https://{self.host}/\n\tinsteadOf = ssh://git@{self.host}/\n')
        return self

    def env(self, path):
        """What the environment of an instance needs on top of its own."""
        return {
            "PATH": f"{self.root}/bin{os.pathsep}{path}",
            "HOME": str(self.root / "home"),
            "GH_CONFIG_DIR": str(self.root / "gh-config"),
            # Nothing listens there: a request that goes around `gh` fails.
            "HTTPS_PROXY": "http://127.0.0.1:9", "NO_PROXY": "127.0.0.1,localhost,::1",
        }

    def repository(self, name, files, ci=(), **settings):
        """Makes a repository with one commit and returns its origin."""
        bare, seed = self.bare(name), self.root / "seed" / name
        bare.parent.mkdir(parents=True, exist_ok=True)
        self.git(self.root, "init", "-q", "--bare", "-b", "main", str(bare))
        self.git(bare, "config", "gc.auto", "0")
        seed.mkdir(parents=True)
        self.git(seed, "init", "-q", "-b", "main")
        for path, text in files.items():
            (seed / path).parent.mkdir(parents=True, exist_ok=True)
            (seed / path).write_text(text)
        self.git(seed, "add", "-A")
        self.git(seed, "commit", "-q", "-m", "chore: start")
        self.git(seed, "push", "-q", str(bare), "main")
        with self.changing() as state:
            state["repositories"][f"{OWNER}/{name}"] = {
                "default": "main", "permission": "WRITE", "methods": ["squash", "merge", "rebase"], "deleteBranchOnMerge": False,
                **settings, "ci": list(ci), "items": [], "pushed": {}}
        return f"git@{self.host}:{OWNER}/{name}.git"

    def clone(self, name, directory):
        """A checkout whose origin is the GitHub address of the repository."""
        self.git(self.root, "clone", "-q", str(self.bare(name)), str(directory))
        self.git(directory, "remote", "set-url", "origin", f"git@{self.host}:{OWNER}/{name}.git")

    def issue(self, name, title, body, author="reporter", comments=()):
        with self.changing() as state:
            return self._add(state["repositories"][f"{OWNER}/{name}"], {
                "kind": "issue", "title": title, "body": body, "author": author,
                "comments": [{"author": who, "body": text} for who, text in comments]})

    def fork_pull(self, name, branch, title, author="stranger"):
        """An open pull request from a fork whose branch has the same name."""
        with self.changing() as state:
            head = self.oid(name, "refs/heads/main")
            return self._add(state["repositories"][f"{OWNER}/{name}"], {
                "kind": "pull", "title": title, "body": "", "author": author, "head": branch, "base": "main", "draft": False,
                "fork": f"{author}/{name}", "sha": head, "comments": []})

    # ------------------------------------------------------------- reading

    def state(self):
        return json.loads((self.root / "state.json").read_text())

    def calls(self):
        """Every request `gh` was asked to make, the oldest first."""
        return self.state()["calls"]

    def pulls(self, name):
        return [item for item in self.state()["repositories"][f"{OWNER}/{name}"]["items"] if item["kind"] == "pull"]

    def bare(self, name):
        return self.root / "repos" / OWNER / f"{name}.git"

    @contextlib.contextmanager
    def changing(self):
        with open(self.root / "state.lock", "w") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            state = self.state()
            yield state
            self._save(state)

    def _save(self, state):
        temp = self.root / f"state.{os.getpid()}.tmp"
        temp.write_text(json.dumps(state, indent=1))
        temp.replace(self.root / "state.json")

    @staticmethod
    def _add(repo, item):
        now = time.time()
        item.update(number=len(repo["items"]) + 1, state="open", created=now, updated=now, closed=None, merged=None, commit=None)
        repo["items"].append(item)
        return item["number"]

    def git(self, directory, *args, text=None):
        # Folders only: an address of the real GitHub must fail here.
        env = {"PATH": "/usr/bin:/bin", "LANG": "C.UTF-8", "HOME": str(self.root / "home"), "GIT_CONFIG_NOSYSTEM": "1", "GIT_ALLOW_PROTOCOL": "file",
               "GIT_CONFIG_GLOBAL": os.devnull, "GIT_AUTHOR_NAME": "Fixture User", "GIT_AUTHOR_EMAIL": "fixture@example.invalid",
               "GIT_COMMITTER_NAME": "Fixture User", "GIT_COMMITTER_EMAIL": "fixture@example.invalid"}
        done = subprocess.run([GIT, *args], cwd=directory, env=env, input=text, capture_output=True, text=True)
        if done.returncode:
            raise RuntimeError(f"git {' '.join(args)}: {done.stderr.strip()}")
        return done.stdout.rstrip("\n")

    def oid(self, name, ref):
        try:
            return self.git(self.bare(name), "rev-parse", "--verify", "-q", f"{ref}^{{commit}}")
        except RuntimeError:
            return None

    # ------------------------------------------------------ what GitHub knows

    def refresh(self, name, repo):
        """Follows the branches of open pull requests, as GitHub does on a push."""
        for item in repo["items"]:
            if item["kind"] != "pull" or item["state"] != "open" or item.get("fork"):
                continue
            head = self.oid(name, f"refs/heads/{item['head']}")
            if head and head != item.get("sha"):
                item["sha"], item["updated"] = head, time.time()

    def checks(self, name, repo, sha):
        """The checks of a commit, as they stand now."""
        # The push itself is told by the `ssh` below.
        since = repo["pushed"].setdefault(sha, time.time())
        out = []
        for check in repo["ci"]:
            passed = time.time() - since
            started, ended = since + check.get("queue", 0.5), since + check.get("seconds", 3)
            row = {"name": check["name"], "workflow": check.get("workflow", "CI"), "status": "QUEUED", "conclusion": None,
                   "id": zlib.crc32(f"{sha} {check['name']}".encode()) + 10_000_000_000, "started": None, "ended": None,
                   "context": check.get("context", False), "url": check.get("url")}
            if passed >= check.get("queue", 0.5):
                row.update(status="IN_PROGRESS", started=started)
            if passed >= check.get("seconds", 3):
                row.update(status="COMPLETED", ended=ended, conclusion="FAILURE" if self.fails(name, check, sha) else "SUCCESS")
            out.append(row)
        return out

    def fails(self, name, check, sha):
        if "path" not in check:
            return check.get("fails") is True
        try:
            return check["fails"] in self.git(self.bare(name), "show", f"{sha}:{check['path']}")
        except RuntimeError:
            return True

    def mergeable(self, name, item):
        base = self.oid(name, f"refs/heads/{item['base']}")
        if not base or not item.get("sha"):
            return "UNKNOWN"
        try:
            self.git(self.bare(name), "merge-tree", "--write-tree", base, item["sha"])
            return "MERGEABLE"
        except RuntimeError:
            return "CONFLICTING"

    # -------------------------------------------------------------- GraphQL

    def pull_node(self, name, repo, item):
        rows = self.checks(name, repo, item["sha"])
        nodes = [{"__typename": "StatusContext", "context": r["name"], "targetUrl": r["url"], "description": "", "createdAt": iso(r["started"]),
                  "state": {None: "PENDING", "SUCCESS": "SUCCESS", "FAILURE": "FAILURE"}[r["conclusion"]]} if r["context"] else
                 {"__typename": "CheckRun", "databaseId": r["id"], "name": r["name"], "status": r["status"], "conclusion": r["conclusion"],
                  "detailsUrl": f"https://{self.host}/{OWNER}/{name}/actions/runs/1/job/{r['id']}", "startedAt": iso(r["started"]),
                  "completedAt": iso(r["ended"]), "title": None, "summary": None,
                  "checkSuite": {"app": {"slug": "github-actions"}, "workflowRun": {"databaseId": 1, "workflow": {"name": r["workflow"]}}}}
                 for r in rows]
        done = [r["conclusion"] for r in rows]
        rollup = "FAILURE" if "FAILURE" in done else "PENDING" if None in done else "SUCCESS"
        can = self.mergeable(name, item) if item["state"] == "open" else "UNKNOWN"
        status = ("UNKNOWN" if can == "UNKNOWN" else "DRAFT" if item["draft"] else "DIRTY" if can == "CONFLICTING" else
                  "CLEAN" if rollup == "SUCCESS" or not rows else "UNSTABLE")
        return {
            "id": f"PR_{name}_{item['number']}", "number": item["number"], "title": item["title"], "body": item["body"],
            "url": f"https://{self.host}/{OWNER}/{name}/pull/{item['number']}",
            "state": "MERGED" if item["merged"] else item["state"].upper(), "isDraft": item["draft"],
            "createdAt": iso(item["created"]), "updatedAt": iso(item["updated"]), "mergedAt": iso(item["merged"]), "closedAt": iso(item["closed"]),
            "headRefName": item["head"], "headRefOid": item["sha"], "baseRefName": item["base"],
            "isCrossRepository": bool(item.get("fork")), "mergeable": can, "mergeStateStatus": status, "reviewDecision": item.get("review"),
            "mergeCommit": {"oid": item["commit"]} if item["commit"] else None, "autoMergeRequest": None,
            "author": {"login": item["author"]},
            "commits": {"totalCount": 1, "nodes": [{"commit": {"oid": item["sha"], "statusCheckRollup": {
                "state": rollup, "contexts": {"totalCount": len(nodes), "nodes": nodes}} if nodes else None}}]},
        }

    def graphql(self, state, body):
        query, values = body["query"], body.get("variables") or {}
        if "markPullRequestReadyForReview" in query:
            for full, repo in state["repositories"].items():
                for item in repo["items"]:
                    if f"PR_{full.partition('/')[2]}_{item['number']}" == values.get("id"):
                        item["draft"], item["updated"] = False, time.time()
                        return {"data": {"markPullRequestReadyForReview": {"pullRequest": {"isDraft": False}}}}
            return {"data": None, "errors": [{"type": "NOT_FOUND", "message": "Could not resolve to a node with the global id"}]}
        full = f"{values['owner']}/{values['name']}"
        repo = state["repositories"].get(full)
        limit = {"cost": 1, "remaining": 4900, "resetAt": iso(time.time() + 3000)}
        if not repo:
            return {"data": {"rateLimit": limit, "repository": None},
                    "errors": [{"type": "NOT_FOUND", "path": ["repository"], "message": f"Could not resolve to a Repository with the name '{full}'."}]}
        name = values["name"]
        self.refresh(name, repo)
        node = {"nameWithOwner": full, "viewerPermission": repo["permission"], "defaultBranchRef": {"name": repo["default"]},
                "mergeCommitAllowed": "merge" in repo["methods"], "squashMergeAllowed": "squash" in repo["methods"],
                "rebaseMergeAllowed": "rebase" in repo["methods"], "deleteBranchOnMerge": repo["deleteBranchOnMerge"],
                "squashMergeCommitTitle": "COMMIT_OR_PR_TITLE", "squashMergeCommitMessage": "COMMIT_MESSAGES"}
        for alias, variable in re.findall(r"(\w+): pullRequests\(headRefName: \$(\w+)", query):
            found = [i for i in repo["items"] if i["kind"] == "pull" and i["head"] == values[variable]]
            node[alias] = {"nodes": [self.pull_node(name, repo, i) for i in sorted(found, key=lambda i: -i["number"])[:5]]}
        return {"data": {"rateLimit": limit, "repository": node}}

    # ----------------------------------------------------------------- REST

    def record(self, name, item, detail=False):
        segment = "pull" if item["kind"] == "pull" else "issues"
        out = {"number": item["number"], "title": item["title"], "state": "closed" if item["merged"] else item["state"], "body": item["body"],
               "user": {"login": item["author"]}, "created_at": iso(item["created"]), "updated_at": iso(item["updated"]),
               "html_url": f"https://{self.host}/{OWNER}/{name}/{segment}/{item['number']}"}
        if item["kind"] == "pull":
            out["head"] = {"sha": item["sha"], "ref": item["head"]}
            out["base"] = {"ref": item["base"]}
            out["draft"], out["merged"] = item["draft"], bool(item["merged"])
            out["pull_request"] = {} if not detail else out.get("pull_request", {})
        return out

    def rest(self, state, method, path, query, body):
        match = re.fullmatch(r"/repos/([^/]+/([^/]+))(/.*)?", path)
        repo = state["repositories"].get(match.group(1)) if match else None
        if not repo:
            raise Answer(404, "Not Found")
        name, rest = match.group(2), match.group(3) or ""
        self.refresh(name, repo)
        if method == "GET" and (found := re.fullmatch(r"/(issues|pulls)", rest)):
            kind, wanted = found.group(1), query.get("state", "open")
            rows = [i for i in repo["items"] if (kind == "issues" or i["kind"] == "pull") and (wanted == "all" or i["state"] == wanted)]
            rows.sort(key=lambda i: -i["updated"])
            page, size = int(query.get("page", 1)), int(query.get("per_page", 30))
            return 200, [self.record(name, i) for i in rows[(page - 1) * size:page * size]]
        if found := re.fullmatch(r"/(issues|pulls)/(\d+)", rest):
            item = self.item(repo, int(found.group(2)), found.group(1) == "pulls")
            if method == "GET":
                record = self.record(name, item)
                if found.group(1) == "pulls":
                    record.pop("pull_request", None)
                return 200, record
        if method == "GET" and (found := re.fullmatch(r"/issues/(\d+)/comments", rest)):
            item = self.item(repo, int(found.group(1)))
            return 200, [{"user": {"login": c["author"]}, "body": c["body"], "created_at": iso(item["created"])} for c in item["comments"]]
        if method == "GET" and (found := re.fullmatch(r"/commits/([0-9a-f]{40})/check-runs", rest)):
            rows = self.checks(name, repo, found.group(1))
            return 200, {"total_count": len(rows), "check_runs": [
                {"id": r["id"], "name": r["name"], "status": r["status"].lower(), "conclusion": r["conclusion"] and r["conclusion"].lower()} for r in rows]}
        if method == "GET" and (found := re.fullmatch(r"/actions/jobs/(\d+)/logs", rest)):
            return 200, self.log(name, repo, int(found.group(1)))
        if method == "POST" and rest == "/pulls":
            return 201, self.record(name, self.open_pull(name, repo, body))
        if method == "PUT" and (found := re.fullmatch(r"/pulls/(\d+)/merge", rest)):
            return 200, self.merge(name, repo, self.item(repo, int(found.group(1)), True), body)
        if method == "DELETE" and (found := re.fullmatch(r"/git/refs/heads/(.+)", rest)):
            branch = unquote(found.group(1))
            if not self.oid(name, f"refs/heads/{branch}"):
                raise Answer(422, "Reference does not exist")
            self.git(self.bare(name), "update-ref", "-d", f"refs/heads/{branch}")
            return 204, None
        raise Answer(404, "Not Found")

    @staticmethod
    def item(repo, number, pull=False):
        for item in repo["items"]:
            if item["number"] == number and (not pull or item["kind"] == "pull"):
                return item
        raise Answer(404, "Not Found")

    def open_pull(self, name, repo, body):
        branch, base = body["head"].rpartition(":")[2], body["base"]
        head, onto = self.oid(name, f"refs/heads/{branch}"), self.oid(name, f"refs/heads/{base}")

        def refused(**error):
            return Answer(422, "Validation Failed", [{"resource": "PullRequest", **error}])
        if not head:
            raise refused(field="head", code="invalid")
        if not onto:
            raise refused(field="base", code="invalid")
        if any(i["kind"] == "pull" and i["state"] == "open" and i["head"] == branch and i["base"] == base and not i.get("fork") for i in repo["items"]):
            raise refused(code="custom", message=f"A pull request already exists for {OWNER}:{branch}.")
        if self.git(self.bare(name), "rev-list", "--count", f"{onto}..{head}") == "0":
            raise refused(code="custom", message=f"No commits between {base} and {branch}")
        number = self._add(repo, {"kind": "pull", "title": body["title"], "body": body.get("body") or "", "author": ME, "head": branch,
                                  "base": base, "draft": bool(body.get("draft")), "sha": head, "comments": []})
        return self.item(repo, number)

    def merge(self, name, repo, item, body):
        method, bare = body.get("merge_method", "merge"), self.bare(name)
        if item["state"] != "open" or item["draft"]:
            raise Answer(405, "Pull Request is not mergeable")
        if method not in repo["methods"]:
            raise Answer(405, {"squash": "Squash merges", "merge": "Merge commits", "rebase": "Rebase merges"}[method] + " are not allowed on this repository.")
        if body.get("sha") and body["sha"] != item["sha"]:
            raise Answer(409, "Head branch was modified. Review and try the merge again.")
        if self.mergeable(name, item) != "MERGEABLE":
            raise Answer(405, "Pull Request is not mergeable")
        base = self.oid(name, f"refs/heads/{item['base']}")
        title = body.get("commit_title") or f"{item['title']} (#{item['number']})"
        message = title + ("\n\n" + body["commit_message"] if body.get("commit_message") else "")
        if method == "rebase":
            commit = base
            for step in self.git(bare, "rev-list", "--reverse", f"{base}..{item['sha']}").split():
                tree = self.git(bare, "merge-tree", "--write-tree", f"--merge-base={step}^", commit, step).split("\n")[0]
                commit = self.git(bare, "commit-tree", tree, "-p", commit, "-F", "-", text=self.git(bare, "log", "-1", "--format=%B", step))
        else:
            tree = self.git(bare, "merge-tree", "--write-tree", base, item["sha"]).split("\n")[0]
            parents = ["-p", base] + (["-p", item["sha"]] if method == "merge" else [])
            commit = self.git(bare, "commit-tree", tree, *parents, "-F", "-", text=message)
        self.git(bare, "update-ref", f"refs/heads/{item['base']}", commit, base)
        if repo["deleteBranchOnMerge"]:
            self.git(bare, "update-ref", "-d", f"refs/heads/{item['head']}")
        now = time.time()
        item.update(state="closed", merged=now, closed=now, updated=now, commit=commit)
        return {"sha": commit, "merged": True, "message": "Pull Request successfully merged"}

    def log(self, name, repo, job):
        for sha in repo["pushed"]:
            for check, row in zip(repo["ci"], self.checks(name, repo, sha), strict=True):
                if row["id"] == job:
                    if row["status"] != "COMPLETED":
                        raise Answer(404, "Not Found")
                    return self.log_text(check, row)
        raise Answer(404, "Not Found")

    @staticmethod
    def log_text(check, row):
        """A job's log in the form of GitHub Actions: the failed step is not the last thing in it."""
        lines = ["Current runner version: '2.330.0'", "##[group]Runner Image", "Image: ubuntu-24.04", "##[endgroup]",
                 "##[group]Run actions/checkout@v5", "with:", "  repository: " + OWNER, "##[endgroup]", "Syncing repository",
                 f"##[group]Run {check.get('run', 'npm test')}", f"\x1b[36;1m{check.get('run', 'npm test')}\x1b[0m",
                 "shell: /usr/bin/bash -e {0}", "##[endgroup]", *check.get("log", ["ok"])]
        if row["conclusion"] == "FAILURE":
            lines += [*check.get("failure", ["1 failed"]), "##[error]Process completed with exit code 1."]
        lines += ["Post job cleanup.", "[command]/usr/bin/git version", "git version 2.52.0", "Cleaning up orphan processes"]
        return "\ufeff" + "".join(f"{iso(row['started'])[:-1]}.{n % 10_000_000:07d}Z {line}\n" for n, line in enumerate(lines))


# ------------------------------------------------------------------- programs


def gh(github, args):
    """The parts of the GitHub CLI that ez-code uses, on one known server."""
    if github.host != "github.com" and os.environ.get("GH_HOST") != github.host:
        raise SystemExit("gh: wrong GH_HOST")
    if args[:2] in (["repo", "list"], ["search", "repos"]):
        state = github.state()
        if state["signedOut"]:
            return 4
        search = args[0] == "search"
        query = args[-1].lower() if search else ""
        print(json.dumps([{"fullName" if search else "nameWithOwner": name, "isPrivate": True}
                          for name in state["repositories"] if query in name.lower()][:30]))
        return 0
    if not args or args[0] != "api":
        print(f"the stand-in for gh has no {' '.join(args[:2])}", file=sys.stderr)
        return 1
    method, include, fields, source, target = None, False, {}, None, None
    rest = iter(args[1:])
    for arg in rest:
        if arg in ("--method", "-X"):
            method = next(rest)
        elif arg in ("--hostname", "-H", "--header"):
            value = next(rest)
            if arg == "--hostname" and value != github.host:
                raise SystemExit("gh: another host was named")
        elif arg == "--silent" and args[-1] == "user":
            continue
        elif arg in ("-i", "--include"):
            include = True
        elif arg in ("-f", "-F", "--raw-field", "--field"):
            key, _, value = next(rest).partition("=")
            fields[key] = value
        elif arg == "--input":
            source = next(rest)
        elif arg.startswith("-"):
            raise SystemExit(f"unknown flag: {arg}")
        else:
            target = arg
    body = json.loads(sys.stdin.read() if source == "-" else Path(source).read_text()) if source else fields
    method = method or ("POST" if source or fields else "GET")
    url = urlsplit("/" + target.lstrip("/"))
    with github.changing() as state:
        state["calls"].append({"at": time.time(), "method": method, "path": url.path,
                               "branches": [v for k, v in (body.get("variables") or {}).items() if re.fullmatch(r"b\d+", k)] if url.path == "/graphql" else []})
        if state["signedOut"]:
            print("To get started with GitHub CLI, please run:  gh auth login", file=sys.stderr)
            return 4
        try:
            if url.path == "/user" and "--silent" in args:
                return 0
            if url.path == "/graphql":
                status, answer = 200, github.graphql(state, body)
            else:
                status, answer = github.rest(state, method, url.path, dict(parse_qsl(url.query)), body)
        except Answer as refused:
            status, answer = refused.status, refused.body
    if include:
        sys.stdout.write(f"HTTP/2.0 {status} {'OK' if status < 300 else 'Refused'}\nContent-Type: application/json; charset=utf-8\r\nX-Ratelimit-Remaining: 4900\r\n\r\n")
    if answer is not None:
        sys.stdout.write(answer if isinstance(answer, str) else json.dumps(answer, ensure_ascii=False))
    if status >= 300 or isinstance(answer, dict) and answer.get("errors"):
        print(f"gh: {answer.get('message') or answer['errors'][0]['message']} (HTTP {status})", file=sys.stderr)
        return 1
    return 0


def ssh(github, args):
    """The remote side of `git fetch` and `git push`, on the bare repositories."""
    if args[:1] == ["-G"]:
        return 1  # Git then passes the host and the command, and nothing else.
    match = re.fullmatch(r"git-(upload|receive)-pack '/?([\w.-]+/([\w.-]+?))(?:\.git)?'", args[-1])
    if f"git@{github.host}" not in args or not match or match.group(2) not in github.state()["repositories"]:
        print("ERROR: Repository not found.", file=sys.stderr)
        return 128
    name = match.group(3)
    env = {"PATH": "/usr/bin:/bin", "LANG": "C.UTF-8", "HOME": str(github.root / "home"), "GIT_CONFIG_GLOBAL": os.devnull}
    code = subprocess.run([GIT, f"{match.group(1)}-pack", str(github.bare(name))], env=env).returncode
    if match.group(1) == "receive":
        with github.changing() as state:
            pushed = state["repositories"][match.group(2)]["pushed"]
            for oid in github.git(github.bare(name), "for-each-ref", "--format=%(objectname)", "refs/heads").split():
                pushed.setdefault(oid, time.time())
    return code


if __name__ == "__main__":
    program, root = sys.argv[1:3]
    sys.exit({"gh": gh, "ssh": ssh}[program](GitHub(root), sys.argv[3:]))
