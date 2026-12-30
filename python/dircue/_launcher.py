"""Locate and run the bundled dircue executable without downloading anything."""
import errno
import os
import subprocess
import sys
from typing import NoReturn


def get_binary_path() -> str:
    """Return the absolute path to the executable shipped with this wheel."""
    return os.path.join(os.path.dirname(os.path.abspath(__file__)), "bin", "dircue.exe" if sys.platform == "win32" else "dircue")


def main() -> NoReturn:
    binary = get_binary_path()
    # Pass the invoking script's basename as argv[0] when it is "dirq" so the
    # Go binary can show the right display name; otherwise keep the binary path.
    script = os.path.basename(os.path.splitext(sys.argv[0])[0])
    if sys.platform == "win32":
        script = script.lower()
    argv0 = script if script == "dirq" else binary
    try:
        if sys.platform == "win32":
            # Separate executable from command line so argv[0] can differ from
            # the binary path when the "dirq" console script is invoked.
            popen_args = [argv0, *sys.argv[1:]]
            child = (subprocess.Popen(popen_args, executable=binary)
                     if argv0 != binary else subprocess.Popen(popen_args))
            while True:
                try:
                    raise SystemExit(child.wait())
                except KeyboardInterrupt:
                    # The child shares the console and receives Ctrl-C itself.
                    # Keep its exit status instead of killing it or tracing here.
                    continue
        os.execv(binary, [argv0, *sys.argv[1:]])
    except OSError as error:
        print("dircue: cannot execute bundled binary: " + str(error), file=sys.stderr)
        raise SystemExit(127 if error.errno == errno.ENOENT else 126)
