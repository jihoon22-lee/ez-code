"""Check the environment scripts/dev hands to a role, without starting one."""
import os
import runpy
import subprocess
import sys
import tempfile
from pathlib import Path
from unittest.mock import patch

import unused_root  # noqa: F401  Before the launcher is loaded.

CONTROL = Path(__file__).with_name("dev")

# The launcher tightens its own mask on import; read the mask it saw from a
# child so this process never has to change its own.
probe = (
    "import os, runpy, sys;"
    "sys.path.insert(0, os.path.dirname(sys.argv[1]));"
    "os.umask(int(sys.argv[2], 8));"
    "scope = runpy.run_path(sys.argv[1]);"
    "print(oct(scope['USER_UMASK']), oct(os.umask(0o077)))"
)
for mask in ("022", "002", "027", "077"):
    seen, own = subprocess.check_output(
        [sys.executable, "-c", probe, str(CONTROL), mask], text=True
    ).split()
    assert int(seen, 8) == int(mask, 8), f"launcher saw {seen} under umask {mask}"
    assert own == "0o77", "the launcher's own files must stay owner-only"

scope = runpy.run_path(str(CONTROL))
user_umask = scope["user_umask"]
role_environment = scope["role_environment"]

assert user_umask({}, 0o022) == 0o022
assert user_umask({"EZ_CODE_USER_UMASK": "002"}, 0o077) == 0o002
assert user_umask({"EZ_CODE_USER_UMASK": "0027"}, 0o077) == 0o027
for invalid in ("", "22x", "0o22", "888", "1777", "-22", " 22"):
    assert user_umask({"EZ_CODE_USER_UMASK": invalid}, 0o022) == 0o022, invalid

shell = {
    "PATH": "/usr/bin",
    "EZ_CODE_INSTANCE_ROOT": "/somewhere",
    "EZ_CODE_TEST_MODEL_CONTROL": "1",
    "EZ_CODE_TEST_NATIVE_RECONNECT": "1",
    "EZ_CODE_TEST_RUNTIMES": "/runtimes",
    "EZ_CODE_RELEASE_HOLD": "stale",
}
operating = role_environment(shell, isolated=False, umask=0o022)
assert not [key for key in operating if key.startswith("EZ_CODE_TEST_")], operating
assert operating["PATH"] == "/usr/bin" and operating["EZ_CODE_INSTANCE_ROOT"] == "/somewhere"
assert operating["EZ_CODE_USER_UMASK"] == "022" and "EZ_CODE_RELEASE_HOLD" not in operating
assert shell["EZ_CODE_TEST_MODEL_CONTROL"] == "1", "the caller's environment was modified"

isolated = role_environment(shell, isolated=True, umask=0o002, hold="token")
assert isolated["EZ_CODE_TEST_MODEL_CONTROL"] == "1" and isolated["EZ_CODE_TEST_NATIVE_RECONNECT"] == "1"
assert isolated["EZ_CODE_USER_UMASK"] == "002" and isolated["EZ_CODE_RELEASE_HOLD"] == "token"


# start() must hand exactly that environment to the role it spawns.
class Started(Exception):
    pass


def spawned(isolated):
    captured = {}

    def popen(args, **options):
        captured.update(options["env"])
        raise Started

    with tempfile.TemporaryDirectory() as directory:
        fixture = dict(
            root=Path(directory),
            ISOLATED=isolated,
            USER_UMASK=0o022,
            owned=lambda role: None,
            role_paths=lambda role, version=None: (Path("/unused/ez-code"), Path("/unused/web")),
        )
        start = scope["start"]
        with patch.dict(start.__globals__, fixture), patch.dict(os.environ, shell), patch(
            "subprocess.Popen", popen
        ):
            os.environ.pop("EZ_CODE_USER_UMASK", None)
            try:
                start("daemon", {"Local": 1})
            except Started:
                pass
            else:
                raise AssertionError("start did not spawn the role")
    return captured


operating = spawned(False)
assert not [key for key in operating if key.startswith("EZ_CODE_TEST_")], operating
assert operating["EZ_CODE_USER_UMASK"] == "022" and "EZ_CODE_RELEASE_HOLD" not in operating
assert spawned(True)["EZ_CODE_TEST_MODEL_CONTROL"] == "1"
print("Launcher role environment passed.")
