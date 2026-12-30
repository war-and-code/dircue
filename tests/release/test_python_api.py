"""Unit contracts for the typed package, independent of a native release build."""
import json
import pickle
from pathlib import Path
import subprocess
import sys
import tempfile
import traceback
import typing
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "python"))
try:
    import dircue
finally:
    sys.path.pop(0)


def response(stdout=b"{}\n", *, code=0, stderr=b""):
    return subprocess.CompletedProcess(["dircue"], code, stdout, stderr)


class PythonAPITests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        self.cwd = self.root / "source & spaces"
        self.cwd.mkdir()
        self.stage = self.root / "input files"
        self.stage.mkdir()
        directory = mock.patch.object(tempfile, "gettempdir", return_value=str(self.stage))
        directory.start()
        self.addCleanup(directory.stop)

    def assertClean(self):
        self.assertEqual(list(self.stage.iterdir()), [])

    def assertPrivate(self, error):
        self.assertNotIn("SECRET", str(error))
        self.assertNotIn("SECRET", repr(error))
        if error.__context__ is not None:
            self.assertTrue(error.__suppress_context__)
        self.assertNotIn("SECRET", "".join(traceback.format_exception(error)))

    def test_public_import_and_annotations(self):
        self.assertEqual(set(dircue.__all__), {
            "get_binary_path", "version", "run", "snapshot", "compare_snapshots",
            "reconcile", "map", "scope", "DircueError", "DircueDecodeError", "DircueTimeoutError",
        })
        for name in dircue.__all__:
            if not name.endswith("Error"):
                self.assertIn("return", typing.get_type_hints(getattr(dircue, name)))
        self.assertEqual(Path(dircue.__file__).parent, ROOT / "python" / "dircue")

    @mock.patch("dircue._api.subprocess.run")
    def test_version_and_process_contract(self, invoke):
        invoke.return_value = response(b"dircue 2.0.0-rc.1\n")
        self.assertEqual(dircue.version(cwd=self.cwd, timeout=12), "2.0.0-rc.1")
        invoke.assert_called_once_with(
            [dircue.get_binary_path(), "--version"], shell=False, capture_output=True,
            check=False, timeout=12, cwd=str(self.cwd),
        )
        invoke.return_value = response(b"SECRET malformed output")
        with self.assertRaises(dircue.DircueDecodeError) as caught:
            dircue.version()
        self.assertPrivate(caught.exception)

    @mock.patch("dircue._api.get_binary_path", return_value=sys.executable)
    def test_run_preserves_literal_arguments_working_directory_and_output(self, binary):
        script = ("import sys, os, json; "
                  "sys.stdout.buffer.write(json.dumps([os.getcwd(),sys.argv[1:]]).encode()+b'\\r\\n'); "
                  "sys.stderr.buffer.write(b'diagnostics')")
        values = ["a b", "$(echo hello)", "%PATH%", "a&b", "=", '"quote"', "Ω"]
        result = dircue.run(["-c", script, *values], cwd=self.cwd, timeout=20)
        binary.assert_called_once_with()
        self.assertIsInstance(result, subprocess.CompletedProcess)
        self.assertEqual(result.args, [sys.executable, "-c", script, *values])
        self.assertEqual(result.returncode, 0)
        self.assertEqual(result.stderr, "diagnostics")
        self.assertTrue(result.stdout.endswith("\r\n"))
        working, argv = json.loads(result.stdout)
        self.assertEqual(Path(working).resolve(), self.cwd)
        self.assertEqual(argv, values)

    @mock.patch("dircue._api.subprocess.run")
    def test_exit_precedes_decode_and_parse(self, invoke):
        for stdout in (b'{"partial":"SECRET"}', b'{"SECRET":', b"\xffSECRET"):
            with self.subTest(stdout=stdout):
                invoke.return_value = response(stdout, code=7, stderr=b"SECRET details")
                with mock.patch.object(json, "loads") as parse:
                    with self.assertRaises(dircue.DircueError) as caught:
                        dircue.snapshot("SECRET path")
                    parse.assert_not_called()
                error = caught.exception
                self.assertIs(type(error), dircue.DircueError)
                self.assertEqual(error.argv, tuple(invoke.call_args.args[0]))
                self.assertEqual(error.returncode, 7)
                self.assertEqual(error.stderr, "SECRET details")
                self.assertEqual(error.stdout, stdout.decode("utf-8", errors="replace"))
                self.assertPrivate(error)
                result = dircue.run(["--anything"], check=False)
                self.assertEqual((result.returncode, result.stdout, result.stderr),
                                 (7, error.stdout, error.stderr))

    @mock.patch("dircue._api.subprocess.run")
    def test_non_object_or_invalid_success_raises_decode_error(self, invoke):
        for stdout in (b"", b"\xffSECRET", b'{"SECRET":', b"null", b"[]", b'{"n":NaN}'):
            with self.subTest(stdout=stdout):
                invoke.return_value = response(stdout, stderr=b"SECRET warning")
                with self.assertRaises(dircue.DircueDecodeError) as caught:
                    dircue.map("SECRET")
                self.assertEqual(caught.exception.returncode, 0)
                self.assertPrivate(caught.exception)

    @mock.patch("dircue._api.subprocess.run")
    def test_wrong_report_family_is_rejected(self, invoke):
        invoke.return_value = response(b'{"kind":"dircue-report-comparison","data":"SECRET"}')
        with self.assertRaises(dircue.DircueDecodeError) as caught:
            dircue.compare_snapshots({}, {})
        self.assertEqual(caught.exception.returncode, 0)
        self.assertPrivate(caught.exception)
        self.assertClean()
        invoke.return_value = response(b'{"kind":"forest"}')
        self.assertEqual(dircue.map(extra_args=["--forest"]), {"kind": "forest"})

    def test_worker_exceptions_keep_private_diagnostics(self):
        for cls in (dircue.DircueError, dircue.DircueDecodeError, dircue.DircueTimeoutError):
            error = cls("failure", ["SECRET"], 7, "SECRET data", "SECRET details")
            restored = pickle.loads(pickle.dumps(error))
            self.assertIs(type(restored), cls)
            self.assertEqual(vars(restored), vars(error))
            self.assertEqual(str(restored), "failure")
            self.assertPrivate(restored)

    @mock.patch("dircue._api.subprocess.run")
    def test_timeout_launch_failure_and_nonzero_clean_up(self, invoke):
        for result, expected in (
            (subprocess.TimeoutExpired(["SECRET"], 1, output=b"partial", stderr=b"SECRET"),
             dircue.DircueTimeoutError),
            (FileNotFoundError("SECRET"), dircue.DircueError),
            (response(b"{", stderr=b"SECRET"), dircue.DircueDecodeError),
            (response(code=1), dircue.DircueError),
        ):
            with self.subTest(result=result):
                invoke.side_effect = [result]
                with self.assertRaises(expected) as caught:
                    dircue.reconcile(b"SECRET", [b"SECRET"], bindings=[{}], timeout=1)
                error = caught.exception
                self.assertIs(type(error), expected)
                self.assertPrivate(error)
                if isinstance(result, subprocess.TimeoutExpired):
                    self.assertEqual((error.returncode, error.stdout, error.stderr),
                                     (None, "partial", "SECRET"))
                self.assertClean()

    @mock.patch("dircue._api.subprocess.run")
    def test_saved_paths_and_exact_in_memory_documents(self, invoke):
        original = b' { "example": 1 } \r\n'
        before = Path("--base snapshot.json")
        head = Path("head & compare.json")
        invoke.return_value = response(b'{"kind":"snapshot-comparison"}')
        result = dircue.compare_snapshots(before, head, cwd=self.cwd)
        self.assertEqual(result["kind"], "snapshot-comparison")
        self.assertEqual(invoke.call_args.args[0][1:],
                         ["compare", "--json", "--", str(before), str(head)])
        self.assertClean()

        def inspect(argv, **options):
            self.assertEqual(options["cwd"], str(self.cwd))
            first, second = (Path(value) for value in argv[-2:])
            self.assertTrue(first.is_absolute() and second.is_absolute())
            self.assertEqual(first.read_bytes(), original)
            self.assertEqual(second.read_bytes(),
                             '{"text":"é\\u003c\\u0026\\u003e\\u2028\\u2029","n":2}\n'.encode("utf-8"))
            return response(b'{"kind":"snapshot-comparison"}')

        invoke.side_effect = inspect
        dircue.compare_snapshots(original, {"text": "é<&>\u2028\u2029", "n": 2}, cwd=self.cwd)
        self.assertClean()

    @mock.patch("dircue._api.subprocess.run")
    def test_snapshot_sections_contexts_and_controls(self, invoke):
        contexts = [{"kind": "member", "id": "sub/pom.xml", "scope": "all", "sha256": "a"*64}]

        def inspect(argv, **options):
            self.assertEqual((options["timeout"], options["cwd"]), (42, str(self.cwd)))
            context = next(a.split("=", 1)[1] for a in argv if a.startswith("--context-file="))
            self.assertEqual(json.loads(Path(context).read_bytes()), contexts)
            self.assertEqual(argv[1], "snapshot")
            self.assertEqual(argv[-3:], ["--json", "--", "--root path"])
            self.assertCountEqual(argv[2:-3], [
                "--source=git", "--rev=v1", "--namespace=maven:org.*", "--namespace=npm:foo",
                "--resolution-units", "--content", "--metrics", "--projects", "--targets",
                "--memory-limit=1GiB", "--cpu-limit=1.5", "--cache=cache path",
                "--context-file=" + context, "--selection-sha256=" + "b"*64, "--workers=2",
            ])
            return response(b'{"kind":"snapshot","coverage":"partial"}')

        invoke.side_effect = inspect
        report = dircue.snapshot(
            "--root path", source="git", revision="v1", include=["metrics", "resolution_units"],
            sections=["projects", "targets"], targets=True, content=True, resolution_units=True,
            namespaces=["maven:org.*", "npm:foo"], memory_limit="1GiB", cpu_limit=1.5,
            generation_contexts=contexts, cache_dir=Path("cache path"), selection_sha256="b"*64,
            extra_args=["--workers=2"], cwd=self.cwd, timeout=42,
        )
        self.assertEqual(report, {"kind": "snapshot", "coverage": "partial"})
        self.assertClean()

    @mock.patch("dircue._api.subprocess.run")
    def test_repeatable_attachments_and_assertions(self, invoke):
        bom = b' {"bomFormat":"CycloneDX"}\n'
        syft = {"artifacts": []}

        def inspect(argv, **options):
            self.assertEqual(argv[1], "reconcile")
            self.assertEqual(options["cwd"], str(self.cwd))
            self.assertEqual(argv[-4:-1], ["--max-rows=10", "--json", "--"])
            self.assertEqual(Path(argv[-1]).read_bytes(), b"snapshot bytes")
            flags = [arg.split("=", 2) for arg in argv if arg.startswith("--attach=")]
            self.assertEqual([row[1] for row in flags], ["cyclonedx-json", "syft-json", "cyclonedx-json", "syft-json"])
            self.assertEqual(Path(flags[0][2]).read_bytes(), bom)
            self.assertEqual(json.loads(Path(flags[1][2]).read_bytes()), syft)
            self.assertEqual(flags[2][2], "files & names/bom=1.json")
            self.assertEqual(flags[3][2], "syft report.json")
            binding_path = next(a.split("=", 1)[1] for a in argv if a.startswith("--bindings="))
            self.assertEqual(Path(binding_path).read_bytes(), b"[]\n")
            return response(b'{"kind":"reconciliation"}')

        invoke.side_effect = inspect
        result = dircue.reconcile(
            b"snapshot bytes", [bom, ("syft-json", syft), Path("files & names/bom=1.json"),
                                "syft-json=syft report.json"],
            bindings=[], extra_args=["--max-rows=10"], cwd=self.cwd,
        )
        self.assertEqual(result, {"kind": "reconciliation"})
        self.assertClean()

    @mock.patch("dircue._api.subprocess.run")
    def test_live_reconciliation_and_map_scope_arguments(self, invoke):
        invoke.return_value = response(b'{"kind":"reconciliation"}')
        dircue.reconcile(Path("."), ["bom.json"], source="git", tree="a"*40,
                         generation_contexts=Path("gen contexts.json"), bindings="assertions.json")
        self.assertEqual(invoke.call_args.args[0][1:], [
            "reconcile", "--source=git", "--tree=" + "a"*40,
            "--context-file=gen contexts.json", "--bindings=assertions.json",
            "--attach=cyclonedx-json=bom.json", "--json", "--", ".",
        ])
        invoke.return_value = response(b'{"kind":"map_scope"}')
        dircue.scope(".", subtree=Path("sub tree"), source="directory", namespaces=["npm:a"])
        self.assertEqual(invoke.call_args.args[0][1:], [
            "map", "scope", "--source=directory", "--namespace=npm:a", "--subtree=sub tree",
            "--json", "--", ".",
        ])
        dircue.scope("checkout", solution="App.sln")
        self.assertIn("--solution=App.sln", invoke.call_args.args[0])
        dircue.scope("checkout", base="v1", head="HEAD")
        self.assertEqual(invoke.call_args.args[0][1:5], ["map", "scope", "--base=v1", "--head=HEAD"])
        invoke.return_value = response(b'{"kind":"map"}')
        dircue.map("scope", source="git", revision="HEAD", resolution_units=True,
                   cache_dir=Path("cache"), cpu_limit=2, memory_limit=1048576)
        self.assertEqual(invoke.call_args.args[0][1:], [
            "map", "--source=git", "--rev=HEAD", "--memory-limit=1048576", "--cpu-limit=2",
            "--cache=cache", "--resolution-units", "--json", "--", "scope",
        ])

    @mock.patch("dircue._api.subprocess.run")
    def test_invalid_working_directory_never_launches(self, invoke):
        for cwd, error in ((123, TypeError), ("SECRET\0path", ValueError), (b"SECRET", ValueError)):
            with self.subTest(cwd=cwd):
                with self.assertRaises(error) as caught:
                    dircue.run(["--version"], cwd=cwd)
                self.assertPrivate(caught.exception)
                for contexts in (None, []):
                    with self.assertRaises(error):
                        dircue.snapshot(self.cwd, cwd=cwd, generation_contexts=contexts)
                self.assertClean()
        invoke.assert_not_called()

    @mock.patch("dircue._api.subprocess.run")
    def test_invalid_numeric_controls_never_launch(self, invoke):
        for value, error in (
            (True, TypeError), (False, TypeError), (-1, ValueError), (-0.0, ValueError),
            (float("nan"), ValueError), (float("inf"), ValueError), (-float("inf"), ValueError),
        ):
            with self.subTest(value=value):
                with self.assertRaisesRegex(error, "timeout"):
                    dircue.run(["--version"], timeout=value)
                for option in ("cpu_limit", "memory_limit"):
                    with self.assertRaisesRegex(error, option):
                        dircue.snapshot(**{option: value})
        with self.assertRaises(TypeError):
            dircue.version(timeout="1")
        with self.assertRaises(TypeError):
            dircue.map(cpu_limit="2")
        with self.assertRaises(TypeError):
            dircue.scope(memory_limit=1.5)
        with self.assertRaises(ValueError):
            dircue.scope(cpu_limit=1024.5)
        for size in (1, (1 << 20) - 1, 1 << 63):
            with self.assertRaises(ValueError):
                dircue.map(memory_limit=size)
        invoke.assert_not_called()

    @mock.patch("dircue._api.subprocess.run")
    def test_zero_and_boundary_controls_are_forwarded(self, invoke):
        invoke.return_value = response(b'{"kind":"map"}')
        for cpu, memory in ((0.0, 0), (1024, (1 << 63) - 1)):
            dircue.map(cpu_limit=cpu, memory_limit=memory, timeout=0)
            self.assertEqual(invoke.call_args.kwargs["timeout"], 0)
            self.assertEqual(invoke.call_args.args[0][2:4],
                             [f"--memory-limit={memory}", f"--cpu-limit={cpu}"])

    @mock.patch("dircue._api.subprocess.run")
    def test_attachment_tuple_length_and_cleanup(self, invoke):
        for item in ((), ("SECRET",), ("cyclonedx-json", b"bom", "SECRET")):
            with self.subTest(item=item), self.assertRaisesRegex(
                    ValueError, r"^attachment tuples must be \(kind, document\) pairs$"):
                dircue.reconcile(b"snapshot", [b"first", item])
            self.assertClean()
        invoke.assert_not_called()

    @mock.patch("dircue._api.subprocess.run")
    def test_invalid_inputs_never_execute_or_leave_files(self, invoke):
        for call in (
            lambda: dircue.run("SECRET"),
            lambda: dircue.snapshot(include=["--SECRET"]),
            lambda: dircue.compare_snapshots(b"first", {"SECRET": float("nan")}),
            lambda: dircue.reconcile(b"s", []),
            lambda: dircue.reconcile(b"s", [b"bom"]*33),
            lambda: dircue.reconcile(b"s", [b"first", ("SECRET", b"bad")]),
            lambda: dircue.reconcile(b"s", ["f"], generation_contexts=[]),
            lambda: dircue.reconcile("SECRET", ["f"], extra_args=["--source=directory"]),
            lambda: dircue.reconcile("SECRET", ["f"], extra_args=["--source", "git"]),
            lambda: dircue.snapshot(extra_args=["--", "SECRET"]),
            lambda: dircue.reconcile(b"s", ["f"], source="directory"),
            lambda: dircue.snapshot(self.root, generation_contexts=[]),
        ):
            with self.assertRaises((TypeError, ValueError)) as caught:
                call()
            self.assertPrivate(caught.exception)
            self.assertClean()
        with mock.patch.object(Path, "resolve", side_effect=RuntimeError("SECRET")):
            with self.assertRaises(ValueError) as caught:
                dircue.snapshot("SECRET", generation_contexts=[])
            self.assertPrivate(caught.exception)
        invoke.assert_not_called()


if __name__ == "__main__":
    unittest.main()
