import importlib.util
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location(
    "coverage_floor", ROOT / "scripts/check_coverage_floor.py"
)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class CoverageFloorTests(unittest.TestCase):
    def test_counts_first_party_statements_and_excludes_embedded_code(self):
        data = (
            "mode: set\n"
            "github.com/war-and-code/dircue/v2/internal/x/a.go:1.1,2.2 3 1\n"
            "github.com/war-and-code/dircue/v2/internal/x/a.go:2.2,3.2 2 0\n"
            "github.com/war-and-code/dircue/v2/internal/third_party/a.go:1.1,2.2 50 0\n"
        )
        self.assertEqual(module.measure(data), (3, 5))

    def test_only_the_committed_upstream_trees_are_excluded(self):
        data = "mode: atomic\n" + "".join(
            f"{module.MODULE}{name}/a.go:1.1,2.2 1 2\n"
            for name in (
                "internal/jsonschema",
                "internal/codemetrics/internal/sccprocessor",
                "internal/jsonschema2",
                "pkg/third_party",
            )
        )
        self.assertEqual(module.measure(data), (2, 2))

    def test_stale_profiles_and_malformed_blocks_do_not_inflate_coverage(self):
        row = f"{module.MODULE}pkg/a.go:1.1,2.2 1 1\n"
        for invalid in (
            row.replace("/v2/", "/"),
            row.replace("pkg/", "pkg/../"),
            row.replace("1.1", "3.1"),
            row.replace("1.1", "0.1"),
            row.replace("1 1", "1 2"),
            row + row,
        ):
            with self.subTest(invalid=invalid), self.assertRaises(ValueError):
                module.measure("mode: set\n" + invalid)

    def test_floor_compares_the_unrounded_percentage(self):
        with tempfile.TemporaryDirectory() as tmp:
            profile = Path(tmp) / "profile"
            floor = Path(tmp) / "floor"
            floor.write_text("80.0\n")
            for covered, exit_code in [(800000, 0), (799999, 1)]:
                with self.subTest(covered=covered):
                    profile.write_text(
                        "mode: set\n"
                        f"{module.MODULE}x.go:1.1,2.1 {covered} 1\n"
                        f"{module.MODULE}x.go:2.1,3.1 {1000000 - covered} 0\n"
                    )
                    result = subprocess.run(
                        [
                            sys.executable,
                            module.__file__,
                            str(profile),
                            "--floor",
                            str(floor),
                        ],
                        capture_output=True,
                        check=False,
                    )
                    self.assertEqual(result.returncode, exit_code, result.stderr)

    def test_malformed_and_empty_fail_closed(self):
        for data in (
            "",
            "mode: set\n",
            "mode: set\nbad\n",
            "mode: set\nother/a.go:1.1,2.2 1 1\n",
        ):
            with self.subTest(data=data), self.assertRaises(ValueError):
                module.measure(data)


if __name__ == "__main__":
    unittest.main()
