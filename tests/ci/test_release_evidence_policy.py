from pathlib import Path
import unittest

ROOT=Path(__file__).resolve().parents[2]
class ReleaseEvidencePolicyTests(unittest.TestCase):
    def test_release_evidence_precedes_signing_and_upload(self):
        text=(ROOT/'.github/workflows/release-candidate.yml').read_text()
        self.assertIn('needs: [validate, native, independent-rebuild]',text)
        self.assertIn('runs-on: macos-15',text)
        self.assertIn('--target linux/amd64',text)
        self.assertIn('release_evidence.py compare',text)
        self.assertIn('anchore/syft@sha256:500e2d872ac019436926e8322b4fc1f39441d94d21f6f4046c6ff29b30e8cb02',text)
        self.assertIn('docker run --rm --network none',text)
        self.assertIn('tests/bench/run.py',text)
        order=[text.index(x) for x in ('release_evidence.py finalize','Attest release assets','Sign SHA256SUMS','Create new draft')]
        self.assertEqual(order,sorted(order))
    def test_coverage_arm_and_manual_oracle(self):
        ci=(ROOT/'.github/workflows/ci.yml').read_text(); worker=(ROOT/'.github/workflows/structural-worker.yml').read_text(); npm=(ROOT/'.github/workflows/npm-oracle.yml').read_text()
        self.assertIn('scripts/check_coverage_floor.py',ci); self.assertIn('runs-on: ubuntu-24.04-arm',ci); self.assertIn('go test ./...',ci)
        self.assertIn('cargo-clippy clippy --locked',worker); self.assertIn('-- -D warnings',worker)
        self.assertIn('workflow_dispatch:',npm); self.assertNotIn('pull_request:',npm); self.assertNotIn('push:',npm)
if __name__=='__main__': unittest.main()
