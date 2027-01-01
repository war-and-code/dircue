#!/usr/bin/env python3
"""Tests for each rule that decides when a cached SBOM can be used. They run no program.

  python3 -m unittest discover -s docs/examples/sbom-pipeline -v
"""
from __future__ import annotations

import copy
import json
from pathlib import Path
import shutil
import sys
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE)]

import sbom_slices as S  # noqa: E402
from example_fixtures import cdx_bytes, resolved_bom, result  # noqa: E402

UNIT = {
    "id": "maven:api/pom.xml", "ecosystem": "maven", "root": "api", "adapter_version": "1", "reason_codes": [],
    "coverage": {"local_membership": "complete", "local_inputs": "complete"},
    "fingerprint": {"status": "complete", "algorithm": "sha256", "digest": "d" * 64, "rule_set": "r"},
}
KEY = {
    "tool": "syft", "tool_digest": "a" * 64, "normalized_argv": ("syft", "{source}"), "osv_setup": "", "scope": "runtime", "framework": "",
    "runtime": "", "context_sha256": "", "member_contexts": (), "extra_input_digests": (("unit_git_tree", "b" * 40),), "freshness_bucket": "w1",
    "content_keyed_static": True,
}


class CacheKeyTest(unittest.TestCase):
    def key(self, unit: dict = UNIT, selection: dict | None = None, **changes) -> str | None:
        return S.unit_cache_key({"selection": selection or {}}, unit, **{**KEY, **changes})

    def test_every_input_changes_the_key(self) -> None:
        changes = [
            {"tool": "cdxgen"}, {"tool_digest": "c" * 64}, {"normalized_argv": ("syft", "-v")}, {"osv_setup": "B"}, {"scope": "test"},
            {"framework": "net10.0"}, {"runtime": "linux-x64"}, {"context_sha256": "e" * 64}, {"member_contexts": (("a", "b"),)},
            {"extra_input_digests": (("unit_git_tree", "c" * 40),)}, {"freshness_bucket": "w2"}, {"materialization_mode": "other"},
        ]
        keys = [self.key(), *(self.key(**c) for c in changes)]
        for field, value in (("digest", "f" * 64), ("rule_set", "r2")):
            unit = copy.deepcopy(UNIT)
            unit["fingerprint"][field] = value
            keys.append(self.key(unit))
        self.assertNotIn(None, keys)
        self.assertEqual(len(set(keys)), len(keys))
        self.assertEqual(self.key(), self.key())

    def test_partial_evidence_has_no_key(self) -> None:
        for path, value in (
            (("fingerprint", "status"), "partial"), (("fingerprint", "digest"), ""), (("coverage", "local_membership"), "partial"),
            (("coverage", "local_inputs"), "partial"), (("reason_codes",), ["git_subtree_ancestor_inputs_uninspected"]),
        ):
            with self.subTest(path):
                unit = copy.deepcopy(UNIT)
                target = unit
                for name in path[:-1]:
                    target = target[name]
                target[path[-1]] = value
                self.assertIsNone(self.key(unit))
        self.assertIsNone(self.key(selection={"ancestor_inputs_uninspected": True}))
        self.assertIsNone(self.key(extra_input_digests=(("unit_git_tree", "unverified:x"),)))
        self.assertIsNone(self.key(tool_digest=""))


class CacheLookupTest(unittest.TestCase):
    def setUp(self) -> None:
        self.dir = Path(tempfile.mkdtemp(prefix="sbom-cache-"))
        self.addCleanup(shutil.rmtree, self.dir, ignore_errors=True)
        self.cache = S.FingerprintCache(self.dir)
        self.subject = S.Subject(UNIT["id"], members=("api/pom.xml",))
        doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        raw = cdx_bytes(doc)
        made = result("maven-tool", doc, has_resolved_graph=True, tool_digest="a" * 64)
        checked, errors = S.validate_report(raw, expected_paths=["api/pom.xml"])
        self.assertIsNotNone(checked, errors)
        piece = S.make_slice(self.subject, checked, made, report_sha256=S.sha256_bytes(raw), expected_paths=["api/pom.xml"], provenance={
            "origin_snapshot_sha256": "b" * 64, "exit_code": 0, "extra_input_digests": [], "normalized_argv": ["run"], "tool_digest": "a" * 64, "materialization_mode": "raw",
        })
        self.assertTrue(self.cache.store("k", piece, raw_report_bytes=raw, tool_digest="a" * 64, normalized_argv=["run"], freshness_bucket="w1"))

    def look(self, subject: S.Subject | None = None, **changes) -> str:
        """The reason for a miss, or an empty string for a hit."""
        expected = {
            "expected_paths": ["api/pom.xml"], "expected_tool": "maven-tool", "expected_tool_version": "1.0.0", "expected_tool_digest": "a" * 64,
            "expected_argv": ["run"], "expected_osv_setup": "", "expected_freshness_bucket": "w1", "expected_extra_input_digests": [],
            "expected_materialization_mode": "raw", "expected_resolved": True,
        }
        hit = self.cache.lookup("k", subject or self.subject, **{**expected, **changes})
        self.assertEqual(hit is None, bool(self.cache.last_miss_reason))
        return self.cache.last_miss_reason

    def test_a_different_expectation_is_a_miss(self) -> None:
        self.assertEqual(self.look(), "")
        for changes, reason in (
            ({"expected_tool": "other"}, "tool_mismatch"), ({"expected_tool_version": "2"}, "tool_version_mismatch"),
            ({"expected_tool_digest": "c" * 64}, "tool_digest_mismatch"), ({"expected_argv": []}, "argv_mismatch"),
            ({"expected_osv_setup": "B"}, "osv_setup_mismatch"), ({"expected_freshness_bucket": "w2"}, "freshness_bucket_mismatch"),
            ({"expected_extra_input_digests": [("a", "b")]}, "extra_input_digests_mismatch"), ({"expected_materialization_mode": "x"}, "materialization_mode_mismatch"),
            ({"expected_resolved": False}, "caller_claims_resolved_mismatch"), ({"accepted_exit_codes": (3,)}, "unaccepted_exit_code"),
            ({"expected_roots": {("maven", "org.example", "other")}}, "wrong_root_identity"),
        ):
            with self.subTest(reason):
                self.assertEqual(self.look(**changes), reason)
        for changes, reason in (
            ({"id": "maven:web/pom.xml"}, "subject_or_scope_mismatch"), ({"scope": "test"}, "subject_or_scope_mismatch"), ({"framework": "f"}, "framework_mismatch"),
            ({"runtime": "r"}, "runtime_mismatch"), ({"context_sha256": "e" * 64}, "context_mismatch"), ({"member_contexts": (("a", "b"),)}, "member_contexts_mismatch"),
        ):
            with self.subTest(reason, **changes):
                self.assertEqual(self.look(S.Subject(**{"id": UNIT["id"], "members": ("api/pom.xml",), **changes})), reason)

    def test_a_changed_file_is_a_miss(self) -> None:
        for name, reason in (("k.cdx.json", "normalized_digest_mismatch"), ("k.raw.json", "raw_original_digest_mismatch")):
            with self.subTest(name):
                path = self.dir / name
                before = path.read_bytes()
                path.write_bytes(before + b" ")
                self.assertEqual(self.look(), reason)
                path.write_bytes(before)
        self.assertEqual(self.look(), "")

    def test_a_cached_secret_is_a_miss(self) -> None:
        """The checksum sits beside the document, so a writer can make both agree."""
        path, meta_path = self.dir / "k.cdx.json", self.dir / "k.meta.json"
        doc = json.loads(path.read_text(encoding="utf-8"))
        doc["components"][0]["description"] = "https://user:example@host.invalid/a"
        path.write_bytes(S.json_bytes(doc))
        meta = json.loads(meta_path.read_text(encoding="utf-8"))
        meta["sha256"] = S.sha256_bytes(path.read_bytes())
        meta_path.write_bytes(S.json_bytes(meta))
        self.assertEqual(self.look(), "cached_document_contains_sensitive_text")


if __name__ == "__main__":
    unittest.main()
