#!/usr/bin/env python3
"""Shared CycloneDX handling for the pipeline and harmonizer examples.

A slice is everything one generator reported for one subject: a dircue
resolution unit or a standalone file, in one scope and configuration. Slices
are kept whole. Two slices are never merged by package identity, so nothing one
generator reported can change what another reported.

Every claim starts at "unknown". A slice is called complete only when the caller
says the generator resolved everything, the report passes official CycloneDX
schema and root/location admission checks, the report does not say otherwise,
and dircue's saved evidence ties the report to its subject without a contradiction.

Python 3.10+ standard library only.
"""
from __future__ import annotations

from collections import Counter, deque
from dataclasses import dataclass, field
import functools
import hashlib
import json
import os
from pathlib import Path
import posixpath
import re
import subprocess
import tempfile
from typing import Any, Callable, Iterable
from urllib.parse import urlsplit, urlunsplit
import uuid


SPEC_VERSIONS = ("1.5", "1.6", "1.7")
SCHEMAS_DIR = Path(__file__).resolve().parent / "schemas"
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
_HASH_LENGTHS = {
    "MD5": 32,
    "SHA-1": 40,
    "SHA-256": 64,
    "SHA-384": 96,
    "SHA-512": 128,
    "SHA3-256": 64,
    "SHA3-384": 96,
    "SHA3-512": 128,
    "BLAKE2b-256": 64,
    "BLAKE2b-384": 96,
    "BLAKE2b-512": 128,
    "BLAKE3": 64,
}
_HEX_RE = re.compile(r"^[0-9a-fA-F]+$")
_SHA256_RE = re.compile(r"^[0-9a-f]{64}$")
_URI_FORMAT_RE = re.compile(r"^[A-Za-z][A-Za-z0-9+.-]*:")
# Match any URI with authority (scheme://...), across all schemes (https, sftp, ssh, oci, git, etc.).
_ANY_URL_RE = re.compile(r"\b([a-zA-Z][a-zA-Z0-9+.-]*://[^\s\"'<>]+)")
_SECRET_KV_RE = re.compile(r"(?i)\b(token|api[_-]?key|secret|password|passwd|bearer)\s*[:=]\s*[^\s,;\"'<>]+")
PROPERTY = "dircue:example:"
DOCUMENT_REF = "repository"
ROOT = ""  # a slice's own name for its root component

# dircue reconcile accepts this much in one run. See docs/RECONCILE.md.
MAX_REPORTS = 32
MAX_REPORT_BYTES = 16 * 1024 * 1024
MAX_META_BYTES = 1 * 1024 * 1024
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
_EXACT_SEMVER_RE = re.compile(r"^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$")
_MAVEN_RANGE = re.compile(r"[\[\]\(\),+*]")
_FLOATING_TOKENS = {"LATEST", "RELEASE", "latest", "*"}
_LOCKED_ROLES = {"lockfile", "dependency-lock", "environment-input"}
_GRAPH_ONLY_GAPS = {"reconcile_graph_incomplete", "reconcile_unresolved_refs"}


class DircueError(RuntimeError):
    """dircue exited nonzero, so its standard output must not be used."""


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def sha256_text(text: str) -> str:
    return sha256_bytes(text.encode("utf-8"))


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as fh:
        while chunk := fh.read(65536):
            h.update(chunk)
    return h.hexdigest()


def json_bytes(value: Any) -> bytes:
    return (json.dumps(value, indent=2, sort_keys=True, ensure_ascii=False) + "\n").encode("utf-8")


def default_unit_scope(ecosystem: str) -> str:
    """Return the reconciliation scope expected by docs/RECONCILE.md for an ecosystem."""
    return "all" if ecosystem in ("go", "nuget") else "runtime"


def redact_url_text(text: str) -> str:
    """Strip userinfo, query/fragment, and credential-like @ segments from any scheme:// URL without altering PURLs."""
    def _clean(match: re.Match[str]) -> str:
        raw = match.group(1)
        try:
            parts = urlsplit(raw)
        except ValueError:
            return "[redacted-url]"
        if not parts.netloc:
            return raw
        host = parts.hostname or ""
        if ":" in host and not host.startswith("["):
            host = f"[{host}]"
        try:
            port = parts.port
        except ValueError:
            port = None
        netloc = f"{host}:{port}" if port is not None else host
        # Withhold ambiguous path segments containing '@' (e.g., https://token.dot/CANARY@repo.example/pkg).
        clean_segs = ["[redacted]" if "@" in seg else seg for seg in parts.path.split("/")]
        return urlunsplit((parts.scheme, netloc, "/".join(clean_segs), "", ""))

    cleaned = _ANY_URL_RE.sub(_clean, text)
    return _SECRET_KV_RE.sub(lambda m: f"{m.group(1)}=[redacted]", cleaned)


def contains_sensitive_text(value: Any) -> bool:
    """Whether a document contains unredacted URL credentials/queries or secret key-value patterns."""
    if isinstance(value, str):
        return redact_url_text(value) != value
    if isinstance(value, list):
        return any(contains_sensitive_text(item) for item in value)
    if isinstance(value, dict):
        return any(contains_sensitive_text(v) for k, v in value.items() if k != "purl")
    return False


# Offline Official CycloneDX 1.5/1.6/1.7 Draft-7 Schema Validator (stdlib-only)


@functools.lru_cache(maxsize=8)
def _load_schema_bundle(schemas_dir: str) -> dict[str, dict[str, Any]]:
    folder = Path(schemas_dir)
    bundle: dict[str, dict[str, Any]] = {}
    if not folder.is_dir():
        return bundle
    for sf in sorted(folder.glob("*.json")):
        data = json.loads(sf.read_text(encoding="utf-8"))
        bundle[sf.name] = data
        if data.get("$id"):
            bundle[data["$id"]] = data
        bundle[f"http://cyclonedx.org/schema/{sf.name}"] = data
    return bundle


def _resolve_schema_ref(ref: str, current_doc: dict[str, Any], bundle: dict[str, dict[str, Any]]) -> tuple[Any, dict[str, Any]]:
    if ref.startswith("#"):
        target_doc, pointer = current_doc, ref[1:]
    else:
        file_part, _, pointer = ref.partition("#")
        target_doc = bundle.get(file_part) or bundle.get(file_part.rsplit("/", 1)[-1])
        if target_doc is None:
            raise KeyError(f"unresolved schema $ref: {ref}")
    node: Any = target_doc
    if pointer:
        for part in pointer.lstrip("/").split("/"):
            part = part.replace("~1", "/").replace("~0", "~")
            node = node[part]
    return node, target_doc


def _stdlib_schema_errors(value: Any, schema: Any, current_doc: dict[str, Any], bundle: dict[str, dict[str, Any]], path: str = "$") -> list[str]:
    if isinstance(schema, bool):
        return [] if schema else [f"{path}: disallowed"]
    if "$ref" in schema:
        resolved, next_doc = _resolve_schema_ref(schema["$ref"], current_doc, bundle)
        return _stdlib_schema_errors(value, resolved, next_doc, bundle, path)
    types = {"object": dict, "array": list, "string": str, "integer": int, "number": (int, float), "boolean": bool, "null": type(None)}
    if wanted := schema.get("type"):
        allowed = [wanted] if isinstance(wanted, str) else wanted
        ok = any((isinstance(value, types[t]) and (t not in ("integer", "number") or not isinstance(value, bool))) for t in allowed if t in types)
        if not ok:
            return [f"{path}: expected {wanted}"]
    errors: list[str] = []
    if "enum" in schema and value not in schema["enum"]:
        errors.append(f"{path}: {value!r} is not in enum")
    if "const" in schema and value != schema["const"]:
        errors.append(f"{path}: {value!r} != {schema['const']!r}")
    if isinstance(value, str):
        if "minLength" in schema and len(value) < schema["minLength"]:
            errors.append(f"{path}: shorter than minLength")
        if "maxLength" in schema and len(value) > schema["maxLength"]:
            errors.append(f"{path}: longer than maxLength")
        if "pattern" in schema and not re.search(schema["pattern"], value):
            errors.append(f"{path}: {value!r} fails pattern")
        if schema.get("format") == "uri" and not _URI_FORMAT_RE.match(value):
            errors.append(f"{path}: {value!r} is not a URI")
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        if "minimum" in schema and value < schema["minimum"]:
            errors.append(f"{path}: below minimum")
        if "maximum" in schema and value > schema["maximum"]:
            errors.append(f"{path}: above maximum")
    if isinstance(value, list):
        if "minItems" in schema and len(value) < schema["minItems"]:
            errors.append(f"{path}: fewer than minItems")
        if "maxItems" in schema and len(value) > schema["maxItems"]:
            errors.append(f"{path}: more than maxItems")
        if schema.get("uniqueItems") and len({json.dumps(v, sort_keys=True) for v in value}) != len(value):
            errors.append(f"{path}: items repeat")
        item_schema = schema.get("items", True)
        if isinstance(item_schema, (dict, bool)):
            for n, item in enumerate(value):
                errors += _stdlib_schema_errors(item, item_schema, current_doc, bundle, f"{path}[{n}]")
        elif isinstance(item_schema, list):
            for n, item in enumerate(value):
                if n < len(item_schema):
                    errors += _stdlib_schema_errors(item, item_schema[n], current_doc, bundle, f"{path}[{n}]")
                else:
                    addl = schema.get("additionalItems", True)
                    if addl is False:
                        errors.append(f"{path}[{n}]: additional item disallowed")
                    elif isinstance(addl, dict):
                        errors += _stdlib_schema_errors(item, addl, current_doc, bundle, f"{path}[{n}]")
    if isinstance(value, dict):
        if "minProperties" in schema and len(value) < schema["minProperties"]:
            errors.append(f"{path}: fewer than minProperties")
        known = schema.get("properties", {})
        patterns = schema.get("patternProperties", {})
        for req in schema.get("required", []):
            if req not in value:
                errors.append(f"{path}: required property {req} is missing")
        for name, item in value.items():
            matched = False
            if name in known:
                matched = True
                errors += _stdlib_schema_errors(item, known[name], current_doc, bundle, f"{path}.{name}")
            for pat, sub in patterns.items():
                if re.search(pat, name):
                    matched = True
                    errors += _stdlib_schema_errors(item, sub, current_doc, bundle, f"{path}.{name}")
            if not matched:
                addl = schema.get("additionalProperties", True)
                if addl is False:
                    errors.append(f"{path}: additional property {name} is not allowed")
                elif isinstance(addl, dict):
                    errors += _stdlib_schema_errors(item, addl, current_doc, bundle, f"{path}.{name}")
    for part in schema.get("allOf", []):
        errors += _stdlib_schema_errors(value, part, current_doc, bundle, path)
    if "anyOf" in schema:
        if all(_stdlib_schema_errors(value, part, current_doc, bundle, path) for part in schema["anyOf"]):
            errors.append(f"{path}: matches no anyOf branch")
    if "oneOf" in schema:
        matched_branches = sum(1 for part in schema["oneOf"] if not _stdlib_schema_errors(value, part, current_doc, bundle, path))
        if matched_branches != 1:
            errors.append(f"{path}: matched {matched_branches} oneOf branches (expected exactly 1)")
    if "not" in schema and not _stdlib_schema_errors(value, schema["not"], current_doc, bundle, path):
        errors.append(f"{path}: matched disallowed 'not' schema")
    if "if" in schema:
        if not _stdlib_schema_errors(value, schema["if"], current_doc, bundle, path):
            if "then" in schema:
                errors += _stdlib_schema_errors(value, schema["then"], current_doc, bundle, path)
        elif "else" in schema:
            errors += _stdlib_schema_errors(value, schema["else"], current_doc, bundle, path)
    return errors


def validate_official_cyclonedx(doc: dict[str, Any], schemas_dir: Path | None = None) -> list[str]:
    """Validate a CycloneDX 1.5, 1.6, or 1.7 document offline against the bundled official schemas."""
    folder = Path(os.environ.get("CYCLONEDX_SCHEMAS") or schemas_dir or SCHEMAS_DIR)
    spec = str(doc.get("specVersion") or "")
    sname = f"bom-{spec}.schema.json"
    bundle = _load_schema_bundle(str(folder.resolve()))
    if sname not in bundle:
        return [f"missing official schema {sname} in {folder}"]
    schema = bundle[sname]
    return _stdlib_schema_errors(doc, schema, schema, bundle)


@functools.lru_cache(maxsize=1)
def _spdx_license_ids() -> frozenset[str] | None:
    """Load official SPDX license IDs from bundled CycloneDX schema when available."""
    schema_path = SCHEMAS_DIR / "spdx.schema.json"
    if not schema_path.is_file():
        return None
    try:
        data = json.loads(schema_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    enum = data.get("enum")
    return frozenset(enum) if isinstance(enum, list) else None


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
    tool_digest: str = ""
    normalized_argv: tuple[str, ...] = ()
    osv_setup: str = ""
    # Observed OS process exit code before tool-specific acceptance (e.g., osv-scanner exit 1 on findings).
    raw_exit_code: int | None = None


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
    member_contexts: tuple[tuple[str, str], ...] = ()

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
    provenance: dict[str, Any] = field(default_factory=dict)


# Paths


def clean_path(path: str) -> str | None:
    """Return a repository-relative path, or None for one that is absolute or leaves the tree."""
    if not path or path.startswith(("/", "\\")) or re.match(r"[A-Za-z]:", path) or ".." in path.split("/"):
        return None
    cleaned = posixpath.normpath(path)
    return None if cleaned == "." else cleaned


def _rebase(location: str, scan_root: str | None, checkout: str) -> str | None:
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
        return clean_path(norm_loc)
    # A directory scanner reports /package.json for the package.json in the directory it scanned.
    return clean_path(posixpath.join(scan_root, norm_loc[1:] if norm_loc.startswith("/") else norm_loc))


def _path_hider(checkout: str, home: str) -> Callable[[str], str]:
    """Return a function that removes machine paths and URL credentials/query parameters."""
    rules = []
    for path, inside, itself in ((checkout, "", "."), (home, "~/", "~")):
        if len(path) > 1:
            forms = "|".join(sorted(re.escape(form) for form in {path.replace("\\", "/"), path.replace("/", "\\")}))
            rules.append((re.compile(rf"(?:(?<![\w./\\-])|(?<=file://))(?:{forms})(?:([/\\])|(?![\w.-]))"), inside, itself))

    def hide(text: str) -> str:
        for pattern, inside, itself in rules:
            text = pattern.sub(lambda m, inside=inside, itself=itself: inside if m.group(1) else itself, text)
        return redact_url_text(text)

    return hide


def _locations(component: dict[str, Any]) -> list[str]:
    found = [o.get("location") for o in ((component.get("evidence") or {}).get("occurrences") or []) if isinstance(o, dict)]
    found += [p.get("value") for p in component.get("properties") or [] if isinstance(p, dict) and _SYFT_LOCATION.fullmatch(str(p.get("name")))]
    return [loc for loc in found if isinstance(loc, str) and loc]


def _match_paths(paths: set[str], expected: set[str], foreign: set[str], same_directory: bool = False) -> bool:
    """Match reported locations strictly against observed manifests, observed lockfiles, or archive paths."""
    if paths & expected or {p.split(":", 1)[0] for p in paths} & expected:
        return True
    # Only allow lockfile basename fallback when caller explicitly had no snapshot (unit_paths without snapshot).
    return False


# Reading reports


def _nodes(doc: dict[str, Any]) -> list[dict[str, Any]]:
    root = (doc.get("metadata") or {}).get("component")
    return ([root] if isinstance(root, dict) else []) + list(doc.get("components") or []) + list(doc.get("services") or [])


def _all_nodes_recursive(roots: Iterable[Any]) -> list[dict[str, Any]]:
    """Collect every component and service, including nested components and services."""
    out: list[dict[str, Any]] = []
    stack = list(roots)
    while stack:
        item = stack.pop()
        if isinstance(item, dict):
            if "name" in item:
                out.append(item)
            for child in item.get("components") or []:
                stack.append(child)
            for child in item.get("services") or []:
                stack.append(child)
        elif isinstance(item, list):
            stack.extend(item)
    return out


def _collect_refs(value: Any, found: Counter[str]) -> None:
    """Collect all document-wide bom-refs for uniqueness and dangling-reference checks."""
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


def _hashes_valid(hashes: Any) -> bool:
    if hashes is None:
        return True
    if not isinstance(hashes, list):
        return False
    for entry in hashes:
        if not isinstance(entry, dict):
            return False
        alg, content = entry.get("alg"), entry.get("content")
        expected_len = _HASH_LENGTHS.get(alg) if isinstance(alg, str) else None
        if expected_len is None or not isinstance(content, str) or len(content) != expected_len or not _HEX_RE.fullmatch(content):
            return False
    return True


def _licenses_valid(licenses: Any) -> bool:
    if licenses is None:
        return True
    if not isinstance(licenses, list):
        return False
    if not licenses:
        return True
    # CycloneDX licenseChoice: EITHER a 1-element list [{"expression": ...}] OR a list of {"license": ...} entries.
    has_any_expr = any(isinstance(e, dict) and "expression" in e for e in licenses)
    if has_any_expr:
        if len(licenses) != 1:
            return False
        entry = licenses[0]
        if not isinstance(entry, dict) or "license" in entry or not isinstance(entry.get("expression"), str) or not entry["expression"].strip():
            return False
        return True
    spdx = _spdx_license_ids()
    for entry in licenses:
        if not isinstance(entry, dict) or "license" not in entry or "expression" in entry:
            return False
        lic = entry.get("license")
        if not isinstance(lic, dict):
            return False
        has_id = "id" in lic
        has_name = "name" in lic
        if has_id == has_name:
            return False
        if has_id:
            lid = lic.get("id")
            if not isinstance(lid, str) or not lid:
                return False
            if spdx is not None and lid not in spdx:
                return False
        else:
            if not isinstance(lic.get("name"), str) or not lic["name"]:
                return False
    return True


def _properties_valid(props: Any) -> bool:
    if props is None:
        return True
    if not isinstance(props, list):
        return False
    for p in props:
        if not isinstance(p, dict):
            return False
        # CycloneDX property requires a non-null string name (and optional string value).
        if not isinstance(p.get("name"), str) or not p["name"]:
            return False
        if p.get("value") is not None and not isinstance(p.get("value"), str):
            return False
    return True


def _is_node(node: Any, service: bool = False, allowed_types: set[str] | None = None) -> bool:
    """Whether a component or service has valid CycloneDX schema fields."""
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
    if not isinstance(identity, dict) and not _is_list_of(dict, identity):
        return False
    return (
        _is_text(node, "bom-ref", "group", "version", "purl")
        and _hashes_valid(node.get("hashes"))
        and _licenses_valid(node.get("licenses"))
        and _properties_valid(node.get("properties"))
        and all(isinstance(o.get("location"), str) for o in evidence.get("occurrences") or [])
        and _is_list_of(dict, node.get("components")) and all(_is_node(c, False, allowed_types) for c in node.get("components") or [])
        and _is_list_of(dict, node.get("services")) and all(_is_node(s, True, allowed_types) for s in node.get("services") or [])
    )


def validate_report(
    raw: bytes,
    *,
    expected_paths: Iterable[str] | None = None,
    foreign_paths: Iterable[str] = (),
    same_directory: bool = False,
    scan_root: str | None = None,
    checkout: str = "",
    max_spec_version: str = "1.7",
    enforce_official_schema: bool = True,
) -> tuple[dict[str, Any] | None, list[str]]:
    """Reject output that is unusable, fails official CycloneDX schema, or describes something else."""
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
    if enforce_official_schema and not issues and validate_official_cyclonedx(doc):
        issues.append("official_schema_invalid")

    expected, foreign = set(expected_paths or ()), set(foreign_paths)
    if expected:
        all_nodes = _all_nodes_recursive(_nodes(doc))
        per_node: list[set[str]] = []
        invalid_found = False
        for n in all_nodes:
            raw_locs = _locations(n)
            rebased = set()
            for loc in raw_locs:
                p = _rebase(loc, scan_root, checkout)
                if p is None:
                    invalid_found = True
                else:
                    rebased.add(p)
            per_node.append(rebased)
        located = set().union(*per_node) if per_node else set()
        if invalid_found and not located:
            issues.append("location_outside_repository")
        elif located and not _match_paths(located, expected, foreign, same_directory):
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
        elif name == "purl" and isinstance(item, str):
            out[name] = item  # do not run URL redaction on valid pkg: PURLs
        else:
            out[name] = _map_refs(item, rename, hide)
    return out


def _strip_nested_signatures(node: dict[str, Any]) -> bool:
    """Remove component/service signatures invalidated by bom-ref remapping."""
    stripped = False
    if node.pop("signature", None) is not None:
        stripped = True
    for key in ("components", "services"):
        for child in node.get(key) or []:
            if isinstance(child, dict) and _strip_nested_signatures(child):
                stripped = True
    return stripped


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
    for child in component.get("components") or []:
        if isinstance(child, dict) and _describe_locations(child, scan_root, checkout):
            dropped = True
    return dropped


def _normalize_component_fields(body: dict[str, Any], scan_root: str | None, checkout: str, hide: Callable[[str], str], not_carried: list[str]) -> dict[str, Any]:
    """Normalize Maven group:artifact, rebase locations, strip invalidated signatures, and hide paths/secrets."""
    purl = str(body.get("purl") or "")
    if purl.startswith("pkg:maven/") and not body.get("group") and isinstance(body.get("name"), str) and ":" in body["name"]:
        group, artifact = body["name"].split(":", 1)
        if purl.startswith(f"pkg:maven/{group}/{artifact}@") or purl == f"pkg:maven/{group}/{artifact}":
            body["group"], body["name"] = group, artifact
    if _describe_locations(body, scan_root, checkout):
        not_carried.append("location_outside_repository")
    if _strip_nested_signatures(body):
        not_carried.append("component_signature")
    identities = (body.get("evidence") or {}).get("identity")
    for identity in identities if isinstance(identities, list) else [identities] if isinstance(identities, dict) else []:
        if identity.pop("tools", None):
            not_carried.append("evidence.identity.tools")
    for child in body.get("components") or []:
        if isinstance(child, dict):
            _normalize_component_fields(child, scan_root, checkout, hide, not_carried)
    return body


def _canonical_component_id(body: dict[str, Any]) -> str:
    """Deterministic identity for unnamed components or flat inventories with volatile UUID refs."""
    basis = {k: v for k, v in body.items() if k != "bom-ref"}
    return sha256_bytes(json_bytes(basis))[:16]


def _build_injective_names(refs: Iterable[str], subject_key: str, hide: Callable[[str], str], root_orig: str | None) -> dict[str, str]:
    """Map every distinct original bom-ref to a strictly unique local bom-ref."""
    names: dict[str, str] = {}
    used: set[str] = {ROOT}
    if root_orig is not None:
        names[root_orig] = ROOT
    for ref in sorted(set(refs)):
        if ref == root_orig:
            continue
        candidate = ref[len(subject_key) + 1:] if ref.startswith(subject_key + "#") else hide(ref)
        if not candidate or candidate in used:
            candidate = f"{candidate or 'ref'}-{sha256_text(ref)[:8]}"
        while candidate in used:
            candidate = f"{candidate}-{sha256_text(ref + candidate)[:4]}"
        used.add(candidate)
        names[ref] = candidate
    return names


def expected_root_identities(snapshot: dict[str, Any], unit: dict[str, Any]) -> set[tuple[str, str, str]]:
    """Return known (group, name, literal_version) tuples for a unit's declared project(s) with no wildcards."""
    members = set(unit.get("members") or [])
    if not members:
        return set()
    identities: set[tuple[str, str, str]] = set()
    for section in ((snapshot.get("profile") or {}).get("declarations") or {}, (snapshot.get("profile") or {}).get("projects") or {}):
        for proj in section.get("projects") or []:
            if proj.get("id") not in members:
                continue
            reqs = proj.get("requirements") or []
            m_group = str(next((r.get("value") for r in reqs if r.get("kind") == "maven-groupId" and r.get("value")), ""))
            m_art = str(next((r.get("value") for r in reqs if r.get("kind") == "maven-artifactId" and r.get("value")), ""))
            m_ver = str(next((r.get("value") for r in reqs if r.get("kind") == "maven-version" and r.get("value")), ""))
            m_parent = str(next((r.get("value") for r in reqs if r.get("kind") == "maven-parent" and r.get("value")), ""))
            if m_parent and m_parent.count(":") >= 2:
                p_group, _, p_ver = m_parent.split(":", 2)
                if not m_group and p_group:
                    m_group = p_group
                if not m_ver and p_ver:
                    m_ver = p_ver
            if "${" in m_ver:
                m_ver = ""
            if "${" in m_group:
                m_group = ""
            if m_art:
                identities.add((m_group, m_art, m_ver))
                continue
            go_mod = str(next((r.get("value") for r in reqs if r.get("kind") == "go-module" and r.get("value")), ""))
            if go_mod:
                identities.add(("", go_mod, ""))
                continue
            if proj.get("name"):
                pname = str(proj["name"])
                pver = str(proj.get("version") or "")
                if "${" in pver:
                    pver = ""
                if pname.startswith("@") and "/" in pname:
                    scope, short = pname.split("/", 1)
                    identities.add((scope, short, pver))
                else:
                    identities.add(("", pname, pver))
    return identities


def expected_unit_frameworks(snapshot: dict[str, Any], unit: dict[str, Any]) -> list[str]:
    """Return statically declared target frameworks (e.g., .NET net8.0;net9.0) for a unit from snapshot evidence."""
    members = set(unit.get("members") or [])
    if not members:
        return []
    found: set[str] = set()
    for proj in ((snapshot.get("profile") or {}).get("declarations") or {}).get("projects") or []:
        if proj.get("id") not in members:
            continue
        for req in proj.get("requirements") or []:
            if req.get("kind") == "target-framework" and req.get("state") == "declared" and req.get("value"):
                found.add(str(req["value"]))
    for req in ((snapshot.get("profile") or {}).get("environments") or {}).get("requirements") or []:
        if req.get("project_id") in members and req.get("kind") == "target-framework" and req.get("state") == "declared" and req.get("value"):
            found.add(str(req["value"]))
    return sorted(found)


def _check_root_identity(root: dict[str, Any], subject: Subject, expected_roots: set[tuple[str, str, str]]) -> str:
    """Classify root identity against declared (group, name, literal_version): 'match', 'unverified', or 'mismatch'."""
    if not expected_roots:
        return "match"
    # Directory/file roots (e.g., Syft type="file" or synthetic subject.id placeholder) are unverified roots, not contradictions.
    if root.get("type") == "file" or (
        not root.get("purl")
        and not root.get("group")
        and (_HOST_PATH.match(str(root.get("name") or "")) or root.get("name") == subject.id)
    ):
        return "unverified"
    r_group = str(root.get("group") or "")
    r_name = str(root.get("name") or "")
    r_ver = str(root.get("version") or "")
    r_purl = str(root.get("purl") or "")
    if r_purl.startswith("pkg:maven/"):
        body = r_purl.split("pkg:maven/", 1)[1].split("?", 1)[0]
        coord, _, pver = body.partition("@")
        if "/" in coord:
            pgroup, pname = coord.split("/", 1)
            if r_group and r_group != pgroup:
                return "mismatch"
            r_group = r_group or pgroup
            r_name = r_name or pname
        if pver and not r_ver:
            r_ver = pver
    elif r_purl.startswith("pkg:golang/"):
        body = r_purl.split("pkg:golang/", 1)[1].split("?", 1)[0]
        mod, _, pver = body.partition("@")
        if pver and not r_ver:
            r_ver = pver
        unverified_match = False
        for exp_group, exp_name, exp_ver in expected_roots:
            if not exp_group and mod == exp_name:
                if exp_ver and r_ver and r_ver != exp_ver:
                    continue
                if exp_ver and not r_ver:
                    unverified_match = True
                    continue
                return "match"
        return "unverified" if unverified_match else "mismatch"
    elif r_purl.startswith("pkg:npm/"):
        body = r_purl.split("pkg:npm/", 1)[1].split("?", 1)[0]
        coord, _, pver = body.partition("@")
        if pver and not r_ver:
            r_ver = pver
        if coord.startswith("%40"):
            coord = "@" + coord[3:]
        if coord.startswith("@") and "/" in coord:
            pscope, pname = coord.split("/", 1)
            r_group = r_group or pscope
            r_name = r_name or pname
    unverified_match = False
    for exp_group, exp_name, exp_ver in expected_roots:
        if exp_group:
            # Known group MUST match (no wildcard!).
            group_ok = (r_group == exp_group and r_name == exp_name) or (not r_group and r_name == f"{exp_group}:{exp_name}")
        else:
            group_ok = (not r_group and r_name == exp_name)
        if not group_ok:
            continue
        if exp_ver and r_ver and r_ver != exp_ver:
            continue
        if exp_ver and not r_ver:
            unverified_match = True
            continue
        return "match"
    return "unverified" if unverified_match else "mismatch"


def root_matches_expected(root: dict[str, Any], subject: Subject, expected_roots: set[tuple[str, str, str]]) -> bool:
    """Strictly verify an explicit application/library root against all positively known (group, name, version) fields."""
    return _check_root_identity(root, subject, expected_roots) != "mismatch"


def make_slice(
    subject: Subject,
    doc: dict[str, Any],
    result: GeneratorResult,
    *,
    report_sha256: str = "",
    expected_paths: Iterable[str] = (),
    foreign_paths: Iterable[str] = (),
    kept: set[int] | None = None,
    provenance: dict[str, Any] | None = None,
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
    not_carried = sorted(set(doc) & {"annotations", "declarations", "definitions", "externalReferences", "formulation", "signature", "vulnerabilities"})
    raw_edges = list(doc.get("dependencies") or [])
    is_flat = not raw_edges

    unnamed: Counter[str] = Counter()
    bodies: list[dict[str, Any]] = []
    flat_canonical: dict[str, str] = {}
    flat_used: Counter[str] = Counter()
    for component in components:
        copied = json.loads(json.dumps(component))
        _normalize_component_fields(copied, result.scan_root, result.checkout, hide, not_carried)
        orig_ref = copied.get("bom-ref")
        if orig_ref is None:
            digest = _canonical_component_id(copied)
            unnamed[digest] += 1
            orig_ref = f"unnamed-{digest}-{unnamed[digest]}"
            copied["bom-ref"] = orig_ref
        elif is_flat:
            if re.fullmatch(r"[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}", orig_ref):
                digest = _canonical_component_id(copied)
                flat_used[digest] += 1
                flat_canonical[orig_ref] = f"pkg-{digest}-{flat_used[digest]}"
        bodies.append(copied)

    services: list[dict[str, Any]] = []
    if kept is None:
        for svc in doc.get("services") or []:
            copied = json.loads(json.dumps(svc))
            _normalize_component_fields(copied, result.scan_root, result.checkout, hide, not_carried)
            services.append(copied)

    root_copy = None
    if root is not None:
        root_copy = json.loads(json.dumps(root))
        _normalize_component_fields(root_copy, result.scan_root, result.checkout, hide, not_carried)

    found: Counter[str] = Counter()
    _collect_refs([root_copy or {}, bodies, services], found)
    root_orig = root_copy.get("bom-ref") if isinstance(root_copy, dict) else None
    names = _build_injective_names(found.keys(), subject.key, hide, root_orig)
    if flat_canonical:
        used_names = set(names.values())
        for orig, canon in flat_canonical.items():
            if orig in names and orig != root_orig:
                target = canon
                while target in used_names:
                    target = f"{target}-x"
                used_names.discard(names[orig])
                used_names.add(target)
                names[orig] = target
    known = set(names)

    def finalize_node(body: dict[str, Any]) -> dict[str, Any]:
        return _map_refs(body, lambda ref: names.get(ref, ref), hide)

    if root_copy is None:
        body: dict[str, Any] = {"type": "application", "name": subject.id}
    else:
        body = finalize_node(root_copy)
        if not body.get("purl") and _HOST_PATH.match(body["name"]):
            body["name"] = subject.id  # a scanned path, not a project name

    recorded: dict[str, list[str]] = {"gap": [], "doubt": [], "not-carried": []}
    properties = []
    for entry in body.get("properties") or []:
        name = str(entry.get("name", "")) if isinstance(entry, dict) else ""
        if name.startswith(PROPERTY):
            key = name[len(PROPERTY):]
            if key in recorded and isinstance(entry.get("value"), str):
                recorded[key].append(entry["value"])
        else:
            properties.append(entry)
    body.pop("properties", None)
    if properties:
        body["properties"] = properties
    body["bom-ref"] = ROOT

    cross_slice_lost: list[str] = []
    dependencies: dict[str, list[str]] = {}
    provides: dict[str, list[str]] = {}
    for entry in raw_edges:
        if entry["ref"] in known:
            for target, edge_name in ((dependencies, "dependsOn"), (provides, "provides")):
                if edge_name == "dependsOn" or edge_name in entry:
                    children = entry.get(edge_name) or []
                    dropped_children = [c for c in children if c not in known]
                    if dropped_children and kept is not None:
                        cross_slice_lost.append(f"cross_slice_{edge_name}_dropped")
                    target[names[entry["ref"]]] = sorted({names[c] for c in children if c in known})

    if cross_slice_lost:
        not_carried.extend(cross_slice_lost)

    piece = Slice(
        subject=subject, tool=result.tool, tool_version=result.tool_version, report_sha256=report_sha256,
        spec_version=doc["specVersion"], root=body, components=[finalize_node(c) for c in bodies], services=[finalize_node(s) for s in services],
        dependencies=dependencies, provides=provides,
        resolved=result.has_resolved_graph, producer=_producer_claims(doc, known if kept is not None else None),
        gaps=sorted({*result.gaps, *recorded["gap"], *cross_slice_lost}), doubts=sorted({*result.doubts, *recorded["doubt"]}),
        provenance=dict(provenance or {}),
    )
    piece.not_carried = sorted({*not_carried, *recorded["not-carried"]})
    piece.components.sort(key=lambda c: c["bom-ref"])
    expected = set(expected_paths)
    paths = {loc for node in _all_nodes_recursive([piece.root, *piece.components, *piece.services]) for loc in _locations(node)}
    piece.located = bool(expected) and _match_paths(paths, expected, set(foreign_paths), False)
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


def _graph_node_refs(piece: Slice) -> tuple[set[str], bool]:
    """Return (graph_node_bom_refs, all_nodes_have_refs) for CycloneDX graph nodes ONLY (components + services).

    Metadata bom-refs (on licenses, occurrences, suppliers) are excluded from the dependency graph node set.
    """
    refs: set[str] = {ROOT}
    all_have_refs = True
    stack: list[dict[str, Any]] = []
    for child in piece.root.get("components") or []:
        if isinstance(child, dict):
            stack.append(child)
    for child in piece.root.get("services") or []:
        if isinstance(child, dict):
            stack.append(child)
    stack.extend(piece.components)
    stack.extend(piece.services)
    while stack:
        node = stack.pop()
        bref = node.get("bom-ref")
        if isinstance(bref, str) and bref:
            refs.add(bref)
        else:
            all_have_refs = False
        for child in node.get("components") or []:
            if isinstance(child, dict):
                stack.append(child)
        for child in node.get("services") or []:
            if isinstance(child, dict):
                stack.append(child)
    return refs, all_have_refs


def graph_is_closed(piece: Slice) -> bool:
    """Every component and service (recursively) has a bom-ref, an adjacency entry, and is reachable from root."""
    node_refs, all_have_refs = _graph_node_refs(piece)
    if not all_have_refs:
        return False
    return node_refs <= set(piece.dependencies) and node_refs <= compute_reachable({ROOT}, piece.dependencies)


def document_problems(doc: dict[str, Any]) -> list[str]:
    """Check references and official schema validity in finished output."""
    refs: Counter[str] = Counter()
    _collect_refs([_nodes(doc)], refs)
    problems = [f"duplicate:{ref}" for ref, count in refs.items() if count > 1]
    used = [(e["ref"], [*(e.get("dependsOn") or []), *(e.get("provides") or [])]) for e in doc.get("dependencies") or []]
    problems += [f"dangling:{ref}" for owner, children in used for ref in [owner, *children] if ref not in refs]
    problems += [f"dangling:{ref}" for c in doc.get("compositions") or [] for name in ("assemblies", "dependencies") for ref in c.get(name) or [] if ref not in refs]
    if validate_official_cyclonedx(doc):
        problems.append("official_schema_invalid")
    return sorted(set(problems))


# Asking dircue


@dataclass
class Check:
    """What a saved snapshot says about one slice's direct declarations, bindings, and graph."""

    present: list[str] = field(default_factory=list)  # corroborated supported_match rows ONLY
    observed: list[str] = field(default_factory=list)  # any present rows (distinct from corroboration)
    missing: list[str] = field(default_factory=list)
    conflicts: list[str] = field(default_factory=list)
    undecided: list[str] = field(default_factory=list)
    inventory_gaps: list[str] = field(default_factory=list)
    graph_gaps: list[str] = field(default_factory=list)
    doubts: list[str] = field(default_factory=list)
    root_missing: bool = False
    context_mismatch: bool = False
    limited: bool = False
    rows: list[dict[str, Any]] = field(default_factory=list)

    @property
    def wrong_subject(self) -> bool:
        """Declared packages are absent and not one is observed: this describes something else."""
        return bool(self.missing) and not self.present and not self.observed and not self.conflicts


def bindings_for(piece: Slice, report_sha256: str, snapshot_sha256: str, coverage: str) -> list[dict[str, Any]]:
    subject = piece.subject
    base: dict[str, Any] = {"report_sha256": report_sha256, "snapshot_sha256": snapshot_sha256, "scope": subject.scope, "coverage": coverage}
    base.update({k: v for k, v in (("framework", subject.framework), ("runtime", subject.runtime)) if v})
    if subject.kind != "unit":
        if subject.context_sha256:
            base["context_sha256"] = subject.context_sha256
        return [{**base, "target_id": subject.id}]

    member_ctx = dict(subject.member_contexts)
    rows: list[dict[str, Any]] = []
    if subject.members:
        for member in subject.members:
            row = {**base, "unit_id": subject.id, "member_id": member}
            ctx = member_ctx.get(member) or subject.context_sha256
            if ctx:
                row["context_sha256"] = ctx
            rows.append(row)
        if subject.context_sha256 and all(m in member_ctx for m in subject.members):
            rows.append({**base, "unit_id": subject.id, "context_sha256": subject.context_sha256})
    else:
        row = {**base, "unit_id": subject.id}
        if subject.context_sha256:
            row["context_sha256"] = subject.context_sha256
        rows.append(row)
    member_rows = [r for r in rows if "member_id" in r]
    if len(member_rows) == 1 and ROOT in piece.dependencies:
        member_rows[0]["root_ref_sha256"] = sha256_text(subject.key)
    return rows


def _is_limited(report: dict[str, Any]) -> bool:
    return any(report.get(name) for name in ("omitted_rows", "omitted_components", "omitted_edges", "omitted_traversals"))


def _binding_matches_subject(binding: dict[str, Any], subject: Subject) -> bool:
    assertion = binding.get("assertion") or {}
    if subject.kind != "unit":
        return assertion.get("target_id") == subject.id
    if assertion.get("unit_id") != subject.id:
        return False
    if assertion.get("scope") and assertion.get("scope") != subject.scope:
        return False
    if (assertion.get("framework") or "") != subject.framework:
        return False
    if (assertion.get("runtime") or "") != subject.runtime:
        return False
    return True


def _read_check(report: dict[str, Any], subject: Subject, *, isolated: bool = True) -> Check:
    check = Check(limited=_is_limited(report))
    if report.get("source_status") and report.get("source_status") != "matched_assertion":
        check.doubts.append(f"source_status:{report['source_status']}")
    for b in report.get("bindings") or []:
        if not _binding_matches_subject(b, subject):
            continue
        if b.get("source_status") and b["source_status"] != "matched_assertion":
            check.doubts.append(f"binding_source_status:{b['source_status']}")
        if b.get("root_status") in ("missing", "ambiguous"):
            check.root_missing = True
            check.inventory_gaps.append(f"binding_root_{b['root_status']}")
        if b.get("context_status") == "mismatch":
            check.context_mismatch = True
            check.inventory_gaps.append("binding_context_mismatch")

    if isolated:
        if report.get("conflicting_identities"):
            check.inventory_gaps.append("conflicting_identities")
        if any(c.get("hash_conflict") for c in report.get("components") or []):
            check.inventory_gaps.append("component_hash_conflict")
        if report.get("inventory_coverage") == "partial":
            check.inventory_gaps.append("reconcile_inventory_partial")
        if report.get("graph_coverage") == "partial" or "graph_incomplete" in (report.get("reasons") or []):
            check.graph_gaps.append("reconcile_graph_incomplete")
        if report.get("unresolved_refs"):
            check.graph_gaps.append("reconcile_unresolved_refs")
        if report.get("opaque_nodes"):
            check.doubts.append("reconcile_opaque_nodes")

    for row in report.get("comparisons") or []:
        if row.get("unit_id") != subject.id:
            continue
        if subject.scope == "runtime" and row.get("declared_scope") in _NOT_RUNTIME:
            continue
        if (row.get("framework") or "") and subject.framework and row.get("framework") != subject.framework:
            continue
        if (row.get("runtime") or "") and subject.runtime and row.get("runtime") != subject.runtime:
            continue
        check.rows.append(row)
        key = f"{row.get('member_id')}:{row.get('key')}"
        status = row.get("status")
        if row.get("presence") == "present":
            check.observed.append(key)
        if status == "missing_from_report":
            check.missing.append(key)
        elif status == "version_conflict":
            check.conflicts.append(key)
        elif status == "supported_match":
            check.present.append(key)
        elif status == "scope_excluded":
            continue
        else:
            check.undecided.append(key)
    return check


def audit_slices(binary: Path, snapshot: Path, pieces: list[Slice], work_dir: Path) -> dict[str, Check]:
    """Ask dircue what each slice would be missing if it were complete."""
    work_dir.mkdir(parents=True, exist_ok=True)
    snapshot_sha = sha256_bytes(snapshot.read_bytes())
    checks: dict[str, Check] = {}
    batches: list[list[tuple[Slice, bytes]]] = [[]]
    for piece in pieces:
        if piece.subject.kind != "unit":
            continue
        doc = subject_document(piece, spec_version=piece.spec_version)
        doc.pop("compositions")
        raw = json_bytes(doc)
        batch = batches[-1]
        rows = sum(max(1, len(p.subject.members) + 1) for p, _ in batch) + max(1, len(piece.subject.members) + 1)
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
            checks[piece.subject.key] = _read_check(report, piece.subject, isolated=True) if report else Check(limited=True)
    return checks


def settle(piece: Slice, check: Check) -> Slice:
    """Decide what may be claimed. Anything not established stays unknown. Idempotent across repeated audits."""
    existing_graph_only = set(piece.gaps) & _GRAPH_ONLY_GAPS
    inv_gaps = {
        *(set(piece.gaps) - _GRAPH_ONLY_GAPS),
        *(f"declared_package_missing:{k}" for k in check.missing),
        *(f"declared_version_differs:{k}" for k in check.conflicts),
        *check.inventory_gaps,
    }
    graph_gaps = existing_graph_only | set(check.graph_gaps)
    piece.gaps = sorted(inv_gaps | (graph_gaps if piece.resolved else set()))
    doubts = {
        *piece.doubts,
        *(f"declaration_undecided:{k}" for k in check.undecided),
        *(graph_gaps if not piece.resolved else ()),
        *check.doubts,
    }
    if check.limited:
        doubts.add("audit_limit_reached")
    if not check.present and not piece.located:
        doubts.add("subject_unconfirmed")
    piece.doubts = sorted(doubts)
    supported = piece.resolved and not piece.doubts
    closed = graph_is_closed(piece)

    if inv_gaps:
        piece.inventory = "incomplete"
    else:
        piece.inventory = piece.producer.get("inventory") or ("complete" if supported else "unknown")

    if inv_gaps or (graph_gaps and piece.resolved):
        piece.graph = "incomplete"
    elif piece.producer.get("graph"):
        piece.graph = piece.producer["graph"]
    elif piece.resolved and not closed:
        piece.graph = "incomplete"
    elif supported and closed:
        piece.graph = "complete"
    else:
        piece.graph = "unknown"
    return piece


def admit_slice_root(piece: Slice, expected_roots: set[tuple[str, str, str]] | None) -> list[str]:
    """Common root-identity admission check applied identically to fresh, cached, and baseline slices."""
    if piece.subject.kind == "unit" and expected_roots:
        verdict = _check_root_identity(piece.root, piece.subject, expected_roots)
        if verdict == "mismatch":
            return ["wrong_root_identity"]
        if verdict == "unverified" and piece.resolved and "root_identity_unverified" not in piece.doubts:
            piece.doubts = sorted({*piece.doubts, "root_identity_unverified"})
    return []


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
    expected_roots: set[tuple[str, str, str]] | None = None,
    provenance: dict[str, Any] | None = None,
) -> tuple[Slice | None, list[str]]:
    """Validate one generator run, apply unified admission checks, audit against snapshot, and settle claims."""
    if result.exit_code != 0:
        return None, ["nonzero_exit"]
    doc, issues = validate_report(
        result.output_bytes, expected_paths=expected_paths, foreign_paths=foreign_paths, same_directory=False,
        scan_root=result.scan_root, checkout=result.checkout, max_spec_version=max_spec_version,
    )
    if doc is None:
        return None, issues
    piece = make_slice(
        subject, doc, result, report_sha256=sha256_bytes(result.output_bytes),
        expected_paths=expected_paths, foreign_paths=foreign_paths, provenance=provenance,
    )
    root_issues = admit_slice_root(piece, expected_roots)
    if root_issues:
        return None, root_issues
    if subject.kind != "unit" and not piece.components:
        return None, ["empty_components"]
    check = audit_slices(binary, snapshot, [piece], work_dir).get(subject.key, Check())
    if check.wrong_subject:
        return None, ["empty_components" if not piece.components else "wrong_target_output"]
    if check.rows and not piece.components:
        return None, ["empty_components"]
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
    """Put whole slices side by side under one document root."""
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


def _present_scoped(rows: list[dict[str, Any]]) -> set[tuple[Any, ...]]:
    return {
        (r.get("unit_id"), r.get("member_id"), r.get("key"), r.get("declared_scope") or "")
        for r in rows if r.get("presence") == "present"
    }


def assemble(binary: Path, snapshot: Path, pieces: list[Slice], gaps: Iterable[str], out: Path, bindings_out: Path, checks: dict[str, Check], **options: Any) -> Assembled:
    """Write the combined document, validate against official schema, and make dircue's read-back audit strictly authoritative."""
    snapshot_sha = sha256_bytes(snapshot.read_bytes())
    found = sorted(set(gaps))
    problems: list[str] = []
    for _ in range(4):
        doc = combine(pieces, found, **options)
        raw = json_bytes(doc)
        out.write_bytes(raw)
        rows = [row for p in sorted(pieces, key=lambda p: p.subject.key) for row in bindings_for(p, sha256_bytes(raw), snapshot_sha, "complete" if p.inventory == p.graph == "complete" else "partial")]
        bindings_out.write_bytes(json_bytes(rows))
        new: list[str] = document_problems(doc)
        changed_slice = False
        result = None
        try:
            result = reconcile(binary, snapshot, [("cyclonedx-json", out)], bindings_out if rows else None, RECONCILE_LIMITS)
            report = result["reports"][0]
            if _is_limited(report):
                new.append("combined_audit_limit_reached")
            else:
                if report.get("conflicting_identities"):
                    new.append("combined_conflicting_identities")
                if any(c.get("hash_conflict") for c in report.get("components") or []):
                    new.append("combined_hash_conflict")
                if report.get("unresolved_refs"):
                    new.append("combined_unresolved_refs")
                before = {row for p in pieces for row in _present_scoped(checks.get(p.subject.key, Check()).rows)}
                after = _present_scoped(report.get("comparisons") or [])
                new += [f"lost_in_combined_document:{':'.join(map(str, row[:3]))}" for row in sorted(before - after, key=str)]
                for piece in pieces:
                    if piece.subject.kind != "unit":
                        continue
                    prev_state = (piece.inventory, piece.graph, tuple(piece.gaps), tuple(piece.doubts))
                    final_check = _read_check(report, piece.subject, isolated=False)
                    if final_check.missing or final_check.conflicts or final_check.undecided or final_check.inventory_gaps or final_check.graph_gaps or final_check.doubts:
                        if checks.get(piece.subject.key) and checks[piece.subject.key].present:
                            final_check.present = sorted({*final_check.present, *checks[piece.subject.key].present})
                        settle(piece, final_check)
                        if (piece.inventory, piece.graph, tuple(piece.gaps), tuple(piece.doubts)) != prev_state:
                            changed_slice = True
        except DircueError:
            new.append("combined_document_not_audited")
        if set(new) <= set(found) and not changed_slice:
            return Assembled(doc, raw, rows, result, found, problems)
        problems = sorted({*problems, *new})
        found = sorted({*found, *new})
    return Assembled(doc, raw, rows, result, found, problems)


# Reading snapshots


def snapshot_units(snapshot: dict[str, Any]) -> dict[str, dict[str, Any]]:
    return {u["id"]: u for u in ((snapshot.get("map") or {}).get("resolution_units") or {}).get("units") or []}


def unit_paths(unit: dict[str, Any], snapshot: dict[str, Any] | None = None) -> set[str]:
    paths = {*(unit.get("members") or []), *(i["path"] for i in unit.get("inputs") or [] if i.get("path"))}
    if snapshot is not None:
        members = set(unit.get("members") or [])
        for ctx in ((snapshot.get("profile") or {}).get("lockfiles") or {}).get("contexts") or []:
            if ctx.get("manifest_path") in members or ctx.get("project_id") in members:
                if ctx.get("association_state") == "observed" and ctx.get("lockfile_path"):
                    paths.add(ctx["lockfile_path"])
    return paths


def foreign_paths(unit_id: str, units: dict[str, dict[str, Any]], snapshot: dict[str, Any] | None = None) -> set[str]:
    """Paths that belong to other units and not to this one."""
    return set().union(*(unit_paths(u, snapshot) for key, u in units.items() if key != unit_id)) - unit_paths(units[unit_id], snapshot) if len(units) > 1 else set()


def saved_contexts(snapshot: dict[str, Any], subject: Subject) -> tuple[str, tuple[tuple[str, str], ...]]:
    """Return (unit_or_target_context_sha256, sorted ((member_id, sha256), ...)) for this subject and scope."""
    rows = {(c.get("kind"), c.get("id"), c.get("scope")): c.get("sha256", "") for c in snapshot.get("contexts") or []}
    if subject.kind != "unit":
        return rows.get(("target", subject.id, subject.scope), ""), ()
    unit_ctx = rows.get(("unit", subject.id, subject.scope), "")
    member_ctxs = tuple(sorted((m, rows[("member", m, subject.scope)]) for m in subject.members if ("member", m, subject.scope) in rows))
    return unit_ctx, member_ctxs


def saved_context(snapshot: dict[str, Any], subject: Subject) -> str:
    """Backward-compatible helper returning the primary saved context digest if any."""
    unit_ctx, member_ctxs = saved_contexts(snapshot, subject)
    return unit_ctx or (member_ctxs[0][1] if member_ctxs else "")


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


def _member_has_verified_lockfile(snapshot: dict[str, Any], unit: dict[str, Any], member_id: str) -> bool:
    """Whether dircue observed a matching lockfile for this specific member."""
    eco = str(unit.get("ecosystem") or "")
    contexts = [
        c for c in ((snapshot.get("profile") or {}).get("lockfiles") or {}).get("contexts") or []
        if c.get("manifest_path") == member_id or c.get("project_id") == member_id
    ]
    if contexts:
        return all(
            c.get("association_state") == "observed"
            and bool(c.get("checks"))
            and all(ch.get("status") == "match" for ch in c.get("checks") or [])
            for c in contexts
        )
    if eco in ("npm", "pnpm", "yarn", "bun", "nuget"):
        return False
    # For Cargo/uv/Poetry/Composer/etc., require an actual lockfile role input in the unit.
    return any(_LOCKED_ROLES & set(inp.get("roles") or []) for inp in unit.get("inputs") or [])


def _unit_has_verified_lockfile(snapshot: dict[str, Any], unit: dict[str, Any]) -> bool:
    """Whether every member of this unit has a verified matching lockfile."""
    members = list(unit.get("members") or [])
    if not members:
        return False
    return all(_member_has_verified_lockfile(snapshot, unit, m) for m in members)


def _is_exact_pin_unlocked(spec: str, ecosystem: str) -> bool:
    """Allowlist strictly exact, non-moving version pins when no verified lockfile covers the member."""
    v = spec.strip()
    if not v or "${" in v or v.endswith("-SNAPSHOT") or v in _FLOATING_TOKENS:
        return False
    if ecosystem in ("maven", "gradle"):
        return not bool(_MAVEN_RANGE.search(v))
    if ecosystem in ("npm", "pnpm", "yarn", "bun"):
        # Only exact X.Y.Z semver is pinned; 1.x, 1.2, beta, ^1.0.0, ~1.0.0, >=, * are all moving!
        return bool(_EXACT_SEMVER_RE.fullmatch(v))
    if ecosystem in ("python", "python-uv"):
        # Single-token PEP 508 spec (e.g. 'flask==3.1.0' vs 'requests>=2.0' vs 'requests').
        head = v.split(";", 1)[0].strip()
        if "==" not in head or any(op in head for op in (">=", "<=", "~=", "!=", ">", "<", ",")):
            return False
        _, ver = head.split("==", 1)
        ver = ver.strip()
        return bool(ver) and "*" not in ver
    if ecosystem == "cargo":
        # Cargo treats bare '1.2.3' as caret range '^1.2.3'; only explicit '=X.Y.Z' is exact.
        return v.startswith("=") and len(v) > 1 and not any(ch in v[1:] for ch in (",", "*", "<", ">", "^", "~", " "))
    if ecosystem == "nuget":
        # Exact NuGet pin is [X.Y.Z] without wildcard or comma; plain 1.0.0 is minimum, 2.* is floating.
        if "*" in v:
            return False
        if v.startswith("[") and v.endswith("]"):
            inner = v[1:-1].strip()
            return bool(inner) and "," not in inner and "*" not in inner
        return not bool(_MAVEN_RANGE.search(v))
    return True


def has_moving_version(unit: dict[str, Any], snapshot: dict[str, Any] | None = None) -> bool:
    """Whether any member of the unit declares an unpinned/floating/moving dependency."""
    eco = str(unit.get("ecosystem") or "")
    for cond in unit.get("conditions") or []:
        code = cond.get("code") if isinstance(cond, dict) else str(cond)
        if code in ("maven_version_range", "floating_version", "nuget_floating_version"):
            return True
    unit_locked = snapshot is not None and _unit_has_verified_lockfile(snapshot, unit)
    for ref in unit.get("external_references") or []:
        val = str(ref.get("value") or "")
        version_part = val.rsplit(":", 1)[-1] if eco in ("maven", "gradle") and ":" in val else val.rsplit("@", 1)[-1] if "@" in val else val
        if unit_locked and not version_part.endswith("-SNAPSHOT") and version_part not in ("LATEST", "RELEASE"):
            continue
        if not _is_exact_pin_unlocked(version_part, eco):
            return True
    if snapshot is not None:
        members = set(unit.get("members") or [])
        for section in ((snapshot.get("profile") or {}).get("declarations") or {}, (snapshot.get("profile") or {}).get("projects") or {}):
            for proj in section.get("projects") or []:
                pid = str(proj.get("id") or "")
                if pid not in members:
                    continue
                member_locked = _member_has_verified_lockfile(snapshot, unit, pid)
                for req in [*(proj.get("requirements") or []), *(proj.get("references") or [])]:
                    kind = str(req.get("kind") or "")
                    if "dependency" not in kind and "package-reference" not in kind and "requirement" not in kind:
                        continue
                    val = str(req.get("value") or "").strip()
                    if not val:
                        continue
                    if eco in ("python", "python-uv"):
                        spec_to_check = val
                    elif eco in ("maven", "gradle"):
                        parts = val.split(":")
                        spec_to_check = parts[-1] if len(parts) >= 3 else ""
                    elif eco in ("npm", "pnpm", "yarn", "bun", "nuget"):
                        spec_to_check = val.rsplit("@", 1)[1] if "@" in val else ""
                    elif eco == "cargo":
                        parts = val.split(None, 1)
                        spec_to_check = parts[1].strip() if len(parts) == 2 else ""
                    else:
                        continue
                    if member_locked and not spec_to_check.endswith("-SNAPSHOT") and spec_to_check not in ("LATEST", "RELEASE"):
                        continue
                    if not _is_exact_pin_unlocked(spec_to_check, eco):
                        return True
    return False


def unit_cache_key(
    snapshot: dict[str, Any],
    unit: dict[str, Any],
    *,
    tool: str,
    tool_digest: str,
    normalized_argv: Iterable[str] = (),
    osv_setup: str = "",
    scope: str = "runtime",
    framework: str = "",
    runtime: str = "",
    context_sha256: str = "",
    member_contexts: Iterable[tuple[str, str]] = (),
    extra_input_digests: Iterable[tuple[str, str]] = (),
    freshness_bucket: str = "",
    materialization_mode: str = "raw-git-tree-blobs-v1",
) -> str | None:
    """Derive a content-addressed cache key strictly from a complete dircue unit fingerprint.

    Returns None whenever tool identity is missing, the fingerprint is incomplete,
    any extra input digest is unverified, ancestor inputs were uninspected, or a
    floating/moving version could resolve differently without local file edits.
    """
    if not tool or not tool_digest:
        return None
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
    if has_moving_version(unit, snapshot):
        return None
    extras_list = sorted((str(k), str(v)) for k, v in extra_input_digests)
    if any(v.startswith("unverified:") or not v for _, v in extras_list):
        return None
    res_units = (snapshot.get("map") or {}).get("resolution_units") or {}
    payload = {
        "schema": "dircue-unit-cache-key-v3",
        "unit_id": unit["id"],
        "fingerprint_algorithm": fp.get("algorithm") or "sha256",
        "fingerprint_digest": fp["digest"],
        "fingerprint_rule_set": fp.get("rule_set") or "",
        "adapter_version": unit.get("adapter_version") or res_units.get("rule_set") or "",
        "tool": tool,
        "tool_digest": tool_digest,
        "argv": list(normalized_argv),
        "osv_setup": osv_setup,
        "scope": scope,
        "framework": framework,
        "runtime": runtime,
        "context_sha256": context_sha256,
        "member_contexts": sorted([list(pair) for pair in member_contexts]),
        "extra_input_digests": [list(pair) for pair in extras_list],
        "freshness_bucket": freshness_bucket,
        "materialization_mode": materialization_mode,
    }
    return sha256_bytes(json_bytes(payload))


def _atomic_write(path: Path, data: bytes) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp = tempfile.mkstemp(prefix=f".{path.name}.", dir=path.parent)
    try:
        with os.fdopen(fd, "wb") as fh:
            fh.write(data)
        os.replace(tmp, path)
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


def _valid_str_pairs(value: Any) -> list[tuple[str, str]] | None:
    if value is None:
        return []
    if not isinstance(value, list):
        return None
    out: list[tuple[str, str]] = []
    for item in value:
        if not isinstance(item, list) or len(item) != 2 or not all(isinstance(x, str) for x in item):
            return None
        out.append((item[0], item[1]))
    return out


class FingerprintCache:
    """Portable content-addressed store for per-unit CycloneDX SBOMs and their raw originals."""

    def __init__(self, directory: Path, *, read_only: bool = False) -> None:
        self.directory = directory.resolve()
        self.read_only = read_only

    def _entry_path(self, cache_key: str) -> Path:
        return self.directory / f"{cache_key}.cdx.json"

    def _raw_path(self, cache_key: str) -> Path:
        return self.directory / f"{cache_key}.raw.json"

    def _meta_path(self, cache_key: str) -> Path:
        return self.directory / f"{cache_key}.meta.json"

    def store(
        self,
        cache_key: str,
        piece: Slice,
        *,
        raw_report_bytes: bytes | None = None,
        spec_version: str = "1.6",
        timestamp: str | None = None,
        tool_digest: str = "",
        normalized_argv: Iterable[str] = (),
        osv_setup: str = "",
        freshness_bucket: str = "",
    ) -> None:
        if self.read_only:
            return
        self.directory.mkdir(parents=True, exist_ok=True)
        norm_bytes = json_bytes(subject_document(piece, spec_version=spec_version, timestamp=timestamp))
        has_raw = False
        if raw_report_bytes is not None and sha256_bytes(raw_report_bytes) == piece.report_sha256:
            _atomic_write(self._raw_path(cache_key), raw_report_bytes)
            has_raw = True
        _atomic_write(self._entry_path(cache_key), norm_bytes)
        meta = {
            "schema": "dircue-cache-meta-v3",
            "cache_key": cache_key,
            "sha256": sha256_bytes(norm_bytes),
            "subject_id": piece.subject.id,
            "scope": piece.subject.scope,
            "framework": piece.subject.framework,
            "runtime": piece.subject.runtime,
            "context_sha256": piece.subject.context_sha256,
            "member_contexts": [list(p) for p in piece.subject.member_contexts],
            "tool": piece.tool,
            "tool_version": piece.tool_version,
            "tool_digest": tool_digest or piece.provenance.get("tool_digest", ""),
            "normalized_argv": list(normalized_argv or piece.provenance.get("normalized_argv", ())),
            "osv_setup": osv_setup or piece.provenance.get("osv_setup", ""),
            "freshness_bucket": freshness_bucket,
            "original_report_sha256": piece.report_sha256,
            "has_raw_original": has_raw,
            "caller_claims_resolved": piece.resolved,
            "gaps": list(piece.gaps),
            "doubts": list(piece.doubts),
            "producer": dict(piece.producer),
            "provenance": dict(piece.provenance),
        }
        _atomic_write(self._meta_path(cache_key), json_bytes(meta))

    def lookup(
        self,
        cache_key: str,
        subject: Subject,
        *,
        expected_paths: Iterable[str],
        foreign_paths: Iterable[str] = (),
        max_spec_version: str = "1.7",
        expected_roots: set[tuple[str, str, str]] | None = None,
        expected_tool: str = "",
        expected_tool_digest: str = "",
        expected_argv: Iterable[str] | None = None,
        expected_osv_setup: str | None = None,
        expected_freshness_bucket: str | None = None,
    ) -> tuple[Slice, bytes | None] | None:
        entry, raw_file, meta_file = self._entry_path(cache_key), self._raw_path(cache_key), self._meta_path(cache_key)
        if not entry.is_file() or not meta_file.is_file():
            return None
        try:
            if meta_file.stat().st_size > MAX_META_BYTES or entry.stat().st_size > MAX_REPORT_BYTES:
                return None
            meta = json.loads(meta_file.read_text(encoding="utf-8"))
            norm_bytes = entry.read_bytes()
        except (OSError, ValueError):
            return None
        if not isinstance(meta, dict) or meta.get("cache_key") != cache_key:
            return None
        if not isinstance(meta.get("sha256"), str) or not _SHA256_RE.fullmatch(meta["sha256"]) or sha256_bytes(norm_bytes) != meta["sha256"]:
            return None
        if meta.get("subject_id") != subject.id or meta.get("scope") != subject.scope:
            return None
        if not isinstance(meta.get("framework", ""), str) or meta.get("framework", "") != subject.framework:
            return None
        if not isinstance(meta.get("runtime", ""), str) or meta.get("runtime", "") != subject.runtime:
            return None
        if not isinstance(meta.get("context_sha256", ""), str) or meta.get("context_sha256", "") != subject.context_sha256:
            return None
        mc = _valid_str_pairs(meta.get("member_contexts"))
        if mc is None or sorted(mc) != sorted(subject.member_contexts):
            return None
        if not isinstance(meta.get("tool"), str) or not isinstance(meta.get("tool_version"), str):
            return None
        if not isinstance(meta.get("tool_digest", ""), str) or not isinstance(meta.get("osv_setup", ""), str):
            return None
        if not isinstance(meta.get("freshness_bucket", ""), str):
            return None
        if not _is_list_of(str, meta.get("normalized_argv")) or not _is_list_of(str, meta.get("gaps")) or not _is_list_of(str, meta.get("doubts")):
            return None
        if expected_tool and meta.get("tool") != expected_tool:
            return None
        if expected_tool_digest and meta.get("tool_digest") != expected_tool_digest:
            return None
        if expected_argv is not None and list(meta.get("normalized_argv") or []) != list(expected_argv):
            return None
        if expected_osv_setup is not None and meta.get("osv_setup", "") != expected_osv_setup:
            return None
        if expected_freshness_bucket is not None and meta.get("freshness_bucket", "") != expected_freshness_bucket:
            return None
        orig_sha = meta.get("original_report_sha256")
        if not isinstance(orig_sha, str) or not _SHA256_RE.fullmatch(orig_sha):
            return None
        raw_bytes: bytes | None = None
        if meta.get("has_raw_original"):
            if not raw_file.is_file():
                return None
            try:
                if raw_file.stat().st_size > MAX_REPORT_BYTES:
                    return None
                raw_bytes = raw_file.read_bytes()
            except OSError:
                return None
            if sha256_bytes(raw_bytes) != orig_sha:
                return None
        doc, _ = validate_report(norm_bytes, expected_paths=expected_paths, foreign_paths=foreign_paths, same_directory=False, max_spec_version=max_spec_version)
        if doc is None:
            return None
        prov = meta.get("provenance")
        if prov is not None and not isinstance(prov, dict):
            return None
        res = GeneratorResult(
            meta["tool"], meta["tool_version"], 0,
            scope=subject.scope, has_resolved_graph=bool(meta.get("caller_claims_resolved")),
            framework=subject.framework, runtime=subject.runtime,
            gaps=tuple(meta.get("gaps") or ()), doubts=tuple(meta.get("doubts") or ()),
            tool_digest=meta.get("tool_digest", ""),
            normalized_argv=tuple(meta.get("normalized_argv") or ()),
            osv_setup=meta.get("osv_setup", ""),
        )
        piece = make_slice(
            subject, doc, res, report_sha256=orig_sha,
            expected_paths=expected_paths, foreign_paths=foreign_paths, provenance=prov or {},
        )
        if admit_slice_root(piece, expected_roots):
            return None
        if isinstance(meta.get("producer"), dict) and all(isinstance(k, str) and isinstance(v, str) for k, v in meta["producer"].items()):
            piece.producer = {**piece.producer, **meta["producer"]}
        return piece, raw_bytes
