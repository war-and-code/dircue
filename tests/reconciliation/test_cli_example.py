#!/usr/bin/env python3
"""Offline #214 examples using a real CLI, synthetic workspaces and supplied reports.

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


def run(*args, cwd=None, env=None):
    result = subprocess.run([str(arg) for arg in args], cwd=cwd, env=env, text=True,
                            stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False)
    if result.returncode:
        raise AssertionError(f"{args!r} failed: {result.stderr}")
    return result.stdout.strip()


class CandidateExample(unittest.TestCase):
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

    def commit_fixture(self, root):
        run("git", "init", "--quiet", cwd=root)
        run("git", "add", ".", cwd=root)
        run("git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
            "-c", "commit.gpgsign=false", "-c", f"core.hooksPath={self.base / 'no-hooks'}",
            "commit", "--quiet", "-m", "synthetic fixture", cwd=root)


class SharedInputsExample(CandidateExample):
    def setUp(self):
        self.root = self.base / self._testMethodName
        for name in ("parent", "a", "b"):
            (self.root / name).mkdir(parents=True)
        (self.root / "parent/pom.xml").write_text(PARENT)
        for name in ("a", "b"):
            (self.root / name / "pom.xml").write_text(
                CHILD.format(name=name, version="1", bom=BOM if name == "a" else ""))
        self.commit_fixture(self.root)
        self.tree = run("git", "rev-parse", "HEAD^{tree}", cwd=self.root)

    @staticmethod
    def report(kind, *, located=True):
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
        return doc

    def scan(self, kind, *, source="git", binding="verified", limit=None, located=True, report_doc=None, scope="runtime"):
        if report_doc is None:
            report_doc = self.report(kind, located=located)
        raw = json.dumps(report_doc, separators=(",", ":")).encode()
        report = self.base / (self._testMethodName + "-" + kind + ".json")
        report.write_bytes(raw)
        digest = hashlib.sha256(raw).hexdigest()
        args = [self.binary, "map", "--json", "--source", source, "--resolution-units",
                "--attach", f"{kind}={report}"]
        if binding != "unknown":
            tree = self.tree if binding == "verified" else "0" * 40
            args += ["--attach-identity", f"{digest}={tree}", "--attach-coverage",
                     digest + '=' + json.dumps({"scope": scope, "status": "complete",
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

    def test_enterprise_shared_and_classified_packages(self):
        members = ["services/token-service/pom.xml", "b/pom.xml"]
        dependencies = [
            ("io.jsonwebtoken", "jjwt-api", ""),
            ("software.amazon.awssdk", "secretsmanager", ""),
            ("org.example", "shared", ""),
            ("org.example", "native", "linux-x86_64"),
            ("org.example", "native", "linux-aarch_64"),
            ("org.example", "mixed", ""),
            ("org.example", "mixed", "tests"),
            ("org.example", "absent", ""),
        ]
        dependency_xml = "".join(
            "<dependency><groupId>{}</groupId><artifactId>{}</artifactId><version>1</version>{}</dependency>".format(
                group, name, "<classifier>{}</classifier>".format(classifier) if classifier else "")
            for group, name, classifier in dependencies)
        for member in members:
            pom = self.root / member
            pom.parent.mkdir(parents=True, exist_ok=True)
            pom.write_text("<project><modelVersion>4.0.0</modelVersion><groupId>example</groupId>"
                           "<artifactId>{}</artifactId><version>1</version><dependencies>{}</dependencies>"
                           "</project>".format(pom.parent.name, dependency_xml))
        run("git", "add", ".", cwd=self.root)
        run("git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
            "-c", "commit.gpgsign=false", "-c", f"core.hooksPath={self.base / 'no-hooks'}",
            "commit", "--quiet", "-m", "enterprise fixtures", cwd=self.root)
        tree = run("git", "rev-parse", "HEAD^{tree}", cwd=self.root)

        for kind in ("cyclonedx-json", "syft-json"):
            with self.subTest(kind=kind):
                records = []
                for index, (group, name, classifier) in enumerate(dependencies[:-1]):
                    qualifier = "?type=jar&classifier=" + classifier if classifier else ""
                    purl = f"pkg:maven/{group}/{name}@1{qualifier}"
                    if name == "jjwt-api":
                        purl += "?repository_url=https://user:password@private.example/path-secret"
                    if kind == "cyclonedx-json":
                        records.append({"type": "library", "bom-ref": f"maven-{index}", "name": name,
                                        "version": "1", "purl": purl,
                                        "evidence": {"occurrences": [{"location": m} for m in members]}})
                    else:
                        records.append({"id": f"maven-{index}", "type": "java-archive", "name": name,
                                        "version": "1", "purl": purl,
                                        "locations": [{"path": m} for m in members]})
                if kind == "cyclonedx-json":
                    records.extend([
                        {"type": "library", "bom-ref": "os-pkg", "name": "openssl", "version": "1",
                         "purl": "pkg:deb/debian/openssl@1?arch=amd64&distro=debian-12"},
                        {"type": "operating-system", "bom-ref": "os", "name": "debian", "version": "12"},
                    ])
                    report_doc = {"bomFormat": "CycloneDX", "specVersion": "1.6", "components": records}
                else:
                    records.extend([
                        {"id": "os-pkg", "type": "deb", "name": "openssl", "version": "1",
                         "purl": "pkg:deb/debian/openssl@1?arch=amd64&distro=debian-12"},
                        {"id": "legacy", "type": "java-archive", "name": "legacy-vendor-helper",
                         "version": "1", "purl": "", "locations": [{"path": "/libs/legacy.jar"}]},
                    ])
                    report_doc = {"descriptor": {"name": "syft", "version": "1"},
                                  "source": {"type": "directory"}, "artifacts": records}
                raw = json.dumps(report_doc, separators=(",", ":")).encode()
                report = self.base / (self._testMethodName + kind + ".json")
                report.write_bytes(raw)
                digest = hashlib.sha256(raw).hexdigest()
                coverage = json.dumps({"scope": "runtime", "status": "complete", "members": members})
                output = run(self.binary, "map", "--json", "--source", "git", "--resolution-units",
                             "--attach", f"{kind}={report}", "--attach-identity", f"{digest}={tree}",
                             "--attach-coverage", f"{digest}={coverage}", self.root)
                for secret in ("private.example", "path-secret", "password", "repository_url"):
                    self.assertNotIn(secret, output)
                comparisons = json.loads(output)["dependency_reconciliation"]["comparisons"]
                rows = {(row["member"], row["identity"]["name"], row["identity"].get("classifier", "")): row
                        for row in comparisons if row["declaration"]["kind"] == "maven-dependency"
                        and row["member"] in members}
                for member in members:
                    for _, name, classifier in dependencies[:-1]:
                        self.assertEqual(rows[(member, name, classifier)]["state"], "supported_match",
                                         rows[(member, name, classifier)])
                    self.assertEqual(rows[(member, "absent", "")]["state"], "missing_from_report")

    def test_external_archives_and_container_purls(self):
        for kind in ("cyclonedx-json", "syft-json"):
            syft = kind == "syft-json"
            for scenario in ("standalone", "nested", "unindexed", "mixed", "oci", "docker"):
                with self.subTest(kind=kind, scenario=scenario):
                    doc = self.report(kind)
                    records = doc["artifacts" if syft else "components"]
                    extra = records[0].copy()
                    extra["id" if syft else "bom-ref"] = "extra"
                    if scenario in ("oci", "docker"):
                        digest = "sha256:" + "a" * 64
                        version = digest.replace(":", "%3A") if scenario == "oci" else digest
                        purl = f"pkg:{scenario}/image@{version}?repository_url=https://user:password@private.example/path-secret"
                        records.append({"name": "image", "version": digest, "type": "container", "purl": purl})
                    elif scenario == "mixed":
                        if syft:
                            records[0]["locations"].append({"path": "/third_party/lib.jar"})
                        else:
                            records[0]["evidence"]["occurrences"].append({"location": "third_party/lib.jar"})
                    else:
                        outer = "dist/legacy.war" if scenario != "standalone" else "third_party/lib.jar"
                        path = outer + "/WEB-INF/lib/lib.jar" if scenario != "standalone" else outer
                        if syft:
                            extra["locations"] = [{"path": "/" + path, "accessPath": "/" + outer}]
                        else:
                            extra["evidence"] = {"occurrences": [{"location": path}]}
                        if scenario == "unindexed":
                            extra.update(name="unindexed", purl="")
                        records.append(extra)
                    result = self.scan(kind, report_doc=doc, scope="all")
                    for secret in ("private.example", "path-secret", "password", "repository_url"):
                        self.assertNotIn(secret, json.dumps(result))
                    rows = self.rows(result)
                    for name in ("lib", "helpers"):
                        self.assertEqual(rows[("a/pom.xml", name)]["state"], "supported_match")
                    for key in (("b/pom.xml", "lib"), ("a/pom.xml", "testlib")):
                        self.assertEqual(rows[key]["state"], "missing_from_report", rows[key])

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


class UnitRoutesExample(CandidateExample):
    def test_explicit_descriptor_routes_units(self):
        descriptor = REPO / "docs/examples/unit-route-descriptor-v1.json"
        root = self.base / "source"
        files = {
            "web/package.json": '{"name":"web","workspaces":["packages/*"]}',
            "web/packages/a/package.json": '{"name":"a","version":"1.0.0"}',
            "web/packages/b/package.json": '{"name":"b","version":"1.0.0"}',
            "dotnet/App.csproj": '<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework></PropertyGroup></Project>',
            "dotnet/Lib.csproj": "<Project/>",
            "dotnet/Directory.Packages.props": "<Project/>",
            "ambiguous/package.json": '{"workspaces":["child"]}',
            "ambiguous/child/package.json": '{"name":"child"}',
            "ambiguous/child/package-lock.json": '{"lockfileVersion":3,"packages":{}}',
            "java/pom.xml": '<project><modelVersion>4.0.0</modelVersion><groupId>example</groupId><artifactId>java</artifactId><version>1</version></project>',
            # A descriptor inside the inspected tree must never be loaded implicitly.
            "unit-route-descriptor-v1.json": descriptor.read_text(),
        }
        for name, content in files.items():
            path = root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content, encoding="utf-8")
        self.commit_fixture(root)
        raw = run(self.binary, "map", "--source", "git", "--resolution-units", "--json", root).encode()
        saved = self.base / "map.json"
        saved.write_bytes(raw)
        doc = json.loads(raw)
        units = {u["id"]: u for u in doc["resolution_units"]["units"]}
        self.assertEqual(set(units), {
            "npm:web/package.json", "npm:ambiguous/package.json", "nuget:dotnet/App.csproj",
            "nuget:dotnet/Lib.csproj", "maven:java/pom.xml",
        })
        self.assertEqual(set(units["npm:web/package.json"]["members"]),
                         {"web/package.json", "web/packages/a/package.json", "web/packages/b/package.json"})
        for name in ("App", "Lib"):
            files = units[f"nuget:dotnet/{name}.csproj"]["inputs"]
            self.assertIn("dotnet/Directory.Packages.props", {f["path"] for f in files})

        # The original tree and any installed analyzers are unavailable.
        root.rename(self.base / "removed-source")
        builtins = json.loads(run(self.binary, "map", "route", "--json", saved))
        self.assertIsInstance(builtins, list)
        self.assertNotIn("example-dependency-analyzer", json.dumps(builtins))

        def route(*extra, descriptor_path=descriptor):
            return json.loads(run(self.binary, "map", "route", "--descriptor", descriptor_path,
                                  *extra, "--json", saved, env={**os.environ, "PATH": ""}))

        result = route()
        self.assertEqual(result, route())
        self.assertEqual(result["report_sha256"], hashlib.sha256(raw).hexdigest())
        self.assertEqual(result["descriptor_sha256"], hashlib.sha256(descriptor.read_bytes()).hexdigest())
        proposals = {p["unit_id"]: p for p in result["proposals"]}
        self.assertEqual(len(result["proposals"]), len(units))
        self.assertEqual(set(proposals), set(units))
        for unit_id, p in proposals.items():
            self.assertEqual(p["report_sha256"], result["report_sha256"])
            self.assertEqual(p["descriptor_sha256"], result["descriptor_sha256"])
            self.assertEqual(p.get("input_digest"), units[unit_id]["fingerprint"].get("digest"))
            self.assertEqual(p["argv"], ["example-analyzer", "--source={source}",
                                         "--unit={unit_root}", "--output={report}"])
            self.assertFalse(p["executable"])
            self.assertEqual(p["observed_coverage"], "unknown")
        self.assertEqual(proposals["maven:java/pom.xml"]["state"], "not_applicable")
        ambiguous = proposals["npm:ambiguous/package.json"]
        self.assertEqual(ambiguous["state"], "blocked")
        self.assertIn("prerequisite_unmet", ambiguous["reasons"])
        self.assertIn("input_fingerprint_incomplete_or_unsupported", ambiguous["reasons"])
        self.assertTrue(any(item["status"] == "partial" and item["reason"] == "evidence_incomplete"
                            for item in ambiguous["prerequisites"]))
        self.assertNotIn("input_digest", ambiguous)
        for unit_id in ("npm:web/package.json", "nuget:dotnet/App.csproj", "nuget:dotnet/Lib.csproj"):
            self.assertEqual(proposals[unit_id]["state"], "proposed")
        unit_id = "npm:web/package.json"
        digest = proposals[unit_id]["input_digest"]
        matching = {p["unit_id"]: p for p in route("--expect-unit-input", f"{unit_id}={digest}")["proposals"]}
        self.assertEqual(matching[unit_id]["state"], "proposed")
        stale = {p["unit_id"]: p for p in route("--expect-unit-input", f"{unit_id}={'0' * 64}")["proposals"]}
        self.assertEqual(stale[unit_id]["state"], "blocked")
        self.assertIn("expected_input_digest_mismatch", stale[unit_id]["reasons"])

        # Availability cannot be inferred from a saved map or the caller's PATH.
        custom = json.loads(descriptor.read_bytes())
        custom["descriptors"][0]["prerequisites"] = ["tool_available"]
        availability = self.base / "availability.json"
        availability.write_text(json.dumps(custom), encoding="utf-8")
        unavailable = {p["unit_id"]: p for p in route(descriptor_path=availability)["proposals"]}[unit_id]
        self.assertEqual(unavailable["state"], "unknown")
        self.assertIn("prerequisite_not_established", unavailable["reasons"])
        self.assertFalse(unavailable["executable"])

        # A saved map with an unsupported adapter version must remain unknown.
        units[unit_id]["adapter_version"] = "999.0.0"
        saved.write_text(json.dumps(doc), encoding="utf-8")
        unsupported = {p["unit_id"]: p for p in route()["proposals"]}[unit_id]
        self.assertEqual(unsupported["state"], "unknown")
        self.assertIn("unsupported_resolution_version", unsupported["reasons"])


if __name__ == "__main__":
    unittest.main()
