"""Pinned distributions and stable installation presets for Native providers."""

import json
from pathlib import Path

PINS_FILE = Path(__file__).resolve().parents[1] / "internal/ade/native_releases.json"
RELEASES = json.loads(PINS_FILE.read_text())
# Existing installations use provider-v2 for 2.4.3.
TARGETS = {
    "v2": ("provider-v2", "v2", "2.4.3"),
    "v2-225": ("provider-v2-225", "v2", "2.2.5"),
    "v2-251": ("provider-v2-251", "v2", "2.5.1"),
    "v2-263": ("provider-v2-263", "v2", "2.6.3"),
    "v2-267": ("provider-v2-267", "v2", "2.6.7"),
}
# dual-v2 stays 2.2.5 and 2.4.3: it is what installations up to v0.8.1 chose,
# and what their control programs expect a release manifest to name.
# New installations should prefer `latest` (newest verified anchor) or
# `external` (operator-managed binary); multi-version presets stay frozen for
# existing upgrades and CI matrices without adding new N-tuple presets.
PRESETS = {
    "latest": ("v2-267",),
    "v2": ("v2",),
    "v2-225": ("v2-225",),
    "v2-251": ("v2-251",),
    "v2-263": ("v2-263",),
    "v2-267": ("v2-267",),
    "dual-v2": ("v2-225", "v2"),
    "triple-v2": ("v2-225", "v2", "v2-251"),
    "quad-v2": ("v2-225", "v2", "v2-251", "v2-263"),
    "penta-v2": ("v2-225", "v2", "v2-251", "v2-263", "v2-267"),
}


def selected_versions(preset):
    return {key: TARGETS[key][2] for key in PRESETS[preset]}
