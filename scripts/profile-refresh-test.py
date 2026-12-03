#!/usr/bin/env python3
"""Inject rename failures into new and existing disposable managed profiles."""

from contextlib import nullcontext
from pathlib import Path
import shutil
import tempfile
from unittest.mock import patch

from profile_refresh import recover_v1_refresh as recover, swap_v1_refresh as swap

pristine_rename = Path.rename
names = ("node_modules", "package.json", "package-lock.json", "receipt")


def stage_entries(root, generation):
    root.mkdir()
    for name in names:
        if name == "node_modules":
            (root / name).mkdir()
            (root / name / "sentinel").write_text(generation)
        else:
            (root / name).write_text(generation + name)


def snapshot(root):
    return {
        path.relative_to(root).as_posix(): path.read_bytes()
        for path in root.rglob("*")
        if path.is_file()
    }


def one_failure(when, ordinal, fresh=False, interrupted=False):
    with tempfile.TemporaryDirectory(prefix="ez-v1-refresh-check-") as value:
        root = Path(value)
        live, stage = root / "live", root / "stage"
        if fresh:
            live.mkdir()
        else:
            stage_entries(live, "old")
        stage_entries(stage, "new")
        old, new = snapshot(live), snapshot(stage)
        destinations = [(name, live / name) for name in names]
        calls = 0

        def injected(path, dest):
            nonlocal calls
            calls += 1
            should_fail = calls == ordinal
            if should_fail and when == "before":
                raise OSError("injected before rename")
            result = pristine_rename(path, dest)
            if should_fail and when == "after":
                raise OSError("injected after rename")
            return result

        # Simulate a process that died before exception recovery could run.
        recovery = (
            patch("profile_refresh.recover_v1_refresh", lambda *_: None)
            if interrupted
            else nullcontext()
        )
        with recovery:
            with patch.object(Path, "rename", injected):
                try:
                    swap(stage, destinations)
                except OSError as error:
                    assert str(error).startswith("injected"), error
                else:
                    raise AssertionError("no failure injected")
        if interrupted:
            assert (stage / "pending").exists()
            recover(stage, destinations)
        assert snapshot(live) == old, (
            when,
            ordinal,
            fresh,
            interrupted,
            snapshot(live),
        )
        assert not stage.exists()
        stage_entries(stage, "new")
        swap(stage, destinations)
        assert snapshot(live) == new and not stage.exists()


for interrupted in (False, True):
    for fresh in (False, True):
        for when in ("before", "after"):
            for ordinal in range(1, (4 if fresh else 8) + 1):
                one_failure(when, ordinal, fresh, interrupted)
print(
    "48 injected before/after rename failures restored all original state and then installed on retry"
)

with tempfile.TemporaryDirectory(prefix="ez-v1-refresh-cleanup-") as value:
    root = Path(value)
    live, stage = root / "live", root / "stage"
    stage_entries(live, "old")
    stage_entries(stage, "new")
    old = snapshot(live)
    destinations = [(name, live / name) for name in names]
    calls = [0]

    def reject_second_and_third(path, dest):
        calls[0] += 1
        # The incoming modules fail, then restoring the saved prior modules fails.
        if calls[0] in (2, 3):
            raise OSError("filesystem temporarily unavailable")
        return pristine_rename(path, dest)

    with patch.object(Path, "rename", reject_second_and_third):
        try:
            swap(stage, destinations)
        except OSError:
            pass
        else:
            raise AssertionError("expected failed recovery")
    assert (stage / "pending").is_file() and (stage / "old-node_modules").exists()
    with patch.object(shutil, "rmtree", side_effect=OSError("interrupted cleanup")):
        try:
            recover(stage, destinations)
        except OSError:
            pass
        else:
            raise AssertionError("expected failed journal cleanup")
    assert snapshot(live) == old and not (stage / "pending").exists()
    recover(stage, destinations)
    assert snapshot(live) == old and not stage.exists()
print("Rollback failure retained backups, and interrupted cleanup was safely retried")
