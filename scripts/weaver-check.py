#!/usr/bin/env python3
"""Validate telemetry/registry, codegen parity, and live-check using pinned OpenTelemetry Weaver."""

import argparse
import hashlib
import json
import os
import platform
import subprocess
import tarfile
import tempfile
import time
import urllib.request
from pathlib import Path

REPO = Path(__file__).resolve().parents[1]
REGISTRY = REPO / "telemetry/registry"
TEMPLATES = REPO / "telemetry/templates"
GEN_GO = REPO / "internal/ade/telemetry_semconv_gen.go"
GEN_MD = REPO / "docs/telemetry-schema.md"

WEAVER_VERSION = "0.30.0"
WEAVER_ARCHIVE = "weaver-x86_64-unknown-linux-musl.tar.xz"
WEAVER_URL = f"https://github.com/open-telemetry/weaver/releases/download/v{WEAVER_VERSION}/{WEAVER_ARCHIVE}"
WEAVER_ARCHIVE_SHA256 = "4ad17812657d1066a6cb4c2d41ae079cea9d201424f3654ef20d7bad9f827367"
WEAVER_BINARY_SHA256 = "25157943e60a53068e1961fb2feb3b62f7a4971679b96fb3cf6e7fd5ed99ecfd"
WEAVER_ARCHIVE_LIMIT = 64 << 20


def sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


def ensure_weaver(workdir: Path) -> Path:
    """Return a SHA-256 verified weaver binary in workdir or from EZ_CODE_TEST_WEAVER."""
    assert platform.system() == "Linux" and platform.machine() in ("x86_64", "amd64"), (
        "The pinned Weaver binary is the linux/amd64 build",
        platform.machine(),
    )
    named = os.environ.get("EZ_CODE_TEST_WEAVER")
    if named:
        candidate = Path(named)
        digest = sha256(candidate)
        if digest == WEAVER_BINARY_SHA256:
            return candidate
        if digest == WEAVER_ARCHIVE_SHA256:
            archive = candidate
        else:
            raise AssertionError(f"{candidate} does not match pinned Weaver v{WEAVER_VERSION} SHA-256")
    else:
        archive = workdir / WEAVER_ARCHIVE
        started = time.monotonic()
        with urllib.request.urlopen(WEAVER_URL, timeout=60) as response, archive.open("xb") as target:
            size = 0
            while block := response.read(1 << 20):
                size += len(block)
                assert size <= WEAVER_ARCHIVE_LIMIT, "The Weaver archive exceeds the expected size limit"
                target.write(block)
        print(f"weaver: downloaded {WEAVER_ARCHIVE} ({size} bytes) in {time.monotonic() - started:.1f}s", flush=True)
        assert sha256(archive) == WEAVER_ARCHIVE_SHA256, f"{archive} does not match pinned Weaver archive SHA-256"

    binary = workdir / "weaver"
    with tarfile.open(archive, "r:xz") as bundle:
        members = [m for m in bundle.getmembers() if m.isfile() and m.name.endswith("/weaver")]
        assert len(members) == 1, f"expected 1 weaver binary in archive, found {[m.name for m in members]}"
        with bundle.extractfile(members[0]) as source, binary.open("xb") as target:
            while block := source.read(1 << 20):
                target.write(block)
    binary.chmod(0o700)
    assert sha256(binary) == WEAVER_BINARY_SHA256, "The unpacked Weaver binary does not match pinned SHA-256"
    return binary


def run_cmd(cmd: list[str], *, env: dict[str, str] | None = None) -> subprocess.CompletedProcess[str]:
    result = subprocess.run(cmd, cwd=REPO, env=env, text=True, capture_output=True)
    if result.returncode != 0:
        raise SystemExit(f"command failed ({result.returncode}): {' '.join(cmd)}\n{result.stdout}\n{result.stderr}")
    return result


def parse_live_check_summary(stdout: str) -> dict:
    """Extract the final JSON summary object from weaver live-check JSON stream output."""
    decoder = json.JSONDecoder()
    pos = 0
    objects = []
    while True:
        start = stdout.find("{", pos)
        if start < 0:
            break
        obj, end = decoder.raw_decode(stdout, start)
        objects.append(obj)
        pos = end
    assert objects, f"no JSON output from weaver live-check:\n{stdout}"
    return objects[-1]


def main() -> None:
    argparse.ArgumentParser(description=__doc__).parse_args()
    with tempfile.TemporaryDirectory(prefix="ez-code-weaver-") as tmp:
        workdir = Path(tmp)
        weaver = ensure_weaver(workdir)

        # 1. Registry schema & future-deprecation check
        run_cmd([str(weaver), "registry", "check", "-r", str(REGISTRY), "--future"])

        # 2. Codegen parity: Go constants
        go_out = workdir / "go"
        run_cmd([str(weaver), "registry", "generate", "-r", str(REGISTRY), "-t", str(TEMPLATES), "go", str(go_out)])
        gen_go = go_out / "telemetry_semconv_gen.go"
        run_cmd(["gofmt", "-w", str(gen_go)])
        if gen_go.read_text() != GEN_GO.read_text():
            raise SystemExit(
                f"{GEN_GO.relative_to(REPO)} is out of sync with telemetry/registry. "
                "Re-run weaver registry generate and gofmt."
            )

        # 3. Codegen parity: Markdown schema doc
        md_out = workdir / "md"
        run_cmd([str(weaver), "registry", "generate", "-r", str(REGISTRY), "-t", str(TEMPLATES), "markdown", str(md_out)])
        gen_md = md_out / "telemetry-schema.md"
        if gen_md.read_text() != GEN_MD.read_text():
            raise SystemExit(
                f"{GEN_MD.relative_to(REPO)} is out of sync with telemetry/registry. "
                "Re-run weaver registry generate."
            )

        # 4. Generate real OTLP samples from Go span builders and run live-check
        samples = workdir / "samples.json"
        env = os.environ.copy()
        env["EZ_CODE_WEAVER_SAMPLES_OUT"] = str(samples)
        run_cmd(
            ["go", "test", "-tags", "sqlite_fts5", "./internal/ade", "-run", "^TestTelemetryWeaverLiveCheckSamples$", "-count=1"],
            env=env,
        )
        assert samples.is_file(), "Go test did not write live-check samples"

        live = run_cmd([
            str(weaver),
            "registry",
            "live-check",
            "-r",
            str(REGISTRY),
            "--input-source",
            str(samples),
            "--input-format",
            "json",
            "--format",
            "json",
            "--fail-on",
            "violation",
        ])
        summary = parse_live_check_summary(live.stdout)
        non_registry = summary.get("seen_non_registry_attributes") or {}
        coverage = summary.get("registry_coverage", 0.0)
        assert not non_registry, f"undeclared telemetry attributes emitted: {non_registry}"
        assert coverage == 1.0, f"expected 100% registry coverage, got {coverage}"
        print(
            f"weaver v{WEAVER_VERSION} (sha256 {WEAVER_BINARY_SHA256[:12]}…): "
            f"registry check OK, Go & Markdown codegen parity OK, "
            f"live-check OK ({len(summary.get('seen_registry_attributes', {}))} attributes, 100% coverage, 0 violations)",
            flush=True,
        )


if __name__ == "__main__":
    main()
