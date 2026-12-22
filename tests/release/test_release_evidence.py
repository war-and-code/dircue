import json
from pathlib import Path
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'scripts'))
import release_evidence as evidence
import draft_release as draft

class ReleaseEvidenceTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.assets, self.evidence = self.root / 'assets', self.root / 'evidence'
        self.assets.mkdir(); self.evidence.mkdir()
        self.version, self.commit = '1.2.3', 'a' * 40
        self.archive = b'archive'; self.name = 'core.tar.gz'
        (self.assets / self.name).write_bytes(self.archive)
        receipt = {'version':self.version, 'commit':self.commit, 'draft_only':True,
                   'platforms':[{'platform':'linux-amd64','core_sha256':'b'*64,'worker_sha256':'c'*64}],
                   'assets':{self.name:evidence.hash_bytes(self.archive)}}
        (self.assets / 'release-candidate.json').write_text(json.dumps(receipt))
        self.sums()
        self.write('reproducibility.json', {'status':'match','version':self.version,'commit':self.commit,'archive':self.name,'sha256':evidence.hash_bytes(self.archive)})
        self.write('inputs.json', {'core_sha256':'b'*64,'worker_sha256':'c'*64,'worker_lock_sha256':'d'*64})
        self.write('benchmark.json', {'status':'complete','passed':True,'manifest_sha256':evidence.hash_file(ROOT/'tests/bench/scenarios.json'),'binaries':{'candidate':{'sha256':'b'*64}}})
        for name in evidence.NAMES:
            self.write(name, {'spdxVersion':'SPDX-2.3','packages':[{'name':'fixture'}]} if name.endswith('.spdx.json') else {'bomFormat':'CycloneDX','components':[{'name':'fixture'}]})
    def write(self,name,obj):
        (self.evidence/name).write_text(json.dumps(obj))
    def sums(self):
        sums = {p.name:evidence.hash_file(p) for p in self.assets.iterdir() if p.name != 'SHA256SUMS'}
        (self.assets/'SHA256SUMS').write_text(''.join(f'{h}  {n}\n' for n,h in sorted(sums.items())))
    def test_finalization_includes_and_checksums_evidence(self):
        evidence.finalize(self.assets,self.evidence,self.version,self.commit)
        sums=draft.checksums((self.assets/'SHA256SUMS').read_bytes())
        self.assertIn('release-quality.json',sums)
        self.assertEqual(set(sums),{p.name for p in self.assets.iterdir()}-{'SHA256SUMS'})
        self.assertTrue(all(evidence.hash_file(self.assets/name)==h for name,h in sums.items()))
    def test_missing_bad_or_mismatched_evidence_fails(self):
        (self.evidence/'core.spdx.json').unlink()
        with self.assertRaises((ValueError,OSError)): evidence.finalize(self.assets,self.evidence,self.version,self.commit)
        self.write('core.spdx.json',{'spdxVersion':'SPDX-2.3','packages':[]})
        with self.assertRaises(ValueError): evidence.finalize(self.assets,self.evidence,self.version,self.commit)
        self.write('core.spdx.json',{'spdxVersion':'SPDX-2.3','packages':[{'name':'x'}]})
        self.write('reproducibility.json',{'status':'match','version':self.version,'commit':self.commit,'archive':self.name,'sha256':'0'*64})
        with self.assertRaises(ValueError): evidence.finalize(self.assets,self.evidence,self.version,self.commit)
    def test_archive_comparison_rejects_difference(self):
        a,b=self.root/'a',self.root/'b'; a.mkdir(); b.mkdir(); (a/'x').write_bytes(b'one'); (b/'x').write_bytes(b'two')
        def info(folder,*_):
            return ({'name':'x','sha256':evidence.hash_file(folder/'x')},{})
        with mock.patch.object(evidence,'core_info',side_effect=info):
            with self.assertRaisesRegex(ValueError,'differs'): evidence.compare(a,b,self.version,self.commit)
            (b/'x').write_bytes(b'one')
            self.assertEqual('match',evidence.compare(a,b,self.version,self.commit)['status'])
