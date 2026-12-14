#!/usr/bin/env python3
"""Drive the read-only A2A endpoint of a private instance with the official A2A Python SDK.

The SDK is a2a-sdk 1.4.1 with every package it needs pinned by version and
hash (a2a-sdk-requirements.txt). It is installed into a virtual environment
in the instance root (or the one EZ_CODE_TEST_A2A_SDK names, checked against
the same pins), and this script then runs again inside it. Through the SDK's
own card resolver, client factory, bearer auth interceptor and typed
requests, on both pinned Native binaries:

- the Agent Card resolves only with the Project's token, and the factory
  picks its JSON-RPC interface;
- ListTasks and GetTask read each session as a task, and a new title leaves
  the time the task entered its state;
- a run held by the test model is followed by polling: TASK_STATE_WORKING,
  then TASK_STATE_COMPLETED, each stamped when it began, which
  statusTimestampAfter compares; CancelTask is refused and the run goes on;
- a generated form the session waits on reads TASK_STATE_INPUT_REQUIRED until
  it is answered in the app;
- SendMessage and a push config answer the SDK's typed errors and reach no
  session; the SDK neither streams nor resubscribes, as the card says the
  endpoint does not stream, and the extended card is the public one;
- after a new title and a Daemon restart, each task still reads the time it
  entered its state.
"""

import asyncio
import importlib.metadata
import importlib.util
import json
import os
import re
import subprocess
import sys
import time
from pathlib import Path
from urllib.parse import quote

SCRIPTS = Path(__file__).resolve().parent
# Inside the SDK's environment this runs with -I; the harness modules are ours.
sys.path.insert(0, str(SCRIPTS))
from instance import ISOLATED, ROOT, wait_until  # noqa: E402
from instance import daemon_json as api  # noqa: E402

REQUIREMENTS = SCRIPTS / "a2a-sdk-requirements.txt"
# The test model calls ez_surface with the JSON after the marker: a form in
# the session, which the session then waits on.
FORM = "[ez-code fixture: surface] " + json.dumps(
    {
        "kind": "form",
        "title": "Fixture input",
        "fields": [{"id": "answer", "label": "Answer"}],
        "fallback": "Answer the fixture form in the local app.",
    }
)
INSIDE = "EZ_CODE_A2A_SDK_INSIDE"

spec = importlib.util.spec_from_file_location("a2a_test", SCRIPTS / "a2a-test.py")
a2a_test = importlib.util.module_from_spec(spec)
spec.loader.exec_module(a2a_test)


def canonical(name):
    return re.sub(r"[-_.]+", "-", name).lower()


def pins():
    """The version the requirements pin for each package."""
    found = {}
    for line in REQUIREMENTS.read_text().splitlines():
        if match := re.match(r"([A-Za-z0-9._-]+)==([^\s;\\]+)", line):
            found[canonical(match.group(1))] = match.group(2)
    return found


def environment():
    """The SDK's virtual environment, made in the instance root unless one is named."""
    named = os.environ.get("EZ_CODE_TEST_A2A_SDK")
    if named:
        return Path(named)
    venv = ROOT / "a2a-sdk"
    if not venv.exists():
        subprocess.run([sys.executable, "-m", "venv", str(venv)], check=True, timeout=120)
        quiet = {**os.environ, "PIP_CONFIG_FILE": os.devnull, "PIP_NO_INPUT": "1", "PIP_DISABLE_PIP_VERSION_CHECK": "1"}
        started = time.monotonic()
        subprocess.run(
            [str(venv / "bin" / "python"), "-I", "-m", "pip", "install", "--quiet", "--no-cache-dir",
             "--require-hashes", "--only-binary=:all:", "-r", str(REQUIREMENTS)],
            check=True, env=quiet, timeout=600,
        )  # fmt: skip
        print(f"a2a-sdk: installed the pinned packages in {time.monotonic() - started:.0f}s", flush=True)
    return venv


def check_installed():
    """Every pinned package present in this environment is the pinned version."""
    wanted = pins()
    present = {}
    for dist in importlib.metadata.distributions():
        name = canonical(dist.metadata["Name"])
        if name in wanted:
            present[name] = dist.version
    wrong = {name: (version, wanted[name]) for name, version in present.items() if version != wanted[name]}
    assert not wrong, f"installed versions differ from the pins: {wrong}"
    assert present.get("a2a-sdk") == "1.4.1", present
    return present


def manage(key, action, **extra):
    state = api("/api/state")
    row = next(s for s in state["sessions"] if s["key"] == key)
    epoch = next(p for p in state["providers"] if p["id"] == row["provider"])["epoch"]
    body = {"action": action, "project": row["project"], "workspace": row["workspace"], "epoch": epoch, "generation": state["epoch"], **extra}
    return api(a2a_test.session_url(key) + "/manage", body)


def user_messages(key):
    return sum(1 for m in api(a2a_test.session_url(key))["messages"] if m["role"] == "user")


def runs(key):
    return sum(1 for item in api(a2a_test.session_url(key) + "/execution")["items"] if item["kind"] == "run")


async def poll(check, *, timeout, message):
    deadline = time.monotonic() + timeout
    while True:
        if found := await check():
            return found
        if time.monotonic() > deadline:
            raise AssertionError(message)
        await asyncio.sleep(0.25)


async def main():
    import httpx
    from a2a.client import A2ACardResolver, AgentCardResolutionError, AuthInterceptor, ClientCallContext, ClientConfig, ClientFactory
    from a2a.client import InMemoryContextCredentialStore
    from a2a.types.a2a_pb2 import (
        CancelTaskRequest, GetExtendedAgentCardRequest, GetTaskRequest, ListTasksRequest, Message, Part, Role,
        SendMessageRequest, SubscribeToTaskRequest, TaskPushNotificationConfig, TaskState,
    )  # fmt: skip
    from a2a.utils.errors import PushNotificationNotSupportedError, UnsupportedOperationError
    from google.protobuf.timestamp_pb2 import Timestamp

    began = time.monotonic()
    installed = check_installed()
    print(f"a2a-sdk {installed['a2a-sdk']} with httpx {installed['httpx']}, protobuf {installed['protobuf']} on Python {sys.version.split()[0]}", flush=True)
    providers = wait_until(a2a_test.providers_ready, timeout=80, message="Both pinned Providers must be ready")
    project = a2a_test.register("a2a-sdk")
    keys = {p["version"]: a2a_test.create(p, project, "A2A SDK · " + p["version"]) for p in providers}
    enabled = a2a_test.enable(project["id"])
    token, endpoint = enabled["token"], enabled["endpoint"]

    credentials = InMemoryContextCredentialStore()
    await credentials.set_credentials("harness", "bearer", token)
    context = ClientCallContext(state={"sessionId": "harness"})
    state_name = TaskState.Name

    async with httpx.AsyncClient(timeout=20) as http:
        try:
            await A2ACardResolver(http, endpoint).get_agent_card()
            raise AssertionError("the card resolved without the token")
        except AgentCardResolutionError as refused:
            assert refused.status_code == 401, refused
        card = await A2ACardResolver(http, endpoint).get_agent_card(http_kwargs={"headers": {"Authorization": "Bearer " + token}})
        assert card.name == "ez-code · " + project["name"], card.name
        assert [(i.url, i.protocol_binding, i.protocol_version) for i in card.supported_interfaces] == [(endpoint, "JSONRPC", "1.0")], card
        assert not card.capabilities.streaming and not card.capabilities.push_notifications and not card.capabilities.extended_agent_card, card
        assert card.security_schemes["bearer"].http_auth_security_scheme.scheme == "Bearer", card.security_schemes
        # The token goes only where the card's security requirement asks for it.
        client = ClientFactory(ClientConfig(httpx_client=http)).create(card, interceptors=[AuthInterceptor(credentials)])
        print(f"card: resolved with the token only (401 without), JSON-RPC interface {endpoint}, streaming off", flush=True)

        async def task(key):
            return await client.get_task(GetTaskRequest(id=key), context=context)

        async def listed(**params):
            return (await client.list_tasks(ListTasksRequest(**params), context=context)).tasks

        def since(found):
            assert found.status.HasField("timestamp"), found
            return found.status.timestamp.ToMilliseconds()

        tasks = await listed()
        assert sorted(t.id for t in tasks) == sorted(keys.values()), tasks
        versions = {key: version for version, key in keys.items()}
        for found in tasks:
            assert found.context_id == found.id and state_name(found.status.state) == "TASK_STATE_COMPLETED", found
            assert dict(found.metadata) == {"title": "A2A SDK · " + versions[found.id], "provider": found.id.split("~", 1)[0]}, found
        first = {key: since(await task(key)) for key in keys.values()}

        # A new title is no change of the task's state.
        for version, key in keys.items():
            manage(key, "rename", title="A2A SDK renamed · " + version)
        for version, key in keys.items():
            renamed = await poll(
                lambda key=key, version=version: _titled(task, key, "A2A SDK renamed · " + version),
                timeout=30,
                message=f"{version}: the new title did not reach the task",
            )
            assert state_name(renamed.status.state) == "TASK_STATE_COMPLETED" and since(renamed) == first[key], (renamed, first[key])
        print("title: a rename showed in the tasks' metadata and left their status times", flush=True)

        # A held run, followed by polling; CancelTask is refused and the run goes on.
        before = {key: user_messages(key) for key in keys.values()}
        sent = int(time.time() * 1000)
        api("/ipc/test-model/hold", method="POST")
        try:
            for key in keys.values():
                api(a2a_test.session_url(key) + "/prompt", {"text": "A2A SDK가 실행을 따라갑니다."})
            working = {}
            for version, key in keys.items():
                found = await poll(
                    lambda key=key: _in_state(task, key, "TASK_STATE_WORKING"),
                    timeout=40,
                    message=f"{version}: the held run was not seen as TASK_STATE_WORKING",
                )
                working[key] = since(found)
                assert sent - 1000 <= working[key] <= int(time.time() * 1000) and working[key] > first[key], (working[key], sent)
            after = Timestamp()
            after.FromMilliseconds(min(working.values()))
            assert sorted(t.id for t in await listed(status_timestamp_after=after)) == sorted(keys.values())
            assert sorted(t.id for t in await listed(status=TaskState.TASK_STATE_WORKING)) == sorted(keys.values())
            for version, key in keys.items():
                try:
                    await client.cancel_task(CancelTaskRequest(id=key), context=context)
                    raise AssertionError(f"{version}: CancelTask was accepted")
                except UnsupportedOperationError:
                    pass
                assert state_name((await task(key)).status.state) == "TASK_STATE_WORKING", version
        finally:
            api("/ipc/test-model/release", method="POST")
        done = {}
        for version, key in keys.items():
            found = await poll(
                lambda key=key: _in_state(task, key, "TASK_STATE_COMPLETED"),
                timeout=60,
                message=f"{version}: the run did not read as TASK_STATE_COMPLETED",
            )
            done[key] = since(found)
            assert done[key] > working[key], (done[key], working[key])
        print("run: held runs followed by polling read WORKING from when they were sent, then COMPLETED; CancelTask refused (UnsupportedOperationError)", flush=True)

        # A generated form the session waits on is input the task requires.
        # One session at a time: a Workspace holds at most two waiting forms
        # (surfaceWorkspacePending), and these sessions share one.
        completed = {}
        for version, key in keys.items():
            api(a2a_test.session_url(key) + "/prompt", {"text": FORM})
            waiting = await poll(
                lambda key=key: _in_state(task, key, "TASK_STATE_INPUT_REQUIRED"),
                timeout=60,
                message=f"{version}: a pending generated form did not read as TASK_STATE_INPUT_REQUIRED",
            )
            assert since(waiting) > done[key], (waiting, done[key])
            assert [t.id for t in await listed(status=TaskState.TASK_STATE_INPUT_REQUIRED, context_id=key)] == [key]
            surface = next(s for s in api(a2a_test.session_url(key) + "/surfaces")["surfaces"] if s["state"] == "pending")
            api(a2a_test.session_url(key) + "/surfaces/" + quote(surface["id"], safe="") + "/answer",
                {"action": "submit", "version": surface["version"], "values": {"answer": "yes"}})  # fmt: skip
            answered = await poll(
                lambda key=key: _in_state(task, key, "TASK_STATE_COMPLETED"),
                timeout=60,
                message=f"{version}: the answered form's run did not complete",
            )
            assert since(answered) > since(waiting), (answered, waiting)
            completed[key] = since(answered)
            print(f"{version}: a pending generated form read TASK_STATE_INPUT_REQUIRED through the SDK, then COMPLETED once answered", flush=True)

        # Nothing an A2A client sends reaches a session.
        for version, key in keys.items():
            messages, ran = user_messages(key), runs(key)
            request = SendMessageRequest(message=Message(message_id="sdk-" + version, context_id=key, task_id=key, role=Role.ROLE_USER, parts=[Part(text="Run this.")]))
            try:
                async for _ in client.send_message(request, context=context):
                    pass
                raise AssertionError(f"{version}: SendMessage was accepted")
            except UnsupportedOperationError:
                pass
            try:
                await client.create_task_push_notification_config(TaskPushNotificationConfig(task_id=key, url="https://push.invalid/a2a"), context=context)
                raise AssertionError(f"{version}: a push config was accepted")
            except PushNotificationNotSupportedError:
                pass
            await asyncio.sleep(1)
            assert (user_messages(key), runs(key)) == (messages, ran), version
            assert messages == before[key] + 2, (messages, before[key])
        streaming = ClientFactory(ClientConfig(httpx_client=http, streaming=True)).create(card, interceptors=[AuthInterceptor(credentials)])
        try:
            async for _ in streaming.subscribe(SubscribeToTaskRequest(id=keys[providers[0]["version"]]), context=context):
                pass
            raise AssertionError("the SDK resubscribed to a card that does not stream")
        except NotImplementedError:
            pass
        extended = await client.get_extended_agent_card(GetExtendedAgentCardRequest(), context=context)
        assert extended == card, extended
        print("refusals: SendMessage (UnsupportedOperationError) and a push config (PushNotificationNotSupportedError) reached no session; "
              "no resubscription to a card without streaming; the extended card is the public one", flush=True)  # fmt: skip

        # The time a task entered its state is kept across a Daemon restart,
        # also for a session that changed since (a new title moves the time
        # Native last changed it, which is all a restart could derive).
        for version, key in keys.items():
            manage(key, "rename", title="A2A SDK before restart · " + version)
        for version, key in keys.items():
            renamed = await poll(
                lambda key=key, version=version: _titled(task, key, "A2A SDK before restart · " + version),
                timeout=30,
                message=f"{version}: the new title did not reach the task",
            )
            assert since(renamed) == completed[key], (renamed, completed[key])
        subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
        subprocess.run([SCRIPTS / "dev", "start"], check=True, stdout=subprocess.DEVNULL)
        wait_until(a2a_test.providers_ready, timeout=80, message="Both pinned Providers must be ready after the restart")
        for version, key in keys.items():
            kept = await poll(
                lambda key=key, version=version: _titled(task, key, "A2A SDK before restart · " + version),
                timeout=60,
                message=f"{version}: the task did not come back after the restart",
            )
            assert state_name(kept.status.state) == "TASK_STATE_COMPLETED" and since(kept) == completed[key], (version, kept, completed[key])
        print("restart: after a new title and a Daemon restart each task kept the time it entered TASK_STATE_COMPLETED", flush=True)
        await client.close()
        await streaming.close()
    code, text = a2a_test.control("disable", project["id"])
    assert code == 0, text
    print(f"A2A endpoint driven by the official Python SDK on both pinned providers in {time.monotonic() - began:.0f}s.", flush=True)


async def _titled(task, key, title):
    found = await task(key)
    return found.metadata["title"] == title and found


async def _in_state(task, key, state):
    from a2a.types.a2a_pb2 import TaskState

    found = await task(key)
    return TaskState.Name(found.status.state) == state and found


if __name__ == "__main__":
    if not ISOLATED or os.getenv("EZ_CODE_TEST_MODEL_CONTROL") != "1":
        raise SystemExit("Use ./scripts/test-stack a2a in a private test instance")
    if os.environ.get(INSIDE) != "1":
        python = environment() / "bin" / "python"
        os.execve(python, [str(python), "-I", str(Path(__file__).resolve())], {**os.environ, INSIDE: "1"})
    asyncio.run(main())
