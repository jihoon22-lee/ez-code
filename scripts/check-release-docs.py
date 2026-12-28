#!/usr/bin/env python3
"""Check local operator links and the published version used by README commands."""

import argparse
import json
import re
from pathlib import Path
from urllib.parse import unquote, urlsplit

from provider_registry import PRESETS, RELEASES, TARGETS

REPO = Path(__file__).resolve().parents[1]


def markdown(text):
    # Headings and example links inside fenced snippets (3+ backticks) are not links.
    return re.sub(r"^(`{3,})[^\n]*\n.*?^\1[ \t]*$", "", text, flags=re.S | re.M)


def anchors(text):
    seen = set()
    for title in re.findall(r"^#{1,6}[ \t]+(.+)", markdown(text), re.M):
        title = re.sub(r"\[([^\]]+)\]\([^)]+\)", r"\1", title.strip())
        stem = re.sub(r"[^\w -]", "", title.lower()).replace(" ", "-")
        value = stem
        index = 0
        while value in seen:
            index += 1
            value = f"{stem}-{index}"
        seen.add(value)
    return seen


def check(root, version):
    errors = []
    readme = (root / "README.md").read_text()
    files = [root / "README.md", root / "ROADMAP.md"]
    for extra in (root / "README.en.md", root / "docs/compatibility.en.md"):
        if extra.exists():
            files.append(extra)
    compat_doc = root / "docs/compatibility.md"
    if compat_doc.exists():
        files.append(compat_doc)
    else:
        errors.append("Missing generated compatibility reference docs/compatibility.md")
    files.extend(sorted((root / "docs/guides").glob("*.md")))
    files.extend((root / "docs/roadmap").glob("*.md"))
    files.extend((root / "release-notes").glob("*.md"))
    links = 0
    headings = {}
    for path in files:
        for ref in re.findall(r"\]\(([^)\s]+)\)", markdown(path.read_text())):
            url = urlsplit(ref)
            if url.scheme or url.netloc:
                continue
            links += 1
            dest = (path.parent / unquote(url.path)).resolve() if url.path else path
            if not dest.is_relative_to(root) or not dest.exists():
                errors.append(f"{path.relative_to(root)} missing local target {ref}")
                continue
            if url.fragment and dest.is_file():
                if dest not in headings:
                    headings[dest] = anchors(dest.read_text())
                if unquote(url.fragment) not in headings[dest]:
                    errors.append(f"{path.relative_to(root)} missing section {ref}")

    if f"## {version} 설치 및 운영" not in readme or f"](release-notes/{version}.md)" not in readme:
        errors.append(f"Installation heading and release notes must name {version}")
    commands = re.findall(r"ez-code-(v\d+\.\d+\.\d+)-linux-amd64\b", readme)
    if commands != [version, version] or f"tar -xzf ez-code-{version}-linux-amd64.tar.gz" not in readme or f"cd ez-code-{version}-linux-amd64\n" not in readme:
        errors.append(f"Archive and extracted directory must use {version}")
    roles = re.findall(r"^\./scripts/dev release activate (daemon|gateway) (\S+)", readme, re.M)
    if roles != [("daemon", version), ("gateway", version)]:
        errors.append(f"Check activation order and version {version}")
    table = dict(re.findall(r"^\| `([\w-]+)` \| ([^\n|]+) \|$", readme, re.M))
    for name in [*PRESETS, "external"]:
        versions = [TARGETS[k][2] for k in PRESETS.get(name, [])]
        if name not in table or re.findall(r"\d+\.\d+\.\d+", table[name]) != versions:
            errors.append(f"Check preset {name} against scripts/provider_registry.py")
    if {item[2] for item in TARGETS.values()} != set(RELEASES):
        errors.append("Provider presets and pinned Native release versions differ")
    if errors:
        raise SystemExit("\n".join(errors))
    print(f"{version} installation, {len(PRESETS) + 1} presets, {links} local links in {len(files)} documents passed")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=REPO, help="Checkout or extracted archive to verify")
    args = parser.parse_args()
    root = args.root.resolve()
    pkg_path = root / "web/package.json"
    if not pkg_path.exists():
        pkg_path = REPO / "web/package.json"
    package = json.loads(pkg_path.read_text())
    check(root, "v" + package["version"])
