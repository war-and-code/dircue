# Python API

The v2 candidate wheels include a typed `dircue` package for Python 3.10 and newer. Install the wheel for your [platform](DISTRIBUTION.md) in the Python environment that runs your application. Before publication, use a local candidate wheel with `python -m pip install --no-index --no-deps /path/to/dircue-…whl`. After publication, use `python -m pip install 'dircue>=2,<3'` or `uv add 'dircue>=2,<3'`.

The package has no third-party runtime dependencies. Each profiling or comparison call starts the bundled executable directly with an argument list. Importing the module starts no process. The wrapper never searches `PATH` for dircue, evaluates a shell command or downloads a binary. The package includes `py.typed`. See the [v2 compatibility policy](COMPATIBILITY.md).

## Capture and compare

```python
from pathlib import Path
import dircue

root = Path("my checkout")
print(dircue.version())
current = dircue.snapshot(
    root,
    source="directory",
    sections=["projects", "lockfiles"],
    targets=True,
    content=True,
    memory_limit="512MiB",
    cpu_limit=2,
    timeout=90,
)
previous = Path("previous.json")
if previous.is_file():
    changes = dircue.compare_snapshots(previous, current)
    print(changes["kind"])
```

The JSON helpers return dictionaries matching the corresponding CLI documents. Check each section's coverage even when the call succeeds. Paths, including `cwd`, accept strings and `os.PathLike[str]` without NUL characters. Use bytes only for in-memory documents. All calls that launch a process accept `cwd` and `timeout` (seconds). Relative input paths are interpreted in the child's working directory. Timeouts apply to the subprocess. Each call buffers its output in memory.

Use finite, nonnegative numbers for timeouts and CPU limits. CPU limits can be fractional up to 1024. For memory, pass an integer byte count or a CLI size string such as `512MiB`. The minimum positive size is 1 MiB. Zero inherits the runtime setting for CPU and memory. The wrapper rejects booleans and negative zero for numeric controls before launching the process. The CLI parses size strings.

- `snapshot(path=".", …)` supports `source`, `revision`, `tree`, `namespaces`, `resolution_units`, `targets`, `content`, `generation_contexts`, `selection_sha256`, `cache_dir`, `memory_limit` and `cpu_limit`. Use `source="git", revision="HEAD"` for committed content. Keep the cache outside the scanned tree. See [snapshot controls](SNAPSHOT.md).
- `include` and `sections` are combined sequences of optional section flags. Use `projects`, `metrics`, `lockfiles`, `assessment`, `resolution-units`, `targets`, `content`, `shapes`, `artifacts`, `files`, `npm-workspace-locks`, `functions` or `hotspots`. Underscores also work. Normal CLI prerequisites apply, including explicit selection of a trusted structural worker for function or hotspot observations.
- `map(path=".", …)` builds a map with the same source, namespace, runtime and cache keywords and optional `resolution_units=True`. `scope(path=".", …)` calls `map scope` with `subtree`, `solution` or a `base` and `head` revision pair. It accepts the source, namespace and runtime keywords.
- `compare_snapshots(base, head)` performs an [offline comparison](SNAPSHOT_COMPARE.md). Either input may be a file path, original JSON bytes or a dictionary. The helper requires snapshot inputs. To compare two aggregate profiles, use `run(["compare", "--json", "--", base_path, head_path])`.
- Each JSON helper accepts `extra_args` as separate CLI arguments, for example `extra_args=["--metrics-scope=text"]` with metrics. Pass trusted flags only. The wrapper supplies `--json` and the end-of-options separator.

## Reconcile existing reports

```python
from hashlib import sha256
from pathlib import Path
import dircue

saved = Path("snapshot.json").read_bytes()
bom = Path("application.cdx.json").read_bytes()
bindings = [{
    "report_sha256": sha256(bom).hexdigest(),
    "snapshot_sha256": sha256(saved).hexdigest(),
    "member_id": "app/pom.xml",
    "scope": "all",
}]
result = dircue.reconcile(
    saved,
    [("cyclonedx-json", bom), ("syft-json", Path("inventory.syft.json"))],
    bindings=bindings,
)
print(result["summary"])
```

Only assert a member and scope when you know which inputs the report describes. Here the binding applies to the first report. An unbound report can provide evidence with weaker attribution. See [reconciliation](RECONCILE.md) for binding fields, coverage, limits and result semantics.

`reconcile(snapshot, attachments, …)` reads a saved snapshot by default. Pass 1–32 reports as a sequence of `(kind, document)` pairs, `"kind=path"` strings or plain documents (CycloneDX). A document can be a path, JSON bytes or a dictionary. Use a `Path` for a literal filename starting with `cyclonedx-json=` or `syft-json=`. For exact digest assertions, use the original bytes or files for both snapshots and reports. Serializing a dictionary can change whitespace, key order, number formatting and the final newline.

Saved snapshots already carry their generation contexts. To reconcile a live source, pass a root path and explicitly select `source="directory"` or `source="git"`. Live calls accept `revision`, `tree`, `generation_contexts` and `selection_sha256`. Both `bindings` and `generation_contexts` accept paths, JSON bytes or lists of dictionaries. In-memory documents use temporary files removed on success or failure. Keep the system temporary directory outside a live scan when supplying in-memory inputs.

## Process access and errors

`get_binary_path()` returns the absolute executable path. `version()` returns its version string. `run(args, *, timeout=None, cwd=None, check=True)` returns a `subprocess.CompletedProcess[str]` for an argument sequence such as `["capabilities", "--json"]`. Pass `check=False` only to `run` to inspect nonzero exits yourself. Check `returncode` before consuming stdout.

```python
try:
    graph = dircue.map("my checkout", resolution_units=True, timeout=60)
except dircue.DircueTimeoutError:
    print("Map exceeded its time budget")
except dircue.DircueDecodeError:
    print("Unexpected successful response")
except dircue.DircueError as error:
    print("Map failed", error.returncode)
```

The wrapper checks exit status before interpreting output. A nonzero exit raises `DircueError`, even if stdout contains valid JSON. `DircueTimeoutError` and `DircueDecodeError` inherit from `DircueError`. All three expose `returncode` (`None` for launch failure or timeout), `argv`, `stdout` and `stderr`. Treat these attributes as private because they can contain paths, credentials or project data. Exception messages omit arguments and output. Serialized exceptions, including those returned from a worker process, retain the private diagnostic attributes. Invalid Python inputs can raise `TypeError` or `ValueError` and staging failures can raise `OSError`.
