"""Offline dispatch, isolation, and cache controls for the example command runner."""
from __future__ import annotations

import json
import os
from pathlib import Path
import sys
from unittest import mock

import orchestrate as O
from example_fixtures import ALL_TIERS, ExampleTest, build_runner, cdx_bytes, component_purls, package_json, package_lock, pom, syft_bom


def syft_report(argv: list[str]) -> Path:
    return Path(next(a.split("=", 1)[1] for a in argv if a.startswith("cyclonedx-json@")))


class RunnerTest(ExampleTest):
    def test_static_attempts_never_share_a_writable_tree(self) -> None:
        source = pom("b", [("lib", "1.0.0")])
        self.commit({"a/pom.xml": pom("a", [("lib", "1.0.0")]), "b/pom.xml": source})
        good = cdx_bytes(syft_bom("a", [("pkg:maven/org.example/lib@1.0.0", "/a/pom.xml")]))
        wrong = cdx_bytes(syft_bom("b", [("pkg:maven/org.example/lib@1.0.0", "/b/pom.xml")]))
        for name, first in (("empty", b""), ("broken", b"{"), ("foreign", wrong), ("valid", good)):
            trees = []

            def run(argv, cwd, env, timeout):
                tree = Path(argv[argv.index("--base-path") + 1])
                trees.append(tree)
                other = tree / "b/pom.xml"
                if len(trees) == 1:
                    other.write_bytes(b"changed")
                    syft_report(argv).write_bytes(first)
                else:
                    self.assertEqual(other.read_bytes(), source.encode())
                    syft_report(argv).write_bytes(wrong)
                return 0

            with self.subTest(name=name), mock.patch.object(O, "run_bounded", run):
                res = self.pipeline(None, O.RunnerCapabilities(), out=name, commands={"syft": [sys.executable]})
                self.assertEqual(len(trees), 2)
                self.assertFalse(any(tree.exists() for tree in trees))
                self.assertRow(res, "maven:b/pom.xml", status="handled")
                self.assertRow(res, "maven:a/pom.xml", status="handled" if name == "valid" else "failed")

    def test_standalone_archive_export_is_literal_and_bounded(self) -> None:
        files = {"lib/a[1].jar": self.jar("one", "1.0.0"), "lib/a1.jar": self.jar("two", "1.0.0")}
        snapshot = json.loads(self.snapshot(files, "jars").read_bytes())
        runner = O.CommandRunner(self.repo, snapshot, ALL_TIERS, self.dir / "work")
        for path, content in files.items():
            tree = runner._export(path)
            self.assertEqual({p.relative_to(tree).as_posix(): p.read_bytes() for p in tree.rglob("*") if p.is_file()}, {path: content})

    def test_lossy_prefix_arguments_cannot_reuse_another_mode(self) -> None:
        deps = {"lib": "1.0.0"}
        self.commit({"package.json": package_json("api", deps), "package-lock.json": package_lock("api", deps)})
        cache = self.dir / "cache"
        for mode in ("runtime", "all"):
            endpoint = f"--endpoint=https://feed.example/v1?mode={mode}"
            found = [("pkg:npm/lib@1.0.0", "/package-lock.json")]
            if mode == "all":
                found.append(("pkg:npm/dev-only@1.0.0", "/package-lock.json"))

            def run(argv, cwd, env, timeout):
                self.assertIn(endpoint, argv)
                syft_report(argv).write_bytes(cdx_bytes(syft_bom("api", found)))
                return 0

            with mock.patch.object(O, "run_bounded", run):
                res = self.pipeline(None, O.RunnerCapabilities(), out=mode, cache_dir=cache, commands={"syft": [sys.executable, endpoint]})
            self.assertEqual(res["telemetry"]["external_generator_invocations"], 1)
            self.assertNotIn(endpoint, json.dumps(res["handoff"]))
            self.assertEqual(component_purls(res["merged_sbom"]), {purl for purl, path in found})
            self.assertEqual(list(cache.glob("*.meta.json")), [])

    def test_overlapping_selectors_keep_their_own_rationales(self) -> None:
        source = "api/src/"
        self.commit({"api/pom.xml": pom("api", []), source + "A.java": "", source + "Z.java": ""})
        selectors = {"api/src": "parent", source + "A.java": "first", source + "Z.java": "last"}
        res = self.pipeline(None, O.RunnerCapabilities(exclude_paths=selectors))
        self.assertEqual(res["telemetry"]["external_generator_invocations"], 0)
        for path, reason in selectors.items():
            self.assertRow(res, "exclude:" + path, status="excluded_by_policy", rationale=reason)

    def test_dispatch_binds_permissions_to_the_snapshot_subject(self) -> None:
        private = "<repositories><repository><id>priv</id><url>https://maven.example.com/repo</url></repository></repositories>"
        snapshot = json.loads(self.snapshot({"public/pom.xml": pom("public", []), "api/pom.xml": pom("api", [], private)}, "two").read_bytes())
        commands = {name: [sys.executable] for name in O.TOOLS}
        with mock.patch.object(O, "run_bounded") as run:
            for setup in ("B", "D"):
                caps = build_runner(osv_setup=setup, allow_public_lookups=True, private_feeds_accessible=True)
                runner = O.CommandRunner(self.repo, snapshot, ALL_TIERS, self.dir / setup, caps=caps, commands=commands)
                for sid in ("maven:public/pom.xml", "maven:missing/pom.xml", "maven:api/pom.xml"):
                    self.assertEqual(runner("osv-scanner", sid, "api", "maven", "unit").exit_code, 126)
            for caps in (O.RunnerCapabilities(), O.RunnerCapabilities(tools=set(commands), sdks={"java"})):
                runner = O.CommandRunner(self.repo, snapshot, ALL_TIERS, self.dir / "offline", caps=caps, commands=commands)
                for tool in ("cdxgen", "cyclonedx-maven-plugin"):
                    self.assertEqual(runner(tool, "maven:public/pom.xml", "public", "maven", "unit").exit_code, 126)
            run.assert_not_called()

    def test_mirror_ports_and_cdxgen_environment(self) -> None:
        for host in ("mirror.example:bad", "mirror.example:65536", "mirror.example:", "mirror.example:0", "repo.gradle.org"):
            with self.assertRaises(ValueError):
                O.validate_maven_registry(f"https://{host}/repo")
        O.validate_maven_registry("https://mirror.example:8443/repo")
        snap = json.loads(self.snapshot({"package.json": package_json("api", {})}, "web").read_bytes())
        unsafe = {"SEARCH_MAVEN_ORG": "true", "FETCH_LICENSE": "true"}
        with mock.patch.dict(os.environ, unsafe), mock.patch.object(O, "run_bounded", return_value=1) as run:
            runner = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "build", caps=build_runner(),
                                     commands={"cdxgen": [sys.executable]}, pass_env=unsafe)
            runner("cdxgen", "npm:package.json", ".", "npm", "unit")
            env = run.call_args.args[2]
            self.assertEqual({key: env[key] for key in unsafe}, {key: "false" for key in unsafe})
