"""Pinned distributions and stable installation presets for Native providers."""

import json
from pathlib import Path

PINS_FILE = Path(__file__).resolve().parents[1] / "internal/ade/native_releases.json"
RELEASES = json.loads(PINS_FILE.read_text())
# Existing installations use provider-v2 for 2.4.3.
TARGETS = {
    "v1": ("provider-v1", "v1", "1.19.6"),
    "v2": ("provider-v2", "v2", "2.4.3"),
    "v2-225": ("provider-v2-225", "v2", "2.2.5"),
}
PRESETS = {
    "v1": ("v1",),
    "v2": ("v2",),
    "both": ("v1", "v2"),
    "v2-225": ("v2-225",),
    "dual-v2": ("v2-225", "v2"),
}


def selected_versions(preset):
    return {key: TARGETS[key][2] for key in PRESETS[preset]}
