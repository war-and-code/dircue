#!/usr/bin/env python3
"""Reference CycloneDX pipeline driven by saved dircue evidence.

  1. Save one dircue snapshot.
  2. Plan required configurations and choose a generator for each unit and standalone file.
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
import shlex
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
    clean_path, combine, contains_sensitive_text, default_unit_scope, dircue_json, document_problems, expected_root_identities, foreign_paths,
    json_bytes, make_slice, plan_unit_configurations, population_gaps, reconcile, redact_url_text, run_dircue, saved_contexts,
    settle, sha256_bytes, sha256_file, sha256_text, snapshot_units, subject_document, unit_cache_key, unit_paths,
    validate_timestamp, _all_nodes_recursive, _locations, _unit_has_verified_lockfile,
)

HERE = Path(__file__).resolve().parent
BUNDLE = "bundle.json"
RAW_GIT_MATERIALIZATION = "raw-git-tree-blobs-v1"
DIRECTORY_MATERIALIZATION = "directory-copy-v1"
MAX_EXPORT_FILE_BYTES = 128 * 1024 * 1024
MAX_EXPORT_TOTAL_BYTES = 1024 * 1024 * 1024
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
    # Whether this tool can emit distinct per-(framework, runtime) configurations on CLI runs.
    supports_configurations: bool = False


TOOLS = {
    "syft": Tool("static", needs_sdk=False, output_spec_version="1.6", supports_configurations=False),
    # osv-scanner resolves Maven POM transitives over HTTP without Java/Maven (flat CycloneDX 1.7 inventory).
    "osv-scanner": Tool("resolver", resolves=False, needs_sdk=False, output_spec_version="1.7", ok_exit_codes=(0, 1), requires_network_resolver=True, supports_configurations=False),
    # cyclonedx-gomod filters modules using Go source imports (go mod why), so .go edits change its output.
    "cyclonedx-gomod": Tool("resolver", resolves=True, needs_sdk=True, output_spec_version="1.6", reads_source_files=True, supports_configurations=False),
    # Bundled CLI descriptors do not pass or attest per-(framework, runtime) pairs; custom adapters can opt in.
    "cyclonedx-maven-plugin": Tool("build", resolves=True, needs_sdk=True, output_spec_version="1.6", supports_configurations=False),
    # cdxgen falls back to reading manifests when a build fails, so it is not trusted to have resolved everything.
    "cdxgen": Tool("build", resolves=False, needs_sdk=True, output_spec_version="1.6", supports_configurations=False),
}
_UNKNOWN_TOOL = Tool("build", supports_configurations=False)
_GO_ENV_TOOLS = {"cyclonedx-gomod", "cdxgen"}
_SDK = {"maven": "java", "gradle": "java", "nuget": "dotnet", "npm": "node", "pnpm": "node", "yarn": "node", "bun": "node", "python": "python", "go": "go", "cargo": "rust"}
_PUBLIC_HOSTS = {
    "registry.npmjs.org", "registry.yarnpkg.com", "repo.maven.apache.org", "repo1.maven.org", "central.sonatype.com",
    "plugins.gradle.org", "dl.google.com", "maven.google.com", "api.nuget.org", "www.nuget.org", "pypi.org",
    "files.pythonhosted.org", "index.crates.io", "static.crates.io", "crates.io", "github.com", "proxy.golang.org",
}
_REGISTRY_FAMILY = {"pnpm": "npm", "yarn": "npm", "bun": "npm", "gradle": "maven"}
# Settled by the caller's own policy, not by dircue.
_CALLER_PREREQUISITES = {"tool_available", "external_inputs"}
_PRIVACY_GO_ENV = ("GOPRIVATE", "GOPROXY", "GONOPROXY", "GONOSUMDB", "GOSUMDB", "GOTOOLCHAIN")
_PROXY_URL_ENV = ("HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "https_proxy", "http_proxy", "all_proxy")
_NO_PROXY_ENV = ("NO_PROXY", "no_proxy")
OSV_SETUPS = ("A", "B", "C", "D")


def canonical_osv_setup(raw: str | None) -> str:
    """Canonicalize osv_setup once for validation, planning, tool identity, and dispatch."""
    return (raw or "A").strip().upper()


def validate_maven_registry(url: str) -> str:
    """Validate an internal Setup C Maven mirror URL without reflecting raw input in errors."""
    if not isinstance(url, str) or not url or url.strip() != url or any(ch.isspace() for ch in url):
        raise ValueError("invalid Setup C maven_registry URL: must be a non-empty URL without whitespace")
    if "@" in url or "?" in url or "#" in url:
        raise ValueError("Setup C maven_registry must not contain credentials, query parameters, or fragments")
    try:
        parts = urlsplit(url)
    except ValueError as exc:
        raise ValueError("invalid Setup C maven_registry URL syntax") from exc
    if parts.scheme not in ("http", "https") or not parts.hostname:
        raise ValueError("Setup C maven_registry must be an http(s) URL with a hostname")
    if parts.username is not None or parts.password is not None or parts.query or parts.fragment:
        raise ValueError("Setup C maven_registry must not contain credentials or query parameters")
    host = parts.hostname.lower().rstrip(".")
    if not host or host in _PUBLIC_HOSTS:
        raise ValueError("Setup C maven_registry must be an approved internal mirror, not a public registry")
    return url


def validate_network_policy(caps: RunnerCapabilities) -> None:
    """Validate and canonicalize osv_setup and Setup C maven_registry consistently across CLI and library entry points."""
    setup = canonical_osv_setup(caps.osv_setup)
    if setup not in OSV_SETUPS:
        raise ValueError(f"unsupported osv_setup {caps.osv_setup!r}; expected one of {', '.join(OSV_SETUPS)}")
    caps.osv_setup = setup
    if caps.maven_registry:
        validate_maven_registry(caps.maven_registry)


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

    def __post_init__(self) -> None:
        self.osv_setup = canonical_osv_setup(self.osv_setup)


def _norm_rel(path: str, *, strict: bool = False) -> str:
    """Normalize a repository-relative path without stripping leading dots from hidden files/dirs like '.demo'."""
    raw = path.replace("\\", "/")
    while raw.startswith("./"):
        raw = raw[2:]
    if raw in ("", "."):
        return ""
    cleaned = clean_path(raw)
    if cleaned is None:
        if strict:
            raise ValueError(f"path selector must be repository-relative (not absolute or escaping): {path!r}")
        return ""
    return cleaned


def validate_exclude_paths(exclude_paths: dict[str, str]) -> dict[str, str]:
    """Validate that every --exclude selector is repository-relative (no absolute or '..' paths)."""
    validated: dict[str, str] = {}
    for raw_path, reason in exclude_paths.items():
        norm = _norm_rel(raw_path, strict=True)
        validated[norm or "."] = reason
    return validated


def exclusion_reason(exclude_paths: dict[str, str], path: str) -> str | None:
    """Segment-aware subtree exclusion lookup. Preserves dot-prefixed names ('.demo' != 'demo')."""
    if not exclude_paths:
        return None
    target = _norm_rel(path)
    best: tuple[int, str] | None = None
    for raw_excl, reason in exclude_paths.items():
        excl = _norm_rel(raw_excl, strict=True)
        matched = False
        if not excl:
            matched = True
        elif target == excl or (target and target.startswith(excl + "/")):
            matched = True
        if matched and (best is None or len(excl) > best[0]):
            best = (len(excl), reason)
    return best[1] if best is not None else None


def unit_exclusion_reason(
    exclude_paths: dict[str, str],
    unit: dict[str, Any],
    snapshot: dict[str, Any] | None = None,
    units: dict[str, dict[str, Any]] | None = None,
) -> str | None:
    """Check unit root, members, recorded non-member inputs (e.g. go.sum), and non-isolated source subtrees."""
    if not exclude_paths:
        return None
    direct = exclusion_reason(exclude_paths, unit["root"])
    if direct is not None:
        return direct
    for member in sorted(unit.get("members") or []):
        m_reason = exclusion_reason(exclude_paths, member)
        if m_reason is not None:
            return f"member_excluded:{member}:{m_reason}"
        m_dir = posixpath.dirname(member)
        if m_dir:
            d_reason = exclusion_reason(exclude_paths, m_dir)
            if d_reason is not None:
                return f"member_excluded:{member}:{d_reason}"
    # Check recorded non-member inputs (e.g. go.sum, lockfiles, parent POMs, configs).
    members_set = set(unit.get("members") or [])
    for inp in sorted(unit_paths(unit, snapshot) - members_set):
        i_reason = exclusion_reason(exclude_paths, inp)
        if i_reason is not None:
            return f"input_excluded:{inp}:{i_reason}"
    # Check whether an excluded path sits strictly inside this unit's directory and belongs to this unit's
    # scan scope. Co-located units at the SAME directory never isolate each other, and a strictly nested unit
    # isolates an excluded path only when that nested unit owns the excluded input (or isolates that subtree).
    unit_norm = _norm_rel(unit["root"])
    prefix = "" if not unit_norm else unit_norm + "/"
    all_units = units or (snapshot_units(snapshot) if snapshot else {})
    strictly_nested: list[tuple[str, dict[str, Any], set[str]]] = []
    for uid, u in all_units.items():
        if uid == unit["id"]:
            continue
        o_root = _norm_rel(u["root"])
        if not o_root or o_root == unit_norm:
            continue
        if not prefix or o_root.startswith(prefix):
            strictly_nested.append((o_root, u, {_norm_rel(p) for p in unit_paths(u, snapshot) if p}))
    standalone_paths = {
        _norm_rel(e.get("path") or "")
        for e in ((snapshot or {}).get("targets") or {}).get("entries") or []
        if e.get("path") and e.get("kind") not in ("manifest", "container_definition") and not e.get("parent_archive")
    }
    unassigned_paths = {
        _norm_rel(item.get("path") or "")
        for item in (((snapshot or {}).get("map") or {}).get("resolution_units") or {}).get("unassigned") or []
        if item.get("path")
    }
    unit_eco = str(unit.get("ecosystem") or "")
    for raw_excl, reason in sorted(exclude_paths.items()):
        excl = _norm_rel(raw_excl, strict=True)
        if not excl or excl == unit_norm:
            continue
        if prefix and not excl.startswith(prefix):
            continue
        if excl in (standalone_paths | unassigned_paths):
            continue
        # Only defer to a strictly nested unit when that unit actually owns the excluded input file,
        # OR excl is that nested unit's entire directory AND the parent unit does not compile source files
        # across ecosystems (for Go, only another nested Go module isolates a subdirectory's .go files).
        isolated_by_nested = False
        for o_root, other_u, other_inputs in strictly_nested:
            if excl in other_inputs:
                isolated_by_nested = True
                break
            if excl == o_root and (unit_eco != "go" or str(other_u.get("ecosystem") or "") == "go"):
                isolated_by_nested = True
                break
        if isolated_by_nested:
            continue
        return f"subtree_excluded_not_isolatable:{excl}:{reason}"
    return None


def cfg_label(subject_id: str, framework: str = "", runtime: str = "", scope: str = "") -> str:
    return ";".join(
        x for x in (
            subject_id,
            f"scope={scope}" if scope else "",
            f"framework={framework}" if framework else "",
            f"runtime={runtime}" if runtime else "",
        )
        if x
    )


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
            host = (urlsplit(endpoint.get("origin") or "").hostname or "").lower().rstrip(".") if endpoint else ""
            if endpoint and (not host or host not in _PUBLIC_HOSTS):
                return True
    return False


def _unit_public_lookup_block_reason(snapshot: dict[str, Any], unit: dict[str, Any]) -> str:
    """Return a refusal code when public resolution (Setup B/D) is unsafe due to private feeds or incomplete evidence."""
    if _unit_requires_private_feed(snapshot, unit):
        return "private_package_public_lookup_blocked"
    ns = unit.get("namespace_evidence") or {}
    if ns.get("status") in ("partial", "incomplete", "unknown", "error"):
        return "namespace_evidence_incomplete_public_lookup_blocked"
    for cond in unit.get("conditions") or []:
        if isinstance(cond, dict) and cond.get("code") == "registry_evidence_incomplete":
            return "registry_evidence_incomplete_public_lookup_blocked"
    reg_cov = ((snapshot.get("profile") or {}).get("registries") or {}).get("coverage") or {}
    if reg_cov:
        if (
            reg_cov.get("enumeration_complete") is False
            or (reg_cov.get("candidate_files") or 0) > (reg_cov.get("admitted_files") or 0)
            or (reg_cov.get("admitted_files") or 0) > (reg_cov.get("parsed_files") or 0)
            or (reg_cov.get("observed_declarations") or 0) > (reg_cov.get("retained_declarations") or 0)
        ):
            return "registry_evidence_incomplete_public_lookup_blocked"
    return ""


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


def is_directory_scanner(tool: str) -> bool:
    return tool in ("syft", "cdxgen") or tool not in TOOLS


def unit_extra_input_digests(
    repo_root: Path | None,
    snapshot: dict[str, Any],
    unit: dict[str, Any],
    tool: str,
    *,
    exclude_paths: dict[str, str] | None = None,
) -> list[tuple[str, str]]:
    """Extra input bindings beyond dircue's manifest fingerprint.

    - Source-reading tools (e.g. cyclonedx-gomod) bind unit_git_tree (failing closed if unavailable).
    - Directory scanners (syft, cdxgen, unknown) bind nested standalone targets AND, whenever target
      enumeration was capped/incomplete, bind unit_git_tree (failing closed if unavailable) so omitted
      changing JARs can never produce stale cache hits.
    - Effective caller exclude_paths are bound whenever non-empty so toggling exclusions invalidates reuse.
    """
    extras: list[tuple[str, str]] = []
    if exclude_paths:
        norm_excl = sorted(_norm_rel(p, strict=True) or "." for p in exclude_paths)
        extras.append(("exclude_paths_sha256", sha256_bytes(json_bytes(norm_excl))))
    meta = TOOLS.get(tool, _UNKNOWN_TOOL)
    tree_bound = False
    if meta.reads_source_files:
        tree_oid = unit_git_tree_oid(repo_root, snapshot, unit["root"]) if repo_root is not None else ""
        extras.append(("unit_git_tree", tree_oid if tree_oid else "unverified:source_tree_unavailable"))
        tree_bound = True
    if is_directory_scanner(tool):
        t_cov = (snapshot.get("targets") or {}).get("coverage") or {}
        if t_cov.get("enumeration") != "complete" or (t_cov.get("omitted") or 0) > 0:
            if not tree_bound:
                tree_oid = unit_git_tree_oid(repo_root, snapshot, unit["root"]) if repo_root is not None else ""
                extras.append(("unit_git_tree", tree_oid if tree_oid else "unverified:targets_omitted"))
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
    descriptor_spec_versions: dict[str, str] = field(default_factory=dict)

    def __post_init__(self) -> None:
        validate_network_policy(self.caps)
        self.units = snapshot_units(self.snapshot)
        self.proposals: dict[str, dict[str, dict[str, Any]]] = {}
        for proposal in self.routes.get("proposals") or []:
            if proposal["state"] != "not_applicable":
                self.proposals.setdefault(proposal["unit_id"], {}).setdefault(proposal["tool"], proposal)

    def routed(self, unit_id: str) -> list[str]:
        return sorted(self.proposals.get(unit_id, {}))

    def proposal(self, unit_id: str, tool: str) -> dict[str, Any] | None:
        return self.proposals.get(unit_id, {}).get(tool)

    def _effective_output_spec(self, unit_id: str, name: str) -> str:
        proposal = self.proposal(unit_id, name) or {}
        tid = str(proposal.get("descriptor_id") or "")
        if tid and tid in self.descriptor_spec_versions:
            return self.descriptor_spec_versions[tid]
        return TOOLS.get(name, _UNKNOWN_TOOL).output_spec_version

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
        if self._effective_output_spec(unit_id, name) > self.spec_version:
            return "output_newer_than_target_spec"
        if meta.kind == "static":
            return ""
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
            setup = canonical_osv_setup(self.caps.osv_setup)
            if setup not in OSV_SETUPS:
                return "invalid_osv_setup"
            if setup == "A":
                return "osv_setup_offline"
            if setup == "D" and not self.caps.allow_public_lookups:
                return "public_lookups_not_allowed"
            if setup == "C":
                if not self.caps.maven_registry:
                    return "maven_registry_not_configured"
                try:
                    validate_maven_registry(self.caps.maven_registry)
                except ValueError:
                    return "invalid_maven_registry"
            # Public Setups B and D are blocked whenever the unit is private OR registry/namespace evidence is incomplete!
            block_reason = _unit_public_lookup_block_reason(self.snapshot, unit)
            if block_reason:
                if setup in ("B", "D"):
                    return block_reason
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


def descriptor_spec_versions(descriptor_path: Path) -> dict[str, str]:
    """Read optional per-descriptor CycloneDX output spec versions (e.g. for custom 1.5 descriptors)."""
    data = json.loads(descriptor_path.read_text(encoding="utf-8"))
    out: dict[str, str] = {}
    for entry in data.get("descriptors") or []:
        tid = entry.get("id")
        if not tid:
            continue
        if isinstance(entry.get("output_spec_version"), str):
            out[tid] = entry["output_spec_version"]
        else:
            for arg in entry.get("argv") or []:
                m = re.search(r"cyclonedx-json@(1\.[567])=", str(arg))
                if m:
                    out[tid] = m.group(1)
                    break
    return out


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
                if gaps:
                    cached_piece = replace(cached_piece, gaps=sorted({*cached_piece.gaps, *gaps}))
                    cached_piece = settle(cached_piece, Check())
                piece = cached_piece
                accepted_raw = cached_raw
                attempts.append({"tool": name, "outcome": "cache_hit", "report_sha256": piece.report_sha256})
                break
        result = invoke(name, unit_id, unit["root"], unit["ecosystem"], "unit")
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


def _single_url_has_credentials(value: str) -> bool:
    raw = value.strip()
    if not raw or raw.lower() in ("direct", "off"):
        return False
    if "@" in raw or "?" in raw or "#" in raw:
        return True
    if redact_url_text(raw) != raw:
        return True
    probe = raw if ("://" in raw or raw.startswith("//")) else f"http://{raw}"
    try:
        parts = urlsplit(probe)
    except ValueError:
        return True
    return (
        parts.username is not None
        or parts.password is not None
        or bool(parts.query)
        or bool(parts.fragment)
        or "@" in parts.path
        or "@" in parts.query
    )


def _has_url_credentials(value: str, *, allow_list: bool = False) -> bool:
    """Detect embedded credentials or query/fragment tokens across scheme://, //host, scheme-less user:pass@host, and GOPROXY lists."""
    entries = re.split(r"[,|]", value) if allow_list else [value]
    return any(_single_url_has_credentials(item) for item in entries if item.strip())


class ExportLimitError(RuntimeError):
    """Raised when raw Git blob export exceeds configured per-file or total byte limits."""


def _raw_git_blob_export(
    repo: Path,
    tree_oid: str,
    folder: Path,
    *,
    max_file_bytes: int | None = None,
    max_total_bytes: int | None = None,
    exclude_paths: dict[str, str] | None = None,
) -> None:
    """Stream exact raw Git tree blob bytes directly from Git ODB with bounded memory and strict framing checks.

    Bypasses .gitattributes CRLF and smudge filters completely so scanned bytes equal dircue's hashed Git blobs.
    Omits any repository-relative paths excluded by caller policy and cleans up written files on any failure.
    """
    file_limit = MAX_EXPORT_FILE_BYTES if max_file_bytes is None else max_file_bytes
    total_limit = MAX_EXPORT_TOTAL_BYTES if max_total_bytes is None else max_total_bytes
    ls = subprocess.run(
        ["git", "-C", str(repo), "ls-tree", "-r", "-z", "--full-tree", tree_oid],
        capture_output=True, check=True,
    )
    entries: list[tuple[str, str, str]] = []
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
        if exclude_paths and exclusion_reason(exclude_paths, cleaned) is not None:
            continue
        entries.append((mode, oid, cleaned))
    if not entries:
        return

    folder.mkdir(parents=True, exist_ok=True)
    root_resolved = folder.resolve()
    total_written = 0
    written_files: list[Path] = []
    with subprocess.Popen(
        ["git", "-C", str(repo), "cat-file", "--batch"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
    ) as proc:
        assert proc.stdin is not None and proc.stdout is not None and proc.stderr is not None
        try:
            for mode, expected_oid, cleaned in entries:
                proc.stdin.write((expected_oid + "\n").encode("ascii"))
                proc.stdin.flush()
                meta_line = proc.stdout.readline()
                if not meta_line.endswith(b"\n"):
                    raise RuntimeError(f"truncated git cat-file header for {expected_oid}")
                parts = meta_line.decode("ascii").strip().split(" ")
                if len(parts) != 3 or parts[0] != expected_oid or parts[1] != "blob":
                    raise RuntimeError(f"unexpected git cat-file header for {expected_oid}: {parts!r}")
                size = int(parts[2])
                if size < 0 or size > file_limit:
                    raise ExportLimitError(f"blob {cleaned} exceeds export per-file limit ({size} > {file_limit})")
                total_written += size
                if total_written > total_limit:
                    raise ExportLimitError(f"exported tree exceeds total export byte limit ({total_written} > {total_limit})")

                target = folder / cleaned
                target.parent.mkdir(parents=True, exist_ok=True)
                if mode == "120000":
                    payload = proc.stdout.read(size)
                    if len(payload) != size:
                        raise RuntimeError(f"truncated symlink blob for {cleaned}")
                    link_target = payload.decode("utf-8", errors="surrogateescape")
                    candidate = (target.parent / link_target).resolve()
                    if candidate == root_resolved or root_resolved in candidate.parents:
                        if target.exists() or target.is_symlink():
                            target.unlink()
                        os.symlink(link_target, target)
                        written_files.append(target)
                else:
                    remaining = size
                    written_files.append(target)
                    with target.open("wb") as fh:
                        while remaining > 0:
                            chunk = proc.stdout.read(min(65536, remaining))
                            if not chunk:
                                raise RuntimeError(f"truncated blob payload for {cleaned}")
                            fh.write(chunk)
                            remaining -= len(chunk)
                    if mode == "100755" and os.name != "nt":
                        os.chmod(target, 0o755)
                sep = proc.stdout.read(1)
                if sep != b"\n":
                    raise RuntimeError(f"missing git cat-file record terminator after {cleaned}")
            proc.stdin.close()
            err = proc.stderr.read()
            if proc.wait() != 0:
                raise RuntimeError(f"git cat-file --batch failed: {err.decode('utf-8', errors='replace').strip()}")
        except BaseException:
            proc.kill()
            proc.wait()
            for wf in reversed(written_files):
                try:
                    if wf.exists() or wf.is_symlink():
                        wf.unlink()
                except OSError:
                    pass
                parent = wf.parent
                while parent != folder and folder in parent.parents:
                    try:
                        parent.rmdir()
                    except OSError:
                        break
                    parent = parent.parent
            raise


def _remove_dir_quiet(path: Path | None) -> None:
    if path is None or not path.exists():
        return
    shutil.rmtree(path, ignore_errors=True)


class CommandRunner:
    """Runs descriptor commands against a streaming raw-blob exported copy of the profiled tree.

    Security defaults:
      - Allocates a fresh isolated empty working directory and fresh empty HOME/XDG_CONFIG_HOME
        for EVERY generator invocation (unless --tool-home is explicitly provided), and deletes
        attempt-specific directories (including non-static source exports) immediately after each run.
      - Streams Git snapshots directly from raw Git blobs (git ls-tree + git cat-file --batch),
        bypassing .gitattributes CRLF/smudge filters with bounded memory.
      - Withholds credential-bearing proxy variables (scheme://, //, or scheme-less user:pass@host)
        and credential-bearing GOPROXY entries unless explicitly opted in via --pass-env, refuses
        non-static runs when a required proxy was withheld (never silently falling back to direct egress),
        and scopes Go env controls (GOPRIVATE/GOPROXY/GONOPROXY/GONOSUMDB/GOSUMDB/GOTOOLCHAIN)
        strictly to Go-capable tools.
      - Forces SYFT_GOLANG_USE_PACKAGES_LIB=false and SYFT_CHECK_FOR_APP_UPDATE=false.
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
        tool_code_inputs: dict[str, list[Path]] | None = None,
    ) -> None:
        self.repo, self.snapshot, self.work, self.timeout = repo.resolve(), snapshot, work.resolve(), timeout
        self.caps = caps or RunnerCapabilities()
        validate_network_policy(self.caps)
        self.templates = json.loads(descriptor.read_text(encoding="utf-8"))["descriptors"]
        self.templates_by_id = {t["id"]: t for t in self.templates if "id" in t}
        self.routes = routes or {}
        self.commands = commands or {}
        self.tool_code_inputs = {k: [Path(p) for p in v] for k, v in (tool_code_inputs or {}).items()}
        for tool_name, paths in self.tool_code_inputs.items():
            for declared_p in paths:
                if not declared_p.is_file():
                    raise FileNotFoundError(f"declared tool_code_inputs file not found for {tool_name}: {declared_p}")
        self.work.mkdir(parents=True, exist_ok=True)
        self.explicit_tool_home = tool_home.resolve() if tool_home is not None else None
        if self.explicit_tool_home is not None:
            self.explicit_tool_home.mkdir(parents=True, exist_ok=True)
        self.syft_config = self.work / "syft-locked.yaml"
        self.syft_config.write_text("check-for-app-update: false\ngolang:\n  use-packages-lib: false\n", encoding="utf-8")
        self.osv_config = self.work / "osv-empty.toml"
        self.osv_config.write_text("# Locked empty config so repo-local osv-scanner.toml is ignored.\n", encoding="utf-8")
        explicit_pass = set(pass_env)
        # Never place Go-scoped env vars or proxy URL vars in shared base_env even when passed via --pass-env:
        # Go vars stay scoped strictly to _GO_ENV_TOOLS and proxy vars are checked uniformly below.
        scoped_pass = explicit_pass - set(_PRIVACY_GO_ENV) - set(_PROXY_URL_ENV)
        keep = {"PATH", "TMPDIR", "TEMP", "TMP", "SYSTEMROOT", "COMSPEC", "PATHEXT", "WINDIR", "SSL_CERT_FILE", "SSL_CERT_DIR", *_NO_PROXY_ENV, *scoped_pass}
        self.base_env = {name: os.environ[name] for name in keep if name in os.environ}
        self.go_env: dict[str, str] = {}
        self.blocked_proxy_vars: list[str] = []
        self.blocked_go_proxy: bool = False
        for go_var in _PRIVACY_GO_ENV:
            val = os.environ.get(go_var)
            if not val:
                continue
            if go_var == "GOPROXY" and go_var not in explicit_pass and _has_url_credentials(val, allow_list=True):
                self.blocked_go_proxy = True
                print("warning: withholding credential-bearing GOPROXY entry", file=sys.stderr)
                continue
            self.go_env[go_var] = val
        for proxy_var in _PROXY_URL_ENV:
            val = os.environ.get(proxy_var)
            if not val:
                continue
            if proxy_var in explicit_pass:
                self.base_env[proxy_var] = val
            elif _has_url_credentials(val):
                self.blocked_proxy_vars.append(proxy_var)
                print(f"warning: withholding credential-bearing proxy env {proxy_var}", file=sys.stderr)
            else:
                self.base_env[proxy_var] = val
        self.base_env["SYFT_GOLANG_USE_PACKAGES_LIB"] = "false"
        self.base_env["SYFT_CHECK_FOR_APP_UPDATE"] = "false"
        self.shared: Path | None = None
        self.runs = 0
        self._shared_succeeded = False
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
        try:
            if source.get("mode") == "git":
                _raw_git_blob_export(self.repo, source["tree"], folder, exclude_paths=self.caps.exclude_paths or None)
            else:
                def _ignore(cur_dir: str, names: list[str]) -> set[str]:
                    ignored = {n for n in names if n == ".git"}
                    if self.caps.exclude_paths:
                        rel_dir = Path(cur_dir).resolve().relative_to(self.repo).as_posix()
                        rel_dir = "" if rel_dir == "." else rel_dir
                        for n in names:
                            rel_p = f"{rel_dir}/{n}" if rel_dir else n
                            if exclusion_reason(self.caps.exclude_paths, rel_p) is not None:
                                ignored.add(n)
                    return ignored
                shutil.copytree(self.repo, folder, symlinks=True, dirs_exist_ok=True, ignore=_ignore)
        except BaseException:
            _remove_dir_quiet(folder)
            raise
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
                unit_norm = _norm_rel(path)
                prefix = "" if not unit_norm else unit_norm + "/"
                nested_units = {u["root"][len(prefix):] for u in snapshot_units(self.snapshot).values() if u["root"] not in (".", path) and u["root"].startswith(prefix)}
                excl_globs: set[str] = {f"./{folder}/**" for folder in nested_units}
                for raw_excl in self.caps.exclude_paths:
                    excl = _norm_rel(raw_excl, strict=True)
                    if not excl or excl == unit_norm:
                        continue
                    if not prefix or excl.startswith(prefix):
                        rel = excl[len(prefix):] if prefix else excl
                        excl_globs.add(f"./{rel}")
                        excl_globs.add(f"./{rel}/**")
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
            setup = canonical_osv_setup(self.caps.osv_setup)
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
        # Always compute fresh sha256 when hashing code inputs so edits between runs in the same process are noticed.
        return sha256_file(Path(path_str))

    def _is_code_payload(self, path: Path) -> bool:
        code_exts = {".py", ".sh", ".bash", ".zsh", ".jar", ".war", ".js", ".mjs", ".cjs", ".rb", ".pl", ".bat", ".cmd", ".ps1", ".exe", ".dll", ".so", ".dylib"}
        if path.suffix.lower() in code_exts:
            return True
        try:
            return bool(path.stat().st_mode & 0o111)
        except OSError:
            return False

    def _composite_tool_digest(self, tool: str, resolved_exe: str, descriptor_version: str) -> str:
        """Bind resolved executable bytes, explicit tool_code_inputs, ordered command arguments (with multiplicity), parsed launcher payloads, and descriptor version."""
        file_hashes: dict[str, str] = {}

        def hash_once(path_str: str) -> str:
            if path_str not in file_hashes:
                file_hashes[path_str] = self._file_sha256(path_str)
            return file_hashes[path_str]

        parts: list[Any] = [
            "dircue-tool-digest-v4",
            hash_once(resolved_exe),
            descriptor_version,
        ]
        # 1. Explicit caller-declared code inputs (fail fast if any declared input is missing!).
        explicit_parts: list[list[str]] = []
        for explicit_p in sorted(self.tool_code_inputs.get(tool, []), key=str):
            if not explicit_p.is_file():
                raise FileNotFoundError(f"declared tool_code_inputs file not found for {tool}: {explicit_p}")
            rp = str(explicit_p.resolve())
            explicit_parts.append(["explicit", explicit_p.name, hash_once(rp)])
        # 2. Ordered command prefix arguments preserving exact sequence and multiplicity (deduplicating file reads only).
        cmd_parts: list[list[Any]] = []
        for idx, arg in enumerate(self.commands.get(tool, [])[1:]):
            p = Path(arg)
            if p.is_file() and self._is_code_payload(p):
                rp = str(p.resolve())
                cmd_parts.append(["cmd-file", idx, p.name, hash_once(rp)])
            else:
                cmd_parts.append(["cmd-arg", idx, redact_url_text(str(arg))])
        # 3. Best-effort shlex inspection of tiny launcher scripts selected by LAUNCHER FORMAT (not host OS!).
        launcher_parts: list[list[str]] = []
        exe_path = Path(resolved_exe)
        try:
            if exe_path.stat().st_size <= 4096:
                raw_text = exe_path.read_bytes()
                is_posix_launcher = raw_text.startswith(b"#!")
                is_win_launcher = raw_text.startswith(b"@") or exe_path.suffix.lower() in (".cmd", ".bat")
                if is_posix_launcher or is_win_launcher:
                    text = raw_text.decode("utf-8", errors="ignore")
                    for line in text.splitlines():
                        line = line.strip().lstrip("@")
                        if not line or line.startswith("#") or (is_win_launcher and line.lower().startswith("rem ")):
                            continue
                        try:
                            tokens = shlex.split(line, posix=is_posix_launcher)
                        except ValueError:
                            tokens = re.findall(r"['\"]([^'\"]+)['\"]", line)
                        for tok in tokens:
                            cleaned_tok = tok.strip("\"'") if not is_posix_launcher else tok
                            tp = Path(cleaned_tok)
                            if tp.is_file() and self._is_code_payload(tp):
                                rp = str(tp.resolve())
                                if rp != resolved_exe:
                                    launcher_parts.append(["wrapped", tp.name, hash_once(rp)])
        except OSError:
            pass
        parts.extend([explicit_parts, cmd_parts, launcher_parts])
        return sha256_bytes(json_bytes(parts))

    def tool_identity(self, tool: str, subject_id: str, path: str, ecosystem: str, kind: str) -> tuple[str, tuple[str, ...], str]:
        """Return (composite_tool_digest, normalized_argv, osv_setup) for cache keying and provenance."""
        template = self._template_for(tool, subject_id, ecosystem, kind)
        if template is None:
            return "", (), ""
        norm_argv = self._adjusted_template_argv(template, path, kind)
        cmd0 = self.commands.get(tool, [norm_argv[0]])[0]
        exe = shutil.which(cmd0, path=self.base_env.get("PATH"))
        setup_tag = canonical_osv_setup(self.caps.osv_setup) if tool == "osv-scanner" else ""
        if exe is None:
            return "", tuple(redact_url_text(a) for a in norm_argv), setup_tag
        resolved_exe = str(Path(exe).resolve())
        digest = self._composite_tool_digest(tool, resolved_exe, str(template.get("tool_version") or ""))
        return digest, tuple(redact_url_text(a) for a in norm_argv), setup_tag

    def __call__(self, tool: str, subject_id: str, path: str, ecosystem: str, kind: str) -> GeneratorResult:
        validate_network_policy(self.caps)
        template = self._template_for(tool, subject_id, ecosystem, kind)
        if template is None:
            return GeneratorResult(tool, "unknown", 127, error="no descriptor for this tool", raw_exit_code=127)
        meta = TOOLS.get(tool, _UNKNOWN_TOOL)
        # Defense-in-depth: re-check outbound network resolver policy at dispatch even if Planner was bypassed.
        if meta.requires_network_resolver:
            setup = canonical_osv_setup(self.caps.osv_setup)
            if not self.caps.allow_network_resolvers:
                return GeneratorResult(tool, template["tool_version"], 126, error="network_resolvers_not_allowed", raw_exit_code=126)
            if setup == "A":
                return GeneratorResult(tool, template["tool_version"], 126, error="osv_setup_offline", raw_exit_code=126)
            if setup == "D" and not self.caps.allow_public_lookups:
                return GeneratorResult(tool, template["tool_version"], 126, error="public_lookups_not_allowed", raw_exit_code=126)
            if setup == "C":
                if not self.caps.maven_registry:
                    return GeneratorResult(tool, template["tool_version"], 126, error="maven_registry_not_configured", raw_exit_code=126)
                validate_maven_registry(self.caps.maven_registry)
            if kind == "unit":
                unit = snapshot_units(self.snapshot).get(subject_id)
                if unit is not None:
                    block_reason = _unit_public_lookup_block_reason(self.snapshot, unit)
                    if block_reason and setup in ("B", "D"):
                        return GeneratorResult(tool, template["tool_version"], 126, error=block_reason, raw_exit_code=126)
                    if block_reason and not self.caps.private_feeds_accessible:
                        return GeneratorResult(tool, template["tool_version"], 126, error="private_feed_unavailable", raw_exit_code=126)
        # Never silently bypass a withheld credential-bearing proxy to make direct egress on non-static tools.
        if meta.kind != "static" and (self.blocked_proxy_vars or (tool in _GO_ENV_TOOLS and self.blocked_go_proxy)):
            return GeneratorResult(tool, template["tool_version"], 126, error="credential_bearing_proxy_refused", raw_exit_code=126)
        self.runs += 1
        static = meta.kind == "static"
        try:
            checkout = self.shared if static and self.shared else self._export()
        except ExportLimitError as exc:
            return GeneratorResult(tool, template["tool_version"], 125, error=f"export_limit_exceeded:{exc}", raw_exit_code=125)
        except subprocess.CalledProcessError as exc:
            return GeneratorResult(tool, template["tool_version"], 125, error=f"export_git_failed:{exc.returncode}", raw_exit_code=125)
        except OSError as exc:
            return GeneratorResult(tool, template["tool_version"], 125, error=f"export_io_failed:{exc.strerror or type(exc).__name__}", raw_exit_code=125)
        except RuntimeError as exc:
            return GeneratorResult(tool, template["tool_version"], 125, error=f"export_failed:{exc}", raw_exit_code=125)
        if static:
            self.shared = checkout
        attempt_cwd = Path(tempfile.mkdtemp(prefix="cwd-", dir=self.work)).resolve()
        own_home = self.explicit_tool_home is None
        attempt_home = self.explicit_tool_home or Path(tempfile.mkdtemp(prefix="home-", dir=self.work)).resolve()
        report_dir = Path(tempfile.mkdtemp(prefix="report-", dir=self.work)).resolve()
        report = report_dir / "sbom.json"
        attempt_env = {
            **self.base_env,
            **(self.go_env if tool in _GO_ENV_TOOLS else {}),
            "HOME": str(attempt_home),
            "XDG_CONFIG_HOME": str(attempt_home / ".config"),
        }
        if os.name == "nt":
            attempt_env["USERPROFILE"] = str(attempt_home)
        attempt_succeeded = False
        try:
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
            output_bytes = files[0].read_bytes() if ok else b""
            if ok:
                code = 0
                attempt_succeeded = True
                if static:
                    self._shared_succeeded = True
            if tool == "syft":
                scan_root: str | None = ""
            elif tool == "osv-scanner":
                scan_root = None
            else:
                scan_root = "" if path == "." else path if kind == "unit" else posixpath.dirname(path)
            scope = "all" if kind != "unit" else default_unit_scope(ecosystem)
            osv_setup = canonical_osv_setup(self.caps.osv_setup) if tool == "osv-scanner" else ""
            return GeneratorResult(
                tool, template["tool_version"], code, output_bytes, scope=scope,
                has_resolved_graph=meta.resolves, error=error,
                scan_root=scan_root, checkout=checkout.as_posix(), home=str(attempt_home),
                tool_digest=tool_digest, normalized_argv=tuple(redact_url_text(a) for a in norm_argv), osv_setup=osv_setup,
                raw_exit_code=raw_code,
            )
        finally:
            # Reclaim per-attempt directories, non-static source exports, and any unvalidated failed static export.
            _remove_dir_quiet(attempt_cwd)
            if own_home:
                _remove_dir_quiet(attempt_home)
            _remove_dir_quiet(report_dir)
            if not static:
                _remove_dir_quiet(checkout)
            elif not attempt_succeeded and not self._shared_succeeded and self.shared == checkout:
                _remove_dir_quiet(checkout)
                self.shared = None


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
    validate_timestamp(timestamp)
    for folder in ("subjects", "reports"):
        (out_dir / folder).mkdir(parents=True, exist_ok=True)
    for digest, raw in raw_reports.items():
        if sha256_bytes(raw) != digest:
            raise ValueError(f"raw report bytes do not match recorded sha256 {digest}")
        (out_dir / "reports" / f"{digest}.json").write_bytes(raw)
    reports = []
    for piece in sorted(pieces, key=lambda p: p.subject.key):
        subject = piece.subject
        subj_doc = subject_document(piece, spec_version=spec_version, timestamp=timestamp)
        subj_probs = document_problems(subj_doc)
        if "sensitive_text_present" in subj_probs:
            raise ValueError(f"subject SBOM for {subject.key} contains unredacted sensitive text")
        raw = json_bytes(subj_doc)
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
            "normalized_argv": [redact_url_text(str(a)) for a in piece.provenance.get("normalized_argv") or ()],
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
    if contains_sensitive_text(bundle):
        raise ValueError("bundle index contains unredacted sensitive text")
    (out_dir / BUNDLE).write_bytes(json_bytes(bundle))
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


def ensure_disjoint_output(repo_root: Path | None, out_dir: Path, *, require_empty: bool = False, other_paths: Iterable[Path] = ()) -> None:
    """Refuse output directories that overlap the inspected repository (or cache/base) or contain stale files."""
    out = out_dir.resolve()
    refs = [p for p in (repo_root, *other_paths) if p is not None]
    for other in refs:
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
    tool_code_inputs: dict[str, list[Path]] | None = None,
    explicit_configurations: dict[str, list[tuple[str, str, str]]] | None = None,
    cache_dir: Path | None = None,
    cache_read_only: bool = False,
    freshness_bucket: str = "",
    require_empty_out: bool = True,
) -> dict[str, Any]:
    """Run every stage. Without `invoke_generator`, run the descriptor's own commands."""
    validate_timestamp(timestamp)
    validate_network_policy(caps)
    if caps.exclude_paths:
        validate_exclude_paths(caps.exclude_paths)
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
    planner = Planner(snapshot, routes, caps, spec_version=spec_version, descriptor_spec_versions=descriptor_spec_versions(descriptor_path))

    with tempfile.TemporaryDirectory(prefix="sbom-work-", ignore_cleanup_errors=True) as scratch:
        work = Path(scratch)
        cmd_runner = CommandRunner(
            repo_root, snapshot, descriptor_path, work / "runs", commands=commands, timeout=timeout,
            pass_env=pass_env, caps=caps, tool_home=tool_home, routes=routes, tool_code_inputs=tool_code_inputs,
        )
        invoke = invoke_generator or cmd_runner
        cache = FingerprintCache(cache_dir, read_only=cache_read_only) if cache_dir is not None else None
        accounting, pieces, raw_reports, runs, req_cfgs = _generate(
            binary, repo_root, snapshot_path, snapshot, snapshot_sha, source_tree, planner, invoke, work / "audit", spec_version,
            cmd_runner=cmd_runner if invoke_generator is None else None,
            cache=cache, freshness_bucket=freshness_bucket, timestamp=timestamp,
            explicit_configurations=explicit_configurations,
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
                extras = unit_extra_input_digests(repo_root, snapshot, unit, piece.tool, exclude_paths=caps.exclude_paths or None)
                is_static_tool = TOOLS.get(piece.tool, _UNKNOWN_TOOL).kind == "static"
                ck = unit_cache_key(
                    snapshot, unit, tool=piece.tool, tool_digest=tool_digest,
                    normalized_argv=norm_argv, osv_setup=osv_setup,
                    scope=piece.subject.scope, framework=piece.subject.framework, runtime=piece.subject.runtime,
                    context_sha256=piece.subject.context_sha256, member_contexts=piece.subject.member_contexts,
                    extra_input_digests=extras, freshness_bucket=freshness_bucket, materialization_mode=mat_mode,
                    repo_root=repo_root, content_keyed_static=is_static_tool,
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
        required_configurations=req_cfgs,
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
        "telemetry": {"external_generator_invocations": runs, "elapsed_ms": round((time.monotonic() - started) * 1000, 2), "snapshot_warnings": [line for line in stderr.splitlines() if line.strip()]},
    }


def _open_question(row: dict[str, Any]) -> list[str]:
    """What one accounting row leaves open in the finished SBOM."""
    name = row.get("path") or row["subject_id"]
    if row.get("by_caller"):
        return [f"excluded_by_policy:{name}"]
    if row["status"] not in ("failed", "unresolved") or row.get("population_gaps") == ["owning_unit_unresolved"]:
        return []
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
    explicit_configurations: dict[str, list[tuple[str, str, str]]] | None = None,
) -> tuple[list[dict[str, Any]], list[Slice], dict[str, bytes], int, list[dict[str, Any]]]:
    caps, units = planner.caps, planner.units
    mat_mode = snapshot_materialization_mode(snapshot)
    accounting: list[dict[str, Any]] = []
    req_configs_out: list[dict[str, Any]] = []
    pieces: list[Slice] = []
    raw_reports: dict[str, bytes] = {}
    runs = 0

    def keep(piece: Slice, raw_bytes: bytes | None) -> None:
        pieces.append(piece)
        if raw_bytes is not None:
            raw_reports[piece.report_sha256] = raw_bytes

    def rec_req(subject_id: str, subject_kind: str, scope: str, fw: str, rt: str, st: str, policy: str = "declared") -> None:
        req_configs_out.append({
            "subject_id": subject_id, "subject_kind": subject_kind, "scope": scope,
            "framework": fw, "runtime": rt, "status": st, "policy": policy,
        })

    for unit_id, unit in sorted(units.items()):
        excluded = unit_exclusion_reason(caps.exclude_paths, unit, snapshot, units)
        if excluded is not None:
            accounting.append({"subject_id": unit_id, "subject_kind": "unit", "status": "excluded_by_policy", "rationale": excluded, "by_caller": True, "overlapping_routes": planner.routed(unit_id), "attempted_generators": []})
            rec_req(unit_id, "unit", "", "", "", "excluded")
            continue
        exp_paths = unit_paths(unit, snapshot)
        for_paths = foreign_paths(unit["id"], units, snapshot)
        exp_roots = expected_root_identities(snapshot, unit)
        explicit_for_unit = explicit_configurations.get(unit_id) if explicit_configurations else None
        wanted_cfgs, _ = plan_unit_configurations(snapshot, unit, explicit_configs=explicit_for_unit)
        def_scope = default_unit_scope(unit["ecosystem"])
        cfg_policy = "explicit" if explicit_for_unit is not None else "declared"
        needs_cfg_accounting = (
            explicit_for_unit is not None
            or len(wanted_cfgs) > 1
            or any(fw or rt or (sc and sc != def_scope) for sc, fw, rt in wanted_cfgs)
        )

        def cache_lookup(tool_name: str, unit: dict[str, Any] = unit, exp_paths: set[str] = exp_paths, for_paths: set[str] = for_paths, exp_roots: set[tuple[str, str, str]] = exp_roots, wanted_cfgs: list[tuple[str, str, str]] = wanted_cfgs) -> tuple[Slice, bytes | None] | None:
            if cache is None or cmd_runner is None:
                return None
            tdigest, norm_argv, osv_setup = cmd_runner.tool_identity(tool_name, unit["id"], unit["root"], unit["ecosystem"], "unit")
            if not tdigest:
                return None
            if len(wanted_cfgs) == 1:
                req_sc, req_fw, req_rt = wanted_cfgs[0]
                subj = subject_for_unit(snapshot, unit, req_sc or None, req_fw, req_rt)
            else:
                subj = subject_for_unit(snapshot, unit)
            extras = unit_extra_input_digests(repo_root, snapshot, unit, tool_name, exclude_paths=caps.exclude_paths or None)
            tmeta = TOOLS.get(tool_name, _UNKNOWN_TOOL)
            ck = unit_cache_key(
                snapshot, unit, tool=tool_name, tool_digest=tdigest,
                normalized_argv=norm_argv, osv_setup=osv_setup,
                scope=subj.scope, framework=subj.framework, runtime=subj.runtime,
                context_sha256=subj.context_sha256, member_contexts=subj.member_contexts,
                extra_input_digests=extras, freshness_bucket=freshness_bucket, materialization_mode=mat_mode,
                repo_root=repo_root, content_keyed_static=(tmeta.kind == "static"),
            )
            if not ck:
                return None
            hit = cache.lookup(
                ck, subj, expected_paths=exp_paths, foreign_paths=for_paths, max_spec_version=spec_version,
                expected_roots=exp_roots, expected_tool=tool_name, expected_tool_digest=tdigest,
                expected_argv=norm_argv, expected_osv_setup=osv_setup, expected_freshness_bucket=freshness_bucket,
                expected_extra_input_digests=extras, accepted_exit_codes=tmeta.ok_exit_codes,
                expected_materialization_mode=mat_mode, expected_resolved=(tmeta.resolves if tool_name in TOOLS else None),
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
            extras = unit_extra_input_digests(repo_root, snapshot, unit, result.tool, exclude_paths=caps.exclude_paths or None)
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
        if not needs_cfg_accounting:
            if piece is not None:
                rec_req(unit_id, "unit", piece.subject.scope, piece.subject.framework, piece.subject.runtime, "handled", cfg_policy)
            else:
                rec_req(unit_id, "unit", def_scope, "", "", "unresolved", cfg_policy)
        else:
            # Check ALL three requested dimensions (scope, framework, runtime) against the accepted slice.
            # Uncovered scopes/frameworks/runtimes are explicitly disclosed as unresolved so coverage never falsely reads complete.
            for req_scope, req_fw, req_rt in wanted_cfgs:
                eff_scope = req_scope or def_scope
                covered = (
                    piece is not None
                    and piece.subject.scope == eff_scope
                    and piece.subject.framework == req_fw
                    and piece.subject.runtime == req_rt
                )
                if covered:
                    rec_req(unit_id, "unit", eff_scope, req_fw, req_rt, "handled", cfg_policy)
                else:
                    rec_req(unit_id, "unit", eff_scope, req_fw, req_rt, "unresolved", cfg_policy)
                    lbl_scope = eff_scope if not req_fw and not req_rt else ""
                    accounting.append({
                        "subject_id": cfg_label(unit_id, req_fw, req_rt, scope=lbl_scope),
                        "subject_kind": "unit",
                        "scope": eff_scope,
                        "framework": req_fw,
                        "runtime": req_rt,
                        "status": "unresolved",
                        "population_gaps": ["configuration_not_resolved"],
                        "attempted_generators": [],
                    })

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

    def parent_excluded_chain(entry: dict[str, Any]) -> str | None:
        cur = entry
        chain_paths: list[str] = [str(entry.get("path") or "")]
        while cur.get("parent_archive") in entries:
            pid = cur["parent_archive"]
            parent_e = entries[pid]
            chain_paths.append(str(parent_e.get("path") or ""))
            if status.get(pid) == "excluded_by_policy":
                chain_paths.reverse()
                return ":".join(chain_paths)
            cur = parent_e
        return None

    # Containing archives come first, so nested files inherit caller exclusions or require exact chain evidence.
    for entry in sorted(entries.values(), key=lambda e: (depth(e), e["id"])):
        target_id, path, kind = entry["id"], entry["path"], entry["kind"]
        row = {"subject_id": target_id, "path": path, "subject_kind": kind, "attempted_generators": []}
        owners = {a["unit_id"] for a in entry.get("associations") or [] if a.get("relation") == "local_input"} | {u for u, unit in units.items() if path in unit_paths(unit, snapshot)}
        parent = entry.get("parent_archive")
        excl_target = exclusion_reason(caps.exclude_paths, path) if not parent else None
        if parent:
            excl_chain = parent_excluded_chain(entry)
            if excl_chain is not None:
                row.update(status="excluded_by_policy", rationale=f"excluded_by_parent_archive:{excl_chain}")
            else:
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
                rec_req(target_id, kind, "all", "", "", "unresolved")
            else:
                keep(piece, result.output_bytes)
                target_slices[target_id] = piece
                rec_req(target_id, kind, piece.subject.scope, "", "", "handled")
                row.update(status="handled", generator=f"{piece.tool}@{piece.tool_version}", observed_scope=piece.subject.scope, inventory=piece.inventory, graph=piece.graph, population_gaps=piece.gaps, doubts=piece.doubts, attempted_generators=[{"tool": "syft", "outcome": "succeeded", "report_sha256": piece.report_sha256, "exit_code": prov["exit_code"]}])
        status[target_id] = "covered" if str(row.get("rationale", "")).startswith("covered_by_parent") else row["status"]
        accounting.append(row)

    seen = {row.get("path") for row in accounting}
    for item in sorted(((snapshot.get("map") or {}).get("resolution_units") or {}).get("unassigned") or [], key=lambda i: i["path"]):
        if item["path"] not in seen:
            excl_u = exclusion_reason(caps.exclude_paths, item["path"])
            if excl_u is not None:
                accounting.append({"subject_id": f"unassigned:{item['path']}", "path": item["path"], "subject_kind": item["reason"], "status": "excluded_by_policy", "rationale": excl_u, "by_caller": True, "attempted_generators": []})
            else:
                accounting.append({"subject_id": f"unassigned:{item['path']}", "path": item["path"], "subject_kind": item["reason"], "status": "unresolved", "population_gaps": [item["reason"]], "attempted_generators": []})

    # Account explicitly for every caller --exclude selector even when it did not match a unit/target/unassigned entry.
    if caps.exclude_paths:
        matched_paths = {str(r.get("path") or "") for r in accounting if r.get("by_caller")}
        matched_rationales = " ".join(str(r.get("rationale") or "") for r in accounting if r.get("by_caller"))
        matched_unit_roots = {_norm_rel(units[r["subject_id"]]["root"]) for r in accounting if r.get("by_caller") and r.get("subject_id") in units}
        for raw_excl, reason in sorted(caps.exclude_paths.items()):
            excl = _norm_rel(raw_excl, strict=True) or "."
            already = (
                excl in matched_paths
                or excl in matched_unit_roots
                or f":{excl}:" in matched_rationales
                or any(p == excl or p.startswith(excl + "/") for p in matched_paths if p)
                or any(r == excl or r.startswith(excl + "/") or (excl != "." and excl.startswith(r + "/")) for r in matched_unit_roots if r)
            )
            if not already:
                accounting.append({"subject_id": f"exclude:{excl}", "path": excl, "subject_kind": "caller_exclusion", "status": "excluded_by_policy", "rationale": reason, "by_caller": True, "attempted_generators": []})
    return accounting, pieces, raw_reports, runs, req_configs_out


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
    parser.add_argument("--exclude", action="append", default=[], metavar="PATH=REASON", help="unit root, subtree, or file to leave out (segment-aware, repository-relative); repeat in incremental runs")
    parser.add_argument("--timeout", type=float, default=900, help="seconds allowed for each generator run")
    parser.add_argument("--name", default="repository", help="name of the combined SBOM's subject")
    parser.add_argument("--spec-version", choices=("1.5", "1.6", "1.7"), default="1.6", help="CycloneDX output specification version (default: 1.6)")
    parser.add_argument("--cache-dir", type=Path, help="content-addressed per-unit SBOM cache keyed by complete dircue unit fingerprint")
    parser.add_argument("--cache-read-only", action="store_true", help="read from --cache-dir without writing new entries (recommended for pull-request lanes)")
    parser.add_argument("--freshness-bucket", default="", help="caller freshness window tag included in unit cache keys (for example 2026-W52)")
    parser.add_argument("--timestamp", help="RFC 3339 timestamp with timezone (e.g. 2026-01-01T00:00:00Z); omitted by default so reruns match")
    parser.add_argument("--require-complete", action="store_true", help="exit 3 unless the whole document is complete")
    parser.add_argument("--out", type=Path, required=True, help="empty output directory, outside the checkout")


def generator_options(args: argparse.Namespace) -> tuple[Path, RunnerCapabilities, dict[str, Any]]:
    found = shutil.which(args.dircue)
    if found is None:
        raise SystemExit(f"{args.dircue} not found")
    if args.timestamp is not None:
        try:
            validate_timestamp(args.timestamp)
        except ValueError as exc:
            raise SystemExit(str(exc)) from exc
    tools = dict(item.partition("=")[::2] for item in args.tool or ["syft"])
    desc_specs = descriptor_spec_versions(args.descriptor) if args.descriptor.is_file() else {}
    if "osv-scanner" in tools and args.spec_version < "1.7":
        print(
            f"warning: --tool osv-scanner emits CycloneDX 1.7 and will be skipped under --spec-version {args.spec_version}; pass --spec-version 1.7 or convert explicitly with cyclonedx convert",
            file=sys.stderr,
        )
    if args.spec_version == "1.5" and all(TOOLS.get(t, _UNKNOWN_TOOL).output_spec_version > "1.5" for t in tools) and all(v > "1.5" for v in desc_specs.values()):
        print(
            "warning: CycloneDX 1.5 input reports are accepted, but all enabled descriptor tools emit 1.6+; pass a custom 1.5 descriptor or convert 1.6 output with cyclonedx convert",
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
    try:
        validate_network_policy(caps)
        raw_excludes = {path: reason or "excluded by the caller" for path, reason in (item.partition("=")[::2] for item in args.exclude)}
        caps.exclude_paths = validate_exclude_paths(raw_excludes)
    except ValueError as exc:
        raise SystemExit(str(exc)) from None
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
