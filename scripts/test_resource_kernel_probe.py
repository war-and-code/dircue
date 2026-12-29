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

class ProbeAcceptanceTest(unittest.TestCase):
    def test_oom_counter_validation(self):
        from scripts import resource_kernel_probe as probe
        def record(before, after):
            return {'valid_map': True, 'source_tree': 'abc', 'peak_rss_bytes': 100, 'page_size_bytes': 4096,
                    'cgroup_before': {'memory.max': '8192', 'memory.events': before},
                    'cgroup_after': {'memory.max': '8192', 'memory.events': after}}
        valid = 'low 0\noom 1\noom_kill 0\n'
        self.assertTrue(probe.accepted_probe(record(valid, valid), 'abc', 8192))
        group = valid + 'oom_group_kill 2\n'
        self.assertTrue(probe.accepted_probe(record(group, group), 'abc', 8192))
        bad_pairs = [('', valid), (valid, ''), ('oom 0\n', valid),
                     (valid, 'oom_kill 0\n'), ('oom nope\noom_kill 0\n', valid),
                     (valid, 'oom 0\noom_kill -1\n'),
                     ('oom 0\noom 0\noom_kill 0\n', valid),
                     (valid, 'oom 1\noom_kill 1\n'),
                     (valid, 'oom 0\noom_kill 0\n'),
                     (group, valid), (valid, group),
                     (group, valid + 'oom_group_kill 3\n')]
        for before, after in bad_pairs:
            with self.subTest(before=before, after=after):
                self.assertFalse(probe.accepted_probe(record(before, after), 'abc', 8192))

    def test_page_alignment_and_invalid_readbacks(self):
        from scripts import resource_kernel_probe as probe
        events = 'oom 0\noom_kill 0\n'
        for page in (4096, 65536):
            requested = 500000000
            effective = str(requested - requested % page)
            record = {'valid_map': True, 'source_tree': 'abc', 'peak_rss_bytes': 1,
                      'page_size_bytes': page,
                      'cgroup_before': {'memory.max': effective, 'memory.events': events},
                      'cgroup_after': {'memory.max': effective, 'memory.events': events}}
            self.assertTrue(probe.accepted_probe(record, 'abc', requested))
            for bad in ('max', '0', str(requested), str(int(effective) - page), ' ' + effective, None):
                record['cgroup_after']['memory.max'] = bad
                self.assertFalse(probe.accepted_probe(record, 'abc', requested))
            record['cgroup_after']['memory.max'] = effective
            for bad in (0, -1, True, '4096', None, requested + 1):
                record['page_size_bytes'] = bad
                self.assertFalse(probe.accepted_probe(record, 'abc', requested))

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
