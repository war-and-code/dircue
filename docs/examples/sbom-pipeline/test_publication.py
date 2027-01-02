"""Publication checks on actual delivered files, independent of the redaction detector."""
from __future__ import annotations

import json

import sbom_slices as S
from example_fixtures import ExampleTest, pom, resolved_bom, result, validate_official_cyclonedx


class PublicationTest(ExampleTest):
    def test_nested_metadata_and_quoted_credentials_stay_private(self) -> None:
        self.commit({"api/pom.xml": pom("api", [("lib", "1.0.0")])})
        doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        private = [{"name": "strange", "value": "CANARY1"}]
        doc["components"][0].update(
            properties=[
                {"name": "cdx:note", "value": json.dumps({"password": 'foo"CANARY2'})},
                {"name": "cdx:note", "value": json.dumps({"password": ["CANARY3", "CANARY4"]})},
                {"name": "cdx:note", "value": 'token="foo\\"CANARY5"'},
                {"name": "cdx:note", "value": "portable"},
            ],
            licenses=[{"license": {"id": "MIT", "properties": private}}],
            pedigree={"ancestors": [{
                "type": "library", "name": "older", "properties": private,
                "evidence": {"occurrences": [{"location": "../CANARY6"}]},
            }]},
        )
        doc["services"] = [{"name": "outer", "bom-ref": "outer", "services": [
            {"name": "inner", "bom-ref": "inner", "properties": private},
        ]}]
        doc["dependencies"].extend([{"ref": "outer", "dependsOn": ["inner"]}, {"ref": "inner", "dependsOn": []}])
        res = self.pipeline(lambda tool, *_: result(tool, doc, has_resolved_graph=True))
        out = self.dir / "out"
        report = res["handoff"]["reports"][0]
        self.assertIn(b"CANARY", (out / report["original_report_path"]).read_bytes())
        for name in (report["path"], "merged.cdx.json", "bundle.json"):
            raw = (out / name).read_bytes()
            self.assertNotIn(b"CANARY", raw, name)
            if name != "bundle.json":
                self.assertIn(b"portable", raw)
                self.assertIn(b"historical_locations_withheld", raw)
                self.assertIn(b"non_allowlisted_property_withheld", raw)
                self.assertEqual(validate_official_cyclonedx(json.loads(raw)), [])

    def test_non_package_url_cannot_publish_userinfo(self) -> None:
        self.commit({"api/pom.xml": pom("api", [("lib", "1.0.0")])})
        doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        doc["components"][0]["purl"] = "https://a:CANARY@foo.example/org"
        res = self.pipeline(lambda tool, *_: result(tool, doc, has_resolved_graph=True))
        for name in (res["handoff"]["reports"][0]["path"], "merged.cdx.json"):
            raw = (self.dir / "out" / name).read_bytes()
            self.assertNotIn(b"CANARY", raw)
            self.assertIn(b"sensitive_purl_withheld", raw)

    def test_flat_references_and_encoded_qualifiers_are_portable(self) -> None:
        def deliver(run: str) -> bytes:
            doc = {
                "bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1,
                "components": [{
                    "type": "library", "name": "lib", "bom-ref": "11111111-4444-4333-8444-555555555555",
                    "purl": f"pkg:maven/org.example/lib@1.0.0?type=jar&repository_url=%2Ftmp%2Fmount-{run}%2Frepo",
                    "evidence": {"occurrences": [{"location": "/pom.xml", "bom-ref": f"{run}1111111-2222-4333-8444-555555555555"}]},
                    "components": [{"type": "library", "name": "inner", "bom-ref": f"{run}2222222-3333-4444-8555-666666666666"}],
                }],
            }
            piece = S.make_slice(S.Subject("maven:pom.xml"), doc, S.GeneratorResult("osv-scanner", "2.8.1", 0, scan_root=""))
            delivered = S.subject_document(piece)
            self.assertEqual(S.document_problems(delivered), [])
            self.assertEqual(delivered["components"][0]["purl"], "pkg:maven/org.example/lib@1.0.0?type=jar")
            return S.json_bytes(delivered)

        self.assertEqual(deliver("1"), deliver("2"))

    def test_unsafe_combined_metadata_is_refused_before_writing(self) -> None:
        self.commit({"api/pom.xml": pom("api", [("lib", "1.0.0")])})
        doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        with self.assertRaisesRegex(ValueError, "combined SBOM"):
            self.pipeline(lambda tool, *_: result(tool, doc, has_resolved_graph=True), name="token=CANARY")
        self.assertFalse((self.dir / "out" / "merged.cdx.json").exists())

    def test_unpaired_surrogates_are_refused_before_writing(self) -> None:
        doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        for name in ("description", "name"):
            bad = {**doc, "components": [{**doc["components"][0], name: "\ud800"}]}
            self.assertEqual(S.validate_report(json.dumps(bad).encode()), (None, ["malformed_document"]))
        doc["components"][0]["description"] = "valid \U0001f600"
        self.assertEqual(S.validate_report(json.dumps(doc).encode())[1], [])
