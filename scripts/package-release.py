#!/usr/bin/env python3
"""Create a distributable Linux AMD64 archive from a verified ez-code release."""

import argparse
import fcntl
import gzip
import hashlib
import io
import json
import os
import subprocess
import tarfile
import tempfile
from pathlib import Path

from release import digest, regular, require, verify

OPERATORS = (
    "README.md",
    "scripts/dev",
    "scripts/instance.py",
    "scripts/profile_refresh.py",
    "scripts/release.py",
    "scripts/setup-dev-providers.py",
)
# Shipped when the release commit has it; releases cut before it was added do not.
OPTIONAL = ("LICENSE",)


def package(artifact, output):
    manifest = verify(artifact)
    require(manifest["platform"] == ["Linux", "x86_64"], "Expected Linux AMD64")
    repo = Path(__file__).resolve().parents[1]
    git = ["git", "-C", repo]
    commit = manifest["commit"]
    tree = subprocess.check_output([*git, "rev-parse", f"{commit}^{{tree}}"], text=True)
    require(tree.strip() == manifest["tree"], "Artifact and Git tree differ")

    # Read operator files directly from the same commit as the release binary.
    operators = OPERATORS + (("scripts/provider_registry.py", "internal/ade/native_releases.json") if manifest["format"] == 2 else ())
    # Include the local targets of the README links even when the operator
    # reads the unpacked release offline. Older commits may lack the archive.
    docs = subprocess.check_output(
        [*git, "ls-tree", "-rz", "--name-only", commit, "--", "README.en.md", "ROADMAP.md", "docs/compatibility.md", "docs/compatibility.en.md", "docs/guides", "docs/roadmap", "release-notes"]
    ).decode().split("\0")
    optional = (*OPTIONAL, *(name for name in docs if name.endswith(".md")))
    listing = subprocess.check_output(
        [*git, "ls-tree", "-rz", commit, "--", *operators, *optional]
    )
    members = {}
    for entry in listing.rstrip(b"\0").split(b"\0"):
        header, name = entry.decode().split("\t")
        mode, kind, _ = header.split()
        require(
            kind == "blob" and mode in {"100644", "100755"}, "Invalid operator file"
        )
        members[name] = (
            int(mode[-3:], 8),
            subprocess.check_output([*git, "show", f"{commit}:{name}"]),
        )
    require(set(members) - set(optional) == set(operators), "Missing operator files in release commit")

    for name, expected in manifest["files"].items():
        data = (artifact / name).read_bytes()
        require(hashlib.sha256(data).hexdigest() == expected, "Release payload changed")
        members[f"app/{name}"] = (0o755 if name == "ez-code" else 0o644, data)
    basename = f"ez-code-{manifest['version']}-linux-amd64"
    # Reuse the verified in-memory manifest in the canonical release.build format.
    members["app/manifest.json"] = (
        0o644,
        (json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode(),
    )

    with tempfile.TemporaryDirectory(prefix=".package-", dir=output) as temp:
        archive = Path(temp) / (basename + ".tar.gz")
        with (
            archive.open("wb") as raw,
            gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=0) as compressed,
            tarfile.open(fileobj=compressed, mode="w|") as tar,
        ):
            directories = {
                str(parent)
                for name in members
                for parent in (Path(basename) / name).parents
            } - {"."}
            for name in sorted(directories):
                info = tarfile.TarInfo(name)
                info.type = tarfile.DIRTYPE
                info.mode = 0o755
                tar.addfile(info)
            for name, (mode, data) in sorted(members.items()):
                info = tarfile.TarInfo(f"{basename}/{name}")
                info.mode = mode
                info.size = len(data)
                tar.addfile(info, io.BytesIO(data))
        sums = Path(temp) / "SHA256SUMS"
        sums.write_text(f"{digest(archive)}  {archive.name}\n", encoding="ascii")
        outputs = [archive, sums]
        # Serialize publishers and validate both destinations before exposing either.
        fd = os.open(output, os.O_DIRECTORY | os.O_RDONLY)
        try:
            fcntl.flock(fd, fcntl.LOCK_EX)
            for source in outputs:
                dest = output / source.name
                if os.path.lexists(dest):
                    require(
                        regular(dest) and digest(dest) == digest(source),
                        f"Existing {dest.name} differs",
                    )
            for source in outputs:
                dest = output / source.name
                if not dest.exists():
                    os.link(source, dest)
            os.fsync(fd)
        finally:
            os.close(fd)
        print(output / archive.name)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("artifact", type=Path, help="trusted release build directory")
    parser.add_argument(
        "output", type=Path, help="existing output directory for both files"
    )
    args = parser.parse_args()
    package(args.artifact, args.output)
