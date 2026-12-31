"""Synthetic repositories, independent graph oracle, and official schema checker shared by tests.

The report builders copy the shape each tool really writes: Maven and Go
reports have no file locations, Syft lists paths relative to the scanned
directory and often no edges, and all of them change serialNumber and timestamp
on every run. Nothing here is real tool output.

The graph-edge oracle (`reachable_purl_edges`) and official CycloneDX JSON
Schema validator (`validate_official_cyclonedx`) are independent of
`sbom_slices.py` production code.
"""
from __future__ import annotations

from collections import deque
import functools
import importlib.util
import io
import itertools
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest
import uuid
import zipfile

import orchestrate as O

REPO = Path(__file__).resolve().parents[3]
DESCRIPTORS = Path(__file__).resolve().parent / "descriptors"
SCHEMAS_DIR = Path(__file__).resolve().parent / "schemas"
ALL_TIERS = DESCRIPTORS / "all-tiers.json"
_runs = itertools.count(1)


def cdx_bytes(doc: dict) -> bytes:
    return (json.dumps(doc, indent=2, sort_keys=True) + "\n").encode("utf-8")


def remove_tree(path: Path) -> None:
    def retry(func, target, _error):
        os.chmod(target, stat.S_IRWXU)
        func(target)

    shutil.rmtree(path, **({"onexc": retry} if sys.version_info >= (3, 12) else {"onerror": retry}))


def git(repo: Path, *args: str) -> str:
    done = subprocess.run(["git", *args], cwd=repo, env={**os.environ, "GIT_CONFIG_NOSYSTEM": "1"}, capture_output=True, text=True, encoding="utf-8", check=False)
    if done.returncode != 0:
        raise AssertionError(f"git {args!r} failed: {done.stderr}")
    return done.stdout.strip()


def commit_repo(repo: Path, hooks: Path, message: str = "synthetic fixture") -> str:
    if not (repo / ".git").exists():
        git(repo, "init", "--quiet", "-b", "main")
        git(repo, "config", "core.autocrlf", "false")
    git(repo, "add", "-A")
    git(repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "-c", f"core.hooksPath={hooks}", "commit", "--quiet", "--allow-empty", "-m", message)
    return git(repo, "rev-parse", "HEAD")


# Repository files


def pom(name: str, deps: list[tuple[str, str]], extra: str = "") -> str:
    body = "".join(f"<dependency><groupId>org.example</groupId><artifactId>{a}</artifactId><version>{v}</version></dependency>" for a, v in deps)
    return f'<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>{name}</artifactId><version>1.0.0</version>{extra}<dependencies>{body}</dependencies></project>\n'


def package_json(name: str, deps: dict[str, str], **extra) -> str:
    return json.dumps({"name": name, "version": "1.0.0", "dependencies": deps, **extra}) + "\n"


def package_lock(name: str, deps: dict[str, str]) -> str:
    packages = {"": {"name": name, "version": "1.0.0", "dependencies": deps}, **{f"node_modules/{n}": {"version": v} for n, v in deps.items()}}
    return json.dumps({"name": name, "version": "1.0.0", "lockfileVersion": 3, "packages": packages}) + "\n"


def csproj(refs: dict[str, str], frameworks: str = "net8.0") -> str:
    tag = "TargetFrameworks" if ";" in frameworks else "TargetFramework"
    body = "".join(f'<PackageReference Include="{n}" Version="{v}" />' for n, v in refs.items())
    return f'<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><{tag}>{frameworks}</{tag}></PropertyGroup><ItemGroup>{body}</ItemGroup></Project>\n'


def write_jar(path: Path, artifact: str, version: str, tail: bytes = b"") -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(path, "w", compression=zipfile.ZIP_STORED) as jar:
        for name, data in (("META-INF/MANIFEST.MF", f"Manifest-Version: 1.0\nImplementation-Version: {version}\n"), (f"META-INF/maven/org.example/{artifact}/pom.properties", f"groupId=org.example\nartifactId={artifact}\nversion={version}\n"), ("data/blob.bin", tail)):
            if data:
                jar.writestr(zipfile.ZipInfo(name, (2026, 1, 1, 0, 0, 0)), data)


def archive(*members: str) -> bytes:
    """A ZIP file whose members only look like JAR files."""
    data = io.BytesIO()
    with zipfile.ZipFile(data, "w") as bundle:
        for name in members:
            bundle.writestr(name, b"PK\x03\x04dummy")
    return data.getvalue()


# Generator reports


def _envelope(root: dict | None, components: list[dict], edges: dict[str, list[str]] | None, **extra) -> dict:
    run = next(_runs)
    doc = {"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1, "serialNumber": f"urn:uuid:{uuid.uuid4()}", "metadata": {"timestamp": f"2026-01-01T{run // 3600 % 24:02}:{run // 60 % 60:02}:{run % 60:02}Z"}, "components": components}
    if root:
        doc["metadata"]["component"] = root
    if edges is not None:
        doc["dependencies"] = [{"ref": r, "dependsOn": c} for r, c in edges.items()]
    return {**doc, **extra}


def resolved_bom(root: str, edges: dict[str, list[str]], purl: str = "pkg:maven/org.example/{}@{}?type=jar", **extra) -> dict:
    """A resolved graph the way the Maven and Go tools write one: package URLs as references and no locations.

    Names are "artifact:version". A name used only as a child has no edges of its own recorded.
    """
    def ref(item: str) -> str:
        return purl.format(*item.split(":"))

    def component(item: str, kind: str) -> dict:
        name, version = item.split(":")
        return {"type": kind, "bom-ref": ref(item), "name": name.split("/")[-1], "version": version, "purl": ref(item)}

    names = sorted({n for r, c in edges.items() for n in [r, *c]} - {root})
    return _envelope(component(root, "application"), [component(n, "library") for n in names], {ref(r): [ref(c) for c in sorted(cs)] for r, cs in edges.items()}, **extra)


def syft_bom(scanned: str, found: list[tuple[str, str]], **extra) -> dict:
    """A static inventory the way Syft writes one: (package URL, path inside the scanned directory)."""
    components = [
        {"type": "library", "bom-ref": f"{purl}{'&' if '?' in purl else '?'}package-id={n:016x}", "name": purl.split("@")[0].split("/")[-1], "version": purl.split("?")[0].split("@")[-1], "purl": purl, "properties": [{"name": "syft:package:type", "value": "example"}, {"name": "syft:location:0:path", "value": path}]}
        for n, (purl, path) in enumerate(found)
    ]
    return _envelope({"type": "file", "bom-ref": uuid.uuid4().hex[:16], "name": scanned}, components, None, **extra)


def result(tool: str, doc: dict, **claims) -> O.GeneratorResult:
    return O.GeneratorResult(tool, "1.0.0", 0, cdx_bytes(doc), **claims)


def write_launcher(folder: Path, name: str, *command: str | Path) -> Path:
    """An executable file that runs a command with the caller's arguments added."""
    path = folder / (f"{name}.cmd" if os.name == "nt" else name)
    call = " ".join(f'"{part}"' for part in command)
    path.write_text(f"@{call} %*\n" if os.name == "nt" else f'#!/bin/sh\nexec {call} "$@"\n', encoding="utf-8")
    path.chmod(0o755)
    return path


def build_runner(**changes) -> O.RunnerCapabilities:
    """A runner that has every tool and is allowed to run builds (and Setup B network resolver)."""
    return O.RunnerCapabilities(**{
        "tools": set(O.TOOLS),
        "sdks": {"java", "node", "go", "dotnet", "python", "rust"},
        "allow_build_execution": True,
        "allow_network_resolvers": True,
        "osv_setup": "B",
        **changes,
    })


# Independent graph oracle (does NOT import sbom_slices traversal)


def _index_node_identities(doc: dict) -> dict[str, str]:
    """Independently map every bom-ref (root, components, nested components, services) to its PURL or bom-ref."""
    identities: dict[str, str] = {}
    stack: list[dict] = []
    meta_comp = (doc.get("metadata") or {}).get("component")
    if isinstance(meta_comp, dict):
        stack.append(meta_comp)
    stack.extend(doc.get("components") or [])
    stack.extend(doc.get("services") or [])
    while stack:
        node = stack.pop()
        if not isinstance(node, dict):
            continue
        bref = node.get("bom-ref")
        if isinstance(bref, str):
            identities[bref] = str(node.get("purl") or bref)
        stack.extend(node.get("components") or [])
        stack.extend(node.get("services") or [])
    return identities


def component_purls(doc: dict) -> set[str]:
    found: set[str] = set()
    stack = list(doc.get("components") or [])
    while stack:
        c = stack.pop()
        if isinstance(c, dict):
            if c.get("purl"):
                found.add(c["purl"])
            stack.extend(c.get("components") or [])
    return found


def reachable_purl_edges(doc: dict, root_ref: str, edge_field: str = "dependsOn") -> set[tuple[str, str]]:
    """Independent BFS edge oracle returning reachable (src_identity, dst_identity) pairs from root_ref."""
    identities = _index_node_identities(doc)
    adj: dict[str, list[str]] = {}
    for dep in doc.get("dependencies") or []:
        ref = dep.get("ref")
        if isinstance(ref, str):
            adj[ref] = list(dep.get(edge_field) or [])
    visited: set[str] = {root_ref}
    queue: deque[str] = deque([root_ref])
    out: set[tuple[str, str]] = set()
    while queue:
        src = queue.popleft()
        for dst in adj.get(src, ()):
            out.add((identities.get(src, src), identities.get(dst, dst)))
            if dst not in visited:
                visited.add(dst)
                queue.append(dst)
    return out


def reachable_purl_vertices(doc: dict, root_ref: str) -> set[str]:
    """Independent BFS vertex oracle returning reachable node identities from root_ref."""
    identities = _index_node_identities(doc)
    adj = {dep["ref"]: list(dep.get("dependsOn") or []) for dep in doc.get("dependencies") or [] if isinstance(dep.get("ref"), str)}
    visited: set[str] = {root_ref}
    queue: deque[str] = deque([root_ref])
    while queue:
        for dst in adj.get(queue.popleft(), ()):
            if dst not in visited:
                visited.add(dst)
                queue.append(dst)
    return {identities.get(v, v) for v in visited}


def coverage(doc: dict) -> str:
    """The claim for the whole document, which is always written first."""
    return doc["compositions"][0]["aggregate"]


def subject_claims(doc: dict, key: str) -> tuple[str, str]:
    """The inventory and relationship claims for one subject."""
    inventory = next(c["aggregate"] for c in doc["compositions"][1:] if c.get("assemblies") == [key])
    graph = next(c["aggregate"] for c in doc["compositions"][1:] if key in c.get("dependencies", []))
    return inventory, graph


# Official CycloneDX Draft-7 Schema Validator (offline, resolves external $refs)


@functools.lru_cache(maxsize=8)
def _load_schema_bundle(schemas_dir: str) -> dict[str, dict]:
    folder = Path(schemas_dir)
    bundle: dict[str, dict] = {}
    for sf in sorted(folder.glob("*.json")):
        data = json.loads(sf.read_text(encoding="utf-8"))
        bundle[sf.name] = data
        if data.get("$id"):
            bundle[data["$id"]] = data
        bundle[f"http://cyclonedx.org/schema/{sf.name}"] = data
    return bundle


def _resolve_ref(ref: str, current_doc: dict, bundle: dict[str, dict]) -> tuple[dict, dict]:
    if ref.startswith("#"):
        target_doc, pointer = current_doc, ref[1:]
    else:
        file_part, _, pointer = ref.partition("#")
        target_doc = bundle.get(file_part) or bundle.get(file_part.rsplit("/", 1)[-1])
        if target_doc is None:
            raise KeyError(f"unresolved schema $ref: {ref}")
    node: object = target_doc
    if pointer:
        for part in pointer.lstrip("/").split("/"):
            part = part.replace("~1", "/").replace("~0", "~")
            node = node[part]  # type: ignore[index]
    return node, target_doc  # type: ignore[return-value]


def _stdlib_schema_errors(value, schema, current_doc: dict, bundle: dict[str, dict], path: str = "$") -> list[str]:
    if isinstance(schema, bool):
        return [] if schema else [f"{path}: disallowed"]
    if "$ref" in schema:
        resolved, next_doc = _resolve_ref(schema["$ref"], current_doc, bundle)
        return _stdlib_schema_errors(value, resolved, next_doc, bundle, path)
    types = {"object": dict, "array": list, "string": str, "integer": int, "number": (int, float), "boolean": bool, "null": type(None)}
    if wanted := schema.get("type"):
        allowed = [wanted] if isinstance(wanted, str) else wanted
        ok = any((isinstance(value, types[t]) and (t not in ("integer", "number") or not isinstance(value, bool))) for t in allowed)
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
        if schema.get("format") == "uri" and not re.match(r"^[A-Za-z][A-Za-z0-9+.-]*:", value):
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


def validate_official_cyclonedx(doc: dict, schemas_dir: Path | None = None) -> list[str]:
    """Validate a CycloneDX 1.5, 1.6, or 1.7 document offline against the bundled official schemas.

    Uses `jsonschema` + `referencing` when installed, and falls back to the full-`$ref`,
    exact-`oneOf` standard-library Draft-7 validator above so offline CI validates every schema.
    """
    folder = Path(os.environ.get("CYCLONEDX_SCHEMAS") or schemas_dir or SCHEMAS_DIR)
    spec = str(doc.get("specVersion") or "")
    sname = f"bom-{spec}.schema.json"
    schema_path = folder / sname
    if not schema_path.is_file():
        return [f"missing official schema {sname} in {folder}"]
    bundle = _load_schema_bundle(str(folder.resolve()))
    schema = bundle[sname]
    if importlib.util.find_spec("jsonschema") is not None and importlib.util.find_spec("referencing") is not None:
        import jsonschema
        from referencing import Registry, Resource

        resources = [(k, Resource.from_contents(v)) for k, v in bundle.items()]
        fc = jsonschema.FormatChecker()
        fc.checks("uri")(lambda val: isinstance(val, str) and bool(re.match(r"^[A-Za-z][A-Za-z0-9+.-]*:", val)))
        validator = jsonschema.Draft7Validator(schema, registry=Registry().with_resources(resources), format_checker=fc)
        return [f"{list(e.path)}: {e.message}" for e in validator.iter_errors(doc)]
    return _stdlib_schema_errors(doc, schema, schema, bundle)


class ExampleTest(unittest.TestCase):
    """Builds synthetic repositories and runs the real dircue against them."""

    @classmethod
    def setUpClass(cls) -> None:
        tmp = tempfile.TemporaryDirectory(prefix="dircue-sbom-example-")
        cls.addClassCleanup(tmp.cleanup)
        cls.base = Path(tmp.name).resolve()
        cls.hooks = cls.base / "no-hooks"
        cls.hooks.mkdir()
        if candidate := os.environ.get("DIRCUE_CANDIDATE"):
            cls.binary = Path(candidate).resolve(strict=True)
            return
        cls.binary = cls.base / ("dircue.exe" if os.name == "nt" else "dircue")
        done = subprocess.run(["go", "build", "-o", str(cls.binary), "."], cwd=REPO, capture_output=True, text=True, encoding="utf-8", check=False)
        if done.returncode != 0:
            raise AssertionError(f"go build failed: {done.stderr}")

    def setUp(self) -> None:
        self.dir = self.base / self._testMethodName
        self.dir.mkdir()
        self.repo = self.dir / "repo"

    def commit(self, files: dict[str, str | bytes]) -> str:
        """Commit exactly these files."""
        self.repo.mkdir(exist_ok=True)
        for old in [p for p in self.repo.rglob("*") if p.is_file() and ".git" not in p.relative_to(self.repo).parts]:
            old.unlink()
        for name, data in files.items():
            path = self.repo / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(data if isinstance(data, bytes) else data.encode())
        return commit_repo(self.repo, self.hooks)

    def jar(self, artifact: str, version: str, tail: bytes = b"") -> bytes:
        path = self.dir / "scratch.jar"
        write_jar(path, artifact, version, tail)
        return path.read_bytes()

    def snapshot(self, files: dict[str, str | bytes], name: str, **options) -> Path:
        path = self.dir / f"{name}.json"
        O.capture_snapshot(self.binary, self.repo, path, rev=self.commit(files), **options)
        return path

    def pipeline(self, invoke, caps: O.RunnerCapabilities | None = None, out: str = "out", **options) -> dict:
        return O.run_pipeline(self.binary, self.repo, self.dir / out, ALL_TIERS, caps or build_runner(), invoke, **options)

    def assertRow(self, res: dict, subject: str, **expected) -> dict:
        row = next(r for r in res["handoff"]["accounting"] if subject in (r["subject_id"], r.get("path")))
        self.assertEqual({k: row.get(k) for k in expected}, expected)
        return row
