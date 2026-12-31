#!/usr/bin/env python3
"""Shared CycloneDX handling for the pipeline and harmonizer examples.

A slice is everything one generator reported for one subject: a dircue
resolution unit or a standalone file, in one scope and configuration. Slices
are kept whole. Two slices are never merged by package identity, so nothing one
generator reported can change what another reported.

Every claim starts at "unknown". A slice is called complete only when the caller
says the generator resolved everything, the report does not say otherwise, and
dircue's saved evidence ties the report to its subject without a contradiction.

Python 3.10+ standard library only.
"""
from __future__ import annotations

from collections import Counter, deque
from dataclasses import dataclass, field
import hashlib
import json
import os
from pathlib import Path
import posixpath
import re
import subprocess
from typing import Any, Callable, Iterable
import uuid


SPEC_VERSIONS = ("1.5", "1.6", "1.7")
_COMPONENT_TYPES_15 = {
    "application", "framework", "library", "container", "platform", "operating-system",
    "device", "device-driver", "firmware", "file", "machine-learning-model", "data",
}
_COMPONENT_TYPES_16 = _COMPONENT_TYPES_15 | {"cryptographic-asset"}
_COMPONENT_TYPES = {"1.5": _COMPONENT_TYPES_15, "1.6": _COMPONENT_TYPES_16, "1.7": _COMPONENT_TYPES_16}
_AGGREGATE_TYPES = {
    "complete", "incomplete", "incomplete_first_party_only", "incomplete_first_party_proprietary_only",
    "incomplete_first_party_opensource_only", "incomplete_third_party_only",
    "incomplete_third_party_proprietary_only", "incomplete_third_party_opensource_only",
    "unknown", "not_specified",
}
PROPERTY = "dircue:example:"
DOCUMENT_REF = "repository"
ROOT = ""  # a slice's own name for its root component

# dircue reconcile accepts this much in one run. See docs/RECONCILE.md.
MAX_REPORTS = 32
MAX_REPORT_BYTES = 16 * 1024 * 1024
MAX_BATCH_BYTES = 64 * 1024 * 1024
MAX_BINDINGS = 1024
MAX_NESTING = 100
RECONCILE_LIMITS = ("--max-components", "100000", "--max-edges", "250000", "--max-visits", "1000000", "--max-rows", "65536")

# Something was not looked at, but nothing is known to be missing. These mean unknown, not incomplete.
_UNCHECKED = {"ancestor_inputs_uninspected", "combined_audit_limit_reached", "combined_document_not_audited"}
# Declarations a runtime report is not expected to contain.
_NOT_RUNTIME = {"test", "devDependencies", "dev-dependencies", "build-dependencies"}
_REFERENCE_LISTS = {"dependsOn", "provides", "assemblies", "dependencies", "subjects", "datasets", "tools"}
_SYFT_LOCATION = re.compile(r"syft:location:\d+:path")
_HOST_PATH = re.compile(r"(/|\\|\.|[A-Za-z]:[/\\])")


class DircueError(RuntimeError):
    """dircue exited nonzero, so its standard output must not be used."""


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_text(text: str) -> str:
    return sha256_bytes(text.encode("utf-8"))


def json_bytes(value: Any) -> bytes:
    return (json.dumps(value, indent=2, sort_keys=True, ensure_ascii=False) + "\n").encode("utf-8")


def run_dircue(binary: Path, args: Iterable[str]) -> tuple[int, str, str]:
    proc = subprocess.run([str(binary), *args], capture_output=True, text=True, encoding="utf-8", check=False)
    return proc.returncode, proc.stdout, proc.stderr


def dircue_json(binary: Path, args: list[str]) -> Any:
    """Check the exit status before parsing anything."""
    code, stdout, stderr = run_dircue(binary, args)
    if code != 0:
        raise DircueError(f"dircue {args[0]} failed ({code}): {stderr.strip()}")
    return json.loads(stdout)


def reconcile(binary: Path, snapshot: Path, attachments: list[tuple[str, Path]], bindings: Path | None = None, limits: Iterable[str] = ()) -> dict[str, Any]:
    args = ["reconcile", str(snapshot), "--json", *limits]
    for kind, path in attachments:
        args += ["--attach", f"{kind}={path}"]
    if bindings is not None:
        args += ["--bindings", str(bindings)]
    return dircue_json(binary, args)


@dataclass
class GeneratorResult:
    """What one external generator run produced, plus what its caller vouches for."""

    tool: str
    tool_version: str
    exit_code: int
    output_bytes: bytes = b""
    scope: str = "runtime"
    # The caller's claim that this run resolved the whole graph in `scope`. It is checked, never assumed.
    has_resolved_graph: bool = False
    root_ref: str = ""
    error: str = ""
    framework: str = ""
    runtime: str = ""
    # Repository-relative directory that was scanned. Report locations are read relative to it.
    scan_root: str | None = None
    # Absolute paths of the checkout and of the user's home, removed from everything the report says.
    checkout: str = ""
    home: str = ""
    gaps: tuple[str, ...] = ()
    doubts: tuple[str, ...] = ()


@dataclass(frozen=True)
class Subject:
    """One unit or file in one configuration."""

    id: str
    kind: str = "unit"
    members: tuple[str, ...] = ()
    scope: str = "runtime"
    framework: str = ""
    runtime: str = ""
    context_sha256: str = ""

    @property
    def key(self) -> str:
        """The bom-ref of the subject's root and the prefix of every other reference.

        It depends only on the subject, so another project, a rerun or a new
        timestamp cannot change it.
        """
        parts = [self.id, f"scope={self.scope}"]
        parts += [f"{name}={value}" for name, value in (("framework", self.framework), ("runtime", self.runtime)) if value]
        return ";".join(parts)

    def ref(self, local: str) -> str:
        return self.key if local == ROOT else f"{self.key}#{local}"


@dataclass
class Slice:
    """One subject's complete report. References inside it are local to the slice."""

    subject: Subject
    tool: str
    tool_version: str
    report_sha256: str
    spec_version: str
    root: dict[str, Any]
    components: list[dict[str, Any]] = field(default_factory=list)
    services: list[dict[str, Any]] = field(default_factory=list)
    dependencies: dict[str, list[str]] = field(default_factory=dict)
    provides: dict[str, list[str]] = field(default_factory=dict)
    not_carried: list[str] = field(default_factory=list)
    resolved: bool = False  # the caller's claim
    located: bool = False  # a reported path belongs to the subject
    producer: dict[str, str] = field(default_factory=dict)  # the report's own incomplete or unknown claims
    gaps: list[str] = field(default_factory=list)  # known shortfalls, which mean incomplete
    doubts: list[str] = field(default_factory=list)  # unsettled questions, which mean unknown
    inventory: str = "unknown"
    graph: str = "unknown"


# Paths


def clean_path(path: str) -> str | None:
    """Return a repository-relative path, or None for one that is absolute or leaves the tree."""
    if not path or path.startswith(("/", "\\")) or re.match(r"[A-Za-z]:", path) or ".." in path.split("/"):
        return None
    cleaned = posixpath.normpath(path)
    return None if cleaned == "." else cleaned


def _rebase(location: str, scan_root: str | None, checkout: str) -> str | None:
    if os.sep == "\\":
        location = location.replace("\\", "/")
    norm_loc = location.replace("\\", "/")
    if checkout:
        norm_checkout = checkout.replace("\\", "/").rstrip("/")
        if norm_loc.startswith(norm_checkout + "/"):
            return clean_path(norm_loc[len(norm_checkout) + 1:])
        # Tools such as osv-scanner strip the leading slash from absolute host paths.
        bare_checkout = norm_checkout.lstrip("/")
        if bare_checkout and norm_loc.startswith(bare_checkout + "/"):
            return clean_path(norm_loc[len(bare_checkout) + 1:])
    if scan_root is None:
        return clean_path(location)
    # A directory scanner reports /package.json for the package.json in the directory it scanned.
    return clean_path(posixpath.join(scan_root, location[1:] if location.startswith("/") else location))


def _path_hider(checkout: str, home: str) -> Callable[[str], str]:
    """Return a function that removes where this machine keeps the checkout and the user's files.

    Only a path that starts there is changed, so "/src" does not match inside a URL.
    """
    rules = []
    for path, inside, itself in ((checkout, "", "."), (home, "~/", "~")):
        if len(path) > 1:
            forms = "|".join(sorted(re.escape(form) for form in {path.replace("\\", "/"), path.replace("/", "\\")}))
            rules.append((re.compile(rf"(?:(?<![\w./\\-])|(?<=file://))(?:{forms})(?:([/\\])|(?![\w.-]))"), inside, itself))

    def hide(text: str) -> str:
        for pattern, inside, itself in rules:
            text = pattern.sub(lambda m, inside=inside, itself=itself: inside if m.group(1) else itself, text)
        return text

    return hide


def _locations(component: dict[str, Any]) -> list[str]:
    found = [o.get("location") for o in ((component.get("evidence") or {}).get("occurrences") or []) if isinstance(o, dict)]
    found += [p.get("value") for p in component.get("properties") or [] if isinstance(p, dict) and _SYFT_LOCATION.fullmatch(str(p.get("name")))]
    return [loc for loc in found if isinstance(loc, str) and loc]


def _match_paths(paths: set[str], expected: set[str], foreign: set[str], same_directory: bool) -> bool:
    """A lockfile beside the manifest counts for a unit. A file target must match exactly."""
    if paths & expected or {p.split(":", 1)[0] for p in paths} & expected:
        return True
    folders = {posixpath.dirname(p) for p in expected}
    return same_directory and any(posixpath.dirname(p) in folders and p not in foreign for p in paths)


# Reading reports


def _nodes(doc: dict[str, Any]) -> list[dict[str, Any]]:
    root = (doc.get("metadata") or {}).get("component")
    return ([root] if isinstance(root, dict) else []) + list(doc.get("components") or []) + list(doc.get("services") or [])


def _collect_refs(value: Any, found: Counter[str]) -> None:
    if isinstance(value, dict):
        if isinstance(value.get("bom-ref"), str):
            found[value["bom-ref"]] += 1
        for item in value.values():
            _collect_refs(item, found)
    elif isinstance(value, list):
        for item in value:
            _collect_refs(item, found)


def _is_shallow(value: Any, levels: int = MAX_NESTING) -> bool:
    if not isinstance(value, (dict, list)):
        return True
    return levels > 0 and all(_is_shallow(item, levels - 1) for item in (value.values() if isinstance(value, dict) else value))


def _is_text(owner: dict[str, Any], *names: str) -> bool:
    return all(owner.get(name) is None or isinstance(owner[name], str) for name in names)


def _is_list_of(kind: type, value: Any) -> bool:
    return value is None or isinstance(value, list) and all(isinstance(item, kind) for item in value)


def _is_node(node: Any, service: bool = False, allowed_types: set[str] | None = None) -> bool:
    """Whether a component or service has the types the CycloneDX schema gives the fields read here."""
    if not isinstance(node, dict) or not isinstance(node.get("name"), str) or not node["name"]:
        return False
    if not service:
        comp_type = node.get("type")
        if not isinstance(comp_type, str) or (allowed_types is not None and comp_type not in allowed_types):
            return False
    evidence = node.get("evidence") or {}
    if not isinstance(evidence, dict) or not _is_list_of(dict, evidence.get("occurrences")):
        return False
    identity = evidence.get("identity")
    if not isinstance(identity, dict) and not _is_list_of(dict, identity) or not _is_list_of(dict, node.get("properties")):
        return False
    return (
        _is_text(node, "bom-ref", "version", "purl")
        and all(isinstance(o.get("location"), str) for o in evidence.get("occurrences") or [])
        and all(_is_text(p, "name", "value") for p in node.get("properties") or [])
        and _is_list_of(dict, node.get("components")) and all(_is_node(c, False, allowed_types) for c in node.get("components") or [])
        and _is_list_of(dict, node.get("services")) and all(_is_node(s, True, allowed_types) for s in node.get("services") or [])
    )


def validate_report(
    raw: bytes,
    *,
    expected_paths: Iterable[str] | None = None,
    foreign_paths: Iterable[str] = (),
    same_directory: bool = True,
    scan_root: str | None = None,
    checkout: str = "",
    max_spec_version: str = "1.7",
) -> tuple[dict[str, Any] | None, list[str]]:
    """Reject output that is unusable or describes something else, whatever the exit status was."""
    if not raw.strip():
        return None, ["empty_output"]
    if len(raw) > MAX_REPORT_BYTES:
        return None, ["report_too_large"]
    try:
        doc = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, ValueError, RecursionError):
        return None, ["malformed_json"]
    if not isinstance(doc, dict) or doc.get("bomFormat") != "CycloneDX":
        return None, ["not_cyclonedx"]
    if doc.get("specVersion") not in SPEC_VERSIONS:
        return None, ["unsupported_spec_version"]
    if doc["specVersion"] > max_spec_version:
        return None, ["spec_version_newer_than_output"]
    doc.setdefault("components", [])  # the schema lets a report without packages leave it out
    sections = [doc[name] for name in ("components", "services", "dependencies", "compositions") if name in doc]
    if not isinstance(doc.get("metadata") or {}, dict) or any(s is None or not _is_list_of(dict, s) for s in sections) or not _is_shallow(doc):
        return None, ["malformed_document"]
    lists = [(e, ("dependsOn", "provides")) for e in doc.get("dependencies") or []] + [(c, ("assemblies", "dependencies")) for c in doc.get("compositions") or []]
    if any(not _is_text(entry, "ref", "aggregate") or not _is_list_of(str, entry.get(name)) for entry, names in lists for name in names):
        return None, ["malformed_document"]
    if any(entry.get("aggregate") not in _AGGREGATE_TYPES for entry in doc.get("compositions") or []):
        return None, ["malformed_document"]
    allowed_types = _COMPONENT_TYPES[doc["specVersion"]]
    root = (doc.get("metadata") or {}).get("component")
    if not all(_is_node(n, False, allowed_types) for n in ([root] if root is not None else []) + doc["components"]) or not all(_is_node(s, True, allowed_types) for s in doc.get("services") or []):
        return None, ["malformed_component"]

    issues: list[str] = []
    refs: Counter[str] = Counter()
    _collect_refs([_nodes(doc)], refs)
    if any(count > 1 for count in refs.values()):
        issues.append("duplicate_bom_ref")
    if "" in refs:
        issues.append("empty_bom_ref")
    edges = doc.get("dependencies") or []
    if any(count > 1 for count in Counter(e.get("ref") for e in edges).values()):
        issues.append("duplicate_dependency_entry")
    if any(e.get("ref") not in refs for e in edges):
        issues.append("dangling_dependency_ref")
    if any(child not in refs for e in edges for name in ("dependsOn", "provides") for child in e.get(name) or []):
        issues.append("dangling_dependency_target")

    expected, foreign = set(expected_paths or ()), set(foreign_paths)
    if expected:
        per_node = [{p for p in (_rebase(loc, scan_root, checkout) for loc in _locations(n)) if p} for n in _nodes(doc)]
        located = set().union(*per_node) if per_node else set()
        if located and not _match_paths(located, expected, foreign, same_directory):
            issues.append("wrong_target_output")
        elif any(paths and paths <= foreign - expected for paths in per_node):
            issues.append("includes_other_subjects")
    return (None if issues else doc), issues


def _map_refs(value: Any, rename: Callable[[str], str], hide: Callable[[str], str] = str) -> Any:
    """Copy a value, renaming bom-refs only where the CycloneDX schema puts a reference."""
    if isinstance(value, list):
        return [_map_refs(item, rename, hide) for item in value]
    if isinstance(value, str):
        return hide(value)
    if not isinstance(value, dict):
        return value
    out: dict[str, Any] = {}
    for name, item in value.items():
        if isinstance(item, str) and (name in ("bom-ref", "ref") or name.endswith("Ref")):
            out[name] = rename(item)
        elif isinstance(item, list) and (name in _REFERENCE_LISTS or name.endswith("RefArray")):
            out[name] = [rename(x) if isinstance(x, str) else _map_refs(x, rename, hide) for x in item]
        else:
            out[name] = _map_refs(item, rename, hide)
    return out


def _producer_claims(doc: dict[str, Any], kept: set[str] | None) -> dict[str, str]:
    """Keep what the report itself calls incomplete or unknown. A bare "complete" proves nothing."""
    claims: dict[str, str] = {}
    for entry in doc.get("compositions") or []:
        aggregate = entry.get("aggregate")
        if aggregate in ("complete", "not_specified"):
            continue
        assemblies, dependencies = entry.get("assemblies") or [], entry.get("dependencies") or []
        named = set(assemblies) | set(dependencies)
        if kept is not None and named and not named & kept:
            continue
        for name, applies in (("inventory", assemblies or not named), ("graph", dependencies or not named)):
            if applies and claims.get(name) != "incomplete":
                claims[name] = "unknown" if aggregate == "unknown" else "incomplete"
    return claims


def _describe_locations(component: dict[str, Any], scan_root: str | None, checkout: str) -> bool:
    """Write repository-relative occurrences. Return whether any location had to be left out."""
    dropped = False
    kept: list[dict[str, Any]] = []
    evidence = component.get("evidence") if isinstance(component.get("evidence"), dict) else {}
    for occurrence in evidence.get("occurrences") or []:
        path = _rebase(str(occurrence.get("location", "")), scan_root, checkout)
        if path is None:
            dropped = True
        else:
            kept.append({**occurrence, "location": path})
    properties = []
    for entry in component.get("properties") or []:
        if isinstance(entry, dict) and _SYFT_LOCATION.fullmatch(str(entry.get("name"))):
            path = _rebase(str(entry.get("value", "")), scan_root, checkout)
            if path is None:
                dropped = True
                continue
            entry = {**entry, "value": path}
            if all(o["location"] != path for o in kept):
                kept.append({"location": path})
        properties.append(entry)
    if component.get("properties"):
        component["properties"] = properties
    if kept:
        component["evidence"] = {**evidence, "occurrences": sorted(kept, key=lambda o: json.dumps(o, sort_keys=True))}
    elif "occurrences" in evidence:
        component["evidence"] = {k: v for k, v in evidence.items() if k != "occurrences"}
        if not component["evidence"]:
            del component["evidence"]
    return dropped


def make_slice(
    subject: Subject,
    doc: dict[str, Any],
    result: GeneratorResult,
    *,
    report_sha256: str = "",
    expected_paths: Iterable[str] = (),
    foreign_paths: Iterable[str] = (),
    kept: set[int] | None = None,
) -> Slice:
    """Turn a validated report into a slice.

    `kept` selects component positions when a report covers several subjects. The
    root is then the component named by `result.root_ref`.
    """
    meta = (doc.get("metadata") or {}).get("component")
    components = [c for n, c in enumerate(doc["components"]) if kept is None or n in kept]
    root = next((c for c in components if result.root_ref and c.get("bom-ref") == result.root_ref), None)
    if root is not None:
        components = [c for c in components if c is not root]
    elif kept is None and isinstance(meta, dict):
        root = meta

    hide = _path_hider(result.checkout, result.home)
    names: dict[str, str] = {}
    unnamed: Counter[str] = Counter()
    bodies = []
    for component in components:
        ref = component.get("bom-ref")
        if ref is None:
            digest = sha256_bytes(json_bytes(component))[:16]
            unnamed[digest] += 1
            ref = f"unnamed-{digest}-{unnamed[digest]}"
            component = {**component, "bom-ref": ref}
        bodies.append(component)
    services = list(doc.get("services") or []) if kept is None else []
    found: Counter[str] = Counter()
    _collect_refs([root or {}, bodies, services], found)
    for ref in found:
        # A report this example wrote earlier already carries the subject's prefix.
        names[ref] = ref[len(subject.key) + 1:] if ref.startswith(subject.key + "#") else hide(ref)
    if root is not None and root.get("bom-ref"):
        names[root["bom-ref"]] = ROOT

    not_carried = sorted(set(doc) & {"annotations", "declarations", "definitions", "externalReferences", "formulation", "signature", "vulnerabilities"})
    known = set(names)

    def copy(value: dict[str, Any]) -> dict[str, Any]:
        body = json.loads(json.dumps(value))
        # Tools like osv-scanner pack Maven group:artifact into name without group; split when PURL agrees.
        purl = str(body.get("purl") or "")
        if purl.startswith("pkg:maven/") and not body.get("group") and isinstance(body.get("name"), str) and ":" in body["name"]:
            group, artifact = body["name"].split(":", 1)
            if purl.startswith(f"pkg:maven/{group}/{artifact}@") or purl == f"pkg:maven/{group}/{artifact}":
                body["group"], body["name"] = group, artifact
        if _describe_locations(body, result.scan_root, result.checkout):
            not_carried.append("location_outside_repository")
        body = _map_refs(body, lambda ref: names.get(ref, ref), hide)
        identities = (body.get("evidence") or {}).get("identity")
        for identity in identities if isinstance(identities, list) else [identities] if isinstance(identities, dict) else []:
            # These point at metadata.tools, which describes the run and is not carried.
            if identity.pop("tools", None):
                not_carried.append("evidence.identity.tools")
        return body

    if root is None:
        body: dict[str, Any] = {"type": "application", "name": subject.id}
    else:
        body = copy(root)
        if not body.get("purl") and _HOST_PATH.match(body["name"]):
            body["name"] = subject.id  # a scanned path, not a project name
    recorded = {"gap": [], "doubt": [], "not-carried": []}
    properties = []
    for entry in body.get("properties") or []:
        name = str(entry.get("name", "")) if isinstance(entry, dict) else ""
        if name.startswith(PROPERTY):
            recorded.get(name[len(PROPERTY):], []).append(entry.get("value"))
        else:
            properties.append(entry)
    body.pop("properties", None)
    if properties:
        body["properties"] = properties
    body["bom-ref"] = ROOT

    piece = Slice(
        subject=subject, tool=result.tool, tool_version=result.tool_version, report_sha256=report_sha256,
        spec_version=doc["specVersion"], root=body, components=[copy(c) for c in bodies], services=[copy(s) for s in services],
        resolved=result.has_resolved_graph, producer=_producer_claims(doc, known if kept is not None else None),
        gaps=sorted({*result.gaps, *recorded["gap"]}), doubts=sorted({*result.doubts, *recorded["doubt"]}),
    )
    piece.not_carried = sorted({*not_carried, *recorded["not-carried"]})
    piece.components.sort(key=lambda c: c["bom-ref"])
    for entry in doc.get("dependencies") or []:
        if entry["ref"] in known:
            for target, name in ((piece.dependencies, "dependsOn"), (piece.provides, "provides")):
                if name == "dependsOn" or name in entry:
                    target[names[entry["ref"]]] = sorted({names[c] for c in entry.get(name) or [] if c in known})
    expected = set(expected_paths)
    paths = {loc for node in [piece.root, *piece.components] for loc in _locations(node)}
    piece.located = bool(expected) and _match_paths(paths, expected, set(foreign_paths), subject.kind == "unit")
    return piece


# Graphs


def compute_reachable(roots: Iterable[str], edges: dict[str, list[str]]) -> set[str]:
    """Nodes reachable from the roots. Each node and edge is visited once, so cycles end."""
    seen = set(roots)
    queue = deque(seen)
    while queue:
        for child in edges.get(queue.popleft(), ()):
            if child not in seen:
                seen.add(child)
                queue.append(child)
    return seen


def extract_reachable_edges(roots: Iterable[str], edges: dict[str, list[str]]) -> set[tuple[str, str]]:
    return {(node, child) for node in compute_reachable(roots, edges) for child in edges.get(node, ())}


def graph_is_closed(piece: Slice) -> bool:
    """Every component is reachable from the root and has a dependency entry, even if it is empty."""
    refs = {ROOT, *(c["bom-ref"] for c in piece.components)}
    return refs <= set(piece.dependencies) and refs <= compute_reachable({ROOT}, piece.dependencies)


def document_problems(doc: dict[str, Any]) -> list[str]:
    """Check references in finished output. An empty list means none are duplicated or dangling."""
    refs: Counter[str] = Counter()
    _collect_refs([_nodes(doc)], refs)
    problems = [f"duplicate:{ref}" for ref, count in refs.items() if count > 1]
    used = [(e["ref"], [*(e.get("dependsOn") or []), *(e.get("provides") or [])]) for e in doc.get("dependencies") or []]
    problems += [f"dangling:{ref}" for owner, children in used for ref in [owner, *children] if ref not in refs]
    problems += [f"dangling:{ref}" for c in doc.get("compositions") or [] for name in ("assemblies", "dependencies") for ref in c.get(name) or [] if ref not in refs]
    return sorted(set(problems))


# Asking dircue


@dataclass
class Check:
    """What a saved snapshot says about one slice's direct declarations."""

    present: list[str] = field(default_factory=list)
    missing: list[str] = field(default_factory=list)
    conflicts: list[str] = field(default_factory=list)
    undecided: list[str] = field(default_factory=list)
    limited: bool = False
    rows: list[dict[str, Any]] = field(default_factory=list)

    @property
    def wrong_subject(self) -> bool:
        """Declared packages are absent and not one is present: this describes something else."""
        return bool(self.missing) and not self.present and not self.conflicts


def bindings_for(piece: Slice, report_sha256: str, snapshot_sha256: str, coverage: str) -> list[dict[str, Any]]:
    subject = piece.subject
    base = {"report_sha256": report_sha256, "snapshot_sha256": snapshot_sha256, "scope": subject.scope, "coverage": coverage}
    base.update({k: v for k, v in (("framework", subject.framework), ("runtime", subject.runtime), ("context_sha256", subject.context_sha256)) if v})
    if subject.kind != "unit":
        return [{**base, "target_id": subject.id}]
    rows = [{**base, "unit_id": subject.id, "member_id": member} for member in subject.members] or [{**base, "unit_id": subject.id}]
    # One root can stand for only one member. Without edges it would say nothing.
    if len(rows) == 1 and ROOT in piece.dependencies:
        rows[0]["root_ref_sha256"] = sha256_text(subject.key)
    return rows


def _is_limited(report: dict[str, Any]) -> bool:
    return any(report.get(name) for name in ("omitted_rows", "omitted_components", "omitted_edges", "omitted_traversals"))


def _read_check(report: dict[str, Any], subject: Subject) -> Check:
    check = Check(limited=_is_limited(report))
    for row in report.get("comparisons") or []:
        if row.get("unit_id") != subject.id or subject.scope == "runtime" and row.get("declared_scope") in _NOT_RUNTIME:
            continue
        check.rows.append(row)
        key = f"{row.get('member_id')}:{row.get('key')}"
        if row["status"] == "missing_from_report":
            check.missing.append(key)
        elif row["status"] == "version_conflict":
            check.conflicts.append(key)
        elif row["status"] == "supported_match" or row.get("presence") == "present" and row.get("direct_edge") == "direct":
            check.present.append(key)
        else:
            check.undecided.append(key)
    return check


def audit_slices(binary: Path, snapshot: Path, pieces: list[Slice], work_dir: Path) -> dict[str, Check]:
    """Ask dircue what each slice would be missing if it were complete.

    Each slice is attached alone, without compositions and with complete coverage
    asserted. That is a question, not a claim: dircue reports a missing package
    only against complete coverage, and one incomplete slice in a combined file
    would hide every other slice's missing packages.
    """
    work_dir.mkdir(parents=True, exist_ok=True)
    snapshot_sha = sha256_bytes(snapshot.read_bytes())
    checks: dict[str, Check] = {}
    batches: list[list[tuple[Slice, bytes]]] = [[]]
    for piece in pieces:
        if piece.subject.kind != "unit":
            continue  # a file has no declarations to compare
        doc = subject_document(piece, spec_version=piece.spec_version)
        doc.pop("compositions")
        raw = json_bytes(doc)
        batch = batches[-1]
        rows = sum(max(1, len(p.subject.members)) for p, _ in batch) + max(1, len(piece.subject.members))
        if len(batch) == MAX_REPORTS or rows > MAX_BINDINGS or sum(len(r) for _, r in batch) + len(raw) > MAX_BATCH_BYTES:
            batches.append([])
        batches[-1].append((piece, raw))
    while batches:
        batch = batches.pop()
        if not batch:
            continue
        attachments, bindings = [], []
        for n, (piece, raw) in enumerate(batch):
            path = work_dir / f"check-{n}.cdx.json"
            path.write_bytes(raw)
            attachments.append(("cyclonedx-json", path))
            bindings += bindings_for(piece, sha256_bytes(raw), snapshot_sha, "complete")
        binding_path = work_dir / "check-bindings.json"
        binding_path.write_bytes(json_bytes(bindings))
        try:
            reports = {r["sha256"]: r for r in reconcile(binary, snapshot, attachments, binding_path, RECONCILE_LIMITS)["reports"]}
            limited = any(_is_limited(r) for r in reports.values())
        except DircueError:
            reports, limited = {}, True
        if limited and len(batch) > 1:
            batches += [batch[: len(batch) // 2], batch[len(batch) // 2:]]
            continue
        for piece, raw in batch:
            report = reports.get(sha256_bytes(raw))
            checks[piece.subject.key] = _read_check(report, piece.subject) if report else Check(limited=True)
    return checks


def settle(piece: Slice, check: Check) -> Slice:
    """Decide what may be claimed. Anything not established stays unknown."""
    piece.gaps = sorted({*piece.gaps, *(f"declared_package_missing:{k}" for k in check.missing), *(f"declared_version_differs:{k}" for k in check.conflicts)})
    doubts = {*piece.doubts, *(f"declaration_undecided:{k}" for k in check.undecided)}
    if check.limited:
        doubts.add("audit_limit_reached")
    if not check.present and not piece.located:
        doubts.add("subject_unconfirmed")
    piece.doubts = sorted(doubts)
    supported = piece.resolved and not piece.doubts
    closed = graph_is_closed(piece)
    if piece.gaps:
        piece.inventory = piece.graph = "incomplete"
        return piece
    piece.inventory = piece.producer.get("inventory") or ("complete" if supported else "unknown")
    piece.graph = piece.producer.get("graph") or ("incomplete" if piece.resolved and not closed else "complete" if supported else "unknown")
    return piece


def accept_report(
    binary: Path,
    snapshot: Path,
    work_dir: Path,
    subject: Subject,
    result: GeneratorResult,
    *,
    expected_paths: Iterable[str],
    foreign_paths: Iterable[str] = (),
    max_spec_version: str = "1.7",
) -> tuple[Slice | None, list[str]]:
    """Validate one generator run, check it against the snapshot and settle its claims."""
    if result.exit_code != 0:
        return None, ["nonzero_exit"]
    doc, issues = validate_report(
        result.output_bytes, expected_paths=expected_paths, foreign_paths=foreign_paths, same_directory=subject.kind == "unit",
        scan_root=result.scan_root, checkout=result.checkout, max_spec_version=max_spec_version,
    )
    if doc is None:
        return None, issues
    piece = make_slice(subject, doc, result, report_sha256=sha256_bytes(result.output_bytes), expected_paths=expected_paths, foreign_paths=foreign_paths)
    if subject.kind != "unit" and not piece.components:
        return None, ["empty_components"]
    check = audit_slices(binary, snapshot, [piece], work_dir).get(subject.key, Check())
    if check.wrong_subject:
        return None, ["empty_components" if not piece.components else "wrong_target_output"]
    if check.rows and not piece.components:
        return None, ["empty_components"]  # the project declares packages and the report has none
    return settle(piece, check), []


# Writing documents


def _slice_parts(piece: Slice) -> tuple[dict[str, Any], list[Any], list[Any], list[Any], list[Any]]:
    subject = piece.subject
    known: Counter[str] = Counter()
    _collect_refs([piece.root, piece.components, piece.services], known)

    def rename(ref: str) -> str:
        return subject.ref(ref) if ref in known else ref

    root = _map_refs(piece.root, rename)
    notes = [("generator", f"{piece.tool}@{piece.tool_version}")]
    notes += [("gap", g) for g in piece.gaps] + [("doubt", d) for d in piece.doubts] + [("not-carried", n) for n in piece.not_carried]
    root["properties"] = [*(root.get("properties") or []), *({"name": PROPERTY + name, "value": value} for name, value in notes)]
    dependencies = []
    for ref in sorted({*piece.dependencies, *piece.provides}):
        entry: dict[str, Any] = {"ref": subject.ref(ref)}
        if ref in piece.dependencies:
            entry["dependsOn"] = [subject.ref(c) for c in piece.dependencies[ref]]
        if ref in piece.provides:
            entry["provides"] = [subject.ref(c) for c in piece.provides[ref]]
        dependencies.append(entry)
    # Composition references do not cascade, so a complete graph names every node it covers.
    covered = [subject.ref(ref) for ref in sorted(piece.dependencies)] if piece.graph == "complete" else [subject.key]
    compositions = [{"aggregate": piece.inventory, "assemblies": [subject.key]}, {"aggregate": piece.graph, "dependencies": covered}]
    return root, [_map_refs(c, rename) for c in piece.components], [_map_refs(s, rename) for s in piece.services], dependencies, compositions


def _finish(doc: dict[str, Any], timestamp: str | None) -> dict[str, Any]:
    if timestamp:
        doc["metadata"]["timestamp"] = timestamp
    doc["serialNumber"] = f"urn:uuid:{uuid.uuid5(uuid.NAMESPACE_URL, sha256_bytes(json_bytes(doc)))}"
    return doc


def _tools(pieces: Iterable[Slice]) -> dict[str, Any]:
    return {"components": [{"type": "application", "name": n, "version": v} for n, v in sorted({(p.tool, p.tool_version) for p in pieces})]}


def subject_document(piece: Slice, *, spec_version: str = "1.6", timestamp: str | None = None) -> dict[str, Any]:
    """One subject's own SBOM. Reading it back gives the same slice."""
    _require_version([piece], spec_version)
    root, components, services, dependencies, compositions = _slice_parts(piece)
    doc = {"bomFormat": "CycloneDX", "specVersion": spec_version, "version": 1, "metadata": {"component": root, "tools": _tools([piece])}, "components": components, "dependencies": dependencies, "compositions": compositions}
    if services:
        doc["services"] = services
    return _finish(doc, timestamp)


def _require_version(pieces: Iterable[Slice], spec_version: str) -> None:
    if spec_version not in SPEC_VERSIONS:
        raise ValueError(f"unsupported CycloneDX output version {spec_version}")
    newer = sorted({p.spec_version for p in pieces if p.spec_version > spec_version})
    if newer:
        raise ValueError(f"cannot relabel CycloneDX {newer[-1]} content as {spec_version}")


def document_claim(pieces: list[Slice], gaps: Iterable[str]) -> str:
    states = {state for p in pieces for state in (p.inventory, p.graph)}
    if not pieces:
        return "unknown"
    gaps = set(gaps)
    if gaps - _UNCHECKED or "incomplete" in states:
        return "incomplete"
    return "complete" if states == {"complete"} and not gaps else "unknown"


def combine(
    pieces: list[Slice],
    gaps: Iterable[str] = (),
    *,
    spec_version: str = "1.6",
    name: str = "repository",
    version: str = "",
    timestamp: str | None = None,
) -> dict[str, Any]:
    """Put whole slices side by side under one document root.

    A package used by two subjects appears once for each, with its own scope,
    hashes and edges. The result depends only on the slices, not their order.
    """
    _require_version(pieces, spec_version)
    pieces = sorted(pieces, key=lambda p: p.subject.key)
    if len({p.subject.key for p in pieces}) != len(pieces):
        raise ValueError("two slices describe the same subject and configuration")
    gaps = sorted(set(gaps))
    root: dict[str, Any] = {"type": "application", "bom-ref": DOCUMENT_REF, "name": name}
    if version:
        root["version"] = version
    metadata: dict[str, Any] = {"component": root, "tools": _tools(pieces)}
    if gaps:
        metadata["properties"] = [{"name": PROPERTY + "unresolved", "value": gap} for gap in gaps]
    doc: dict[str, Any] = {
        "bomFormat": "CycloneDX", "specVersion": spec_version, "version": 1, "metadata": metadata, "components": [],
        "dependencies": [{"ref": DOCUMENT_REF, "dependsOn": [p.subject.key for p in pieces]}],
        # The first claim covers the whole document and is as weak as its weakest part.
        "compositions": [{"aggregate": document_claim(pieces, gaps), "assemblies": [DOCUMENT_REF], "dependencies": [DOCUMENT_REF]}],
    }
    services: list[Any] = []
    for piece in pieces:
        part, components, own_services, dependencies, compositions = _slice_parts(piece)
        doc["components"] += [part, *components]
        doc["dependencies"] += dependencies
        doc["compositions"] += compositions
        services += own_services
    if services:
        doc["services"] = services
    return _finish(doc, timestamp)


@dataclass
class Assembled:
    doc: dict[str, Any]
    raw: bytes
    bindings: list[dict[str, Any]]
    reconciliation: dict[str, Any] | None
    gaps: list[str]
    problems: list[str]


def _present(rows: list[dict[str, Any]]) -> set[tuple[Any, ...]]:
    return {(r.get("unit_id"), r.get("member_id"), r.get("key")) for r in rows if r.get("presence") == "present"}


def assemble(binary: Path, snapshot: Path, pieces: list[Slice], gaps: Iterable[str], out: Path, bindings_out: Path, checks: dict[str, Check], **options: Any) -> Assembled:
    """Write the combined document, then have dircue read back the exact bytes.

    If the combined file no longer shows a declaration that a slice showed, or is
    too large to audit in one run, the document is written again saying so. Each
    subject keeps the claim its own audit supported.
    """
    snapshot_sha = sha256_bytes(snapshot.read_bytes())
    found = sorted(set(gaps))
    problems: list[str] = []
    while True:
        doc = combine(pieces, found, **options)
        raw = json_bytes(doc)
        out.write_bytes(raw)
        rows = [row for p in sorted(pieces, key=lambda p: p.subject.key) for row in bindings_for(p, sha256_bytes(raw), snapshot_sha, "complete" if p.inventory == p.graph == "complete" else "partial")]
        bindings_out.write_bytes(json_bytes(rows))
        new: list[str] = document_problems(doc)
        result = None
        try:
            result = reconcile(binary, snapshot, [("cyclonedx-json", out)], bindings_out if rows else None, RECONCILE_LIMITS)
            report = result["reports"][0]
            if _is_limited(report):
                new.append("combined_audit_limit_reached")  # a row that was cut off is not a lost package
            else:
                before = {row for p in pieces for row in _present(checks.get(p.subject.key, Check()).rows)}
                new += [f"lost_in_combined_document:{':'.join(map(str, row))}" for row in sorted(before - _present(report.get("comparisons") or []), key=str)]
        except DircueError:
            new.append("combined_document_not_audited")
        if set(new) <= set(found):
            return Assembled(doc, raw, rows, result, found, problems)
        problems = sorted({*problems, *new})
        found = sorted({*found, *new})


# Reading snapshots


def snapshot_units(snapshot: dict[str, Any]) -> dict[str, dict[str, Any]]:
    return {u["id"]: u for u in ((snapshot.get("map") or {}).get("resolution_units") or {}).get("units") or []}


def unit_paths(unit: dict[str, Any]) -> set[str]:
    return {*(unit.get("members") or []), *(i["path"] for i in unit.get("inputs") or [] if i.get("path"))}


def foreign_paths(unit_id: str, units: dict[str, dict[str, Any]]) -> set[str]:
    """Paths that belong to other units and not to this one."""
    return set().union(*(unit_paths(u) for key, u in units.items() if key != unit_id)) - unit_paths(units[unit_id]) if len(units) > 1 else set()


def saved_context(snapshot: dict[str, Any], subject: Subject) -> str:
    """The generation context the snapshot recorded for this subject and scope, if any."""
    wanted = [("unit", subject.id), *(("member", m) for m in subject.members)] if subject.kind == "unit" else [("target", subject.id)]
    rows = {(c.get("kind"), c.get("id"), c.get("scope")): c.get("sha256", "") for c in snapshot.get("contexts") or []}
    return next((rows[(kind, key, subject.scope)] for kind, key in wanted if (kind, key, subject.scope) in rows), "")


def population_gaps(snapshot: dict[str, Any]) -> list[str]:
    """Things the snapshot says it did not see. None of them may count as handled."""
    units = (snapshot.get("map") or {}).get("resolution_units") or {}
    targets = snapshot.get("targets") or {}
    coverage = targets.get("coverage") or {}
    gaps = []
    if not units.get("inventory_complete"):
        gaps.append("unit_inventory_incomplete")
    if units.get("omitted_manifests"):
        gaps.append(f"manifests_omitted:{units['omitted_manifests']}")
    if coverage.get("enumeration") != "complete":
        gaps.append("target_enumeration_incomplete")
    if coverage.get("omitted"):
        gaps.append(f"targets_omitted:{coverage['omitted']}")
    if (snapshot.get("content") or {}).get("overflow"):
        gaps.append("content_inventory_overflow")
    if any("git_subtree_ancestor_inputs_uninspected" in (u.get("reason_codes") or []) for u in units.get("units") or []) or (snapshot.get("selection") or {}).get("ancestor_inputs_uninspected"):
        gaps.append("ancestor_inputs_uninspected")
    return gaps


# Content-addressed SBOM cache keyed on dircue's complete unit fingerprint


def has_moving_version(unit: dict[str, Any]) -> bool:
    """Whether the unit declares a floating/moving version such as a Maven -SNAPSHOT."""
    return any(str(r.get("value") or "").endswith("-SNAPSHOT") for r in unit.get("external_references") or [])


def unit_cache_key(
    snapshot: dict[str, Any],
    unit: dict[str, Any],
    *,
    tool: str,
    tool_digest: str,
    normalized_argv: Iterable[str] = (),
    scope: str = "runtime",
    framework: str = "",
    runtime: str = "",
    context_sha256: str = "",
    freshness_bucket: str = "",
) -> str | None:
    """Derive a content-addressed cache key strictly from a complete dircue unit fingerprint.

    Returns None whenever the fingerprint is incomplete, ancestor inputs were
    uninspected, or a moving version (-SNAPSHOT) could resolve differently
    without local file edits.
    """
    if (snapshot.get("selection") or {}).get("ancestor_inputs_uninspected"):
        return None
    if "git_subtree_ancestor_inputs_uninspected" in (unit.get("reason_codes") or []):
        return None
    fp = unit.get("fingerprint")
    cov = unit.get("coverage") or {}
    if not isinstance(fp, dict) or fp.get("status") != "complete" or not fp.get("digest"):
        return None
    if cov.get("local_membership") != "complete" or cov.get("local_inputs") != "complete":
        return None
    if has_moving_version(unit):
        return None
    res_units = (snapshot.get("map") or {}).get("resolution_units") or {}
    payload = {
        "schema": "dircue-unit-cache-key-v1",
        "unit_id": unit["id"],
        "fingerprint_algorithm": fp.get("algorithm") or "sha256",
        "fingerprint_digest": fp["digest"],
        "fingerprint_rule_set": fp.get("rule_set") or "",
        "adapter_version": unit.get("adapter_version") or res_units.get("rule_set") or "",
        "tool": tool,
        "tool_digest": tool_digest,
        "argv": list(normalized_argv),
        "scope": scope,
        "framework": framework,
        "runtime": runtime,
        "context_sha256": context_sha256,
        "freshness_bucket": freshness_bucket,
    }
    return sha256_bytes(json_bytes(payload))


class FingerprintCache:
    """Portable content-addressed store for per-unit CycloneDX SBOMs keyed by complete unit fingerprint."""

    def __init__(self, directory: Path) -> None:
        self.directory = directory.resolve()

    def _entry_path(self, cache_key: str) -> Path:
        return self.directory / f"{cache_key}.cdx.json"

    def _meta_path(self, cache_key: str) -> Path:
        return self.directory / f"{cache_key}.meta.json"

    def store(self, cache_key: str, piece: Slice, *, spec_version: str = "1.6", timestamp: str | None = None) -> None:
        self.directory.mkdir(parents=True, exist_ok=True)
        raw = json_bytes(subject_document(piece, spec_version=spec_version, timestamp=timestamp))
        self._entry_path(cache_key).write_bytes(raw)
        meta = {
            "cache_key": cache_key,
            "sha256": sha256_bytes(raw),
            "subject_id": piece.subject.id,
            "scope": piece.subject.scope,
            "framework": piece.subject.framework,
            "runtime": piece.subject.runtime,
            "context_sha256": piece.subject.context_sha256,
            "tool": piece.tool,
            "tool_version": piece.tool_version,
            "original_report_sha256": piece.report_sha256,
            "caller_claims_resolved": piece.resolved,
        }
        self._meta_path(cache_key).write_bytes(json_bytes(meta))

    def lookup(self, cache_key: str, subject: Subject, *, expected_paths: Iterable[str], foreign_paths: Iterable[str] = (), max_spec_version: str = "1.7") -> Slice | None:
        entry, meta_file = self._entry_path(cache_key), self._meta_path(cache_key)
        if not entry.is_file() or not meta_file.is_file():
            return None
        meta = json.loads(meta_file.read_text(encoding="utf-8"))
        raw = entry.read_bytes()
        if sha256_bytes(raw) != meta.get("sha256"):
            return None
        doc, issues = validate_report(raw, expected_paths=expected_paths, foreign_paths=foreign_paths, same_directory=True, max_spec_version=max_spec_version)
        if doc is None:
            return None
        res = GeneratorResult(
            meta.get("tool", "unknown"), meta.get("tool_version", "unknown"), 0,
            scope=subject.scope, has_resolved_graph=bool(meta.get("caller_claims_resolved")),
            framework=subject.framework, runtime=subject.runtime,
        )
        return make_slice(subject, doc, res, report_sha256=meta.get("original_report_sha256") or sha256_bytes(raw), expected_paths=expected_paths, foreign_paths=foreign_paths)
