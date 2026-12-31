#!/usr/bin/env python3
"""Offline tests for the pipeline example. They run the real dircue and no real generator.

  DIRCUE_CANDIDATE=/path/to/dircue python3 -m unittest discover -s docs/examples/sbom-pipeline -v

Without DIRCUE_CANDIDATE the tests build dircue from this checkout. Set
CYCLONEDX_SCHEMAS to a directory holding the official bom-1.x.schema.json files
to validate the output against them as well.
"""
from __future__ import annotations

import io
import json
import os
from pathlib import Path
import re
import sys
import time
import unittest
from contextlib import redirect_stdout
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import orchestrate as O  # noqa: E402
import sbom_slices as S  # noqa: E402
from example_fixtures import (  # noqa: E402
    ALL_TIERS, DESCRIPTORS, REPO, ExampleTest, archive, build_runner, cdx_bytes, component_purls, coverage, csproj, git, package_json, package_lock, pom,
    remove_tree, resolved_bom, result, subject_claims, syft_bom, write_launcher,
)

API, WEB = "services/api/pom.xml", "web/package.json"
API_KEY = f"maven:{API};scope=runtime"
API_GRAPH = {"api:1.0.0": ["http-core:2.4.1"], "http-core:2.4.1": ["codec-base:1.8.0"], "codec-base:1.8.0": []}

# Stands in for a generator. It records how it was called and writes whatever the test asks for.
STUB = '''
import json, os, pathlib, subprocess, sys, time
plan = json.loads(pathlib.Path(sys.argv[1]).read_text())
args = sys.argv[2:]
log = pathlib.Path(plan["log"])
tree = sorted(p.relative_to(".").as_posix() for p in pathlib.Path(".").rglob("*") if p.is_file())
calls = json.loads(log.read_text()) if log.exists() else []
log.write_text(json.dumps(calls + [{"args": args, "cwd": os.getcwd(), "tree": tree, "env": sorted(os.environ), "text": {n: pathlib.Path(n).read_text() for n in plan.get("read", [])}}]))
if "child" in plan:
    subprocess.Popen([sys.executable, "-c", "import pathlib, sys, time; time.sleep(3); pathlib.Path(sys.argv[1]).write_text('x')", plan["child"]])
time.sleep(plan.get("sleep", 0))
pathlib.Path("left-behind.txt").write_text("x")
out = pathlib.Path(next(a for a in args if "report-" in a).split("=")[-1])
if plan.get("directory"):
    out.mkdir(); out = out / "bom.json"
if "doc" in plan:
    out.write_text(json.dumps(plan["doc"]).replace("@CWD@", pathlib.Path.cwd().as_posix()).replace("@HOME@", pathlib.Path.home().as_posix()))
sys.exit(plan.get("exit", 0))
'''


class PipelineTest(ExampleTest):
    def polyglot(self) -> dict[str, str | bytes]:
        return {
            API: pom("api", [("http-core", "2.4.1")]), WEB: package_json("web", {"chalk": "5.3.0"}), "web/package-lock.json": package_lock("web", {"chalk": "5.3.0"}),
            "examples/demo/package.json": package_json("demo", {"left-pad": "1.3.0"}), "Dockerfile": "FROM scratch\nCOPY vendor/helper.jar /app/\n",
            "vcpkg.json": '{"name":"native-part","dependencies":["zlib"]}\n', "vendor/helper.jar": self.jar("helper", "1.0.0"), "vendor/bundle.zip": archive("nested/embedded.jar"),
        }

    def generators(self, tool: str, subject: str, path: str, ecosystem: str, kind: str) -> O.GeneratorResult:
        if kind != "unit":
            name = Path(path).stem
            return result(tool, syft_bom(path, [(f"pkg:maven/org.example/{name}@1.0.0", "/" + Path(path).name)]), scope="all", scan_root=str(Path(path).parent.as_posix()))
        if ecosystem == "maven":
            return result(tool, resolved_bom("api:1.0.0", API_GRAPH), has_resolved_graph=True)
        return result(tool, syft_bom("/scan", [("pkg:npm/chalk@5.3.0", "/package-lock.json")]), scan_root=path)

    # Descriptors and tool choice

    def test_descriptors_are_accepted_and_can_be_proposed(self) -> None:
        self.commit(self.polyglot())
        path = self.dir / "snapshot.json"
        O.capture_snapshot(self.binary, self.repo, path)
        parts = []
        for name in ("tier1-syft.json", "tier2-build-aware.json"):
            self.assertTrue(O.route_snapshot(self.binary, path, DESCRIPTORS / name)["proposals"])
            parts += json.loads((DESCRIPTORS / name).read_text())["descriptors"]
        descriptors = json.loads(ALL_TIERS.read_text())["descriptors"]
        self.assertEqual(descriptors, parts)
        self.assertEqual({d["tool"] for d in descriptors}, set(O.TOOLS))
        states = {(p["unit_id"], p["tool"]): p["state"] for p in O.route_snapshot(self.binary, path, ALL_TIERS)["proposals"]}
        self.assertEqual(states[f"maven:{API}", "syft"], "proposed")

    def test_lockfile_is_read_before_anything_runs_project_code(self) -> None:
        locked = {WEB: package_json("web", {"chalk": "5.3.0"}, scripts={"postinstall": "node build.js"}), "web/package-lock.json": package_lock("web", {"chalk": "5.3.0"})}
        stale = {**locked, "web/package-lock.json": package_lock("web", {"chalk": "4.0.0"})}
        for files, unit, expected in (
            (locked, "npm:" + WEB, ["syft", "cdxgen"]),
            (stale, "npm:" + WEB, ["cdxgen", "syft"]),
            ({WEB: locked[WEB]}, "npm:" + WEB, ["cdxgen", "syft"]),
            ({"go.mod": "module example.org/t\n\ngo 1.24\n", "go.sum": ""}, "go:go.mod", ["cyclonedx-gomod", "cdxgen", "syft"]),
            ({API: pom("api", [])}, "maven:" + API, ["cyclonedx-maven-plugin", "osv-scanner", "cdxgen", "syft"]),
        ):
            with self.subTest(expected):
                path = self.snapshot(files, "snapshot")
                planner = O.Planner(json.loads(path.read_bytes()), O.route_snapshot(self.binary, path, ALL_TIERS), build_runner())
                self.assertEqual(planner.order(unit), expected)

    def test_project_code_never_runs_by_default(self) -> None:
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        used = []

        def invoke(tool, *args):
            used.append(tool)
            return result(tool, syft_bom("/scan", [("pkg:maven/org.example/http-core@2.4.1", "/pom.xml")]), scan_root="services/api")

        res = self.pipeline(invoke, O.RunnerCapabilities(tools=set(O.TOOLS)))
        self.assertEqual(used, ["syft"])
        self.assertRow(res, f"maven:{API}", status="handled", inventory="incomplete", population_gaps=["build_execution_not_allowed"])

    def test_runner_limits_are_each_enforced_and_disclosed(self) -> None:
        # Each limit alone must stop the build tools. Testing them together would hide a check that never fires.
        self.commit({"app/pom.xml": pom("app", [("core", "1.0.0")], "<repositories><repository><id>r</id><url>https://maven.example.test/r</url></repository></repositories>")})
        for change, gap in (({"sdks": {"go"}}, "missing_sdk:java"), ({"private_feeds_accessible": False}, "private_feed_unavailable"), ({"allow_build_execution": False}, "build_execution_not_allowed")):
            with self.subTest(gap):
                used = []

                def invoke(tool, *args):
                    used.append(tool)
                    return result(tool, syft_bom("/scan", [("pkg:maven/org.example/core@1.0.0", "/pom.xml")]), scan_root="app", has_resolved_graph=True)

                res = self.pipeline(invoke, build_runner(**{"private_feeds_accessible": True, **change}))
                self.assertEqual(used, ["syft"])
                self.assertRow(res, "maven:app/pom.xml", inventory="incomplete", population_gaps=[gap])
                self.assertEqual(coverage(res["merged_sbom"]), "incomplete")

    def test_routes_for_other_files_or_that_claim_to_be_executable_are_refused(self) -> None:
        path = self.snapshot({API: pom("api", [])}, "snapshot")
        good = O.route_snapshot(self.binary, path, ALL_TIERS)
        for change in ({"report_sha256": "0" * 64}, {"descriptor_sha256": "0" * 64}, {"proposals": [{**good["proposals"][0], "executable": True}]}):
            with self.subTest(change=list(change)), mock.patch.object(O, "dircue_json", return_value={**good, **change}):
                self.assertRaises(ValueError, O.route_snapshot, self.binary, path, ALL_TIERS)

    def test_only_unknown_registries_count_as_private(self) -> None:
        def needs(files, unit_id, **options):
            doc = json.loads(self.snapshot(files, "snapshot", **options).read_bytes())
            return O._unit_requires_private_feed(doc, S.snapshot_units(doc)[unit_id])

        web, nuget = package_json("web", {"chalk": "5.3.0"}), '<configuration><packageSources><add key="n" value="{}" /></packageSources></configuration>'
        self.assertTrue(needs({WEB: web, ".npmrc": "registry=https://npm.example.test/\n"}, "npm:" + WEB))
        self.assertTrue(needs({WEB: web, ".npmrc": "registry=${NPM_REGISTRY}\n"}, "npm:" + WEB))  # no way to tell
        scoped = {WEB: package_json("web", {"@example/ui": "1.0.0"})}
        self.assertTrue(needs(scoped, "npm:" + WEB, namespaces=["npm:@example/*"]))
        self.assertFalse(needs(scoped, "npm:" + WEB))
        self.assertFalse(needs({WEB: web, ".npmrc": "registry=https://registry.npmjs.org/\n"}, "npm:" + WEB))
        self.assertFalse(needs({WEB: web, "other/.npmrc": "registry=https://npm.example.test/\n", "other/package.json": web}, "npm:" + WEB))
        self.assertTrue(needs({"app/App.csproj": csproj({"LibX": "1.0.0"}), "nuget.config": nuget.format("https://nuget.example.test/v3/index.json")}, "nuget:app/App.csproj"))
        self.assertFalse(needs({"app/App.csproj": csproj({"LibX": "1.0.0"}), "nuget.config": nuget.format("https://api.nuget.org/v3/index.json")}, "nuget:app/App.csproj"))

    # Accounting

    def test_every_candidate_is_accounted_for_once(self) -> None:
        self.commit(self.polyglot())
        caps = build_runner(exclude_paths={"examples/demo": "example code"})
        res = self.pipeline(self.generators, caps, namespaces=["npm:@example/*"])
        rows = res["handoff"]["accounting"]
        self.assertEqual(len(rows), len({r["subject_id"] for r in rows}))
        self.assertRow(res, f"maven:{API}", status="handled", generator="cyclonedx-maven-plugin@1.0.0", overlapping_routes=["cdxgen", "cyclonedx-maven-plugin", "osv-scanner", "syft"])
        self.assertRow(res, "npm:" + WEB, status="handled", generator="syft@1.0.0")
        self.assertRow(res, "npm:examples/demo/package.json", status="excluded_by_policy", rationale="example code")
        self.assertRow(res, "vendor/helper.jar", status="handled")
        self.assertRow(res, "Dockerfile", status="unresolved", population_gaps=["container_context_unknown"])
        self.assertRow(res, "vcpkg.json", status="unresolved")
        self.assertTrue(self.assertRow(res, "nested/embedded.jar", status="excluded_by_policy")["rationale"].startswith("covered_by_parent_archive:"))
        self.assertEqual(coverage(res["merged_sbom"]), "incomplete")
        self.assertEqual([p["value"] for p in res["merged_sbom"]["metadata"]["properties"]], res["handoff"]["unresolved"])
        self.assertEqual(res["handoff"]["unresolved"], ["excluded_by_policy:npm:examples/demo/package.json", "unresolved:Dockerfile", "unresolved:vcpkg.json"])
        matched = {(r["unit_id"], r["key"]) for r in res["reconciliation"]["reports"][0]["comparisons"] if r["status"] == "supported_match"}
        self.assertEqual(matched, {(f"maven:{API}", "org.example:http-core")})
        # Syft located chalk in the lockfile. Audited alone that is a match. In the combined file dircue
        # sees the package but cannot tie a lockfile to one manifest, so it does not claim a match there.
        self.assertRow(res, "npm:" + WEB, inventory="unknown", graph="unknown", doubts=[], population_gaps=[])
        combined = next(r for r in res["reconciliation"]["reports"][0]["comparisons"] if r["key"] == "chalk")
        self.assertEqual((combined["status"], combined["presence"]), ("indeterminate", "present"))

    def test_nested_file_is_not_covered_by_a_parent_that_was_not_scanned(self) -> None:
        self.commit({k: v for k, v in self.polyglot().items() if k == "vendor/bundle.zip"})
        res = self.pipeline(self.generators, O.RunnerCapabilities(tools=set()))
        self.assertRow(res, "vendor/bundle.zip", status="unresolved", population_gaps=["tool_unavailable:syft"])
        self.assertRow(res, "nested/embedded.jar", status="unresolved", population_gaps=["parent_archive_not_fully_scanned"])

    def test_file_that_is_opaque_or_yields_nothing_is_not_complete(self) -> None:
        self.commit({"data.tar.gz": b"\x1f\x8b\x08\x00 not really an archive", "vendor/helper.jar": self.jar("helper", "1.0.0")})

        def invoke(tool, subject, path, *_):
            found = [("pkg:generic/data@1", "/data.tar.gz")] if path == "data.tar.gz" else []
            return result(tool, {**syft_bom(path, found), "dependencies": []}, scope="all", scan_root=str(Path(path).parent.as_posix()), has_resolved_graph=True)

        res = self.pipeline(invoke)
        self.assertRow(res, "data.tar.gz", status="handled", inventory="unknown", doubts=["archive_membership_unknown"])
        self.assertEqual(self.assertRow(res, "vendor/helper.jar", status="failed")["attempted_generators"][0]["issues"], ["empty_components"])

    def test_partly_listed_archive_covers_nothing_inside_it(self) -> None:
        self.commit({"good.zip": archive("in/a.jar"), "odd.zip": archive("in/b.jar", "../outside.jar")})
        res = self.pipeline(lambda tool, subject, path, *_: result(tool, syft_bom(path, [("pkg:generic/x@1", "/" + path)]), scope="all", scan_root="", has_resolved_graph=True))
        self.assertRow(res, "good.zip", status="handled", doubts=[])
        self.assertRow(res, "in/a.jar", status="excluded_by_policy")
        self.assertRow(res, "odd.zip", status="handled", inventory="unknown", doubts=["archive_membership_partial"])
        self.assertRow(res, "in/b.jar", status="unresolved", population_gaps=["parent_archive_not_fully_scanned"])

    def test_unowned_manifest_beyond_the_file_limit_is_still_listed(self) -> None:
        self.commit({"a.jar": self.jar("a", "1.0.0"), "vcpkg.json": '{"name":"n"}\n'})
        res = self.pipeline(self.generators, extra_snapshot_args=["--target-rows", "1"])
        self.assertRow(res, "unassigned:vcpkg.json", status="unresolved")
        self.assertIn("unresolved:vcpkg.json", res["handoff"]["unresolved"])

    def test_manifest_is_not_covered_by_a_unit_that_failed(self) -> None:
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        res = self.pipeline(lambda tool, *_: O.GeneratorResult(tool, "1.0.0", 1))
        self.assertRow(res, f"maven:{API}", status="failed")
        self.assertRow(res, API, status="unresolved", population_gaps=["owning_unit_unresolved"])
        self.assertEqual((res["merged_sbom"]["components"], coverage(res["merged_sbom"])), ([], "unknown"))

    def test_forty_jars_a_capped_list_and_a_tree_that_is_too_big(self) -> None:
        self.commit({f"lib-{n:02}.jar": self.jar(f"lib-{n:02}", "1.0.0") for n in range(40)})
        full = self.pipeline(self.generators)
        seen = full["handoff"]["omitted_and_unknown_populations"]
        self.assertEqual((seen["targets_enumeration"], seen["targets_identity"], seen["targets_inspection"], seen["targets_omitted"]), ("complete", "complete", "partial", 0))
        self.assertEqual(full["telemetry"]["external_generator_invocations"], 40)
        self.assertEqual(len(component_purls(full["merged_sbom"])), 40)
        capped = self.pipeline(self.generators, out="capped", extra_snapshot_args=["--target-rows", "10"])
        self.assertGreater(capped["handoff"]["omitted_and_unknown_populations"]["targets_omitted"], 0)
        self.assertEqual(coverage(capped["merged_sbom"]), "incomplete")
        self.assertIn("target_enumeration_incomplete", capped["handoff"]["unresolved"])

        self.commit({"svc/package.json": package_json("svc", {"chalk": "5.3.0"}), **{f"data/log-{n:02}.txt": "line\n" for n in range(25)}})
        big = self.pipeline(self.generators, out="big", extra_snapshot_args=["--tree-size", "10"])
        self.assertEqual(big["content_stream"]["total"]["files"], 26)
        self.assertIn("content_inventory_overflow", big["handoff"]["unresolved"])
        self.assertIn("npm:svc/package.json", {u["id"] for u in O.scoped_retry(self.binary, self.repo, subtree="svc")["after"]["units"]})

    # Claims

    def one_unit(self, doc: dict, deps=(("http-core", "2.4.1"),), out: str = "out", **claims) -> dict:
        self.commit({API: pom("api", list(deps))})
        return self.pipeline(lambda tool, *_: result(tool, doc, **{"has_resolved_graph": True, **claims}), out=out)

    def test_complete_is_claimed_only_when_everything_supports_it(self) -> None:
        good = self.one_unit(resolved_bom("api:1.0.0", API_GRAPH), out="good")
        self.assertEqual((coverage(good["merged_sbom"]), subject_claims(good["merged_sbom"], API_KEY)), ("complete", ("complete", "complete")))
        self.assertEqual(good["handoff"]["unresolved"], [])
        named = next(c for c in good["merged_sbom"]["compositions"][1:] if "dependencies" in c)["dependencies"]
        self.assertEqual(len(named), 3)  # composition references do not cascade, so all three nodes are listed

        no_leaf = {k: v for k, v in API_GRAPH.items() if k != "codec-base:1.8.0"}
        incomplete, unknown = {"aggregate": "incomplete"}, {"aggregate": "unknown"}
        ref = "pkg:maven/org.example/api@1.0.0?type=jar"
        for label, doc, claims, expected in (
            ("caller does not vouch for the run", resolved_bom("api:1.0.0", API_GRAPH), {"has_resolved_graph": False}, ("unknown", "unknown")),
            ("a leaf has no recorded edges", resolved_bom("api:1.0.0", no_leaf), {}, ("complete", "incomplete")),
            ("a package is not reachable", resolved_bom("api:1.0.0", {**API_GRAPH, "loose:1.0.0": []}), {}, ("complete", "incomplete")),
            ("the report says it is incomplete", resolved_bom("api:1.0.0", API_GRAPH, compositions=[incomplete]), {}, ("incomplete", "incomplete")),
            ("one part is incomplete and another unknown", resolved_bom("api:1.0.0", API_GRAPH, compositions=[incomplete, unknown]), {}, ("incomplete", "incomplete")),
            ("the report does not know", resolved_bom("api:1.0.0", API_GRAPH, compositions=[unknown]), {}, ("unknown", "unknown")),
            ("only its relationships are incomplete", resolved_bom("api:1.0.0", API_GRAPH, compositions=[{**incomplete, "dependencies": [ref]}]), {}, ("complete", "incomplete")),
            ("only its inventory is incomplete", resolved_bom("api:1.0.0", API_GRAPH, compositions=[{**incomplete, "assemblies": [ref]}]), {}, ("incomplete", "complete")),
            ("the caller knows of a gap", resolved_bom("api:1.0.0", API_GRAPH), {"gaps": ("known_gap",)}, ("incomplete", "incomplete")),
            ("a prerequisite is unsettled", resolved_bom("api:1.0.0", API_GRAPH), {"doubts": ("open_question",)}, ("unknown", "unknown")),
        ):
            with self.subTest(label):
                doc = self.one_unit(doc, **claims)["merged_sbom"]
                self.assertEqual(subject_claims(doc, API_KEY), expected)
                self.assertNotEqual(coverage(doc), "complete")

    def test_report_that_nothing_ties_to_the_project_is_unknown(self) -> None:
        # The project declares no packages and the report has no locations, so dircue cannot tell whose it is.
        for root in ("api", "other"):
            res = self.one_unit(resolved_bom(f"{root}:1.0.0", {f"{root}:1.0.0": ["x:1.0.0"], "x:1.0.0": []}), deps=())
            self.assertRow(res, f"maven:{API}", status="handled", inventory="unknown", doubts=["subject_unconfirmed"])
        alone = self.one_unit(resolved_bom("api:1.0.0", {"api:1.0.0": []}), deps=())
        self.assertRow(alone, f"maven:{API}", status="handled")  # no packages declared and none reported is not a failure

    def test_test_and_development_packages_are_not_expected_at_runtime(self) -> None:
        test_only = pom("api", [("http-core", "2.4.1"), ("junit", "4.0.0")]).replace("<version>4.0.0</version>", "<version>4.0.0</version><scope>test</scope>")
        self.commit({API: test_only})
        for scope, inventory, gaps in (("runtime", "complete", []), ("all", "incomplete", [f"declared_package_missing:{API}:org.example:junit"])):
            with self.subTest(scope):
                res = self.pipeline(lambda tool, *_: result(tool, resolved_bom("api:1.0.0", API_GRAPH), has_resolved_graph=True, scope=scope), out=scope)
                self.assertRow(res, f"maven:{API}", observed_scope=scope, inventory=inventory, population_gaps=gaps)

    def test_missing_and_different_packages_are_known_gaps(self) -> None:
        two = (("http-core", "2.4.1"), ("cache", "3.0.0"))
        res = self.one_unit(resolved_bom("api:1.0.0", API_GRAPH), deps=two)
        self.assertRow(res, f"maven:{API}", inventory="incomplete", population_gaps=[f"declared_package_missing:{API}:org.example:cache"])
        res = self.one_unit(resolved_bom("api:1.0.0", {"api:1.0.0": ["http-core:9.9.9"], "http-core:9.9.9": []}))
        self.assertRow(res, f"maven:{API}", inventory="incomplete", population_gaps=[f"declared_version_differs:{API}:org.example:http-core"])

    def test_declaration_that_dircue_cannot_settle_is_never_complete(self) -> None:
        # Both are declared, but the report links codec-base only through http-core.
        res = self.one_unit(resolved_bom("api:1.0.0", API_GRAPH), deps=(("http-core", "2.4.1"), ("codec-base", "1.8.0")))
        self.assertRow(res, f"maven:{API}", inventory="unknown", graph="unknown", doubts=[f"declaration_undecided:{API}:org.example:codec-base"])

    def test_unestablished_route_is_never_complete(self) -> None:
        # A listed module is not in the repository, so dircue does not vouch for the unit's inputs.
        self.commit({API: pom("api", [("http-core", "2.4.1")], "<modules><module>gone</module></modules>")})
        res = self.pipeline(lambda tool, *_: result(tool, resolved_bom("api:1.0.0", API_GRAPH), has_resolved_graph=True))
        row = self.assertRow(res, f"maven:{API}", status="handled", inventory="unknown")
        self.assertTrue(any(d.startswith("route_not_established:") for d in row["doubts"]), row)
        # dircue cannot say what is missing here either, but packages are declared and the report has none.
        res = self.pipeline(lambda tool, *_: result(tool, resolved_bom("api:1.0.0", {"api:1.0.0": []}), has_resolved_graph=True), out="empty")
        self.assertEqual(self.assertRow(res, f"maven:{API}", status="failed")["attempted_generators"][0]["issues"], ["empty_components"])

    def test_bad_output_on_exit_zero_falls_through_to_the_next_tool(self) -> None:
        other = resolved_bom("other:7.0.0", {"other:7.0.0": ["thing:1.0.0"], "thing:1.0.0": []})
        good = syft_bom("/scan", [("pkg:maven/org.example/http-core@2.4.1", "/pom.xml")])
        for label, bad, issue in (
            ("another project", other, "wrong_target_output"),
            ("no packages", resolved_bom("api:1.0.0", {"api:1.0.0": []}), "empty_components"),
            ("another folder", syft_bom("/scan", [("pkg:maven/org.example/http-core@2.4.1", "/../other/pom.xml"), ("pkg:maven/org.example/x@1", "/lib/pom.xml")]), "wrong_target_output"),
            ("dangling edge", resolved_bom("api:1.0.0", API_GRAPH, dependencies=[{"ref": "nowhere", "dependsOn": []}]), "dangling_dependency_ref"),
            ("two entries for one package", resolved_bom("api:1.0.0", API_GRAPH, dependencies=[{"ref": "pkg:maven/org.example/api@1.0.0?type=jar", "dependsOn": []}] * 2), "duplicate_dependency_entry"),
            ("too new", resolved_bom("api:1.0.0", API_GRAPH, specVersion="1.7"), "spec_version_newer_than_output"),
        ):
            with self.subTest(label):
                self.commit({API: pom("api", [("http-core", "2.4.1")])})
                res = self.pipeline(lambda tool, *_: result(tool, good if tool == "syft" else bad, scan_root="services/api", has_resolved_graph=tool != "syft"))
                row = self.assertRow(res, f"maven:{API}", status="handled", generator="syft@1.0.0", inventory="incomplete")
                self.assertEqual(row["attempted_generators"][0]["issues"], [issue])
                self.assertNotIn("pkg:maven/org.example/thing@1.0.0?type=jar", component_purls(res["merged_sbom"]))

    def test_report_that_covers_a_nested_project_is_rejected(self) -> None:
        files = {"package.json": package_json("top", {"a": "1.0.0"}), "sub/package.json": package_json("sub", {"b": "1.0.0"})}
        self.commit(files)

        def invoke(tool, subject, path, *_):
            found = [("pkg:npm/a@1.0.0", "/package.json"), ("pkg:npm/b@1.0.0", "/sub/package.json")] if path == "." else [("pkg:npm/b@1.0.0", "/package.json")]
            return result(tool, syft_bom("/scan", found), scan_root="" if path == "." else path)

        res = self.pipeline(invoke, O.RunnerCapabilities())
        self.assertEqual(self.assertRow(res, "npm:package.json", status="failed")["attempted_generators"][-1]["issues"], ["includes_other_subjects"])
        self.assertRow(res, "npm:sub/package.json", status="handled")

    def test_dircue_output_is_ignored_after_a_failed_exit(self) -> None:
        script = self.dir / "fake.py"
        script.write_text("import sys\nprint('{\"reports\": []}')\nsys.exit(int(sys.argv[1]))\n", encoding="utf-8")
        for code in (0, 3):
            fake = write_launcher(self.dir, f"dircue-{code}", sys.executable, script, str(code))
            if code == 0:
                self.assertEqual(S.dircue_json(fake, ["compare"]), {"reports": []})
            else:
                for call in (lambda: S.dircue_json(fake, ["compare"]), lambda: O.capture_snapshot(fake, self.dir, self.dir / "no.json")):
                    self.assertRaises(S.DircueError, call)
                self.assertFalse((self.dir / "no.json").exists())

    def test_unusable_reports_are_refused_with_a_reason(self) -> None:
        def report(**changes) -> bytes:
            return cdx_bytes({"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1, **changes})

        one = {"type": "library", "name": "a", "bom-ref": "a"}
        for raw, issue in (
            (b" \n", "empty_output"), (b"{", "malformed_json"), (b"\xff\xfe", "malformed_json"), (b"[" * 200000, "malformed_json"), (b"[]", "not_cyclonedx"), (b'{"spdxVersion": "SPDX-2.3"}', "not_cyclonedx"),
            (report(specVersion="1.4"), "unsupported_spec_version"), (report(specVersion=1.6), "unsupported_spec_version"), (report() + b" " * S.MAX_REPORT_BYTES, "report_too_large"),
            (report(components=None), "malformed_document"), (report(components={}), "malformed_document"), (report(components=["a"]), "malformed_document"), (report(metadata=[1]), "malformed_document"), (report(dependencies=["a"]), "malformed_document"),
            (report(components=[{"type": "library"}]), "malformed_component"), (report(metadata={"component": "a"}), "malformed_component"),
            (report(components=[one, one]), "duplicate_bom_ref"), (report(components=[{**one, "components": [one]}]), "duplicate_bom_ref"), (report(components=[{**one, "bom-ref": ""}]), "empty_bom_ref"),
            (report(components=[one], dependencies=[{"ref": "a", "dependsOn": ["b"]}]), "dangling_dependency_target"), (report(components=[one], dependencies=[{"ref": "a", "provides": ["b"]}]), "dangling_dependency_target"),
        ):
            with self.subTest(issue=issue, raw=raw[:60]):
                self.assertEqual(S.validate_report(raw), (None, [issue]))
        self.assertEqual(S.validate_report(report())[0]["components"], [])
        # A wrong type anywhere the code looks is a refusal, not a crash.
        for field, bad in (("bom-ref", 5), ("version", []), ("purl", {}), ("properties", 1), ("properties", ["x"]), ("properties", [{"name": "n", "value": []}]), ("evidence", [1]), ("components", 1), ("components", [{"name": "no type"}]), ("services", ["x"]),
                           ("evidence", {"occurrences": 1}), ("evidence", {"occurrences": [{}]}), ("evidence", {"identity": 1}), ("evidence", {"identity": ["x"]})):
            for changes in ({"components": [{**one, field: bad}]}, {"metadata": {"component": {**one, field: bad}}}, {"services": [{"name": "s", field: bad}]}):
                with self.subTest(field=field, bad=bad, where=list(changes)):
                    self.assertEqual(S.validate_report(report(**changes)), (None, ["malformed_component"]))
        for section, entry in (("dependencies", {"ref": 1}), ("dependencies", {"ref": "a", "dependsOn": 42}), ("dependencies", {"ref": "a", "provides": [1]}), ("compositions", {"aggregate": 1}), ("compositions", {"aggregate": "unknown", "assemblies": 1}), ("compositions", {"aggregate": "unknown", "dependencies": [[]]})):
            with self.subTest(section=section, entry=entry):
                self.assertEqual(S.validate_report(report(components=[one], **{section: [entry]})), (None, ["malformed_document"]))
        for depth, expected in ((40, []), (60, ["malformed_document"]), (3000, ["malformed_document"])):
            nested = '{"type": "library", "name": "x", "components": [' * depth + "]}" * depth
            self.assertIn(S.validate_report(('{"bomFormat": "CycloneDX", "specVersion": "1.6", "components": [' + nested + "]}").encode())[1], (expected, ["malformed_json"] if depth == 3000 else expected))

    def test_location_must_belong_to_the_subject(self) -> None:
        def issues(location: str, **options) -> list[str]:
            return S.validate_report(cdx_bytes(syft_bom("/scan", [("pkg:nuget/a@1", location)])), **options)[1]

        # Two projects can share a directory. A lockfile there may be either's, but the other project file is not.
        shared = {"expected_paths": {"app/One.csproj"}, "foreign_paths": {"app/Two.csproj"}}
        self.assertEqual([issues(p, **shared) for p in ("app/One.csproj", "app/packages.lock.json", "app/Two.csproj")], [[], [], ["wrong_target_output"]])
        # A standalone file is only itself or what is inside it.
        jar = {"expected_paths": {"lib/a.jar"}, "same_directory": False}
        self.assertEqual([issues(p, **jar) for p in ("lib/a.jar", "lib/a.jar:inner/b.jar", "lib/b.jar")], [[], [], ["wrong_target_output"]])

    def test_static_report_with_edges_keeps_them_and_stays_unknown(self) -> None:
        # Syft can list the project itself as a package and link npm packages to it.
        self.commit({WEB: package_json("web", {"chalk": "5.3.0"}), "web/package-lock.json": package_lock("web", {"chalk": "5.3.0"})})
        doc = syft_bom("/scan", [("pkg:npm/web@1.0.0", "/package-lock.json"), ("pkg:npm/chalk@5.3.0", "/package-lock.json")])
        project, chalk = (c["bom-ref"] for c in doc["components"])
        doc["dependencies"] = [{"ref": project, "dependsOn": [chalk]}]
        res = self.pipeline(lambda tool, *_: result(tool, doc, scan_root="web"), O.RunnerCapabilities())
        self.assertRow(res, "npm:" + WEB, status="handled", generator="syft@1.0.0", inventory="unknown", graph="unknown")
        key = f"npm:{WEB};scope=runtime"
        self.assertIn({"ref": f"{key}#{project}", "dependsOn": [f"{key}#{chalk}"]}, res["merged_sbom"]["dependencies"])

    # Combining

    def test_two_projects_keep_their_own_versions_of_a_shared_dependency(self) -> None:
        self.commit({f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in ("one", "two")})
        versions = {"one": "2.0.0", "two": "1.0.0"}

        def invoke(tool, subject, path, *_):
            return result(tool, resolved_bom(f"{path}:1.0.0", {f"{path}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": [f"x:{versions[path]}"], f"x:{versions[path]}": []}), has_resolved_graph=True)

        doc = self.pipeline(invoke)["merged_sbom"]
        self.assertEqual(coverage(doc), "complete")
        edges = {d["ref"]: d["dependsOn"] for d in doc["dependencies"]}
        for name, version in versions.items():
            key = f"maven:{name}/pom.xml;scope=runtime"
            reached = {r.split("#")[1] for r in S.compute_reachable({key}, edges) if "#" in r}
            self.assertEqual(reached, {"pkg:maven/org.example/lib@1.0.0?type=jar", f"pkg:maven/org.example/x@{version}?type=jar"})

    def test_reruns_and_order_do_not_change_the_output(self) -> None:
        self.commit(self.polyglot())

        def reordered(*args) -> O.GeneratorResult:
            res = self.generators(*args)
            doc = json.loads(res.output_bytes)
            doc["components"].reverse()
            doc["dependencies"] = [{**d, "dependsOn": d["dependsOn"][::-1]} for d in doc.get("dependencies", [])[::-1]]
            res.output_bytes = cdx_bytes(doc)
            return res

        with mock.patch.dict(API_GRAPH, {"http-core:2.4.1": ["codec-base:1.8.0", "log:1.0.0"], "log:1.0.0": []}):
            first, second = self.pipeline(self.generators, out="run-a"), self.pipeline(reordered, out="run-b")
        self.assertNotEqual({r["original_report_sha256"] for r in first["handoff"]["reports"]}, {r["original_report_sha256"] for r in second["handoff"]["reports"]})
        self.assertEqual(first["handoff"]["merged_sbom_sha256"], second["handoff"]["merged_sbom_sha256"])
        self.assertEqual([r["sha256"] for r in first["handoff"]["reports"]], [r["sha256"] for r in second["handoff"]["reports"]])

    def test_nothing_is_lost_when_reports_are_combined(self) -> None:
        extra = {
            "services": [{"bom-ref": "svc", "name": "orders", "endpoints": ["https://orders.example.test"]}],
            "annotations": [{"subjects": ["pkg:maven/org.example/api@1.0.0?type=jar"], "annotator": {"individual": {"name": "n"}}, "timestamp": "2026-01-01T00:00:00Z", "text": "t"}],
        }
        doc = resolved_bom("api:1.0.0", API_GRAPH, **extra)
        library = doc["components"][0]
        library.update(scope="optional", licenses=[{"license": {"id": "MIT"}}], cpe="cpe:2.3:a:example:codec:1.8.0:*:*:*:*:*:*:*", hashes=[{"alg": "SHA-256", "content": "ab" * 32}], components=[{"type": "library", "name": "shaded", "version": "1", "bom-ref": "inner"}])
        library["evidence"] = {"identity": [{"field": "purl", "tools": ["a-tool-in-metadata"]}]}
        doc["dependencies"][0]["provides"] = [library["bom-ref"]]
        doc["dependencies"].append({"ref": "svc", "dependsOn": ["pkg:maven/org.example/api@1.0.0?type=jar"]})
        merged = self.one_unit(doc)["merged_sbom"]
        self.assertEqual(S.document_problems(merged), [])
        kept = next(c for c in merged["components"] if c["name"] == "codec-base")
        for name in ("scope", "licenses", "cpe", "hashes", "purl", "version"):
            self.assertEqual(kept[name], library[name])
        self.assertEqual(kept["components"][0]["bom-ref"], f"{API_KEY}#inner")
        self.assertEqual(kept["purl"], library["purl"])  # a package URL that equals a bom-ref is not a reference
        self.assertEqual(merged["services"][0]["bom-ref"], f"{API_KEY}#svc")
        self.assertIn({"ref": f"{API_KEY}#svc", "dependsOn": [API_KEY]}, merged["dependencies"])
        root = next(c for c in merged["components"] if c["bom-ref"] == API_KEY)
        dropped = {p["value"] for p in root["properties"] if p["name"] == S.PROPERTY + "not-carried"}
        self.assertEqual(dropped, {"annotations", "evidence.identity.tools"})

    def test_each_report_keeps_its_own_record_of_the_same_package(self) -> None:
        base = {"type": "library", "name": "openssl", "version": "3.0.2", "bom-ref": "p"}
        first = {**base, "purl": "pkg:deb/debian/openssl@3.0.2?arch=amd64&distro=debian-12", "scope": "optional", "hashes": [{"alg": "SHA-256", "content": "a" * 64}]}
        second = {**base, "purl": "pkg:deb/debian/openssl@3.0.2?arch=arm64&distro=debian-11", "scope": "required", "hashes": [{"alg": "SHA-256", "content": "b" * 64}]}
        slices = [{"doc": {"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1, "components": [c]}, "report_sha256": "0" * 64, "tool": "t", "tool_version": "1", "subject_id": n} for n, c in (("a", first), ("b", second))]
        doc = O.merge_cyclonedx_slices(slices)[0]
        kept = {(c["purl"], c["scope"], c["hashes"][0]["content"]) for c in doc["components"] if c.get("purl")}
        self.assertEqual(kept, {(c["purl"], c["scope"], c["hashes"][0]["content"]) for c in (first, second)})
        self.assertEqual(json.dumps(doc), json.dumps(O.merge_cyclonedx_slices(slices[::-1])[0]))
        with self.assertRaisesRegex(ValueError, "same subject"):
            O.merge_cyclonedx_slices([slices[0], slices[0]])
        with self.assertRaisesRegex(ValueError, "cannot relabel"):
            O.merge_cyclonedx_slices(slices, spec_version="1.5")

    def test_components_without_a_bom_ref_survive(self) -> None:
        doc = syft_bom("/scan", [("pkg:maven/org.example/http-core@2.4.1", "/pom.xml"), ("pkg:maven/org.example/b@1", "/pom.xml")])
        doc["components"].append(dict(doc["components"][1]))  # the same package listed twice
        for component in doc["components"]:
            del component["bom-ref"]
        merged = self.one_unit(doc, scan_root="services/api", has_resolved_graph=False)["merged_sbom"]
        self.assertEqual(sorted(c["purl"] for c in merged["components"] if c.get("purl")), ["pkg:maven/org.example/b@1"] * 2 + ["pkg:maven/org.example/http-core@2.4.1"])
        self.assertEqual(S.document_problems(merged), [])
        self.assertEqual({c["name"] for c in merged["components"] if not c.get("purl")}, {f"maven:{API}"})  # not the scanned path

    def test_paths_are_repository_relative_or_absent(self) -> None:
        self.assertEqual([S.clean_path(p) for p in ("./a/b", "a//b", ".web/x", "/etc/passwd", "../x", "a/../../x", "C:/x", "\\\\host\\x", "")], ["a/b", "a/b", ".web/x"] + [None] * 6)
        for location, expected, issues in (("web/package-lock.json", "web/package.json", []), ("web/pom.xml", ".web/pom.xml", ["wrong_target_output"]), ("web2/pom.xml", "web/pom.xml", ["wrong_target_output"])):
            located = syft_bom("/scan", [("pkg:npm/a@1", location)])
            self.assertEqual(S.validate_report(cdx_bytes(located), expected_paths={expected})[1], issues)
        doc = syft_bom("/tmp/build-123/services/api", [("pkg:maven/org.example/http-core@2.4.1", "/pom.xml"), ("pkg:maven/org.example/b@1", "/../../secret/x")])
        merged = self.one_unit(doc, scan_root="services/api", checkout="/tmp/build-123", has_resolved_graph=False)["merged_sbom"]
        text = json.dumps(merged)
        self.assertNotIn("/tmp/", text)
        self.assertNotIn("secret", text)
        self.assertEqual(next(c for c in merged["components"] if c["name"] == "http-core")["evidence"]["occurrences"], [{"location": API}])

    def test_combined_file_that_is_too_big_to_audit_is_unknown(self) -> None:
        names = ("one", "two")
        self.commit({f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in names})
        # Enough rows for either report alone but not for both together.
        for name, limits, each in (("rows", ("--max-rows", "12"), "complete"), ("components", ("--max-components", "4"), "complete"), ("either", ("--max-rows", "5"), "unknown")):
            with self.subTest(name), mock.patch.object(S, "RECONCILE_LIMITS", limits):
                res = self.pipeline(lambda tool, subject, path, *_: result(tool, resolved_bom(f"{path}:1.0.0", {f"{path}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}), has_resolved_graph=True), out=name)
                self.assertEqual(res["handoff"]["unresolved"], ["combined_audit_limit_reached"])
                self.assertEqual(coverage(res["merged_sbom"]), "unknown")
                for n in names:
                    self.assertEqual(subject_claims(res["merged_sbom"], f"maven:{n}/pom.xml;scope=runtime"), (each, each))

    def test_package_that_disappears_from_the_combined_file_is_reported(self) -> None:
        path = self.snapshot({API: pom("api", [("http-core", "2.4.1")])}, "snapshot")
        seen = {"unit_id": f"maven:{API}", "member_id": API, "key": "org.example:http-core", "presence": "present"}
        piece = S.make_slice(S.Subject(f"maven:{API}", members=(API,)), resolved_bom("api:1.0.0", {"api:1.0.0": []}), result("t", {}))
        done = S.assemble(self.binary, path, [piece], [], self.dir / "o.json", self.dir / "b.json", {piece.subject.key: S.Check(rows=[seen])})
        self.assertEqual(done.gaps, [f"lost_in_combined_document:maven:{API}:{API}:org.example:http-core"])
        self.assertEqual(coverage(json.loads((self.dir / "o.json").read_text(encoding="utf-8"))), "incomplete")

    def test_everything_a_snapshot_did_not_see_is_disclosed(self) -> None:
        def gaps(units: dict | None = None, coverage: dict | None = None, **rest) -> list[str]:
            return S.population_gaps({"map": {"resolution_units": {"inventory_complete": True, **(units or {})}}, "targets": {"coverage": {"enumeration": "complete", **(coverage or {})}}, **rest})

        self.assertEqual(gaps(), [])
        self.assertEqual(S.population_gaps({}), ["unit_inventory_incomplete", "target_enumeration_incomplete"])
        self.assertEqual(gaps({"inventory_complete": False, "omitted_manifests": 2}), ["unit_inventory_incomplete", "manifests_omitted:2"])
        self.assertEqual(gaps(None, {"enumeration": "partial", "omitted": 3}), ["target_enumeration_incomplete", "targets_omitted:3"])
        self.assertEqual(gaps(content={"overflow": True}), ["content_inventory_overflow"])
        for seen in (gaps(selection={"ancestor_inputs_uninspected": True}), gaps({"units": [{"id": "u", "reason_codes": ["git_subtree_ancestor_inputs_uninspected"]}]})):
            self.assertEqual(seen, ["ancestor_inputs_uninspected"])

    def test_plain_directory_is_unknown_and_not_incomplete(self) -> None:
        # Its files can change during the scan, and dircue cannot see whether a folder above it configures the build.
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        res = self.pipeline(lambda tool, *_: result(tool, resolved_bom("api:1.0.0", API_GRAPH), has_resolved_graph=True), source="directory")
        self.assertEqual((coverage(res["merged_sbom"]), res["handoff"]["unresolved"]), ("unknown", ["ancestor_inputs_uninspected"]))
        self.assertRow(res, f"maven:{API}", status="handled", inventory="unknown", population_gaps=[], doubts=["route_not_established:source_binding"])

    def test_paths_of_this_machine_are_removed_and_urls_are_left_alone(self) -> None:
        hide = S._path_hider("/src", "/home/ci")
        for text, expected in (
            ("/src/api/pom.xml", "api/pom.xml"), ("/src", "."), ("file:///src/a", "file://a"), ("dir:/src/a", "dir:a"), ("\\src\\a", "a"), ("/home/ci/.m2/x.jar", "~/.m2/x.jar"), ("/home/ci", "~"), ("a /src/b /src/c", "a b c"),
            ("https://example.test/src/a", "https://example.test/src/a"), ("/srcs/a", "/srcs/a"), ("lib/src/a", "lib/src/a"), ("/home/cinema/x", "/home/cinema/x"),
        ):
            self.assertEqual(hide(text), expected)
        windows = S._path_hider("C:/work/source-1", "C:\\Users\\ci")
        self.assertEqual([windows(t) for t in ("C:\\work\\source-1\\a\\b.cs", "C:/work/source-1/a", "C:\\Users\\ci\\.nuget\\x", "C:/Users/ci/x")], ["a\\b.cs", "a", "~/.nuget\\x", "~/x"])
        self.assertEqual(S._path_hider("", "/")("/a/b"), "/a/b")
        doc = resolved_bom("api:1.0.0", API_GRAPH)
        doc["components"][0].update(properties=[{"name": "SrcFile", "value": "/home/ci/.m2/codec.pom"}], description="built in /src/api")
        doc["components"].append({"type": "file", "name": "extra", "bom-ref": "/src/api/extra"})
        text = json.dumps(self.one_unit(doc, checkout="/src", home="/home/ci")["merged_sbom"])
        self.assertNotIn("/home/ci", text)
        self.assertNotRegex(text, r"(?<![\w.])/src")

    # Running commands

    def stub_runner(self, tool: str, descriptor: str, files: dict, plan: dict, **options) -> tuple[O.CommandRunner, Path, list[str]]:
        self.commit(files)
        snapshot = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "snapshot.json")[1])
        script, plan_path, log = self.dir / "stub.py", self.dir / "plan.json", self.dir / "calls.json"
        script.write_text(STUB, encoding="utf-8")
        plan_path.write_text(json.dumps({"log": str(log), **plan}), encoding="utf-8")
        command = [sys.executable, str(script), str(plan_path)]
        return O.CommandRunner(self.repo, snapshot, DESCRIPTORS / descriptor, self.dir / "work", commands={tool: command}, **options), log, command

    def test_static_command_reads_the_profiled_tree_and_skips_nested_projects(self) -> None:
        files = {"package.json": package_json("top", {"a": "1.0.0"}), "sub/package.json": package_json("sub", {"b": "1.0.0"})}
        plan = {"doc": syft_bom("@CWD@", [("pkg:npm/a@1.0.0", "/package.json")]), "read": ["package.json"]}
        os.environ["EXAMPLE_TOKEN"] = "do-not-pass"
        self.addCleanup(os.environ.pop, "EXAMPLE_TOKEN")
        runner, log, _ = self.stub_runner("syft", "tier1-syft.json", files, plan)
        (self.repo / "package.json").write_text("edited after the snapshot", encoding="utf-8")
        (self.repo / "untracked.lock").write_text("x", encoding="utf-8")
        res = runner("syft", "npm:package.json", ".", "npm", "unit")
        self.assertEqual((res.exit_code, res.tool_version, res.has_resolved_graph), (0, "1.58.0", False))
        self.assertEqual(res.home, os.path.expanduser("~"))
        call = json.loads(log.read_text())[0]
        self.assertEqual(call["args"][:5], ["scan", f"dir:{call['cwd']}", "--base-path", call["cwd"], "-o"])
        self.assertTrue(call["args"][5].startswith("cyclonedx-json@1.6="))
        self.assertEqual(call["args"][6:], ["--exclude", "./sub/**"])
        self.assertEqual((call["tree"], call["text"]["package.json"]), (["package.json", "sub/package.json"], files["package.json"]))
        self.assertNotIn("EXAMPLE_TOKEN", call["env"])
        self.assertNotIn("left-behind.txt", git_files(self.repo))

    def test_build_command_gets_its_own_copy_and_may_choose_the_file_name(self) -> None:
        runner, log, _ = self.stub_runner("cyclonedx-maven-plugin", "tier2-build-aware.json", {API: pom("api", [("http-core", "2.4.1")])}, {"doc": resolved_bom("api:1.0.0", API_GRAPH), "directory": True})
        results = [runner("cyclonedx-maven-plugin", f"maven:{API}", "services/api", "maven", "unit") for _ in range(2)]
        self.assertEqual([(r.exit_code, r.has_resolved_graph) for r in results], [(0, True)] * 2)
        calls = json.loads(log.read_text())
        self.assertEqual([c["tree"] for c in calls], [[API]] * 2)  # the first run's files are not there for the second
        self.assertIn("-DoutputName=bom", calls[0]["args"])
        # Nor can a later scan see what a build left behind, or the other way round.
        runner.commands["syft"], runner.templates = runner.commands["cyclonedx-maven-plugin"], json.loads(ALL_TIERS.read_text())["descriptors"]
        for tool in ("syft", "cyclonedx-maven-plugin"):
            self.assertEqual(runner(tool, f"maven:{API}", "services/api", "maven", "unit").exit_code, 0)
        self.assertEqual([c["tree"] for c in json.loads(log.read_text())], [[API]] * 4)
        self.assertTrue(any(a.startswith("-DoutputDirectory=") and "report-" in a for a in calls[0]["args"]))

    def test_export_is_the_profiled_tree_from_any_starting_point(self) -> None:
        files = {"svc/web/package.json": package_json("web", {"a": "1.0.0"}), "svc/with space/\u00fc.txt": "one\ntwo\n", "top.txt": "x\n"}
        self.commit(files)
        git(self.repo, "config", "core.autocrlf", "true")
        git(self.dir, "clone", "--quiet", "--bare", str(self.repo), str(self.dir / "bare"))
        inside = {n.removeprefix("svc/"): d.encode() for n, d in files.items() if n.startswith("svc/")}
        for name, root, expected in (("whole", self.repo, {n: d.encode() for n, d in files.items()}), ("subdirectory", self.repo / "svc", inside), ("bare", self.dir / "bare", {n: d.encode() for n, d in files.items()})):
            with self.subTest(name):
                snapshot = json.loads(O.capture_snapshot(self.binary, root, self.dir / f"{name}.json")[1])
                checkout = O.CommandRunner(root, snapshot, ALL_TIERS, self.dir / name)._export()
                self.assertEqual({p.relative_to(checkout).as_posix(): p.read_bytes() for p in checkout.rglob("*") if p.is_file()}, expected)

    def test_command_failures_are_reported_not_raised(self) -> None:
        files = {API: pom("api", [("http-core", "2.4.1")])}
        for plan, options, code, words in (({"exit": 9, "doc": {}}, {}, 9, ""), ({}, {}, 1, "expected one report file"), ({"sleep": 30}, {"timeout": 1}, 124, "timed out")):
            with self.subTest(words):
                runner, _, _ = self.stub_runner("syft", "tier1-syft.json", files, plan, **options)
                res = runner("syft", f"maven:{API}", "services/api", "maven", "unit")
                self.assertEqual((res.exit_code, res.output_bytes), (code, b""))
                self.assertIn(words, res.error)
        # What the command started is stopped with it.
        orphan = self.dir / "orphan.txt"
        runner, _, _ = self.stub_runner("syft", "tier1-syft.json", files, {"sleep": 30, "child": str(orphan)}, timeout=1.5)
        self.assertEqual(runner("syft", "x", ".", "maven", "unit").exit_code, 124)
        time.sleep(3)
        self.assertFalse(orphan.exists())
        runner, _, _ = self.stub_runner("syft", "tier1-syft.json", files, {"doc": {"text": "x" * 100}})
        with mock.patch.object(O, "MAX_REPORT_BYTES", 50):
            self.assertIn("larger than", runner("syft", "x", ".", "maven", "unit").error)
        runner.commands = {"syft": ["no-such-program"]}
        self.assertEqual(runner("syft", "x", ".", "maven", "unit").exit_code, 127)

    def test_command_line_from_checkout_to_bundle(self) -> None:
        # Under --base-path {source}, Syft writes paths relative to the repository root.
        self.stub_runner("syft", "tier1-syft.json", {API: pom("api", [("http-core", "2.4.1")])}, {"doc": syft_bom("@CWD@/services/api", [("pkg:maven/org.example/http-core@2.4.1", "/" + API)], annotations=[]) | {"services": [{"name": "s", "description": "read from @HOME@/settings"}]}})
        launcher = write_launcher(self.dir, "syft", sys.executable, self.dir / "stub.py", self.dir / "plan.json")
        args = ["--dircue", str(self.binary), "--out", str(self.dir / "out"), "--tool", f"syft={launcher}", "--name", "example"]
        text = io.StringIO()
        with redirect_stdout(text):
            code = O.main([*args, str(self.repo)])
            strict = O.main([*args, "--require-complete", str(self.repo)])
        self.assertEqual((code, strict), (0, 3))
        doc = json.loads((self.dir / "out" / "merged.cdx.json").read_text(encoding="utf-8"))
        self.assertEqual(doc["metadata"]["component"]["name"], "example")
        self.assertEqual(component_purls(doc), {"pkg:maven/org.example/http-core@2.4.1"})
        self.assertEqual([c["evidence"]["occurrences"] for c in doc["components"] if c.get("purl")], [[{"location": API}]])
        self.assertNotIn(str(self.dir), json.dumps(doc))
        self.assertEqual(doc["services"][0]["description"], "read from ~/settings")

    # Saved evidence

    def test_bundle_works_without_the_checkout_and_detects_changes(self) -> None:
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        contexts = self.dir / "contexts.json"
        contexts.write_text(json.dumps([{"kind": "unit", "id": f"maven:{API}", "scope": "runtime", "sha256": "1" * 64}]), encoding="utf-8")
        res = self.pipeline(self.generators, context_file=contexts)
        self.assertEqual(json.loads((self.dir / "out" / "bindings.json").read_text())[0]["context_sha256"], "1" * 64)
        remove_tree(self.repo)
        contexts.unlink()
        moved = (self.dir / "out").rename(self.dir / "moved")
        self.assertEqual(O.audit_bundle(self.binary, moved)["summary"]["unique_matches"], 1)
        text = (moved / O.BUNDLE).read_text(encoding="utf-8")
        self.assertNotIn(str(self.dir), text)
        self.assertNotIn("elapsed", text)
        for path in ("snapshot.json", "bindings.json", "merged.cdx.json", res["handoff"]["reports"][0]["path"]):
            original = (moved / path).read_bytes()
            (moved / path).write_bytes(original + b" ")
            with self.assertRaisesRegex(ValueError, re.escape(path)):
                O.read_bundle(moved)
            (moved / path).write_bytes(original)

    def test_osv_scanner_resolves_maven_without_java_sdk_or_build_execution(self) -> None:
        files = {API: pom("api", [("http-core", "2.4.1")])}
        # Simulate real osv-scanner v2.8.1 output: exit 1 (vulns found), CycloneDX 1.7,
        # absolute-without-slash location, Maven group:artifact in name, flat transitive list.
        osv_doc = {
            "bomFormat": "CycloneDX",
            "specVersion": "1.7",
            "version": 1,
            "components": [
                {
                    "bom-ref": "osv-direct",
                    "type": "library",
                    "name": "org.example:http-core",
                    "version": "2.4.1",
                    "purl": "pkg:maven/org.example/http-core@2.4.1",
                    "evidence": {"occurrences": [{"location": "@CWD_NO_SLASH@/" + API}]},
                },
                {
                    "bom-ref": "osv-trans",
                    "type": "library",
                    "name": "org.example:codec-base",
                    "version": "1.8.0",
                    "purl": "pkg:maven/org.example/codec-base@1.8.0",
                    "evidence": {"occurrences": [{"location": "@CWD_NO_SLASH@/" + API}]},
                },
            ],
        }
        self.commit(files)
        snapshot = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "snap-osv.json")[1])
        script = self.dir / "osv_stub.py"
        script.write_text(
            "import json, pathlib, sys\n"
            "args = sys.argv[1:]\n"
            "out = pathlib.Path(args[args.index('--output-file') + 1])\n"
            "cwd_no_slash = pathlib.Path.cwd().as_posix().lstrip('/')\n"
            "raw = pathlib.Path(sys.argv[1]).read_text().replace('@CWD_NO_SLASH@', cwd_no_slash)\n"
            "out.write_text(raw, encoding='utf-8')\n"
            "sys.exit(1)\n",
            encoding="utf-8",
        )
        doc_path = self.dir / "osv-doc.json"
        doc_path.write_text(json.dumps(osv_doc), encoding="utf-8")
        # Pass doc_path as first arg, then descriptor argv follows.
        launcher = write_launcher(self.dir, "osv-scanner", sys.executable, script, doc_path)
        caps = O.RunnerCapabilities(tools={"osv-scanner", "syft"}, sdks=set(), allow_build_execution=False)
        # Under spec_version 1.7: runs osv-scanner with NO Java SDK and NO build execution, handles exit 1!
        # Because the stronger graph-resolving Maven plugin was unavailable, graph stays incomplete (never complete).
        res = O.run_pipeline(
            self.binary, self.repo, self.dir / "out-17", ALL_TIERS, caps,
            spec_version="1.7", commands={"osv-scanner": [str(launcher)]},
        )
        self.assertRow(res, f"maven:{API}", status="handled", generator="osv-scanner@2.8.1", graph="incomplete", population_gaps=["tool_unavailable"])
        self.assertEqual(
            component_purls(res["merged_sbom"]),
            {"pkg:maven/org.example/http-core@2.4.1", "pkg:maven/org.example/codec-base@1.8.0"},
        )
        # Combined document has a root dependency entry while osv-scanner emits a flat inventory,
        # so direct presence and attribution succeed cleanly while direct_edge remains unknown.
        comp_row = res["reconciliation"]["reports"][0]["comparisons"][0]
        self.assertEqual((comp_row["presence"], comp_row["attribution"], comp_row["observed_version"], comp_row["direct_edge"]), ("present", "attributed", "2.4.1", "unknown"))
        # The per-unit subject SBOM (no dependencies array) reconciles directly to supported_match.
        subj_path = self.dir / "out-17" / res["handoff"]["reports"][0]["path"]
        snap_path = self.dir / "out-17" / "snapshot.json"
        bpath = self.dir / "out-17" / "subj-bind.json"
        bpath.write_text(json.dumps([{
            "report_sha256": S.sha256_bytes(subj_path.read_bytes()),
            "snapshot_sha256": S.sha256_bytes(snap_path.read_bytes()),
            "member_id": API,
            "scope": "runtime",
            "coverage": "complete",
        }]), encoding="utf-8")
        subj_rec = S.reconcile(self.binary, snap_path, [("cyclonedx-json", subj_path)], bpath)
        self.assertEqual(subj_rec["reports"][0]["comparisons"][0]["status"], "supported_match")
        # Under spec_version 1.6: refuses silent 1.7 -> 1.6 relabeling cleanly.
        planner16 = O.Planner(snapshot, O.route_snapshot(self.binary, self.dir / "snap-osv.json", ALL_TIERS), caps, spec_version="1.6")
        self.assertEqual(planner16.refusal(f"maven:{API}", "osv-scanner"), "output_newer_than_target_spec")

    def test_output_directory_must_not_overlap_repository(self) -> None:
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        for bad_out in (self.repo, self.repo / "sbom-out", self.repo.parent):
            with self.subTest(bad_out=bad_out.name):
                with self.assertRaisesRegex(ValueError, "outside the repository"):
                    O.run_pipeline(self.binary, self.repo, bad_out, ALL_TIERS, O.RunnerCapabilities())

    def test_version_specific_component_types_and_aggregate_enum_are_enforced(self) -> None:
        crypto = {"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1, "components": [{"type": "cryptographic-asset", "name": "aes", "bom-ref": "c"}]}
        self.assertEqual(S.validate_report(cdx_bytes(crypto)), (None, ["malformed_component"]))
        crypto["specVersion"] = "1.6"
        self.assertIsNotNone(S.validate_report(cdx_bytes(crypto))[0])
        bad_agg = {"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1, "components": [], "compositions": [{"aggregate": "not_a_real_aggregate"}]}
        self.assertEqual(S.validate_report(cdx_bytes(bad_agg)), (None, ["malformed_document"]))

    def test_reference_files_reconcile_and_state_their_origin(self) -> None:
        folder = HERE / "pinned-outputs"
        prov = json.loads((folder / "provenance.json").read_text(encoding="utf-8"))
        self.assertEqual(prov["schema"], "dircue-example-provenance-v2")
        entries = {e["file"]: e for e in prov["artifacts"]}
        self.assertTrue(all(e["origin"].startswith("tool-output") for e in entries.values()))
        demo = HERE / "fixtures" / "polyglot-demo"
        multi = REPO / "tests" / "syft-oracle" / "fixtures" / "multi"

        for name, kind, source, members, scope, root_name in (
            ("cyclonedx-gomod-1.12.0-orders.cdx.json", "cyclonedx-json", demo, ["cmd/orders/go.mod"], "all", None),
            ("syft-1.58.0-web.cdx.json", "cyclonedx-json", demo, ["web/package.json"], "runtime", "orders-web"),
            ("osv-scanner-2.8.1-api.cdx.json", "cyclonedx-json", demo, ["services/api/pom.xml"], "runtime", None),
            ("multi.syft.json", "syft-json", multi, ["backend/requirements.txt", "frontend/package.json"], "runtime", None),
        ):
            with self.subTest(name):
                entry = entries[name]
                art_path = REPO / entry["path"]
                raw = art_path.read_bytes()
                self.assertEqual(S.sha256_bytes(raw), entry["sha256"])
                self.assertTrue(entry["fixture_files"], "every pinned output must pin its source fixture hashes")
                for fixture, digest in entry["fixture_files"].items():
                    self.assertEqual(S.sha256_bytes((REPO / fixture).read_bytes()), digest)
                if kind == "cyclonedx-json":
                    parsed, issues = S.validate_report(raw)
                    self.assertIsNotNone(parsed, issues)
                    self.assertEqual(parsed["specVersion"], entry["spec_version"])
                    if os.environ.get("CYCLONEDX_SCHEMAS"):
                        schema = json.loads((Path(os.environ["CYCLONEDX_SCHEMAS"]) / f"bom-{entry['spec_version']}.schema.json").read_text(encoding="utf-8"))
                        self.assertEqual(schema_errors(parsed, schema, schema), [])
                snap = self.dir / f"snap-{name}.json"
                O.capture_snapshot(self.binary, source, snap, source="directory")
                rows = [{"report_sha256": S.sha256_bytes(raw), "snapshot_sha256": S.sha256_bytes(snap.read_bytes()), "member_id": m, "scope": scope, "coverage": "complete"} for m in members]
                if kind == "cyclonedx-json":
                    doc = json.loads(raw)
                    if root_name:
                        ref = next(c["bom-ref"] for c in doc["components"] if c.get("name") == root_name)
                        rows[0]["root_ref_sha256"] = S.sha256_text(ref)
                    elif (doc.get("metadata") or {}).get("component", {}).get("bom-ref"):
                        rows[0]["root_ref_sha256"] = S.sha256_text(doc["metadata"]["component"]["bom-ref"])
                bpath = self.dir / f"bind-{name}.json"
                bpath.write_text(json.dumps(rows), encoding="utf-8")
                report = S.reconcile(self.binary, snap, [(kind, art_path)], bpath)["reports"][0]
                self.assertIn("supported_match", {c["status"] for c in report["comparisons"]})

    @unittest.skipUnless(os.environ.get("CYCLONEDX_SCHEMAS"), "CYCLONEDX_SCHEMAS is not set")
    def test_output_matches_the_official_schema(self) -> None:
        self.commit(self.polyglot())
        res = self.pipeline(self.generators, timestamp="2026-01-01T00:00:00Z")
        docs = [self.dir / "out" / "merged.cdx.json", *(self.dir / "out" / "subjects").iterdir()]
        schema = json.loads((Path(os.environ["CYCLONEDX_SCHEMAS"]) / "bom-1.6.schema.json").read_text(encoding="utf-8"))
        self.assertGreater(len(docs), len(res["handoff"]["reports"]))
        for path in docs:
            self.assertEqual(schema_errors(json.loads(path.read_text(encoding="utf-8")), schema, schema), [], path.name)
        self.assertTrue(schema_errors({"bomFormat": "CycloneDX", "specVersion": "1.6", "components": [{"name": "no type"}]}, schema, schema))


def git_files(repo: Path) -> set[str]:
    return {p.name for p in repo.iterdir()}


def schema_errors(value, schema, whole, path="$") -> list[str]:
    """Enough of JSON Schema draft 7 for the CycloneDX schema. References to its SPDX and signature files are skipped."""
    if schema is True or not isinstance(schema, dict):
        return []
    if "$ref" in schema:
        if not schema["$ref"].startswith("#/"):
            return []
        target = whole
        for part in schema["$ref"][2:].split("/"):
            target = target[part]
        return schema_errors(value, target, whole, path)
    kinds = {"object": dict, "array": list, "string": str, "boolean": bool, "integer": int, "number": (int, float)}
    wanted = schema.get("type")
    if wanted and not any(isinstance(value, kinds[k]) and (k in ("boolean",) or not isinstance(value, bool)) for k in ([wanted] if isinstance(wanted, str) else wanted) if k in kinds):
        return [f"{path}: expected {wanted}"]
    errors = []
    if "enum" in schema and value not in schema["enum"] or "const" in schema and value != schema["const"]:
        errors.append(f"{path}: {value!r} is not allowed")
    if isinstance(value, str) and (len(value) < schema.get("minLength", 0) or "pattern" in schema and not re.search(schema["pattern"], value)):
        errors.append(f"{path}: {value!r} has the wrong form")
    if isinstance(value, list):
        if schema.get("uniqueItems") and len({json.dumps(v, sort_keys=True) for v in value}) != len(value):
            errors.append(f"{path}: items repeat")
        for n, item in enumerate(value):
            errors += schema_errors(item, schema.get("items", True), whole, f"{path}[{n}]")
    if isinstance(value, dict):
        known = schema.get("properties", {})
        errors += [f"{path}: {name} is missing" for name in schema.get("required", []) if name not in value]
        if schema.get("additionalProperties") is False:
            errors += [f"{path}: {name} is not allowed" for name in value if name not in known and not any(re.search(p, name) for p in schema.get("patternProperties", {}))]
        for name, item in value.items():
            errors += schema_errors(item, known.get(name, True), whole, f"{path}.{name}")
    for part in schema.get("allOf", []):
        errors += schema_errors(value, part, whole, path)
    for name in ("anyOf", "oneOf"):
        if name in schema and all(schema_errors(value, part, whole, path) for part in schema[name]):
            errors.append(f"{path}: matches no {name} choice")
    return errors


if __name__ == "__main__":
    unittest.main()
