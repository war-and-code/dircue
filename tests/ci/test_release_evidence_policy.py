import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


class ReleaseEvidencePolicyTests(unittest.TestCase):
    def test_release_evidence_precedes_signing_and_upload(self):
        text = (ROOT / ".github/workflows/release-candidate.yml").read_text()
        self.assertIn("needs: [validate, native, independent-rebuild]", text)
        self.assertIn("runs-on: macos-15", text)
        self.assertIn("--target linux/amd64", text)
        self.assertIn("release_evidence.py compare", text)
        self.assertIn(
            "anchore/syft@sha256:500e2d872ac019436926e8322b4fc1f39441d94d21f6f4046c6ff29b30e8cb02",
            text,
        )
        self.assertIn("docker run --rm --network none", text)
        self.assertIn("for format in spdx-json@2.3 cyclonedx-json@1.7", text)
        self.assertIn('-o "$format"', text)
        self.assertIn("tests/bench/run.py", text)
        self.assertIn('--source-digest "$RELEASE_COMMIT"', text)
        order = [
            text.index(x)
            for x in (
                "release_evidence.py finalize",
                "Attest release assets",
                "Sign SHA256SUMS",
                "Create new draft",
            )
        ]
        self.assertEqual(order, sorted(order))

    def test_coverage_arm_and_manual_oracle(self):
        ci = (ROOT / ".github/workflows/ci.yml").read_text()
        worker = (ROOT / ".github/workflows/structural-worker.yml").read_text()
        npm = (ROOT / ".github/workflows/npm-oracle.yml").read_text()
        self.assertIn("scripts/check_coverage_floor.py", ci)
        arm = ci.split("  linux-arm64-tests:", 1)[1].split(
            "\n  linguist-conformance:", 1
        )[0]
        self.assertIn("runs-on: ubuntu-24.04-arm", arm)
        self.assertIn("go test ./...", arm)
        self.assertIn("rustup run 1.94.0 rustc --print sysroot", worker)
        self.assertIn("cargo clippy --locked --all-targets", worker)
        self.assertIn("-- -D warnings", worker)
        self.assertIn("workflow_dispatch:", npm)
        self.assertNotIn("pull_request:", npm)
        self.assertNotIn("push:", npm)

    def test_structural_cache_hashes_both_go_inputs(self):
        for name in ("structural-prototype", "structural-worker"):
            workflow = (ROOT / f".github/workflows/{name}.yml").read_text()
            with self.subTest(name=name):
                self.assertIn(
                    "cache-dependency-path: |\n            go.sum\n            prototypes/structural/driver/go.mod",
                    workflow,
                )

    def test_optimized_oracle_rejects_changed_source_before_execution(self):
        probe = """
import io
import runpy
import sys
from unittest.mock import patch
sys.argv = [sys.argv[1], "--output", sys.argv[2]]
with patch("urllib.request.urlopen", return_value=io.BytesIO(b"wrong source")), patch("subprocess.check_output") as execute:
    try:
        runpy.run_path(sys.argv[0], run_name="__main__")
    except ValueError as error:
        if str(error) != "upstream oracle source differs":
            raise
    else:
        raise RuntimeError("accepted changed oracle")
    execute.assert_not_called()
"""
        with tempfile.TemporaryDirectory() as tmp:
            subprocess.run(
                [
                    sys.executable,
                    "-O",
                    "-c",
                    probe,
                    str(ROOT / "tests/registries/npm_conformance.py"),
                    str(Path(tmp) / "receipt.json"),
                ],
                check=True,
            )


if __name__ == "__main__":
    unittest.main()
