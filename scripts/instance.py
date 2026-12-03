import os
from pathlib import Path

DEFAULT = (Path.home() / ".local/share/ez-code-dev").resolve()
ROOT = Path(os.environ.get("EZ_CODE_INSTANCE_ROOT") or DEFAULT)
if not ROOT.is_absolute():
    raise ValueError("EZ_CODE_INSTANCE_ROOT must be absolute")
ROOT = ROOT.resolve()
ISOLATED = ROOT != DEFAULT
