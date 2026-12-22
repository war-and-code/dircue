import importlib.util
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest import mock

SPEC = importlib.util.spec_from_file_location(
    "stats_overhead", Path(__file__).with_name("stats_overhead.py")
)
M = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(M)


class StatsOverheadTest(unittest.TestCase):
    def test_estimate_pairs_and_bootstrap(self):
        p, lo, hi = M.estimate([(100, 110), (200, 220)], bootstrap=100)
        self.assertAlmostEqual(p, 10)
        self.assertAlmostEqual(lo, 10)
        self.assertAlmostEqual(hi, 10)
        with self.assertRaises(ValueError):
            M.estimate([(0, 1)])

    def test_order_rotates_and_output_must_be_stable(self):
        calls = []

        def run_one(binary, fixture, enabled, stats, timeout):
            calls.append((fixture.name, enabled))
            return (2 if enabled else 1), fixture.name

        with mock.patch.object(M, "run_one", side_effect=run_one):
            batches = list(M.run(Path("x"), Path("/fixtures"), ["a", "b"], 1, 2, 1))
        self.assertEqual(
            calls[:4], [("b", True), ("b", False), ("a", False), ("a", True)]
        )
        self.assertEqual(
            calls[4:8], [("a", True), ("a", False), ("b", False), ("b", True)]
        )
        self.assertEqual([x[:2] for x in batches], [(2, 4), (2, 4)])
        for fixture in ("a", "b"):
            first = [
                next(
                    row["mode"]
                    for row in batch[2]
                    if row["fixture"] == fixture and row["first_in_pair"]
                )
                for batch in batches
            ]
            self.assertNotEqual(first[0], first[1])
        with mock.patch.object(
            M, "run_one", side_effect=lambda b, f, e, p, t: (1, str(e))
        ):
            with self.assertRaisesRegex(ValueError, "map changed"):
                list(M.run(Path("x"), Path("/fixtures"), ["a"], 0, 1, 1))

    def test_run_one_checks_stats_and_map(self):
        with tempfile.TemporaryDirectory() as tmp:
            stats = Path(tmp) / "stats.json"

            def ok(argv, **kwargs):
                if "--stats-json" in argv:
                    stats.write_text(
                        json.dumps({"kind": "run-stats", "deterministic_costs": {}})
                    )
                return subprocess.CompletedProcess(
                    argv, 0, b'{"kind":"map","schema_version":"1.0.0"}', b""
                )

            with mock.patch.object(M.subprocess, "run", side_effect=ok):
                elapsed, value = M.run_one(Path("/bin/x"), Path(tmp), True, stats, 5)
                self.assertGreaterEqual(elapsed, 0)
                self.assertEqual(len(value), 64)
                self.assertFalse(stats.exists())
            with mock.patch.object(
                M.subprocess,
                "run",
                return_value=subprocess.CompletedProcess([], 1, b"", b"bad"),
            ):
                with self.assertRaisesRegex(ValueError, "run failed"):
                    M.run_one(Path("/bin/x"), Path(tmp), False, stats, 5)
            with mock.patch.object(
                M.subprocess,
                "run",
                return_value=subprocess.CompletedProcess([], 0, b"not-json", b""),
            ):
                with self.assertRaisesRegex(ValueError, "invalid map JSON"):
                    M.run_one(Path("/bin/x"), Path(tmp), False, stats, 5)

    def test_fixture_identity_detects_changes(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "manifest.json").write_text('{"fixtures":[{"id":"one"}]}')
            (root / "one").mkdir()
            f = root / "one" / "a"
            f.write_text("one")
            ids = M.read_fixtures(root)
            before = M.corpus_identity(root, ids)
            f.write_text("two")
            self.assertNotEqual(before, M.corpus_identity(root, ids))
            (root / "manifest.json").write_text('{"fixtures":[{"id":"../bad"}]}')
            with self.assertRaises(ValueError):
                M.read_fixtures(root)


if __name__ == "__main__":
    unittest.main()
