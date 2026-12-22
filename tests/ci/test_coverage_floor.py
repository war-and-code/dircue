import importlib.util
from pathlib import Path
import unittest

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location('coverage_floor', ROOT / 'scripts/check_coverage_floor.py')
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)

class CoverageFloorTests(unittest.TestCase):
    def test_counts_first_party_statements_and_excludes_embedded_code(self):
        data = ('mode: set\n'
                'github.com/war-and-code/dircue/v2/internal/x/a.go:1.1,2.2 3 1\n'
                'github.com/war-and-code/dircue/v2/internal/x/a.go:2.2,3.2 2 0\n'
                'github.com/war-and-code/dircue/v2/third_party/a.go:1.1,2.2 50 0\n')
        self.assertEqual(module.measure(data), (3, 5))
    def test_malformed_and_empty_fail_closed(self):
        for data in ('', 'mode: set\n', 'mode: set\nbad\n', 'mode: set\nother/a.go:1.1,2.2 1 1\n'):
            with self.subTest(data=data), self.assertRaises(ValueError):
                module.measure(data)

if __name__ == '__main__':
    unittest.main()
