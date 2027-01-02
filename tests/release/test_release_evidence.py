import contextlib
import io
import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import draft_release as draft
import release_evidence as evidence


class ReleaseEvidenceTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.assets, self.evidence = self.root / "assets", self.root / "evidence"
        self.assets.mkdir()
        self.evidence.mkdir()
        self.version, self.commit = "1.2.3", "a" * 40
        self.archive = b"archive"
        self.name = f"dircue_{self.version}_linux_amd64.tar.gz"
        worker_name = f"dircue-structural-worker_{self.version}_linux-amd64.tar.gz"
        (self.assets / self.name).write_bytes(self.archive)
        (self.assets / worker_name).write_bytes(b"worker archive")
        core = evidence.hash_bytes(b"core")
        worker = evidence.hash_bytes(b"worker")
        self.enterContext(
            mock.patch.object(
                draft,
                "verify_worker",
                return_value=(
                    {"binary_sha256": worker},
                    {"source/Cargo.lock": b"lock"},
                ),
            )
        )
        self.enterContext(
            mock.patch.object(
                evidence.wheels, "archive_payload", return_value={"dircue": b"core"}
            )
        )
        receipt = {
            "version": self.version,
            "commit": self.commit,
            "draft_only": True,
            "platforms": [
                {
                    "platform": "linux-amd64",
                    "core_sha256": core,
                    "worker_sha256": worker,
                }
            ],
            "assets": {p.name: evidence.hash_file(p) for p in self.assets.iterdir()},
        }
        (self.assets / "release-candidate.json").write_text(json.dumps(receipt))
        self.sums()
        self.write(
            "reproducibility.json",
            {
                "schema_version": "1.0.0",
                "scope": evidence.REBUILD_SCOPE,
                "status": "match",
                "version": self.version,
                "commit": self.commit,
                "archive": self.name,
                "sha256": evidence.hash_bytes(self.archive),
            },
        )
        self.write(
            "inputs.json",
            {
                "core_sha256": core,
                "worker_sha256": worker,
                "worker_lock_sha256": evidence.hash_bytes(b"lock"),
            },
        )
        self.record_benchmark()
        for name in evidence.NAMES:
            component = name.split(".")[0]
            sha = core if component == "core" else worker
            subject = f"dircue-{component}-{sha}"
            self.write(
                name,
                {
                    "spdxVersion": "SPDX-2.3",
                    "name": subject,
                    "SPDXID": "SPDXRef-DOCUMENT",
                    "packages": [
                        {
                            "name": subject,
                            "SPDXID": "SPDXRef-Root",
                            "downloadLocation": "NOASSERTION",
                            "versionInfo": self.version,
                        },
                        {
                            "name": "fixture",
                            "SPDXID": "SPDXRef-dep",
                            "downloadLocation": "NOASSERTION",
                        },
                    ],
                    "relationships": [
                        {
                            "spdxElementId": "SPDXRef-DOCUMENT",
                            "relationshipType": "DESCRIBES",
                            "relatedSpdxElement": "SPDXRef-Root",
                        }
                    ],
                }
                if name.endswith(".spdx.json")
                else {
                    "bomFormat": "CycloneDX",
                    "specVersion": "1.7",
                    "version": 1,
                    "metadata": {
                        "component": {"name": subject, "version": self.version}
                    },
                    "components": [
                        {
                            "name": "fixture",
                            "type": "library",
                            "bom-ref": "lib",
                            "purl": "pkg:golang/example.org/fixture@v1.0.0"
                            if component == "core"
                            else "pkg:cargo/fixture@1.0.0",
                        }
                    ],
                },
            )

    def record_benchmark(self):
        harness = evidence.benchmark_harness()
        baseline = self.root / "baseline"
        candidate = self.root / "candidate"
        for binary, payload in [(baseline, b"baseline"), (candidate, b"core")]:
            binary.write_bytes(payload)
            binary.chmod(0o755)

        def execute(binary, scenario, corpus):
            cwd = harness.resolve_cwd(scenario["_cwd_template"], corpus)
            args = [harness.expand(arg, corpus, cwd) for arg in scenario["args"]]
            return {
                "exit_code": 0,
                "stdout": b"result",
                "stderr": b"",
                "seconds": 2 if binary.name == baseline.name else 1,
                "command": [str(binary), *args],
                "cwd": str(cwd),
            }

        with contextlib.redirect_stdout(io.StringIO()):
            result = harness.main(
                [
                    "--manifest",
                    str(ROOT / "tests/bench/scenarios.json"),
                    "--corpus-root",
                    str(ROOT),
                    "--baseline",
                    str(baseline),
                    "--candidate",
                    str(candidate),
                    "--runs",
                    "3",
                    "--warmup",
                    "1",
                    "--output",
                    str(self.evidence / "benchmark.json"),
                ],
                execute=execute,
            )
        self.assertEqual(result, 0)

    def test_swapped_or_truncated_documents_rejected(self):
        for suffix in ("spdx.json", "cdx.json"):
            path = self.evidence / ("core." + suffix)
            original = path.read_bytes()
            for data in (
                (self.evidence / ("worker." + suffix)).read_bytes(),
                original[:-1],
            ):
                path.write_bytes(data)
                with self.assertRaises(ValueError):
                    evidence.finalize(
                        self.assets, self.evidence, self.version, self.commit
                    )
            path.write_bytes(original)

    def test_receipts_must_describe_verified_assets(self):
        for name, fields in [
            ("reproducibility.json", {"archive": None, "sha256": None}),
            ("inputs.json", {"worker_lock_sha256": "0" * 64}),
            ("core.spdx.json", {"relationships": []}),
            ("inputs.json", {"unexpected": "value"}),
            ("core.cdx.json", {"version": True}),
            ("reproducibility.json", {"scope": "other"}),
        ]:
            path = self.evidence / name
            original = path.read_bytes()
            self.write(name, dict(json.loads(original), **fields))
            with self.assertRaises(ValueError):
                evidence.finalize(self.assets, self.evidence, self.version, self.commit)
            path.write_bytes(original)

    def test_core_requires_go_dependency_evidence(self):
        doc = json.loads((self.evidence / "core.cdx.json").read_bytes())
        sha = json.loads((self.evidence / "inputs.json").read_bytes())["core_sha256"]
        for purl in (
            None,
            "pkg:golang/stdlib@1.26.12",
            "pkg:cargo/fixture@1.0.0",
            "pkg:golang/example.org/fixture",
        ):
            with self.subTest(purl=purl):
                doc["components"][0]["purl"] = purl
                with self.assertRaisesRegex(ValueError, "Go module dependency"):
                    evidence.validate_sbom(
                        "core.cdx.json", json.dumps(doc).encode(), self.version, sha
                    )

    def test_ambiguous_evidence_fails_before_attachment(self):
        path = self.evidence / "core.cdx.json"
        original = path.read_bytes()
        doc = json.loads(original)
        doc["components"] *= 2
        for invalid in (
            original.replace(b"{", b'{"version": 2,', 1),
            json.dumps(doc).encode(),
        ):
            path.write_bytes(invalid)
            with self.assertRaises(ValueError):
                evidence.finalize(self.assets, self.evidence, self.version, self.commit)
            self.assertFalse((self.assets / path.name).exists())

    def test_timings_must_match_preflight_and_manifest(self):
        original = (self.evidence / "benchmark.json").read_bytes()
        for mutate in (
            lambda d: d["scenarios"].pop(),
            lambda d: d["corpus_inputs_after"].clear(),
            lambda d: d["scenarios"][0]["inputs"].clear(),
            lambda d: d["scenarios"][0]["commands"]["candidate"]["argv"].pop(),
            lambda d: d["scenarios"][0]["timing"]["baseline"].update(p95_seconds=99),
            lambda d: d["scenarios"][0].update(paired_speedup_median=99),
            lambda d: d["scenarios"][0]["timing"]["baseline"]["samples"][0][
                "order"
            ].reverse(),
            lambda d: d["binaries"]["baseline"].update(d["binaries"]["candidate"]),
            lambda d: d["scenarios"][0]["timing"]["candidate"]["samples"].pop(),
            lambda d: d["scenarios"][0]["timing"]["baseline"].update(median_seconds=99),
            lambda d: d["scenarios"][0]["timing"]["candidate"]["samples"][1].update(
                seconds=float("inf")
            ),
            lambda d: d["scenarios"][0]["timing"]["candidate"]["samples"][2].update(
                stdout_sha256="f" * 64
            ),
        ):
            doc = json.loads(original)
            mutate(doc)
            self.write("benchmark.json", doc)
            with self.assertRaises(ValueError):
                evidence.finalize(self.assets, self.evidence, self.version, self.commit)

    def write(self, name, obj):
        (self.evidence / name).write_text(json.dumps(obj))

    def sums(self):
        sums = {
            p.name: evidence.hash_file(p)
            for p in self.assets.iterdir()
            if p.name != "SHA256SUMS"
        }
        (self.assets / "SHA256SUMS").write_text(
            "".join(f"{h}  {n}\n" for n, h in sorted(sums.items()))
        )

    def test_finalization_includes_and_checksums_evidence(self):
        evidence.finalize(self.assets, self.evidence, self.version, self.commit)
        sums = draft.checksums((self.assets / "SHA256SUMS").read_bytes())
        self.assertIn("release-quality.json", sums)
        quality = json.loads((self.assets / "release-quality.json").read_bytes())
        self.assertEqual(
            quality["benchmark_median_seconds"]["legacy-languages"],
            {"baseline": 2, "candidate": 1},
        )
        self.assertEqual(
            set(sums), {p.name for p in self.assets.iterdir()} - {"SHA256SUMS"}
        )
        self.assertTrue(
            all(evidence.hash_file(self.assets / name) == h for name, h in sums.items())
        )

    def test_missing_bad_or_mismatched_evidence_fails(self):
        (self.evidence / "core.spdx.json").unlink()
        with self.assertRaises((ValueError, OSError)):
            evidence.finalize(self.assets, self.evidence, self.version, self.commit)
        self.write("core.spdx.json", {"spdxVersion": "SPDX-2.3", "packages": []})
        with self.assertRaises(ValueError):
            evidence.finalize(self.assets, self.evidence, self.version, self.commit)
        self.write(
            "core.spdx.json", {"spdxVersion": "SPDX-2.3", "packages": [{"name": "x"}]}
        )
        self.write(
            "reproducibility.json",
            {
                "schema_version": "1.0.0",
                "scope": evidence.REBUILD_SCOPE,
                "status": "match",
                "version": self.version,
                "commit": self.commit,
                "archive": self.name,
                "sha256": "0" * 64,
            },
        )
        with self.assertRaises(ValueError):
            evidence.finalize(self.assets, self.evidence, self.version, self.commit)

    def test_archive_comparison_rejects_difference(self):
        a, b = self.root / "a", self.root / "b"
        a.mkdir()
        b.mkdir()
        (a / "x").write_bytes(b"one")
        (b / "x").write_bytes(b"two")

        def info(folder, *_):
            return ({"name": "x", "sha256": evidence.hash_file(folder / "x")}, {})

        with mock.patch.object(evidence, "core_info", side_effect=info):
            with self.assertRaisesRegex(ValueError, "differs"):
                evidence.compare(a, b, self.version, self.commit)
            (b / "x").write_bytes(b"one")
            self.assertEqual(
                "match", evidence.compare(a, b, self.version, self.commit)["status"]
            )
