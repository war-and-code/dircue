"""Profile local content and compare saved evidence using the bundled executable."""

from ._launcher import get_binary_path, main
from ._api import (
    DircueDecodeError,
    DircueError,
    DircueTimeoutError,
    compare_snapshots,
    map,
    reconcile,
    run,
    scope,
    snapshot,
    version,
)

__all__ = [
    "DircueDecodeError", "DircueError", "DircueTimeoutError", "compare_snapshots",
    "get_binary_path", "map", "reconcile", "run", "scope", "snapshot", "version",
]
