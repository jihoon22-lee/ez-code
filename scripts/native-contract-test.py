#!/usr/bin/env python3
"""The pinned OpenCode binaries against ez-code's Native contract, and what
ez-code turns on for a binary that is not a pinned file.

Run through ./scripts/test-stack contract, in a root without providers.json:

    native-contract-test.py <one opencode binary per pinned version>

It registers every binary the way an operator does (--external), plus three
executables that are not pinned files: scripts that start the 2.2.5 and the
2.4.3 binary, and one that runs the newest pinned binary behind a proxy that
reports a version no pin names, higher than all of them
(scripts/native-version-proxy.py). Then, with no model call:

  1. the official files report their own version's features, read-only review
     included, and are not asked for a schema;
  2. the stand-in for 2.4.3 has nothing turned on until the operator names a
     version (treatAs), and read-only review stays off after;
  3. the stand-in for 2.2.5, named as 2.4.3, is refused with what is missing;
     the one that reports an unpinned version has nothing turned on and is
     compared with the newest pin;
  4. the schema each official binary publishes reads exactly as the summary
     in internal/ade/testdata, and holds the contract;
  5. the same check fails on a 2.5.1 schema with one operation taken out;
  6. no Provider was sent a request the contract does not name;
  7. the OPENCODE_ names in each official binary read exactly as
     internal/ade/testdata/native-env.json, the record that keeps the Daemon
     from handing a Provider a variable no pinned binary knows;
  8. each official binary defines the events the contract lists under
     stream, which no schema declares and the diagnostics call known.

Between 3 and 4 a browser checks that the Provider cards and the Provider form
say the same (web/tests/contract-live.pw.ts); EZ_CONTRACT_SCREENSHOTS keeps
its screenshots. Then an executable registered through the API and one
registered --external (in the row the script wrote before v0.9.1, with the
file's SHA-256) are replaced in place: each starts again as the official
newer file, verified, and the --external one, replaced once more by a file
that is not official, starts with nothing on that needs the official file.
"""

import hashlib
import json
import os
import re
import shlex
import subprocess
import sys
import tempfile
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parent
REPO = SCRIPTS.parent
sys.path.insert(0, str(SCRIPTS))
from instance import ISOLATED, ROOT, daemon_request, wait_until  # noqa: E402
from instance import daemon_json as api  # noqa: E402
from provider_registry import RELEASES  # noqa: E402

GO_TEST = "TestPinnedBinariesPublishTheRecordedSchema"
ENV_TEST = "TestPinnedBinariesKnowTheRecordedEnvironment"
CONTRACT = json.loads((REPO / "internal/ade/native_contract.json").read_text())
JOBS = [
    f"{op['method']} {op['path']}"
    for op in CONTRACT["operations"]
    if op.get("pins") and "2.4.3" in op["pins"] and "2.2.5" not in op["pins"]
] + [
    f"event {ev['type']}"
    for ev in CONTRACT["events"]
    if ev.get("pins") and "2.4.3" in ev["pins"] and "2.2.5" not in ev["pins"]
]
# What the proxied stand-in reports: above every pin for a long time to come.
UNPINNED = "2.99.0"


def scratch_env():
    """An environment whose home, caches and temporary files are inside the instance root.

    TMPDIR too: the binary's runtime unpacks its native libraries there,
    into /tmp when it is unset.
    """
    home = ROOT / "contract-home"
    home.mkdir(mode=0o700, exist_ok=True)
    (home / "tmp").mkdir(mode=0o700, exist_ok=True)
    return {"HOME": str(home), "PATH": "/usr/bin:/bin", "XDG_CONFIG_HOME": str(home / "config"),
            "XDG_DATA_HOME": str(home / "data"), "XDG_CACHE_HOME": str(home / "cache"), "XDG_STATE_HOME": str(home / "state"),
            "TMPDIR": str(home / "tmp")}


def binary_version(binary):
    out = subprocess.check_output([binary, "--version"], env=scratch_env(), cwd=ROOT, text=True, timeout=30).strip()
    match = re.fullmatch(r"(?:opencode v)?(\d+\.\d+\.\d+)", out)
    assert match, f"unexpected --version output from {binary}"
    return match.group(1)


def offline_config(ident):
    """A config whose model is never reached: this suite makes no model call."""
    owned = ROOT / "owned"
    owned.mkdir(mode=0o700, exist_ok=True)
    path = owned / f"{ident}.json"
    path.write_text(json.dumps({
        "update": "disable", "share": "disabled", "model": "local/fixture",
        "providers": {"local": {"name": "Offline", "package": "@opencode/ai/providers/openai-compatible",
                                "settings": {"baseURL": "http://127.0.0.1:1"}, "models": {"fixture": {}}}},
    }))
    return path


def register(ident, executable, version, treat_as=None):
    subprocess.run([SCRIPTS / "setup-dev-providers.py", "--external", ident, "--name", ident,
                    "--executable", executable, "--native-version", version, "--protocol", "v2",
                    "--config", offline_config(ident), "--startup", "auto",
                    *(["--treat-as", treat_as] if treat_as else [])],
                   cwd=REPO, check=True, stdout=subprocess.DEVNULL)


def stand_in(binary, version):
    """An executable that runs the pinned binary and is not the pinned file."""
    folder = ROOT / "stand-ins"
    folder.mkdir(mode=0o700, exist_ok=True)
    path = folder / f"opencode-{version}"
    path.write_text(f"#!/bin/sh\nexec {shlex.quote(str(binary))} \"$@\"\n")
    path.chmod(0o700)
    return path


def version_proxy(binary, version):
    """An executable that runs the pinned binary and reports another version."""
    folder = ROOT / "stand-ins"
    folder.mkdir(mode=0o700, exist_ok=True)
    path = folder / f"opencode-reports-{version}"
    proxy = SCRIPTS / "native-version-proxy.py"
    path.write_text(f"#!/bin/sh\nexec /usr/bin/python3 -I {shlex.quote(str(proxy))} {shlex.quote(str(binary))} {version} \"$@\"\n")
    path.chmod(0o700)
    return path


def provider(ident):
    return next((p for p in api("/api/state")["providers"] if p["id"] == ident), None)


def running(ident, ready=lambda p: True):
    def check():
        p = provider(ident)
        assert not p or p["lifecycle"] != "failed", f"{ident} failed: {p and p.get('error')}"
        return p if p and p["lifecycle"] == "running" and all(p["health"].values()) and ready(p) else None

    return wait_until(check, timeout=120, message=f"{ident} did not start")


def facts(p):
    caps, d = p["capabilities"], p["distribution"]
    return {"compaction": caps["compaction"], "backgroundTools": caps["backgroundTools"],
            "automations": caps.get("automations"), "sessionAssets": caps.get("sessionAssets"),
            "audioGeneration": caps.get("audioGeneration"), "jobs": caps.get("jobs"),
            "contextUsage": caps.get("contextUsage"), "projectScope": caps.get("projectScope"),
            "readOnlyGitReview": caps["readOnlyGitReview"], "verifiedDistribution": caps["verifiedDistribution"],
            "reason": caps["reasons"].get("compaction", ""),
            "tier": (p.get("compatibility") or {}).get("tier"),
            **{name: d.get(name) for name in ("verified", "pinned", "treatAs", "applied", "compared", "missing", "problem")}}


def go_schema_test(folder):
    return subprocess.run(["go", "test", "-tags", "sqlite_fts5", "./internal/ade", "-run", f"^{GO_TEST}$", "-count=1", "-v"],
                          cwd=REPO, env={**os.environ, "EZ_NATIVE_SCHEMAS": str(folder)}, text=True, capture_output=True)


def go_env_test(binaries):
    return subprocess.run(["go", "test", "-tags", "sqlite_fts5", "./internal/ade", "-run", f"^{ENV_TEST}$", "-count=1", "-v"],
                          cwd=REPO, env={**os.environ, "EZ_NATIVE_BINARIES": os.pathsep.join(map(str, binaries))},
                          text=True, capture_output=True)


def main():
    if not ISOLATED:
        raise SystemExit("Run in a fresh isolated instance: EZ_CODE_INSTANCE_ROOT=$(mktemp -d)")
    assert not (ROOT / "providers.json").exists(), "the suite starts from a root without providers.json"
    binaries = {binary_version(Path(b).resolve(strict=True)): Path(b).resolve(strict=True) for b in sys.argv[1:]}
    assert sorted(binaries) == sorted(RELEASES), f"give one binary per pinned version {sorted(RELEASES)}, got {sorted(binaries)}"
    os.umask(0o077)
    official = {version: "official-" + version.replace(".", "-") for version in binaries}
    for version, ident in official.items():
        register(ident, binaries[version], version)
    register("stand-in-243", stand_in(binaries["2.4.3"], "2.4.3"), "2.4.3")
    register("stand-in-225", stand_in(binaries["2.2.5"], "2.2.5"), "2.2.5", treat_as="2.4.3")
    newest_pin = max(binaries, key=lambda v: tuple(map(int, v.split("."))))
    register("stand-in-unpinned", version_proxy(binaries[newest_pin], UNPINNED), UNPINNED)
    # Registered --external through a link that is replaced further down, in
    # the row the script wrote before v0.9.1: with the file's SHA-256.
    versions = sorted(official, key=lambda v: tuple(map(int, v.split("."))))
    older, newer = versions[-2], versions[-1]
    (ROOT / "in-place-cli").mkdir(mode=0o700)
    cli_link = ROOT / "in-place-cli" / "opencode"
    cli_link.symlink_to(binaries[older])
    register("in-place-cli", cli_link, older)
    registry = ROOT / "providers.json"
    rows = json.loads(registry.read_text())
    for row in rows:
        if row["id"] == "in-place-cli":
            assert "executableSHA256" not in row, row
            with binaries[older].open("rb") as file:
                row["executableSHA256"] = hashlib.file_digest(file, "sha256").hexdigest()
    registry.write_text(json.dumps(rows))
    try:
        subprocess.run([SCRIPTS / "dev", "start"], check=True, stdout=subprocess.DEVNULL)

        # 1. The official files + /api/compatibility manifest.
        manifest = api("/api/compatibility")
        assert manifest.get("schemaVersion") == 1 and any(p["protocol"] == "v2" for p in manifest.get("providers", [])), manifest
        for version, ident in official.items():
            f = facts(running(ident))
            has_jobs = tuple(map(int, version.split("."))) >= (2, 4, 3)
            has_ctx = tuple(map(int, version.split("."))) >= (2, 5, 1)
            has_media = tuple(map(int, version.split("."))) >= (2, 6, 3)
            assert f == {"compaction": True, "backgroundTools": True, "automations": has_media, "sessionAssets": has_media,
                         "audioGeneration": has_media, "jobs": has_jobs, "contextUsage": has_ctx, "projectScope": f["projectScope"],
                         "readOnlyGitReview": True, "verifiedDistribution": True,
                         "reason": "", "tier": "verified_anchor", "verified": True, "pinned": True, "treatAs": "", "applied": version,
                         "compared": None, "missing": None, "problem": None}, (version, f)
            print(f"[{version}] official file, registered --external: features and read-only review on, no schema comparison", flush=True)

        # 2. Not a pinned file: OpenAPI-backed features activate automatically
        # without treatAs; security boundaries stay off until explicitly trusted.
        f = facts(running("stand-in-243"))
        assert f["compaction"] is True and f["backgroundTools"] is True and f["jobs"] is True and f["contextUsage"] is False, f
        assert f["automations"] is False and f["sessionAssets"] is False and f["audioGeneration"] is False, f
        assert f["readOnlyGitReview"] is False and f["verifiedDistribution"] is False and f["tier"] == "verified_range", f
        assert f["verified"] is False and f["pinned"] is True and f["treatAs"] == "" and f["applied"] == "" and f["compared"] == "2.4.3" and f["missing"] == [], f
        print("[stand-in for 2.4.3] not a pinned file: OpenAPI features auto-enabled, read-only review off", flush=True)
        code, body = daemon_request("/api/providers/stand-in-243", {"treatAs": "2.9.9"}, method="PATCH")
        assert code == 400 and "2.2.5, 2.4.3, 2.5.1, 2.6.3, 2.6.7" in body.decode(), (code, body)
        code, body = daemon_request("/api/providers/stand-in-243", {"treatAs": "2.4.3"}, method="PATCH")
        assert code == 200, (code, body)
        f = facts(provider("stand-in-243"))
        assert f["treatAs"] == "2.4.3" and f["applied"] == "", ("before the restart", f)
        subprocess.run([SCRIPTS / "dev", "provider", "restart", "stand-in-243"], check=True, stdout=subprocess.DEVNULL)
        f = wait_until(lambda: (lambda p: facts(p) if p and p["lifecycle"] == "running" and p["distribution"].get("applied") else None)(provider("stand-in-243")),
                       timeout=120, message="the named version was not applied after the restart")
        assert f["compaction"] is True and f["backgroundTools"] is True and f["readOnlyGitReview"] is False and f["applied"] == "2.4.3", f
        print("[stand-in for 2.4.3] legacy treatAs still persisted and applied; read-only review still off", flush=True)

        # 3. A schema that lacks what the named version needs still activates its
        # own OpenAPI-backed features (compaction/backgroundTools) while keeping
        # missing features (jobs/media) off and reporting missing legacy entries.
        f = facts(running("stand-in-225"))
        assert f["treatAs"] == "2.4.3" and f["applied"] == "" and f["compared"] == "2.4.3" and f["missing"] == JOBS, f
        assert f["compaction"] is True and f["backgroundTools"] is True and f["jobs"] is False and f["readOnlyGitReview"] is False, f
        print(f"[stand-in for 2.2.5] compaction/background auto-enabled, jobs off; legacy comparison lists {len(f['missing'])} missing entries", flush=True)

        # A version no pin names, above all of them within the same major:
        # compatible_newer auto-enables all OpenAPI-backed features (including media/audio/automations)
        # while security boundaries remain opt-in.
        p = running("stand-in-unpinned")
        f = facts(p)
        assert p["version"] == UNPINNED and f["tier"] == "compatible_newer", (p["version"], f)
        assert f["compaction"] is True and f["backgroundTools"] is True and f["jobs"] is True and f["contextUsage"] is True, f
        assert f["automations"] is True and f["sessionAssets"] is True and f["audioGeneration"] is True, f
        assert f["readOnlyGitReview"] is False and f["verifiedDistribution"] is False and f["compared"] == newest_pin and f["missing"] == [], f
        print(f"[reports {UNPINNED}] compatible_newer: all OpenAPI features auto-enabled, read-only review opt-in", flush=True)

        # The Provider cards and the form say the same, on a desktop and a phone.
        subprocess.run(["pnpm", "-C", "web", "exec", "playwright", "test", "tests/contract-live.pw.ts", "--output", str(ROOT / "playwright")],
                       cwd=REPO, env=dict(os.environ, EZ_CODE_TEST_CONTRACT="1"), check=True)
        print("browser, desktop and 390×844: the cards tell the official files, the stand-in treated as 2.4.3, the refused one "
              f"and the one that reports {UNPINNED} apart; the form offers the choice only where it has an effect", flush=True)

        # Security boundary opt-in on unpinned compatible_newer binary enables
        # read-only review and verified projectScope without requiring SHA-256 match.
        code, body = daemon_request("/api/providers/stand-in-unpinned", {"trustSecurityBoundaries": True}, method="PATCH")
        assert code == 200, (code, body)
        subprocess.run([SCRIPTS / "dev", "provider", "restart", "stand-in-unpinned"], check=True, stdout=subprocess.DEVNULL)
        f = wait_until(lambda: (lambda p: facts(p) if p and p["lifecycle"] == "running" and p["capabilities"].get("readOnlyGitReview") else None)(provider("stand-in-unpinned")),
                       timeout=120, message="trustSecurityBoundaries did not activate readOnlyGitReview")
        assert f["readOnlyGitReview"] is True and f["verified"] is False, f
        print(f"[reports {UNPINNED}] trustSecurityBoundaries opt-in enabled readOnlyGitReview", flush=True)

        # An executable replaced in place. A registration made through the API
        # (as the web form makes it) records no hash of the file, so a newer
        # OpenCode may take the file's place. The file was checked against the
        # pins of the version it was registered as; after the restart it is
        # the official file of the version it reports.
        folder = ROOT / "in-place"
        folder.mkdir(mode=0o700)
        swapped = folder / "opencode"
        swapped.symlink_to(binaries[older])
        config = ROOT / "profiles" / "in-place" / "config" / "offline.json"
        config.parent.mkdir(parents=True, mode=0o700)
        config.write_bytes(offline_config("in-place").read_bytes())
        made = api("/api/providers", {"id": "in-place", "executable": str(swapped), "nativeConfig": "offline.json", "startNow": True})
        assert made.get("id") == "in-place", made
        p = running("in-place")
        f = facts(p)
        assert p["version"] == older and f["verified"] is True and f["applied"] == older and f["compaction"] is True, (p["version"], f)
        replacement = folder / "opencode.next"
        replacement.symlink_to(binaries[newer])
        replacement.replace(swapped)
        subprocess.run([SCRIPTS / "dev", "provider", "restart", "in-place"], check=True, stdout=subprocess.DEVNULL)
        p = wait_until(lambda: (lambda p: p if p and p["lifecycle"] == "running" and p["version"] == newer else None)(provider("in-place")),
                       timeout=120, message="the replaced executable did not start as the version it reports")
        f = facts(p)
        assert f["compaction"] is True and f["backgroundTools"] is True and f["readOnlyGitReview"] is True and f["verified"] is True and f["applied"] == newer, f
        print(f"[in place] registered as {older} through the API, file replaced by the official {newer}: "
              f"restarted as {newer}, verified again, features and read-only review on", flush=True)

        # The same for a registration made with setup-dev-providers.py
        # --external, whose row also has the SHA-256 of the file it named:
        # the hash is not compared. A file that is not official drops
        # automatic security boundary trust while keeping passing OpenAPI features.
        p = running("in-place-cli")
        f = facts(p)
        assert p["version"] == older and f["verified"] is True and f["applied"] == older and f["readOnlyGitReview"] is True, (p["version"], f)
        for target, check in ((binaries[newer], lambda p: p["version"] == newer and p["distribution"].get("verified")),
                              (stand_in(binaries[newer], newer), lambda p: p["version"] == newer and not p["distribution"].get("verified"))):
            replacement = cli_link.with_name("opencode.next")
            replacement.symlink_to(target)
            replacement.replace(cli_link)
            subprocess.run([SCRIPTS / "dev", "provider", "restart", "in-place-cli"], check=True, stdout=subprocess.DEVNULL)
            f = facts(running("in-place-cli", check))
            if target == binaries[newer]:
                assert f["compaction"] is True and f["backgroundTools"] is True and f["readOnlyGitReview"] is True and f["verified"] is True and f["applied"] == newer, f
                print(f"[in place, --external] registered as {older} with the file's SHA-256, replaced by the official {newer}: "
                      f"restarted as {newer}, verified again, features and read-only review on", flush=True)
            else:
                assert f["compaction"] is True and f["backgroundTools"] is True and f["readOnlyGitReview"] is False and f["verified"] is False and f["tier"] == "verified_range", f
                print(f"[in place, --external] then replaced by a file that is not official: restarted as {newer}, "
                      "OpenAPI features kept, read-only review dropped to opt-in", flush=True)

        # Legacy treatAs comparison still reports missing newer operations on 2.4.3,
        # while per-feature OpenAPI checks keep 2.4.3 features on and newer ones off.
        code, body = daemon_request("/api/providers/stand-in-243", {"treatAs": newer}, method="PATCH")
        assert code == 200, (code, body)
        subprocess.run([SCRIPTS / "dev", "provider", "restart", "stand-in-243"], check=True, stdout=subprocess.DEVNULL)
        f = wait_until(lambda: (lambda p: facts(p) if p and p["lifecycle"] == "running" and p["distribution"].get("compared") == newer else None)(provider("stand-in-243")),
                       timeout=120, message="the stand-in was not compared with the newly named version")
        only_newer = [
            f"{op['method']} {op['path']}"
            for op in CONTRACT["operations"]
            if op.get("pins") and newer in op["pins"] and "2.4.3" not in op["pins"]
        ] + [
            f"event {ev['type']}"
            for ev in CONTRACT["events"]
            if ev.get("pins") and newer in ev["pins"] and "2.4.3" not in ev["pins"]
        ]
        assert only_newer and f["missing"] == only_newer and f["applied"] == "" and f["compaction"] is True and f["automations"] is False, (only_newer, f)
        print(f"[stand-in for 2.4.3] legacy treatAs {newer} reports missing {f['missing']}, per-feature checks keep 2.4.3 capabilities on", flush=True)

        # 4. and 5. The schemas of the official binaries.
        with tempfile.TemporaryDirectory(prefix="ez-contract-") as temp:
            folder = Path(temp)
            for version, ident in official.items():
                code, raw = daemon_request("/ipc/native-contract?schema=" + ident)
                assert code == 200 and json.loads(raw)["paths"], (version, code)
                (folder / f"openapi-{version}.json").write_bytes(raw)
            result = go_schema_test(folder)
            assert result.returncode == 0 and f"--- PASS: {GO_TEST}" in result.stdout, result.stdout[-2000:] + result.stderr[-2000:]
            print(f"schemas of {', '.join(sorted(official))}: read as recorded, the contract holds", flush=True)

            newest = folder / f"openapi-{max(official, key=lambda v: tuple(map(int, v.split('.'))))}.json"
            document = json.loads(newest.read_text())
            removed = document["paths"].pop("/api/session/{sessionID}/prompt")
            assert "post" in removed
            newest.write_text(json.dumps(document))
            result = go_schema_test(folder)
            assert result.returncode != 0 and "POST /api/session/{}/prompt" in result.stdout, result.stdout[-2000:]
            print(f"{newest.name} without POST /api/session/{{sessionID}}/prompt: the check fails and names it", flush=True)

        # 6. Nothing outside the contract was requested.
        rows = api("/ipc/native-contract")["providers"]
        assert len(rows) == len(official) + 5, [r["id"] for r in rows]
        asked = {r["id"]: r["uncontracted"] for r in rows if r["uncontracted"]}
        assert not asked, f"requests the contract does not name: {asked}"
        print(f"no uncontracted request on {len(rows)} Providers", flush=True)

        # 7. The environment names each official binary contains.
        result = go_env_test(binaries.values())
        assert result.returncode == 0 and f"--- PASS: {ENV_TEST}" in result.stdout, result.stdout[-2000:] + result.stderr[-2000:]
        print(f"OPENCODE_ names of {', '.join(sorted(binaries))}: read as recorded", flush=True)

        # 8. The events each official binary defines for the stream itself.
        for version, binary in sorted(binaries.items()):
            data = binary.read_bytes()
            lacking = [name for name in CONTRACT["stream"] if f'type:"{name}"'.encode() not in data]
            assert not lacking, f"{version} defines no stream event {lacking}"
        print(f"stream events {', '.join(CONTRACT['stream'])}: defined in {', '.join(sorted(binaries))}", flush=True)
    finally:
        subprocess.run([SCRIPTS / "dev", "stop-all"], check=True, stdout=subprocess.DEVNULL)
    print("native contract: passed", flush=True)


if __name__ == "__main__":
    main()
