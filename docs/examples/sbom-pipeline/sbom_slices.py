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
from datetime import datetime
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
from urllib.parse import unquote, urlsplit, urlunsplit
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
_ALL_HASH_LENGTHS = {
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
    "Streebog-256": 64,
    "Streebog-512": 128,
}
_HEX_RE = re.compile(r"^[0-9a-fA-F]+$")
_SHA256_RE = re.compile(r"^[0-9a-f]{64}$")
_GIT_OID_RE = re.compile(r"^(?:[0-9a-f]{40}|[0-9a-f]{64})$")
_URI_FORMAT_RE = re.compile(r"^[A-Za-z][A-Za-z0-9+.-]*:")
_RFC3339_RE = re.compile(
    r"^(\d{4})-(\d{2})-(\d{2})[Tt](\d{2}):(\d{2}):(\d{2})(?:\.\d+)?(?:[Zz]|([+-])(\d{2}):(\d{2}))$"
)
# Match scheme:// URLs AND protocol-relative //host/path URLs.
_ANY_URL_RE = re.compile(r"(?:\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s\"'<>]+|(?<![a-zA-Z0-9+.:/-])//[^\s\"'<>]+)")
# Scrub entire Authorization / Proxy-Authorization header values (including "token ...", Basic, Bearer, and multi-param Digest).
_AUTH_HEADER_RE = re.compile(r"(?i)\b((?:proxy[-_])?authorization)\s*[:=]\s*([^\r\n]+)")
_AUTH_SCHEME_RE = re.compile(
    r"(?i)\b(bearer|basic|digest)\s+((?:[a-z0-9_.-]+\s*=\s*(?:\"[^\"]*\"|'[^']*'|[^\s,;\"'<>]+)\s*,?\s*)+|\[redacted\]|\"[^\"]+\"|'[^']+'|[^\s,;\"'<>]+)"
)
# Match secret KV pairs including compound identifiers (aws_secret_access_key=...) and JSON-in-string ("password":"...").
_SECRET_WORDS = r"(?:password|passwd|passphrase|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|credentials|authorization)"
_JSON_SECRET_RE = re.compile(
    rf"(?i)(\"[A-Za-z0-9_.-]*{_SECRET_WORDS}[A-Za-z0-9_.-]*\"\s*:\s*)(\"\[redacted\]\"|\"[^\"]*\"|'[^']*'|[^\s,}}\]]+)"
)
_SECRET_KV_RE = re.compile(
    rf"(?i)(?<![A-Za-z0-9_.-])([A-Za-z0-9_.-]*{_SECRET_WORDS}[A-Za-z0-9_.-]*)\s*([:=])\s*(\[redacted\]|\"[^\"]*\"|'[^']*'|[^\s,;\"'<>}}\]]+)"
)
_CAMEL_BOUNDARY_RE = re.compile(r"([a-z0-9])([A-Z])")
_CAMEL_ACRONYM_RE = re.compile(r"([A-Z]+)([A-Z][a-z])")
_SENSITIVE_PROP_NAME_RE = re.compile(
    r"(?i)(?:^|[:_./-])(password|passwd|passphrase|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|credential|credentials|auth|authorization|bearer|cookie|jwt|oauth|pat|apikey|pwd)(?:$|[:_./-])"
)
_EMBEDDED_PURL_RE = re.compile(r"(?i)pkg:[a-z0-9+.-]+/[^\s\"'<>]+")
_ENCODED_URL_RE = re.compile(r"(?i)[a-z][a-z0-9+.-]*%3a%2f%2f[^\s\"'<>]+")
_PUBLISHABLE_PROPERTY_PREFIXES = ("dircue:example:", "syft:", "cdx:", "osv:", "osv-scanner:", "aquasecurity:")
_UNRESOLVED_COORD = "\x00unresolved"
_ECOSYSTEM_PURL_TYPES = {
    "maven": {"maven"},
    "gradle": {"maven"},
    "npm": {"npm"},
    "pnpm": {"npm"},
    "yarn": {"npm"},
    "bun": {"npm"},
    "go": {"golang"},
    "nuget": {"nuget"},
    "dotnet": {"nuget"},
    "python": {"pypi"},
    "python-uv": {"pypi"},
    "cargo": {"cargo"},
}
_ARCHIVE_SUFFIXES = (
    ".jar", ".war", ".ear", ".zip", ".tar", ".tgz", ".gz", ".bz2", ".xz",
    ".whl", ".nupkg", ".apk", ".rpm", ".deb", ".egg", ".gem", ".crate",
)
_WEAKEN_CLAIMS = {"incomplete", "unknown"}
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
_FLOATING_TOKENS = {"latest", "release", "latest.release", "latest.integration", "*"}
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


def is_valid_rfc3339(value: Any) -> bool:
    """Return whether value is a valid RFC 3339 date-time string with explicit timezone (offset minutes 00-59)."""
    if not isinstance(value, str):
        return False
    m = _RFC3339_RE.fullmatch(value)
    if not m:
        return False
    if m.group(7) is not None:
        tz_h, tz_m = int(m.group(8)), int(m.group(9))
        if tz_h > 23 or tz_m > 59:
            return False
    try:
        iso = value[:-1] + "+00:00" if value[-1] in ("Z", "z") else value
        dt = datetime.fromisoformat(iso)
        return dt.tzinfo is not None
    except ValueError:
        return False


def validate_timestamp(timestamp: str | None) -> str | None:
    if timestamp is None:
        return None
    if not is_valid_rfc3339(timestamp):
        raise ValueError(f"timestamp must be a valid RFC 3339 date-time with timezone (e.g. 2026-01-01T00:00:00Z): {timestamp!r}")
    return timestamp


def redact_url_text(text: str) -> str:
    """Strip userinfo, query/fragment, ambiguous '@' URLs, Bearer/Basic/Digest tokens, and secret KV pairs."""
    def _clean(match: re.Match[str]) -> str:
        raw = match.group(0)
        try:
            parts = urlsplit(raw)
        except ValueError:
            return "[redacted-url]"
        if "@" in parts.path or "@" in parts.query or "@" in parts.fragment:
            return "[redacted-ambiguous-url]"
        if not parts.netloc:
            return urlunsplit((parts.scheme, "", parts.path, "", ""))
        host = parts.hostname or ""
        if ":" in host and not host.startswith("["):
            host = f"[{host}]"
        try:
            port = parts.port
        except ValueError:
            return "[redacted-url]"
        netloc = f"{host}:{port}" if port is not None else host
        return urlunsplit((parts.scheme, netloc, parts.path, "", ""))

    cleaned = _ANY_URL_RE.sub(_clean, text)
    cleaned = _AUTH_HEADER_RE.sub(lambda m: m.group(0) if m.group(2).strip() == "[redacted]" else f"{m.group(1)}: [redacted]", cleaned)
    cleaned = _AUTH_SCHEME_RE.sub(lambda m: m.group(0) if m.group(2).strip() == "[redacted]" else f"{m.group(1)} [redacted]", cleaned)
    cleaned = _JSON_SECRET_RE.sub(lambda m: m.group(0) if m.group(2) == '"[redacted]"' else f'{m.group(1)}"[redacted]"', cleaned)
    return _SECRET_KV_RE.sub(lambda m: m.group(0) if m.group(3) in ("[redacted]", '"[redacted]"', "'[redacted]'") else f"{m.group(1)}{m.group(2)}[redacted]", cleaned)


def _is_sensitive_name(name: str) -> bool:
    norm = _CAMEL_ACRONYM_RE.sub(r"\1_\2", name)
    norm = _CAMEL_BOUNDARY_RE.sub(r"\1_\2", norm)
    return bool(_SENSITIVE_PROP_NAME_RE.search(norm))


def _is_publishable_property_name(name: str) -> bool:
    return any(name.startswith(prefix) for prefix in _PUBLISHABLE_PROPERTY_PREFIXES)


def _is_sensitive_property(entry: dict[str, Any]) -> bool:
    name = entry.get("name")
    val = entry.get("value")
    return (
        isinstance(name, str)
        and _is_sensitive_name(name)
        and isinstance(val, str)
        and bool(val)
        and val != "[redacted]"
    )


def _sanitize_purl(purl: str) -> tuple[str, bool]:
    """Strip credential-bearing, sensitive, or host-local file: PURL qualifiers without breaking valid PURLs.

    Returns (sanitized_purl_or_empty_if_whole_purl_unsafe, was_modified).
    Valid scoped npm PURLs such as pkg:npm/%40acme/api@1.0.0 and portable qualifiers (type=jar, classifier=...)
    pass through untouched.
    """
    if not purl.lower().startswith("pkg:"):
        return purl, False
    head, hash_sep, subpath = purl.partition("#")
    base, q_sep, query = head.partition("?")
    decoded_base = unquote(base)
    if "://" in decoded_base or redact_url_text(decoded_base) != decoded_base:
        return "", True
    modified = False
    clean_subpath = subpath
    if hash_sep:
        dec_sub = unquote(subpath)
        if "://" in dec_sub or redact_url_text(dec_sub) != dec_sub:
            clean_subpath = ""
            hash_sep = ""
            modified = True
    kept_quals: list[str] = []
    if q_sep:
        for pair in query.split("&"):
            if not pair:
                continue
            k, eq, v = pair.partition("=")
            dec_v = unquote(v)
            if (
                _is_sensitive_name(k)
                or dec_v.lower().startswith("file:")
                or redact_url_text(dec_v) != dec_v
                or ("@" in dec_v and ("://" in dec_v or ":" in dec_v.split("@", 1)[0]))
            ):
                modified = True
                continue
            kept_quals.append(pair)
    out = base
    if kept_quals:
        out += "?" + "&".join(kept_quals)
    if hash_sep and clean_subpath:
        out += "#" + clean_subpath
    return out, modified


def _purl_has_sensitive_content(purl: str) -> bool:
    _, modified = _sanitize_purl(purl)
    return modified


def _string_has_sensitive_content(value: str) -> bool:
    if any(_purl_has_sensitive_content(m.group(0)) for m in _EMBEDDED_PURL_RE.finditer(value)):
        return True
    if _ENCODED_URL_RE.search(value):
        dec = unquote(value)
        if dec.lower().startswith("file:") or "file://" in dec.lower() or redact_url_text(dec) != dec:
            return True
    if value.lower().startswith("pkg:"):
        return False
    return redact_url_text(value) != value


def contains_sensitive_text(value: Any) -> bool:
    """Whether a document contains unredacted URL credentials/queries, secret KV/auth/JSON patterns, sensitive properties, or sensitive PURLs/refs."""
    if isinstance(value, str):
        return _string_has_sensitive_content(value)
    if isinstance(value, list):
        return any(contains_sensitive_text(item) for item in value)
    if isinstance(value, dict):
        if _is_sensitive_property(value):
            return True
        for k, v in value.items():
            if k == "purl" and isinstance(v, str):
                if _purl_has_sensitive_content(v):
                    return True
            elif contains_sensitive_text(v):
                return True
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


@functools.lru_cache(maxsize=8)
def _hash_lengths_for_spec(spec_version: str) -> dict[str, int]:
    """Derive allowed hash algorithms and exact hex lengths for a CycloneDX spec version from vendored schemas."""
    bundle = _load_schema_bundle(str(SCHEMAS_DIR.resolve()))
    schema = bundle.get(f"bom-{spec_version}.schema.json")
    if isinstance(schema, dict):
        enum = (((schema.get("definitions") or {}).get("hash-alg") or {}).get("enum"))
        if isinstance(enum, list):
            return {alg: _ALL_HASH_LENGTHS[alg] for alg in enum if alg in _ALL_HASH_LENGTHS}
    if spec_version == "1.7":
        return dict(_ALL_HASH_LENGTHS)
    return {k: v for k, v in _ALL_HASH_LENGTHS.items() if not k.startswith("Streebog-")}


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
        fmt = schema.get("format")
        if fmt == "uri" and not _URI_FORMAT_RE.match(value):
            errors.append(f"{path}: {value!r} is not a URI")
        elif fmt == "date-time" and not is_valid_rfc3339(value):
            errors.append(f"{path}: {value!r} is not a valid RFC 3339 date-time")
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
    if not path or path.startswith(("/", "\\")) or re.match(r"[A-Za-z]:", path):
        return None
    if any(".." in part.split("/") for part in re.split(r"!/|:", path)):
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


def _is_archive_path(path: str) -> bool:
    return path.lower().endswith(_ARCHIVE_SUFFIXES)


def _split_archive_chain(path: str) -> tuple[str, list[str]] | None:
    if "!/" not in path and ":" not in path:
        return None
    raw_parts: list[str] = []
    for chunk in path.split("!/"):
        raw_parts.extend(chunk.split(":"))
    if len(raw_parts) < 2:
        return None
    return raw_parts[0], raw_parts[1:]


def _path_in_expected(path: str, expected: set[str], archive_paths: set[str] | None = None) -> bool:
    if path in expected:
        return True
    split = _split_archive_chain(path)
    if split is None:
        return False
    base, members = split
    allowed_archives = archive_paths if archive_paths is not None else {p for p in expected if _is_archive_path(p)}
    if base not in allowed_archives:
        return False
    return all(bool(seg) and clean_path(seg) is not None for seg in members)


def _match_paths(paths: set[str], expected: set[str], archive_paths: set[str] | None = None) -> bool:
    """Match reported locations strictly against observed manifests, observed lockfiles, or observed archive paths."""
    return any(_path_in_expected(p, expected, archive_paths) for p in paths)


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
    """Collect all document-wide bom-refs for uniqueness checks."""
    if isinstance(value, dict):
        if isinstance(value.get("bom-ref"), str):
            found[value["bom-ref"]] += 1
        for item in value.values():
            _collect_refs(item, found)
    elif isinstance(value, list):
        for item in value:
            _collect_refs(item, found)


def _collect_graph_node_refs(doc: dict[str, Any]) -> set[str]:
    """Collect ONLY bom-refs of graph nodes (metadata.component, recursive components[], recursive services[])."""
    refs: set[str] = set()
    stack: list[dict[str, Any]] = []
    root = (doc.get("metadata") or {}).get("component")
    if isinstance(root, dict):
        stack.append(root)
    for item in doc.get("components") or []:
        if isinstance(item, dict):
            stack.append(item)
    for item in doc.get("services") or []:
        if isinstance(item, dict):
            stack.append(item)
    while stack:
        node = stack.pop()
        bref = node.get("bom-ref")
        if isinstance(bref, str) and bref:
            refs.add(bref)
        for child in node.get("components") or []:
            if isinstance(child, dict):
                stack.append(child)
        for child in node.get("services") or []:
            if isinstance(child, dict):
                stack.append(child)
    return refs


def _collect_vulnerability_refs(doc: dict[str, Any]) -> set[str]:
    refs: set[str] = set()
    vulns = doc.get("vulnerabilities")
    if not isinstance(vulns, list):
        return refs
    for vuln in vulns:
        if isinstance(vuln, dict) and isinstance(vuln.get("bom-ref"), str) and vuln["bom-ref"]:
            refs.add(vuln["bom-ref"])
    return refs


def _is_shallow(value: Any, levels: int = MAX_NESTING) -> bool:
    if not isinstance(value, (dict, list)):
        return True
    return levels > 0 and all(_is_shallow(item, levels - 1) for item in (value.values() if isinstance(value, dict) else value))


def _is_text(owner: dict[str, Any], *names: str) -> bool:
    return all(owner.get(name) is None or isinstance(owner[name], str) for name in names)


def _is_list_of(kind: type, value: Any) -> bool:
    return value is None or isinstance(value, list) and all(isinstance(item, kind) for item in value)


def _hashes_valid(hashes: Any, hash_lengths: dict[str, int]) -> bool:
    if hashes is None:
        return True
    if not isinstance(hashes, list):
        return False
    for entry in hashes:
        if not isinstance(entry, dict):
            return False
        alg, content = entry.get("alg"), entry.get("content")
        expected_len = hash_lengths.get(alg) if isinstance(alg, str) else None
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
        if not isinstance(p.get("name"), str) or not p["name"]:
            return False
        if p.get("value") is not None and not isinstance(p.get("value"), str):
            return False
    return True


def _is_node(node: Any, service: bool = False, allowed_types: set[str] | None = None, hash_lengths: dict[str, int] | None = None) -> bool:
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
    hl = hash_lengths if hash_lengths is not None else _ALL_HASH_LENGTHS
    return (
        _is_text(node, "bom-ref", "group", "version", "purl")
        and _hashes_valid(node.get("hashes"), hl)
        and _licenses_valid(node.get("licenses"))
        and _properties_valid(node.get("properties"))
        and all(isinstance(o.get("location"), str) for o in evidence.get("occurrences") or [])
        and _is_list_of(dict, node.get("components")) and all(_is_node(c, False, allowed_types, hl) for c in node.get("components") or [])
        and _is_list_of(dict, node.get("services")) and all(_is_node(s, True, allowed_types, hl) for s in node.get("services") or [])
    )


def validate_node_locations(
    nodes: Iterable[dict[str, Any]],
    *,
    expected_paths: Iterable[str] | None = None,
    foreign_paths: Iterable[str] = (),
    archive_paths: Iterable[str] | None = None,
    scan_root: str | None = None,
    checkout: str = "",
) -> list[str]:
    """Validate rebased node locations against expected and foreign path sets."""
    expected, foreign = set(expected_paths or ()), set(foreign_paths)
    if not expected:
        return []
    archives = set(archive_paths) if archive_paths is not None else {p for p in expected if _is_archive_path(p)}
    all_nodes = _all_nodes_recursive(nodes)
    per_node: list[set[str]] = []
    invalid_found = False
    for n in all_nodes:
        rebased = set()
        for loc in _locations(n):
            p = _rebase(loc, scan_root, checkout)
            if p is None:
                invalid_found = True
            else:
                rebased.add(p)
        per_node.append(rebased)
    located = set().union(*per_node) if per_node else set()
    issues: list[str] = []
    if invalid_found and not located:
        issues.append("location_outside_repository")
    elif located and not _match_paths(located, expected, archives):
        issues.append("wrong_target_output")
    elif any(paths and paths <= foreign - expected for paths in per_node):
        issues.append("includes_other_subjects")
    return issues


def validate_report(
    raw: bytes,
    *,
    expected_paths: Iterable[str] | None = None,
    foreign_paths: Iterable[str] = (),
    archive_paths: Iterable[str] | None = None,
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
    spec = doc.get("specVersion")
    if spec not in SPEC_VERSIONS:
        return None, ["unsupported_spec_version"]
    if spec > max_spec_version:
        return None, ["spec_version_newer_than_output"]
    doc.setdefault("components", [])  # the schema lets a report without packages leave it out
    sections = [doc[name] for name in ("components", "services", "dependencies", "compositions", "vulnerabilities") if name in doc]
    if not isinstance(doc.get("metadata") or {}, dict) or any(s is None or not _is_list_of(dict, s) for s in sections) or not _is_shallow(doc):
        return None, ["malformed_document"]
    lists = (
        [(e, ("dependsOn", "provides")) for e in doc.get("dependencies") or []]
        + [(c, ("assemblies", "dependencies", "vulnerabilities")) for c in doc.get("compositions") or []]
    )
    if any(not _is_text(entry, "ref", "aggregate") or not _is_list_of(str, entry.get(name)) for entry, names in lists for name in names):
        return None, ["malformed_document"]
    if any(entry.get("aggregate") not in _AGGREGATE_TYPES for entry in doc.get("compositions") or []):
        return None, ["malformed_document"]
    allowed_types = _COMPONENT_TYPES[spec]
    hash_lengths = _hash_lengths_for_spec(spec)
    root = (doc.get("metadata") or {}).get("component")
    if not all(_is_node(n, False, allowed_types, hash_lengths) for n in ([root] if root is not None else []) + doc["components"]) or not all(_is_node(s, True, allowed_types, hash_lengths) for s in doc.get("services") or []):
        return None, ["malformed_component"]

    issues: list[str] = []
    # 1. Document-wide bom-ref uniqueness (metadata, supplier, compositions, vulnerabilities, components, services).
    doc_refs: Counter[str] = Counter()
    _collect_refs(doc, doc_refs)
    if any(count > 1 for count in doc_refs.values()):
        issues.append("duplicate_bom_ref")
    if "" in doc_refs:
        issues.append("empty_bom_ref")
    # 2. Separate typed reference sets: graph nodes ONLY (never supplier/license/occurrence refs) vs vulnerabilities.
    graph_refs = _collect_graph_node_refs(doc)
    vuln_refs = _collect_vulnerability_refs(doc)
    edges = doc.get("dependencies") or []
    if any(count > 1 for count in Counter(e.get("ref") for e in edges).values()):
        issues.append("duplicate_dependency_entry")
    if any(e.get("ref") not in graph_refs for e in edges):
        issues.append("dangling_dependency_ref")
    if any(child not in graph_refs for e in edges for name in ("dependsOn", "provides") for child in e.get(name) or []):
        issues.append("dangling_dependency_target")
    for comp in doc.get("compositions") or []:
        for field_name in ("assemblies", "dependencies"):
            if any(ref not in graph_refs for ref in comp.get(field_name) or []):
                if "dangling_composition_ref" not in issues:
                    issues.append("dangling_composition_ref")
        if any(ref not in vuln_refs for ref in comp.get("vulnerabilities") or []):
            if "dangling_composition_ref" not in issues:
                issues.append("dangling_composition_ref")
    if enforce_official_schema and not issues and validate_official_cyclonedx(doc):
        issues.append("official_schema_invalid")

    issues += validate_node_locations(
        _nodes(doc), expected_paths=expected_paths, foreign_paths=foreign_paths,
        archive_paths=archive_paths, scan_root=scan_root, checkout=checkout,
    )
    return (None if issues else doc), issues


def _map_refs(value: Any, rename: Callable[[str], str], hide: Callable[[str], str] = str) -> Any:
    """Copy a value, renaming bom-refs where the CycloneDX schema puts a reference and redacting sensitive text/properties."""
    if isinstance(value, list):
        return [_map_refs(item, rename, hide) for item in value]
    if isinstance(value, str):
        return hide(value)
    if not isinstance(value, dict):
        return value
    if _is_sensitive_property(value):
        return {**{k: _map_refs(v, rename, hide) for k, v in value.items() if k != "value"}, "value": "[redacted]"}
    out: dict[str, Any] = {}
    for name, item in value.items():
        if isinstance(item, str) and (name in ("bom-ref", "ref") or name.endswith("Ref")):
            out[name] = rename(item)
        elif isinstance(item, list) and (name in _REFERENCE_LISTS or name.endswith("RefArray")):
            out[name] = [rename(x) if isinstance(x, str) else _map_refs(x, rename, hide) for x in item]
        elif name == "purl" and isinstance(item, str):
            clean_p, _ = _sanitize_purl(item)
            if clean_p:
                out[name] = clean_p
        else:
            out[name] = _map_refs(item, rename, hide)
    return out


def _strip_all_signatures(value: Any) -> bool:
    """Recursively strip any signature block inside a component/service (including pedigree ancestors/descendants/variants)."""
    stripped = False
    if isinstance(value, dict):
        if value.pop("signature", None) is not None:
            stripped = True
        for item in value.values():
            if _strip_all_signatures(item):
                stripped = True
    elif isinstance(value, list):
        for item in value:
            if _strip_all_signatures(item):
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


def _describe_locations(
    component: dict[str, Any],
    scan_root: str | None,
    checkout: str,
    expected: set[str],
    archive_paths: set[str] | None = None,
) -> tuple[bool, bool]:
    """Rebase locations for THIS component ONLY (no recursion — caller traverses children once).

    Returns (dropped_outside_repo, withheld_unobserved_location).
    """
    dropped_outside = False
    withheld_unobserved = False
    kept: list[dict[str, Any]] = []
    evidence = component.get("evidence") if isinstance(component.get("evidence"), dict) else {}
    for occurrence in evidence.get("occurrences") or []:
        path = _rebase(str(occurrence.get("location", "")), scan_root, checkout)
        if path is None:
            dropped_outside = True
            continue
        if expected and not _path_in_expected(path, expected, archive_paths):
            withheld_unobserved = True
            continue
        kept.append({**occurrence, "location": path})
    properties = []
    for entry in component.get("properties") or []:
        if isinstance(entry, dict) and _SYFT_LOCATION.fullmatch(str(entry.get("name"))):
            path = _rebase(str(entry.get("value", "")), scan_root, checkout)
            if path is None:
                dropped_outside = True
                continue
            if expected and not _path_in_expected(path, expected, archive_paths):
                withheld_unobserved = True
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
    return dropped_outside, withheld_unobserved


def _normalize_component_fields(
    body: dict[str, Any],
    scan_root: str | None,
    checkout: str,
    hide: Callable[[str], str],
    not_carried: list[str],
    expected: set[str],
    unobserved_found: list[bool],
    archive_paths: set[str] | None = None,
    sensitive_purl_found: list[bool] | None = None,
    outside_found: list[bool] | None = None,
) -> dict[str, Any]:
    """Single-pass normalization: PURL sanitization, Maven group:artifact, location rebasing, property allowlisting, recursive signature stripping, and identity cleanup."""
    raw_purl = body.get("purl")
    if isinstance(raw_purl, str) and raw_purl:
        clean_p, purl_changed = _sanitize_purl(raw_purl)
        if purl_changed:
            if clean_p:
                body["purl"] = clean_p
                not_carried.append("sensitive_purl_qualifier_withheld")
            else:
                body.pop("purl", None)
                not_carried.append("sensitive_purl_withheld")
            if sensitive_purl_found is not None:
                sensitive_purl_found.append(True)
    purl = str(body.get("purl") or "")
    if purl.startswith("pkg:maven/") and not body.get("group") and isinstance(body.get("name"), str) and ":" in body["name"]:
        group, artifact = body["name"].split(":", 1)
        if purl.startswith(f"pkg:maven/{group}/{artifact}@") or purl == f"pkg:maven/{group}/{artifact}":
            body["group"], body["name"] = group, artifact
    dropped_outside, withheld_unobserved = _describe_locations(body, scan_root, checkout, expected, archive_paths)
    if dropped_outside:
        not_carried.append("location_outside_repository")
        if outside_found is not None:
            outside_found.append(True)
    if withheld_unobserved:
        not_carried.append("unobserved_location_withheld")
        unobserved_found.append(True)
    if isinstance(body.get("properties"), list):
        kept_props = []
        for prop in body["properties"]:
            if not isinstance(prop, dict):
                continue
            pname = str(prop.get("name") or "")
            if _is_publishable_property_name(pname):
                kept_props.append(prop)
            else:
                not_carried.append("non_allowlisted_property_withheld")
        if kept_props:
            body["properties"] = kept_props
        else:
            body.pop("properties", None)
    if _strip_all_signatures(body):
        not_carried.append("component_signature")
    identities = (body.get("evidence") or {}).get("identity")
    for identity in identities if isinstance(identities, list) else [identities] if isinstance(identities, dict) else []:
        if identity.pop("tools", None):
            not_carried.append("evidence.identity.tools")
    for child in body.get("components") or []:
        if isinstance(child, dict):
            _normalize_component_fields(child, scan_root, checkout, hide, not_carried, expected, unobserved_found, archive_paths, sensitive_purl_found, outside_found)
    return body


def _canonical_component_id(body: dict[str, Any], hide: Callable[[str], str] = str) -> str:
    """Deterministic identity for unnamed components or flat inventories with volatile UUID refs.

    Normalizes host paths, strips local file: qualifiers, and redacts sensitive properties BEFORE deriving
    the digest so moving a checkout between mount points yields identical component reference suffixes.
    """
    basis = _map_refs({k: v for k, v in body.items() if k != "bom-ref"}, lambda ref: ref, hide)
    return sha256_bytes(json_bytes(basis))[:16]


def _sanitize_bom_ref_candidate(raw_cand: str, hide: Callable[[str], str], orig_ref: str) -> tuple[str, bool]:
    """Sanitize any embedded PURLs or credential/encoded-URL text inside a bom-ref candidate."""
    changed = False

    def _clean_match(m: re.Match[str]) -> str:
        nonlocal changed
        san, mod = _sanitize_purl(m.group(0))
        if mod:
            changed = True
            return san or f"pkg-ref-{sha256_text(orig_ref)[:12]}"
        return m.group(0)

    cand = _EMBEDDED_PURL_RE.sub(_clean_match, raw_cand)
    if _ENCODED_URL_RE.search(cand):
        dec = unquote(cand)
        if dec.lower().startswith("file:") or "file://" in dec.lower() or redact_url_text(dec) != dec:
            return f"ref-{sha256_text(orig_ref)[:12]}", True
    hidden = hide(cand)
    if hidden != cand:
        changed = True
        if "[redacted" in hidden:
            return f"ref-{sha256_text(orig_ref)[:12]}", True
    return hidden, changed


def _build_injective_names(
    refs: Iterable[str],
    subject_key: str,
    hide: Callable[[str], str],
    root_orig: str | None,
    sensitive_found: list[bool] | None = None,
) -> dict[str, str]:
    """Map every distinct original bom-ref to a strictly unique, sanitized local bom-ref."""
    names: dict[str, str] = {}
    used: set[str] = {ROOT}
    if root_orig is not None:
        names[root_orig] = ROOT
    for ref in sorted(set(refs)):
        if ref == root_orig:
            continue
        raw_cand = ref[len(subject_key) + 1:] if ref.startswith(subject_key + "#") else ref
        candidate, was_sensitive = _sanitize_bom_ref_candidate(raw_cand, hide, ref)
        if was_sensitive and sensitive_found is not None:
            sensitive_found.append(True)
        if not candidate or candidate in used:
            candidate = f"{candidate or 'ref'}-{sha256_text(ref)[:8]}"
        while candidate in used:
            candidate = f"{candidate}-{sha256_text(ref + candidate)[:4]}"
        used.add(candidate)
        names[ref] = candidate
    return names


def expected_root_identities(snapshot: dict[str, Any], unit: dict[str, Any]) -> set[tuple[str, str, str]]:
    """Return known (group, name, version_or_unresolved) tuples for a unit's declared project(s) with no wildcards.

    Preserves requirement presence and state separately: an explicitly unresolved Maven coordinate (e.g.
    <version/> or <groupId/>) NEVER inherits from parent and maps to _UNRESOLVED_COORD so root admission
    preserves uncertainty instead of falsely certifying complete.
    """
    members = set(unit.get("members") or [])
    if not members:
        return set()
    identities: set[tuple[str, str, str]] = set()
    for section in ((snapshot.get("profile") or {}).get("declarations") or {}, (snapshot.get("profile") or {}).get("projects") or {}):
        for proj in section.get("projects") or []:
            if proj.get("id") not in members:
                continue
            reqs = proj.get("requirements") or []
            a_req = next((r for r in reqs if r.get("kind") == "maven-artifactId"), None)
            if a_req is not None:
                g_req = next((r for r in reqs if r.get("kind") == "maven-groupId"), None)
                v_req = next((r for r in reqs if r.get("kind") == "maven-version"), None)
                p_req = next((r for r in reqs if r.get("kind") == "maven-parent"), None)
                p_parts = str(p_req.get("value") or "").split(":") if (p_req is not None and p_req.get("state") == "declared") else []
                valid_parent = len(p_parts) == 3 and all(part and "${" not in part for part in p_parts)

                a_val = str(a_req.get("value") or "")
                m_art = a_val if (a_req.get("state") == "declared" and a_val and "${" not in a_val) else _UNRESOLVED_COORD

                if g_req is not None:
                    g_val = str(g_req.get("value") or "")
                    m_group = g_val if (g_req.get("state") == "declared" and g_val and "${" not in g_val) else _UNRESOLVED_COORD
                elif valid_parent:
                    m_group = p_parts[0]
                else:
                    m_group = _UNRESOLVED_COORD

                if v_req is not None:
                    v_val = str(v_req.get("value") or "")
                    m_ver = v_val if (v_req.get("state") == "declared" and v_val and "${" not in v_val) else _UNRESOLVED_COORD
                elif valid_parent:
                    m_ver = p_parts[2]
                else:
                    m_ver = _UNRESOLVED_COORD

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
                    pver = _UNRESOLVED_COORD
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


def expected_unit_runtimes(snapshot: dict[str, Any], unit: dict[str, Any]) -> list[str]:
    """Return statically declared runtime identifiers (e.g., .NET linux-x64;linux-arm64) for a unit from snapshot evidence."""
    members = set(unit.get("members") or [])
    if not members:
        return []
    found: set[str] = set()
    for proj in ((snapshot.get("profile") or {}).get("declarations") or {}).get("projects") or []:
        if proj.get("id") not in members:
            continue
        for req in proj.get("requirements") or []:
            if req.get("kind") == "runtime-identifier" and req.get("state") == "declared" and req.get("value"):
                found.add(str(req["value"]))
    for req in ((snapshot.get("profile") or {}).get("environments") or {}).get("requirements") or []:
        if req.get("project_id") in members and req.get("kind") == "runtime-identifier" and req.get("state") == "declared" and req.get("value"):
            found.add(str(req["value"]))
    return sorted(found)


def plan_unit_configurations(
    snapshot: dict[str, Any],
    unit: dict[str, Any],
    *,
    existing_configs: Iterable[tuple[str, str, str]] = (),
    persisted_configs: Iterable[tuple[str, str, str]] = (),
    explicit_configs: Iterable[tuple[str, str, str]] | None = None,
    persisted_policy: str = "declared",
    base_declared_fws: Iterable[str] | None = None,
    base_declared_rts: Iterable[str] | None = None,
) -> tuple[list[tuple[str, str, str]], list[tuple[str, str, str]]]:
    """Shared head configuration planner used identically by full pipeline, incremental harmonizer, and cache lookups.

    Returns (wanted_configs, retired_configs) as sorted lists of (scope, framework, runtime) tuples.
    Caller-supplied `explicit_configs` always supersede persisted requirements without assuming a Cartesian product;
    when `persisted_policy == "explicit"` and `explicit_configs is None`, persisted explicit pairs are preserved
    (retiring any dimension removed from head declarations) rather than re-expanding into omitted cross-pairs.
    """
    default_scope = default_unit_scope(str(unit.get("ecosystem") or ""))
    known: set[tuple[str, str, str]] = set()
    for s, fw, rt in existing_configs:
        known.add((s, fw, rt))
    for s, fw, rt in persisted_configs:
        if s or fw or rt:
            known.add((s or default_scope, fw, rt))

    if explicit_configs is not None:
        wanted = sorted({(s or default_scope, fw, rt) for s, fw, rt in explicit_configs})
        retired = sorted(c for c in known if c not in wanted)
        return wanted or [("", "", "")], retired

    declared_fws = expected_unit_frameworks(snapshot, unit)
    declared_rts = expected_unit_runtimes(snapshot, unit)
    removed_all_fws = bool(base_declared_fws) and not declared_fws
    removed_all_rts = bool(base_declared_rts) and not declared_rts

    if persisted_policy == "explicit" and known:
        kept_exp: set[tuple[str, str, str]] = set()
        retired_exp: set[tuple[str, str, str]] = set()
        for s, fw, rt in known:
            fw_ok = (not fw) or (not removed_all_fws and (not declared_fws or fw in declared_fws))
            rt_ok = (not rt) or (not removed_all_rts and (not declared_rts or rt in declared_rts))
            if fw_ok and rt_ok:
                kept_exp.add((s or default_scope, fw, rt))
            else:
                retired_exp.add((s, fw, rt))
        if kept_exp:
            return sorted(kept_exp), sorted(retired_exp)

    uses_fw = len(declared_fws) > 1 or (len(declared_fws) == 1 and any(fw for _, fw, _ in known))
    uses_rt = len(declared_rts) > 1 or (len(declared_rts) == 1 and any(rt for _, _, rt in known))

    if not uses_fw and not uses_rt:
        if removed_all_fws or removed_all_rts:
            retired_all = sorted(c for c in known if (removed_all_fws and c[1]) or (removed_all_rts and c[2]))
            return [("", "", "")], retired_all
        if known:
            return sorted(known), []
        return [("", "", "")], []

    active_fws = [""] if removed_all_fws else (declared_fws if uses_fw else (sorted({fw for _, fw, _ in known if fw}) or [""]))
    active_rts = [""] if removed_all_rts else (declared_rts if uses_rt else (sorted({rt for _, _, rt in known if rt}) or [""]))

    # Keep known configurations whose dimensions are still active; retire removed/renamed ones.
    kept: set[tuple[str, str, str]] = set()
    retired_set: set[tuple[str, str, str]] = set()
    for s, fw, rt in known:
        fw_ok = (not fw) if removed_all_fws else ((not uses_fw and (fw in active_fws or not fw)) or (uses_fw and fw in active_fws))
        rt_ok = (not rt) if removed_all_rts else ((not uses_rt and (rt in active_rts or not rt)) or (uses_rt and rt in active_rts))
        if fw_ok and rt_ok:
            kept.add((s or default_scope, fw, rt))
        else:
            retired_set.add((s, fw, rt))

    # Ensure every newly declared or missing active framework and runtime is covered.
    # Simultaneous additions on both axes (e.g. adding net10.0 and win-x64 together) cover the full active
    # cross-product on the newly added dimensions, while unchanged restricted subsets with no missing axes
    # never fabricate extra cross-pairs.
    wanted_set: set[tuple[str, str, str]] = set(kept)
    if uses_fw and not uses_rt:
        for fw in active_fws:
            if not any(c[1] == fw for c in wanted_set):
                wanted_set.add((default_scope, fw, ""))
    elif uses_rt and not uses_fw:
        anchor_fws = sorted({c[1] for c in kept if c[1]} or ([] if removed_all_fws else {fw for _, fw, _ in known if fw})) or [""]
        for fw in anchor_fws:
            for rt in active_rts:
                if not any(c[1] == fw and c[2] == rt for c in wanted_set):
                    wanted_set.add((default_scope, fw, rt))
    else:
        covered_fws = {c[1] for c in wanted_set if c[1]}
        covered_rts = {c[2] for c in wanted_set if c[2]}
        missing_fws = [fw for fw in active_fws if fw not in covered_fws]
        missing_rts = [rt for rt in active_rts if rt not in covered_rts]
        if not wanted_set:
            for fw in active_fws:
                for rt in active_rts:
                    wanted_set.add((default_scope, fw, rt))
        else:
            for fw in missing_fws:
                for rt in active_rts:
                    wanted_set.add((default_scope, fw, rt))
            for rt in missing_rts:
                for fw in active_fws:
                    wanted_set.add((default_scope, fw, rt))

    return sorted(wanted_set), sorted(retired_set)


def _check_root_identity(root: dict[str, Any], subject: Subject, expected_roots: set[tuple[str, str, str]]) -> str:
    """Classify root identity against declared (ecosystem, group, name, literal_version): 'match', 'unverified', or 'mismatch'.

    Normalizes PURL scheme and type case-insensitively before ecosystem and coordinate validation,
    preserves uncertainty for explicitly unresolved/omitted coordinates (_UNRESOLVED_COORD),
    rejects contradictory PURLs immediately, and returns 'unverified' when no expected_roots can be established.
    """
    r_purl = str(root.get("purl") or "")
    r_purl_lower = r_purl.lower()
    eco = subject.id.split(":", 1)[0].lower() if subject.kind == "unit" and ":" in subject.id else ""
    purl_type = ""
    purl_rest = ""
    if r_purl_lower.startswith("pkg:"):
        raw_type, slash, rest = r_purl[4:].partition("/")
        if not slash or not raw_type:
            return "mismatch"
        purl_type = raw_type.lower()
        purl_rest = rest
        if eco in _ECOSYSTEM_PURL_TYPES and purl_type not in _ECOSYSTEM_PURL_TYPES[eco]:
            return "mismatch"

    if not expected_roots:
        return "unverified"
    if root.get("type") == "file" or (
        not r_purl
        and not root.get("group")
        and (_HOST_PATH.match(str(root.get("name") or "")) or root.get("name") == subject.id)
    ):
        return "unverified"
    r_group = str(root.get("group") or "")
    r_name = str(root.get("name") or "")
    r_ver = str(root.get("version") or "")

    # Normalize scoped npm name "@scope/pkg" into (group="@scope", name="pkg").
    if not r_group and r_name.startswith("@") and "/" in r_name:
        r_group, r_name = r_name.split("/", 1)

    if purl_type == "maven":
        body = purl_rest.split("?", 1)[0]
        coord, _, pver = body.partition("@")
        if "/" not in coord:
            return "mismatch"
        pgroup, pname = coord.split("/", 1)
        if r_group and r_group != pgroup:
            return "mismatch"
        if r_name and r_name not in (pname, f"{pgroup}:{pname}"):
            return "mismatch"
        if r_ver and pver and r_ver != pver:
            return "mismatch"
        r_group, r_name, r_ver = pgroup, pname, r_ver or pver
    elif purl_type == "golang":
        body = purl_rest.split("?", 1)[0]
        mod, _, pver = body.partition("@")
        if r_ver and pver and r_ver != pver:
            return "mismatch"
        r_ver = r_ver or pver
        unverified_match = False
        for exp_group, exp_name, exp_ver in expected_roots:
            if exp_name == _UNRESOLVED_COORD or exp_group == _UNRESOLVED_COORD:
                unverified_match = True
                continue
            if not exp_group and mod == exp_name:
                if exp_ver == _UNRESOLVED_COORD:
                    unverified_match = True
                    continue
                if exp_ver and r_ver and r_ver != exp_ver:
                    continue
                if exp_ver and not r_ver:
                    unverified_match = True
                    continue
                return "match"
        return "unverified" if unverified_match else "mismatch"
    elif purl_type == "npm":
        body = purl_rest.split("?", 1)[0]
        coord, _, pver = body.partition("@")
        if coord.lower().startswith("%40"):
            coord = "@" + coord[3:]
        if coord.startswith("@") and "/" in coord:
            pscope, pname = coord.split("/", 1)
        else:
            pscope, pname = "", coord
        if r_group and r_group != pscope:
            return "mismatch"
        if r_name and r_name != pname:
            return "mismatch"
        if r_ver and pver and r_ver != pver:
            return "mismatch"
        r_group, r_name, r_ver = pscope, pname, r_ver or pver
    elif purl_type in ("nuget", "pypi", "cargo"):
        body = purl_rest.split("?", 1)[0]
        pname, _, pver = body.partition("@")
        norm = (
            (lambda s: re.sub(r"[-_.]+", "-", s.lower())) if purl_type == "pypi"
            else (lambda s: s.lower().replace("_", "-")) if purl_type == "cargo"
            else (lambda s: s.lower())
        )
        if r_name and norm(r_name) != norm(pname):
            return "mismatch"
        if r_ver and pver and r_ver != pver:
            return "mismatch"
        r_name, r_ver = pname, r_ver or pver

    unverified_match = False
    for exp_group, exp_name, exp_ver in expected_roots:
        if exp_name != _UNRESOLVED_COORD:
            if exp_group == _UNRESOLVED_COORD:
                name_ok = (r_name == exp_name) or (not r_group and r_name.endswith(":" + exp_name))
                if not name_ok:
                    continue
            elif exp_group:
                group_ok = (r_group == exp_group and r_name == exp_name) or (not r_group and r_name == f"{exp_group}:{exp_name}")
                if not group_ok:
                    continue
            else:
                if eco in ("nuget", "dotnet"):
                    group_ok = not r_group and r_name.lower() == exp_name.lower()
                elif eco in ("python", "python-uv"):
                    group_ok = not r_group and re.sub(r"[-_.]+", "-", r_name.lower()) == re.sub(r"[-_.]+", "-", exp_name.lower())
                elif eco == "cargo":
                    group_ok = not r_group and r_name.lower().replace("_", "-") == exp_name.lower().replace("_", "-")
                else:
                    group_ok = (not r_group and r_name == exp_name)
                if not group_ok:
                    continue
        if exp_ver not in ("", _UNRESOLVED_COORD) and r_ver and r_ver != exp_ver:
            continue
        if exp_group == _UNRESOLVED_COORD or exp_name == _UNRESOLVED_COORD or exp_ver == _UNRESOLVED_COORD:
            unverified_match = True
            continue
        if exp_ver and not r_ver:
            unverified_match = True
            continue
        return "match"
    return "unverified" if unverified_match else "mismatch"


def make_slice(
    subject: Subject,
    doc: dict[str, Any],
    result: GeneratorResult,
    *,
    report_sha256: str = "",
    expected_paths: Iterable[str] = (),
    archive_paths: Iterable[str] | None = None,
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
    expected = set(expected_paths)
    archives = set(archive_paths) if archive_paths is not None else {p for p in expected if _is_archive_path(p)}
    not_carried = sorted(set(doc) & {"annotations", "declarations", "definitions", "externalReferences", "formulation", "signature", "vulnerabilities"})
    unobserved_found: list[bool] = []
    sensitive_purl_found: list[bool] = []
    outside_found: list[bool] = []
    raw_edges = list(doc.get("dependencies") or [])
    is_flat = not raw_edges

    unnamed: Counter[str] = Counter()
    bodies: list[dict[str, Any]] = []
    flat_canonical: dict[str, str] = {}
    flat_used: Counter[str] = Counter()
    for component in components:
        copied = json.loads(json.dumps(component))
        _normalize_component_fields(copied, result.scan_root, result.checkout, hide, not_carried, expected, unobserved_found, archives, sensitive_purl_found, outside_found)
        orig_ref = copied.get("bom-ref")
        if orig_ref is None:
            digest = _canonical_component_id(copied, hide)
            unnamed[digest] += 1
            orig_ref = f"unnamed-{digest}-{unnamed[digest]}"
            copied["bom-ref"] = orig_ref
        elif is_flat:
            if re.fullmatch(r"[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}", orig_ref):
                digest = _canonical_component_id(copied, hide)
                flat_used[digest] += 1
                flat_canonical[orig_ref] = f"pkg-{digest}-{flat_used[digest]}"
        bodies.append(copied)

    services: list[dict[str, Any]] = []
    if kept is None:
        for svc in doc.get("services") or []:
            copied = json.loads(json.dumps(svc))
            _normalize_component_fields(copied, result.scan_root, result.checkout, hide, not_carried, expected, unobserved_found, archives, sensitive_purl_found, outside_found)
            services.append(copied)

    root_copy = None
    if root is not None:
        root_copy = json.loads(json.dumps(root))
        _normalize_component_fields(root_copy, result.scan_root, result.checkout, hide, not_carried, expected, unobserved_found, archives, sensitive_purl_found, outside_found)

    found: Counter[str] = Counter()
    _collect_refs([root_copy or {}, bodies, services], found)
    root_orig = root_copy.get("bom-ref") if isinstance(root_copy, dict) else None
    names = _build_injective_names(found.keys(), subject.key, hide, root_orig, sensitive_found=sensitive_purl_found)
    if sensitive_purl_found and "sensitive_purl_qualifier_withheld" not in not_carried:
        not_carried.append("sensitive_bom_ref_sanitized")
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

    extra_doubts: list[str] = []
    if outside_found:
        extra_doubts.append("location_outside_repository")
    if unobserved_found:
        extra_doubts.append("unobserved_location_withheld")
    if sensitive_purl_found:
        extra_doubts.append("sensitive_purl_qualifier_withheld")
    piece = Slice(
        subject=subject, tool=result.tool, tool_version=result.tool_version, report_sha256=report_sha256,
        spec_version=doc["specVersion"], root=body, components=[finalize_node(c) for c in bodies], services=[finalize_node(s) for s in services],
        dependencies=dependencies, provides=provides,
        resolved=result.has_resolved_graph, producer=_producer_claims(doc, known if kept is not None else None),
        gaps=sorted({*result.gaps, *recorded["gap"], *cross_slice_lost}),
        doubts=sorted({*result.doubts, *recorded["doubt"], *extra_doubts}),
        provenance=dict(provenance or {}),
    )
    piece.not_carried = sorted({*not_carried, *recorded["not-carried"]})
    piece.components.sort(key=lambda c: c["bom-ref"])
    paths = {loc for node in _all_nodes_recursive([piece.root, *piece.components, *piece.services]) for loc in _locations(node)}
    piece.located = bool(expected) and _match_paths(paths, expected, archives)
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
    """Check document-wide uniqueness, typed reference targets, sensitive-text leakage, and official schema validity."""
    doc_refs: Counter[str] = Counter()
    _collect_refs(doc, doc_refs)
    graph_refs = _collect_graph_node_refs(doc)
    vuln_refs = _collect_vulnerability_refs(doc)
    problems = [f"duplicate:{ref}" for ref, count in doc_refs.items() if count > 1]
    used = [(e["ref"], [*(e.get("dependsOn") or []), *(e.get("provides") or [])]) for e in doc.get("dependencies") or []]
    problems += [f"dangling:{ref}" for owner, children in used for ref in [owner, *children] if ref not in graph_refs]
    problems += [f"dangling:{ref}" for c in doc.get("compositions") or [] for name in ("assemblies", "dependencies") for ref in c.get(name) or [] if ref not in graph_refs]
    problems += [f"dangling:{ref}" for c in doc.get("compositions") or [] for ref in c.get("vulnerabilities") or [] if ref not in vuln_refs]
    if validate_official_cyclonedx(doc):
        problems.append("official_schema_invalid")
    if contains_sensitive_text(doc):
        problems.append("sensitive_text_present")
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


def _weaken_claim(computed: str, producer_claim: str | None) -> str:
    """Producer metadata may reduce confidence ONLY (incomplete > unknown > complete); never upgrade."""
    if producer_claim not in _WEAKEN_CLAIMS:
        return computed
    if computed == "incomplete" or producer_claim == "incomplete":
        return "incomplete"
    if computed == "unknown" or producer_claim == "unknown":
        return "unknown"
    return computed


def settle(piece: Slice, check: Check) -> Slice:
    """Decide what may be claimed from current evidence. Producer metadata may weaken only. Idempotent."""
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

    calc_inv = "incomplete" if inv_gaps else ("complete" if supported else "unknown")
    piece.inventory = _weaken_claim(calc_inv, piece.producer.get("inventory"))

    if inv_gaps or (graph_gaps and piece.resolved) or (piece.resolved and not closed):
        calc_graph = "incomplete"
    elif supported and closed:
        calc_graph = "complete"
    else:
        calc_graph = "unknown"
    piece.graph = _weaken_claim(calc_graph, piece.producer.get("graph"))
    return piece


def admit_slice_root(piece: Slice, expected_roots: set[tuple[str, str, str]] | None) -> list[str]:
    """Common root-identity admission check applied identically to fresh, cached, and baseline slices."""
    if piece.subject.kind == "unit":
        verdict = _check_root_identity(piece.root, piece.subject, expected_roots or set())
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
    archive_paths: Iterable[str] | None = None,
    max_spec_version: str = "1.7",
    expected_roots: set[tuple[str, str, str]] | None = None,
    provenance: dict[str, Any] | None = None,
) -> tuple[Slice | None, list[str]]:
    """Validate one generator run, apply unified admission checks, audit against snapshot, and settle claims."""
    if result.exit_code != 0:
        return None, ["nonzero_exit"]
    doc, issues = validate_report(
        result.output_bytes, expected_paths=expected_paths, foreign_paths=foreign_paths,
        archive_paths=archive_paths, scan_root=result.scan_root, checkout=result.checkout,
        max_spec_version=max_spec_version,
    )
    if doc is None:
        return None, issues
    piece = make_slice(
        subject, doc, result, report_sha256=sha256_bytes(result.output_bytes),
        expected_paths=expected_paths, archive_paths=archive_paths, provenance=provenance,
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
    if timestamp is not None:
        validate_timestamp(timestamp)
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


def _member_has_lockfile_declaration_match(snapshot: dict[str, Any], member_id: str) -> bool:
    """Whether dircue positively matched a lockfile's declaration table for this member in profile.lockfiles.

    Note: dircue's npm/NuGet lockfile checks compare root declaration tables or direct presence only;
    they do NOT validate the full installed package graph. Presence of an unparsed lockfile-role file
    (such as Cargo.lock) is NOT a verified lockfile context.
    """
    contexts = [
        c for c in ((snapshot.get("profile") or {}).get("lockfiles") or {}).get("contexts") or []
        if c.get("manifest_path") == member_id or c.get("project_id") == member_id
    ]
    if not contexts:
        return False
    return all(
        c.get("association_state") == "observed"
        and bool(c.get("checks"))
        and all(ch.get("status") == "match" for ch in c.get("checks") or [])
        for c in contexts
    )


def _unit_has_verified_lockfile(snapshot: dict[str, Any], unit: dict[str, Any]) -> bool:
    """Whether every member of this unit has a positive declaration-table lockfile match in profile.lockfiles."""
    members = list(unit.get("members") or [])
    if not members:
        return False
    return all(_member_has_lockfile_declaration_match(snapshot, m) for m in members)


def _parse_semver(version: str) -> tuple[int, int, int, str] | None:
    m = re.fullmatch(r"v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?", version.strip())
    if not m:
        return None
    return int(m.group(1)), int(m.group(2)), int(m.group(3)), m.group(4) or ""


def _semver_satisfies(installed: str, spec: str) -> bool:
    """Strict conservative offline semver check for npm lockfile installed entries against declared ranges.

    Prerelease installed versions are rejected unless matched by exact equality (no range operator),
    preventing false approvals such as >=1.2.0 matching 1.2.0-alpha or ^1.2.0-beta.2 matching 1.2.0-beta.1.
    """
    iv = _parse_semver(installed)
    if iv is None:
        return False
    imaj, imin, ipat, ipre = iv
    itup = (imaj, imin, ipat)
    s = spec.strip()
    if not s or "||" in s:
        return False
    clauses = s.split()
    if ipre:
        if len(clauses) != 1:
            return False
        clause = clauses[0]
        if clause.startswith("="):
            clause = clause[1:]
        if clause.startswith(("^", "~", ">", "<")):
            return False
        base = _parse_semver(clause)
        return base is not None and itup == base[:3] and ipre == base[3]
    for clause in clauses:
        if clause.startswith("^"):
            base = _parse_semver(clause[1:])
            if base is None:
                return False
            bmaj, bmin, bpat, _ = base
            btup = (bmaj, bmin, bpat)
            if bmaj > 0:
                if not (btup <= itup < (bmaj + 1, 0, 0)):
                    return False
            elif bmin > 0:
                if not (btup <= itup < (0, bmin + 1, 0)):
                    return False
            else:
                if itup != btup:
                    return False
        elif clause.startswith("~"):
            base = _parse_semver(clause[1:])
            if base is None:
                return False
            bmaj, bmin, bpat, _ = base
            btup = (bmaj, bmin, bpat)
            if not (btup <= itup < (bmaj, bmin + 1, 0)):
                return False
        elif clause.startswith((">=", "<=", ">", "<", "=")):
            op = clause[:2] if clause[:2] in (">=", "<=") else clause[0]
            base = _parse_semver(clause[len(op):])
            if base is None:
                return False
            btup = base[:3]
            bpre = base[3]
            if op == ">=":
                if not (itup >= btup):
                    return False
            elif op == "<=":
                if not (itup < btup if bpre else itup <= btup):
                    return False
            elif op == ">":
                if not (itup >= btup if bpre else itup > btup):
                    return False
            elif op == "<":
                if not (itup < btup):
                    return False
            elif op == "=":
                if not (itup == btup and not bpre):
                    return False
        else:
            base = _parse_semver(clause)
            if base is None or (itup != base[:3] or bool(base[3])):
                return False
    return True


def _resolve_npm_hoisted(packages: dict[str, Any], pkg_path: str, dep_name: str) -> dict[str, Any] | None:
    """Resolve dep_name from pkg_path following npm node_modules hoisting up to root."""
    cur = pkg_path
    while True:
        cand = f"{cur}/node_modules/{dep_name}" if cur else f"node_modules/{dep_name}"
        entry = packages.get(cand)
        if isinstance(entry, dict):
            return entry
        if not cur:
            return None
        idx = cur.rfind("/node_modules/")
        cur = cur[:idx] if idx >= 0 else ""


def _verify_npm_lockfile_blob_status(repo_root: Path, tree_oid: str, lockfile_path: str) -> str:
    """Verify committed npm lockfile v2/v3 installed graph: returns 'verified', 'unverified', or 'contradicted'.

    Checks direct dependencies/devDependencies, transitive dependencies, installed optionalDependencies
    (keeping absent platform-optional entries distinct from installed incompatible ones), and peerDependencies
    (respecting peerDependenciesMeta[name].optional).
    """
    done = subprocess.run(
        ["git", "-C", str(repo_root), "show", f"{tree_oid}:{lockfile_path}"],
        capture_output=True, check=False,
    )
    if done.returncode != 0 or len(done.stdout) > MAX_REPORT_BYTES:
        return "unverified"
    try:
        lock = json.loads(done.stdout.decode("utf-8"))
    except (UnicodeDecodeError, ValueError):
        return "contradicted"
    if not isinstance(lock, dict):
        return "contradicted"
    if lock.get("lockfileVersion") not in (2, 3):
        return "unverified"
    packages = lock.get("packages")
    if not isinstance(packages, dict) or not isinstance(packages.get(""), dict):
        return "contradicted"
    for pkg_path, pkg_obj in packages.items():
        if not isinstance(pkg_path, str) or not isinstance(pkg_obj, dict):
            return "contradicted"
        if pkg_path != "":
            ver = pkg_obj.get("version")
            if not isinstance(ver, str) or _parse_semver(ver) is None:
                return "contradicted"
        required_tables = ("dependencies", "devDependencies") if pkg_path == "" else ("dependencies",)
        for table_name in required_tables:
            table = pkg_obj.get(table_name)
            if table is None:
                continue
            if not isinstance(table, dict):
                return "contradicted"
            for dep_name, dep_spec in table.items():
                if not isinstance(dep_name, str) or not isinstance(dep_spec, str):
                    return "contradicted"
                inst = _resolve_npm_hoisted(packages, pkg_path, dep_name)
                if not isinstance(inst, dict) or not isinstance(inst.get("version"), str):
                    return "contradicted"
                if not _semver_satisfies(inst["version"], dep_spec):
                    return "contradicted"
        # Optional dependencies: absent is permissible (e.g. platform-specific), but installed MUST satisfy range!
        opt_table = pkg_obj.get("optionalDependencies")
        if opt_table is not None:
            if not isinstance(opt_table, dict):
                return "contradicted"
            for dep_name, dep_spec in opt_table.items():
                if not isinstance(dep_name, str) or not isinstance(dep_spec, str):
                    return "contradicted"
                inst = _resolve_npm_hoisted(packages, pkg_path, dep_name)
                if inst is None:
                    continue
                if not isinstance(inst.get("version"), str) or not _semver_satisfies(inst["version"], dep_spec):
                    return "contradicted"
        # Peer dependencies: if installed, MUST satisfy range; if missing and not optional in peerDependenciesMeta, fail!
        peer_table = pkg_obj.get("peerDependencies")
        if peer_table is not None:
            if not isinstance(peer_table, dict):
                return "contradicted"
            peer_meta = pkg_obj.get("peerDependenciesMeta")
            if peer_meta is not None and not isinstance(peer_meta, dict):
                return "contradicted"
            for dep_name, dep_spec in peer_table.items():
                if not isinstance(dep_name, str) or not isinstance(dep_spec, str):
                    return "contradicted"
                inst = _resolve_npm_hoisted(packages, pkg_path, dep_name)
                if inst is None:
                    is_opt = isinstance(peer_meta, dict) and isinstance(peer_meta.get(dep_name), dict) and peer_meta[dep_name].get("optional") is True
                    if not is_opt:
                        return "contradicted"
                    continue
                if not isinstance(inst.get("version"), str) or not _semver_satisfies(inst["version"], dep_spec):
                    return "contradicted"
    return "verified"


def _verify_npm_lockfile_blob(repo_root: Path, tree_oid: str, lockfile_path: str) -> bool:
    return _verify_npm_lockfile_blob_status(repo_root, tree_oid, lockfile_path) == "verified"


def _member_lockfile_resolution_status(snapshot: dict[str, Any], member_id: str, repo_root: Path | None = None) -> str:
    """Return 'verified', 'unverified', or 'contradicted' for a member's lockfile resolution proof."""
    if not _member_has_lockfile_declaration_match(snapshot, member_id):
        return "unverified"
    contexts = [
        c for c in ((snapshot.get("profile") or {}).get("lockfiles") or {}).get("contexts") or []
        if c.get("manifest_path") == member_id or c.get("project_id") == member_id
    ]
    source = (snapshot.get("map") or {}).get("source") or {}
    tree_oid = str(source.get("tree") or "")
    for ctx in contexts:
        eco = str(ctx.get("ecosystem") or "")
        lock_path = str(ctx.get("lockfile_path") or "")
        if eco == "npm":
            if repo_root is None or source.get("mode") != "git" or not tree_oid or not lock_path:
                return "unverified"
            status = _verify_npm_lockfile_blob_status(repo_root, tree_oid, lock_path)
            if status != "verified":
                return status
        else:
            # NuGet's lockfile check explicitly notes it does not validate requested/resolved versions.
            return "unverified"
    return "verified"


def _member_has_verified_lockfile_resolution(snapshot: dict[str, Any], member_id: str, repo_root: Path | None = None) -> bool:
    return _member_lockfile_resolution_status(snapshot, member_id, repo_root=repo_root) == "verified"


def _is_exact_pin_unlocked(spec: str, ecosystem: str) -> bool:
    """Allowlist strictly exact, non-moving version pins when no verified lockfile covers the member."""
    v = spec.strip()
    if not v or "${" in v or v.endswith("-SNAPSHOT") or v.lower() in _FLOATING_TOKENS:
        return False
    if ecosystem in ("maven", "gradle"):
        return not bool(_MAVEN_RANGE.search(v))
    if ecosystem in ("npm", "pnpm", "yarn", "bun"):
        # Only exact X.Y.Z semver is pinned; 1.x, 1.2, beta, ^1.0.0, ~1.0.0, >=, * are all moving!
        return bool(_EXACT_SEMVER_RE.fullmatch(v))
    if ecosystem in ("python", "python-uv"):
        head = v.split(";", 1)[0].strip()
        if "==" not in head or any(op in head for op in (">=", "<=", "~=", "!=", ">", "<", ",")):
            return False
        _, ver = head.split("==", 1)
        ver = ver.strip()
        return bool(ver) and "*" not in ver
    if ecosystem == "cargo":
        # Cargo treats bare '1.2.3' as '^1.2.3' and '=1' / '=1.2' as ranges; only '=X.Y.Z' (all 3 parts) is exact.
        return v.startswith("=") and bool(_EXACT_SEMVER_RE.fullmatch(v[1:].strip()))
    if ecosystem == "nuget":
        # Per NuGet version ranges, plain '1.0.0' is a minimum (>= 1.0.0); only bracketed '[X.Y.Z]' is exact!
        if not (v.startswith("[") and v.endswith("]")):
            return False
        inner = v[1:-1].strip()
        return bool(inner) and "," not in inner and "*" not in inner and "(" not in inner and ")" not in inner
    return True


def has_moving_version(unit: dict[str, Any], snapshot: dict[str, Any] | None = None, *, repo_root: Path | None = None) -> bool:
    """Whether any member of the unit declares an unpinned/floating/moving dependency for resolving tools."""
    eco = str(unit.get("ecosystem") or "")
    for cond in unit.get("conditions") or []:
        code = cond.get("code") if isinstance(cond, dict) else str(cond)
        if code in ("maven_version_range", "floating_version", "nuget_floating_version"):
            return True
    members = list(unit.get("members") or [])
    member_lock_statuses = (
        {m: _member_lockfile_resolution_status(snapshot, m, repo_root=repo_root) for m in members}
        if snapshot is not None else {}
    )
    # A positive lockfile contradiction ALWAYS refuses resolved caching/reuse (never falls back to exact-pin approval!).
    if any(st == "contradicted" for st in member_lock_statuses.values()):
        return True
    unit_locked = bool(members) and bool(member_lock_statuses) and all(st == "verified" for st in member_lock_statuses.values())
    for ref in unit.get("external_references") or []:
        val = str(ref.get("value") or "")
        version_part = val.rsplit(":", 1)[-1] if eco in ("maven", "gradle") and ":" in val else val.rsplit("@", 1)[-1] if "@" in val else val
        if unit_locked and not version_part.endswith("-SNAPSHOT") and version_part.lower() not in _FLOATING_TOKENS:
            continue
        if not _is_exact_pin_unlocked(version_part, eco):
            return True
    # Check Gradle dependency declarations emitted on unit.gradle_dependencies[] (e.g. 1.+, latest.release).
    for gdep in unit.get("gradle_dependencies") or []:
        val = str(gdep.get("value") or "").strip()
        if not val:
            continue
        parts = val.split(":")
        ver = parts[2] if len(parts) >= 3 else ""
        if not _is_exact_pin_unlocked(ver, "gradle"):
            return True
    if snapshot is not None:
        member_set = set(members)
        for section in ((snapshot.get("profile") or {}).get("declarations") or {}, (snapshot.get("profile") or {}).get("projects") or {}):
            for proj in section.get("projects") or []:
                pid = str(proj.get("id") or "")
                if pid not in member_set:
                    continue
                member_locked = _member_has_verified_lockfile_resolution(snapshot, pid, repo_root=repo_root)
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
                    if member_locked and not spec_to_check.endswith("-SNAPSHOT") and spec_to_check.lower() not in _FLOATING_TOKENS:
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
    repo_root: Path | None = None,
    content_keyed_static: bool = False,
) -> str | None:
    """Derive a content-addressed cache key strictly from a complete dircue unit fingerprint.

    When `content_keyed_static=True` (strictly local file inspection such as offline syft, never claiming
    resolved=True), caches purely on local file bytes (`unit.fingerprint` + verified `extra_input_digests`)
    under an isolated `static-content-v1` namespace.
    For resolving/build tools (`content_keyed_static=False`), refuses any moving/unverified version specs.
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
    if not content_keyed_static and has_moving_version(unit, snapshot, repo_root=repo_root):
        return None
    extras_list = sorted((str(k), str(v)) for k, v in extra_input_digests)
    if any(v.startswith("unverified:") or not v for _, v in extras_list):
        return None
    res_units = (snapshot.get("map") or {}).get("resolution_units") or {}
    payload = {
        "schema": "dircue-unit-cache-key-v4",
        "cache_mode": "static-content-v1" if content_keyed_static else "resolved-v1",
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


def _validate_cache_provenance(
    prov: Any,
    meta: dict[str, Any],
    *,
    expected_extra_input_digests: Iterable[tuple[str, str]] | None = None,
    accepted_exit_codes: Iterable[int] | None = (0,),
    expected_materialization_mode: str | None = None,
) -> str | None:
    """Validate nested provenance fields in a cache sidecar against expected runtime inputs. Returns error reason or None."""
    if not isinstance(prov, dict):
        return "invalid_provenance_type"
    origin_snap = prov.get("origin_snapshot_sha256")
    if not isinstance(origin_snap, str) or not _SHA256_RE.fullmatch(origin_snap):
        return "invalid_origin_snapshot_sha256"
    origin_tree = prov.get("origin_source_tree", "")
    if not isinstance(origin_tree, str) or (origin_tree and not _GIT_OID_RE.fullmatch(origin_tree)):
        return "invalid_origin_source_tree"
    prov_extras = _valid_str_pairs(prov.get("extra_input_digests"))
    if prov_extras is None:
        return "invalid_extra_input_digests"
    if expected_extra_input_digests is not None and sorted(prov_extras) != sorted((str(k), str(v)) for k, v in expected_extra_input_digests):
        return "extra_input_digests_mismatch"
    if not _is_list_of(str, prov.get("normalized_argv")):
        return "invalid_provenance_normalized_argv"
    if "exit_code" not in prov:
        return "missing_provenance_exit_code"
    exit_code = prov["exit_code"]
    if isinstance(exit_code, bool) or not isinstance(exit_code, int):
        return "invalid_provenance_exit_code"
    if accepted_exit_codes is not None and exit_code not in set(accepted_exit_codes):
        return "unaccepted_exit_code"
    for key in ("tool", "tool_version", "descriptor_tool_version", "tool_digest", "osv_setup", "freshness_bucket", "materialization_mode", "original_report_sha256"):
        val = prov.get(key)
        if val is not None and not isinstance(val, str):
            return f"invalid_provenance_{key}"
    if "tool" in prov and prov["tool"] != meta.get("tool"):
        return "mismatched_provenance_tool"
    if "tool_version" in prov and prov["tool_version"] != meta.get("tool_version"):
        return "mismatched_provenance_tool_version"
    if "original_report_sha256" in prov and prov["original_report_sha256"] != meta.get("original_report_sha256"):
        return "mismatched_provenance_original_report_sha256"
    if expected_materialization_mode is not None and prov.get("materialization_mode", "") != expected_materialization_mode:
        return "materialization_mode_mismatch"
    for key in ("tool_digest", "osv_setup", "freshness_bucket"):
        if key in prov and prov[key] != meta.get(key, ""):
            return f"mismatched_provenance_{key}"
    if "normalized_argv" in prov and list(prov["normalized_argv"]) != list(meta.get("normalized_argv") or []):
        return "mismatched_provenance_normalized_argv"
    return None


class FingerprintCache:
    """Portable content-addressed store for per-unit CycloneDX SBOMs and their verified raw originals."""

    SCHEMA = "dircue-cache-meta-v3"

    def __init__(self, directory: Path, *, read_only: bool = False) -> None:
        self.directory = directory.resolve()
        self.read_only = read_only
        self.last_miss_reason: str = ""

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
    ) -> bool:
        """Persist a verified slice paired with its verified raw original bytes. Declines incomplete writes."""
        if self.read_only:
            return False
        if raw_report_bytes is None or sha256_bytes(raw_report_bytes) != piece.report_sha256:
            return False
        origin_snap = str(piece.provenance.get("origin_snapshot_sha256") or "")
        if not _SHA256_RE.fullmatch(origin_snap):
            return False
        self.directory.mkdir(parents=True, exist_ok=True)
        norm_bytes = json_bytes(subject_document(piece, spec_version=spec_version, timestamp=timestamp))
        eff_tdigest = tool_digest or str(piece.provenance.get("tool_digest") or "")
        eff_argv = list(normalized_argv or piece.provenance.get("normalized_argv") or ())
        eff_osv = osv_setup or str(piece.provenance.get("osv_setup") or "")
        prov = {
            **dict(piece.provenance),
            "origin_snapshot_sha256": origin_snap,
            "original_report_sha256": piece.report_sha256,
            "tool": piece.tool,
            "tool_version": piece.tool_version,
            "tool_digest": eff_tdigest,
            "normalized_argv": eff_argv,
            "osv_setup": eff_osv,
            "freshness_bucket": freshness_bucket,
            "exit_code": piece.provenance["exit_code"] if "exit_code" in piece.provenance else 0,
        }
        clean_producer = {k: v for k, v in piece.producer.items() if k in ("inventory", "graph") and v in _WEAKEN_CLAIMS}
        _atomic_write(self._raw_path(cache_key), raw_report_bytes)
        _atomic_write(self._entry_path(cache_key), norm_bytes)
        meta = {
            "schema": self.SCHEMA,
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
            "tool_digest": eff_tdigest,
            "normalized_argv": eff_argv,
            "osv_setup": eff_osv,
            "freshness_bucket": freshness_bucket,
            "original_report_sha256": piece.report_sha256,
            "has_raw_original": True,
            "caller_claims_resolved": bool(piece.resolved),
            "gaps": list(piece.gaps),
            "doubts": list(piece.doubts),
            "producer": clean_producer,
            "provenance": prov,
        }
        _atomic_write(self._meta_path(cache_key), json_bytes(meta))
        return True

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
        expected_extra_input_digests: Iterable[tuple[str, str]] | None = None,
        accepted_exit_codes: Iterable[int] | None = (0,),
        expected_materialization_mode: str | None = None,
        expected_resolved: bool | None = None,
    ) -> tuple[Slice, bytes] | None:
        self.last_miss_reason = ""

        def miss(reason: str) -> None:
            self.last_miss_reason = reason
            return None

        entry, raw_file, meta_file = self._entry_path(cache_key), self._raw_path(cache_key), self._meta_path(cache_key)
        if not entry.is_file() or not meta_file.is_file():
            return miss("not_found")
        try:
            if meta_file.stat().st_size > MAX_META_BYTES or entry.stat().st_size > MAX_REPORT_BYTES:
                return miss("entry_too_large")
            meta = json.loads(meta_file.read_text(encoding="utf-8"))
            norm_bytes = entry.read_bytes()
        except (OSError, ValueError):
            return miss("unreadable_or_malformed_json")
        if not isinstance(meta, dict):
            return miss("invalid_meta_object")
        if meta.get("schema") != self.SCHEMA:
            return miss("unsupported_cache_schema")
        if meta.get("cache_key") != cache_key:
            return miss("cache_key_mismatch")
        if not isinstance(meta.get("sha256"), str) or not _SHA256_RE.fullmatch(meta["sha256"]) or sha256_bytes(norm_bytes) != meta["sha256"]:
            return miss("normalized_digest_mismatch")
        if meta.get("subject_id") != subject.id or meta.get("scope") != subject.scope:
            return miss("subject_or_scope_mismatch")
        if not isinstance(meta.get("framework", ""), str) or meta.get("framework", "") != subject.framework:
            return miss("framework_mismatch")
        if not isinstance(meta.get("runtime", ""), str) or meta.get("runtime", "") != subject.runtime:
            return miss("runtime_mismatch")
        if not isinstance(meta.get("context_sha256", ""), str) or meta.get("context_sha256", "") != subject.context_sha256:
            return miss("context_mismatch")
        mc = _valid_str_pairs(meta.get("member_contexts"))
        if mc is None or sorted(mc) != sorted(subject.member_contexts):
            return miss("member_contexts_mismatch")
        if not isinstance(meta.get("tool"), str) or not isinstance(meta.get("tool_version"), str):
            return miss("invalid_tool_fields")
        if not isinstance(meta.get("tool_digest", ""), str) or not isinstance(meta.get("osv_setup", ""), str):
            return miss("invalid_tool_identity_fields")
        if not isinstance(meta.get("freshness_bucket", ""), str):
            return miss("invalid_freshness_bucket")
        if not isinstance(meta.get("caller_claims_resolved"), bool):
            return miss("invalid_caller_claims_resolved")
        if expected_resolved is not None and meta["caller_claims_resolved"] != expected_resolved:
            return miss("caller_claims_resolved_mismatch")
        if meta.get("has_raw_original") is not True:
            return miss("missing_paired_raw_original")
        if not _is_list_of(str, meta.get("normalized_argv")) or not _is_list_of(str, meta.get("gaps")) or not _is_list_of(str, meta.get("doubts")):
            return miss("invalid_list_fields")
        producer = meta.get("producer")
        if producer is not None:
            if not isinstance(producer, dict) or any(
                k not in ("inventory", "graph") or not isinstance(v, str) or v not in _WEAKEN_CLAIMS
                for k, v in producer.items()
            ):
                return miss("invalid_producer_claims")
        if expected_tool and meta.get("tool") != expected_tool:
            return miss("tool_mismatch")
        if expected_tool_digest and meta.get("tool_digest") != expected_tool_digest:
            return miss("tool_digest_mismatch")
        if expected_argv is not None and list(meta.get("normalized_argv") or []) != list(expected_argv):
            return miss("argv_mismatch")
        if expected_osv_setup is not None and meta.get("osv_setup", "") != expected_osv_setup:
            return miss("osv_setup_mismatch")
        if expected_freshness_bucket is not None and meta.get("freshness_bucket", "") != expected_freshness_bucket:
            return miss("freshness_bucket_mismatch")
        orig_sha = meta.get("original_report_sha256")
        if not isinstance(orig_sha, str) or not _SHA256_RE.fullmatch(orig_sha):
            return miss("invalid_original_report_sha256")
        prov_err = _validate_cache_provenance(
            meta.get("provenance"), meta,
            expected_extra_input_digests=expected_extra_input_digests,
            accepted_exit_codes=accepted_exit_codes,
            expected_materialization_mode=expected_materialization_mode,
        )
        if prov_err is not None:
            return miss(prov_err)
        if not raw_file.is_file():
            return miss("raw_original_file_missing")
        try:
            if raw_file.stat().st_size > MAX_REPORT_BYTES:
                return miss("raw_original_too_large")
            raw_bytes = raw_file.read_bytes()
        except OSError:
            return miss("raw_original_unreadable")
        if sha256_bytes(raw_bytes) != orig_sha:
            return miss("raw_original_digest_mismatch")
        doc, _ = validate_report(norm_bytes, expected_paths=expected_paths, foreign_paths=foreign_paths, max_spec_version=max_spec_version)
        if doc is None:
            return miss("cached_document_invalid")
        if contains_sensitive_text(doc):
            return miss("cached_document_contains_sensitive_text")
        res = GeneratorResult(
            meta["tool"], meta["tool_version"], 0,
            scope=subject.scope, has_resolved_graph=meta["caller_claims_resolved"],
            framework=subject.framework, runtime=subject.runtime,
            gaps=tuple(meta.get("gaps") or ()), doubts=tuple(meta.get("doubts") or ()),
            tool_digest=meta.get("tool_digest", ""),
            normalized_argv=tuple(meta.get("normalized_argv") or ()),
            osv_setup=meta.get("osv_setup", ""),
        )
        piece = make_slice(
            subject, doc, res, report_sha256=orig_sha,
            expected_paths=expected_paths, provenance=meta["provenance"],
        )
        if admit_slice_root(piece, expected_roots):
            return miss("wrong_root_identity")
        if isinstance(producer, dict):
            # Merge only valid weakening claims (incomplete beats unknown).
            for dim, val in producer.items():
                if piece.producer.get(dim) != "incomplete":
                    piece.producer[dim] = val
        return piece, raw_bytes
