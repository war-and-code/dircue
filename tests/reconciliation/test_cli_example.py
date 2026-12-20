#!/usr/bin/env python3
"""Offline #214 example using a real CLI and synthetic Maven/SBOM inputs.

Run: python3 -m unittest discover -s tests/reconciliation -v
Set DIRCUE_CANDIDATE to test an existing binary, or build with Go. Requires Git.
"""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

REPO = Path(__file__).resolve().parents[2]
PARENT = """<project><modelVersion>4.0.0</modelVersion><groupId>example</groupId>
<artifactId>parent</artifactId><version>1</version><packaging>pom</packaging></project>"""
CHILD = """<project><modelVersion>4.0.0</modelVersion><parent><groupId>example</groupId>
<artifactId>parent</artifactId><version>1</version><relativePath>../parent/pom.xml</relativePath></parent>
<artifactId>{name}</artifactId><dependencies>
<dependency><groupId>example</groupId><artifactId>lib</artifactId><version>{version}</version></dependency>
<dependency><groupId>example</groupId><artifactId>helpers</artifactId><version>1</version><classifier>tests</classifier></dependency>
<dependency><groupId>example</groupId><artifactId>testlib</artifactId><version>1</version><scope>test</scope></dependency>
</dependencies>{bom}</project>"""
BOM = """<dependencyManagement><dependencies><dependency><groupId>external</groupId>
<artifactId>bom</artifactId><version>1</version><type>pom</type><scope>import</scope>
</dependency></dependencies></dependencyManagement>"""


def run(*args, cwd=None):
    result = subprocess.run([str(arg) for arg in args], cwd=cwd, text=True,
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False)
    if result.returncode:
        raise AssertionError(f"{args!r} failed: {result.stderr}")
    return result.stdout.strip()


class SharedInputsExample(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temp = tempfile.TemporaryDirectory(prefix="dircue-reconciliation-")
        cls.base = Path(cls.temp.name)
        if candidate := os.environ.get("DIRCUE_CANDIDATE"):
            cls.binary = Path(candidate).resolve(strict=True)
        else:
            cls.binary = cls.base / ("dircue.exe" if os.name == "nt" else "dircue")
            run("go", "build", "-o", cls.binary, "./cmd/dirq", cwd=REPO)

    @classmethod
    def tearDownClass(cls):
        cls.temp.cleanup()

    def setUp(self):
        self.root = self.base / self._testMethodName
        for name in ("parent", "a", "b"):
            (self.root / name).mkdir(parents=True)
        (self.root / "parent/pom.xml").write_text(PARENT)
        for name in ("a", "b"):
            (self.root / name / "pom.xml").write_text(
                CHILD.format(name=name, version="1", bom=BOM if name == "a" else ""))
        run("git", "init", "--quiet", cwd=self.root)
        run("git", "add", ".", cwd=self.root)
        run("git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
            "-c", "commit.gpgsign=false", "-c", f"core.hooksPath={self.base / 'no-hooks'}",
            "commit", "--quiet", "-m", "synthetic fixture", cwd=self.root)
        self.tree = run("git", "rev-parse", "HEAD^{tree}", cwd=self.root)

    def report(self, kind, *, located=True):
        if kind == "syft-json":
            doc = {"descriptor": {"name": "syft", "version": "1"}, "source": {"type": "directory"},
                   "artifacts": [{"id": "lib", "name": "lib", "version": "1", "type": "java-archive",
                                  "purl": "pkg:maven/example/lib@1", "locations": [{"path": "a/pom.xml"}]},
                                 {"id": "helpers", "name": "helpers", "version": "1", "type": "java-archive",
                                  "purl": "pkg:maven/example/helpers@1?classifier=tests&type=jar", "locations": [{"path": "a/pom.xml"}]}]}
        else:
            doc = {"bomFormat": "CycloneDX", "specVersion": "1.6", "components": [
                {"type": "library", "bom-ref": "lib", "name": "lib", "version": "1",
                 "purl": "pkg:maven/example/lib@1", "evidence": {"occurrences": [{"location": "a/pom.xml"}]}},
                {"type": "library", "bom-ref": "helpers", "name": "helpers", "version": "1",
                 "purl": "pkg:maven/example/helpers@1?type=jar&classifier=tests",
                 "evidence": {"occurrences": [{"location": "a/pom.xml"}]}}]}
        if not located:
            if kind == "syft-json":
                doc["artifacts"][0]["locations"] = []
            else:
                doc["components"][0]["evidence"]["occurrences"] = []
        raw = json.dumps(doc, separators=(",", ":")).encode()
        path = self.base / (self._testMethodName + "-" + kind + ".json")
        path.write_bytes(raw)
        return path, hashlib.sha256(raw).hexdigest()

    def scan(self, kind, *, source="git", binding="verified", limit=None, located=True):
        report, digest = self.report(kind, located=located)
        args = [self.binary, "map", "--json", "--source", source, "--resolution-units",
                "--attach", f"{kind}={report}"]
        if binding != "unknown":
            tree = self.tree if binding == "verified" else "0" * 40
            args += ["--attach-identity", f"{digest}={tree}", "--attach-coverage",
                     digest + '=' + json.dumps({"scope": "runtime", "status": "complete",
                                                "members": ["a/pom.xml", "b/pom.xml"]})]
        if limit is not None:
            args += ["--set", f"attachment.record_limit={limit}"]
        return json.loads(run(*args, self.root))

    @staticmethod
    def rows(doc):
        return {(r["member"], r["identity"]["name"]): r for r in
                doc["dependency_reconciliation"]["comparisons"]
                if r["declaration"]["kind"] == "maven-dependency"}

    @staticmethod
    def units(doc):
        return {u["id"]: u for u in doc["resolution_units"]["units"]}

    def test_evidence_scope_binding_and_incomplete_report(self):
        for kind in ("syft-json", "cyclonedx-json"):
            with self.subTest(kind=kind):
                doc = self.scan(kind)
                rows = self.rows(doc)
                self.assertEqual(rows[("a/pom.xml", "lib")]["state"], "supported_match")
                self.assertEqual(rows[("b/pom.xml", "lib")]["state"], "missing_from_report")
                self.assertEqual(rows[("a/pom.xml", "helpers")]["state"], "supported_match")
                self.assertIn("classifier_match", rows[("a/pom.xml", "helpers")]["reason_codes"])
                self.assertEqual(rows[("b/pom.xml", "helpers")]["state"], "indeterminate")
                for member in ("a/pom.xml", "b/pom.xml"):
                    self.assertEqual(rows[(member, "testlib")]["state"], "scope_excluded")
                    self.assertEqual(rows[(member, "lib")]["declaration"]["evidence"][0]["path"], member)
                self.assertTrue(any(x["kind"] == "bom-import" and x["value"] == "external:bom:1"
                                    for x in self.units(doc)["maven:a/pom.xml"]["external_references"]))
                for binding in ("unknown", "mismatch"):
                    self.assertTrue(all(r["state"] == "indeterminate" for r in
                                        self.rows(self.scan(kind, binding=binding)).values()))
                # One retained record cannot cover the two located packages.
                limited = self.rows(self.scan(kind, limit=1))
                self.assertTrue(all(limited[(m, "lib")]["state"] == "indeterminate"
                                    for m in ("a/pom.xml", "b/pom.xml")))
                unlocated = self.rows(self.scan(kind, located=False))
                self.assertTrue(all(unlocated[(m, "lib")]["state"] == "indeterminate"
                                    for m in ("a/pom.xml", "b/pom.xml")))

    def test_shared_inputs_and_dirty_directory(self):
        kind = "cyclonedx-json"
        baseline = self.scan(kind)
        before = self.units(baseline)
        (self.root / "README.md").write_text("An unrelated working-tree edit.\n")
        readme = self.units(self.scan(kind, source="directory", binding="unknown"))
        for member in ("a", "b"):
            self.assertEqual(before[f"maven:{member}/pom.xml"]["fingerprint"],
                             readme[f"maven:{member}/pom.xml"]["fingerprint"])
        parent = self.root / "parent/pom.xml"
        parent.write_text(PARENT.replace("</project>", "<description>changed</description></project>"))
        changed = self.units(self.scan(kind, source="directory", binding="unknown"))
        for member in ("a", "b"):
            self.assertNotEqual(before[f"maven:{member}/pom.xml"]["fingerprint"]["digest"],
                                changed[f"maven:{member}/pom.xml"]["fingerprint"]["digest"])
        child = self.root / "a/pom.xml"
        child.write_text(CHILD.format(name="a", version="2", bom=BOM))
        git_rows = self.rows(self.scan(kind))
        dir_rows = self.rows(self.scan(kind, source="directory", binding="unknown"))
        self.assertEqual(git_rows[("a/pom.xml", "lib")]["identity"]["version"], "1")
        self.assertEqual(dir_rows[("a/pom.xml", "lib")]["identity"]["version"], "2")
        self.assertEqual(dir_rows[("a/pom.xml", "lib")]["state"], "indeterminate")


if __name__ == "__main__":
    unittest.main()
