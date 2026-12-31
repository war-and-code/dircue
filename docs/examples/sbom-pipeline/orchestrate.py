#!/usr/bin/env python3
"""Reference CycloneDX pipeline driven by saved dircue evidence.

  1. Save one dircue snapshot.
  2. Choose a generator for each unit and standalone file, and run it.
  3. Check each report against the official CycloneDX schema and snapshot, keep it whole, and account for every candidate.
  4. Combine the reports, have dircue audit the result, and write and self-verify a portable bundle.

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
import re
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
    MAX_REPORT_BYTES, Check, DircueError, FingerprintCache, GeneratorResult, Slice, Subject, accept_report, assemble, audit_slices,
    clean_path, combine, default_unit_scope, dircue_json, expected_root_identities, expected_unit_frameworks, foreign_paths, json_bytes,
    make_slice, population_gaps, reconcile, redact_url_text, run_dircue, saved_contexts, settle, sha256_bytes, sha256_file, sha256_text,
    snapshot_units, subject_document, unit_cache_key, unit_paths, _all_nodes_recursive, _locations, _unit_has_verified_lockfile,
)

HERE = Path(__file__).resolve().parent
BUNDLE = "bundle.json"
RAW_GIT_MATERIALIZATION = "raw-git-tree-blobs-v1"
DIRECTORY_MATERIALIZATION = "directory-copy-v1"
GeneratorInvocationResult = GeneratorResult

# Called with (tool, subject id, repository-relative path, ecosystem, "unit" or the target kind).
GeneratorCallback = Callable[[str, str, str, str, str], GeneratorResult]


@dataclass(frozen=True)
class Tool:
    # static: offline file inspection. resolver: no project code execution; may contact feeds. build: can run project code.
    kind: str
    # Whether a successful run resolves the whole graph. The result is still checked.
    resolves: bool = False
    # Whether this tool requires the target ecosystem's language SDK to be installed.
    needs_sdk: bool = True
    # CycloneDX spec version produced by this tool's descriptor command.
    output_spec_version: str = "1.6"
    # Exit codes that indicate the tool completed and wrote its SBOM (osv-scanner exits 1 on findings).
    ok_exit_codes: tuple[int, ...] = (0,)
    # Whether this tool requires outbound network lookup permission (separate from private feed access).
    requires_network_resolver: bool = False
    # Whether this tool reads project source files in addition to manifests (requires unit Git tree binding).
    reads_source_files: bool = False


TOOLS = {
    "syft": Tool("static", needs_sdk=False, output_spec_version="1.6"),
    # osv-scanner resolves Maven POM transitives over HTTP without Java/Maven (flat CycloneDX 1.7 inventory).
    "osv-scanner": Tool("resolver", resolves=False, needs_sdk=False, output_spec_version="1.7", ok_exit_codes=(0, 1), requires_network_resolver=True),
    # cyclonedx-gomod filters modules using Go source imports (go mod why), so .go edits change its output.
    "cyclonedx-gomod": Tool("resolver", resolves=True, needs_sdk=True, output_spec_version="1.6", reads_source_files=True),
    "cyclonedx-maven-plugin": Tool("build", resolves=True, needs_sdk=True, output_spec_version="1.6"),
    # cdxgen falls back to reading manifests when a build fails, so it is not trusted to have resolved everything.
    "cdxgen": Tool("build", resolves=False, needs_sdk=True, output_spec_version="1.6"),
}
_UNKNOWN_TOOL = Tool("build")
_SDK = {"maven": "java", "gradle": "java", "nuget": "dotnet", "npm": "node", "pnpm": "node", "yarn": "node", "bun": "node", "python": "python", "go": "go", "cargo": "rust"}
_PUBLIC_HOSTS = {
    "registry.npmjs.org", "registry.yarnpkg.com", "repo.maven.apache.org", "repo1.maven.org", "plugins.gradle.org", "dl.google.com",
    "maven.google.com", "api.nuget.org", "www.nuget.org", "pypi.org", "files.pythonhosted.org", "index.crates.io", "static.crates.io",
    "crates.io", "github.com", "proxy.golang.org",
}
_REGISTRY_FAMILY = {"pnpm": "npm", "yarn": "npm", "bun": "npm", "gradle": "maven"}
# Settled by the caller's own policy, not by dircue.
_CALLER_PREREQUISITES = {"tool_available", "external_inputs"}
_PRIVACY_GO_ENV = ("GOPRIVATE", "GOPROXY", "GONOPROXY", "GONOSUMDB", "GOSUMDB", "GOTOOLCHAIN")
_PROXY_URL_ENV = ("HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy")
_NO_PROXY_ENV = ("NO_PROXY", "no_proxy")
OSV_SETUPS = ("A", "B", "C", "D")


@dataclass
class RunnerCapabilities:
    """What this runner has and what its owner allows. Defaults allow strictly offline static inspection only."""

    tools: set[str] = field(default_factory=lambda: {"syft"})
    sdks: set[str] = field(default_factory=set)
    allow_build_execution: bool = False
    allow_network_resolvers: bool = False
    allow_public_lookups: bool = False
    osv_setup: str = "A"  # A=offline (skip), B=Maven Central only, C=internal mirror only, D=public OSS defaults
    maven_registry: str = ""
    private_feeds_accessible: bool = False
    exclude_paths: dict[str, str] = field(default_factory=dict)


def _norm_rel(path: str) -> str:
    cleaned = posixpath.normpath(path.replace("\\", "/").lstrip("./"))
    return "" if cleaned in (".", "") else cleaned.strip("/")


def exclusion_reason(exclude_paths: dict[str, str], path: str) -> str | None:
    """Segment-aware subtree exclusion lookup. Matches exact paths and any descendant under an excluded directory."""
    if not exclude_paths:
        return None
    target = _norm_rel(path)
    best: tuple[int, str] | None = None
    for raw_excl, reason in exclude_paths.items():
        excl = _norm_rel(raw_excl)
        matched = False
        if not excl:
            matched = True
        elif target == excl or (target and target.startswith(excl + "/")):
            matched = True
        if matched and (best is None or len(excl) > best[0]):
            best = (len(excl), reason)
    return best[1] if best is not None else None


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
    args = ["snapshot", "--source", source, "--json", "--resolution-units", "--targets", "--content", "--projects", "--lockfiles"]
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
    inputs, root = unit_paths(unit, snapshot), "" if unit["root"] == "." else unit["root"]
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
    """Require positive matching lockfile evidence before preferring static inspection."""
    return _unit_has_verified_lockfile(snapshot, unit)


def unit_git_tree_oid(repo_root: Path, snapshot: dict[str, Any], unit_root: str) -> str:
    """Return the Git tree OID of a unit directory when profiling from Git, or empty string."""
    source = (snapshot.get("map") or {}).get("source") or {}
    tree = source.get("tree") or ""
    if source.get("mode") != "git" or not tree:
        return ""
    spec = tree if unit_root in ("", ".") else f"{tree}:{unit_root}"
    done = subprocess.run(
        ["git", "-C", str(repo_root), "rev-parse", "--verify", spec],
        capture_output=True, text=True, encoding="utf-8", check=False,
    )
    return done.stdout.strip() if done.returncode == 0 else ""


def nested_standalone_targets(snapshot: dict[str, Any], unit: dict[str, Any]) -> list[dict[str, Any]]:
    """Standalone non-manifest targets sitting inside a unit's directory tree."""
    root = unit["root"]
    prefix = "" if root in ("", ".") else root + "/"
    found = []
    for entry in (snapshot.get("targets") or {}).get("entries") or []:
        if entry.get("parent_archive") or entry.get("kind") in ("manifest", "container_definition"):
            continue
        path = entry.get("path") or ""
        if not prefix or path.startswith(prefix):
            found.append(entry)
    return sorted(found, key=lambda e: e["path"])


def snapshot_materialization_mode(snapshot: dict[str, Any]) -> str:
    source = (snapshot.get("map") or {}).get("source") or {}
    return RAW_GIT_MATERIALIZATION if source.get("mode") == "git" else DIRECTORY_MATERIALIZATION


def unit_extra_input_digests(repo_root: Path | None, snapshot: dict[str, Any], unit: dict[str, Any], tool: str) -> list[tuple[str, str]]:
    """Extra input bindings beyond dircue's manifest fingerprint (source tree for Go, nested targets for directory scans)."""
    extras: list[tuple[str, str]] = []
    meta = TOOLS.get(tool, _UNKNOWN_TOOL)
    if meta.reads_source_files:
        tree_oid = unit_git_tree_oid(repo_root, snapshot, unit["root"]) if repo_root is not None else ""
        extras.append(("unit_git_tree", tree_oid if tree_oid else "unverified:source_tree_unavailable"))
    if tool in ("syft", "cdxgen") or tool not in TOOLS:
        for entry in nested_standalone_targets(snapshot, unit):
            ident = entry.get("identity") or {}
            digest = ident.get("sha256") if ident.get("status") == "complete" else f"unverified:{ident.get('status') or 'unknown'}"
            extras.append((f"nested_target:{entry['path']}", str(digest)))
    return extras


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
                # Keep the first matching proposal deterministically per (unit_id, tool).
                self.proposals.setdefault(proposal["unit_id"], {}).setdefault(proposal["tool"], proposal)

    def routed(self, unit_id: str) -> list[str]:
        return sorted(self.proposals.get(unit_id, {}))

    def proposal(self, unit_id: str, tool: str) -> dict[str, Any] | None:
        return self.proposals.get(unit_id, {}).get(tool)

    def order(self, unit_id: str) -> list[str]:
        """Verified lockfile runs static first. Otherwise, prefer full-graph resolvers, then authorized graph builds, then flat resolvers, then static."""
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
        proposal = self.proposal(unit_id, name) or {}
        if name not in self.caps.tools:
            return "tool_unavailable"
        if meta.output_spec_version > self.spec_version:
            return "output_newer_than_target_spec"
        if meta.kind == "static":
            return ""
        # Blocked routes never enter build execution or external resolution; static fallback remains available with doubts.
        if proposal.get("state") == "blocked":
            return "route_blocked"
        # Multi-module Go workspaces (or go.work with no go.mod at unit root) need one call per module directory.
        if name == "cyclonedx-gomod":
            go_mods = [m for m in (unit.get("members") or []) if m == "go.mod" or m.endswith("/go.mod")]
            expected_mod = "go.mod" if unit["root"] in ("", ".") else f"{unit['root']}/go.mod"
            if len(go_mods) > 1 or (go_mods and expected_mod not in go_mods):
                return "multi_module_go_workspace_unsupported"
        if meta.requires_network_resolver:
            if not self.caps.allow_network_resolvers:
                return "network_resolvers_not_allowed"
            setup = (self.caps.osv_setup or "A").upper()
            if setup == "A":
                return "osv_setup_offline"
            if setup == "D" and not self.caps.allow_public_lookups:
                return "public_lookups_not_allowed"
            if setup == "C" and not self.caps.maven_registry:
                return "maven_registry_not_configured"
            # Internal packages or unknown feeds must NEVER be sent to Maven Central (Setup B) or OSV.dev/deps.dev (Setup D),
            # even when --private-feeds-accessible is set. Only Setup C (internal mirror) may handle them.
            if _unit_requires_private_feed(self.snapshot, unit):
                if setup in ("B", "D"):
                    return "private_package_public_lookup_blocked"
                if not self.caps.private_feeds_accessible:
                    return "private_feed_unavailable"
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


def subject_for_unit(snapshot: dict[str, Any], unit: dict[str, Any], scope: str | None = None, framework: str = "", runtime: str = "") -> Subject:
    eff_scope = scope or default_unit_scope(str(unit.get("ecosystem") or ""))
    subject = Subject(unit["id"], "unit", tuple(sorted(unit.get("members") or [])), eff_scope, framework, runtime)
    unit_ctx, member_ctxs = saved_contexts(snapshot, subject)
    return replace(subject, context_sha256=unit_ctx, member_contexts=member_ctxs)


def subject_for_target(snapshot: dict[str, Any], target_id: str, scope: str = "all") -> Subject:
    subject = Subject(target_id, "target", (), scope)
    unit_ctx, _ = saved_contexts(snapshot, subject)
    return replace(subject, context_sha256=unit_ctx)


def archive_doubts(entry: dict[str, Any]) -> list[str]:
    """dircue could not list everything inside this archive, so a scan of it may not be the whole story either."""
    membership = entry.get("membership") or "complete"
    return [] if membership == "complete" else [f"archive_membership_{membership}"]


def _format_conditions(unit: dict[str, Any]) -> list[dict[str, str]]:
    """Preserve dircue's real condition fields (path, code, state) without assuming legacy keys."""
    out: list[dict[str, str]] = []
    for cond in unit.get("conditions") or []:
        if isinstance(cond, dict):
            out.append({
                "path": str(cond.get("path") or ""),
                "code": str(cond.get("code") or cond.get("kind") or ""),
                "state": str(cond.get("state") or ""),
            })
        else:
            out.append({"path": "", "code": str(cond), "state": ""})
    return sorted(out, key=lambda c: (c["path"], c["code"], c["state"]))


def run_unit(
    planner: Planner,
    unit_id: str,
    invoke: GeneratorCallback,
    accept: Callable[[GeneratorResult], tuple[Slice | None, list[str]]],
    *,
    cache_lookup: Callable[[str], tuple[Slice, bytes | None] | Slice | None] | None = None,
) -> tuple[Slice | None, bytes | None, dict[str, Any], list[GeneratorResult]]:
    """Try each allowed generator in planner order (checking cache for each tool before running it).

    Returns (accepted_piece, verified_raw_bytes_for_that_piece, accounting_row, all_attempted_results).
    """
    unit = planner.units[unit_id]
    attempts: list[dict[str, Any]] = []
    results: list[GeneratorResult] = []
    gaps: list[str] = []
    piece: Slice | None = None
    accepted_raw: bytes | None = None
    for name in planner.order(unit_id):
        refusal = planner.refusal(unit_id, name)
        if refusal:
            attempts.append({"tool": name, "outcome": f"skipped_{refusal}"})
            if refusal != "output_newer_than_target_spec":
                gaps.append(refusal)
            continue
        if cache_lookup is not None:
            cached = cache_lookup(name)
            if cached is not None:
                if isinstance(cached, tuple):
                    cached_piece, cached_raw = cached
                else:
                    cached_piece, cached_raw = cached, None
                # Propagate any stronger-tool-skipped/failed gaps recorded before this fallback hit.
                if gaps:
                    cached_piece = replace(cached_piece, gaps=sorted({*cached_piece.gaps, *gaps}))
                    cached_piece = settle(cached_piece, Check())
                piece = cached_piece
                accepted_raw = cached_raw
                attempts.append({"tool": name, "outcome": "cache_hit", "report_sha256": piece.report_sha256})
                break
        result = invoke(name, unit_id, unit["root"], unit["ecosystem"], "unit")
        # A stronger tool that was skipped or failed is a gap in whatever a weaker one reports.
        result = replace(result, gaps=(*result.gaps, *gaps), doubts=(*result.doubts, *planner.doubts(unit_id, name)))
        results.append(result)
        piece, issues = accept(result)
        if piece is not None:
            accepted_raw = result.output_bytes
            attempts.append({
                "tool": name, "outcome": "succeeded", "report_sha256": piece.report_sha256,
                "exit_code": result.raw_exit_code if result.raw_exit_code is not None else result.exit_code,
            })
            break
        attempts.append(
            {"tool": name, "outcome": "nonzero_exit", "exit_code": result.raw_exit_code if result.raw_exit_code is not None else result.exit_code, "error": result.error}
            if result.exit_code
            else {"tool": name, "outcome": "rejected_output", "issues": issues}
        )
        gaps.append(f"{name}_failed")
    row: dict[str, Any] = {
        "subject_id": unit_id,
        "subject_kind": "unit",
        "overlapping_routes": planner.routed(unit_id),
        "attempted_generators": attempts,
        "execution_conditions": _format_conditions(unit),
    }
    if piece is not None:
        row.update(status="handled", generator=f"{piece.tool}@{piece.tool_version}", observed_scope=piece.subject.scope, inventory=piece.inventory, graph=piece.graph, population_gaps=piece.gaps, doubts=piece.doubts)
    else:
        row.update(status="failed" if results else "unresolved", population_gaps=sorted(set(gaps)) or ["no_route"])
    return piece, accepted_raw, row, results


def run_bounded(argv: list[str], folder: Path, env: dict[str, str], timeout: float) -> int:
    """Run a command in an isolated working directory, and stop its process group on timeout."""
    with subprocess.Popen(argv, cwd=folder, env=env, stdin=subprocess.DEVNULL, stdout=2, stderr=2, start_new_session=os.name != "nt") as process:
        try:
            return process.wait(timeout)
        except BaseException:
            if os.name == "nt":
                subprocess.run(["taskkill", "/T", "/F", "/PID", str(process.pid)], capture_output=True, check=False)
            else:
                os.killpg(process.pid, signal.SIGKILL)
            raise


def _has_url_credentials(value: str) -> bool:
    try:
        parts = urlsplit(value)
    except ValueError:
        return True
    return parts.username is not None or parts.password is not None


def _raw_git_blob_export(repo: Path, tree_oid: str, folder: Path) -> None:
    """Materialize exact raw Git tree blob bytes directly from Git ODB without .gitattributes CRLF or smudge filters."""
    ls = subprocess.run(
        ["git", "-C", str(repo), "ls-tree", "-r", "-z", "--full-tree", tree_oid],
        capture_output=True, check=True,
    )
    entries: list[tuple[str, str, str, str]] = []
    for raw_rec in ls.stdout.split(b"\x00"):
        if not raw_rec:
            continue
        header, _, rel_bytes = raw_rec.partition(b"\t")
        if not rel_bytes:
            continue
        mode, obj_type, oid = header.decode("ascii").split(" ", 2)
        if obj_type != "blob":
            continue
        rel = rel_bytes.decode("utf-8", errors="surrogateescape")
        cleaned = clean_path(rel)
        if not cleaned:
            continue
        entries.append((mode, oid, cleaned, rel))
    if not entries:
        return
    req = ("\n".join(oid for _, oid, _, _ in entries) + "\n").encode("ascii")
    proc = subprocess.run(
        ["git", "-C", str(repo), "cat-file", "--batch"],
        input=req, capture_output=True, check=True,
    )
    buf = memoryview(proc.stdout)
    pos = 0
    root_resolved = folder.resolve()
    for mode, expected_oid, cleaned, _ in entries:
        nl = proc.stdout.index(b"\n", pos)
        meta_line = bytes(buf[pos:nl]).decode("ascii")
        pos = nl + 1
        parts = meta_line.split(" ")
        if len(parts) != 3 or parts[1] != "blob":
            raise RuntimeError(f"unexpected git cat-file header for {expected_oid}: {meta_line}")
        size = int(parts[2])
        payload = bytes(buf[pos:pos + size])
        pos += size + 1  # trailing LF after blob payload
        target = folder / cleaned
        target.parent.mkdir(parents=True, exist_ok=True)
        if mode == "120000":
            link_target = payload.decode("utf-8", errors="surrogateescape")
            # Only create symlinks whose resolved destination stays confined within the exported tree.
            candidate = (target.parent / link_target).resolve()
            if candidate == root_resolved or root_resolved in candidate.parents:
                if target.exists() or target.is_symlink():
                    target.unlink()
                os.symlink(link_target, target)
            continue
        target.write_bytes(payload)
        if mode == "100755" and os.name != "nt":
            os.chmod(target, 0o755)


class CommandRunner:
    """Runs descriptor commands against a raw-blob exported copy of the profiled tree.

    Security defaults:
      - Allocates a fresh isolated empty working directory and fresh empty HOME/XDG_CONFIG_HOME
        for EVERY generator invocation (unless --tool-home is explicitly provided), so neither
        repository-local config files nor artifacts left by an earlier attempt can leak across runs.
      - Materializes Git snapshots via raw Git blob reads (git ls-tree + git cat-file --batch),
        bypassing .gitattributes CRLF and smudge filters so scanned bytes equal dircue's hashed bytes.
      - Refuses implicit credential-bearing proxy variables (HTTP(S)_PROXY with userinfo) unless
        explicitly opted in via --pass-env, and preserves Go module/toolchain controls (GOPRIVATE,
        GOPROXY, GONOPROXY, GONOSUMDB, GOSUMDB, GOTOOLCHAIN).
      - Forces SYFT_GOLANG_USE_PACKAGES_LIB=false and SYFT_CHECK_FOR_APP_UPDATE=false so
        Syft stays strictly offline and never invokes `go`.
    """

    def __init__(
        self,
        repo: Path,
        snapshot: dict[str, Any],
        descriptor: Path,
        work: Path,
        *,
        commands: dict[str, list[str]] | None = None,
        timeout: float = 900,
        pass_env: Iterable[str] = (),
        caps: RunnerCapabilities | None = None,
        tool_home: Path | None = None,
        routes: dict[str, Any] | None = None,
    ) -> None:
        self.repo, self.snapshot, self.work, self.timeout = repo.resolve(), snapshot, work.resolve(), timeout
        self.caps = caps or RunnerCapabilities()
        self.templates = json.loads(descriptor.read_text(encoding="utf-8"))["descriptors"]
        self.templates_by_id = {t["id"]: t for t in self.templates if "id" in t}
        self.routes = routes or {}
        self.commands = commands or {}
        self.work.mkdir(parents=True, exist_ok=True)
        self.explicit_tool_home = tool_home.resolve() if tool_home is not None else None
        if self.explicit_tool_home is not None:
            self.explicit_tool_home.mkdir(parents=True, exist_ok=True)
        self.syft_config = self.work / "syft-locked.yaml"
        self.syft_config.write_text("check-for-app-update: false\ngolang:\n  use-packages-lib: false\n", encoding="utf-8")
        self.osv_config = self.work / "osv-empty.toml"
        self.osv_config.write_text("# Locked empty config so repo-local osv-scanner.toml is ignored.\n", encoding="utf-8")
        explicit_pass = set(pass_env)
        keep = {"PATH", "TMPDIR", "TEMP", "TMP", "SYSTEMROOT", "COMSPEC", "PATHEXT", "WINDIR", "SSL_CERT_FILE", "SSL_CERT_DIR", *_PRIVACY_GO_ENV, *_NO_PROXY_ENV, *explicit_pass}
        self.base_env = {name: os.environ[name] for name in keep if name in os.environ}
        for proxy_var in _PROXY_URL_ENV:
            val = os.environ.get(proxy_var)
            if not val:
                continue
            if proxy_var in explicit_pass:
                self.base_env[proxy_var] = val
            elif _has_url_credentials(val):
                print(f"warning: withholding credential-bearing proxy env {proxy_var} ({redact_url_text(val)})", file=sys.stderr)
            else:
                self.base_env[proxy_var] = val
        self.base_env["SYFT_GOLANG_USE_PACKAGES_LIB"] = "false"
        self.base_env["SYFT_CHECK_FOR_APP_UPDATE"] = "false"
        self.shared: Path | None = None
        self.runs = 0
        self._file_digest_cache: dict[str, str] = {}
        self.materialization_mode = snapshot_materialization_mode(snapshot)

    def _template_for(self, tool: str, subject_id: str, ecosystem: str, kind: str) -> dict[str, Any] | None:
        if kind == "unit":
            for prop in self.routes.get("proposals") or []:
                if prop.get("unit_id") == subject_id and prop.get("tool") == tool and prop.get("state") != "not_applicable":
                    tid = prop.get("descriptor_id")
                    if tid in self.templates_by_id:
                        return self.templates_by_id[tid]
        return next((t for t in self.templates if t["tool"] == tool and (kind != "unit" or ecosystem in t["ecosystems"])), None)

    def _export(self) -> Path:
        folder = Path(tempfile.mkdtemp(prefix="tree-", dir=self.work)).resolve()
        source = (self.snapshot.get("map") or {}).get("source") or {}
        if source.get("mode") == "git":
            _raw_git_blob_export(self.repo, source["tree"], folder)
        else:
            shutil.copytree(self.repo, folder, symlinks=True, dirs_exist_ok=True, ignore=shutil.ignore_patterns(".git"))
        return folder

    def _adjusted_template_argv(self, template: dict[str, Any], path: str, kind: str) -> list[str]:
        """Return normalized placeholder argv reflecting active setup, config locking, and exclusions."""
        tool = template["tool"]
        argv = []
        for argument in template["argv"]:
            if kind != "unit":
                argument = argument.replace("dir:{unit_root}", ("oci-dir:" if kind == "oci_layout" else "file:") + "{unit_root}")
            argv.append(argument)
        if tool == "syft":
            argv += ["--config", "{syft_config}"]
            if kind == "unit":
                prefix = "" if path in ("", ".") else path + "/"
                nested_units = {u["root"][len(prefix):] for u in snapshot_units(self.snapshot).values() if u["root"] not in (".", path) and u["root"].startswith(prefix)}
                excl_globs: set[str] = {f"./{folder}/**" for folder in nested_units}
                # Exclude caller-excluded subtrees/files lying inside this unit directory.
                for raw_excl in self.caps.exclude_paths:
                    excl = _norm_rel(raw_excl)
                    if not excl or excl == _norm_rel(path):
                        continue
                    if not prefix or excl.startswith(prefix):
                        rel = excl[len(prefix):] if prefix else excl
                        excl_globs.add(f"./{rel}")
                        excl_globs.add(f"./{rel}/**")
                # Exclude independently inventoried standalone artifacts (loose JARs, archives, binaries).
                for entry in (self.snapshot.get("targets") or {}).get("entries") or []:
                    if entry.get("parent_archive") or entry.get("kind") in ("manifest", "container_definition"):
                        continue
                    epath = entry.get("path") or ""
                    if not prefix or epath.startswith(prefix):
                        rel = epath[len(prefix):] if prefix else epath
                        excl_globs.add(f"./{rel}")
                for glob_pat in sorted(excl_globs):
                    argv += ["--exclude", glob_pat]
        elif tool == "osv-scanner":
            setup = (self.caps.osv_setup or "B").upper()
            if setup == "D":
                argv = [a for a in argv if a not in ("--offline-vulnerabilities", "--data-source=native", "--x-disable-plugins=vulnmatch/osvlocal")]
                argv += ["--data-source=deps.dev"]
            elif setup == "C" and self.caps.maven_registry:
                argv += [f"--maven-registry={self.caps.maven_registry}"]
            argv += ["--config", "{osv_config}"]
        return argv

    def _expand_argv(self, norm_argv: list[str], tool: str, checkout: Path, path: str, report: Path) -> list[str]:
        target = checkout if path == "." else checkout / path
        values = {
            "{source}": str(checkout),
            "{unit_root}": str(target),
            "{report}": str(report),
            "{syft_config}": str(self.syft_config),
            "{osv_config}": str(self.osv_config),
        }
        expanded = []
        for argument in norm_argv:
            for name, value in values.items():
                argument = argument.replace(name, value)
            expanded.append(argument)
        return [*self.commands.get(tool, [expanded[0]]), *expanded[1:]]

    def _file_sha256(self, path_str: str) -> str:
        digest = self._file_digest_cache.get(path_str)
        if digest is None:
            digest = sha256_file(Path(path_str))
            self._file_digest_cache[path_str] = digest
        return digest

    def _is_code_payload(self, path: Path) -> bool:
        code_exts = {".py", ".sh", ".bash", ".zsh", ".jar", ".war", ".js", ".mjs", ".cjs", ".rb", ".pl", ".bat", ".cmd", ".ps1", ".exe", ".dll", ".so", ".dylib"}
        if path.suffix.lower() in code_exts:
            return True
        try:
            return bool(path.stat().st_mode & 0o111)
        except OSError:
            return False

    def _composite_tool_digest(self, tool: str, resolved_exe: str, descriptor_version: str) -> str:
        """Bind resolved executable bytes, any code/executable wrapper payloads, and descriptor version."""
        parts: list[Any] = [
            "dircue-tool-digest-v2",
            self._file_sha256(resolved_exe),
            descriptor_version,
        ]
        # Hash code/executable command prefix arguments (e.g., [python3, wrapper.py]) without hashing mutable log/counter files.
        prefix_args = self.commands.get(tool, [])[1:]
        file_parts: list[list[str]] = []
        for arg in prefix_args:
            p = Path(arg)
            if p.is_file() and self._is_code_payload(p):
                file_parts.append([p.name, self._file_sha256(str(p.resolve()))])
            else:
                file_parts.append(["arg", redact_url_text(str(arg))])
        # If the executable itself is a tiny shell/batch wrapper script (<= 4 KiB), also hash quoted code payloads it invokes.
        exe_path = Path(resolved_exe)
        try:
            if exe_path.stat().st_size <= 4096:
                raw_text = exe_path.read_bytes()
                if raw_text.startswith((b"#!", b"@")):
                    for token in re.findall(r'"([^"]+)"', raw_text.decode("utf-8", errors="ignore")):
                        tp = Path(token)
                        if tp.is_file() and str(tp.resolve()) != resolved_exe and self._is_code_payload(tp):
                            file_parts.append(["wrapped:" + tp.name, self._file_sha256(str(tp.resolve()))])
        except OSError:
            pass
        parts.append(file_parts)
        return sha256_bytes(json_bytes(parts))

    def tool_identity(self, tool: str, subject_id: str, path: str, ecosystem: str, kind: str) -> tuple[str, tuple[str, ...], str]:
        """Return (composite_tool_digest, normalized_argv, osv_setup) for cache keying and provenance."""
        template = self._template_for(tool, subject_id, ecosystem, kind)
        if template is None:
            return "", (), ""
        norm_argv = self._adjusted_template_argv(template, path, kind)
        cmd0 = self.commands.get(tool, [norm_argv[0]])[0]
        exe = shutil.which(cmd0, path=self.base_env.get("PATH"))
        if exe is None:
            return "", tuple(redact_url_text(a) for a in norm_argv), self.caps.osv_setup.upper() if tool == "osv-scanner" else ""
        resolved_exe = str(Path(exe).resolve())
        digest = self._composite_tool_digest(tool, resolved_exe, str(template.get("tool_version") or ""))
        return digest, tuple(redact_url_text(a) for a in norm_argv), self.caps.osv_setup.upper() if tool == "osv-scanner" else ""

    def __call__(self, tool: str, subject_id: str, path: str, ecosystem: str, kind: str) -> GeneratorResult:
        template = self._template_for(tool, subject_id, ecosystem, kind)
        if template is None:
            return GeneratorResult(tool, "unknown", 127, error="no descriptor for this tool", raw_exit_code=127)
        self.runs += 1
        meta = TOOLS.get(tool, _UNKNOWN_TOOL)
        static = meta.kind == "static"
        checkout = self.shared if static and self.shared else self._export()
        if static:
            self.shared = checkout
        # Per-attempt isolated working directory and HOME so state never leaks between consecutive invocations.
        attempt_cwd = Path(tempfile.mkdtemp(prefix="cwd-", dir=self.work)).resolve()
        attempt_home = self.explicit_tool_home or Path(tempfile.mkdtemp(prefix="home-", dir=self.work)).resolve()
        attempt_env = {
            **self.base_env,
            "HOME": str(attempt_home),
            "XDG_CONFIG_HOME": str(attempt_home / ".config"),
        }
        if os.name == "nt":
            attempt_env["USERPROFILE"] = str(attempt_home)
        report = Path(tempfile.mkdtemp(prefix="report-", dir=self.work)).resolve() / "sbom.json"
        norm_argv = self._adjusted_template_argv(template, path, kind)
        argv = self._expand_argv(norm_argv, tool, checkout, path, report)
        executable = shutil.which(argv[0], path=attempt_env.get("PATH"))
        if executable is None:
            return GeneratorResult(tool, template["tool_version"], 127, error=f"{argv[0]} not found", raw_exit_code=127)
        resolved_exe = str(Path(executable).resolve())
        tool_digest = self._composite_tool_digest(tool, resolved_exe, str(template.get("tool_version") or ""))
        try:
            raw_code = run_bounded([resolved_exe, *argv[1:]], attempt_cwd, attempt_env, self.timeout)
            code, error = raw_code, ""
        except subprocess.TimeoutExpired:
            raw_code, code, error = 124, 124, f"timed out after {self.timeout:g} seconds"
        ok = code in meta.ok_exit_codes
        files = sorted(report.glob("*.json")) if report.is_dir() else [report] if report.is_file() else []
        if ok and len(files) != 1:
            ok, code, error = False, 1, f"expected one report file, found {len(files)}"
        if ok and files[0].stat().st_size > MAX_REPORT_BYTES:
            ok, code, error = False, 1, "report is larger than dircue can audit"
        if ok:
            code = 0
        if tool == "syft":
            scan_root: str | None = ""
        elif tool == "osv-scanner":
            scan_root = None
        else:
            scan_root = "" if path == "." else path if kind == "unit" else posixpath.dirname(path)
        scope = "all" if kind != "unit" else default_unit_scope(ecosystem)
        osv_setup = self.caps.osv_setup.upper() if tool == "osv-scanner" else ""
        return GeneratorResult(
            tool, template["tool_version"], code, files[0].read_bytes() if ok else b"", scope=scope,
            has_resolved_graph=meta.resolves, error=error,
            scan_root=scan_root, checkout=checkout.as_posix(), home=str(attempt_home),
            tool_digest=tool_digest, normalized_argv=tuple(redact_url_text(a) for a in norm_argv), osv_setup=osv_setup,
            raw_exit_code=raw_code,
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


def _parse_archive_chain(location: str) -> list[str]:
    """Explicitly parse archive location separators ('!/' and ':') into normalized chain segments."""
    norm = location.replace("\\", "/")
    # Do not confuse Windows drive prefixes (C:/...) with archive separators.
    raw_parts = re.split(r"!/|:", norm)
    chain: list[str] = []
    for part in raw_parts:
        cleaned = clean_path(part.lstrip("/"))
        if not cleaned:
            return []
        chain.append(cleaned)
    return chain


def _expected_archive_chain(child_entry: dict[str, Any], parent_entry: dict[str, Any], entries: dict[str, dict[str, Any]] | None = None) -> list[str]:
    """Reconstruct the full normalized [outer_archive, ..., member_path] chain for a nested target."""
    chain: list[str] = []
    cur: dict[str, Any] | None = child_entry
    seen: set[str] = set()
    while cur is not None:
        cid = str(cur.get("id") or "")
        if cid in seen:
            break
        seen.add(cid)
        cpath = str(cur.get("path") or "")
        cleaned = clean_path(cpath.lstrip("/"))
        if not cleaned:
            return []
        chain.append(cleaned)
        pid = cur.get("parent_archive")
        if not pid:
            break
        if entries and pid in entries:
            cur = entries[pid]
        elif parent_entry and (parent_entry.get("id") == pid or cur is child_entry):
            cur = parent_entry
            parent_entry = {}
        else:
            return []
    chain.reverse()
    return chain


def _parent_slice_has_child_evidence(
    parent_slice: Slice | None,
    child_entry: dict[str, Any],
    parent_entry: dict[str, Any],
    entries: dict[str, dict[str, Any]] | None = None,
) -> bool:
    """Confirm the parent archive's SBOM contains exact evidence matching enclosing archive AND full normalized member chain."""
    if parent_slice is None or not parent_slice.components:
        return False
    expected_chain = _expected_archive_chain(child_entry, parent_entry, entries)
    if len(expected_chain) < 2:
        return False
    for node in _all_nodes_recursive([parent_slice.root, *parent_slice.components]):
        for loc in _locations(node):
            parsed = _parse_archive_chain(loc)
            if len(parsed) >= len(expected_chain) and parsed[:len(expected_chain)] == expected_chain:
                return True
    return False


def _default_required_configurations(pieces: list[Slice], accounting: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Derive a default required_configurations ledger from delivered pieces and unresolved accounting rows."""
    seen: dict[tuple[str, str, str, str], dict[str, Any]] = {}
    for p in sorted(pieces, key=lambda s: s.subject.key):
        key = (p.subject.id, p.subject.scope, p.subject.framework, p.subject.runtime)
        seen[key] = {
            "subject_id": p.subject.id,
            "subject_kind": p.subject.kind,
            "scope": p.subject.scope,
            "framework": p.subject.framework,
            "runtime": p.subject.runtime,
            "status": "handled",
        }
    for row in accounting:
        sid = str(row.get("subject_id") or "")
        st = str(row.get("status") or row.get("action") or "")
        if not sid or st in ("handled", "carry_forward_unit", "regenerate_unit", "cache_hit_unit", "carry_forward_standalone_target", "scan_standalone_target", "retire_removed_unit", "remove_standalone_target"):
            continue
        if any(k[0] == sid for k in seen):
            continue
        key = (sid, str(row.get("observed_scope") or ""), str(row.get("framework") or ""), str(row.get("runtime") or ""))
        seen[key] = {
            "subject_id": sid,
            "subject_kind": str(row.get("subject_kind") or "unit"),
            "scope": key[1],
            "framework": key[2],
            "runtime": key[3],
            "status": "excluded" if "exclude" in st or "covered_by_parent" in st else "unresolved",
        }
    return [seen[k] for k in sorted(seen)]


def write_bundle(
    out_dir: Path,
    snapshot_sha: str,
    source_tree: str,
    pieces: list[Slice],
    raw_reports: dict[str, bytes],
    accounting: list[dict[str, Any]],
    combined: Any,
    combined_name: str,
    *,
    spec_version: str,
    timestamp: str | None,
    extra: dict[str, Any],
    required_configurations: list[dict[str, Any]] | None = None,
) -> dict[str, Any]:
    """Write one SBOM per subject, untouched raw reports, a hash-checked index, and self-verify with read_bundle."""
    for folder in ("subjects", "reports"):
        (out_dir / folder).mkdir(parents=True, exist_ok=True)
    for digest, raw in raw_reports.items():
        if sha256_bytes(raw) != digest:
            raise ValueError(f"raw report bytes do not match recorded sha256 {digest}")
        (out_dir / "reports" / f"{digest}.json").write_bytes(raw)
    reports = []
    for piece in sorted(pieces, key=lambda p: p.subject.key):
        subject = piece.subject
        raw = json_bytes(subject_document(piece, spec_version=spec_version, timestamp=timestamp))
        path = f"subjects/{file_name(subject)}"
        (out_dir / path).write_bytes(raw)
        orig_sha = piece.report_sha256
        orig_path = f"reports/{orig_sha}.json" if orig_sha in raw_reports else ""
        prov = {
            "origin_snapshot_sha256": piece.provenance.get("origin_snapshot_sha256") or snapshot_sha,
            "origin_source_tree": piece.provenance.get("origin_source_tree") or source_tree,
            "original_report_sha256": orig_sha,
            "original_report_path": orig_path,
            "tool": piece.tool,
            "tool_version": piece.tool_version,
            "descriptor_tool_version": piece.provenance.get("descriptor_tool_version") or piece.tool_version,
            "tool_digest": piece.provenance.get("tool_digest", ""),
            "normalized_argv": list(piece.provenance.get("normalized_argv") or ()),
            "osv_setup": piece.provenance.get("osv_setup", ""),
            "extra_input_digests": [list(p) for p in piece.provenance.get("extra_input_digests") or ()],
            "freshness_bucket": piece.provenance.get("freshness_bucket", ""),
            "materialization_mode": piece.provenance.get("materialization_mode", ""),
            "exit_code": piece.provenance.get("exit_code", 0),
        }
        reports.append({
            "path": path, "sha256": sha256_bytes(raw), "subject_id": subject.id, "subject_kind": subject.kind, "members": list(subject.members),
            "scope": subject.scope, "framework": subject.framework, "runtime": subject.runtime, "context_sha256": subject.context_sha256,
            "member_contexts": [list(p) for p in subject.member_contexts],
            "root_ref": subject.key, "tool": piece.tool, "tool_version": piece.tool_version, "original_report_sha256": orig_sha,
            "original_report_path": orig_path, "generation_record": prov,
            "caller_claims_resolved": piece.resolved, "inventory": piece.inventory, "graph": piece.graph,
        })
    req_cfgs = required_configurations if required_configurations is not None else _default_required_configurations(pieces, accounting)
    bundle = {
        "version": 2, "snapshot": {"path": "snapshot.json", "sha256": snapshot_sha}, "source_tree": source_tree, "reports": reports,
        "combined": {"path": combined_name, "sha256": sha256_bytes(combined.raw)},
        "bindings": {"path": "bindings.json", "sha256": sha256_bytes((out_dir / "bindings.json").read_bytes())},
        "required_configurations": req_cfgs,
        "accounting": accounting, "unresolved": combined.gaps, **extra,
    }
    (out_dir / BUNDLE).write_bytes(json_bytes(bundle))
    # Self-verify every promised file and raw original before returning success.
    return read_bundle(out_dir)


def _confined_bundle_file(directory: Path, rel: str) -> Path:
    cleaned = clean_path(rel)
    if not cleaned:
        raise ValueError(f"bundle path escapes bundle directory: {rel!r}")
    root = directory.resolve()
    target = (root / cleaned).resolve()
    if root not in target.parents:
        raise ValueError(f"bundle path escapes bundle directory: {rel!r}")
    return target


def read_bundle(directory: Path) -> dict[str, Any]:
    """Load a bundle and refuse it if any promised file is missing, outside the bundle, or altered."""
    root = directory.resolve()
    bundle = json.loads((root / BUNDLE).read_text(encoding="utf-8"))
    for entry in [bundle["snapshot"], bundle["combined"], bundle["bindings"], *bundle["reports"]]:
        target = _confined_bundle_file(root, str(entry["path"]))
        if not target.is_file() or sha256_bytes(target.read_bytes()) != entry["sha256"]:
            raise ValueError(f"{entry['path']} does not match the bundle")
    for entry in bundle["reports"]:
        orig_path = entry.get("original_report_path") or (entry.get("generation_record") or {}).get("original_report_path") or ""
        orig_sha = entry.get("original_report_sha256") or ""
        if orig_path:
            target = _confined_bundle_file(root, str(orig_path))
            if not target.is_file() or sha256_bytes(target.read_bytes()) != orig_sha:
                raise ValueError(f"{orig_path} does not match its recorded original_report_sha256")
    return bundle


def audit_bundle(binary: Path, directory: Path) -> dict[str, Any]:
    """Repeat the final audit from saved files. The source checkout is not needed."""
    bundle = read_bundle(directory)
    rows = directory / bundle["bindings"]["path"]
    return reconcile(binary, directory / bundle["snapshot"]["path"], [("cyclonedx-json", directory / bundle["combined"]["path"])], rows if json.loads(rows.read_bytes()) else None)


# The whole pipeline


def ensure_disjoint_output(repo_root: Path, out_dir: Path, *, require_empty: bool = False, other_paths: Iterable[Path] = ()) -> None:
    """Refuse output directories that overlap the inspected repository (or cache/base) or contain stale files."""
    out = out_dir.resolve()
    for other in (repo_root, *other_paths):
        ref = other.resolve()
        if out == ref or ref in out.parents or out in ref.parents:
            raise ValueError("output directory must be outside the repository root and other input/cache directories")
    if require_empty and out.exists() and any(out.iterdir()):
        raise ValueError("output directory must be empty so stale subject files cannot survive")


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
    tool_home: Path | None = None,
    cache_dir: Path | None = None,
    cache_read_only: bool = False,
    freshness_bucket: str = "",
    require_empty_out: bool = True,
) -> dict[str, Any]:
    """Run every stage. Without `invoke_generator`, run the descriptor's own commands."""
    other_disjoint = [cache_dir] if cache_dir is not None else []
    ensure_disjoint_output(repo_root, out_dir, require_empty=require_empty_out, other_paths=other_disjoint)
    if cache_dir is not None:
        ensure_disjoint_output(repo_root, cache_dir, require_empty=False)
    started = time.monotonic()
    out_dir.mkdir(parents=True, exist_ok=True)
    snapshot_path = out_dir / "snapshot.json"
    snapshot, snapshot_raw, stderr = capture_snapshot(binary, repo_root, snapshot_path, source=source, rev=rev, selection_sha256=selection_sha256, context_file=context_file, namespaces=namespaces, extra_args=extra_snapshot_args)
    snapshot_sha = sha256_bytes(snapshot_raw)
    source_tree = ((snapshot.get("map") or {}).get("source") or {}).get("tree", "")
    mat_mode = snapshot_materialization_mode(snapshot)
    streamed = stream_content_inventory(binary, repo_root, source=source, rev=rev) if (snapshot.get("content") or {}).get("overflow") else None
    routes = route_snapshot(binary, snapshot_path, descriptor_path)
    planner = Planner(snapshot, routes, caps, spec_version=spec_version)

    with tempfile.TemporaryDirectory(prefix="sbom-work-", ignore_cleanup_errors=True) as scratch:
        work = Path(scratch)
        cmd_runner = CommandRunner(repo_root, snapshot, descriptor_path, work / "runs", commands=commands, timeout=timeout, pass_env=pass_env, caps=caps, tool_home=tool_home, routes=routes)
        invoke = invoke_generator or cmd_runner
        cache = FingerprintCache(cache_dir, read_only=cache_read_only) if cache_dir is not None else None
        accounting, pieces, raw_reports, runs = _generate(
            binary, repo_root, snapshot_path, snapshot, snapshot_sha, source_tree, planner, invoke, work / "audit", spec_version,
            cmd_runner=cmd_runner if invoke_generator is None else None,
            cache=cache, freshness_bucket=freshness_bucket, timestamp=timestamp,
        )
        gaps = population_gaps(snapshot) + [gap for row in accounting for gap in _open_question(row)]
        checks = audit_slices(binary, snapshot_path, pieces, work / "audit")
        pieces = [settle(p, checks.get(p.subject.key, Check())) for p in pieces]
    combined = assemble(binary, snapshot_path, pieces, gaps, out_dir / "merged.cdx.json", out_dir / "bindings.json", checks, spec_version=spec_version, name=name, timestamp=timestamp)

    # Refresh cache after final authoritative settle so cached claims and raw originals match delivered output.
    if cache is not None and not cache.read_only:
        units_map = snapshot_units(snapshot)
        for piece in pieces:
            if piece.subject.kind == "unit" and piece.subject.id in units_map:
                unit = units_map[piece.subject.id]
                tool_digest = piece.provenance.get("tool_digest", "")
                norm_argv = tuple(piece.provenance.get("normalized_argv") or ())
                osv_setup = piece.provenance.get("osv_setup", "")
                extras = unit_extra_input_digests(repo_root, snapshot, unit, piece.tool)
                ck = unit_cache_key(
                    snapshot, unit, tool=piece.tool, tool_digest=tool_digest,
                    normalized_argv=norm_argv, osv_setup=osv_setup,
                    scope=piece.subject.scope, framework=piece.subject.framework, runtime=piece.subject.runtime,
                    context_sha256=piece.subject.context_sha256, member_contexts=piece.subject.member_contexts,
                    extra_input_digests=extras, freshness_bucket=freshness_bucket, materialization_mode=mat_mode,
                )
                if ck:
                    cache.store(
                        ck, piece, raw_report_bytes=raw_reports.get(piece.report_sha256),
                        spec_version=spec_version, timestamp=timestamp,
                        tool_digest=tool_digest, normalized_argv=norm_argv, osv_setup=osv_setup, freshness_bucket=freshness_bucket,
                    )

    coverage = (snapshot.get("targets") or {}).get("coverage") or {}
    bundle = write_bundle(
        out_dir, snapshot_sha, source_tree, pieces, raw_reports, accounting, combined, "merged.cdx.json",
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


def _generate(
    binary: Path,
    repo_root: Path,
    snapshot_path: Path,
    snapshot: dict[str, Any],
    snapshot_sha: str,
    source_tree: str,
    planner: Planner,
    invoke: GeneratorCallback,
    work: Path,
    spec_version: str,
    *,
    cmd_runner: CommandRunner | None = None,
    cache: FingerprintCache | None = None,
    freshness_bucket: str = "",
    timestamp: str | None = None,
) -> tuple[list[dict[str, Any]], list[Slice], dict[str, bytes], int]:
    caps, units = planner.caps, planner.units
    mat_mode = snapshot_materialization_mode(snapshot)
    accounting: list[dict[str, Any]] = []
    pieces: list[Slice] = []
    raw_reports: dict[str, bytes] = {}
    runs = 0

    def keep(piece: Slice, raw_bytes: bytes | None) -> None:
        pieces.append(piece)
        if raw_bytes is not None:
            raw_reports[piece.report_sha256] = raw_bytes

    for unit_id, unit in sorted(units.items()):
        excluded = exclusion_reason(caps.exclude_paths, unit["root"])
        if excluded is not None:
            accounting.append({"subject_id": unit_id, "subject_kind": "unit", "status": "excluded_by_policy", "rationale": excluded, "by_caller": True, "overlapping_routes": planner.routed(unit_id), "attempted_generators": []})
            continue
        exp_paths = unit_paths(unit, snapshot)
        for_paths = foreign_paths(unit["id"], units, snapshot)
        exp_roots = expected_root_identities(snapshot, unit)

        def cache_lookup(tool_name: str, unit: dict[str, Any] = unit, exp_paths: set[str] = exp_paths, for_paths: set[str] = for_paths, exp_roots: set[tuple[str, str, str]] = exp_roots) -> tuple[Slice, bytes | None] | None:
            if cache is None or cmd_runner is None:
                return None
            tdigest, norm_argv, osv_setup = cmd_runner.tool_identity(tool_name, unit["id"], unit["root"], unit["ecosystem"], "unit")
            if not tdigest:
                return None
            subj = subject_for_unit(snapshot, unit)
            extras = unit_extra_input_digests(repo_root, snapshot, unit, tool_name)
            ck = unit_cache_key(
                snapshot, unit, tool=tool_name, tool_digest=tdigest,
                normalized_argv=norm_argv, osv_setup=osv_setup,
                scope=subj.scope, framework=subj.framework, runtime=subj.runtime,
                context_sha256=subj.context_sha256, member_contexts=subj.member_contexts,
                extra_input_digests=extras, freshness_bucket=freshness_bucket, materialization_mode=mat_mode,
            )
            if not ck:
                return None
            hit = cache.lookup(
                ck, subj, expected_paths=exp_paths, foreign_paths=for_paths, max_spec_version=spec_version,
                expected_roots=exp_roots, expected_tool=tool_name, expected_tool_digest=tdigest,
                expected_argv=norm_argv, expected_osv_setup=osv_setup, expected_freshness_bucket=freshness_bucket,
            )
            if hit is None:
                return None
            cached_piece, cached_raw = hit
            chk = audit_slices(binary, snapshot_path, [cached_piece], work / "cache-audit").get(subj.key, Check())
            if chk.missing or chk.conflicts or chk.root_missing or chk.context_mismatch:
                return None
            return settle(cached_piece, chk), cached_raw

        def accept(result: GeneratorResult, unit: dict[str, Any] = unit, exp_paths: set[str] = exp_paths, for_paths: set[str] = for_paths, exp_roots: set[tuple[str, str, str]] = exp_roots) -> tuple[Slice | None, list[str]]:
            subject = subject_for_unit(snapshot, unit, result.scope, result.framework, result.runtime)
            extras = unit_extra_input_digests(repo_root, snapshot, unit, result.tool)
            prov = {
                "origin_snapshot_sha256": snapshot_sha,
                "origin_source_tree": source_tree,
                "descriptor_tool_version": result.tool_version,
                "tool_digest": result.tool_digest,
                "normalized_argv": list(result.normalized_argv),
                "osv_setup": result.osv_setup,
                "extra_input_digests": [list(p) for p in extras],
                "freshness_bucket": freshness_bucket,
                "materialization_mode": mat_mode,
                "exit_code": result.raw_exit_code if result.raw_exit_code is not None else result.exit_code,
            }
            return accept_report(
                binary, snapshot_path, work, subject, result,
                expected_paths=exp_paths, foreign_paths=for_paths, max_spec_version=spec_version,
                expected_roots=exp_roots, provenance=prov,
            )

        piece, accepted_raw, row, results = run_unit(planner, unit_id, invoke, accept, cache_lookup=cache_lookup)
        runs += len(results)
        accounting.append(row)
        if piece is not None:
            keep(piece, accepted_raw)

    unit_status = {row["subject_id"]: row["status"] for row in accounting}
    entries = {e["id"]: e for e in (snapshot.get("targets") or {}).get("entries") or []}
    status: dict[str, str] = {}
    target_slices: dict[str, Slice] = {}

    def depth(entry: dict[str, Any]) -> int:
        return 1 + depth(entries[entry["parent_archive"]]) if entry.get("parent_archive") in entries else 0

    def root_archive_slice(entry: dict[str, Any]) -> Slice | None:
        cur = entry
        while cur.get("parent_archive") in entries:
            pid = cur["parent_archive"]
            if pid in target_slices:
                return target_slices[pid]
            cur = entries[pid]
        return None

    # Containing archives come first, so a nested file is covered only when the parent archive succeeded,
    # had complete enumeration, AND its SBOM contains exact evidence of the enclosing archive and full member chain.
    for entry in sorted(entries.values(), key=lambda e: (depth(e), e["id"])):
        target_id, path, kind = entry["id"], entry["path"], entry["kind"]
        row = {"subject_id": target_id, "path": path, "subject_kind": kind, "attempted_generators": []}
        owners = {a["unit_id"] for a in entry.get("associations") or [] if a.get("relation") == "local_input"} | {u for u, unit in units.items() if path in unit_paths(unit, snapshot)}
        parent = entry.get("parent_archive")
        excl_target = exclusion_reason(caps.exclude_paths, path) if not parent else None
        if parent:
            parent_entry = entries.get(parent, {})
            parent_ok = status.get(parent) in ("handled", "covered") and parent_entry.get("membership") == "complete"
            child_evidenced = parent_ok and _parent_slice_has_child_evidence(root_archive_slice(entry), entry, parent_entry, entries)
            if child_evidenced:
                row.update(status="excluded_by_policy", rationale=f"covered_by_parent_archive:{parent}")
            else:
                reason = "parent_report_lacks_child_evidence" if parent_ok else "parent_archive_not_fully_scanned"
                row.update(status="unresolved", population_gaps=[reason])
        elif kind == "manifest" and owners:
            handled = {unit_status.get(o) for o in owners} <= {"handled", "excluded_by_policy"}
            row.update({"status": "excluded_by_policy", "rationale": "covered_by_owning_resolution_unit"} if handled else {"status": "unresolved", "population_gaps": ["owning_unit_unresolved"]})
        elif excl_target is not None:
            row.update(status="excluded_by_policy", rationale=excl_target, by_caller=True)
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
            prov = {
                "origin_snapshot_sha256": snapshot_sha,
                "origin_source_tree": source_tree,
                "descriptor_tool_version": result.tool_version,
                "tool_digest": result.tool_digest,
                "normalized_argv": list(result.normalized_argv),
                "osv_setup": "",
                "freshness_bucket": freshness_bucket,
                "materialization_mode": mat_mode,
                "exit_code": result.raw_exit_code if result.raw_exit_code is not None else result.exit_code,
            }
            piece, issues = accept_report(
                binary, snapshot_path, work, subject_for_target(snapshot, target_id, result.scope), result,
                expected_paths={path}, max_spec_version=spec_version, provenance=prov,
            )
            if piece is None:
                row.update(status="failed", attempted_generators=[{"tool": "syft", "outcome": "nonzero_exit" if result.exit_code else "rejected_output", "issues": issues}])
            else:
                keep(piece, result.output_bytes)
                target_slices[target_id] = piece
                row.update(status="handled", generator=f"{piece.tool}@{piece.tool_version}", observed_scope=piece.subject.scope, inventory=piece.inventory, graph=piece.graph, population_gaps=piece.gaps, doubts=piece.doubts, attempted_generators=[{"tool": "syft", "outcome": "succeeded", "report_sha256": piece.report_sha256, "exit_code": prov["exit_code"]}])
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
    parser.add_argument("--allow-network-resolvers", action="store_true", help="allow non-executing network resolvers such as osv-scanner under --osv-setup B/C/D")
    parser.add_argument("--allow-public-lookups", action="store_true", help="allow sending public package names to OSV.dev/deps.dev (required for --osv-setup D)")
    parser.add_argument("--osv-setup", choices=OSV_SETUPS, default="A", help="osv-scanner privacy setup: A=offline (default), B=Maven Central only, C=internal mirror only, D=public OSS defaults")
    parser.add_argument("--maven-registry", default="", help="internal Maven mirror URL for --osv-setup C (no credentials)")
    parser.add_argument("--private-feeds-accessible", action="store_true", help="this runner can read the project's private registries (never enables public lookups)")
    parser.add_argument("--tool-home", type=Path, help="explicit HOME directory for generators (defaults to a fresh isolated empty directory per attempt)")
    parser.add_argument("--pass-env", action="append", default=[], metavar="NAME", help="additional environment variable that generators may see (repeatable)")
    parser.add_argument("--namespace", action="append", default=[], help="internal package pattern, passed to dircue (repeatable)")
    parser.add_argument("--selection-sha256", help="optional 64-hex caller SHA-256 of selection scope passed to dircue snapshot")
    parser.add_argument("--exclude", action="append", default=[], metavar="PATH=REASON", help="unit root, subtree, or file to leave out (segment-aware); repeat it in incremental runs")
    parser.add_argument("--timeout", type=float, default=900, help="seconds allowed for each generator run")
    parser.add_argument("--name", default="repository", help="name of the combined SBOM's subject")
    parser.add_argument("--spec-version", choices=("1.5", "1.6", "1.7"), default="1.6", help="CycloneDX output specification version (default: 1.6)")
    parser.add_argument("--cache-dir", type=Path, help="content-addressed per-unit SBOM cache keyed by complete dircue unit fingerprint")
    parser.add_argument("--cache-read-only", action="store_true", help="read from --cache-dir without writing new entries (recommended for pull-request lanes)")
    parser.add_argument("--freshness-bucket", default="", help="caller freshness window tag included in unit cache keys (for example 2026-W52)")
    parser.add_argument("--timestamp", help="timestamp to record, such as the commit time; omitted by default so that reruns match")
    parser.add_argument("--require-complete", action="store_true", help="exit 3 unless the whole document is complete")
    parser.add_argument("--out", type=Path, required=True, help="empty output directory, outside the checkout")


def generator_options(args: argparse.Namespace) -> tuple[Path, RunnerCapabilities, dict[str, Any]]:
    found = shutil.which(args.dircue)
    if found is None:
        raise SystemExit(f"{args.dircue} not found")
    tools = dict(item.partition("=")[::2] for item in args.tool or ["syft"])
    if "osv-scanner" in tools and args.spec_version < "1.7":
        print(
            f"warning: --tool osv-scanner emits CycloneDX 1.7 and will be skipped under --spec-version {args.spec_version}; pass --spec-version 1.7 or convert explicitly",
            file=sys.stderr,
        )
    if args.spec_version == "1.5" and all(TOOLS.get(t, _UNKNOWN_TOOL).output_spec_version > "1.5" for t in tools):
        print(
            "warning: CycloneDX 1.5 input reports are accepted, but all enabled bundled descriptor tools emit 1.6+; pass a 1.5-capable tool/descriptor or convert explicitly",
            file=sys.stderr,
        )
    caps = RunnerCapabilities(
        tools=set(tools),
        sdks=set(args.sdk),
        allow_build_execution=args.allow_build_execution,
        allow_network_resolvers=args.allow_network_resolvers,
        allow_public_lookups=args.allow_public_lookups,
        osv_setup=args.osv_setup,
        maven_registry=args.maven_registry,
        private_feeds_accessible=args.private_feeds_accessible,
    )
    caps.exclude_paths = {path: reason or "excluded by the caller" for path, reason in (item.partition("=")[::2] for item in args.exclude)}
    return Path(found).resolve(), caps, {"commands": {name: [path] for name, path in tools.items() if path}, "timeout": args.timeout, "pass_env": args.pass_env, "tool_home": args.tool_home}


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
    parser.add_argument("--context-file", type=Path)
    parser.add_argument("repository", type=Path)
    args = parser.parse_args(argv)
    binary, caps, options = generator_options(args)
    result = run_pipeline(
        binary, args.repository, args.out, args.descriptor, caps, source=args.source, rev=args.rev,
        selection_sha256=args.selection_sha256, context_file=args.context_file, namespaces=args.namespace,
        spec_version=args.spec_version, name=args.name, timestamp=args.timestamp,
        cache_dir=args.cache_dir, cache_read_only=args.cache_read_only, freshness_bucket=args.freshness_bucket, **options,
    )
    rows = result["handoff"]["accounting"]
    summary = {"accounting": {s: sum(r["status"] == s for r in rows) for s in sorted({r["status"] for r in rows})}, "unresolved": result["handoff"]["unresolved"], "sbom": str(args.out / "merged.cdx.json"), "bundle": str(args.out / BUNDLE)}
    return report_and_exit_code(result["merged_sbom"], summary, args.require_complete)


if __name__ == "__main__":
    sys.exit(main())
