#!/usr/bin/env python3
"""Reference CycloneDX pipeline driven by saved dircue evidence.

  1. Save one dircue snapshot.
  2. Choose a generator for each unit and standalone file, and run it.
  3. Check each report against the snapshot, keep it whole, and account for every candidate.
  4. Combine the reports, have dircue audit the result, and write a portable bundle.

dircue only reads. This script starts the generators, and only the ones its
caller allows. Python 3.10+ standard library only.

  python3 orchestrate.py --out ../sbom --tool syft /path/to/checkout
"""
from __future__ import annotations

import argparse
from dataclasses import dataclass, field, replace
import json
import os
from pathlib import Path
import posixpath
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from typing import Any, Callable, Iterable
from urllib.parse import urlsplit

sys.path.insert(0, str(Path(__file__).resolve().parent))

from sbom_slices import (  # noqa: E402
    MAX_REPORT_BYTES, Check, DircueError, FingerprintCache, GeneratorResult, Slice, Subject, accept_report, assemble, audit_slices, combine,
    dircue_json, foreign_paths, json_bytes, make_slice, population_gaps, reconcile, run_dircue, saved_context, settle, sha256_bytes,
    sha256_text, snapshot_units, subject_document, unit_cache_key, unit_paths,
)

HERE = Path(__file__).resolve().parent
BUNDLE = "bundle.json"
GeneratorInvocationResult = GeneratorResult

# Called with (tool, subject id, repository-relative path, ecosystem, "unit" or the target kind).
GeneratorCallback = Callable[[str, str, str, str, str], GeneratorResult]


@dataclass(frozen=True)
class Tool:
    # static: reads files. resolver: may use the network but runs no project code. build: can run project code.
    kind: str
    # Whether a successful run resolves the whole graph. The result is still checked.
    resolves: bool = False
    # Whether this tool requires the target ecosystem's language SDK to be installed.
    needs_sdk: bool = True
    # CycloneDX spec version produced by this tool's descriptor command.
    output_spec_version: str = "1.6"
    # Exit codes that indicate the tool completed and wrote its SBOM (osv-scanner exits 1 on findings).
    ok_exit_codes: tuple[int, ...] = (0,)


TOOLS = {
    "syft": Tool("static", needs_sdk=False, output_spec_version="1.6"),
    # osv-scanner resolves Maven POM transitives over HTTP without Java/Maven (flat CycloneDX 1.7 inventory).
    "osv-scanner": Tool("resolver", resolves=False, needs_sdk=False, output_spec_version="1.7", ok_exit_codes=(0, 1)),
    "cyclonedx-gomod": Tool("resolver", resolves=True, needs_sdk=True, output_spec_version="1.6"),
    "cyclonedx-maven-plugin": Tool("build", resolves=True, needs_sdk=True, output_spec_version="1.6"),
    # cdxgen falls back to reading manifests when a build fails, so it is not trusted to have resolved everything.
    "cdxgen": Tool("build", resolves=False, needs_sdk=True, output_spec_version="1.6"),
}
_UNKNOWN_TOOL = Tool("build")
_SDK = {"maven": "java", "gradle": "java", "nuget": "dotnet", "npm": "node", "pnpm": "node", "yarn": "node", "bun": "node", "python": "python", "go": "go", "cargo": "rust"}
# go.sum is left out because it lists more modules than the build selects.
_LOCKFILES = {
    "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb", "Cargo.lock", "poetry.lock", "uv.lock",
    "pdm.lock", "Pipfile.lock", "pylock.toml", "packages.lock.json", "gradle.lockfile", "composer.lock", "Gemfile.lock",
}
_PUBLIC_HOSTS = {
    "registry.npmjs.org", "registry.yarnpkg.com", "repo.maven.apache.org", "repo1.maven.org", "plugins.gradle.org", "dl.google.com",
    "maven.google.com", "api.nuget.org", "www.nuget.org", "pypi.org", "files.pythonhosted.org", "index.crates.io", "static.crates.io",
    "crates.io", "github.com", "proxy.golang.org",
}
_REGISTRY_FAMILY = {"pnpm": "npm", "yarn": "npm", "bun": "npm", "gradle": "maven"}
# Settled by the caller's own policy, not by dircue.
_CALLER_PREREQUISITES = {"tool_available", "external_inputs"}


@dataclass
class RunnerCapabilities:
    """What this runner has and what its owner allows. The defaults allow only static inspection."""

    tools: set[str] = field(default_factory=lambda: {"syft"})
    sdks: set[str] = field(default_factory=set)
    allow_build_execution: bool = False
    private_feeds_accessible: bool = False
    exclude_paths: dict[str, str] = field(default_factory=dict)


# Stage 1: profile


def capture_snapshot(
    binary: Path,
    root: Path,
    out_path: Path,
    *,
    source: str = "git",
    rev: str | None = "HEAD",
    selection_sha256: str | None = None,
    context_file: Path | None = None,
    namespaces: Iterable[str] = (),
    artifacts: bool = True,
    extra_args: Iterable[str] = (),
) -> tuple[dict[str, Any], bytes, str]:
    args = ["snapshot", "--source", source, "--json", "--targets", "--content", "--projects", "--lockfiles"]
    if source == "git" and rev:
        args += ["--rev", rev]
    if artifacts:
        args.append("--artifacts")
    if selection_sha256:
        args += ["--selection-sha256", selection_sha256]
    if context_file:
        args += ["--context-file", str(context_file)]
    for namespace in namespaces:
        args += ["--namespace", namespace]
    code, stdout, stderr = run_dircue(binary, [*args, *extra_args, str(root)])
    if code != 0:
        raise DircueError(f"dircue snapshot failed ({code}): {stderr.strip()}")
    raw = stdout.encode("utf-8")
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_bytes(raw)
    return json.loads(stdout), raw, stderr


def stream_content_inventory(binary: Path, root: Path, *, source: str = "git", rev: str | None = "HEAD", tree_size: int = 100000, top: int = 20) -> dict[str, Any]:
    """Count every file after the snapshot's bounded path list overflowed."""
    args = ["analyze", "content", "--source", source, "--tree-size", str(tree_size), "--top", str(top), "--json"]
    return dircue_json(binary, [*args, *(["--rev", rev] if source == "git" and rev else []), str(root)])


def scoped_retry(binary: Path, root: Path, *, subtree: str | None = None, solution: str | None = None, source: str = "git", rev: str | None = "HEAD") -> dict[str, Any]:
    args = ["map", "scope", "--source", source, "--json"]
    args += ["--rev", rev] if source == "git" and rev else []
    args += ["--subtree", subtree] if subtree else []
    args += ["--solution", solution] if solution else []
    return dircue_json(binary, [*args, str(root)])


# Stage 2: route and run


def route_snapshot(binary: Path, snapshot_path: Path, descriptor_path: Path) -> dict[str, Any]:
    routes = dircue_json(binary, ["map", "route", "--descriptor", str(descriptor_path), "--json", str(snapshot_path)])
    if routes.get("report_sha256") != sha256_bytes(snapshot_path.read_bytes()) or routes.get("descriptor_sha256") != sha256_bytes(descriptor_path.read_bytes()):
        raise ValueError("routes do not belong to this snapshot and descriptor")
    if any(p.get("executable") is not False for p in routes.get("proposals") or []):
        raise ValueError("a route must never be executable")
    return routes


def _unit_requires_private_feed(snapshot: dict[str, Any], unit: dict[str, Any]) -> bool:
    """Whether the unit names an internal package or reads a registry that is not a known public one."""
    if (unit.get("namespace_evidence") or {}).get("matches"):
        return True
    family = _REGISTRY_FAMILY.get(unit["ecosystem"], unit["ecosystem"])
    inputs, root = unit_paths(unit), "" if unit["root"] == "." else unit["root"]
    for config in ((snapshot.get("profile") or {}).get("registries") or {}).get("configurations") or []:
        folder = posixpath.dirname(config["path"])
        applies = config["path"] in inputs or not folder or root == folder or root.startswith(folder + "/")
        if not applies or _REGISTRY_FAMILY.get(config["ecosystem"], config["ecosystem"]) != family:
            continue
        for declaration in config.get("declarations") or []:
            endpoint = declaration.get("endpoint")
            # An address that dircue could not read, such as a variable, counts as private too.
            if endpoint and urlsplit(endpoint.get("origin") or "").hostname not in _PUBLIC_HOSTS:
                return True
    return False


def _has_current_lockfile(snapshot: dict[str, Any], unit: dict[str, Any]) -> bool:
    if not any(posixpath.basename(p) in _LOCKFILES for p in unit_paths(unit)):
        return False
    for context in ((snapshot.get("profile") or {}).get("lockfiles") or {}).get("contexts") or []:
        if context.get("manifest_path") in (unit.get("members") or []) and any(c.get("status") == "different" for c in context.get("checks") or []):
            return False
    return True


@dataclass
class Planner:
    """Chooses generators for units in one saved snapshot."""

    snapshot: dict[str, Any]
    routes: dict[str, Any]
    caps: RunnerCapabilities
    spec_version: str = "1.6"

    def __post_init__(self) -> None:
        self.units = snapshot_units(self.snapshot)
        self.proposals: dict[str, dict[str, dict[str, Any]]] = {}
        for proposal in self.routes.get("proposals") or []:
            if proposal["state"] != "not_applicable":
                self.proposals.setdefault(proposal["unit_id"], {})[proposal["tool"]] = proposal

    def routed(self, unit_id: str) -> list[str]:
        return sorted(self.proposals.get(unit_id, {}))

    def order(self, unit_id: str) -> list[str]:
        """A current lockfile is read first. Without one, prefer graph-resolving tools, then non-executing resolvers, then builds, then static."""
        locked = _has_current_lockfile(self.snapshot, self.units[unit_id])
        if locked:
            ranks = {"static": 0, "resolver": 1, "build": 2}
            return sorted(self.routed(unit_id), key=lambda name: (ranks[TOOLS.get(name, _UNKNOWN_TOOL).kind], not TOOLS.get(name, _UNKNOWN_TOOL).resolves, name))
        def unlocked_rank(name: str) -> tuple[int, str]:
            meta = TOOLS.get(name, _UNKNOWN_TOOL)
            order_key = {
                ("resolver", True): 0,
                ("build", True): 1,
                ("resolver", False): 2,
                ("build", False): 3,
                ("static", False): 4,
            }.get((meta.kind, meta.resolves), 5)
            return (order_key, name)
        return sorted(self.routed(unit_id), key=unlocked_rank)

    def refusal(self, unit_id: str, name: str) -> str:
        """Why this runner may not use the tool here, or an empty string."""
        unit, meta = self.units[unit_id], TOOLS.get(name, _UNKNOWN_TOOL)
        if name not in self.caps.tools:
            return "tool_unavailable"
        if meta.output_spec_version > self.spec_version:
            return "output_newer_than_target_spec"
        if meta.kind == "static":
            return ""
        if meta.kind == "build" and not self.caps.allow_build_execution:
            return "build_execution_not_allowed"
        if meta.needs_sdk:
            sdk = _SDK.get(unit["ecosystem"], unit["ecosystem"])
            if sdk not in self.caps.sdks:
                return f"missing_sdk:{sdk}"
        if _unit_requires_private_feed(self.snapshot, unit) and not self.caps.private_feeds_accessible:
            return "private_feed_unavailable"
        return ""

    def doubts(self, unit_id: str, name: str) -> list[str]:
        """Prerequisites dircue could not establish. The tool may run, but nothing it says is called complete."""
        proposal = self.proposals[unit_id][name]
        unsettled = [p["name"] for p in proposal.get("prerequisites") or [] if p.get("status") != "complete" and p["name"] not in _CALLER_PREREQUISITES]
        settled = {p["name"] for p in proposal.get("prerequisites") or []} & _CALLER_PREREQUISITES
        if proposal["state"] != "proposed" and not unsettled and not settled:
            unsettled = [proposal["state"]]
        return [f"route_not_established:{name}" for name in unsettled]


def subject_for_unit(snapshot: dict[str, Any], unit: dict[str, Any], scope: str = "runtime", framework: str = "", runtime: str = "") -> Subject:
    subject = Subject(unit["id"], "unit", tuple(sorted(unit.get("members") or [])), scope, framework, runtime)
    return replace(subject, context_sha256=saved_context(snapshot, subject))


def subject_for_target(snapshot: dict[str, Any], target_id: str, scope: str = "all") -> Subject:
    subject = Subject(target_id, "target", (), scope)
    return replace(subject, context_sha256=saved_context(snapshot, subject))


def archive_doubts(entry: dict[str, Any]) -> list[str]:
    """dircue could not list everything inside this archive, so a scan of it may not be the whole story either."""
    membership = entry.get("membership") or "complete"
    return [] if membership == "complete" else [f"archive_membership_{membership}"]


def run_unit(planner: Planner, unit_id: str, invoke: GeneratorCallback, accept: Callable[[GeneratorResult], tuple[Slice | None, list[str]]]) -> tuple[Slice | None, dict[str, Any], list[GeneratorResult]]:
    """Try each allowed generator in order until one report is accepted."""
    unit = planner.units[unit_id]
    attempts: list[dict[str, Any]] = []
    results: list[GeneratorResult] = []
    gaps: list[str] = []
    piece = None
    for name in planner.order(unit_id):
        refusal = planner.refusal(unit_id, name)
        if refusal:
            attempts.append({"tool": name, "outcome": f"skipped_{refusal}"})
            if refusal != "output_newer_than_target_spec":
                gaps.append(refusal)
            continue
        result = invoke(name, unit_id, unit["root"], unit["ecosystem"], "unit")
        # A stronger tool that was skipped is a gap in whatever a weaker one reports.
        result = replace(result, gaps=(*result.gaps, *gaps), doubts=(*result.doubts, *planner.doubts(unit_id, name)))
        results.append(result)
        piece, issues = accept(result)
        if piece is not None:
            attempts.append({"tool": name, "outcome": "succeeded", "report_sha256": piece.report_sha256})
            break
        attempts.append({"tool": name, "outcome": "nonzero_exit", "exit_code": result.exit_code, "error": result.error} if result.exit_code else {"tool": name, "outcome": "rejected_output", "issues": issues})
        gaps.append(f"{name}_failed")
    row: dict[str, Any] = {
        "subject_id": unit_id, "subject_kind": "unit", "overlapping_routes": planner.routed(unit_id), "attempted_generators": attempts,
        "execution_conditions": sorted(c["kind"] if isinstance(c, dict) else c for c in unit.get("conditions") or []),
    }
    if piece is not None:
        row.update(status="handled", generator=f"{piece.tool}@{piece.tool_version}", observed_scope=piece.subject.scope, inventory=piece.inventory, graph=piece.graph, population_gaps=piece.gaps, doubts=piece.doubts)
    else:
        row.update(status="failed" if results else "unresolved", population_gaps=sorted(set(gaps)) or ["no_route"])
    return piece, row, results


def run_bounded(argv: list[str], folder: Path, env: dict[str, str], timeout: float) -> int:
    """Run a command, and stop everything it started if it overruns. Its log goes to this script's standard error."""
    with subprocess.Popen(argv, cwd=folder, env=env, stdin=subprocess.DEVNULL, stdout=2, stderr=2, start_new_session=os.name != "nt") as process:
        try:
            return process.wait(timeout)
        except BaseException:
            if os.name == "nt":
                subprocess.run(["taskkill", "/T", "/F", "/PID", str(process.pid)], capture_output=True, check=False)
            else:
                os.killpg(process.pid, signal.SIGKILL)
            raise


class CommandRunner:
    """Runs the commands in a route descriptor against an exact copy of the profiled tree.

    Static tools share one copy. Every other run gets its own, so files written
    by one build cannot appear in another report. This is not a sandbox: run it
    inside one when a tool can execute project code.
    """

    def __init__(
        self,
        repo: Path,
        snapshot: dict[str, Any],
        descriptor_path: Path,
        work_dir: Path,
        *,
        commands: dict[str, list[str]] | None = None,
        timeout: float = 900,
        pass_env: Iterable[str] = (),
    ) -> None:
        self.repo, self.snapshot, self.work, self.timeout = repo.resolve(), snapshot, work_dir.resolve(), timeout
        self.work.mkdir(parents=True, exist_ok=True)
        self.commands = commands or {}
        self.templates = json.loads(descriptor_path.read_text(encoding="utf-8"))["descriptors"]
        allowed = {"PATH", "HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "TMPDIR", "TEMP", "TMP", "SYSTEMROOT", "COMSPEC", "PATHEXT", "LANG", "LC_ALL", "JAVA_HOME", "DOTNET_ROOT", *pass_env}
        # Tokens in the caller's environment stay out unless they are named in pass_env.
        self.env = {k: v for k, v in os.environ.items() if k.upper() in {a.upper() for a in allowed}}
        self.shared: Path | None = None
        self.runs = 0

    def _export(self) -> Path:
        folder = Path(tempfile.mkdtemp(prefix="source-", dir=self.work)).resolve()
        source = (self.snapshot.get("map") or {}).get("source") or {}
        if source.get("mode") == "git":
            # The tree the snapshot recorded, whatever is checked out or modified now. For a subdirectory that is
            # its own tree, so Git must not apply the caller's location or conversions to it.
            found = subprocess.run(["git", "-C", str(self.repo), "rev-parse", "--absolute-git-dir"], check=True, capture_output=True, text=True, encoding="utf-8")
            env = {**os.environ, "GIT_DIR": found.stdout.strip(), "GIT_WORK_TREE": str(folder), "GIT_INDEX_FILE": str(self.work / f"{folder.name}.index"), "GIT_LFS_SKIP_SMUDGE": "1"}
            for args in (["read-tree", source["tree"]], ["checkout-index", "--all", "--force"]):
                subprocess.run(["git", "-c", "core.autocrlf=false", *args], cwd=folder, env=env, check=True, capture_output=True)
        else:
            shutil.copytree(self.repo, folder, symlinks=True, dirs_exist_ok=True, ignore=shutil.ignore_patterns(".git"))
        return folder

    def _command(self, template: dict[str, Any], checkout: Path, path: str, kind: str, report: Path) -> list[str]:
        target = checkout if path == "." else checkout / path
        values = {"{source}": str(checkout), "{unit_root}": str(target), "{report}": str(report)}
        argv = []
        for argument in template["argv"]:
            if kind != "unit":
                argument = argument.replace("dir:{unit_root}", ("oci-dir:" if kind == "oci_layout" else "file:") + "{unit_root}")
            for name, value in values.items():
                argument = argument.replace(name, value)
            argv.append(argument)
        if template["tool"] == "syft" and kind == "unit":
            # A directory scan would otherwise report nested units a second time.
            prefix = "" if path == "." else path + "/"
            nested = sorted({u["root"][len(prefix):] for u in snapshot_units(self.snapshot).values() if u["root"] not in (".", path) and u["root"].startswith(prefix)})
            for folder in nested:
                argv += ["--exclude", f"./{folder}/**"]
        return [*self.commands.get(template["tool"], [argv[0]]), *argv[1:]]

    def __call__(self, tool: str, subject_id: str, path: str, ecosystem: str, kind: str) -> GeneratorResult:
        template = next((t for t in self.templates if t["tool"] == tool and (kind != "unit" or ecosystem in t["ecosystems"])), None)
        if template is None:
            return GeneratorResult(tool, "unknown", 127, error="no descriptor for this tool")
        self.runs += 1
        static = TOOLS.get(tool, _UNKNOWN_TOOL).kind == "static"
        checkout = self.shared if static and self.shared else self._export()
        if static:
            self.shared = checkout
        report = Path(tempfile.mkdtemp(prefix="report-", dir=self.work)).resolve() / "sbom.json"
        argv = self._command(template, checkout, path, kind, report)
        executable = shutil.which(argv[0], path=self.env.get("PATH"))
        if executable is None:
            return GeneratorResult(tool, template["tool_version"], 127, error=f"{argv[0]} not found")
        try:
            code, error = run_bounded([executable, *argv[1:]], checkout, self.env, self.timeout), ""
        except subprocess.TimeoutExpired:
            code, error = 124, f"timed out after {self.timeout:g} seconds"
        meta = TOOLS.get(tool, _UNKNOWN_TOOL)
        ok = code in meta.ok_exit_codes
        # Some tools take a directory and choose the file name.
        files = sorted(report.glob("*.json")) if report.is_dir() else [report] if report.is_file() else []
        if ok and len(files) != 1:
            ok, code, error = False, 1, f"expected one report file, found {len(files)}"
        if ok and files[0].stat().st_size > MAX_REPORT_BYTES:
            ok, code, error = False, 1, "report is larger than dircue can audit"
        if ok:
            code = 0
        # Syft with --base-path {source} reports paths relative to the repository root;
        # osv-scanner reports full paths stripped via checkout.
        if tool == "syft":
            scan_root: str | None = ""
        elif tool == "osv-scanner":
            scan_root = None
        else:
            scan_root = "" if path == "." else path if kind == "unit" else posixpath.dirname(path)
        return GeneratorResult(
            tool, template["tool_version"], code, files[0].read_bytes() if ok else b"", scope="all" if kind != "unit" else "runtime",
            has_resolved_graph=meta.resolves, error=error,
            scan_root=scan_root, checkout=checkout.as_posix(), home=self.env.get("USERPROFILE" if os.name == "nt" else "HOME", ""),
        )


# Stage 3: keep every report whole


def merge_cyclonedx_slices(slices: list[dict[str, Any]], *, spec_version: str = "1.6", name: str = "repository") -> tuple[dict[str, Any], list[str]]:
    """Combine raw documents without a snapshot. Nothing is claimed complete."""
    pieces = []
    for item in slices:
        result = GeneratorResult(item["tool"], item["tool_version"], 0, scope=item.get("scope", "runtime"))
        pieces.append(settle(make_slice(Subject(item["subject_id"], scope=result.scope), item["doc"], result, report_sha256=item["report_sha256"]), Check()))
    doc = combine(pieces, spec_version=spec_version, name=name)
    return doc, [f"{p.subject.key}: {n}" for p in pieces for n in p.not_carried]


def file_name(subject: Subject) -> str:
    readable = "".join(c if c.isalnum() else "-" for c in subject.id)[-60:].strip("-")
    return f"{readable}-{sha256_text(subject.key)[:12]}.cdx.json"


def write_bundle(out_dir: Path, snapshot_sha: str, source_tree: str, pieces: list[Slice], raw_reports: dict[str, bytes], accounting: list[dict[str, Any]], combined: Any, combined_name: str, *, spec_version: str, timestamp: str | None, extra: dict[str, Any]) -> dict[str, Any]:
    """Write one SBOM per subject, the untouched reports and an index with relative paths."""
    for folder in ("subjects", "reports"):
        (out_dir / folder).mkdir(parents=True, exist_ok=True)
    for digest, raw in raw_reports.items():
        (out_dir / "reports" / f"{digest}.json").write_bytes(raw)
    reports = []
    for piece in sorted(pieces, key=lambda p: p.subject.key):
        subject = piece.subject
        raw = json_bytes(subject_document(piece, spec_version=spec_version, timestamp=timestamp))
        path = f"subjects/{file_name(subject)}"
        (out_dir / path).write_bytes(raw)
        reports.append({
            "path": path, "sha256": sha256_bytes(raw), "subject_id": subject.id, "subject_kind": subject.kind, "members": list(subject.members),
            "scope": subject.scope, "framework": subject.framework, "runtime": subject.runtime, "context_sha256": subject.context_sha256,
            "root_ref": subject.key, "tool": piece.tool, "tool_version": piece.tool_version, "original_report_sha256": piece.report_sha256,
            "caller_claims_resolved": piece.resolved, "inventory": piece.inventory, "graph": piece.graph,
        })
    bundle = {
        "version": 1, "snapshot": {"path": "snapshot.json", "sha256": snapshot_sha}, "source_tree": source_tree, "reports": reports,
        "combined": {"path": combined_name, "sha256": sha256_bytes(combined.raw)},
        "bindings": {"path": "bindings.json", "sha256": sha256_bytes((out_dir / "bindings.json").read_bytes())},
        "accounting": accounting, "unresolved": combined.gaps, **extra,
    }
    (out_dir / BUNDLE).write_bytes(json_bytes(bundle))
    return bundle


def read_bundle(directory: Path) -> dict[str, Any]:
    """Load a bundle and refuse it if any file changed after it was written."""
    bundle = json.loads((directory / BUNDLE).read_text(encoding="utf-8"))
    for entry in [bundle["snapshot"], bundle["combined"], bundle["bindings"], *bundle["reports"]]:
        if sha256_bytes((directory / entry["path"]).read_bytes()) != entry["sha256"]:
            raise ValueError(f"{entry['path']} does not match the bundle")
    return bundle


def audit_bundle(binary: Path, directory: Path) -> dict[str, Any]:
    """Repeat the final audit from saved files. The source checkout is not needed."""
    bundle = read_bundle(directory)
    rows = directory / bundle["bindings"]["path"]
    return reconcile(binary, directory / bundle["snapshot"]["path"], [("cyclonedx-json", directory / bundle["combined"]["path"])], rows if json.loads(rows.read_bytes()) else None)


# The whole pipeline


def ensure_disjoint_output(repo_root: Path, out_dir: Path) -> None:
    """Refuse output directories that overlap the inspected repository."""
    repo, out = repo_root.resolve(), out_dir.resolve()
    if out == repo or repo in out.parents or out in repo.parents:
        raise ValueError("output directory must be outside the repository root")


def run_pipeline(
    binary: Path,
    repo_root: Path,
    out_dir: Path,
    descriptor_path: Path,
    caps: RunnerCapabilities,
    invoke_generator: GeneratorCallback | None = None,
    *,
    source: str = "git",
    rev: str | None = "HEAD",
    selection_sha256: str | None = None,
    context_file: Path | None = None,
    namespaces: Iterable[str] = (),
    extra_snapshot_args: Iterable[str] = (),
    spec_version: str = "1.6",
    name: str = "repository",
    timestamp: str | None = None,
    commands: dict[str, list[str]] | None = None,
    timeout: float = 900,
    pass_env: Iterable[str] = (),
    cache_dir: Path | None = None,
    freshness_bucket: str = "",
) -> dict[str, Any]:
    """Run every stage. Without `invoke_generator`, run the descriptor's own commands."""
    ensure_disjoint_output(repo_root, out_dir)
    started = time.monotonic()
    out_dir.mkdir(parents=True, exist_ok=True)
    snapshot_path = out_dir / "snapshot.json"
    snapshot, snapshot_raw, stderr = capture_snapshot(binary, repo_root, snapshot_path, source=source, rev=rev, selection_sha256=selection_sha256, context_file=context_file, namespaces=namespaces, extra_args=extra_snapshot_args)
    streamed = stream_content_inventory(binary, repo_root, source=source, rev=rev) if (snapshot.get("content") or {}).get("overflow") else None
    routes = route_snapshot(binary, snapshot_path, descriptor_path)
    planner = Planner(snapshot, routes, caps, spec_version=spec_version)

    with tempfile.TemporaryDirectory(prefix="sbom-work-", ignore_cleanup_errors=True) as scratch:
        work = Path(scratch)
        invoke = invoke_generator or CommandRunner(repo_root, snapshot, descriptor_path, work / "runs", commands=commands, timeout=timeout, pass_env=pass_env)
        accounting, pieces, raw_reports, runs = _generate(binary, snapshot_path, snapshot, planner, invoke, work / "audit", spec_version)
        gaps = population_gaps(snapshot) + [gap for row in accounting for gap in _open_question(row)]
        checks = audit_slices(binary, snapshot_path, pieces, work / "audit")
    combined = assemble(binary, snapshot_path, pieces, gaps, out_dir / "merged.cdx.json", out_dir / "bindings.json", checks, spec_version=spec_version, name=name, timestamp=timestamp)
    if cache_dir is not None:
        cache = FingerprintCache(cache_dir)
        units_map = snapshot_units(snapshot)
        for piece in pieces:
            if piece.subject.kind == "unit" and piece.subject.id in units_map:
                ck = unit_cache_key(
                    snapshot, units_map[piece.subject.id], tool=piece.tool, tool_digest=piece.tool_version,
                    scope=piece.subject.scope, framework=piece.subject.framework, runtime=piece.subject.runtime,
                    context_sha256=piece.subject.context_sha256, freshness_bucket=freshness_bucket,
                )
                if ck:
                    cache.store(ck, piece, spec_version=spec_version, timestamp=timestamp)

    coverage = (snapshot.get("targets") or {}).get("coverage") or {}
    bundle = write_bundle(
        out_dir, sha256_bytes(snapshot_raw), ((snapshot.get("map") or {}).get("source") or {}).get("tree", ""), pieces, raw_reports, accounting, combined, "merged.cdx.json",
        spec_version=spec_version, timestamp=timestamp,
        extra={"omitted_and_unknown_populations": {
            "targets_omitted": coverage.get("omitted", 0),
            **{f"targets_{axis}": coverage.get(axis, "unavailable") for axis in ("enumeration", "identity", "inspection")},
            "targets_omissions": (snapshot.get("targets") or {}).get("omissions") or {},
            "resolution_omitted_manifests": ((snapshot.get("map") or {}).get("resolution_units") or {}).get("omitted_manifests", 0),
            "content_overflow": bool((snapshot.get("content") or {}).get("overflow")),
        }},
    )
    return {
        "handoff": {**bundle, "merged_sbom_sha256": bundle["combined"]["sha256"]},
        "merged_sbom": combined.doc, "reconciliation": combined.reconciliation, "problems": combined.problems, "routes": routes, "snapshot": snapshot,
        "content_stream": streamed,
        # Timings and warnings vary between runs, so they stay out of the bundle.
        "telemetry": {"external_generator_invocations": runs, "elapsed_ms": round((time.monotonic() - started) * 1000, 2), "snapshot_warnings": [line for line in stderr.splitlines() if line.strip()]},
    }


def _open_question(row: dict[str, Any]) -> list[str]:
    """What one accounting row leaves open in the finished SBOM."""
    name = row.get("path") or row["subject_id"]
    if row.get("by_caller"):
        return [f"excluded_by_policy:{name}"]
    if row["status"] not in ("failed", "unresolved") or row.get("population_gaps") == ["owning_unit_unresolved"]:
        return []  # a manifest's own unit is already listed
    return [f"unresolved:{name}"]


def _generate(binary: Path, snapshot_path: Path, snapshot: dict[str, Any], planner: Planner, invoke: GeneratorCallback, work: Path, spec_version: str) -> tuple[list[dict[str, Any]], list[Slice], dict[str, bytes], int]:
    caps, units = planner.caps, planner.units
    accounting: list[dict[str, Any]] = []
    pieces: list[Slice] = []
    raw_reports: dict[str, bytes] = {}
    runs = 0

    def keep(piece: Slice, results: list[GeneratorResult]) -> None:
        pieces.append(piece)
        raw_reports[piece.report_sha256] = results[-1].output_bytes

    for unit_id, unit in sorted(units.items()):
        excluded = caps.exclude_paths.get(unit["root"])
        if excluded is not None:
            accounting.append({"subject_id": unit_id, "subject_kind": "unit", "status": "excluded_by_policy", "rationale": excluded, "by_caller": True, "overlapping_routes": planner.routed(unit_id), "attempted_generators": []})
            continue

        def accept(result: GeneratorResult, unit: dict[str, Any] = unit) -> tuple[Slice | None, list[str]]:
            subject = subject_for_unit(snapshot, unit, result.scope, result.framework, result.runtime)
            return accept_report(binary, snapshot_path, work, subject, result, expected_paths=unit_paths(unit), foreign_paths=foreign_paths(unit["id"], units), max_spec_version=spec_version)

        piece, row, results = run_unit(planner, unit_id, invoke, accept)
        runs += len(results)
        accounting.append(row)
        if piece is not None:
            keep(piece, results)

    unit_status = {row["subject_id"]: row["status"] for row in accounting}
    entries = {e["id"]: e for e in (snapshot.get("targets") or {}).get("entries") or []}
    status: dict[str, str] = {}

    def depth(entry: dict[str, Any]) -> int:
        return 1 + depth(entries[entry["parent_archive"]]) if entry.get("parent_archive") in entries else 0

    # Containing archives come first, so a nested file is covered only by a parent that was really scanned.
    for entry in sorted(entries.values(), key=lambda e: (depth(e), e["id"])):
        target_id, path, kind = entry["id"], entry["path"], entry["kind"]
        row = {"subject_id": target_id, "path": path, "subject_kind": kind, "attempted_generators": []}
        owners = {a["unit_id"] for a in entry.get("associations") or [] if a.get("relation") == "local_input"} | {u for u, unit in units.items() if path in unit_paths(unit)}
        parent = entry.get("parent_archive")
        if path in caps.exclude_paths and not parent:
            row.update(status="excluded_by_policy", rationale=caps.exclude_paths[path], by_caller=True)
        elif parent:
            covered = status.get(parent) in ("handled", "covered") and entries.get(parent, {}).get("membership") == "complete"
            row.update({"status": "excluded_by_policy", "rationale": f"covered_by_parent_archive:{parent}"} if covered else {"status": "unresolved", "population_gaps": ["parent_archive_not_fully_scanned"]})
        elif kind == "manifest" and owners:
            handled = {unit_status.get(o) for o in owners} <= {"handled", "excluded_by_policy"}
            row.update({"status": "excluded_by_policy", "rationale": "covered_by_owning_resolution_unit"} if handled else {"status": "unresolved", "population_gaps": ["owning_unit_unresolved"]})
        elif kind == "container_definition":
            row.update(status="unresolved", population_gaps=["container_context_unknown"])
        elif kind == "manifest":
            row.update(status="unresolved", population_gaps=["unassigned_or_unmodeled_target"])
        elif "syft" not in caps.tools:
            row.update(status="unresolved", population_gaps=["tool_unavailable:syft"])
        else:
            result = invoke("syft", target_id, path, "artifact", kind)
            runs += 1
            result = replace(result, doubts=(*result.doubts, *archive_doubts(entry)))
            piece, issues = accept_report(binary, snapshot_path, work, subject_for_target(snapshot, target_id, result.scope), result, expected_paths={path}, max_spec_version=spec_version)
            if piece is None:
                row.update(status="failed", attempted_generators=[{"tool": "syft", "outcome": "nonzero_exit" if result.exit_code else "rejected_output", "issues": issues}])
            else:
                keep(piece, [result])
                row.update(status="handled", generator=f"{piece.tool}@{piece.tool_version}", observed_scope=piece.subject.scope, inventory=piece.inventory, graph=piece.graph, population_gaps=piece.gaps, doubts=piece.doubts, attempted_generators=[{"tool": "syft", "outcome": "succeeded", "report_sha256": piece.report_sha256}])
        status[target_id] = "covered" if str(row.get("rationale", "")).startswith("covered_by_parent") else row["status"]
        accounting.append(row)

    seen = {row.get("path") for row in accounting}
    for item in sorted(((snapshot.get("map") or {}).get("resolution_units") or {}).get("unassigned") or [], key=lambda i: i["path"]):
        if item["path"] not in seen:
            accounting.append({"subject_id": f"unassigned:{item['path']}", "path": item["path"], "subject_kind": item["reason"], "status": "unresolved", "population_gaps": [item["reason"]], "attempted_generators": []})
    return accounting, pieces, raw_reports, runs


# Command line


def add_generator_options(parser: argparse.ArgumentParser) -> None:
    parser.add_argument("--dircue", default="dircue", help="dircue executable")
    parser.add_argument("--descriptor", type=Path, default=HERE / "descriptors" / "all-tiers.json")
    parser.add_argument("--tool", action="append", default=[], metavar="NAME[=PATH]", help="generator this runner has (repeatable, default: syft)")
    parser.add_argument("--sdk", action="append", default=[], help="SDK this runner has, such as java or go (repeatable)")
    parser.add_argument("--allow-build-execution", action="store_true", help="allow tools that can run project code; use an isolated runner")
    parser.add_argument("--private-feeds-accessible", action="store_true", help="this runner can read the project's private registries")
    parser.add_argument("--pass-env", action="append", default=[], metavar="NAME", help="environment variable that generators may see (repeatable)")
    parser.add_argument("--exclude", action="append", default=[], metavar="PATH=REASON", help="unit root or file to leave out; repeat it in incremental runs")
    parser.add_argument("--timeout", type=float, default=900, help="seconds allowed for each generator run")
    parser.add_argument("--name", default="repository", help="name of the combined SBOM's subject")
    parser.add_argument("--spec-version", choices=("1.5", "1.6", "1.7"), default="1.6", help="CycloneDX output specification version (default: 1.6)")
    parser.add_argument("--cache-dir", type=Path, help="content-addressed per-unit SBOM cache keyed by complete dircue unit fingerprint")
    parser.add_argument("--freshness-bucket", default="", help="caller freshness window tag included in unit cache keys (for example 2026-W52)")
    parser.add_argument("--timestamp", help="timestamp to record, such as the commit time; omitted by default so that reruns match")
    parser.add_argument("--require-complete", action="store_true", help="exit 3 unless the whole document is complete")
    parser.add_argument("--out", type=Path, required=True, help="output directory, outside the checkout")


def generator_options(args: argparse.Namespace) -> tuple[Path, RunnerCapabilities, dict[str, Any]]:
    found = shutil.which(args.dircue)
    if found is None:
        raise SystemExit(f"{args.dircue} not found")
    tools = dict(item.partition("=")[::2] for item in args.tool or ["syft"])
    caps = RunnerCapabilities(tools=set(tools), sdks=set(args.sdk), allow_build_execution=args.allow_build_execution, private_feeds_accessible=args.private_feeds_accessible)
    caps.exclude_paths = {path: reason or "excluded by the caller" for path, reason in (item.partition("=")[::2] for item in args.exclude)}
    return Path(found).resolve(), caps, {"commands": {name: [path] for name, path in tools.items() if path}, "timeout": args.timeout, "pass_env": args.pass_env}


def report_and_exit_code(doc: dict[str, Any], summary: dict[str, Any], require_complete: bool) -> int:
    claim = doc["compositions"][0]["aggregate"] if doc.get("compositions") else "unknown"
    json.dump({"coverage": claim, **summary}, sys.stdout, indent=2, sort_keys=True)
    sys.stdout.write("\n")
    return 3 if require_complete and claim != "complete" else 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Generate, check and combine CycloneDX SBOMs for one repository.")
    add_generator_options(parser)
    parser.add_argument("--source", choices=("git", "directory"), default="git")
    parser.add_argument("--rev", default="HEAD")
    parser.add_argument("--namespace", action="append", default=[], help="internal package pattern, passed to dircue (repeatable)")
    parser.add_argument("--context-file", type=Path)
    parser.add_argument("repository", type=Path)
    args = parser.parse_args(argv)
    binary, caps, options = generator_options(args)
    result = run_pipeline(
        binary, args.repository, args.out, args.descriptor, caps, source=args.source, rev=args.rev, context_file=args.context_file, namespaces=args.namespace,
        spec_version=args.spec_version, name=args.name, timestamp=args.timestamp, cache_dir=args.cache_dir, freshness_bucket=args.freshness_bucket, **options,
    )
    rows = result["handoff"]["accounting"]
    summary = {"accounting": {s: sum(r["status"] == s for r in rows) for s in sorted({r["status"] for r in rows})}, "unresolved": result["handoff"]["unresolved"], "sbom": str(args.out / "merged.cdx.json"), "bundle": str(args.out / BUNDLE)}
    return report_and_exit_code(result["merged_sbom"], summary, args.require_complete)


if __name__ == "__main__":
    sys.exit(main())
