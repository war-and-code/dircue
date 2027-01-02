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
    reachable_purl_edges, remove_tree, resolved_bom, result, subject_claims, syft_bom, validate_official_cyclonedx, write_launcher,
)

API, WEB = "services/api/pom.xml", "web/package.json"
API_KEY = f"maven:{API};scope=runtime"
API_GRAPH = {"api:1.0.0": ["http-core:2.4.1"], "http-core:2.4.1": ["codec-base:1.8.0"], "codec-base:1.8.0": []}

# Stands in for a generator. It records how it was called and writes whatever the test asks for.
STUB = '''
import json, os, pathlib, subprocess, sys, time
plan = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
args = sys.argv[2:]
log = pathlib.Path(plan["log"])
src = None
for i, a in enumerate(args):
    if a == "--base-path" and i + 1 < len(args):
        src = pathlib.Path(args[i + 1])
        break
    if a == "--file" and i + 1 < len(args):
        p = pathlib.Path(args[i + 1])
        for parent in p.parents:
            if parent.name.startswith("tree-"):
                src = parent
                break
        if src is None:
            src = p.parent
        break
    if a.startswith("dir:"):
        src = pathlib.Path(a[4:])
if src is None:
    src = pathlib.Path.cwd()
tree = sorted(p.relative_to(src).as_posix() for p in src.rglob("*") if p.is_file()) if src.exists() else []
calls = json.loads(log.read_text(encoding="utf-8")) if log.exists() else []
env_dump = {k: os.environ[k] for k in sorted(os.environ)}
log.write_text(json.dumps(calls + [{
    "args": args, "cwd": os.getcwd(), "src": str(src), "home": os.environ.get("HOME", ""),
    "tree": tree, "env": sorted(os.environ), "env_map": env_dump,
    "text": {n: (src / n).read_text(encoding="utf-8") for n in plan.get("read", []) if (src / n).is_file()},
}]), encoding="utf-8")
if "child" in plan:
    subprocess.Popen([sys.executable, "-c", "import pathlib, sys, time; time.sleep(3); pathlib.Path(sys.argv[1]).write_text('x')", plan["child"]])
time.sleep(plan.get("sleep", 0))
(src / "left-behind.txt").write_text("x", encoding="utf-8")
out = pathlib.Path(next(a for a in args if "report-" in a).split("=")[-1])
if plan.get("directory"):
    out.mkdir(); out = out / "bom.json"
if "doc" in plan:
    out.write_text(json.dumps(plan["doc"]).replace("@CWD@", src.as_posix()).replace("@HOME@", pathlib.Path(os.environ.get("HOME", "")).as_posix()), encoding="utf-8")
sys.exit(plan.get("exit", 0))
'''


class PipelineTest(ExampleTest):
    def polyglot(self) -> dict[str, str | bytes]:
        return {
            API: pom("api", [("http-core", "2.4.1")]), WEB: package_json("web", {"chalk": "5.3.0"}), "web/package-lock.json": package_lock("web", {"chalk": "5.3.0"}),
            "examples/demo/package.json": package_json("demo", {"left-pad": "1.3.0"}), "Dockerfile": "FROM scratch\nCOPY vendor/helper.jar /app/\n",
            "zz/yarn.lock": "# yarn lockfile v1\n", "vendor/helper.jar": self.jar("helper", "1.0.0"), "vendor/bundle.zip": archive("nested/embedded.jar"),
        }

    def generators(self, tool: str, subject: str, path: str, ecosystem: str, kind: str) -> O.GeneratorResult:
        if kind != "unit":
            name = Path(path).stem
            found = [(f"pkg:maven/org.example/{name}@1.0.0", "/" + Path(path).name)]
            if path.endswith("bundle.zip"):
                found.append(("pkg:maven/org.example/embedded@1.0.0", "/" + Path(path).name + ":nested/embedded.jar"))
            return result(tool, syft_bom(path, found), scope="all", scan_root=str(Path(path).parent.as_posix()))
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
        maven = next(d for d in descriptors if d["tool"] == "cyclonedx-maven-plugin")
        self.assertIn("-Dmaven.repo.local=/cache/m2", maven["argv"])
        self.assertIn("-Dcyclonedx.skipNotDeployed=false", maven["argv"])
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
        for n, (change, gap) in enumerate((({"sdks": {"go"}}, "missing_sdk:java"), ({"private_feeds_accessible": False}, "private_feed_unavailable"), ({"allow_build_execution": False}, "build_execution_not_allowed"))):
            with self.subTest(gap):
                used = []

                def invoke(tool, *args):
                    used.append(tool)
                    return result(tool, syft_bom("/scan", [("pkg:maven/org.example/core@1.0.0", "/pom.xml")]), scan_root="app", has_resolved_graph=True)

                res = self.pipeline(invoke, build_runner(**{"private_feeds_accessible": True, **change}), out=f"limit-{n}")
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
        self.assertRow(res, "zz/yarn.lock", status="unresolved")
        self.assertTrue(self.assertRow(res, "nested/embedded.jar", status="excluded_by_policy")["rationale"].startswith("covered_by_parent_archive:"))
        self.assertEqual(coverage(res["merged_sbom"]), "incomplete")
        self.assertEqual([p["value"] for p in res["merged_sbom"]["metadata"]["properties"]], res["handoff"]["unresolved"])
        self.assertEqual(res["handoff"]["unresolved"], ["excluded_by_policy:examples/demo", "excluded_by_policy:npm:examples/demo/package.json", "unresolved:Dockerfile", "unresolved:zz/yarn.lock"])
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
        res = self.pipeline(
            lambda tool, subject, path, *_: result(
                tool,
                syft_bom(path, [("pkg:generic/x@1", "/" + path), ("pkg:generic/a@1", "/" + path + ":in/a.jar")]),
                scope="all", scan_root="", has_resolved_graph=True,
            ),
            out="with-child",
        )
        self.assertRow(res, "good.zip", status="handled", doubts=[])
        self.assertRow(res, "in/a.jar", status="excluded_by_policy")
        self.assertRow(res, "odd.zip", status="handled", inventory="unknown", doubts=["archive_membership_partial"])
        self.assertRow(res, "in/b.jar", status="unresolved", population_gaps=["parent_archive_not_fully_scanned"])
        # H7: Even when good.zip has complete membership, a parent report with NO evidence of in/a.jar MUST NOT cover it.
        res_no_child = self.pipeline(
            lambda tool, subject, path, *_: result(tool, syft_bom(path, [("pkg:generic/unrelated@1", "/" + path)]), scope="all", scan_root="", has_resolved_graph=True),
            out="no-child",
        )
        self.assertRow(res_no_child, "in/a.jar", status="unresolved", population_gaps=["parent_report_lacks_child_evidence"])

    def test_manifest_without_a_generator_stays_unresolved(self) -> None:
        self.commit({"vcpkg.json": '{"name":"native-part","dependencies":["zlib"]}\n'})
        result = self.pipeline(self.generators)
        # Older snapshots list the manifest as unassigned. A recognized unit still needs a route.
        units = S.snapshot_units(json.loads((self.dir / "out" / "snapshot.json").read_bytes()))
        subject = "vcpkg:vcpkg.json" if "vcpkg:vcpkg.json" in units else "vcpkg.json"
        self.assertRow(result, subject, status="unresolved", attempted_generators=[])
        self.assertEqual(result["handoff"]["unresolved"], [f"unresolved:{subject}"])

    def test_unowned_manifest_beyond_the_file_limit_is_still_listed(self) -> None:
        self.commit({"a.jar": self.jar("a", "1.0.0"), "zz/yarn.lock": "# yarn lockfile v1\n"})
        res = self.pipeline(self.generators, extra_snapshot_args=["--target-rows", "1"])
        self.assertRow(res, "unassigned:zz/yarn.lock", status="unresolved")
        self.assertIn("unresolved:zz/yarn.lock", res["handoff"]["unresolved"])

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
        for idx, (label, doc, claims, expected) in enumerate((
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
        )):
            with self.subTest(label):
                doc = self.one_unit(doc, out=f"claim-{idx}", **claims)["merged_sbom"]
                self.assertEqual(subject_claims(doc, API_KEY), expected)
                self.assertNotEqual(coverage(doc), "complete")

    def test_report_that_nothing_ties_to_the_project_is_unknown(self) -> None:
        # The project declares no packages and the report has no locations, so dircue cannot confirm it.
        res = self.one_unit(resolved_bom("api:1.0.0", {"api:1.0.0": ["x:1.0.0"], "x:1.0.0": []}), deps=(), out="same-root")
        self.assertRow(res, f"maven:{API}", status="handled", inventory="unknown", doubts=["subject_unconfirmed"])
        # H3: A report explicitly rooted at a different project ("other:1.0.0") is rejected outright.
        wrong = self.one_unit(resolved_bom("other:1.0.0", {"other:1.0.0": ["x:1.0.0"], "x:1.0.0": []}), deps=(), out="wrong-root")
        self.assertEqual(self.assertRow(wrong, f"maven:{API}", status="failed")["attempted_generators"][0]["issues"], ["wrong_root_identity"])
        alone = self.one_unit(resolved_bom("api:1.0.0", {"api:1.0.0": []}), deps=(), out="empty-ok")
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
        res = self.one_unit(resolved_bom("api:1.0.0", API_GRAPH), deps=two, out="missing-pkg")
        self.assertRow(res, f"maven:{API}", inventory="incomplete", population_gaps=[f"declared_package_missing:{API}:org.example:cache"])
        res = self.one_unit(resolved_bom("api:1.0.0", {"api:1.0.0": ["http-core:9.9.9"], "http-core:9.9.9": []}), out="diff-ver")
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
        for idx, (label, bad, issue) in enumerate((
            ("another project", other, "wrong_root_identity"),
            ("no packages", resolved_bom("api:1.0.0", {"api:1.0.0": []}), "empty_components"),
            ("another folder", syft_bom("/scan", [("pkg:maven/org.example/http-core@2.4.1", "/../other/pom.xml"), ("pkg:maven/org.example/x@1", "/lib/pom.xml")]), "wrong_target_output"),
            ("dangling edge", resolved_bom("api:1.0.0", API_GRAPH, dependencies=[{"ref": "nowhere", "dependsOn": []}]), "dangling_dependency_ref"),
            ("two entries for one package", resolved_bom("api:1.0.0", API_GRAPH, dependencies=[{"ref": "pkg:maven/org.example/api@1.0.0?type=jar", "dependsOn": []}] * 2), "duplicate_dependency_entry"),
            ("too new", resolved_bom("api:1.0.0", API_GRAPH, specVersion="1.7"), "spec_version_newer_than_output"),
        )):
            with self.subTest(label):
                self.commit({API: pom("api", [("http-core", "2.4.1")])})
                res = self.pipeline(lambda tool, *_: result(tool, good if tool == "syft" else bad, scan_root="services/api", has_resolved_graph=tool != "syft"), out=f"bad-{idx}")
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

        # Observed lockfiles are included in expected_paths by unit_paths(unit, snapshot); foreign project files are rejected.
        shared = {"expected_paths": {"app/One.csproj", "app/packages.lock.json"}, "foreign_paths": {"app/Two.csproj"}}
        self.assertEqual([issues(p, **shared) for p in ("app/One.csproj", "app/packages.lock.json", "app/Two.csproj")], [[], [], ["wrong_target_output"]])
        # Astra #1: An unobserved lockfile basename (e.g. package-lock.json in a Maven directory) MUST NOT be admitted.
        self.assertEqual(issues("services/api/package-lock.json", expected_paths={"services/api/pom.xml"}), ["wrong_target_output"])
        # A standalone file is only itself or what is inside it.
        jar = {"expected_paths": {"lib/a.jar"}}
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
        second = json.loads(json.dumps(doc["components"][1]))
        second["properties"].append({"name": "syft:package:foundBy", "value": "secondary"})
        doc["components"].append(second)  # same PURL listed twice with distinct metadata, no bom-ref
        for component in doc["components"]:
            del component["bom-ref"]
        merged = self.one_unit(doc, scan_root="services/api", has_resolved_graph=False)["merged_sbom"]
        self.assertEqual(sorted(c["purl"] for c in merged["components"] if c.get("purl")), ["pkg:maven/org.example/b@1"] * 2 + ["pkg:maven/org.example/http-core@2.4.1"])
        self.assertEqual(S.document_problems(merged), [])
        self.assertEqual({c["name"] for c in merged["components"] if not c.get("purl")}, {f"maven:{API}"})  # not the scanned path

    def test_paths_are_repository_relative_or_absent(self) -> None:
        self.assertEqual([S.clean_path(p) for p in ("./a/b", "a//b", ".web/x", "/etc/passwd", "../x", "a/../../x", "C:/x", "\\\\host\\x", "")], ["a/b", "a/b", ".web/x"] + [None] * 6)
        for location, expected, issues in (
            ("web/package-lock.json", {"web/package.json", "web/package-lock.json"}, []),
            ("web/package-lock.json", {"web/package.json"}, ["wrong_target_output"]),
            ("web/pom.xml", {".web/pom.xml"}, ["wrong_target_output"]),
            ("web2/pom.xml", {"web/pom.xml"}, ["wrong_target_output"]),
        ):
            located = syft_bom("/scan", [("pkg:npm/a@1", location)])
            self.assertEqual(S.validate_report(cdx_bytes(located), expected_paths=expected)[1], issues)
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
        files = {
            "package.json": package_json("top", {"a": "1.0.0"}),
            "sub/package.json": package_json("sub", {"b": "1.0.0"}),
            ".syft.yaml": "exclude:\n  - '**'\n",  # planted repo-local config must NEVER be loaded
        }
        plan = {"doc": syft_bom("@CWD@", [("pkg:npm/a@1.0.0", "/package.json")]), "read": ["package.json"]}
        os.environ["EXAMPLE_TOKEN"] = "do-not-pass"
        os.environ["GOPRIVATE"] = "git.internal.example/*"
        os.environ["HTTPS_PROXY"] = "http://proxy.internal.example:8080"
        self.addCleanup(os.environ.pop, "EXAMPLE_TOKEN", None)
        self.addCleanup(os.environ.pop, "GOPRIVATE", None)
        self.addCleanup(os.environ.pop, "HTTPS_PROXY", None)
        runner, log, _ = self.stub_runner("syft", "tier1-syft.json", files, plan)
        (self.repo / "package.json").write_text("edited after the snapshot", encoding="utf-8")
        (self.repo / "untracked.lock").write_text("x", encoding="utf-8")
        res = runner("syft", "npm:package.json", ".", "npm", "unit")
        self.assertEqual((res.exit_code, res.tool_version, res.has_resolved_graph), (0, "1.58.0", False))
        # Isolated empty HOME (never caller's real HOME) and real binary SHA-256 digest!
        self.assertNotEqual(Path(res.home).resolve(), Path.home().resolve())
        self.assertEqual(len(res.tool_digest), 64)
        call = json.loads(log.read_text(encoding="utf-8"))[0]
        # Runs inside isolated empty_cwd (NOT the checkout), passes locked --config, and disables Go execution & app updates!
        self.assertNotEqual(Path(call["cwd"]).resolve(), Path(call["src"]).resolve())
        self.assertFalse((Path(call["cwd"]) / ".syft.yaml").exists())
        self.assertEqual(call["args"][:5], ["scan", f"dir:{call['src']}", "--base-path", call["src"], "-o"])
        self.assertTrue(call["args"][5].startswith("cyclonedx-json@1.6="))
        self.assertIn("--config", call["args"])
        self.assertIn("--exclude", call["args"])
        self.assertIn("./sub/**", call["args"])
        self.assertEqual(call["env_map"].get("SYFT_GOLANG_USE_PACKAGES_LIB"), "false")
        self.assertEqual(call["env_map"].get("SYFT_CHECK_FOR_APP_UPDATE"), "false")
        self.assertNotIn("GOPRIVATE", call["env_map"])  # Go env vars scoped strictly to Go-capable tools
        self.assertEqual(call["env_map"].get("HTTPS_PROXY"), "http://proxy.internal.example:8080")
        self.assertEqual(call["text"]["package.json"], files["package.json"])
        self.assertNotIn("EXAMPLE_TOKEN", call["env"])
        self.assertNotIn("left-behind.txt", git_files(self.repo))

    def test_build_command_gets_its_own_copy_and_may_choose_the_file_name(self) -> None:
        runner, log, _ = self.stub_runner("cyclonedx-maven-plugin", "tier2-build-aware.json", {API: pom("api", [("http-core", "2.4.1")])}, {"doc": resolved_bom("api:1.0.0", API_GRAPH), "directory": True}, caps=build_runner())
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
        self.assertEqual(runner("syft", f"maven:{API}", "services/api", "maven", "unit").exit_code, 124)
        time.sleep(3)
        self.assertFalse(orphan.exists())
        runner, _, _ = self.stub_runner("syft", "tier1-syft.json", files, {"doc": {"text": "x" * 100}})
        with mock.patch.object(O, "MAX_REPORT_BYTES", 50):
            self.assertIn("larger than", runner("syft", f"maven:{API}", "services/api", "maven", "unit").error)
        runner.commands = {"syft": ["no-such-program"]}
        self.assertEqual(runner("syft", f"maven:{API}", "services/api", "maven", "unit").exit_code, 127)

    def test_command_line_from_checkout_to_bundle(self) -> None:
        # Under --base-path {source}, Syft writes paths relative to the repository root.
        self.stub_runner("syft", "tier1-syft.json", {API: pom("api", [("http-core", "2.4.1")])}, {"doc": syft_bom("@CWD@/services/api", [("pkg:maven/org.example/http-core@2.4.1", "/" + API)], annotations=[]) | {"services": [{"name": "s", "description": "read from @HOME@/settings"}]}})
        launcher = write_launcher(self.dir, "syft", sys.executable, self.dir / "stub.py", self.dir / "plan.json")
        base_args = ["--dircue", str(self.binary), "--tool", f"syft={launcher}", "--name", "example"]
        text = io.StringIO()
        with redirect_stdout(text):
            code = O.main([*base_args, "--out", str(self.dir / "out"), str(self.repo)])
            strict = O.main([*base_args, "--out", str(self.dir / "out-strict"), "--require-complete", str(self.repo)])
        self.assertEqual((code, strict), (0, 3))
        doc = json.loads((self.dir / "out" / "merged.cdx.json").read_text(encoding="utf-8"))
        self.assertEqual(doc["metadata"]["component"]["name"], "example")
        self.assertEqual(component_purls(doc), {"pkg:maven/org.example/http-core@2.4.1"})
        self.assertEqual([c["evidence"]["occurrences"] for c in doc["components"] if c.get("purl")], [[{"location": API}]])
        self.assertNotIn(str(self.dir), json.dumps(doc))
        self.assertEqual(doc["services"][0]["description"], "read from ~/settings")
        # Reusing a nonempty --out directory is refused so stale subjects never survive.
        with self.assertRaisesRegex(ValueError, "must be empty"):
            O.main([*base_args, "--out", str(self.dir / "out"), str(self.repo)])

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
            "lock = pathlib.Path(args[args.index('--lockfile') + 1])\n"
            "tree_root = lock.parents[2]\n"
            "cwd_no_slash = tree_root.as_posix().lstrip('/')\n"
            "raw = pathlib.Path(sys.argv[1]).read_text(encoding='utf-8').replace('@CWD_NO_SLASH@', cwd_no_slash)\n"
            "out.write_text(raw, encoding='utf-8')\n"
            "sys.exit(1)\n",
            encoding="utf-8",
        )
        doc_path = self.dir / "osv-doc.json"
        doc_path.write_text(json.dumps(osv_doc), encoding="utf-8")
        # Pass doc_path as first arg, then descriptor argv follows.
        launcher = write_launcher(self.dir, "osv-scanner", sys.executable, script, doc_path)
        # Setup A (default) or missing allow_network_resolvers blocks osv-scanner cleanly.
        caps_a = O.RunnerCapabilities(tools={"osv-scanner", "syft"}, sdks=set(), allow_build_execution=False)
        self.assertEqual(O.Planner(snapshot, O.route_snapshot(self.binary, self.dir / "snap-osv.json", ALL_TIERS), caps_a, spec_version="1.7").refusal(f"maven:{API}", "osv-scanner"), "network_resolvers_not_allowed")
        # Under spec_version 1.7 + allow_network_resolvers + Setup B: runs osv-scanner with NO Java SDK and NO build execution!
        caps = O.RunnerCapabilities(tools={"osv-scanner", "syft"}, sdks=set(), allow_build_execution=False, allow_network_resolvers=True, osv_setup="B")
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
        # Addendum 6.1: Internal/private namespace or private feed is BLOCKED under Setup B and Setup D
        # even when private_feeds_accessible=True; ONLY Setup C (internal mirror) permits it!
        priv_snap_path = self.snapshot({API: pom("api", [("http-core", "2.4.1")])}, "snap-priv", namespaces=["maven:org.example"])
        priv_snap = json.loads(priv_snap_path.read_bytes())
        priv_routes = O.route_snapshot(self.binary, priv_snap_path, ALL_TIERS)
        for setup, extra_caps, expected_refusal in (
            ("B", {"private_feeds_accessible": True}, "private_package_public_lookup_blocked"),
            ("D", {"private_feeds_accessible": True, "allow_public_lookups": True}, "private_package_public_lookup_blocked"),
            ("D", {"private_feeds_accessible": False, "allow_public_lookups": False}, "public_lookups_not_allowed"),
            ("C", {"private_feeds_accessible": True, "maven_registry": "https://maven.example.com/repo"}, ""),
        ):
            with self.subTest(setup=setup, expected_refusal=expected_refusal):
                c = O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, osv_setup=setup, **extra_caps)
                self.assertEqual(O.Planner(priv_snap, priv_routes, c, spec_version="1.7").refusal(f"maven:{API}", "osv-scanner"), expected_refusal)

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
        # H10: Invalid SPDX ID and invalid hash hex are rejected at validation time AND by official schema!
        bad_spdx = {"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1, "components": [{"type": "library", "name": "a", "bom-ref": "a", "licenses": [{"license": {"id": "No-Such-License"}}]}]}
        self.assertEqual(S.validate_report(cdx_bytes(bad_spdx)), (None, ["malformed_component"]))
        self.assertTrue(validate_official_cyclonedx(bad_spdx))
        bad_hash = {"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1, "components": [{"type": "library", "name": "a", "bom-ref": "a", "hashes": [{"alg": "SHA-256", "content": "not-hex"}]}]}
        self.assertEqual(S.validate_report(cdx_bytes(bad_hash)), (None, ["malformed_component"]))
        self.assertTrue(validate_official_cyclonedx(bad_hash))

    def test_reference_files_reconcile_and_state_their_origin(self) -> None:
        folder = HERE / "pinned-outputs"
        prov = json.loads((folder / "provenance.json").read_text(encoding="utf-8"))
        self.assertEqual(prov["schema"], "dircue-example-provenance-v2")
        entries = {e["file"]: e for e in prov["artifacts"]}
        self.assertTrue(all(e["origin"] == "tool-output" for e in entries.values()))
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
                    # Unconditionally validate every real pinned capture against bundled official 1.5/1.6/1.7 schemas!
                    self.assertEqual(validate_official_cyclonedx(parsed), [])
                snap = self.dir / f"snap-{name}.json"
                O.capture_snapshot(self.binary, source, snap, source="directory")
                if name == "osv-scanner-2.8.1-api.cdx.json":
                    # Raw unedited Setup B capture: verify accept_report normalizes raw host prefix,
                    # Maven group:artifact name, and volatile UUID bom-refs deterministically!
                    snap_doc = json.loads(snap.read_bytes())
                    unit = S.snapshot_units(snap_doc)["maven:services/api/pom.xml"]
                    subj = O.subject_for_unit(snap_doc, unit, "runtime")
                    res_obj = O.GeneratorResult("osv-scanner", "2.8.1", 0, raw, scope="runtime", checkout=entry["capture_checkout"], scan_root=None)
                    slc, acc_issues = S.accept_report(self.binary, snap, self.dir / "osv-norm", subj, res_obj, expected_paths=S.unit_paths(unit, snap_doc), max_spec_version="1.7")
                    self.assertIsNotNone(slc, acc_issues)
                    norm_doc = S.subject_document(slc, spec_version="1.7")
                    self.assertEqual(validate_official_cyclonedx(norm_doc), [])
                    norm_path = self.dir / "osv-norm.cdx.json"
                    norm_bytes = S.json_bytes(norm_doc)
                    norm_path.write_bytes(norm_bytes)
                    # Changing only the random UUID bom-refs in the raw osv-scanner output yields byte-identical normalized bytes!
                    mutated = json.loads(raw)
                    for i, comp in enumerate(mutated["components"]):
                        comp["bom-ref"] = f"11111111-2222-4333-8444-{i:012d}"
                    slc2, _ = S.accept_report(self.binary, snap, self.dir / "osv-norm-2", subj, O.GeneratorResult("osv-scanner", "2.8.1", 0, S.json_bytes(mutated), scope="runtime", checkout=entry["capture_checkout"], scan_root=None), expected_paths=S.unit_paths(unit, snap_doc), max_spec_version="1.7")
                    self.assertEqual(S.json_bytes(S.subject_document(slc2, spec_version="1.7")), norm_bytes)
                    rows = [{"report_sha256": S.sha256_bytes(norm_bytes), "snapshot_sha256": S.sha256_bytes(snap.read_bytes()), "member_id": members[0], "scope": scope, "coverage": "complete"}]
                    bpath = self.dir / f"bind-{name}.json"
                    bpath.write_text(json.dumps(rows), encoding="utf-8")
                    report = S.reconcile(self.binary, snap, [(kind, norm_path)], bpath)["reports"][0]
                    self.assertIn("supported_match", {c["status"] for c in report["comparisons"]})
                    continue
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

    def test_output_matches_the_official_schema(self) -> None:
        self.commit(self.polyglot())
        res = self.pipeline(self.generators, timestamp="2026-01-01T00:00:00Z")
        docs = [self.dir / "out" / "merged.cdx.json", *(self.dir / "out" / "subjects").iterdir()]
        self.assertGreater(len(docs), len(res["handoff"]["reports"]))
        for path in docs:
            self.assertEqual(validate_official_cyclonedx(json.loads(path.read_text(encoding="utf-8"))), [], path.name)
        self.assertTrue(validate_official_cyclonedx({"bomFormat": "CycloneDX", "specVersion": "1.6", "components": [{"name": "no type"}]}))

    # Adversarial review regressions (H1, H2, H3, H10, H11, Privacy)

    def test_manifest_conditions_do_not_crash_pipeline_h1(self) -> None:
        # H1: Maven profiles, version ranges, extensions, and npm lifecycle scripts emit {path, code, state}.
        files = {
            "prof/pom.xml": pom("prof", [("http-core", "2.4.1")], "<profiles><profile><id>dev</id></profile></profiles>"),
            "rng/pom.xml": pom("rng", [("http-core", "[2.0,3.0)")]),
            "ext/pom.xml": pom("ext", [("http-core", "2.4.1")], "<build><extensions><extension><groupId>org.example</groupId><artifactId>ext</artifactId><version>1.0</version></extension></extensions></build>"),
            "ui/package.json": package_json("ui", {"chalk": "5.3.0"}, scripts={"postinstall": "node install.js"}),
        }
        self.commit(files)
        # Must not crash with no tools, static fallback, or eligible generator!
        for idx, caps in enumerate((O.RunnerCapabilities(tools=set()), O.RunnerCapabilities(tools={"syft"}), build_runner())):
            with self.subTest(idx=idx):
                res = self.pipeline(
                    lambda tool, subject, path, eco, kind: result(
                        tool,
                        syft_bom(path, [("pkg:npm/chalk@5.3.0", "/package.json")] if eco == "npm" else [("pkg:maven/org.example/http-core@2.4.1", "/pom.xml")]),
                        scan_root=path,
                    ),
                    caps, out=f"cond-{idx}",
                )
                prof_row = self.assertRow(res, "maven:prof/pom.xml")
                self.assertTrue(any(c.get("code") == "maven_profile" and c.get("path") == "prof/pom.xml" for c in prof_row["execution_conditions"]), prof_row)
                self.assertNotEqual(coverage(res["merged_sbom"]), "complete")

    def test_reconciliation_contradictions_prevent_complete_h2(self) -> None:
        # H2a: Go orders fixture with runtime scope (incompatible with Go's 'all' rule) must NOT claim complete.
        demo = HERE / "fixtures" / "polyglot-demo"
        go_files = {f"cmd/orders/{f}": (demo / "cmd/orders" / f).read_bytes() for f in ("go.mod", "go.sum", "main.go")}
        go_bom = json.loads((HERE / "pinned-outputs/cyclonedx-gomod-1.12.0-orders.cdx.json").read_text(encoding="utf-8"))
        self.commit(go_files)
        bad_scope = self.pipeline(
            lambda tool, *_: result(tool, go_bom, scope="runtime", has_resolved_graph=True),
            build_runner(), out="go-runtime",
        )
        self.assertNotEqual(coverage(bad_scope["merged_sbom"]), "complete")
        ok_scope = self.pipeline(
            lambda tool, *_: result(tool, go_bom, scope="all", has_resolved_graph=True),
            build_runner(), out="go-all",
        )
        self.assertEqual(coverage(ok_scope["merged_sbom"]), "complete")

        # H2b: Two reachable transitive nodes with same PURL and different SHA-256 hashes -> NEVER complete.
        conflict_doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["http-core:2.4.1"], "http-core:2.4.1": ["dup:1.0.0"], "dup:1.0.0": []})
        dup_a = next(c for c in conflict_doc["components"] if c["name"] == "dup")
        dup_a["hashes"] = [{"alg": "SHA-256", "content": "a" * 64}]
        dup_b = {**dup_a, "bom-ref": "dup-second", "hashes": [{"alg": "SHA-256", "content": "b" * 64}]}
        conflict_doc["components"].append(dup_b)
        conflict_doc["dependencies"].append({"ref": "dup-second", "dependsOn": []})
        next(d for d in conflict_doc["dependencies"] if d["ref"].endswith("http-core@2.4.1?type=jar"))["dependsOn"].append("dup-second")
        res_conflict = self.one_unit(conflict_doc, out="hash-conflict")
        self.assertNotEqual(coverage(res_conflict["merged_sbom"]), "complete")
        self.assertEqual(subject_claims(res_conflict["merged_sbom"], API_KEY), ("incomplete", "incomplete"))

        # H2c: Nested component or service with bom-ref and NO adjacency -> graph incomplete, NEVER complete.
        nested_doc = resolved_bom("api:1.0.0", API_GRAPH)
        nested_doc["components"][0]["components"] = [{"type": "library", "name": "shaded", "version": "1.0", "bom-ref": "shaded-inner", "purl": "pkg:maven/org.example/shaded@1.0"}]
        res_nested = self.one_unit(nested_doc, out="nested-no-adj")
        self.assertEqual(subject_claims(res_nested["merged_sbom"], API_KEY)[1], "incomplete")
        self.assertNotEqual(coverage(res_nested["merged_sbom"]), "complete")

        svc_doc = resolved_bom("api:1.0.0", API_GRAPH)
        svc_doc["services"] = [{"bom-ref": "orphan-svc", "name": "billing"}]
        res_svc = self.one_unit(svc_doc, out="svc-no-adj")
        self.assertEqual(subject_claims(res_svc["merged_sbom"], API_KEY)[1], "incomplete")
        self.assertNotEqual(coverage(res_svc["merged_sbom"]), "complete")

        # H2d: Both requested Maven direct version AND conflicting second direct version -> NEVER complete.
        dual_doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["http-core:2.4.1", "http-core:9.9.9"], "http-core:2.4.1": [], "http-core:9.9.9": []})
        res_dual = self.one_unit(dual_doc, out="dual-direct")
        self.assertNotEqual(coverage(res_dual["merged_sbom"]), "complete")

    def test_weak_location_and_root_rejection_h3(self) -> None:
        # H3: Sibling README.md is NOT valid evidence for services/api/pom.xml, and parent-escape locations are rejected.
        readme_doc = syft_bom("/scan", [("pkg:maven/org.example/http-core@2.4.1", "/README.md")])
        self.assertEqual(S.validate_report(cdx_bytes(readme_doc), expected_paths={API}, scan_root="services/api")[1], ["wrong_target_output"])
        escape_doc = syft_bom("/scan", [("pkg:maven/org.example/http-core@2.4.1", "/../../outside/pom.xml")])
        self.assertEqual(S.validate_report(cdx_bytes(escape_doc), expected_paths={API}, scan_root="services/api")[1], ["location_outside_repository"])
        # Wrong root with matching direct library is rejected by wrong_root_identity.
        wrong_root = resolved_bom("different:9.0.0", {"different:9.0.0": ["http-core:2.4.1", "unrelated:1.0.0"], "http-core:2.4.1": [], "unrelated:1.0.0": []})
        res = self.one_unit(wrong_root, out="wrong-root-direct")
        self.assertEqual(self.assertRow(res, f"maven:{API}", status="failed")["attempted_generators"][0]["issues"], ["wrong_root_identity"])

    def test_injective_refs_url_redaction_and_nested_signature_stripping_h10_privacy(self) -> None:
        # H10: Colliding refs (x and <subject.key>#x) must remain distinct with zero lost edges.
        doc = resolved_bom("api:1.0.0", API_GRAPH)
        doc["components"].extend([
            {"type": "library", "name": "x1", "version": "1", "bom-ref": "x", "purl": "pkg:maven/org.example/x1@1", "signature": {"algorithm": "RS256", "value": "ZmFrZQ=="}, "properties": [{"name": "cdx:maven:url", "value": "https://user:secret@repo.example.com/pkg?token=CANARY"}]},
            {"type": "library", "name": "x2", "version": "2", "bom-ref": f"{API_KEY}#x", "purl": "pkg:maven/org.example/x2@2"},
        ])
        doc["dependencies"].extend([
            {"ref": "x", "dependsOn": []},
            {"ref": f"{API_KEY}#x", "dependsOn": ["x"]},
        ])
        next(d for d in doc["dependencies"] if d["ref"].endswith("api@1.0.0?type=jar"))["dependsOn"].extend(["x", f"{API_KEY}#x"])
        res = self.one_unit(doc, out="injective-privacy")
        merged = res["merged_sbom"]
        self.assertEqual(S.document_problems(merged), [])
        self.assertEqual(validate_official_cyclonedx(merged), [])
        text = json.dumps(merged)
        self.assertNotIn("CANARY", text)
        self.assertNotIn("user:secret", text)
        self.assertIn("https://repo.example.com/pkg", text)
        # Nested signature stripped and disclosed in not-carried.
        x1 = next(c for c in merged["components"] if c["name"] == "x1")
        self.assertNotIn("signature", x1)
        root = next(c for c in merged["components"] if c["bom-ref"] == API_KEY)
        self.assertIn("component_signature", {p["value"] for p in root["properties"] if p["name"] == S.PROPERTY + "not-carried"})
        # Independent graph oracle confirms BOTH x1 and x2 edges survived cleanly without overwriting.
        edges = reachable_purl_edges(merged, API_KEY)
        self.assertIn(("pkg:maven/org.example/x2@2", "pkg:maven/org.example/x1@1"), edges)
        # Unnamed component bom-ref is invariant across different temporary checkout paths.
        no_ref_a = syft_bom("/tmp/checkout-alpha/services/api", [("pkg:maven/org.example/http-core@2.4.1", "/tmp/checkout-alpha/services/api/pom.xml")])
        no_ref_b = syft_bom("/tmp/checkout-beta/services/api", [("pkg:maven/org.example/http-core@2.4.1", "/tmp/checkout-beta/services/api/pom.xml")])
        del no_ref_a["components"][0]["bom-ref"]
        del no_ref_b["components"][0]["bom-ref"]
        sa = S.make_slice(S.Subject(f"maven:{API}"), no_ref_a, O.GeneratorResult("syft", "1.58.0", 0, checkout="/tmp/checkout-alpha", scan_root=None))
        sb = S.make_slice(S.Subject(f"maven:{API}"), no_ref_b, O.GeneratorResult("syft", "1.58.0", 0, checkout="/tmp/checkout-beta", scan_root=None))
        self.assertEqual(sa.components[0]["bom-ref"], sb.components[0]["bom-ref"])

    def test_malformed_lockfile_and_go_workspace_handling_h11(self) -> None:
        # H11: Empty/malformed package-lock.json must NOT be treated as a verified current lockfile.
        snap_bad_lock = self.snapshot({WEB: package_json("web", {"chalk": "5.3.0"}), "web/package-lock.json": "{}\n"}, "bad-lock")
        doc = json.loads(snap_bad_lock.read_bytes())
        planner = O.Planner(doc, O.route_snapshot(self.binary, snap_bad_lock, ALL_TIERS), build_runner())
        self.assertEqual(planner.order("npm:" + WEB), ["cdxgen", "syft"])
        # Multi-module go.work refused for single-root cyclonedx-gomod rather than silently scanning only one module.
        go_work_files = {
            "go.work": "go 1.24\n\nuse (\n\t./a\n\t./b\n)\n",
            "a/go.mod": "module example.org/a\n\ngo 1.24\n",
            "b/go.mod": "module example.org/b\n\ngo 1.24\n",
        }
        snap_gw = self.snapshot(go_work_files, "go-work")
        gw_doc = json.loads(snap_gw.read_bytes())
        gw_units = S.snapshot_units(gw_doc)
        multi_unit = next((u for u in gw_units.values() if len(u.get("members") or []) > 1), None)
        if multi_unit is not None:
            gw_planner = O.Planner(gw_doc, O.route_snapshot(self.binary, snap_gw, ALL_TIERS), build_runner())
            self.assertEqual(gw_planner.refusal(multi_unit["id"], "cyclonedx-gomod"), "multi_module_go_workspace_unsupported")

    # Round 3 adversarial regressions (Astra #1, #3, #4, #5, #8, #9, #10, #12, #13)

    def test_wrong_root_version_group_and_file_root_uncertainty_astra_1(self) -> None:
        # Wrong version (api:2.0.0) and wrong group (org.other:api:1.0.0) with matching direct dependency must be rejected!
        wrong_ver = resolved_bom("api:2.0.0", {"api:2.0.0": ["http-core:2.4.1", "foreign:1.0.0"], "http-core:2.4.1": [], "foreign:1.0.0": []})
        res_ver = self.one_unit(wrong_ver, out="wrong-ver")
        self.assertEqual(self.assertRow(res_ver, f"maven:{API}", status="failed")["attempted_generators"][0]["issues"], ["wrong_root_identity"])

        wrong_grp = resolved_bom("api:1.0.0", {"api:1.0.0": ["http-core:2.4.1"], "http-core:2.4.1": []}, purl="pkg:maven/org.other/{}@{}?type=jar")
        wrong_grp["components"][0]["purl"] = "pkg:maven/org.example/http-core@2.4.1?type=jar"
        res_grp = self.one_unit(wrong_grp, out="wrong-grp")
        self.assertEqual(self.assertRow(res_grp, f"maven:{API}", status="failed")["attempted_generators"][0]["issues"], ["wrong_root_identity"])

        # Generic root without group when Maven groupId is known must be rejected (no wildcard!).
        no_grp = resolved_bom("api:1.0.0", {"api:1.0.0": ["http-core:2.4.1"], "http-core:2.4.1": []})
        no_grp["metadata"]["component"].pop("purl", None)
        res_ng = self.one_unit(no_grp, out="no-grp")
        self.assertEqual(self.assertRow(res_ng, f"maven:{API}", status="failed")["attempted_generators"][0]["issues"], ["wrong_root_identity"])

        # File root claiming resolved=True preserves uncertainty (never certified complete!).
        file_root = syft_bom("/scan", [("pkg:maven/org.example/http-core@2.4.1", "/pom.xml")])
        file_root["dependencies"] = [{"ref": file_root["metadata"]["component"]["bom-ref"], "dependsOn": [file_root["components"][0]["bom-ref"]]}, {"ref": file_root["components"][0]["bom-ref"], "dependsOn": []}]
        res_file = self.one_unit(file_root, out="file-root-resolved", scan_root="services/api", has_resolved_graph=True)
        self.assertRow(res_file, f"maven:{API}", status="handled", inventory="unknown", graph="unknown")
        self.assertIn("root_identity_unverified", self.assertRow(res_file, f"maven:{API}")["doubts"])

        # Build-supplied dynamic version (${revision}) is accepted when group & artifact match!
        dyn_pom = pom("api", [("http-core", "2.4.1")]).replace("<version>1.0.0</version>", "<version>${revision}</version>")
        self.commit({API: dyn_pom})
        res_dyn = self.pipeline(lambda tool, *_: result(tool, resolved_bom("api:2.5.0", {"api:2.5.0": ["http-core:2.4.1"], "http-core:2.4.1": []}), has_resolved_graph=True), out="dyn-ver")
        self.assertRow(res_dyn, f"maven:{API}", status="handled")

    def test_archive_child_evidence_requires_exact_enclosing_and_member_chain_astra_3(self) -> None:
        self.commit({"multi.zip": archive("first/x.jar", "other/x.jar", "first/y.jar")})
        # Parent report credits ONLY multi.zip:first/x.jar -> other/x.jar (same basename!) and first/y.jar MUST stay unresolved!
        res = self.pipeline(
            lambda tool, subject, path, *_: result(
                tool,
                syft_bom(path, [("pkg:generic/multi@1", "/multi.zip"), ("pkg:generic/x@1", "/multi.zip:first/x.jar")]),
                scope="all", scan_root="",
            ),
            out="exact-member",
        )
        self.assertRow(res, "first/x.jar", status="excluded_by_policy")
        self.assertRow(res, "other/x.jar", status="unresolved", population_gaps=["parent_report_lacks_child_evidence"])
        self.assertRow(res, "first/y.jar", status="unresolved", population_gaps=["parent_report_lacks_child_evidence"])

        # Explicit '!/' separator variant matches exact enclosing archive + member only, never wrong enclosing archive.
        res_bang = self.pipeline(
            lambda tool, subject, path, *_: result(
                tool,
                syft_bom(path, [("pkg:generic/multi@1", "/multi.zip"), ("pkg:generic/x@1", "/multi.zip!/first/x.jar")]),
                scope="all", scan_root="",
            ),
            out="bang-sep",
        )
        self.assertRow(res_bang, "first/x.jar", status="excluded_by_policy")
        self.assertRow(res_bang, "other/x.jar", status="unresolved", population_gaps=["parent_report_lacks_child_evidence"])

        # Wrong enclosing archive and 3-level nested chain checks.
        entries = {
            "t0": {"id": "t0", "path": "outer.zip", "parent_archive": None},
            "t1": {"id": "t1", "path": "mid.jar", "parent_archive": "t0"},
            "t2": {"id": "t2", "path": "inner/x.jar", "parent_archive": "t1"},
        }
        for loc, want in (
            ("/outer.zip:mid.jar:inner/x.jar", True),
            ("/outer.zip!/mid.jar!/inner/x.jar", True),
            ("/outer.zip:mid.jar:inner/x.jar:META-INF/pom.properties", True),
            ("/wrong.zip:mid.jar:inner/x.jar", False),
            ("/outer.zip:other.jar:inner/x.jar", False),
            ("/outer.zip:inner/x.jar", False),
            ("/inner/x.jar", False),
        ):
            with self.subTest(loc=loc):
                slc = S.make_slice(S.Subject("t0", "target"), syft_bom("outer.zip", [("pkg:generic/x@1", loc)]), result("syft", {}, scan_root=""))
                self.assertEqual(O._parent_slice_has_child_evidence(slc, entries["t2"], entries["t1"], entries), want)

    def test_raw_git_blob_export_ignores_gitattributes_crlf_astra_4(self) -> None:
        files = {API: pom("api", [("http-core", "2.4.1")]), ".gitattributes": "*.xml text eol=crlf\n"}
        self.commit(files)
        snap = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "crlf.json")[1])
        runner = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "work-raw")
        self.assertEqual(runner.materialization_mode, O.RAW_GIT_MATERIALIZATION)
        exported = runner._export()
        self.assertEqual((exported / API).read_bytes(), files[API].encode("utf-8"))
        self.assertNotIn(b"\r\n", (exported / API).read_bytes())

    def test_failed_higher_tool_plus_cached_fallback_writes_valid_portable_bundle_astra_5(self) -> None:
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        cache_dir = self.dir / "fp-cache"
        syft_doc = syft_bom("@CWD@", [("pkg:maven/org.example/http-core@2.4.1", "/" + API)])
        syft_script = self.dir / "syft_ok.py"
        syft_script.write_text(
            "import json, pathlib, sys\n"
            "out = pathlib.Path(next(a for a in sys.argv if 'cyclonedx-json@1.6=' in a).split('=', 1)[1])\n"
            "out.write_text(pathlib.Path(sys.argv[1]).read_text(encoding='utf-8'), encoding='utf-8')\n",
            encoding="utf-8",
        )
        doc_file = self.dir / "syft_doc.json"
        doc_file.write_text(json.dumps(syft_doc), encoding="utf-8")
        syft_launcher = write_launcher(self.dir, "syft", sys.executable, syft_script, doc_file)
        fail_script = self.dir / "mvn_fail.py"
        fail_script.write_text("import sys\nsys.exit(2)\n", encoding="utf-8")
        mvn_launcher = write_launcher(self.dir, "mvn", sys.executable, fail_script)

        # Warm cache with Syft.
        res1 = O.run_pipeline(
            self.binary, self.repo, self.dir / "warm", ALL_TIERS, O.RunnerCapabilities(tools={"syft"}),
            commands={"syft": [str(syft_launcher)]}, cache_dir=cache_dir, freshness_bucket="2026-W52",
        )
        orig_sha = res1["handoff"]["reports"][0]["original_report_sha256"]
        self.assertTrue((self.dir / "warm" / "reports" / f"{orig_sha}.json").is_file())

        # Re-run with failing higher-ranked Maven (exit 2) + read-only cache hitting Syft fallback.
        caps_both = O.RunnerCapabilities(tools={"cyclonedx-maven-plugin", "syft"}, sdks={"java"}, allow_build_execution=True)
        res2 = O.run_pipeline(
            self.binary, self.repo, self.dir / "fallback-hit", ALL_TIERS, caps_both,
            commands={"cyclonedx-maven-plugin": [str(mvn_launcher)], "syft": [str(syft_launcher)]},
            cache_dir=cache_dir, cache_read_only=True, freshness_bucket="2026-W52",
        )
        bundle2 = O.read_bundle(self.dir / "fallback-hit")
        rep2 = bundle2["reports"][0]
        self.assertEqual(rep2["original_report_sha256"], orig_sha)
        self.assertEqual(rep2["original_report_path"], f"reports/{orig_sha}.json")
        raw_bytes = (self.dir / "fallback-hit" / rep2["original_report_path"]).read_bytes()
        self.assertGreater(len(raw_bytes), 0)
        self.assertEqual(S.sha256_bytes(raw_bytes), orig_sha)
        self.assertIn("cyclonedx-maven-plugin_failed", res2["handoff"]["accounting"][0]["population_gaps"])

        # Direct Syft cache hit (no failing higher tool) ALSO populates portable raw original!
        O.run_pipeline(
            self.binary, self.repo, self.dir / "direct-hit", ALL_TIERS, O.RunnerCapabilities(tools={"syft"}),
            commands={"syft": [str(syft_launcher)]}, cache_dir=cache_dir, cache_read_only=True, freshness_bucket="2026-W52",
        )
        bundle3 = O.read_bundle(self.dir / "direct-hit")
        self.assertEqual(bundle3["reports"][0]["original_report_path"], f"reports/{orig_sha}.json")

    def test_graph_closure_excludes_metadata_refs_and_requires_service_refs_astra_8(self) -> None:
        # Unreferenced service (no bom-ref) must weaken graph from complete to incomplete!
        unreffed_svc = resolved_bom("api:1.0.0", API_GRAPH)
        unreffed_svc["services"] = [{"name": "worker"}]
        res_un = self.one_unit(unreffed_svc, out="unreffed-svc")
        self.assertEqual(subject_claims(res_un["merged_sbom"], API_KEY)[1], "incomplete")
        self.assertNotEqual(coverage(res_un["merged_sbom"]), "complete")

        # Valid bom-refs on metadata objects (license, occurrence, supplier) must NOT weaken a complete graph!
        meta_refs = resolved_bom("api:1.0.0", API_GRAPH)
        meta_refs["components"][0]["licenses"] = [{"license": {"id": "MIT", "bom-ref": "lic-mit"}}]
        meta_refs["components"][0]["evidence"] = {"occurrences": [{"location": API, "bom-ref": "occ-1"}]}
        meta_refs["components"][0]["supplier"] = {"name": "Example Org", "bom-ref": "sup-1"}
        res_meta = self.one_unit(meta_refs, out="meta-refs")
        self.assertEqual(subject_claims(res_meta["merged_sbom"], API_KEY), ("complete", "complete"))
        self.assertEqual(coverage(res_meta["merged_sbom"]), "complete")
        self.assertEqual(S.document_problems(res_meta["merged_sbom"]), [])
        self.assertEqual(validate_official_cyclonedx(res_meta["merged_sbom"]), [])

    def test_official_cyclonedx_schema_gates_runtime_delivery_astra_9(self) -> None:
        base = resolved_bom("api:1.0.0", API_GRAPH)
        for label, mutate in (
            ("property-without-name", lambda d: d["components"][0].setdefault("properties", []).append({"value": "v"})),
            ("property-null-name", lambda d: d["components"][0].setdefault("properties", []).append({"name": None, "value": "v"})),
            ("two-license-expressions", lambda d: d["components"][0].__setitem__("licenses", [{"expression": "MIT"}, {"expression": "Apache-2.0"}])),
        ):
            with self.subTest(label):
                bad = json.loads(json.dumps(base))
                mutate(bad)
                self.assertIsNone(S.validate_report(cdx_bytes(bad))[0])
                self.assertTrue(S.validate_official_cyclonedx(bad))
                self.assertTrue(validate_official_cyclonedx(bad))
                res = self.one_unit(bad, out=f"schema-{label}")
                self.assertNotEqual(coverage(res["merged_sbom"]), "complete")

    def test_non_http_url_redaction_per_attempt_isolation_proxy_and_go_env_astra_10(self) -> None:
        # Non-HTTP URL userinfo and ambiguous '@' path segments are redacted before delivery.
        doc = resolved_bom("api:1.0.0", API_GRAPH)
        doc["components"][0]["properties"] = [
            {"name": "mirror", "value": "sftp://user:CANARY1@example.invalid/pkg"},
            {"name": "ambiguous", "value": "https://token.dot/CANARY2@repo.example.invalid/pkg"},
        ]
        res = self.one_unit(doc, out="url-redact")
        text = json.dumps(res["merged_sbom"])
        self.assertNotIn("CANARY1", text)
        self.assertNotIn("CANARY2", text)
        self.assertFalse(S.contains_sensitive_text(res["merged_sbom"]))

        # Per-attempt isolated cwd & HOME + credential-bearing proxy refusal + GOSUMDB/GOTOOLCHAIN preservation.
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        snap = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "iso.json")[1])
        probe = self.dir / "iso_probe.py"
        probe_log = self.dir / "iso_log.json"
        probe.write_text(
            "import json, os, pathlib, sys\n"
            "log = pathlib.Path(sys.argv[1])\n"
            "cwd, home = pathlib.Path.cwd(), pathlib.Path(os.environ['HOME'])\n"
            "seen_cwd = (cwd / 'marker.txt').exists()\n"
            "seen_home = (home / 'marker.txt').exists()\n"
            "(cwd / 'marker.txt').write_text('x'); (home / 'marker.txt').write_text('x')\n"
            "rows = json.loads(log.read_text()) if log.exists() else []\n"
            "rows.append({'cwd': str(cwd), 'home': str(home), 'seen_cwd': seen_cwd, 'seen_home': seen_home, 'env': dict(os.environ)})\n"
            "log.write_text(json.dumps(rows))\n"
            "out = pathlib.Path(next(a for a in sys.argv if 'cyclonedx-json@1.6=' in a).split('=', 1)[1])\n"
            "out.write_text(json.dumps({'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'components':[]}))\n",
            encoding="utf-8",
        )
        os.environ["HTTPS_PROXY"] = "http://user:PROXYSECRET@proxy.example.invalid:8080"
        os.environ["GOSUMDB"] = "off"
        os.environ["GOTOOLCHAIN"] = "local"
        self.addCleanup(os.environ.pop, "HTTPS_PROXY", None)
        self.addCleanup(os.environ.pop, "GOSUMDB", None)
        self.addCleanup(os.environ.pop, "GOTOOLCHAIN", None)
        runner = O.CommandRunner(self.repo, snap, DESCRIPTORS / "tier1-syft.json", self.dir / "iso-work", commands={"syft": [sys.executable, str(probe), str(probe_log)]})
        runner("syft", f"maven:{API}", "services/api", "maven", "unit")
        runner("syft", f"maven:{API}", "services/api", "maven", "unit")
        calls = json.loads(probe_log.read_text(encoding="utf-8"))
        self.assertEqual(len(calls), 2)
        self.assertNotEqual(calls[0]["cwd"], calls[1]["cwd"])
        self.assertNotEqual(calls[0]["home"], calls[1]["home"])
        self.assertFalse(calls[1]["seen_cwd"])
        self.assertFalse(calls[1]["seen_home"])
        self.assertNotIn("HTTPS_PROXY", calls[0]["env"])
        # Go env vars are NOT leaked to non-Go tools like syft.
        self.assertNotIn("GOSUMDB", calls[0]["env"])
        self.assertNotIn("GOTOOLCHAIN", calls[0]["env"])

    def test_subtree_exclude_and_single_module_go_work_astra_12(self) -> None:
        files = {
            API: pom("api", [("http-core", "2.4.1")]),
            "examples/demo/package.json": package_json("demo", {"a": "1.0.0"}),
            "examples/demo/nested/package.json": package_json("nested", {"b": "1.0.0"}),
            "examples/demo/lib.jar": self.jar("demo-lib", "1.0.0"),
        }
        self.commit(files)
        called: list[str] = []

        def invoke(tool, subject, path, eco, kind):
            called.append(path)
            return self.generators(tool, subject, path, eco, kind)

        res = self.pipeline(invoke, build_runner(exclude_paths={"examples/demo": "demo subtree"}))
        self.assertEqual(called, ["services/api"])
        self.assertRow(res, "npm:examples/demo/package.json", status="excluded_by_policy")
        self.assertRow(res, "npm:examples/demo/nested/package.json", status="excluded_by_policy")
        self.assertRow(res, "examples/demo/lib.jar", status="excluded_by_policy")
        # Ancestor unit Syft argv explicitly excludes ./examples/demo/**!
        snap = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "ex-snap.json")[1])
        runner = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "ex-work", caps=build_runner(exclude_paths={"examples/demo": "demo"}))
        syft_tpl = runner._template_for("syft", f"maven:{API}", "maven", "unit")
        self.assertIn("./examples/demo/**", runner._adjusted_template_argv(syft_tpl, ".", "unit"))

        # Single-module go.work at module root is allowed; multi-module and non-root go.work are refused.
        gw_single = self.snapshot({"sub/go.work": "go 1.24\n\nuse .\n", "sub/go.mod": "module example.org/sub\n\ngo 1.24\n"}, "gw-single")
        doc_s = json.loads(gw_single.read_bytes())
        p_s = O.Planner(doc_s, O.route_snapshot(self.binary, gw_single, ALL_TIERS), build_runner())
        self.assertEqual(p_s.refusal("go:sub/go.work", "cyclonedx-gomod"), "")
        gw_offroot = self.snapshot({"go.work": "go 1.24\n\nuse ./a\n", "a/go.mod": "module example.org/a\n\ngo 1.24\n"}, "gw-offroot")
        doc_o = json.loads(gw_offroot.read_bytes())
        p_o = O.Planner(doc_o, O.route_snapshot(self.binary, gw_offroot, ALL_TIERS), build_runner())
        self.assertEqual(p_o.refusal("go:go.work", "cyclonedx-gomod"), "multi_module_go_workspace_unsupported")

    def test_raw_exit_code_preserved_in_generation_record_astra_13(self) -> None:
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        osv_doc = {
            "bomFormat": "CycloneDX", "specVersion": "1.7", "version": 1,
            "components": [{"bom-ref": "c1", "type": "library", "name": "org.example:http-core", "version": "2.4.1", "purl": "pkg:maven/org.example/http-core@2.4.1", "evidence": {"occurrences": [{"location": API}]}}],
        }
        script = self.dir / "osv_exit1.py"
        script.write_text(
            "import pathlib, sys\n"
            "args = sys.argv[1:]\n"
            "out = pathlib.Path(args[args.index('--output-file') + 1])\n"
            "out.write_text(pathlib.Path(sys.argv[1]).read_text(encoding='utf-8'), encoding='utf-8')\n"
            "sys.exit(1)\n",
            encoding="utf-8",
        )
        doc_p = self.dir / "osv17.json"
        doc_p.write_text(json.dumps(osv_doc), encoding="utf-8")
        launcher = write_launcher(self.dir, "osv-scanner", sys.executable, script, doc_p)
        caps = O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, osv_setup="B")
        res = O.run_pipeline(self.binary, self.repo, self.dir / "out-exit1", ALL_TIERS, caps, spec_version="1.7", commands={"osv-scanner": [str(launcher)]})
        self.assertEqual(res["handoff"]["reports"][0]["generation_record"]["exit_code"], 1)
        self.assertEqual(res["handoff"]["accounting"][0]["attempted_generators"][-1]["exit_code"], 1)

    # Round 4 adversarial regressions (Astra R4 #2, #3, #4, #5, #6, #7, #8, #9, #10, #11)

    def test_full_pipeline_configuration_planning_static_and_callback_r4_2(self) -> None:
        self.commit({"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0")})
        # 1. Stock Syft CLI retains one unqualified static report while marking net8.0 and net9.0 unresolved.
        syft_script = self.dir / "r4_syft.py"
        syft_script.write_text(
            "import json, pathlib, sys\n"
            "out = pathlib.Path(next(a for a in sys.argv if 'cyclonedx-json@1.6=' in a).split('=', 1)[1])\n"
            "doc = {'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'metadata':{'component':{'type':'file','bom-ref':'r','name':'app'}},'components':[{'type':'library','bom-ref':'c','name':'LibA','version':'1.0.0','purl':'pkg:nuget/LibA@1.0.0','properties':[{'name':'syft:location:0:path','value':'/app/App.csproj'}]}]}\n"
            "out.write_text(json.dumps(doc), encoding='utf-8')\n",
            encoding="utf-8",
        )
        syft_bin = write_launcher(self.dir, "syft", sys.executable, syft_script)
        res_cli = O.run_pipeline(
            self.binary, self.repo, self.dir / "r4-cli", ALL_TIERS,
            O.RunnerCapabilities(tools={"syft"}), commands={"syft": [str(syft_bin)]},
        )
        self.assertEqual(len(res_cli["handoff"]["reports"]), 1)
        self.assertEqual(res_cli["handoff"]["reports"][0]["root_ref"], "nuget:app/App.csproj;scope=all")
        self.assertEqual(coverage(res_cli["merged_sbom"]), "incomplete")
        self.assertIn("unresolved:nuget:app/App.csproj;framework=net8.0", res_cli["handoff"]["unresolved"])
        self.assertIn("unresolved:nuget:app/App.csproj;framework=net9.0", res_cli["handoff"]["unresolved"])
        req_cfgs = {(c["framework"], c["status"]) for c in res_cli["handoff"]["required_configurations"]}
        self.assertEqual(req_cfgs, {("net8.0", "unresolved"), ("net9.0", "unresolved")})

        # 2. Library callback returning only net8.0 MUST stay incomplete and record BOTH net8.0 and net9.0!
        dn8 = resolved_bom("App:1.0.0", {"App:1.0.0": ["LibA:1.0.0"], "LibA:1.0.0": []}, "pkg:nuget/{}@{}")
        res_cb = self.pipeline(
            lambda tool, *_: result(tool, dn8, scope="all", framework="net8.0", has_resolved_graph=True),
            build_runner(), out="r4-cb",
        )
        self.assertEqual(coverage(res_cb["merged_sbom"]), "incomplete")
        self.assertIn("unresolved:nuget:app/App.csproj;framework=net9.0", res_cb["handoff"]["unresolved"])
        req_cb = {(c["framework"], c["status"]) for c in res_cb["handoff"]["required_configurations"]}
        self.assertEqual(req_cb, {("net8.0", "handled"), ("net9.0", "unresolved")})

    def test_capped_inventory_cache_invalidation_and_moving_specs_r4_3(self) -> None:
        # 1. Capped --target-rows 1 omitting api/vendor/y.jar must NOT hit stale cache when y.jar changes!
        cache_dir = self.dir / "r4-cap-cache"
        syft_script = self.dir / "r4_cap_syft.py"
        syft_script.write_text(
            "import json, pathlib, sys, zipfile\n"
            "args = sys.argv[1:]\n"
            "target = pathlib.Path(next(a for a in args if a.startswith('dir:'))[4:])\n"
            "out = pathlib.Path(next(a for a in args if 'cyclonedx-json@1.6=' in a).split('=', 1)[1])\n"
            "with zipfile.ZipFile(target / 'vendor' / 'y.jar') as zf:\n"
            "    ver = '2.0.0' if '2.0.0' in zf.read('META-INF/MANIFEST.MF').decode() else '1.0.0'\n"
            "doc = {'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'metadata':{'component':{'type':'file','bom-ref':'r','name':str(target)}},'components':[{'type':'library','bom-ref':'c1','name':'core','version':'1.0.0','purl':'pkg:maven/org.example/core@1.0.0','properties':[{'name':'syft:location:0:path','value':'/api/pom.xml'}]},{'type':'library','bom-ref':'c2','name':'y','version':ver,'purl':f'pkg:maven/org.example/y@{ver}','properties':[{'name':'syft:location:0:path','value':'/api/vendor/y.jar'}]}]}\n"
            "out.write_text(json.dumps(doc), encoding='utf-8')\n",
            encoding="utf-8",
        )
        syft_bin = write_launcher(self.dir, "syft", sys.executable, syft_script)
        caps = O.RunnerCapabilities(tools={"syft"})
        self.commit({"api/pom.xml": pom("api", [("core", "1.0.0")]), "api/vendor/y.jar": self.jar("y", "1.0.0")})
        res1 = O.run_pipeline(self.binary, self.repo, self.dir / "cap-warm", ALL_TIERS, caps, commands={"syft": [str(syft_bin)]}, cache_dir=cache_dir, extra_snapshot_args=["--target-rows", "1"])
        self.assertIn("pkg:maven/org.example/y@1.0.0", component_purls(res1["merged_sbom"]))

        # Mutate ONLY omitted api/vendor/y.jar -> warm run MUST NOT reuse stale y@1.0.0!
        self.commit({"api/pom.xml": pom("api", [("core", "1.0.0")]), "api/vendor/y.jar": self.jar("y", "2.0.0")})
        res_warm = O.run_pipeline(self.binary, self.repo, self.dir / "cap-hit", ALL_TIERS, caps, commands={"syft": [str(syft_bin)]}, cache_dir=cache_dir, cache_read_only=True, extra_snapshot_args=["--target-rows", "1"])
        res_cold = O.run_pipeline(self.binary, self.repo, self.dir / "cap-cold", ALL_TIERS, caps, commands={"syft": [str(syft_bin)]}, extra_snapshot_args=["--target-rows", "1"])
        self.assertNotIn("pkg:maven/org.example/y@1.0.0", component_purls(res_warm["merged_sbom"]))
        self.assertIn("pkg:maven/org.example/y@2.0.0", component_purls(res_warm["merged_sbom"]))
        self.assertEqual(component_purls(res_warm["merged_sbom"]), component_purls(res_cold["merged_sbom"]))

        # 2. Moving unlocked dependency specs across Gradle, Cargo, and NuGet (plus exact positive controls).
        tool_sha = "a" * 64
        gradle = "plugins { id 'java' }\ndependencies {\n  implementation 'org.example:lib:1.+'\n}\n"
        gradle_rel = "plugins { id 'java' }\ndependencies {\n  implementation 'org.example:rel:latest.release'\n}\n"
        gradle_int = "plugins { id 'java' }\ndependencies {\n  implementation 'org.example:int:latest.integration'\n}\n"
        for label, bad_files, uid in (
            ("gradle-plus", {"g/build.gradle": gradle, "g/settings.gradle": "rootProject.name='g'\n"}, "gradle:g/settings.gradle"),
            ("gradle-latest-release", {"g/build.gradle": gradle_rel, "g/settings.gradle": "rootProject.name='g'\n"}, "gradle:g/settings.gradle"),
            ("gradle-latest-int", {"g/build.gradle": gradle_int, "g/settings.gradle": "rootProject.name='g'\n"}, "gradle:g/settings.gradle"),
            ("cargo-eq1", {"rs/Cargo.toml": '[package]\nname = "rs"\nversion = "0.1.0"\n\n[dependencies]\nfoo = "=1"\n'}, "cargo:rs/Cargo.toml"),
            ("cargo-eq12", {"rs/Cargo.toml": '[package]\nname = "rs"\nversion = "0.1.0"\n\n[dependencies]\nfoo = "=1.2"\n'}, "cargo:rs/Cargo.toml"),
            ("cargo-bad-lock", {"rs/Cargo.toml": '[package]\nname = "rs"\nversion = "0.1.0"\n\n[dependencies]\nfoo = "1.2.3"\n', "rs/Cargo.lock": "bad\n"}, "cargo:rs/Cargo.toml"),
            ("nuget-min", {"dn/App.csproj": csproj({"LibA": "1.0.0"})}, "nuget:dn/App.csproj"),
        ):
            with self.subTest(moving=label):
                s = json.loads(self.snapshot(bad_files, f"r4mv-{label}").read_bytes())
                unit = S.snapshot_units(s)[uid]
                self.assertTrue(S.has_moving_version(unit, s), f"{label} should be moving")
                self.assertIsNone(S.unit_cache_key(s, unit, tool="t", tool_digest=tool_sha))

        # Positive controls: Cargo =1.2.3 and NuGet [1.0.0] ARE exact and eligible!
        for label, ok_files, uid in (
            ("cargo-exact", {"rs/Cargo.toml": '[package]\nname = "rs"\nversion = "0.1.0"\n\n[dependencies]\nfoo = "=1.2.3"\n'}, "cargo:rs/Cargo.toml"),
            ("nuget-exact", {"dn/App.csproj": csproj({"LibA": "[1.0.0]"})}, "nuget:dn/App.csproj"),
        ):
            with self.subTest(exact=label):
                s = json.loads(self.snapshot(ok_files, f"r4ok-{label}").read_bytes())
                unit = S.snapshot_units(s)[uid]
                self.assertFalse(S.has_moving_version(unit, s), f"{label} should be exact")
                self.assertIsNotNone(S.unit_cache_key(s, unit, tool="t", tool_digest=tool_sha))

    def test_incomplete_registry_namespace_blocks_public_and_proxy_scoping_r4_4(self) -> None:
        # 1. Capped registry config coverage (--registry-configurations-per-ecosystem 1) blocks Setups B & D!
        reg_files = {
            "a/pom.xml": pom("a", [("http-core", "2.4.1")]),
            "b/pom.xml": pom("b", [("http-core", "2.4.1")], "<repositories><repository><id>priv</id><url>https://maven.example.com/repo</url></repository></repositories>"),
        }
        snap_cap = self.snapshot(reg_files, "reg-cap", extra_args=["--registry-configurations-per-ecosystem", "1"])
        doc_cap = json.loads(snap_cap.read_bytes())
        routes_cap = O.route_snapshot(self.binary, snap_cap, ALL_TIERS)
        for setup, extra in (("B", {}), ("D", {"allow_public_lookups": True})):
            caps = O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, osv_setup=setup, **extra)
            self.assertEqual(O.Planner(doc_cap, routes_cap, caps, spec_version="1.7").refusal("maven:b/pom.xml", "osv-scanner"), "registry_evidence_incomplete_public_lookup_blocked")
        # Setup C (approved internal mirror) still permitted; uncapped public positive control still permitted under B.
        caps_c = O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, private_feeds_accessible=True, osv_setup="C", maven_registry="https://maven.example.com/repo")
        self.assertEqual(O.Planner(doc_cap, routes_cap, caps_c, spec_version="1.7").refusal("maven:b/pom.xml", "osv-scanner"), "")
        snap_full = self.snapshot(reg_files, "reg-full")
        doc_full = json.loads(snap_full.read_bytes())
        routes_full = O.route_snapshot(self.binary, snap_full, ALL_TIERS)
        caps_b = O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, osv_setup="B")
        self.assertEqual(O.Planner(doc_full, routes_full, caps_b, spec_version="1.7").refusal("maven:a/pom.xml", "osv-scanner"), "")

        # 2. Partial namespace evidence (${env.TEST_GROUP} with --namespace maven:org.example) blocks B & D!
        ns_pom = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>org.public</groupId><artifactId>api</artifactId><version>1.0.0</version><dependencies><dependency><groupId>${env.TEST_GROUP}</groupId><artifactId>mystery</artifactId><version>1.0.0</version></dependency></dependencies></project>\n'
        snap_ns = self.snapshot({API: ns_pom}, "ns-partial", namespaces=["maven:org.example"])
        doc_ns = json.loads(snap_ns.read_bytes())
        routes_ns = O.route_snapshot(self.binary, snap_ns, ALL_TIERS)
        for setup, extra in (("B", {}), ("D", {"allow_public_lookups": True})):
            caps = O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, osv_setup=setup, **extra)
            self.assertEqual(O.Planner(doc_ns, routes_ns, caps, spec_version="1.7").refusal(f"maven:{API}", "osv-scanner"), "namespace_evidence_incomplete_public_lookup_blocked")

        # 3. Scheme-less HTTPS_PROXY + credential-bearing GOPROXY list withheld; Go env scoped to Go tools;
        #    non-static tools REFUSE to run (never silently falling back to direct egress)!
        self.commit({API: pom("api", [("http-core", "2.4.1")]), "go/go.mod": "module example.org/g\n\ngo 1.24\n"})
        snap_env = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "env-snap.json")[1])
        probe = self.dir / "env_probe.py"
        probe_log = self.dir / "env_probe_log.json"
        probe.write_text(
            "import json, os, pathlib, sys\n"
            "log = pathlib.Path(sys.argv[1])\n"
            "rows = json.loads(log.read_text()) if log.exists() else []\n"
            "rows.append({'args': sys.argv[2:], 'env': dict(os.environ)})\n"
            "log.write_text(json.dumps(rows))\n"
            "for a in sys.argv[2:]:\n"
            "    if 'report-' in a:\n"
            "        p = pathlib.Path(a.split('=')[-1])\n"
            "        if '-DoutputDirectory=' in a:\n"
            "            p.mkdir(parents=True, exist_ok=True); p = p / 'bom.json'\n"
            "        p.write_text(json.dumps({'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'components':[]}))\n"
            "        break\n",
            encoding="utf-8",
        )
        os.environ["GOPROXY"] = "https://u:CANARY1@mirror.invalid,direct"
        os.environ["HTTPS_PROXY"] = "u:CANARY2@proxy.invalid:8080"
        os.environ["GOPRIVATE"] = "git.internal.example/*"
        os.environ["GOSUMDB"] = "off"
        for k in ("GOPROXY", "HTTPS_PROXY", "GOPRIVATE", "GOSUMDB"):
            self.addCleanup(os.environ.pop, k, None)
        cmd = [sys.executable, str(probe), str(probe_log)]
        runner = O.CommandRunner(self.repo, snap_env, ALL_TIERS, self.dir / "env-work", caps=build_runner(), commands={"syft": cmd, "cyclonedx-maven-plugin": cmd, "cyclonedx-gomod": cmd})
        # Syft (static/offline) still runs with BOTH credentialed proxies and Go vars absent!
        r_syft = runner("syft", f"maven:{API}", "services/api", "maven", "unit")
        self.assertEqual(r_syft.exit_code, 0)
        # Non-static tools refuse with exit_code=126 instead of falling back to direct egress!
        r_mvn = runner("cyclonedx-maven-plugin", f"maven:{API}", "services/api", "maven", "unit")
        r_go = runner("cyclonedx-gomod", "go:go/go.mod", "go", "go", "unit")
        self.assertEqual(r_mvn.exit_code, 126)
        self.assertIn("credential_bearing_proxy_refused", r_mvn.error)
        self.assertEqual(r_go.exit_code, 126)
        self.assertIn("credential_bearing_proxy_refused", r_go.error)
        calls = json.loads(probe_log.read_text(encoding="utf-8"))
        self.assertEqual(len(calls), 1)  # ONLY syft ran!
        for forbidden in ("HTTPS_PROXY", "GOPROXY", "GOPRIVATE", "GOSUMDB"):
            self.assertNotIn(forbidden, calls[0]["env"])

        # With clean proxies: cyclonedx-gomod DOES get Go vars, while cyclonedx-maven-plugin does NOT!
        os.environ["GOPROXY"] = "https://proxy.golang.org,direct"
        os.environ["HTTPS_PROXY"] = "http://proxy.internal.example:8080"
        probe_log2 = self.dir / "env_probe_log2.json"
        cmd2 = [sys.executable, str(probe), str(probe_log2)]
        runner2 = O.CommandRunner(self.repo, snap_env, ALL_TIERS, self.dir / "env-work-2", caps=build_runner(), commands={"cyclonedx-maven-plugin": cmd2, "cyclonedx-gomod": cmd2})
        self.assertEqual(runner2("cyclonedx-maven-plugin", f"maven:{API}", "services/api", "maven", "unit").exit_code, 0)
        self.assertEqual(runner2("cyclonedx-gomod", "go:go/go.mod", "go", "go", "unit").exit_code, 0)
        calls2 = json.loads(probe_log2.read_text(encoding="utf-8"))
        self.assertEqual(len(calls2), 2)
        self.assertNotIn("GOPRIVATE", calls2[0]["env"])
        self.assertNotIn("GOPROXY", calls2[0]["env"])
        self.assertEqual(calls2[1]["env"].get("GOPRIVATE"), "git.internal.example/*")
        self.assertEqual(calls2[1]["env"].get("GOSUMDB"), "off")
        self.assertEqual(calls2[1]["env"].get("GOPROXY"), "https://proxy.golang.org,direct")

    def test_exclusions_dot_prefix_reactor_member_and_nested_archive_r4_5(self) -> None:
        # 1. Excluding .demo MUST NOT exclude demo, and Syft argv gets ./.demo/** (not ./demo/**).
        files = {
            "package.json": package_json("root", {"a": "1.0.0"}),
            ".demo/package.json": package_json("dotdemo", {"b": "1.0.0"}),
            "demo/package.json": package_json("demo", {"c": "1.0.0"}),
        }
        self.commit(files)
        called: list[str] = []

        def invoke(tool, subject, path, eco, kind):
            called.append(path)
            pkg = {".": "a", "demo": "c"}.get(path, "b")
            return result(tool, syft_bom("/scan", [(f"pkg:npm/{pkg}@1.0.0", "/package.json")]), scan_root="" if path == "." else path)

        res = self.pipeline(invoke, O.RunnerCapabilities(tools={"syft"}, exclude_paths={".demo": "hidden demo"}), out="dot-excl")
        self.assertIn("demo", called)
        self.assertNotIn(".demo", called)
        self.assertRow(res, "npm:.demo/package.json", status="excluded_by_policy")
        self.assertRow(res, "npm:demo/package.json", status="handled")
        snap = json.loads((self.dir / "dot-excl" / "snapshot.json").read_bytes())
        runner = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "dot-work", caps=O.RunnerCapabilities(tools={"syft"}, exclude_paths={".demo": "hidden demo"}))
        argv = runner._adjusted_template_argv(runner._template_for("syft", "npm:package.json", "npm", "unit"), ".", "unit")
        self.assertIn("./.demo/**", argv)
        self.assertNotIn("./demo", argv)
        # Absolute and parent-relative selectors are rejected cleanly.
        for bad in ("/etc/passwd", "../outside", "a/../b"):
            with self.subTest(bad_exclude=bad):
                with self.assertRaisesRegex(ValueError, "repository-relative"):
                    O.run_pipeline(self.binary, self.repo, self.dir / f"bad-ex-{abs(hash(bad))}", ALL_TIERS, O.RunnerCapabilities(exclude_paths={bad: "nope"}))

        # 2. Excluding a Maven reactor member excludes the WHOLE reactor unit before any build plugin runs;
        #    excluding an archive inherits exclusion to nested archive children!
        parent = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>root</artifactId><version>1.0.0</version><packaging>pom</packaging><modules><module>examples/demo</module></modules></project>\n'
        child = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><parent><groupId>org.example</groupId><artifactId>root</artifactId><version>1.0.0</version></parent><artifactId>demo</artifactId><dependencies><dependency><groupId>org.example</groupId><artifactId>d</artifactId><version>1.0.0</version></dependency></dependencies></project>\n'
        self.commit({"pom.xml": parent, "examples/demo/pom.xml": child, "examples/demo/a.zip": archive("nested/inner.jar")})
        invocations: list[str] = []
        res_rx = self.pipeline(
            lambda *a: (invocations.append(a[1]), self.generators(*a))[1],
            build_runner(exclude_paths={"examples/demo": "example reactor module and archive"}),
            out="rx-excl",
        )
        self.assertEqual(invocations, [])
        rx_row = self.assertRow(res_rx, "maven:pom.xml", status="excluded_by_policy")
        self.assertIn("examples/demo/pom.xml", rx_row["rationale"])
        self.assertRow(res_rx, "examples/demo/a.zip", status="excluded_by_policy")
        nested_row = self.assertRow(res_rx, "nested/inner.jar", status="excluded_by_policy")
        self.assertIn("excluded_by_parent_archive:examples/demo/a.zip", nested_row["rationale"])
        self.assertFalse(any(g.startswith("unresolved:") for g in res_rx["handoff"]["unresolved"]), res_rx["handoff"]["unresolved"])

    def test_single_quoted_wrapper_and_explicit_tool_code_inputs_r4_6(self) -> None:
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        snap = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "wrap-snap.json")[1])
        wrapper = self.dir / "wrapper.py"
        wrapper.write_text("# v1\n", encoding="utf-8")
        launcher = self.dir / "sq-syft"
        launcher.write_text(f"#!/bin/sh\nexec '{sys.executable}' '{wrapper}' \"$@\"\n", encoding="utf-8")
        launcher.chmod(0o755)
        r1 = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "w1")
        d1 = r1._composite_tool_digest("syft", str(launcher), "1.58.0")
        wrapper.write_text("# v2\n", encoding="utf-8")
        r2 = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "w2")
        d2 = r2._composite_tool_digest("syft", str(launcher), "1.58.0")
        self.assertNotEqual(d1, d2)

        # Explicit tool_code_inputs binds code files even when launcher does not mention them directly.
        helper = self.dir / "indirect_helper.py"
        helper.write_text("X = 1\n", encoding="utf-8")
        plain = self.dir / "plain-syft"
        plain.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
        plain.chmod(0o755)
        e1 = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "e1", tool_code_inputs={"syft": [helper]})._composite_tool_digest("syft", str(plain), "1.58.0")
        helper.write_text("X = 2\n", encoding="utf-8")
        e2 = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "e2", tool_code_inputs={"syft": [helper]})._composite_tool_digest("syft", str(plain), "1.58.0")
        self.assertNotEqual(e1, e2)

    def test_single_pass_nested_location_unobserved_withholding_and_root_identity_r4_7(self) -> None:
        # 1. Nested component with /pom.xml under scan_root="services/api" rebases ONCE (never services/api/services/api/pom.xml)!
        doc = resolved_bom("api:1.0.0", API_GRAPH)
        doc["components"][0]["components"] = [{
            "type": "library", "name": "inner", "version": "1.0.0", "bom-ref": "inner-ref",
            "purl": "pkg:maven/org.example/inner@1.0.0",
            "evidence": {"occurrences": [{"location": "/pom.xml"}]},
        }]
        doc["dependencies"].append({"ref": "inner-ref", "dependsOn": []})
        next(d for d in doc["dependencies"] if d["ref"].endswith("codec-base@1.8.0?type=jar"))["dependsOn"].append("inner-ref")
        res = self.one_unit(doc, out="nested-once", scan_root="services/api")
        merged = res["merged_sbom"]
        inner = next(c for c in merged["components"] if c["name"] == "codec-base")["components"][0]
        self.assertEqual(inner["evidence"]["occurrences"], [{"location": API}])
        self.assertNotIn("services/api/services/api", json.dumps(merged))
        # Reloading the saved subject SBOM preserves exact single-rebased path too!
        subj_raw = (self.dir / "nested-once" / res["handoff"]["reports"][0]["path"]).read_bytes()
        snap_p = self.dir / "nested-once" / "snapshot.json"
        snap_d = json.loads(snap_p.read_bytes())
        u = S.snapshot_units(snap_d)[f"maven:{API}"]
        reloaded, r_issues = S.accept_report(self.binary, snap_p, self.dir / "reload-w", O.subject_for_unit(snap_d, u), O.GeneratorResult("t", "1", 0, subj_raw, has_resolved_graph=True), expected_paths=S.unit_paths(u, snap_d))
        self.assertIsNotNone(reloaded, r_issues)
        self.assertNotIn("services/api/services/api", json.dumps(S.subject_document(reloaded)))

        # 2. Single node with valid services/api/pom.xml AND unobserved services/api/package-lock.json withholds unobserved location!
        mixed_loc = resolved_bom("api:1.0.0", API_GRAPH)
        mixed_loc["components"][0]["evidence"] = {"occurrences": [{"location": "/pom.xml"}, {"location": "/package-lock.json"}]}
        res_mix = self.one_unit(mixed_loc, out="unobs-loc", scan_root="services/api")
        self.assertNotIn("package-lock.json", json.dumps(res_mix["merged_sbom"]))
        self.assertNotEqual(coverage(res_mix["merged_sbom"]), "complete")
        row_mix = self.assertRow(res_mix, f"maven:{API}")
        self.assertIn("unobserved_location_withheld", row_mix["doubts"])

        # 3. Scoped npm root @acme/api accepted in BOTH combined and split forms!
        self.commit({"web/package.json": package_json("@acme/api", {"chalk": "5.3.0"}), "web/package-lock.json": package_lock("@acme/api", {"chalk": "5.3.0"})})
        for idx, (label, root_comp) in enumerate((
            ("combined", {"type": "application", "bom-ref": "r", "name": "@acme/api", "version": "1.0.0", "purl": "pkg:npm/%40acme/api@1.0.0"}),
            ("split", {"type": "application", "bom-ref": "r", "group": "@acme", "name": "api", "version": "1.0.0", "purl": "pkg:npm/%40acme/api@1.0.0"}),
        )):
            with self.subTest(scoped_npm=label):
                npm_doc = {
                    "bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1,
                    "metadata": {"component": root_comp},
                    "components": [{"type": "library", "bom-ref": "c", "name": "chalk", "version": "5.3.0", "purl": "pkg:npm/chalk@5.3.0"}],
                    "dependencies": [{"ref": "r", "dependsOn": ["c"]}, {"ref": "c", "dependsOn": []}],
                }
                res_npm = self.pipeline(lambda tool, *_: result(tool, npm_doc, has_resolved_graph=True), out=f"scoped-{idx}")
                self.assertRow(res_npm, "npm:web/package.json", status="handled")

        # 4. Contradictory Maven root PURL alone rejected BEFORE stopping fallback!
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        bad_purl = resolved_bom("api:1.0.0", API_GRAPH)
        bad_purl["metadata"]["component"]["group"] = "org.example"
        bad_purl["metadata"]["component"]["purl"] = "pkg:maven/org.example/wrong@9.9.9?type=jar"
        good_fb = syft_bom("/scan", [("pkg:maven/org.example/http-core@2.4.1", "/pom.xml")])
        res_fb = self.pipeline(
            lambda tool, *_: result(tool, good_fb if tool == "syft" else bad_purl, scan_root="services/api", has_resolved_graph=tool != "syft"),
            out="bad-purl-fb",
        )
        row_fb = self.assertRow(res_fb, f"maven:{API}", status="handled", generator="syft@1.0.0")
        self.assertEqual(row_fb["attempted_generators"][0]["issues"], ["wrong_root_identity"])

    def test_doc_wide_refs_streebog_17_and_timestamp_validation_r4_8(self) -> None:
        # 1. Duplicate bom-ref on metadata.supplier and dangling composition dependency ref are rejected!
        dup_sup = resolved_bom("api:1.0.0", API_GRAPH)
        dup_sup["metadata"]["supplier"] = {"name": "Example", "bom-ref": dup_sup["components"][0]["bom-ref"]}
        self.assertEqual(S.validate_report(cdx_bytes(dup_sup))[1], ["duplicate_bom_ref"])
        bad_comp = resolved_bom("api:1.0.0", API_GRAPH, compositions=[{"aggregate": "complete", "dependencies": ["bogus-ref"]}])
        self.assertEqual(S.validate_report(cdx_bytes(bad_comp))[1], ["dangling_composition_ref"])

        # 2. CycloneDX 1.7 Streebog-256 (64 hex) & Streebog-512 (128 hex) valid; wrong length and 1.6 rejected!
        streebog_17 = {
            "bomFormat": "CycloneDX", "specVersion": "1.7", "version": 1,
            "components": [{"type": "library", "name": "k", "version": "1", "bom-ref": "k", "hashes": [{"alg": "Streebog-256", "content": "a" * 64}, {"alg": "Streebog-512", "content": "b" * 128}]}],
        }
        self.assertEqual(S.validate_report(cdx_bytes(streebog_17))[1], [])
        self.assertEqual(validate_official_cyclonedx(streebog_17), [])
        bad_len = json.loads(json.dumps(streebog_17))
        bad_len["components"][0]["hashes"][0]["content"] = "a" * 62
        self.assertEqual(S.validate_report(cdx_bytes(bad_len))[1], ["malformed_component"])
        self.assertTrue(validate_official_cyclonedx(bad_len))
        streebog_16 = {**streebog_17, "specVersion": "1.6"}
        self.assertEqual(S.validate_report(cdx_bytes(streebog_16))[1], ["malformed_component"])
        self.assertTrue(validate_official_cyclonedx(streebog_16))

        # 3. Invalid --timestamp rejected early; valid RFC 3339 accepted!
        self.assertTrue(S.is_valid_rfc3339("2026-01-01T00:00:00Z"))
        self.assertTrue(S.is_valid_rfc3339("2026-01-01T00:00:00+02:00"))
        for bad_ts in ("bad-time", "2026-13-01T00:00:00Z", "2026-01-01 00:00:00"):
            self.assertFalse(S.is_valid_rfc3339(bad_ts))
            with self.assertRaisesRegex(ValueError, "RFC 3339"):
                S.validate_timestamp(bad_ts)
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        with self.assertRaisesRegex(ValueError, "RFC 3339"):
            O.run_pipeline(self.binary, self.repo, self.dir / "bad-ts", ALL_TIERS, O.RunnerCapabilities(), timestamp="bad-time")

        # 4. Custom CycloneDX 1.5 descriptor works cleanly under spec_version="1.5" (Finding #11).
        d15 = json.loads((DESCRIPTORS / "tier1-syft.json").read_text(encoding="utf-8"))
        for item in d15["descriptors"]:
            item["argv"] = [a.replace("cyclonedx-json@1.6=", "cyclonedx-json@1.5=") for a in item["argv"]]
        d15_path = self.dir / "tier1-15.json"
        d15_path.write_text(json.dumps(d15), encoding="utf-8")
        snap15 = self.snapshot({API: pom("api", [("http-core", "2.4.1")])}, "snap15")
        p15 = O.Planner(json.loads(snap15.read_bytes()), O.route_snapshot(self.binary, snap15, d15_path), O.RunnerCapabilities(tools={"syft"}), spec_version="1.5", descriptor_spec_versions=O.descriptor_spec_versions(d15_path))
        self.assertEqual(p15.refusal(f"maven:{API}", "syft"), "")

    def test_expanded_sensitive_redaction_and_pedigree_signatures_r4_9(self) -> None:
        doc = resolved_bom("api:1.0.0", API_GRAPH)
        comp = doc["components"][0]
        comp["properties"] = [
            {"name": "proto_rel", "value": "//user:CANARY1@host.invalid/root?sig=CANARY2"},
            {"name": "file_tok", "value": "file:///test?ApiToken=CANARY3"},
            {"name": "password", "value": "CANARY4"},
            {"name": "auth_hdr", "value": "Bearer CANARY5"},
            {"name": "amb_path", "value": "https://canary6.dot/extra/token@public.invalid/src"},
            {"name": "amb_query", "value": "https://canary7.dot?a=1@public.invalid/src"},
        ]
        comp["pedigree"] = {
            "ancestors": [{
                "type": "library", "name": "older", "version": "0.9.0", "bom-ref": "older-anc",
                "signature": {"algorithm": "RS256", "value": "ZmFrZQ=="},
            }],
        }
        res = self.one_unit(doc, out="r4-privacy")
        merged = res["merged_sbom"]
        self.assertEqual(validate_official_cyclonedx(merged), [])
        self.assertEqual(S.document_problems(merged), [])
        self.assertFalse(S.contains_sensitive_text(merged))
        for fname in ("merged.cdx.json", O.BUNDLE, res["handoff"]["reports"][0]["path"]):
            raw_text = (self.dir / "r4-privacy" / fname).read_text(encoding="utf-8")
            for n in range(1, 8):
                self.assertNotIn(f"CANARY{n}", raw_text, f"CANARY{n} leaked in {fname}")
                self.assertNotIn(f"canary{n}", raw_text, f"canary{n} leaked in {fname}")
        kept = next(c for c in merged["components"] if c["name"] == comp["name"])
        self.assertNotIn("signature", kept["pedigree"]["ancestors"][0])
        root = next(c for c in merged["components"] if c["bom-ref"] == API_KEY)
        self.assertIn("component_signature", {p["value"] for p in root["properties"] if p["name"] == S.PROPERTY + "not-carried"})

    def test_attempt_cleanup_and_streaming_export_limits_r4_10(self) -> None:
        self.commit({API: pom("api", [("http-core", "2.4.1")]), "big.bin": b"X" * 2048})
        snap = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "clean-snap.json")[1])
        fail_script = self.dir / "fail_mvn.py"
        fail_script.write_text("import sys\nsys.exit(2)\n", encoding="utf-8")
        work = self.dir / "clean-work"
        runner = O.CommandRunner(self.repo, snap, ALL_TIERS, work, caps=build_runner(), commands={"cyclonedx-maven-plugin": [sys.executable, str(fail_script)]})
        for _ in range(3):
            self.assertEqual(runner("cyclonedx-maven-plugin", f"maven:{API}", "services/api", "maven", "unit").exit_code, 2)
        leftover = [p.name for p in work.iterdir() if p.name.startswith(("tree-", "cwd-", "home-", "report-"))]
        self.assertEqual(leftover, [])
        # Streaming export enforces per-file and total byte caps cleanly.
        tree_oid = snap["map"]["source"]["tree"]
        with self.assertRaisesRegex(RuntimeError, "per-file limit"):
            O._raw_git_blob_export(self.repo, tree_oid, self.dir / "exp-file-cap", max_file_bytes=512)
        with self.assertRaisesRegex(RuntimeError, "total export byte limit"):
            O._raw_git_blob_export(self.repo, tree_oid, self.dir / "exp-total-cap", max_total_bytes=1024)

    # Round 5 adversarial regressions (Astra R5 #1–#10 & Gate)

    def test_cache_tamper_producer_exit_extra_cannot_pass_require_complete_and_lockfile_distinction_r5_1(self) -> None:
        # 1. Tampering sidecar producer/exit_code/extra_input_digests/caller_claims_resolved MUST NEVER pass --require-complete!
        files = {WEB: package_json("web", {"chalk": "5.3.0"}), "web/package-lock.json": package_lock("web", {"chalk": "5.3.0"})}
        self.commit(files)
        syft_script = self.dir / "r5_syft.py"
        syft_script.write_text(
            "import json, pathlib, sys\n"
            "out = pathlib.Path(next(a for a in sys.argv if 'cyclonedx-json@1.6=' in a).split('=', 1)[1])\n"
            "doc = {'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'metadata':{'component':{'type':'file','bom-ref':'r','name':'web'}},'components':[{'type':'library','bom-ref':'c','name':'chalk','version':'5.3.0','purl':'pkg:npm/chalk@5.3.0','properties':[{'name':'syft:location:0:path','value':'/web/package-lock.json'}]}]}\n"
            "out.write_text(json.dumps(doc), encoding='utf-8')\n",
            encoding="utf-8",
        )
        syft_bin = write_launcher(self.dir, "syft", sys.executable, syft_script)
        cache_dir = self.dir / "r5-cache"
        with redirect_stdout(io.StringIO()):
            code_warm = O.main(["--dircue", str(self.binary), "--tool", f"syft={syft_bin}", "--cache-dir", str(cache_dir), "--require-complete", "--out", str(self.dir / "r5-warm"), str(self.repo)])
        self.assertEqual(code_warm, 3)

        meta_path = next(cache_dir.glob("*.meta.json"))
        orig_meta = json.loads(meta_path.read_text(encoding="utf-8"))
        for label, mutate, ro in (
            ("producer-complete-ro", lambda m: m.__setitem__("producer", {"inventory": "complete", "graph": "complete"}), True),
            ("producer-complete-rw", lambda m: m.__setitem__("producer", {"inventory": "complete", "graph": "complete"}), False),
            ("bad-exit-127", lambda m: m["provenance"].__setitem__("exit_code", 127), True),
            ("bad-extra-input", lambda m: m["provenance"].__setitem__("extra_input_digests", [["unit_git_tree", "bad"]]), True),
            ("flip-resolved-true", lambda m: m.__setitem__("caller_claims_resolved", True), True),
        ):
            with self.subTest(tamper=label):
                bad = json.loads(json.dumps(orig_meta))
                mutate(bad)
                meta_path.write_text(json.dumps(bad), encoding="utf-8")
                buf = io.StringIO()
                cli = ["--dircue", str(self.binary), "--tool", f"syft={syft_bin}", "--cache-dir", str(cache_dir), "--require-complete", "--out", str(self.dir / f"r5-{label}"), str(self.repo)]
                if ro:
                    cli.insert(-1, "--cache-read-only")
                with redirect_stdout(buf):
                    exit_code = O.main(cli)
                self.assertEqual(exit_code, 3)
                self.assertNotEqual(json.loads(buf.getvalue())["coverage"], "complete")
                meta_path.write_text(json.dumps(orig_meta), encoding="utf-8")

        # 2. Lockfile distinction: npm ^1.2.0 with missing installed OR installed 2.0.0 refused for cdxgen,
        #    while valid 1.2.1 control is eligible and content-keyed static syft remains available.
        tool_sha = "a" * 64
        for label, pkgs, want_cdxgen in (
            ("missing-installed", {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "^1.2.0"}}}, False),
            ("out-of-range-200", {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "^1.2.0"}}, "node_modules/lib": {"version": "2.0.0"}}, False),
            ("transitive-mismatch", {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "^1.2.0"}}, "node_modules/lib": {"version": "1.2.1", "dependencies": {"sub": "^3.0.0"}}, "node_modules/sub": {"version": "4.0.0"}}, False),
            ("valid-121", {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "^1.2.0"}}, "node_modules/lib": {"version": "1.2.1", "dependencies": {"sub": "^3.0.0"}}, "node_modules/sub": {"version": "3.1.0"}}, True),
        ):
            with self.subTest(npm_lock=label):
                s = json.loads(self.snapshot({
                    WEB: package_json("w", {"lib": "^1.2.0"}),
                    "web/package-lock.json": json.dumps({"name": "w", "version": "1.0.0", "lockfileVersion": 3, "packages": pkgs}) + "\n",
                }, f"r5-lock-{label}").read_bytes())
                unit = S.snapshot_units(s)["npm:" + WEB]
                cdx_key = S.unit_cache_key(s, unit, tool="cdxgen", tool_digest=tool_sha, repo_root=self.repo)
                syft_key = S.unit_cache_key(s, unit, tool="syft", tool_digest=tool_sha, repo_root=self.repo, content_keyed_static=True)
                self.assertEqual(cdx_key is not None, want_cdxgen)
                self.assertIsNotNone(syft_key)
                # Without repo_root, declaration-table-only lockfile cannot verify installed graph for cdxgen!
                self.assertIsNone(S.unit_cache_key(s, unit, tool="cdxgen", tool_digest=tool_sha, repo_root=None))

        # 3. Default routing on a real Cargo.lock without profile.lockfiles.contexts[] match (Finding #10).
        cargo_snap = self.snapshot({
            "Cargo.toml": '[package]\nname = "rs"\nversion = "0.1.0"\n\n[dependencies]\nfoo = "1.2.3"\n',
            "Cargo.lock": 'version = 3\n\n[[package]]\nname = "rs"\nversion = "0.1.0"\ndependencies = ["foo"]\n\n[[package]]\nname = "foo"\nversion = "1.2.3"\n',
        }, "r5-cargo-lock")
        cargo_doc = json.loads(cargo_snap.read_bytes())
        cargo_planner = O.Planner(cargo_doc, O.route_snapshot(self.binary, cargo_snap, ALL_TIERS), build_runner())
        self.assertEqual(cargo_planner.order("cargo:Cargo.toml"), ["cdxgen", "syft"])

    def test_scope_only_explicit_configurations_never_drop_missing_scope_r5_2(self) -> None:
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        rt_cb = lambda tool, *_: result(tool, resolved_bom("api:1.0.0", API_GRAPH), scope="runtime", has_resolved_graph=True)

        # Request ONLY scope="all" while callback returns scope="runtime" -> MUST NOT be complete!
        res_all = self.pipeline(rt_cb, build_runner(), out="r5-scope-all", explicit_configurations={f"maven:{API}": [("all", "", "")]})
        self.assertEqual(coverage(res_all["merged_sbom"]), "incomplete")
        self.assertIn(f"unresolved:maven:{API};scope=all", res_all["handoff"]["unresolved"])
        self.assertEqual([(c["scope"], c["status"], c["policy"]) for c in res_all["handoff"]["required_configurations"]], [("all", "unresolved", "explicit")])

        # Request BOTH runtime and all -> runtime handled, all unresolved, coverage incomplete!
        res_both = self.pipeline(rt_cb, build_runner(), out="r5-scope-both", explicit_configurations={f"maven:{API}": [("runtime", "", ""), ("all", "", "")]})
        self.assertEqual(coverage(res_both["merged_sbom"]), "incomplete")
        self.assertIn(f"unresolved:maven:{API};scope=all", res_both["handoff"]["unresolved"])
        self.assertEqual({(c["scope"], c["status"]) for c in res_both["handoff"]["required_configurations"]}, {("runtime", "handled"), ("all", "unresolved")})

    def test_root_ecosystem_mismatch_and_dotnet_unverified_root_r5_3(self) -> None:
        # 1. npm project api@1.0.0 receiving nuget/golang/pypi root PURLs MUST be rejected with wrong_root_identity!
        self.commit({WEB: package_json("api", {"chalk": "5.3.0"}), "web/package-lock.json": package_lock("api", {"chalk": "5.3.0"})})
        for idx, purl_fmt in enumerate(("pkg:nuget/{}@{}", "pkg:golang/{}@{}", "pkg:pypi/{}@{}")):
            with self.subTest(purl=purl_fmt):
                bad_doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["chalk:5.3.0"], "chalk:5.3.0": []}, purl_fmt)
                bad_doc["components"][0]["purl"] = "pkg:npm/chalk@5.3.0"
                res = self.pipeline(lambda tool, *_: result(tool, bad_doc, has_resolved_graph=True), build_runner(), out=f"r5-eco-{idx}")
                self.assertEqual(self.assertRow(res, "npm:" + WEB, status="failed")["attempted_generators"][0]["issues"], ["wrong_root_identity"])
                self.assertNotEqual(coverage(res["merged_sbom"]), "complete")

        # 2. .NET project with PackageId=App/Version=1.0.0 receiving Other@9.0.0 -> LibA without snapshot root identity
        #    MUST preserve root_identity_unverified doubt and NEVER claim complete!
        dn_proj = '<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net8.0</TargetFramework><PackageId>App</PackageId><Version>1.0.0</Version></PropertyGroup><ItemGroup><PackageReference Include="LibA" Version="1.0.0" /></ItemGroup></Project>\n'
        self.commit({"app/App.csproj": dn_proj})
        wrong_dn = resolved_bom("Other:9.0.0", {"Other:9.0.0": ["LibA:1.0.0"], "LibA:1.0.0": []}, "pkg:nuget/{}@{}")
        res_dn = self.pipeline(lambda tool, *_: result(tool, wrong_dn, scope="all", has_resolved_graph=True), build_runner(), out="r5-dn-root")
        self.assertNotEqual(coverage(res_dn["merged_sbom"]), "complete")
        self.assertIn("root_identity_unverified", self.assertRow(res_dn, "nuget:app/App.csproj")["doubts"])

    def test_network_policy_validation_all_proxy_query_and_go_pass_env_r5_4(self) -> None:
        self.commit({
            API: pom("api", [("http-core", "2.4.1")], "<repositories><repository><id>priv</id><url>https://maven.example.com/repo</url></repository></repositories>"),
            "go/go.mod": "module example.org/g\n\ngo 1.24\n",
        })
        snap_p = self.dir / "r5-net.json"
        snap = json.loads(O.capture_snapshot(self.binary, self.repo, snap_p)[1])
        routes = O.route_snapshot(self.binary, snap_p, ALL_TIERS)

        # 1. Invalid osv_setup and invalid Setup C maven_registry rejected consistently!
        bad_caps = O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, private_feeds_accessible=True, osv_setup="B_typo")
        with self.assertRaisesRegex(ValueError, "unsupported osv_setup"):
            O.Planner(snap, routes, bad_caps, spec_version="1.7")
        with self.assertRaisesRegex(ValueError, "unsupported osv_setup"):
            O.run_pipeline(self.binary, self.repo, self.dir / "r5-bad-setup", ALL_TIERS, bad_caps, spec_version="1.7")
        for bad_reg in ("https://repo.maven.apache.org/maven2", " https://maven.example.com/repo ", "https://u:p@maven.example.com/repo", "https://maven.example.com/repo?token=CANARY"):
            with self.subTest(bad_reg=bad_reg):
                c = O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, private_feeds_accessible=True, osv_setup="C", maven_registry=bad_reg)
                with self.assertRaises(ValueError):
                    O.Planner(snap, routes, c, spec_version="1.7")
                with self.assertRaises(ValueError):
                    O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / f"r5-reg-{abs(hash(bad_reg))}", caps=c)

        # 2. ALL_PROXY (and lowercase all_proxy) with credentials, query-bearing HTTPS_PROXY, and --pass-env GOPROXY scoping!
        probe = self.dir / "r5_env_probe.py"
        probe_log = self.dir / "r5_env_log.json"
        probe.write_text(
            "import json, os, pathlib, sys\n"
            "log = pathlib.Path(sys.argv[1])\n"
            "rows = json.loads(log.read_text()) if log.exists() else []\n"
            "rows.append({'env': dict(os.environ)})\n"
            "log.write_text(json.dumps(rows))\n"
            "for a in sys.argv[2:]:\n"
            "    if 'report-' in a:\n"
            "        p = pathlib.Path(a.split('=')[-1])\n"
            "        if '-DoutputDirectory=' in a: p.mkdir(parents=True, exist_ok=True); p = p / 'bom.json'\n"
            "        p.write_text(json.dumps({'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'components':[]}))\n"
            "        break\n",
            encoding="utf-8",
        )
        cmd = [sys.executable, str(probe), str(probe_log)]
        for var, val in (("ALL_PROXY", "http://u:CANARY1@proxy.invalid:8080"), ("all_proxy", "http://u:CANARY2@proxy.invalid:8080"), ("HTTPS_PROXY", "http://proxy.invalid:8080?token=CANARY3")):
            with self.subTest(proxy_var=var):
                os.environ[var] = val
                try:
                    runner = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / f"r5-p-{var}", caps=build_runner(private_feeds_accessible=True), commands={"syft": cmd, "cyclonedx-maven-plugin": cmd})
                    self.assertEqual(runner("cyclonedx-maven-plugin", f"maven:{API}", "services/api", "maven", "unit").exit_code, 126)
                    self.assertEqual(runner("syft", f"maven:{API}", "services/api", "maven", "unit").exit_code, 0)
                    last_env = json.loads(probe_log.read_text(encoding="utf-8"))[-1]["env"]
                    self.assertNotIn(var, last_env)
                finally:
                    os.environ.pop(var, None)

        # Explicit pass_env=["GOPROXY"] stays strictly in Go tools, NEVER leaking to syft or Maven!
        os.environ["GOPROXY"] = "https://u:CANARY4@mirror.invalid,direct"
        self.addCleanup(os.environ.pop, "GOPROXY", None)
        probe_log_go = self.dir / "r5_go_log.json"
        cmd_go = [sys.executable, str(probe), str(probe_log_go)]
        r_go = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "r5-go-pass", caps=build_runner(private_feeds_accessible=True), pass_env=["GOPROXY"], commands={"syft": cmd_go, "cyclonedx-maven-plugin": cmd_go, "cyclonedx-gomod": cmd_go})
        self.assertEqual(r_go("syft", f"maven:{API}", "services/api", "maven", "unit").exit_code, 0)
        self.assertEqual(r_go("cyclonedx-maven-plugin", f"maven:{API}", "services/api", "maven", "unit").exit_code, 0)
        self.assertEqual(r_go("cyclonedx-gomod", "go:go/go.mod", "go", "go", "unit").exit_code, 0)
        calls_go = json.loads(probe_log_go.read_text(encoding="utf-8"))
        self.assertNotIn("GOPROXY", calls_go[0]["env"])  # syft
        self.assertNotIn("GOPROXY", calls_go[1]["env"])  # maven
        self.assertEqual(calls_go[2]["env"].get("GOPROXY"), "https://u:CANARY4@mirror.invalid,direct")  # cyclonedx-gomod

    def test_excluded_go_source_input_and_capped_unassigned_exclusion_r5_5(self) -> None:
        demo = HERE / "fixtures" / "polyglot-demo" / "cmd" / "orders"
        go_files = {
            "go.mod": (demo / "go.mod").read_bytes(),
            "go.sum": (demo / "go.sum").read_bytes(),
            "tools/main.go": (demo / "main.go").read_bytes(),
            "tools/side.jar": self.jar("side", "1.0.0"),
        }
        self.commit(go_files)
        go_bom = json.loads((HERE / "pinned-outputs/cyclonedx-gomod-1.12.0-orders.cdx.json").read_text(encoding="utf-8"))
        for label, excl in (("subtree-tools", {"tools": "excluded tools"}), ("input-gosum", {"go.sum": "excluded sum"})):
            with self.subTest(exclude=label):
                called: list[str] = []
                res = self.pipeline(
                    lambda tool, subj, *_: (called.append(subj), result(tool, go_bom, scope="all", has_resolved_graph=True))[1],
                    build_runner(exclude_paths=excl), out=f"r5-go-{label}",
                )
                self.assertNotIn("go:go.mod", called)
                if label == "subtree-tools":
                    self.assertEqual(called, [])
                self.assertRow(res, "go:go.mod", status="excluded_by_policy")
                self.assertNotEqual(coverage(res["merged_sbom"]), "complete")
                self.assertIn("excluded_by_policy:go:go.mod", res["handoff"]["unresolved"])

        # Assert actual exported tree physically omits excluded standalone target files when exporting for non-excluded unit!
        snap_ex = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "r5-go-ex.json")[1])
        exp_dir = self.dir / "r5-exported-check"
        O._raw_git_blob_export(self.repo, snap_ex["map"]["source"]["tree"], exp_dir, exclude_paths={"tools/side.jar": "excluded jar"})
        self.assertTrue((exp_dir / "go.mod").is_file())
        self.assertFalse((exp_dir / "tools" / "side.jar").exists())

        # Capped --target-rows 1 with --exclude zz/yarn.lock records caller exclusion on unassigned fallback AND preserves target omission!
        self.commit({"a.jar": self.jar("a", "1.0.0"), "zz/yarn.lock": "# yarn lockfile v1\n"})
        res_cap = self.pipeline(self.generators, build_runner(exclude_paths={"zz/yarn.lock": "lockfile out of scope"}), out="r5-cap-excl", extra_snapshot_args=["--target-rows", "1"])
        self.assertRow(res_cap, "unassigned:zz/yarn.lock", status="excluded_by_policy", rationale="lockfile out of scope")
        self.assertIn("excluded_by_policy:zz/yarn.lock", res_cap["handoff"]["unresolved"])
        self.assertIn("target_enumeration_incomplete", res_cap["handoff"]["unresolved"])

    def test_typed_ref_sets_archive_only_occurrences_and_rfc3339_offset_r5_6(self) -> None:
        # 1. Separate reference sets: metadata supplier bom-ref CANNOT be target of provides or compositions.dependencies,
        #    and compositions.vulnerabilities MUST reference an actual vulnerability bom-ref!
        base = resolved_bom("api:1.0.0", API_GRAPH)
        base["components"][0]["supplier"] = {"name": "Example Supplier", "bom-ref": "supp"}
        p_supp = json.loads(json.dumps(base))
        p_supp["dependencies"][0]["provides"] = ["supp"]
        self.assertEqual(S.validate_report(cdx_bytes(p_supp))[1], ["dangling_dependency_target"])
        c_supp = json.loads(json.dumps(base))
        c_supp["compositions"] = [{"aggregate": "complete", "dependencies": ["supp"]}]
        self.assertEqual(S.validate_report(cdx_bytes(c_supp))[1], ["dangling_composition_ref"])
        c_vuln = json.loads(json.dumps(base))
        c_vuln["compositions"] = [{"aggregate": "complete", "vulnerabilities": ["missing-vuln-id"]}]
        self.assertEqual(S.validate_report(cdx_bytes(c_vuln))[1], ["dangling_composition_ref"])

        # 2. Archive member chains are ONLY permitted under observed archives, NEVER under pom.xml!
        for bad_occ in ("/pom.xml:some/other.jar", "/pom.xml!/x/y", "/pom.xml:../bad"):
            with self.subTest(bad_occ=bad_occ):
                bad_doc = resolved_bom("api:1.0.0", API_GRAPH)
                bad_doc["components"][0]["evidence"] = {"occurrences": [{"location": bad_occ}]}
                res = self.one_unit(bad_doc, out=f"r5-occ-{abs(hash(bad_occ))}", scan_root="services/api")
                self.assertNotEqual(coverage(res["merged_sbom"]), "complete")
                self.assertNotIn("some/other.jar", json.dumps(res["merged_sbom"]))
                self.assertNotIn("!/x/y", json.dumps(res["merged_sbom"]))
                self.assertNotIn("../bad", json.dumps(res["merged_sbom"]))

        # 3. RFC 3339 timezone offset minutes must be 00-59!
        self.assertFalse(S.is_valid_rfc3339("2026-01-01T00:00:00+02:99"))
        self.assertFalse(S.is_valid_rfc3339("2026-01-01T00:00:00+00:60"))
        self.assertFalse(S.is_valid_rfc3339("2026-01-01T00:00:00+24:00"))
        self.assertTrue(S.is_valid_rfc3339("2026-01-01T00:00:00+02:30"))

    def test_camel_case_basic_quoted_secrets_and_purl_qualifier_sanitization_r5_7(self) -> None:
        doc = resolved_bom("api:1.0.0", API_GRAPH)
        doc["components"][0]["properties"] = [
            {"name": "accessToken", "value": "CANARY1"},
            {"name": "clientSecret", "value": "CANARY2"},
            {"name": "dbPassword", "value": "CANARY3"},
            {"name": "note1", "value": "Authorization: Basic CANARY4"},
            {"name": "note2", "value": 'token="CANARY5"'},
        ]
        # Transitive Maven dependency with percent-encoded credential-bearing repository_url in BOTH purl and bom-ref!
        secret_ref = "pkg:maven/org.example/extra@1.0.0?repository_url=https%3A%2F%2Fu%3ACANARY6%40repo.invalid"
        doc["components"].append({"type": "library", "bom-ref": secret_ref, "name": "extra", "version": "1.0.0", "purl": secret_ref})
        doc["dependencies"].append({"ref": secret_ref, "dependsOn": []})
        next(d for d in doc["dependencies"] if d["ref"].endswith("codec-base@1.8.0?type=jar"))["dependsOn"].append(secret_ref)
        res = self.one_unit(doc, out="r5-secrets")
        merged = res["merged_sbom"]
        self.assertEqual(S.document_problems(merged), [])
        self.assertEqual(validate_official_cyclonedx(merged), [])
        self.assertFalse(S.contains_sensitive_text(merged))
        self.assertNotEqual(coverage(merged), "complete")
        for fname in ("merged.cdx.json", O.BUNDLE, res["handoff"]["reports"][0]["path"]):
            raw_text = (self.dir / "r5-secrets" / fname).read_text(encoding="utf-8")
            for n in range(1, 7):
                self.assertNotIn(f"CANARY{n}", raw_text, f"CANARY{n} leaked in {fname}")
        # Control: valid scoped npm PURL is NOT stripped or flagged as sensitive!
        self.assertEqual(S._sanitize_purl("pkg:npm/%40acme/api@1.0.0"), ("pkg:npm/%40acme/api@1.0.0", False))
        self.assertFalse(S.contains_sensitive_text({"purl": "pkg:npm/%40acme/api@1.0.0"}))

    def test_flat_uuid_mountpoint_determinism_win_launcher_and_missing_code_input_r5_8(self) -> None:
        # 1. Flat UUID component with BuildRoot host path produces identical pkg-<hash>-1 across two mount points!
        def flat_doc(prefix: str) -> dict:
            return {
                "bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1,
                "components": [{
                    "type": "library", "bom-ref": "11111111-2222-4333-8444-555555555555",
                    "name": "http-core", "version": "2.4.1", "purl": "pkg:maven/org.example/http-core@2.4.1",
                    "properties": [{"name": "BuildRoot", "value": f"{prefix}/config.txt"}],
                }],
            }
        sa = S.make_slice(S.Subject(f"maven:{API}"), flat_doc("/tmp/mount-alpha"), O.GeneratorResult("osv-scanner", "2.8.1", 0, checkout="/tmp/mount-alpha"))
        sb = S.make_slice(S.Subject(f"maven:{API}"), flat_doc("/tmp/mount-beta"), O.GeneratorResult("osv-scanner", "2.8.1", 0, checkout="/tmp/mount-beta"))
        self.assertEqual(sa.components[0]["bom-ref"], sb.components[0]["bom-ref"])
        self.assertEqual(S.json_bytes(S.subject_document(sa)), S.json_bytes(S.subject_document(sb)))

        # 2. Launcher parsing chosen by launcher format (both #! POSIX single-quoted AND @ Windows .cmd double-quoted)!
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        snap = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "r5-wrap.json")[1])
        wrapper = self.dir / "r5_wrap.py"
        wrapper.write_text("# v1\n", encoding="utf-8")
        posix_l = self.dir / "r5-syft.sh"
        posix_l.write_text(f"#!/bin/sh\nexec '{sys.executable}' '{wrapper}' \"$@\"\n", encoding="utf-8")
        posix_l.chmod(0o755)
        win_l = self.dir / "r5-syft.cmd"
        win_l.write_text(f'@"{sys.executable}" "{wrapper}" %*\n', encoding="utf-8")
        win_l.chmod(0o755)
        r = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "r5-w")
        dp1, dw1 = r._composite_tool_digest("syft", str(posix_l), "1.58.0"), r._composite_tool_digest("syft", str(win_l), "1.58.0")
        wrapper.write_text("# v2\n", encoding="utf-8")
        dp2, dw2 = r._composite_tool_digest("syft", str(posix_l), "1.58.0"), r._composite_tool_digest("syft", str(win_l), "1.58.0")
        self.assertNotEqual(dp1, dp2)
        self.assertNotEqual(dw1, dw2)

        # 3. Missing declared tool_code_inputs raises FileNotFoundError instead of silently matching no inputs!
        with self.assertRaises(FileNotFoundError):
            O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "r5-missing-in", tool_code_inputs={"syft": [self.dir / "does-not-exist.py"]})

    def test_export_limit_cleans_up_partial_tree_and_returns_bounded_error_r5_9(self) -> None:
        self.commit({API: pom("api", [("http-core", "2.4.1")]), "big.bin": b"B" * 1234})
        snap = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "r5-exp-snap.json")[1])
        work = self.dir / "r5-exp-work"
        with mock.patch.object(O, "MAX_EXPORT_FILE_BYTES", 512):
            # Direct CommandRunner returns bounded exit_code=125 and leaves ZERO partial tree-* dirs!
            runner = O.CommandRunner(self.repo, snap, ALL_TIERS, work, commands={"syft": [sys.executable, "-c", "pass"]})
            res_cmd = runner("syft", f"maven:{API}", "services/api", "maven", "unit")
            self.assertEqual(res_cmd.exit_code, 125)
            self.assertIn("export_limit_exceeded", res_cmd.error)
            self.assertEqual([p.name for p in work.iterdir() if p.name.startswith("tree-")], [])
            # Full run_pipeline completes cleanly with bundle.json instead of crashing after snapshot.json!
            res_pipe = O.run_pipeline(
                self.binary, self.repo, self.dir / "r5-exp-out", ALL_TIERS,
                O.RunnerCapabilities(tools={"syft"}), commands={"syft": [sys.executable, "-c", "pass"]},
            )
            self.assertTrue((self.dir / "r5-exp-out" / O.BUNDLE).is_file())
            self.assertRow(res_pipe, f"maven:{API}", status="failed")

    # Round 6 adversarial regressions (Astra R6 #1–#10)

    def test_unresolved_maven_coords_vs_omitted_inherited_and_literal_r6_1(self) -> None:
        base_xml = pom("api", [("lib", "1.0.0")])
        api_999 = resolved_bom("api:9.9.9", {"api:9.9.9": ["lib:1.0.0"], "lib:1.0.0": []})
        api_100 = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        # 1. Explicit empty <version/>: accepted with root_identity_unverified doubt, NEVER complete (fresh AND cached)!
        self.commit({API: base_xml.replace("<version>1.0.0</version>", "<version/>", 1)})
        res_empty = self.pipeline(lambda tool, *_: result(tool, api_999, has_resolved_graph=True), build_runner(), out="r6-empty-ver")
        self.assertNotEqual(coverage(res_empty["merged_sbom"]), "complete")
        row_e = self.assertRow(res_empty, f"maven:{API}", status="handled", inventory="unknown", graph="unknown")
        self.assertIn("root_identity_unverified", row_e["doubts"])

        # 2. Control: literal <version>1.0.0</version> with api:9.9.9 MUST fail wrong_root_identity!
        self.commit({API: base_xml})
        res_lit = self.pipeline(lambda tool, *_: result(tool, api_999, has_resolved_graph=True), build_runner(), out="r6-lit-ver")
        self.assertEqual(self.assertRow(res_lit, f"maven:{API}", status="failed")["attempted_generators"][0]["issues"], ["wrong_root_identity"])

        # 3. Explicit <groupId/> with <parent>: NEVER inherits parent group -> root_identity_unverified, NEVER complete!
        empty_grp_xml = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><parent><groupId>org.example</groupId><artifactId>par</artifactId><version>1.0.0</version></parent><groupId/><artifactId>api</artifactId><version>1.0.0</version><dependencies><dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>1.0.0</version></dependency></dependencies></project>\n'
        self.commit({API: empty_grp_xml})
        res_eg = self.pipeline(lambda tool, *_: result(tool, api_100, has_resolved_graph=True), build_runner(), out="r6-empty-grp")
        self.assertNotEqual(coverage(res_eg["merged_sbom"]), "complete")
        self.assertIn("root_identity_unverified", self.assertRow(res_eg, f"maven:{API}")["doubts"])

        # 4. Genuinely omitted <groupId> & <version> with valid 3-part <parent>: inherits org.example:api:1.0.0 cleanly!
        parent_pom = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>par</artifactId><version>1.0.0</version><packaging>pom</packaging></project>\n'
        omit_child = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><parent><groupId>org.example</groupId><artifactId>par</artifactId><version>1.0.0</version><relativePath>../pom.xml</relativePath></parent><artifactId>api</artifactId><dependencies><dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>1.0.0</version></dependency></dependencies></project>\n'
        self.commit({"services/pom.xml": parent_pom, API: omit_child})
        res_inh_bad = self.pipeline(lambda tool, *_: result(tool, api_999, has_resolved_graph=True), build_runner(), out="r6-inh-bad")
        self.assertEqual(self.assertRow(res_inh_bad, f"maven:{API}", status="failed")["attempted_generators"][0]["issues"], ["wrong_root_identity"])
        res_inh_ok = self.pipeline(lambda tool, *_: result(tool, api_100, has_resolved_graph=True), build_runner(), out="r6-inh-ok")
        self.assertNotIn("root_identity_unverified", self.assertRow(res_inh_ok, f"maven:{API}", status="handled")["doubts"])

        # 5. Omitted <version> with NO <parent>: root_identity_unverified, NEVER complete!
        self.commit({API: base_xml.replace("<version>1.0.0</version>", "", 1)})
        res_nv = self.pipeline(lambda tool, *_: result(tool, api_999, has_resolved_graph=True), build_runner(), out="r6-no-ver")
        self.assertNotEqual(coverage(res_nv["merged_sbom"]), "complete")
        self.assertIn("root_identity_unverified", self.assertRow(res_nv, f"maven:{API}")["doubts"])

    def test_publication_secrets_opaque_ref_cli_stderr_and_routing_r6_2(self) -> None:
        # 1. All 6 Astra R6 property markers tested BOTH as non-allowlisted AND inside allowlisted cdx: namespace!
        raw_props = [
            {"name": "DBPassword", "value": "CANARY1"},
            {"name": "GHToken", "value": "CANARY2"},
            {"name": "note", "value": "Authorization: token CANARY3"},
            {"name": "note2", "value": 'Authorization: Digest username="u",response="CANARY4"'},
            {"name": "note3", "value": "aws_secret_access_key=CANARY5"},
            {"name": "note7", "value": '{"password":"CANARY9"}'},
            {"name": "cdx:test:DBPassword", "value": "CANARY10"},
            {"name": "cdx:test:GHToken", "value": "CANARY11"},
            {"name": "cdx:test:note", "value": "Authorization: token CANARY12"},
            {"name": "cdx:test:note2", "value": 'Authorization: Digest username="u",response="CANARY13"'},
            {"name": "cdx:test:note3", "value": "aws_secret_access_key=CANARY14"},
            {"name": "cdx:test:note7", "value": '{"password":"CANARY15"}'},
        ]
        # Independent pre-sanitization check: contains_sensitive_text detects EVERY single one!
        for p in raw_props:
            self.assertTrue(S.contains_sensitive_text(p), p)
        doc = resolved_bom("api:1.0.0", API_GRAPH)
        doc["components"][0]["properties"] = raw_props
        # Replace codec bom-ref with opaque prefixed PURL containing percent-encoded credentials!
        old_codec = next(c["bom-ref"] for c in doc["components"] if c["name"] == "codec-base")
        bad_ref = "node-1:pkg:maven/org.example/codec-base@1.8.0?repository_url=https%3A%2F%2Fu%3ACANARY8%40repo.example"
        self.assertTrue(S.contains_sensitive_text(bad_ref))
        doc = json.loads(json.dumps(doc).replace(json.dumps(old_codec), json.dumps(bad_ref)))
        next(c for c in doc["components"] if c["name"] == "codec-base")["purl"] = "pkg:maven/org.example/codec-base@1.8.0?type=jar"
        res = self.one_unit(doc, out="r6-secrets")
        merged = res["merged_sbom"]
        self.assertEqual(S.document_problems(merged), [])
        self.assertEqual(validate_official_cyclonedx(merged), [])
        self.assertFalse(S.contains_sensitive_text(merged))
        self.assertNotEqual(coverage(merged), "complete")
        # Independently check ACTUAL BYTES on disk across merged, per-subject, and bundle files!
        for fname in ("merged.cdx.json", O.BUNDLE, res["handoff"]["reports"][0]["path"]):
            raw_text = (self.dir / "r6-secrets" / fname).read_text(encoding="utf-8")
            self.assertNotIn("CANARY", raw_text, f"CANARY leaked in {fname}")

        # 2. CLI rejects credential-bearing --maven-registry cleanly WITHOUT reflecting the URL or CANARY!
        with self.assertRaises(SystemExit) as cm:
            O.main([
                "--dircue", str(self.binary), "--osv-setup", "C",
                "--maven-registry", "https://u:TESTCANARY@mirror.example/repo",
                "--out", str(self.dir / "r6-cli-bad-reg"), str(self.repo),
            ])
        self.assertNotIn("TESTCANARY", str(cm.exception))
        self.assertNotIn("mirror.example", str(cm.exception))

        # 3. Routing: trailing dot public host rejected; " C " canonicalized consistently; direct CommandRunner enforces C/D!
        with self.assertRaises(ValueError):
            O.validate_maven_registry("https://repo.maven.apache.org./maven2")
        self.commit({API: pom("api", [("http-core", "2.4.1")], "<repositories><repository><id>priv</id><url>https://maven.example.com/repo</url></repository></repositories>")})
        snap_p = self.dir / "r6-priv.json"
        snap = json.loads(O.capture_snapshot(self.binary, self.repo, snap_p)[1])
        routes = O.route_snapshot(self.binary, snap_p, ALL_TIERS)
        caps_c_ws = O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, private_feeds_accessible=True, osv_setup=" C ", maven_registry="https://maven.example.com/repo")
        self.assertEqual(caps_c_ws.osv_setup, "C")
        runner_c = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "r6-rc", caps=caps_c_ws, routes=routes)
        _, norm_argv, setup_tag = runner_c.tool_identity("osv-scanner", f"maven:{API}", "services/api", "maven", "unit")
        self.assertEqual(setup_tag, "C")
        self.assertIn("--maven-registry=https://maven.example.com/repo", norm_argv)

        # Direct CommandRunner calls bypassing Planner MUST refuse Setup C without mirror and Setup D without allow_public_lookups!
        for label, bad_caps, want_err in (
            ("C-no-mirror", O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, private_feeds_accessible=True, osv_setup="C", maven_registry=""), "maven_registry_not_configured"),
            ("D-no-public", O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, osv_setup="D", allow_public_lookups=False), "public_lookups_not_allowed"),
            ("A-offline", O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=True, osv_setup="A"), "osv_setup_offline"),
            ("no-net-perm", O.RunnerCapabilities(tools={"osv-scanner"}, allow_network_resolvers=False, osv_setup="B"), "network_resolvers_not_allowed"),
        ):
            with self.subTest(dispatch_gate=label):
                rc = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / f"r6-disp-{label}", caps=bad_caps, routes=routes, commands={"osv-scanner": [sys.executable, "-c", "raise SystemExit(99)"]})
                r = rc("osv-scanner", f"maven:{API}", "services/api", "maven", "unit")
                self.assertEqual(r.exit_code, 126)
                self.assertEqual(r.error, want_err)

    def test_purl_case_normalization_and_mixed_escaping_occurrences_r6_4_r6_7(self) -> None:
        # 1. Mixed-case PURL scheme/type (PKG:nuget/... and pkg:Npm/foreign@...) MUST be refused!
        self.commit({WEB: package_json("api", {"chalk": "5.3.0"}), "web/package-lock.json": package_lock("api", {"chalk": "5.3.0"})})
        for idx, bad_purl in enumerate(("PKG:nuget/api@1.0.0", "pkg:Npm/foreign@1.0.0")):
            with self.subTest(bad_purl=bad_purl):
                bad_doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["chalk:5.3.0"], "chalk:5.3.0": []}, "pkg:npm/{}@{}")
                bad_doc["metadata"]["component"]["purl"] = bad_purl
                res = self.pipeline(lambda tool, *_: result(tool, bad_doc, has_resolved_graph=True), build_runner(), out=f"r6-case-{idx}")
                self.assertEqual(self.assertRow(res, "npm:" + WEB, status="failed")["attempted_generators"][0]["issues"], ["wrong_root_identity"])
        # Passing lowercase control
        good_doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["chalk:5.3.0"], "chalk:5.3.0": []}, "pkg:npm/{}@{}")
        res_ok = self.pipeline(lambda tool, *_: result(tool, good_doc, has_resolved_graph=True), build_runner(), out="r6-case-ok")
        self.assertRow(res_ok, "npm:" + WEB, status="handled", inventory="complete", graph="complete")

        # 2. Mixed valid + escaping occurrence on one component in BOTH orders MUST downgrade with location_outside_repository!
        for idx, occs in enumerate((
            [{"location": "/pom.xml"}, {"location": "/pom.xml:../bad"}],
            [{"location": "/pom.xml:../bad"}, {"location": "/pom.xml"}],
            [{"location": "/pom.xml"}, {"location": "../outside"}],
            [{"location": "../outside"}, {"location": "/pom.xml"}],
        )):
            with self.subTest(occs=occs):
                doc = resolved_bom("api:1.0.0", API_GRAPH)
                doc["components"][0]["evidence"] = {"occurrences": occs}
                res = self.one_unit(doc, out=f"r6-occ-{idx}", scan_root="services/api")
                self.assertNotEqual(coverage(res["merged_sbom"]), "complete")
                self.assertIn("location_outside_repository", self.assertRow(res, f"maven:{API}")["doubts"])
                self.assertNotIn("../bad", json.dumps(res["merged_sbom"]))
                self.assertNotIn("../outside", json.dumps(res["merged_sbom"]))

    def test_colocated_and_nested_project_exclusions_and_unmatched_selector_r6_5(self) -> None:
        demo = HERE / "fixtures" / "polyglot-demo" / "cmd" / "orders"
        go_bom = json.loads((HERE / "pinned-outputs/cyclonedx-gomod-1.12.0-orders.cdx.json").read_text(encoding="utf-8"))
        # 1. Co-located src/pom.xml AND nested src/tools/pom.xml MUST NOT hide --exclude src/tools/main.go from src/go.mod!
        for label, pom_path in (("colocated", "src/pom.xml"), ("nested", "src/tools/pom.xml")):
            with self.subTest(layout=label):
                self.commit({
                    "src/go.mod": (demo / "go.mod").read_bytes(),
                    "src/go.sum": (demo / "go.sum").read_bytes(),
                    "src/tools/main.go": (demo / "main.go").read_bytes(),
                    pom_path: pom("api", [("http-core", "2.4.1")]),
                })
                called: list[str] = []
                res = self.pipeline(
                    lambda tool, subj, *_: (called.append(subj), result(tool, go_bom if subj.startswith("go:") else resolved_bom("api:1.0.0", API_GRAPH), scope="all" if subj.startswith("go:") else "runtime", has_resolved_graph=True))[1],
                    build_runner(exclude_paths={"src/tools/main.go": "excluded go source"}),
                    out=f"r6-excl-{label}",
                )
                self.assertNotIn("go:src/go.mod", called)
                self.assertRow(res, "go:src/go.mod", status="excluded_by_policy")
                self.assertNotEqual(coverage(res["merged_sbom"]), "complete")

        # 2. Unmatched caller exclusion selector is explicitly accounted for (never silently dropped as complete)!
        self.commit({API: pom("api", [("http-core", "2.4.1")])})
        res_unm = self.pipeline(
            lambda tool, *_: result(tool, resolved_bom("api:1.0.0", API_GRAPH), has_resolved_graph=True),
            build_runner(exclude_paths={"unmatched/dir": "not present"}),
            out="r6-excl-unmatched",
        )
        self.assertRow(res_unm, "exclude:unmatched/dir", status="excluded_by_policy", rationale="not present")
        self.assertIn("excluded_by_policy:unmatched/dir", res_unm["handoff"]["unresolved"])
        self.assertNotEqual(coverage(res_unm["merged_sbom"]), "complete")

    def test_npm_cache_checks_manifest_and_bounded_installed_versions(self) -> None:
        for label, installed, name, eligible in (
            ("compatible", "1.2.0", "lib", True),
            ("leading-zero", "01.2.0", "lib", False),
            ("oversize", "1." + "9" * 5000 + ".0", "lib", False),
            ("foreign", "1.2.0", "other", False),
            ("incompatible", "2.0.0", "lib", False),
        ):
            with self.subTest(label=label):
                lock = json.loads(package_lock("web", {"lib": "^" + installed}))
                lock["packages"]["node_modules/lib"] = {"name": name, "version": installed}
                files = {WEB: package_json("web", {"lib": "1.2.0"}), "web/package-lock.json": json.dumps(lock)}
                snap = json.loads(self.snapshot(files, label).read_bytes())
                unit = S.snapshot_units(snap)["npm:" + WEB]
                key = S.unit_cache_key(snap, unit, tool="cdxgen", tool_digest="a" * 64, repo_root=self.repo)
                self.assertEqual(key is not None, eligible)
                if eligible:
                    with mock.patch.object(S, "MAX_REPORT_BYTES", 64):
                        self.assertTrue(S.has_moving_version(unit, snap, repo_root=self.repo))

    def test_npm_lock_prerelease_peer_optional_and_exact_pin_contradiction_r6_6(self) -> None:
        tool_sha = "a" * 64
        cases = (
            ("prerelease-gte", {"lib": ">=1.2.0"}, {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": ">=1.2.0"}}, "node_modules/lib": {"version": "1.2.0-alpha"}}, False),
            ("prerelease-caret", {"lib": "^1.2.0-beta.2"}, {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "^1.2.0-beta.2"}}, "node_modules/lib": {"version": "1.2.0-beta.1"}}, False),
            ("peer-mismatch", {"lib": "^1.2.0"}, {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "^1.2.0"}}, "node_modules/lib": {"version": "1.3.0", "peerDependencies": {"other": "^2.0.0"}}, "node_modules/other": {"version": "3.0.0"}}, False),
            ("optional-mismatch", {"lib": "^1.2.0"}, {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "^1.2.0"}}, "node_modules/lib": {"version": "1.3.0", "optionalDependencies": {"other": "^2.0.0"}}, "node_modules/other": {"version": "3.0.0"}}, False),
            ("exact-pin-contradicted", {"lib": "1.3.0"}, {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "1.3.0"}}, "node_modules/lib": {"version": "1.3.0", "dependencies": {"other": "^2.0.0"}}, "node_modules/other": {"version": "3.0.0"}}, False),
            ("missing-optional-ok", {"lib": "^1.2.0"}, {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "^1.2.0"}}, "node_modules/lib": {"version": "1.3.0", "optionalDependencies": {"win-only": "^1.0.0"}, "peerDependencies": {"opt-p": "^1.0.0"}, "peerDependenciesMeta": {"opt-p": {"optional": True}}}}, True),
        )
        for label, deps, pkgs, want_key in cases:
            with self.subTest(npm_case=label):
                s = json.loads(self.snapshot({
                    WEB: package_json("w", deps),
                    "web/package-lock.json": json.dumps({"name": "w", "version": "1.0.0", "lockfileVersion": 3, "packages": pkgs}) + "\n",
                }, f"r6-npm-{label}").read_bytes())
                unit = S.snapshot_units(s)["npm:" + WEB]
                self.assertEqual(S.has_moving_version(unit, s, repo_root=self.repo), not want_key)
                self.assertEqual(S.unit_cache_key(s, unit, tool="cdxgen", tool_digest=tool_sha, repo_root=self.repo) is not None, want_key)

    def test_ordered_tool_digest_file_purl_mountpoint_malformed_inputs_and_export_errors_r6_8_r6_9_r6_10(self) -> None:
        # 1. Ordered command args & multiplicity in _composite_tool_digest!
        self.commit({API: pom("api", [("http-core", "2.4.1")]), "a_small.txt": b"hi", "z_big.bin": b"Z" * 1024})
        snap = json.loads(O.capture_snapshot(self.binary, self.repo, self.dir / "r6-misc.json")[1])
        a_py, b_py = self.dir / "a.py", self.dir / "b.py"
        a_py.write_text("# a\n", encoding="utf-8")
        b_py.write_text("# b\n", encoding="utf-8")
        r_ab = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "r6-ab", commands={"syft": [sys.executable, str(a_py), str(b_py)]}, tool_code_inputs={"syft": [a_py, b_py]})
        r_ba = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "r6-ba", commands={"syft": [sys.executable, str(b_py), str(a_py)]}, tool_code_inputs={"syft": [a_py, b_py]})
        self.assertNotEqual(r_ab.tool_identity("syft", f"maven:{API}", "services/api", "maven", "unit")[0], r_ba.tool_identity("syft", f"maven:{API}", "services/api", "maven", "unit")[0])
        r_one = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "r6-one", commands={"syft": [sys.executable, str(a_py)]})
        r_dup = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "r6-dup", commands={"syft": [sys.executable, str(a_py), str(a_py)]})
        self.assertNotEqual(r_one.tool_identity("syft", f"maven:{API}", "services/api", "maven", "unit")[0], r_dup.tool_identity("syft", f"maven:{API}", "services/api", "maven", "unit")[0])

        # 2. Local file:// PURL qualifier stripped before canonical UUID hashing -> identical across mountpoints while type=jar survives!
        def flat_file_purl(prefix: str) -> dict:
            return {
                "bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1,
                "components": [{
                    "type": "library", "bom-ref": "11111111-2222-4333-8444-555555555555",
                    "name": "http-core", "version": "2.4.1",
                    "purl": f"pkg:maven/org.example/http-core@2.4.1?type=jar&repository_url=file%3A%2F%2F%2Ftmp%2F{prefix}%2Frepo",
                }],
            }
        sa = S.make_slice(S.Subject(f"maven:{API}"), flat_file_purl("mount-alpha"), O.GeneratorResult("osv-scanner", "2.8.1", 0, checkout="/tmp/mount-alpha"))
        sb = S.make_slice(S.Subject(f"maven:{API}"), flat_file_purl("mount-beta"), O.GeneratorResult("osv-scanner", "2.8.1", 0, checkout="/tmp/mount-beta"))
        self.assertEqual(sa.components[0]["bom-ref"], sb.components[0]["bom-ref"])
        self.assertEqual(sa.components[0]["purl"], "pkg:maven/org.example/http-core@2.4.1?type=jar")
        self.assertEqual(S.json_bytes(S.subject_document(sa)), S.json_bytes(S.subject_document(sb)))

        # 3. Malformed vulnerabilities: 123 returns clean malformed_document (no TypeError)!
        bad_v = resolved_bom("api:1.0.0", API_GRAPH)
        bad_v["vulnerabilities"] = 123
        self.assertEqual(S.validate_report(cdx_bytes(bad_v))[1], ["malformed_document"])

        # 4. Unhashable producer values, missing provenance.exit_code, and flipped cdxgen caller_claims_resolved ALL miss cleanly!
        self.commit({WEB: package_json("web", {"chalk": "5.3.0"})})
        cdx_script = self.dir / "r6_cdx_stub.py"
        cdx_script.write_text(
            "import json, pathlib, sys\n"
            "args = sys.argv[1:]\n"
            "out = pathlib.Path(args[args.index('--output') + 1])\n"
            "doc = {'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'metadata':{'component':{'type':'application','bom-ref':'pkg:npm/web@1.0.0','name':'web','version':'1.0.0','purl':'pkg:npm/web@1.0.0'}},'components':[{'type':'library','bom-ref':'pkg:npm/chalk@5.3.0','name':'chalk','version':'5.3.0','purl':'pkg:npm/chalk@5.3.0'}],'dependencies':[{'ref':'pkg:npm/web@1.0.0','dependsOn':['pkg:npm/chalk@5.3.0']},{'ref':'pkg:npm/chalk@5.3.0','dependsOn':[]}]}\n"
            "out.write_text(json.dumps(doc), encoding='utf-8')\n",
            encoding="utf-8",
        )
        cdx_bin = write_launcher(self.dir, "cdxgen", sys.executable, cdx_script)
        cache_dir = self.dir / "r6-cdx-cache"
        with redirect_stdout(io.StringIO()):
            O.main(["--dircue", str(self.binary), "--tool", f"cdxgen={cdx_bin}", "--sdk", "node", "--allow-build-execution", "--cache-dir", str(cache_dir), "--out", str(self.dir / "r6-cdx-warm"), str(self.repo)])
        meta_path = next(cache_dir.glob("*.meta.json"))
        orig_meta = json.loads(meta_path.read_text(encoding="utf-8"))
        snap_w = json.loads((self.dir / "r6-cdx-warm" / "snapshot.json").read_bytes())
        u_w = S.snapshot_units(snap_w)["npm:" + WEB]
        cache = S.FingerprintCache(cache_dir)
        ck = meta_path.name.removesuffix(".meta.json")
        for label, mut, want_reason in (
            ("unhashable-list", lambda m: m.__setitem__("producer", {"graph": []}), "invalid_producer_claims"),
            ("unhashable-dict", lambda m: m.__setitem__("producer", {"inventory": {}}), "invalid_producer_claims"),
            ("wrong-descriptor", lambda m: m["provenance"].update(descriptor_tool_version="0.0.0"), "descriptor_tool_version_mismatch"),
            ("missing-exit", lambda m: m["provenance"].pop("exit_code", None), "missing_provenance_exit_code"),
            ("flipped-cdxgen-resolved", lambda m: m.__setitem__("caller_claims_resolved", True), "caller_claims_resolved_mismatch"),
        ):
            with self.subTest(cache_tamper=label):
                bad = json.loads(json.dumps(orig_meta))
                mut(bad)
                meta_path.write_text(json.dumps(bad), encoding="utf-8")
                self.assertIsNone(cache.lookup(ck, O.subject_for_unit(snap_w, u_w), expected_paths=S.unit_paths(u_w, snap_w), expected_resolved=False))
                self.assertEqual(cache.last_miss_reason, want_reason)
                meta_path.write_text(json.dumps(orig_meta), encoding="utf-8")

        # 5. Export failure cleanup (first small file removed on limit breach), git error, OS error, and failed static cleanup!
        exp_dir = self.dir / "r6-direct-exp"
        with self.assertRaises(O.ExportLimitError):
            O._raw_git_blob_export(self.repo, snap["map"]["source"]["tree"], exp_dir, max_file_bytes=512)
        self.assertEqual(list(exp_dir.rglob("*")) if exp_dir.exists() else [], [])

        bad_snap = json.loads(json.dumps(snap))
        bad_snap["map"]["source"]["tree"] = "0" * 40
        r_git = O.CommandRunner(self.repo, bad_snap, ALL_TIERS, self.dir / "r6-git-err", commands={"syft": [sys.executable, "-c", "pass"]})
        res_git = r_git("syft", f"maven:{API}", "services/api", "maven", "unit")
        self.assertEqual(res_git.exit_code, 125)
        self.assertTrue(res_git.error.startswith("export_git_failed:"))

        r_io = O.CommandRunner(self.repo, snap, ALL_TIERS, self.dir / "r6-io-err", commands={"syft": [sys.executable, "-c", "pass"]})
        with mock.patch.object(O, "_raw_git_blob_export", side_effect=OSError(28, "No space left on device")):
            res_io = r_io("syft", f"maven:{API}", "services/api", "maven", "unit")
        self.assertEqual(res_io.exit_code, 125)
        self.assertTrue(res_io.error.startswith("export_io_failed:"))

        # Failed static attempt cleans up its export immediately.
        w_st = self.dir / "r6-static-fail"
        r_st = O.CommandRunner(self.repo, snap, ALL_TIERS, w_st, commands={"syft": [sys.executable, "-c", "import sys; sys.exit(2)"]})
        self.assertEqual(r_st("syft", f"maven:{API}", "services/api", "maven", "unit").exit_code, 2)
        self.assertEqual([p.name for p in w_st.iterdir() if p.name.startswith("tree-")], [])


def git_files(repo: Path) -> set[str]:
    return {p.name for p in repo.iterdir()}


if __name__ == "__main__":
    unittest.main()
