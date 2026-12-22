import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).with_name('resource_kernel_probe.py')

class ProbeDryRunTest(unittest.TestCase):
    def test_identity_and_dry_run_without_docker(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            def git(*args):
                return subprocess.check_output(['git', '-C', str(root), *args], text=True).strip()
            git('init', '-q')
            (root / 'README').write_text('fixture\n')
            git('add', 'README')
            git('-c', 'user.name=test', '-c', 'user.email=test@invalid', 'commit', '-qm', 'fixture')
            commit = git('rev-parse', 'HEAD')
            tree = git('rev-parse', 'HEAD^{tree}')
            env = os.environ.copy()
            env['GIT_DIR'] = '/invalid/path'
            result = subprocess.run([sys.executable, str(SCRIPT), '--binary', sys.executable,
                                     '--checkout', str(root), '--image', 'local:test',
                                     '--expected-commit', commit, '--output', str(root / 'out.json'),
                                     '--dry-run'], capture_output=True, text=True, env=env, check=True)
            doc = json.loads(result.stdout)
            self.assertEqual(doc['tree'], tree)
            self.assertEqual(set(doc['commands']), {'balanced', 'low-memory'})
            self.assertFalse((root / 'out.json').exists())
            self.assertTrue(all('--network=none' in cmd for cmd in doc['commands'].values()))
            bad = subprocess.run([sys.executable, str(SCRIPT), '--binary', sys.executable,
                                  '--checkout', str(root), '--image', 'local:test',
                                  '--expected-commit', '0'*40, '--output', str(root / 'out.json'),
                                  '--dry-run'], capture_output=True, text=True, env=env)
            self.assertNotEqual(bad.returncode, 0)
            self.assertIn('HEAD mismatch', bad.stderr)

class ProbeChildTest(unittest.TestCase):
    def test_simulated_cgroup_receipt(self):
        from scripts import resource_kernel_child as child
        with tempfile.TemporaryDirectory() as tmp:
            old = child.CGROUP
            child.CGROUP = Path(tmp)
            try:
                for name, value in {'memory.max': '536870912', 'memory.peak': '123',
                                    'memory.events': 'oom 0\noom_kill 0\n', 'cpu.max': '100000 100000'}.items():
                    (child.CGROUP / name).write_text(value)
                command = [sys.executable, '-c', 'import json; print(json.dumps({"kind":"map","status":"partial","source":{"tree":"abc"}}))']
                result = child.run_probe(command, 5)
                self.assertTrue(result['valid_map'])
                self.assertEqual(result['source_tree'], 'abc')
                self.assertEqual(result['cgroup_after']['memory.peak'], '123')
            finally:
                child.CGROUP = old

if __name__ == '__main__':
    unittest.main()
