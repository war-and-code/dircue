"""Measurement jobs must preserve failures and keep inputs out of shell source."""

import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import textwrap
import unittest


ROOT = Path(__file__).resolve().parents[2]
WORKFLOWS = ROOT / ".github/workflows"


class MeasurementWorkflowTests(unittest.TestCase):
    def test_manual_measurement_inputs_are_transported_through_environment(self):
        for name in ("perf-stable.yml", "mutation.yml"):
            text = (WORKFLOWS / name).read_text()
            run_sections = re.findall(r"(?ms)^        run: \|\n(.*?)(?=^      -|\Z)", text)
            self.assertTrue(run_sections)
            for script in run_sections:
                self.assertNotRegex(script, r"\$\{\{\s*inputs\.", name)
        self.assertNotIn("|| true", (WORKFLOWS / "mutation.yml").read_text())

    def test_compatibility_lists_schema_families(self):
        docs = (ROOT / "docs/COMPATIBILITY.md").read_text()
        families = next(line for line in docs.splitlines() if "**JSON schema families.**" in line)
        for schema in (ROOT / "schema").glob("*.schema.json"):
            self.assertIn("`" + schema.name.removesuffix(".schema.json") + "`", families)

    def test_event_ci_checks_module_tidiness(self):
        workflow = (WORKFLOWS / "ci.yml").read_text()
        job = workflow.split("  test:\n", 1)[1].split("\n  counter-regression:", 1)[0]
        self.assertIn("run: go mod tidy -diff\n", job)

    def test_full_ci_exercises_mutations_and_real_cli_benchmark(self):
        text = (WORKFLOWS / "ci.yml").read_text()
        self.assertIn("tests/mutation/topology.py --output", text)
        self.assertIn("python3 tests/bench/run.py --baseline", text)
        self.assertIn("-benchtime=1x", text)
        self.assertIn("discover -s tests/mutation", text)
        self.assertIn('make fuzz-campaign FUZZ_COUNT=1000 FUZZ_PKG=./internal/deployables FUZZ_CACHE="$RUNNER_TEMP/topology-fuzz"', text)
        self.assertIn("-fuzz '^FuzzReusableImportTokens$' -fuzztime=1000x", text)
        self.assertIn("-bench '^BenchmarkImportObservations$'", text)
        self.assertIn("discover -s tests/release -p 'test_smoke_process.py'", text)

    def test_cost_and_generated_guards_are_wired_into_event_ci(self):
        text = (WORKFLOWS / "ci.yml").read_text()
        job = text.split("  counter-regression:\n", 1)[1].split("\n  map-diff-dogfood:", 1)[0]
        self.assertIn("--budget tests/bench/counter_budget.json", job)
        self.assertIn("tests/map_corpus/fixtures/*/", job)
        self.assertIn("needs: preflight", job)
        self.assertNotIn("continue-on-error", job)
        self.assertIn("tests/map_corpus/metamorphic_generated.py --binary", text)
        self.assertIn("--tier ci", text)
        manual = (WORKFLOWS / "map-corpus.yml").read_text()
        self.assertIn("--tier manual", manual)

    def test_install_smoke_checks_the_locked_python_api_even_with_optimization(self):
        workflow = (WORKFLOWS / "publish-pypi.yml").read_text()
        job = workflow.split("  install-smoke:\n", 1)[1]
        installed = job.split("uv sync --locked --no-cache --no-config", 1)[1].split("      - name:", 1)[0]
        body = installed.split("uv run --locked --no-config --offline python -I - <<'PY'\n", 1)[1]
        check = textwrap.dedent(body.split("          PY\n", 1)[0])
        for release, package in (("2.0.0", "2.0.0"), ("2.0.0-rc.1", "2.0.0rc1")):
            for binary, metadata in ((release, package), ("2.0.1", package), (release, "2.0.1")):
                with self.subTest(binary=binary, metadata=metadata):
                    stub = ("import sys, types, importlib.metadata\n"
                            f"sys.modules['dircue'] = types.SimpleNamespace(version=lambda: {binary!r})\n"
                            f"importlib.metadata.version = lambda name: {metadata!r}\n")
                    result = subprocess.run([sys.executable, "-I", "-O", "-c", stub + check],
                                            env=dict(os.environ, RELEASE_VERSION=release, PACKAGE_VERSION=package),
                                            capture_output=True, text=True)
                    self.assertEqual(result.returncode == 0, (binary, metadata) == (release, package), result.stderr)

    def test_per_runner_uvx_smoke_uses_verified_hashes_and_retains_failures(self):
        text = (WORKFLOWS / "publish-pypi.yml").read_text()
        job = text.split("  install-smoke:\n", 1)[1]
        self.assertIn("needs: [verify, lock-smoke]", job)
        self.assertIn("EXPECTED_WHEELS_JSON: ${{ needs.verify.outputs.wheel_hashes }}", job)
        self.assertIn('pypi_uvx_ready.py --version "$RELEASE_VERSION"', job)
        self.assertIn("if: always()", job)
        self.assertIn("path: ${{ runner.temp }}/uvx-smoke", job)
        self.assertNotIn("continue-on-error", job)
        self.assertNotIn("uv publish", job)

    @unittest.skipIf(os.name == "nt", "the manually dispatched Linux job uses POSIX executable scripts")
    def test_mutation_tool_failures_or_missing_receipts_fail_the_job(self):
        for mode in ("success", "error", "missing"):
            with self.subTest(mode=mode):
                result, invoked = self.execute_mutation_step(mode=mode)
                self.assertEqual(invoked, True)
                self.assertEqual(result.returncode == 0, mode == "success", result.stderr)
                if mode == "error":
                    self.assertIn("deliberate tool failure", result.stderr)
                if mode != "success":
                    self.assertIn("failed or produced no receipt", result.stderr)

    @unittest.skipIf(os.name == "nt", "the manually dispatched Linux job uses POSIX executable scripts")
    def test_public_map_builder_is_a_mutation_target(self):
        result, invoked = self.execute_mutation_step(packages="./dircuemap")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(invoked)

    @unittest.skipIf(os.name == "nt", "the manually dispatched Linux job uses POSIX executable scripts")
    def test_invalid_package_and_timeout_do_not_start_the_tool(self):
        for packages, coefficient in (
            ("./pkg/example; touch UNEXPECTED", "20"),
            ("./pkg/example/../../outside", "20"),
            ("./pkg/example", "20; touch UNEXPECTED"),
            ("", "20"),
        ):
            with self.subTest(packages=packages, coefficient=coefficient):
                result, invoked = self.execute_mutation_step(packages=packages, coefficient=coefficient)
                self.assertNotEqual(result.returncode, 0)
                self.assertFalse(invoked)

    def execute_mutation_step(self, mode="success", packages="./pkg/example", coefficient="20"):
        text = (WORKFLOWS / "mutation.yml").read_text()
        body = text.split("          python3 - <<'PY'\n", 1)[1].split("          PY\n", 1)[0]
        script = "\n".join(line[10:] for line in body.splitlines())
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "pkg/example").mkdir(parents=True)
            (root / "dircuemap").mkdir()
            (root / "tests/mutation/run").mkdir(parents=True)
            (root / "gremlins").mkdir()
            fake = root / "gremlins/gremlins"
            fake.write_text(f"#!{sys.executable}\n" + '''import os, pathlib, sys
pathlib.Path("tool-called").touch()
if os.environ["FAKE_MODE"] == "error":
    print("deliberate tool failure", file=sys.stderr)
    sys.exit(7)
if os.environ["FAKE_MODE"] != "missing":
    pathlib.Path(sys.argv[sys.argv.index("-o") + 1]).write_text("{}")
''')
            fake.chmod(0o755)
            environment = dict(os.environ, RUNNER_TEMP=str(root), PACKAGES_INPUT=packages,
                               TIMEOUT_INPUT=coefficient, FAKE_MODE=mode)
            result = subprocess.run([sys.executable, "-c", script], cwd=root, env=environment,
                                    capture_output=True, text=True, timeout=10)
            return result, (root / "tool-called").exists()
