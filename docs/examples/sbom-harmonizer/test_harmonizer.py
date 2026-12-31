#!/usr/bin/env python3
"""Offline tests for the harmonizer example. They run the real dircue and no real generator.

  DIRCUE_CANDIDATE=/path/to/dircue python3 -m unittest discover -s docs/examples/sbom-harmonizer -v

Without DIRCUE_CANDIDATE the tests build dircue from this checkout.
"""
from __future__ import annotations

import io
import json
from pathlib import Path
import sys
import unittest
from contextlib import redirect_stdout
from unittest import mock

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE), str(HERE.parent / "sbom-pipeline")]

import harmonize as H  # noqa: E402
import orchestrate as O  # noqa: E402
import sbom_slices as S  # noqa: E402
from example_fixtures import (  # noqa: E402
    ALL_TIERS, ExampleTest, archive, build_runner, cdx_bytes, component_purls, coverage, csproj, package_json, pom, reachable_purl_edges, remove_tree,
    resolved_bom, result, subject_claims, syft_bom, write_launcher,
)

NUGET, NPM, GO = "pkg:nuget/{}@{}", "pkg:npm/{}@{}", "pkg:golang/example.org/{}@{}?type=module"


def purls(*items: str, form: str = "pkg:maven/org.example/{}@{}?type=jar") -> set[str]:
    return {form.format(*i.split(":")) for i in items}


def shared_report(*reports: tuple[str, dict]) -> tuple[dict, dict[str, str]]:
    """One repository-wide report the way a provider that knows every root writes it."""
    doc = {"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1, "components": [], "dependencies": []}
    roots, seen = {}, set()
    for unit, report in reports:
        roots[unit] = report["metadata"]["component"]["bom-ref"]
        for component in [report["metadata"]["component"], *report["components"]]:
            if component["bom-ref"] not in seen:
                seen.add(component["bom-ref"])
                doc["components"].append(component)
        have = {d["ref"] for d in doc["dependencies"]}
        doc["dependencies"] += [d for d in report["dependencies"] if d["ref"] not in have]
    return doc, roots


class HarmonizerTest(ExampleTest):
    def attach(self, doc: dict, snapshot: Path, *units: str, name: str = "baseline", **known) -> H.BaselineAttachment:
        path = self.dir / f"{name}.cdx.json"
        path.write_bytes(cdx_bytes(doc))
        return H.BaselineAttachment(**{"path": path, "unit_ids": list(units), "snapshot_sha256": S.sha256_bytes(snapshot.read_bytes()), "coverage": "complete", "tool": "t", "tool_version": "1.0.0", **known})

    def update(self, base: Path, head: Path, baselines: list[H.BaselineAttachment], fresh=None, out: str = "out", **options) -> dict:
        """Run the harmonizer. `fresh` maps a subject ID or path to a report, a result, or nothing."""
        self.calls: list[str] = []

        def generate(action: str, subject: str, details: dict) -> O.GeneratorResult | None:
            self.calls.append(details.get("path") or subject)
            answer = (fresh or {}).get(self.calls[-1])
            answer = answer(details) if callable(answer) else answer
            return result("t", answer, has_resolved_graph=True) if isinstance(answer, dict) else answer

        return H.harmonize(self.binary, base, head, baselines, self.dir / out, generate, **options)

    def assertDecision(self, res: dict, subject: str, action: str, *reasons: str) -> None:
        row = next(d for d in res["decisions"] if subject in (d["subject_id"], d.get("path")))
        self.assertEqual(row["action"], action, row)
        self.assertLessEqual(set(reasons), set(row["reasons"]))

    # The outcome that matters

    def test_result_is_byte_for_byte_what_a_full_run_would_write(self) -> None:
        names = ("api", "web", "worker")
        graphs = {n: {f"{n}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": [f"deep-{n}:1.0.0"], f"deep-{n}:1.0.0": []} for n in names}
        old = {f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in names} | {"vendor/plugin.jar": self.jar("plugin", "1.0.0")}
        used: list[str] = []

        def generate(tool, subject, path, ecosystem, kind):
            used.append(path)
            if kind != "unit":
                return result(tool, syft_bom(path, [("pkg:maven/org.example/plugin@1.0.0", "/plugin.jar")]), scope="all", scan_root="vendor")
            return result(tool, resolved_bom(f"{path}:1.0.0", graphs[path]), has_resolved_graph=path != "worker")

        self.commit(old)
        self.pipeline(generate, out="base")
        graphs["api"] = {"api:1.0.0": ["lib:2.0.0"], "lib:2.0.0": []}
        self.commit({**old, "api/pom.xml": pom("api", [("lib", "2.0.0")]), "README.md": "new"})
        self.pipeline(generate, out="full")
        base, baselines = H.baselines_from_bundle(self.dir / "base")
        head = self.dir / "full" / "snapshot.json"
        used.clear()
        fresh = H.pipeline_generator(self.binary, head, ALL_TIERS, build_runner(), generate, self.dir / "work")
        res = H.harmonize(self.binary, base, head, baselines, self.dir / "out", fresh)
        self.assertEqual(used, ["api"])
        self.assertEqual((self.dir / "out" / "harmonized.cdx.json").read_bytes(), (self.dir / "full" / "merged.cdx.json").read_bytes())
        self.assertEqual(res["telemetry"]["generator_calls_avoided"], 3)
        self.assertEqual({k.split("/")[0]: v["inventory"] for k, v in res["slices"].items() if "pom.xml" in k}, {"maven:api": "complete", "maven:web": "complete", "maven:worker": "unknown"})

        # The result is itself a baseline, from any of its forms, in any order.
        remove_tree(self.repo)
        base, baselines = H.baselines_from_bundle(self.dir / "out")
        again = H.harmonize(self.binary, base, head, baselines[::-1], self.dir / "again", lambda *_: self.fail("nothing changed"))
        self.assertEqual(again["harmonized_sha256"], res["harmonized_sha256"])

    def test_one_unchanged_report_is_returned_untouched(self) -> None:
        files = {"api/pom.xml": pom("api", [("core", "1.0.0")]), "README.md": "one"}
        base, head = self.snapshot(files, "base"), self.snapshot({**files, "README.md": "two"}, "head")
        item = self.attach(resolved_bom("api:1.0.0", {"api:1.0.0": ["core:1.0.0"], "core:1.0.0": []}), base, "maven:api/pom.xml")
        remove_tree(self.repo)
        res = self.update(base, head, [item])
        self.assertTrue(res["verbatim_reuse"])
        self.assertEqual((self.dir / "out" / "harmonized.cdx.json").read_bytes(), item.path.read_bytes())
        self.assertEqual((self.calls, res["post_merge_reconciliation"]["summary"]["unique_matches"]), ([], 1))
        # Its bundle can start the next run, which then has the same layout as a full run.
        base, baselines = H.baselines_from_bundle(self.dir / "out")
        res = self.update(base, head, baselines, out="next")
        self.assertFalse(res["verbatim_reuse"])
        self.assertEqual((self.calls, res["harmonized_sbom"]["metadata"]["component"]["bom-ref"], coverage(res["harmonized_sbom"])), ([], S.DOCUMENT_REF, "complete"))

    def test_old_report_is_not_returned_untouched_when_it_is_no_longer_the_whole_answer(self) -> None:
        api, gone = "maven:api/pom.xml", "maven:gone/pom.xml"
        files = {f"{n}/pom.xml": pom(n, [(f"lib-{n}", "1.0.0")]) for n in ("api", "gone")}
        base = self.snapshot(files, "base")
        doc, roots = shared_report(*((f"maven:{n}/pom.xml", resolved_bom(f"{n}:1.0.0", {f"{n}:1.0.0": [f"lib-{n}:1.0.0"], f"lib-{n}:1.0.0": []})) for n in ("api", "gone")))
        item = self.attach(doc, base, api, gone, root_refs=roots)
        self.assertTrue(self.update(base, base, [item])["verbatim_reuse"])
        # A project was removed. Nothing has to be generated, but its packages must go.
        res = self.update(base, self.snapshot({"api/pom.xml": files["api/pom.xml"]}, "removed"), [item])
        self.assertEqual((self.calls, res["verbatim_reuse"], component_purls(res["harmonized_sbom"])), ([], False, purls("api:1.0.0", "lib-api:1.0.0")))
        # Something new cannot be resolved, and the old report does not say so.
        res = self.update(base, self.snapshot({**files, "Dockerfile": "FROM scratch\n"}, "added"), [item])
        self.assertEqual((self.calls, res["verbatim_reuse"], coverage(res["harmonized_sbom"])), ([], False, "incomplete"))

    def test_change_one_remove_one_keep_one(self) -> None:
        api, web, worker = "maven:api/pom.xml", "npm:web/package.json", "go:worker/go.mod"
        files = {"api/pom.xml": pom("api", [("a", "1.0.0")]), "web/package.json": package_json("web", {"chalk": "5.3.0"}), "worker/go.mod": "module example.org/worker\n\ngo 1.24\n\nrequire example.org/shared v1.0.0\n"}
        base = self.snapshot(files, "base")
        head = self.snapshot({"api/pom.xml": pom("api", [("a", "2.0.0")], "<properties><flag>on</flag></properties>"), "web/package.json": files["web/package.json"]}, "head")
        doc, roots = shared_report(
            (api, resolved_bom("api:1.0.0", {"api:1.0.0": ["a:1.0.0"], "a:1.0.0": []})),
            (web, resolved_bom("web:1.0.0", {"web:1.0.0": ["chalk:5.3.0"], "chalk:5.3.0": ["ansi:6.0.0"], "ansi:6.0.0": []}, NPM)),
            (worker, resolved_bom("worker:v1", {"worker:v1": ["shared:v1.0.0"], "shared:v1.0.0": ["x:v1"], "x:v1": ["y:v1"], "y:v1": ["x:v1"]}, GO)),
        )
        res = self.update(base, head, [self.attach(doc, base, api, web, worker, root_refs=roots)], {api: resolved_bom("api:1.0.0", {"api:1.0.0": ["a:2.0.0"], "a:2.0.0": []})})
        self.assertDecision(res, api, "regenerate_unit", "unit_changed")
        self.assertDecision(res, web, "carry_forward_unit")
        self.assertDecision(res, worker, "retire_removed_unit")
        # The worker's packages leave with it, including the two that depend on each other.
        self.assertEqual(component_purls(res["harmonized_sbom"]), purls("api:1.0.0", "a:2.0.0") | purls("web:1.0.0", "chalk:5.3.0", "ansi:6.0.0", form=NPM))
        self.assertEqual((coverage(res["harmonized_sbom"]), res["gaps"], res["problems"]), ("complete", [], []))
        self.assertEqual(self.calls, [api])

    def test_failures_and_exclusions_match_a_full_run_too(self) -> None:
        files = {f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in ("api", "bad", "demo")} | {"vendor/skip.jar": self.jar("skip", "1.0.0"), "vcpkg.json": '{"name":"n"}\n', "Dockerfile": "FROM scratch\n"}
        # What the first run recorded about a report has to survive being reused.
        files |= {"open/pom.xml": pom("open", [("lib", "1.0.0")])}
        caps = build_runner(tools=set(O.TOOLS) - {"cyclonedx-maven-plugin"}, exclude_paths={"demo": "example code", "vendor/skip.jar": "not shipped"})

        def generate(tool, subject, path, *_):
            graph = {f"{path}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}
            doc = resolved_bom(f"{path}:1.0.0", graph, annotations=[{"text": "t"}])
            return O.GeneratorResult(tool, "1.0.0", 1) if path == "bad" else result(tool, doc, has_resolved_graph=True, doubts=("open_question",) if path == "open" else ())

        self.commit(files)
        self.pipeline(generate, caps, out="base")
        self.commit({**files, "README.md": "new"})
        self.pipeline(generate, caps, out="full")
        base, baselines = H.baselines_from_bundle(self.dir / "base")
        head = self.dir / "full" / "snapshot.json"
        res = H.harmonize(self.binary, base, head, baselines, self.dir / "out", H.pipeline_generator(self.binary, head, ALL_TIERS, caps, generate, self.dir / "work"), exclude_paths=caps.exclude_paths)
        self.assertDecision(res, "maven:demo/pom.xml", "exclude_by_policy", "example code")
        self.assertDecision(res, "vendor/skip.jar", "exclude_by_policy", "not shipped")
        self.assertDecision(res, "maven:bad/pom.xml", "disclose_unresolved", "nonzero_exit")
        self.assertEqual(res["gaps"], ["excluded_by_policy:maven:demo/pom.xml", "excluded_by_policy:vendor/skip.jar", "unresolved:Dockerfile", "unresolved:maven:bad/pom.xml", "unresolved:vcpkg.json"])
        self.assertDecision(res, "maven:open/pom.xml", "carry_forward_unit")
        kept = res["slices"]["maven:open/pom.xml;scope=runtime"]
        self.assertEqual((kept["gaps"], kept["doubts"]), (["tool_unavailable"], ["open_question"]))
        self.assertEqual((self.dir / "out" / "harmonized.cdx.json").read_bytes(), (self.dir / "full" / "merged.cdx.json").read_bytes())

    def test_plain_directories_and_repository_subdirectories(self) -> None:
        unit, files = "maven:api/pom.xml", {"api/pom.xml": pom("api", [("lib", "1.0.0")])}
        report = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        base, head = self.snapshot(files, "base", source="directory"), self.snapshot({**files, "README.md": "new"}, "head", source="directory")
        self.assertDecision(self.update(base, head, [self.attach(report, base, unit)]), unit, "carry_forward_unit")
        # In a Git subdirectory dircue knows that it did not look at the folders above, and compares nothing.
        paths = []
        for name in ("one", "two"):
            self.commit({**{"sub/" + p: d for p, d in files.items()}, "note": name})
            paths.append(self.dir / f"{name}.json")
            O.capture_snapshot(self.binary, self.repo / "sub", paths[-1])
        self.assertDecision(self.update(*paths, [self.attach(report, paths[0], unit)], {unit: report}), unit, "regenerate_unit", "unit_unmappable")

    # A unit is one resolution: change anything and all of it is replaced

    def test_siblings_follow_a_change_in_version_selection(self) -> None:
        unit, key = "maven:app/pom.xml", "maven:app/pom.xml;scope=runtime"
        both = [("a", "1.0.0"), ("b", "1.0.0")]
        before = {"app:1.0.0": ["a:1.0.0", "b:1.0.0"], "a:1.0.0": ["x:1.0.0"], "b:1.0.0": ["x:1.0.0"], "x:1.0.0": []}
        for label, deps, after in (
            ("upgrade", [("a", "2.0.0"), ("b", "1.0.0")], {"app:1.0.0": ["a:2.0.0", "b:1.0.0"], "a:2.0.0": ["x:2.0.0"], "b:1.0.0": ["x:2.0.0"], "x:2.0.0": []}),
            ("remove", [("b", "1.0.0")], {"app:1.0.0": ["b:1.0.0"], "b:1.0.0": ["x:2.0.0"], "x:2.0.0": []}),
            ("reorder", both[::-1], {"app:1.0.0": ["a:1.0.0", "b:1.0.0"], "a:1.0.0": ["x:2.0.0"], "b:1.0.0": ["x:2.0.0"], "x:2.0.0": []}),
        ):
            with self.subTest(label):
                base, head = self.snapshot({"app/pom.xml": pom("app", both)}, "base"), self.snapshot({"app/pom.xml": pom("app", deps)}, "head")
                res = self.update(base, head, [self.attach(resolved_bom("app:1.0.0", before), base, unit)], {unit: resolved_bom("app:1.0.0", after)})
                self.assertDecision(res, unit, "regenerate_unit", "unit_changed")
                form = "pkg:maven/org.example/{}@{}?type=jar"
                want = {(form.format(*a.split(":")), form.format(*b.split(":"))) for a, children in after.items() for b in children}
                self.assertEqual(reachable_purl_edges(res["harmonized_sbom"], key), want)
                self.assertEqual(component_purls(res["harmonized_sbom"]), purls(*after))
                self.assertEqual(coverage(res["harmonized_sbom"]), "complete")

        unit = "nuget:app/App.csproj"
        base, head = self.snapshot({"app/App.csproj": csproj({"SdkA": "1.0.0", "LibX": "2.0.0"})}, "base"), self.snapshot({"app/App.csproj": csproj({"SdkA": "1.0.0"})}, "head")
        old = resolved_bom("App:1.0.0", {"App:1.0.0": ["LibX:2.0.0", "SdkA:1.0.0"], "SdkA:1.0.0": ["LibX:2.0.0"], "LibX:2.0.0": []}, NUGET)
        new = resolved_bom("App:1.0.0", {"App:1.0.0": ["SdkA:1.0.0"], "SdkA:1.0.0": ["LibX:1.5.0"], "LibX:1.5.0": []}, NUGET)
        res = self.update(base, head, [self.attach(old, base, unit)], {unit: new})
        self.assertEqual(component_purls(res["harmonized_sbom"]), purls("App:1.0.0", "SdkA:1.0.0", "LibX:1.5.0", form=NUGET))

    def test_failed_regeneration_never_falls_back_to_the_old_graph(self) -> None:
        unit = "maven:app/pom.xml"
        base, head = self.snapshot({"app/pom.xml": pom("app", [("a", "1.0.0")])}, "base"), self.snapshot({"app/pom.xml": pom("app", [("a", "2.0.0")])}, "head")
        old = resolved_bom("app:1.0.0", {"app:1.0.0": ["a:1.0.0"], "a:1.0.0": []})
        stale = resolved_bom("app:1.0.0", {"app:1.0.0": ["a:1.0.0"], "a:1.0.0": []})
        for label, fresh, reason in (
            ("nothing could run", None, "generator_unavailable"),
            ("nonzero exit", O.GeneratorResult("t", "1", 2, cdx_bytes(old)), "nonzero_exit"),
            ("empty", resolved_bom("app:1.0.0", {"app:1.0.0": []}), "empty_components"),
            ("another project", resolved_bom("other:1.0.0", {"other:1.0.0": ["z:1.0.0"], "z:1.0.0": []}), "wrong_target_output"),
        ):
            with self.subTest(label):
                res = self.update(base, head, [self.attach(old, base, unit)], {unit: fresh})
                self.assertDecision(res, unit, "disclose_unresolved", reason)
                self.assertEqual((res["harmonized_sbom"]["components"], coverage(res["harmonized_sbom"])), ([], "unknown"))
                self.assertIn(f"unresolved:{unit}", res["gaps"])
        # A generator that replays the old report is caught by the declared version.
        res = self.update(base, head, [self.attach(old, base, unit)], {unit: stale})
        self.assertEqual(res["slices"][unit + ";scope=runtime"]["gaps"], ["declared_version_differs:app/pom.xml:org.example:a"])
        self.assertEqual(coverage(res["harmonized_sbom"]), "incomplete")

    def test_old_version_stays_where_it_is_still_used(self) -> None:
        api, legacy = "maven:api/pom.xml", "maven:legacy/pom.xml"
        files = {"api/pom.xml": pom("api", [("codec", "1.0.0")]), "legacy/pom.xml": pom("legacy", [("codec", "1.0.0")])}
        base, head = self.snapshot(files, "base"), self.snapshot({**files, "api/pom.xml": pom("api", [("codec", "2.0.0")])}, "head")
        doc, roots = shared_report(*((f"maven:{n}/pom.xml", resolved_bom(f"{n}:1.0.0", {f"{n}:1.0.0": ["codec:1.0.0"], "codec:1.0.0": []})) for n in ("api", "legacy")))
        res = self.update(base, head, [self.attach(doc, base, api, legacy, root_refs=roots)], {api: resolved_bom("api:1.0.0", {"api:1.0.0": ["codec:2.0.0"], "codec:2.0.0": []})})
        edges = {n: {b for _, b in reachable_purl_edges(res["harmonized_sbom"], f"maven:{n}/pom.xml;scope=runtime")} for n in ("api", "legacy")}
        self.assertEqual(edges, {"api": purls("codec:2.0.0"), "legacy": purls("codec:1.0.0")})
        self.assertEqual(res["post_merge_reconciliation"]["summary"]["unique_matches"], 2)

    # When an old report may be reused

    def test_reuse_needs_proof_and_each_missing_proof_is_named(self) -> None:
        unit = "maven:api/pom.xml"
        good = {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}
        base = self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0")])}, "base")
        tree = json.loads(base.read_bytes())["map"]["source"]["tree"]
        report, fresh = resolved_bom("api:1.0.0", good), {unit: resolved_bom("api:1.0.0", good)}
        dangling = resolved_bom("api:1.0.0", {**good, "lib:1.0.0": ["gone:1.0.0"]})
        dangling["components"] = [c for c in dangling["components"] if c["name"] != "gone"]
        twice = resolved_bom("api:1.0.0", good)
        twice["components"] *= 2
        self.assertDecision(self.update(base, base, [self.attach(report, base, unit)], fresh), unit, "carry_forward_unit")
        self.assertDecision(self.update(base, base, [self.attach(report, base, unit, snapshot_sha256="", source_tree=tree)], fresh), unit, "carry_forward_unit")
        for label, item, options, reason in (
            ("no source claim", self.attach(report, base, unit, name="b1", snapshot_sha256=""), {}, "baseline_source_not_proven"),
            ("wrong snapshot", self.attach(report, base, unit, name="b2", snapshot_sha256="0" * 64), {}, "baseline_source_mismatch"),
            ("right snapshot, wrong tree", self.attach(report, base, unit, name="b3", source_tree="0" * 40), {}, "baseline_source_mismatch"),
            ("too old", self.attach(report, base, unit, name="b4"), {"freshness_ok": False}, "baseline_freshness_expired"),
            ("contradicts its own source", self.attach(resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:7.0.0"], "lib:7.0.0": []}), base, unit, name="b5"), {}, "baseline_contradicts_its_snapshot"),
            ("omits a declared package", self.attach(resolved_bom("api:1.0.0", {"api:1.0.0": ["z:7.0.0"], "z:7.0.0": []}), base, unit, name="b6"), {}, "baseline_contradicts_its_snapshot"),
            ("dangling reference", self.attach(dangling, base, unit, name="b7"), {}, "baseline_unusable:dangling_dependency_target"),
            ("duplicate reference", self.attach(twice, base, unit, name="b8"), {}, "baseline_unusable:duplicate_bom_ref"),
            ("context the snapshot does not record", self.attach(report, base, unit, name="b9", context_sha256="1" * 64), {}, "context_differs_or_unproven"),
            ("not in the snapshot", self.attach(report, base, "maven:old/pom.xml", name="b10"), {}, "no_baseline_for_subject"),
        ):
            with self.subTest(label):
                res = self.update(base, base, [item], fresh, **options)
                self.assertDecision(res, unit, "regenerate_unit", reason)
                self.assertEqual(self.calls, [unit])
                self.assertFalse(res["verbatim_reuse"])

    def test_two_reports_for_one_configuration_are_both_refused(self) -> None:
        unit = "maven:api/pom.xml"
        base = self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0")])}, "base")
        items = [self.attach(resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": [f"x:{v}"], f"x:{v}": []}), base, unit, name=f"b{v}") for v in ("1", "2")]
        shas = set()
        for order in (items, items[::-1]):
            res = self.update(base, base, order, {unit: resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})})
            self.assertDecision(res, unit, "regenerate_unit", "several_baselines_for_one_configuration")
            shas.add(res["harmonized_sha256"])
        self.assertEqual(len(shas), 1)

    def test_build_context_must_be_the_same_and_stated(self) -> None:
        unit, files = "maven:api/pom.xml", {"api/pom.xml": pom("api", [("lib", "1.0.0")])}

        def with_context(name: str, digit: str) -> Path:
            path = self.dir / f"{name}-context.json"
            path.write_text(json.dumps([{"kind": "unit", "id": unit, "scope": "runtime", "sha256": digit * 64}]), encoding="utf-8")
            return self.snapshot(files, name, context_file=path)

        one, two = with_context("one", "1"), with_context("two", "2")
        report = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        for head, claimed, action in ((one, "1" * 64, "carry_forward_unit"), (two, "1" * 64, "regenerate_unit"), (one, "", "regenerate_unit"), (one, "2" * 64, "regenerate_unit")):
            with self.subTest(head=head.name, claimed=claimed[:1]):
                res = self.update(one, head, [self.attach(report, one, unit, context_sha256=claimed)], {unit: report})
                self.assertDecision(res, unit, action, *(["context_differs_or_unproven"] if action != "carry_forward_unit" else []))

    def test_compare_from_the_commit_that_produced_the_report(self) -> None:
        unit = "maven:api/pom.xml"
        a = self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0")])}, "a")
        b = self.snapshot({"api/pom.xml": pom("api", [("lib", "2.0.0")])}, "b")
        c = self.snapshot({"api/pom.xml": pom("api", [("lib", "2.0.0")]), "README.md": "docs"}, "c")
        item = self.attach(resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}), a, unit)
        fresh = {unit: resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:2.0.0"], "lib:2.0.0": []})}
        self.assertDecision(self.update(a, c, [item], fresh), unit, "regenerate_unit", "unit_changed")
        # Comparing the pull request's own parent shows no change, but the report does not come from there.
        self.assertEqual(H.compare_saved_snapshots(self.binary, b, c)["resolution_units"]["units"][0]["status"], "unchanged")
        self.assertDecision(self.update(b, c, [item], fresh), unit, "regenerate_unit", "baseline_source_mismatch")

    def test_dependency_on_a_moving_version_is_generated_again(self) -> None:
        unit = "maven:a/pom.xml"
        for version, action in (("1.0.0-SNAPSHOT", "regenerate_unit"), ("1.0.0", "carry_forward_unit")):
            files = {"a/pom.xml": pom("a", [("b", version)])}
            base, head = self.snapshot(files, "base"), self.snapshot({**files, "README.md": "new"}, "head")
            report = resolved_bom("a:1.0.0", {"a:1.0.0": [f"b:{version}"], f"b:{version}": []})
            res = self.update(base, head, [self.attach(report, base, unit)], {unit: report})
            self.assertDecision(res, unit, action, *(["moving_version:org.example:b:1.0.0-SNAPSHOT"] if "SNAPSHOT" in version else []))

    def test_missing_from_a_capped_inventory_is_not_removed(self) -> None:
        files = {f"lib-{n}.jar": self.jar(f"lib-{n}", "1.0.0") for n in range(6)}
        base, full, capped = self.snapshot(files, "base"), self.snapshot({k: v for k, v in files.items() if k != "lib-5.jar"}, "full"), self.snapshot(files, "capped", extra_args=["--target-rows", "3"])
        self.assertDecision(self.update(base, full, []), "lib-5.jar", "remove_standalone_target", "target_removed")
        res = self.update(base, capped, [])
        self.assertDecision(res, "lib-5.jar", "disclose_unresolved", "not_in_an_incomplete_inventory")
        self.assertIn("unresolved:lib-5.jar", res["gaps"])

    def test_snapshots_that_cannot_be_compared_lose_nothing(self) -> None:
        unit, files = "maven:api/pom.xml", {"api/pom.xml": pom("api", [("lib", "1.0.0")]), "vendor/plugin.jar": self.jar("plugin", "1.0.0")}
        base, head = self.snapshot(files, "base"), self.snapshot(files, "head", source="directory")
        self.assertNotEqual(H.compare_saved_snapshots(self.binary, base, head)["resolution_units"]["compatibility"], "comparable")
        report = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        jar = result("syft", syft_bom("x", [("pkg:maven/org.example/plugin@1.0.0", "/plugin.jar")]), scope="all", scan_root="vendor")
        res = self.update(base, head, [self.attach(report, base, unit)], {unit: report, "vendor/plugin.jar": jar})
        self.assertDecision(res, unit, "regenerate_unit", "unit_not_compared")
        self.assertDecision(res, "vendor/plugin.jar", "scan_standalone_target", "target_not_compared")

    def test_subject_that_the_comparison_left_out_is_not_lost(self) -> None:
        # dircue limits how many rows it returns and counts the rest as omitted.
        unit, files = "maven:api/pom.xml", {"api/pom.xml": pom("api", [("lib", "1.0.0")]), "vendor/plugin.jar": self.jar("plugin", "1.0.0")}
        base = self.snapshot(files, "base")
        changes = H.compare_saved_snapshots(self.binary, base, base)
        changes["resolution_units"].update(units=[], omitted=1)
        changes["targets"].update(entries=[], omitted=2)
        report = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        with mock.patch.object(H, "compare_saved_snapshots", return_value=changes):
            res = self.update(base, base, [self.attach(report, base, unit)], {unit: report})
        self.assertDecision(res, unit, "regenerate_unit", "unit_not_compared")
        self.assertDecision(res, "vendor/plugin.jar", "disclose_unresolved", "target_not_compared")

    # Reports that cover several subjects

    def test_component_nobody_owns_is_disclosed(self) -> None:
        api, web = "maven:api/pom.xml", "maven:web/pom.xml"
        files = {f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in ("api", "web")}
        base, head = self.snapshot(files, "base"), self.snapshot({**files, "api/pom.xml": pom("api", [("lib", "2.0.0")])}, "head")
        doc, roots = shared_report(*((f"maven:{n}/pom.xml", resolved_bom(f"{n}:1.0.0", {f"{n}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})) for n in ("api", "web")))
        doc["services"] = [{"bom-ref": "svc", "name": "orders"}]
        doc["components"].append({"bom-ref": "stray", "type": "library", "name": "stray", "version": "1", "purl": "pkg:maven/org.example/stray@1"})
        res = self.update(base, head, [self.attach(doc, base, api, web, root_refs=roots)], {api: resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:2.0.0"], "lib:2.0.0": []})})
        self.assertNotIn("pkg:maven/org.example/stray@1", component_purls(res["harmonized_sbom"]))
        self.assertIn({"subject_id": "pkg:maven/org.example/stray@1", "reason": "baseline_component_has_no_owner"}, res["unresolved_cases"])
        self.assertIn("baseline_components_without_owner:2", res["gaps"])  # the service counts as well
        self.assertEqual(coverage(res["harmonized_sbom"]), "incomplete")

    def test_package_tied_to_a_unit_only_by_its_path_is_kept(self) -> None:
        api, web = "maven:api/pom.xml", "maven:web/pom.xml"
        files = {f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in ("api", "web")}
        base, head = self.snapshot(files, "base"), self.snapshot({**files, "api/pom.xml": pom("api", [("lib", "2.0.0")])}, "head")
        doc, roots = shared_report(*((f"maven:{n}/pom.xml", resolved_bom(f"{n}:1.0.0", {f"{n}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})) for n in ("api", "web")))
        inner = {"bom-ref": "y-inner", "type": "library", "name": "y-inner", "version": "9"}
        doc["components"].append({"bom-ref": "z", "type": "library", "name": "z", "version": "9", "purl": "pkg:maven/org.example/z@9", "evidence": {"occurrences": [{"location": "web/pom.xml"}]}})
        doc["components"].append({"bom-ref": "y", "type": "library", "name": "y", "version": "9", "purl": "pkg:maven/org.example/y@9", "components": [inner]})
        doc["dependencies"].append({"ref": "z", "dependsOn": ["y-inner"]})
        res = self.update(base, head, [self.attach(doc, base, api, web, root_refs=roots)], {api: resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:2.0.0"], "lib:2.0.0": []})})
        self.assertLessEqual({"pkg:maven/org.example/z@9", "pkg:maven/org.example/y@9"}, component_purls(res["harmonized_sbom"]))
        key = web + ";scope=runtime"
        self.assertIn({"ref": key + "#z", "dependsOn": [key + "#y-inner"]}, res["harmonized_sbom"]["dependencies"])
        self.assertEqual(res["gaps"], [])
        # It is listed, but nothing says how the project reaches it.
        self.assertEqual(subject_claims(res["harmonized_sbom"], web + ";scope=runtime"), ("complete", "incomplete"))

    def test_more_reports_than_dircue_reads_in_one_run(self) -> None:
        names = [f"m{n:02}" for n in range(S.MAX_REPORTS + 1)]
        base = self.snapshot({f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in names}, "base")

        def report(name: str, version: str) -> dict:
            return resolved_bom(f"{name}:1.0.0", {f"{name}:1.0.0": [f"lib:{version}"], f"lib:{version}": []})

        items = [self.attach(report(n, "7.0.0" if n == names[-1] else "1.0.0"), base, f"maven:{n}/pom.xml", name=n) for n in names]
        res = self.update(base, base, items, {f"maven:{names[-1]}/pom.xml": report(names[-1], "1.0.0")})
        self.assertEqual(self.calls, [f"maven:{names[-1]}/pom.xml"])  # the wrong report is found wherever it is
        self.assertEqual((coverage(res["harmonized_sbom"]), res["post_merge_reconciliation"]["summary"]["unique_matches"]), ("complete", len(names)))

    def test_reports_that_only_fit_one_at_a_time_are_audited_one_at_a_time(self) -> None:
        names = ("one", "two", "three")
        base = self.snapshot({f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in names}, "base")
        items = [self.attach(resolved_bom(f"{n}:1.0.0", {f"{n}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}), base, f"maven:{n}/pom.xml", name=n) for n in names]
        with mock.patch.object(S, "RECONCILE_LIMITS", ("--max-rows", "16")):
            res = self.update(base, base, items)
        self.assertEqual({(s["inventory"], s["graph"]) for s in res["slices"].values()}, {("complete", "complete")})
        self.assertEqual((self.calls, coverage(res["harmonized_sbom"])), ([], "unknown"))

    def test_unit_without_a_known_root_is_generated_again(self) -> None:
        api, web = "maven:api/pom.xml", "maven:web/pom.xml"
        base = self.snapshot({f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in ("api", "web")}, "base")
        reports = {f"maven:{n}/pom.xml": resolved_bom(f"{n}:1.0.0", {f"{n}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}) for n in ("api", "web")}
        doc, roots = shared_report(*reports.items())
        res = self.update(base, base, [self.attach(doc, base, api, web, root_refs={api: roots[api]})], reports)
        self.assertDecision(res, api, "carry_forward_unit")
        self.assertDecision(res, web, "regenerate_unit", "baseline_root_unknown")
        res = self.update(base, base, [self.attach(doc, base, api, web, root_refs={**roots, web: "no-such-ref"})], reports)
        self.assertDecision(res, web, "regenerate_unit", "baseline_root_missing")

    def test_claims_in_a_shared_report_apply_to_the_unit_they_name(self) -> None:
        api, web = "maven:api/pom.xml", "maven:web/pom.xml"
        files = {f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in ("api", "web")}
        base, head = self.snapshot(files, "base"), self.snapshot({**files, "new/pom.xml": pom("new", [])}, "head")
        doc, roots = shared_report(*((f"maven:{n}/pom.xml", resolved_bom(f"{n}:1.0.0", {f"{n}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})) for n in ("api", "web")))
        doc["compositions"] = [{"aggregate": "incomplete", "assemblies": [roots[web]]}]
        merged = self.update(base, head, [self.attach(doc, base, api, web, root_refs=roots)], {"maven:new/pom.xml": resolved_bom("new:1.0.0", {"new:1.0.0": []})})["harmonized_sbom"]
        self.assertEqual(subject_claims(merged, api + ";scope=runtime"), ("complete", "complete"))
        self.assertEqual(subject_claims(merged, web + ";scope=runtime")[0], "incomplete")
        self.assertEqual(coverage(merged), "incomplete")

    def test_each_target_framework_is_its_own_report(self) -> None:
        unit = "nuget:app/App.csproj"
        base = self.snapshot({"app/App.csproj": csproj({"LibA": "1.0.0"}, "net8.0;net9.0")}, "base")
        head = self.snapshot({"app/App.csproj": csproj({"LibA": "2.0.0"}, "net8.0;net9.0")}, "head")

        def report(version: str, child: str) -> dict:
            return resolved_bom("App:1.0.0", {"App:1.0.0": [f"LibA:{version}"], f"LibA:{version}": [child], child: []}, NUGET)

        items = [self.attach(report("1.0.0", f"Shim:{n}"), base, unit, name=f"net{n}", scope="all", framework=f"net{n}.0") for n in (8, 9)]
        fresh = {unit: lambda d: result("t", report("2.0.0", "Shim:" + d["framework"][3]), scope=d["scope"], framework=d["framework"], has_resolved_graph=True)}
        doc = self.update(base, head, items, fresh)["harmonized_sbom"]
        for n in (8, 9):
            edges = reachable_purl_edges(doc, f"{unit};scope=all;framework=net{n}.0")
            self.assertEqual({b for _, b in edges}, purls("LibA:2.0.0", f"Shim:{n}", form=NUGET))
        same = {unit: lambda d: result("t", report("2.0.0", "Shim:8"), scope="all", has_resolved_graph=True)}
        self.assertDecision(self.update(base, head, items, same), unit, "disclose_unresolved", "configuration_generated_twice")

    # Files that no project owns

    def test_flat_report_and_a_replaced_jar(self) -> None:
        unit = "maven:api/pom.xml"
        base = self.snapshot({"api/pom.xml": pom("api", [("core", "1.0.0")]), "vendor/plugin.jar": self.jar("plugin", "1.0.0")}, "base")
        head = self.snapshot({"api/pom.xml": pom("api", [("core", "2.0.0")]), "vendor/plugin.jar": self.jar("plugin", "2.0.0")}, "head")
        flat = result("syft", syft_bom("/scan", [("pkg:maven/org.example/core@2.0.0", "/pom.xml"), ("pkg:maven/org.example/extra@1", "/pom.xml")]), scan_root="api")
        jar = result("syft", syft_bom("plugin.jar", [("pkg:maven/org.example/plugin@2.0.0", "/plugin.jar")]), scope="all", scan_root="vendor")
        res = self.update(base, head, [self.attach(syft_bom("/scan", [("pkg:maven/org.example/core@1.0.0", "/pom.xml")]), base, unit, scan_root="api", coverage="unknown")], {unit: flat, "vendor/plugin.jar": jar})
        # A flat report keeps every package it listed, even though nothing links them.
        self.assertEqual(component_purls(res["harmonized_sbom"]), {f"pkg:maven/org.example/{p}" for p in ("core@2.0.0", "extra@1", "plugin@2.0.0")})
        self.assertDecision(res, "vendor/plugin.jar", "scan_standalone_target", "target_changed")
        self.assertEqual(coverage(res["harmonized_sbom"]), "unknown")

    def test_unchanged_jar_is_reused_only_if_the_old_report_listed_it(self) -> None:
        unit = "maven:api/pom.xml"
        files = {"api/pom.xml": pom("api", [("core", "1.0.0")]), "vendor/plugin.jar": self.jar("plugin", "1.0.0"), "vendor/other.jar": self.jar("other", "1.0.0")}
        base = self.snapshot(files, "base")
        doc, roots = shared_report((unit, resolved_bom("api:1.0.0", {"api:1.0.0": ["core:1.0.0"], "core:1.0.0": []})))
        doc["components"].append({"bom-ref": "p", "type": "library", "name": "plugin", "version": "1.0.0", "purl": "pkg:maven/org.example/plugin@1.0.0", "evidence": {"occurrences": [{"location": "vendor/plugin.jar"}]}})
        targets = {e["path"]: e["id"] for e in json.loads(base.read_bytes())["targets"]["entries"]}
        item = self.attach(doc, base, unit, root_refs=roots, target_ids=[targets["vendor/plugin.jar"], targets["vendor/other.jar"]])
        res = self.update(base, base, [item])
        self.assertDecision(res, "vendor/plugin.jar", "carry_forward_standalone_target")
        self.assertDecision(res, "vendor/other.jar", "disclose_unresolved", "subject_absent_from_baseline")
        self.assertIn("pkg:maven/org.example/plugin@1.0.0", component_purls(res["harmonized_sbom"]))
        self.assertEqual(self.calls, ["vendor/other.jar"])

    def test_archive_decides_for_the_files_inside_it(self) -> None:
        base = self.snapshot({"README.md": "x"}, "base")
        head = self.snapshot({"good.zip": archive("in/a.jar"), "odd.zip": archive("in/b.jar", "../outside.jar"), "bad.zip": archive("in/c.jar")}, "head")

        def scan(name: str) -> O.GeneratorResult:
            return result("syft", {**syft_bom(name, [("pkg:generic/x@1", "/" + name)])}, scope="all", scan_root="", has_resolved_graph=True)

        res = self.update(base, head, [], {n: scan(n) for n in ("good.zip", "odd.zip")})
        self.assertDecision(res, "in/a.jar", "covered_by_parent_archive")
        self.assertDecision(res, "in/b.jar", "disclose_unresolved", "parent_archive_not_fully_scanned")
        self.assertDecision(res, "in/c.jar", "disclose_unresolved", "parent_archive_not_fully_scanned")
        doubts = {v["inventory"]: v["doubts"] for v in res["slices"].values()}
        self.assertEqual(doubts, {"complete": [], "unknown": ["archive_membership_partial"]})

    def test_mixed_change_is_judged_subject_by_subject(self) -> None:
        jars = {f"vendor/extra-{n}.jar": self.jar(f"extra-{n}", "1.0.0") for n in range(6)}
        files = {"keep/pom.xml": pom("keep", [("k", "1.0.0")]), "gone/package.json": package_json("gone", {"x": "1.0.0"}), "Dockerfile": "FROM scratch\nCOPY run.sh /\n", "run.sh": "one", "zz/vcpkg.json": '{"name":"n"}\n', "a-big.jar": self.jar("big", "1.0.0", b"A" * 8192 + b"1"), **jars}
        limits = {"extra_args": ["--target-file-bytes", "4096", "--target-rows", "5"]}
        base = self.snapshot(files, "base", **limits)
        changed = {**files, "keep/pom.xml": pom("keep", [("k", "2.0.0")]), "run.sh": "two", "a-big.jar": self.jar("big", "1.0.0", b"A" * 8192 + b"2")}
        del changed["gone/package.json"]
        head = self.snapshot(changed, "head", **limits)
        units = {"maven:keep/pom.xml": resolved_bom("keep:1.0.0", {"keep:1.0.0": ["k:1.0.0"], "k:1.0.0": []}), "npm:gone/package.json": resolved_bom("gone:1.0.0", {"gone:1.0.0": ["x:1.0.0"], "x:1.0.0": []}, NPM)}
        doc, roots = shared_report(*units.items())
        results = [self.update(base, head, [self.attach(doc, base, *units, root_refs=roots)], {"maven:keep/pom.xml": resolved_bom("keep:1.0.0", {"keep:1.0.0": []})}, out=f"out-{n}") for n in "ab"]
        res = results[0]
        self.assertDecision(res, "npm:gone/package.json", "retire_removed_unit")
        self.assertDecision(res, "maven:keep/pom.xml", "disclose_unresolved", "empty_components")
        self.assertDecision(res, "Dockerfile", "disclose_unresolved", "container_context_unknown")
        # The archive differs only past the part dircue read, so it is unverified, not unchanged.
        self.assertDecision(res, "a-big.jar", "disclose_unresolved", "target_unverified")
        self.assertTrue(any(g.startswith("targets_omitted:") for g in res["gaps"]), res["gaps"])
        self.assertDecision(res, "unassigned:zz/vcpkg.json", "disclose_unresolved")  # past the file limit, still listed
        self.assertEqual([r["harmonized_sha256"] for r in results], [res["harmonized_sha256"]] * 2)

    def test_fingerprint_cache_reuses_across_branches_and_refuses_incomplete_or_moving_units(self) -> None:
        unit = "maven:api/pom.xml"
        cache_dir = self.dir / "fp-cache"
        files_a = {"api/pom.xml": pom("api", [("lib", "1.0.0")]), "README.md": "branch-a"}
        files_b = {"api/pom.xml": pom("api", [("lib", "2.0.0")]), "README.md": "branch-b"}
        files_c = {"api/pom.xml": pom("api", [("lib", "1.0.0")]), "README.md": "branch-c-reverted"}

        # Populate cache from branch A via orchestrate.run_pipeline.
        self.commit(files_a)
        self.pipeline(
            lambda tool, *_: result(tool, resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}), has_resolved_graph=True),
            out="base-a",
            cache_dir=cache_dir,
            freshness_bucket="2026-W52",
        )
        # Branch B changed lib -> 2.0.0; branch C reverted lib -> 1.0.0. Even comparing B -> C
        # (where B's baseline has 2.0.0!), C's complete unit fingerprint hits A's cached SBOM!
        snap_b = self.snapshot(files_b, "snap-b")
        snap_c = self.snapshot(files_c, "snap-c")
        res_hit = self.update(
            snap_b, snap_c, [],
            out="cache-hit",
            cache_dir=cache_dir,
            cache_tool="cyclonedx-maven-plugin",
            cache_tool_digest="1.0.0",
            freshness_bucket="2026-W52",
        )
        self.assertDecision(res_hit, unit, "cache_hit_unit", "complete_fingerprint_cache_hit")
        self.assertEqual(self.calls, [])
        self.assertEqual(coverage(res_hit["harmonized_sbom"]), "complete")
        self.assertEqual(res_hit["post_merge_reconciliation"]["summary"]["unique_matches"], 1)

        # Different freshness bucket, freshness_ok=False, directory scan (ancestor_inputs_uninspected),
        # or moving -SNAPSHOT version MUST refuse the cache!
        res_stale = self.update(
            snap_b, snap_c, [],
            {unit: resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})},
            out="cache-miss-bucket",
            cache_dir=cache_dir,
            cache_tool="cyclonedx-maven-plugin",
            cache_tool_digest="1.0.0",
            freshness_bucket="2027-W01",
        )
        self.assertDecision(res_stale, unit, "regenerate_unit")
        self.assertEqual(self.calls, [unit])

        dir_snap = json.loads(self.snapshot(files_c, "dir-c", source="directory").read_bytes())
        self.assertIsNone(S.unit_cache_key(dir_snap, S.snapshot_units(dir_snap)[unit], tool="t", tool_digest="1"))
        snap_mov = json.loads(self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0-SNAPSHOT")])}, "mov").read_bytes())
        self.assertIsNone(S.unit_cache_key(snap_mov, S.snapshot_units(snap_mov)[unit], tool="t", tool_digest="1"))

    # Command line

    def test_command_line_updates_a_saved_bundle(self) -> None:
        graphs = {n: {f"{n}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []} for n in ("api", "web")}
        files = {f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in graphs}
        self.commit(files)
        self.pipeline(lambda tool, subject, path, *_: result(tool, resolved_bom(f"{path}:1.0.0", graphs[path]), has_resolved_graph=True), out="base")
        self.commit({**files, "api/pom.xml": pom("api", [("lib", "2.0.0")])})
        plan = self.dir / "report.json"
        # Under --base-path {source}, Syft writes paths relative to the repository root.
        plan.write_text(json.dumps(syft_bom("@", [("pkg:maven/org.example/lib@2.0.0", "/api/pom.xml")])), encoding="utf-8")
        script = self.dir / "stub.py"
        script.write_text("import pathlib, sys\nout = next(a for a in sys.argv if 'report-' in a).split('=')[-1]\npathlib.Path(out).write_text(pathlib.Path(sys.argv[1]).read_text())\n", encoding="utf-8")
        launcher = write_launcher(self.dir, "syft", sys.executable, script, plan)
        text = io.StringIO()
        with redirect_stdout(text):
            code = H.main(["--dircue", str(self.binary), "--base", str(self.dir / "base"), "--out", str(self.dir / "out"), "--tool", f"syft={launcher}", str(self.repo)])
        self.assertEqual((code, json.loads(text.getvalue())["decisions"]), (0, {"carry_forward_unit": 1, "regenerate_unit": 1}))
        doc = json.loads((self.dir / "out" / "harmonized.cdx.json").read_text(encoding="utf-8"))
        self.assertEqual(component_purls(doc), purls("web:1.0.0", "lib:1.0.0") | {"pkg:maven/org.example/lib@2.0.0"})


if __name__ == "__main__":
    unittest.main()
