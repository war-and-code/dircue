"""Keep local make builds on the same release line as direct Go builds."""
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[2]


class LocalBuildVersion(unittest.TestCase):
    def test_make_and_go_defaults_share_the_release_version(self):
        make = re.search(r'^VERSION\s*\?=\s*([^\s]+)', (ROOT / 'Makefile').read_text(), re.MULTILINE)
        go = re.search(r'const defaultVersion = "([^"]+)"', (ROOT / 'internal/cli/version.go').read_text())
        self.assertIsNotNone(make)
        self.assertIsNotNone(go)
        self.assertEqual(make.group(1), go.group(1))
        self.assertTrue(go.group(1).endswith('-dev'))


if __name__ == '__main__':
    unittest.main()
