"""Stage and recover managed V1 dependency updates on the profile filesystem."""

import os
import shutil


def recover_v1_refresh(stage, destinations):
    # Rename state is the journal. A missing incoming entry was installed,
    # and an old entry exists only if the previous destination was moved.
    if (stage / "pending").is_file():
        for name, destination in reversed(destinations):
            incoming = stage / name
            backup = stage / ("old-" + name)
            if not os.path.lexists(incoming) and os.path.lexists(destination):
                destination.rename(incoming)
            if os.path.lexists(backup):
                backup.rename(destination)
        (stage / "pending").unlink()
    shutil.rmtree(stage)


def swap_v1_refresh(stage, destinations):
    pending = stage / "pending"
    pending.touch()
    try:
        for name, destination in destinations:
            if os.path.lexists(destination):
                destination.rename(stage / ("old-" + name))
            (stage / name).rename(destination)
        pending.unlink()
    except BaseException:
        recover_v1_refresh(stage, destinations)
        raise
    shutil.rmtree(stage)
