"""Synthetic repositories and reports shared by the example tests.

The report builders copy the shape each tool really writes: Maven and Go
reports have no file locations, Syft lists paths relative to the scanned
directory and often no edges, and all of them change serialNumber and timestamp
on every run. Nothing here is real tool output.
"""
from __future__ import annotations

import io
import itertools
import json
import os
from pathlib import Path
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
    """A runner that has every tool and is allowed to run builds."""
    return O.RunnerCapabilities(**{"tools": set(O.TOOLS), "sdks": {"java", "node", "go", "dotnet", "python", "rust"}, "allow_build_execution": True, **changes})


# Reading results


def component_purls(doc: dict) -> set[str]:
    return {c["purl"] for c in doc.get("components", []) if c.get("purl")}


def reachable_purl_edges(doc: dict, root_ref: str) -> set[tuple[str, str]]:
    from sbom_slices import extract_reachable_edges

    names = {c["bom-ref"]: c.get("purl", c["bom-ref"]) for c in doc["components"]}
    edges = {d["ref"]: d.get("dependsOn", []) for d in doc.get("dependencies", [])}
    return {(names[a], names[b]) for a, b in extract_reachable_edges({root_ref}, edges)}


def coverage(doc: dict) -> str:
    """The claim for the whole document, which is always written first."""
    return doc["compositions"][0]["aggregate"]


def subject_claims(doc: dict, key: str) -> tuple[str, str]:
    """The inventory and relationship claims for one subject."""
    inventory = next(c["aggregate"] for c in doc["compositions"][1:] if c.get("assemblies") == [key])
    graph = next(c["aggregate"] for c in doc["compositions"][1:] if key in c.get("dependencies", []))
    return inventory, graph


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
