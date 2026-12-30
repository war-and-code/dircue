"""Typed, standard-library interface to the wheel's own executable."""
from __future__ import annotations

from collections.abc import Callable, Iterator, Sequence
from contextlib import ExitStack, contextmanager
import json
import math
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from typing import Any, NoReturn, TypeAlias

from ._launcher import get_binary_path


_Path: TypeAlias = str | os.PathLike[str]
_Object: TypeAlias = dict[str, Any]
_Document: TypeAlias = _Path | bytes | _Object
_Rows: TypeAlias = _Path | bytes | list[_Object]
_Attachment: TypeAlias = _Document | tuple[str, _Document]


class DircueError(RuntimeError):
    """Execution failed. Treat argv, stdout and stderr as private diagnostics."""

    def __init__(self, message: str, argv: Sequence[str], returncode: int | None,
                 stdout: str, stderr: str) -> None:
        super().__init__(message)
        self.argv = tuple(argv)
        self.returncode = returncode
        self.stdout = stdout
        self.stderr = stderr

    def __reduce__(self) -> tuple[type[DircueError], tuple[object, ...]]:
        # Exception.args contains only the safe message. Worker processes
        # also need the constructor arguments when they return an exception.
        return type(self), (str(self), self.argv, self.returncode, self.stdout, self.stderr)


class DircueTimeoutError(DircueError):
    """The executable exceeded the caller's timeout."""


class DircueDecodeError(DircueError):
    """A successful process returned an invalid response."""


def _path(value: _Path) -> str:
    try:
        path = os.fspath(value)
    except (OSError, TypeError, ValueError):
        raise TypeError("expected a string path or argument") from None
    if not isinstance(path, str) or "\0" in path:
        raise ValueError("expected a string path or argument without NUL characters")
    return path


def _args(values: Sequence[_Path]) -> list[str]:
    if isinstance(values, (str, bytes)):
        raise TypeError("pass arguments as a sequence of separate values")
    return [_path(value) for value in values]


def _diagnostic(data: bytes | None) -> str:
    return (data or b"").decode("utf-8", errors="replace")


def _check_number(name: str, value: float, maximum: float) -> None:
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        raise TypeError(f"{name} must be an integer or float")
    # The range check also rejects NaN, infinities and oversized integers.
    if not 0 <= value <= maximum or math.copysign(1.0, value) < 0:
        raise ValueError(f"{name} must be finite, nonnegative and within range")


def run(args: Sequence[_Path], *, timeout: float | None = None,
        cwd: _Path | None = None, check: bool = True) -> subprocess.CompletedProcess[str]:
    """Run the bundled CLI directly. Set check=False to inspect nonzero exits."""
    if timeout is not None:
        _check_number("timeout", timeout, sys.float_info.max)
    cwd_path = None if cwd is None else _path(cwd)
    argv = [get_binary_path(), *_args(args)]
    try:
        process = subprocess.run(
            argv, shell=False, capture_output=True, check=False, timeout=timeout, cwd=cwd_path,
        )
    except subprocess.TimeoutExpired as error:
        raise DircueTimeoutError(
            "dircue timed out", argv, None, _diagnostic(error.stdout), _diagnostic(error.stderr)
        ) from None
    except (OSError, TypeError, ValueError, OverflowError):
        raise DircueError("could not start dircue", argv, None, "", "") from None

    # Capture bytes so neither implicit text decoding nor a partial JSON response
    # can mask a nonzero exit. Preserve original line endings, including on Windows.
    code = process.returncode
    if code != 0:
        stdout, stderr = _diagnostic(process.stdout), _diagnostic(process.stderr)
        if check:
            raise DircueError(f"dircue exited with status {code}", argv, code, stdout, stderr)
    else:
        stderr = _diagnostic(process.stderr)
        try:
            stdout = process.stdout.decode("utf-8")
        except UnicodeDecodeError:
            raise DircueDecodeError(
                "dircue returned invalid UTF-8", argv, code, _diagnostic(process.stdout), stderr
            ) from None
    return subprocess.CompletedProcess(argv, code, stdout, stderr)


def _invalid_response(result: subprocess.CompletedProcess[str]) -> DircueDecodeError:
    return DircueDecodeError("unexpected dircue output", result.args, result.returncode,
                             result.stdout, result.stderr)


def version(*, timeout: float | None = None, cwd: _Path | None = None) -> str:
    """Return the bundled CLI version without its program name."""
    result = run(["--version"], timeout=timeout, cwd=cwd)
    fields = result.stdout.split()
    if len(fields) != 2 or fields[0] != "dircue":
        raise _invalid_response(result)
    return fields[1]


def _reject_constant(value: str) -> NoReturn:
    # The standard decoder otherwise accepts NaN and Infinity, which JSON forbids.
    raise ValueError(f"nonfinite JSON number: {value}")


def _json(kinds: tuple[str, ...], args: list[str], paths: Sequence[_Path], extra_args: Sequence[_Path],
          timeout: float | None, cwd: _Path | None) -> _Object:
    extra = _args(extra_args)
    if "--" in extra:
        raise ValueError("extra_args cannot contain an end-of-options separator")
    if args[0] == "reconcile" and any(arg.partition("=")[0] == "--source" for arg in extra):
        raise ValueError("select live reconciliation with the source keyword")
    # The end-of-options separator also protects paths named like subcommands.
    result = run([*args, *extra, "--json", "--", *_args(paths)],
                 timeout=timeout, cwd=cwd)
    try:
        value = json.loads(result.stdout, parse_constant=_reject_constant)
    except (ValueError, RecursionError):
        raise _invalid_response(result) from None
    if not isinstance(value, dict) or value.get("kind") not in kinds:
        raise _invalid_response(result)
    return value


def _encode(value: _Object | list[_Object]) -> bytes:
    # Match the CLI encoder's compact JSON, HTML escaping and final newline.
    # Only a path or original bytes can preserve arbitrary producer formatting.
    try:
        text = json.dumps(value, ensure_ascii=False, allow_nan=False, separators=(",", ":"))
        text = (text.replace("<", "\\u003c").replace(">", "\\u003e").replace("&", "\\u0026")
                .replace("\u2028", "\\u2028").replace("\u2029", "\\u2029"))
        return (text + "\n").encode("utf-8")
    except (TypeError, ValueError, RecursionError, OverflowError):
        raise ValueError("input must be a JSON-serializable document") from None


@contextmanager
def _inputs(cwd: _Path | None, source: _Path | None = None) -> Iterator[
        Callable[[_Document | _Rows], str]]:
    """Stage in-memory inputs only. Paths remain relative to the child's cwd."""
    directory: Path | None = None
    count = 0
    with ExitStack() as stack:
        def materialize(value: _Document | _Rows) -> str:
            nonlocal directory, count
            if not isinstance(value, (bytes, dict, list)):
                return _path(value)
            if directory is None:
                try:
                    parent = Path(tempfile.gettempdir()).resolve()
                    if source is not None:
                        root = (Path("." if cwd is None else _path(cwd)) / _path(source)).resolve()
                        if parent.is_relative_to(root):
                            raise ValueError("temporary inputs must be outside the scanned source")
                except RuntimeError:
                    # Before Python 3.13, a symlink loop exposes the path in a RuntimeError.
                    raise ValueError("cannot resolve dircue input directories") from None
                directory = Path(stack.enter_context(tempfile.TemporaryDirectory(dir=parent)))
            count += 1
            path = directory / f"{count}.json"
            path.write_bytes(value if isinstance(value, bytes) else _encode(value))
            return str(path)

        try:
            yield materialize
        except OSError:
            raise OSError("could not stage dircue input") from None


def _flags(**options: _Path | None) -> list[str]:
    return [f"--{key.replace('_', '-')}={_path(value)}"
            for key, value in options.items() if value is not None]


def _scan(source: str | None, revision: str | None, tree: str | None,
          namespaces: Sequence[str], memory_limit: str | int | None,
          cpu_limit: float | None) -> list[str]:
    if memory_limit is not None and not isinstance(memory_limit, str):
        _check_number("memory_limit", memory_limit, (1 << 63) - 1)
        if not isinstance(memory_limit, int):
            raise TypeError("memory_limit must be an integer byte count or a size string")
        if 0 < memory_limit < 1 << 20:
            raise ValueError("memory_limit must be zero or at least 1 MiB")
        memory_limit = str(memory_limit)
    if cpu_limit is not None:
        _check_number("cpu_limit", cpu_limit, 1024)
    args = _flags(source=source, rev=revision, tree=tree, memory_limit=memory_limit,
                  cpu_limit=None if cpu_limit is None else str(cpu_limit))
    args.extend("--namespace=" + name for name in _args(namespaces))
    return args


_SECTIONS = {
    "projects", "metrics", "lockfiles", "assessment", "resolution-units", "targets",
    "content", "shapes", "artifacts", "files", "npm-workspace-locks", "functions", "hotspots",
}


def snapshot(path: _Path = ".", *, source: str | None = None, revision: str | None = None,
             tree: str | None = None, include: Sequence[str] = (), sections: Sequence[str] = (),
             resolution_units: bool = False, targets: bool = False, content: bool = False,
             namespaces: Sequence[str] = (), generation_contexts: _Rows | None = None,
             selection_sha256: str | None = None, cache_dir: _Path | None = None,
             memory_limit: str | int | None = None, cpu_limit: float | None = None,
             extra_args: Sequence[_Path] = (), timeout: float | None = None,
             cwd: _Path | None = None) -> _Object:
    """Capture a snapshot. Use include or sections for optional CLI observers."""
    args = ["snapshot", *_scan(source, revision, tree, namespaces, memory_limit, cpu_limit)]
    selected = {name.replace("_", "-") for name in (*_args(include), *_args(sections))}
    if not selected <= _SECTIONS:
        raise ValueError("unknown optional snapshot section")
    if resolution_units:
        selected.add("resolution-units")
    if targets:
        selected.add("targets")
    if content:
        selected.add("content")
    args.extend("--" + name for name in sorted(selected))
    args.extend(_flags(cache=cache_dir, selection_sha256=selection_sha256))
    with _inputs(cwd, path) as materialize:
        if generation_contexts is not None:
            args.extend(_flags(context_file=materialize(generation_contexts)))
        return _json(("snapshot",), args, [path], extra_args, timeout, cwd)


def compare_snapshots(base: _Document, head: _Document, *, extra_args: Sequence[_Path] = (),
                      timeout: float | None = None, cwd: _Path | None = None) -> _Object:
    """Compare saved paths, exact JSON bytes or snapshot dictionaries offline."""
    with _inputs(cwd) as materialize:
        return _json(("snapshot-comparison",), ["compare"], [materialize(base), materialize(head)],
                     extra_args, timeout, cwd)


def reconcile(snapshot: _Document, attachments: Sequence[_Attachment], *,
              bindings: _Rows | None = None, source: str | None = None,
              revision: str | None = None, tree: str | None = None,
              generation_contexts: _Rows | None = None, selection_sha256: str | None = None,
              extra_args: Sequence[_Path] = (), timeout: float | None = None,
              cwd: _Path | None = None) -> _Object:
    """Reconcile reports against saved evidence, or a live path with explicit source.

    Supply (kind, document) pairs or KIND=PATH strings. Plain documents default
    to cyclonedx-json. Use original bytes or files for exact digest assertions.
    """
    if isinstance(attachments, (str, bytes, dict)):
        raise TypeError("pass attachments as a sequence of documents")
    if not 1 <= len(attachments) <= 32:
        raise ValueError("reconciliation requires between 1 and 32 attachments")
    if source is None:
        if any(v is not None for v in (revision, tree, generation_contexts, selection_sha256)):
            raise ValueError("saved snapshots already contain their source and generation contexts")
        root = None
    elif source in ("directory", "git") and isinstance(snapshot, (str, os.PathLike)):
        root = snapshot
    else:
        raise ValueError("live reconciliation requires a directory or git source and a path")
    args = ["reconcile", *_flags(source=source, rev=revision, tree=tree, selection_sha256=selection_sha256)]
    with _inputs(cwd, root) as materialize:
        if generation_contexts is not None:
            args.extend(_flags(context_file=materialize(generation_contexts)))
        if bindings is not None:
            args.extend(_flags(bindings=materialize(bindings)))
        for item in attachments:
            report: _Document
            if isinstance(item, tuple):
                if len(item) != 2:
                    raise ValueError("attachment tuples must be (kind, document) pairs")
                kind, report = item
            elif isinstance(item, str) and item.startswith(("cyclonedx-json=", "syft-json=")):
                kind, report = item.split("=", 1)
            else:
                kind, report = "cyclonedx-json", item
            if kind not in ("cyclonedx-json", "syft-json"):
                raise ValueError("unsupported attachment kind")
            args.append(f"--attach={kind}={materialize(report)}")
        return _json(("reconciliation",), args, [materialize(snapshot)], extra_args, timeout, cwd)


def map(path: _Path = ".", *, source: str | None = None, revision: str | None = None,
        tree: str | None = None, resolution_units: bool = False, namespaces: Sequence[str] = (),
        cache_dir: _Path | None = None, memory_limit: str | int | None = None,
        cpu_limit: float | None = None, extra_args: Sequence[_Path] = (),
        timeout: float | None = None, cwd: _Path | None = None) -> _Object:
    """Map a selected source to the CLI's JSON document."""
    args = ["map", *_scan(source, revision, tree, namespaces, memory_limit, cpu_limit)]
    args.extend(_flags(cache=cache_dir))
    if resolution_units:
        args.append("--resolution-units")
    return _json(("map", "forest"), args, [path], extra_args, timeout, cwd)


def scope(path: _Path = ".", *, subtree: _Path | None = None, solution: _Path | None = None,
          base: str | None = None, head: str | None = None, source: str | None = None,
          revision: str | None = None, tree: str | None = None, namespaces: Sequence[str] = (),
          memory_limit: str | int | None = None, cpu_limit: float | None = None,
          extra_args: Sequence[_Path] = (), timeout: float | None = None,
          cwd: _Path | None = None) -> _Object:
    """Call map scope with a subtree, solution or base/head revision pair."""
    args = ["map", "scope", *_scan(source, revision, tree, namespaces, memory_limit, cpu_limit)]
    args.extend(_flags(subtree=subtree, solution=solution, base=base, head=head))
    return _json(("map_scope",), args, [path], extra_args, timeout, cwd)
