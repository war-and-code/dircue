import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import release_evidence as evidence
import draft_release as draft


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
        manifest = ROOT / "tests/bench/scenarios.json"
        output = {
            "exit_code": 0,
            "stdout_bytes": 1,
            "stdout_sha256": "a" * 64,
            "stderr_bytes": 0,
            "stderr_sha256": evidence.hash_bytes(b""),
        }
        timing = {
            "runs": 3,
            "median_seconds": 2,
            "samples": [dict(output, iteration=i, seconds=i + 1) for i in range(3)],
        }
        self.write(
            "benchmark.json",
            {
                "status": "complete",
                "passed": True,
                "manifest_sha256": evidence.hash_file(manifest),
                "binaries": {
                    "candidate": {"sha256": core},
                    "baseline": {"sha256": "a" * 64},
                },
                "methodology": {"runs": 3, "warmup": 1},
                "scenarios": [
                    {
                        "name": s["name"],
                        "timing": {"baseline": timing, "candidate": timing},
                        "outputs": {"baseline": output, "candidate": output},
                    }
                    for s in json.loads(manifest.read_bytes())["scenarios"]
                ],
            },
        )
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
                        {"name": "fixture", "type": "library", "bom-ref": "lib"}
                    ],
                },
            )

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
        ]:
            path = self.evidence / name
            original = path.read_bytes()
            self.write(name, dict(json.loads(original), **fields))
            with self.assertRaises(ValueError):
                evidence.finalize(self.assets, self.evidence, self.version, self.commit)
            path.write_bytes(original)

    def test_timings_must_match_preflight_and_manifest(self):
        original = (self.evidence / "benchmark.json").read_bytes()
        for mutate in (
            lambda d: d["scenarios"].pop(),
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
