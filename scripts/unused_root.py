"""Keep an in-process launcher test away from the operating instance.

scripts/dev and scripts/instance.py fix their instance root when they are
loaded: EZ_CODE_INSTANCE_ROOT or, without it, the operating instance's
default. A test that loads them and puts a stand-in in the root's place is one
forgotten replacement away from writing there. Importing this module before
the launcher gives it an empty directory of its own when the caller named
none; the directory is removed when the test ends.
"""

import atexit
import os
import shutil
import tempfile

if not os.environ.get("EZ_CODE_INSTANCE_ROOT"):
    _root = tempfile.mkdtemp(prefix="ez-unused-root-")
    os.environ["EZ_CODE_INSTANCE_ROOT"] = _root
    atexit.register(shutil.rmtree, _root, True)
