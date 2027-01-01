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
    ALL_TIERS, DESCRIPTORS, ExampleTest, archive, build_runner, cdx_bytes, component_purls, coverage, csproj, package_json, package_lock, pom,
    reachable_purl_edges, reachable_purl_vertices, remove_tree, resolved_bom, result, subject_claims, syft_bom, validate_official_cyclonedx, write_launcher,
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
    def setUp(self) -> None:
        super().setUp()
        self._out_seq = 0

    def attach(self, doc: dict, snapshot: Path, *units: str, name: str = "baseline", **known) -> H.BaselineAttachment:
        path = self.dir / f"{name}.cdx.json"
        path.write_bytes(cdx_bytes(doc))
        return H.BaselineAttachment(**{"path": path, "unit_ids": list(units), "snapshot_sha256": S.sha256_bytes(snapshot.read_bytes()), "coverage": "complete", "tool": "t", "tool_version": "1.0.0", **known})

    def update(self, base: Path, head: Path, baselines: list[H.BaselineAttachment], fresh=None, out: str | None = None, **options) -> dict:
        """Run the harmonizer. `fresh` maps a subject ID or path to a report, a result, or nothing."""
        self.calls: list[str] = []
        if out is None:
            self._out_seq += 1
            out = f"out-{self._out_seq}"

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
        res = self.update(base, head, [item], out="out")
        self.assertTrue(res["verbatim_reuse"])
        self.assertEqual((self.dir / "out" / "harmonized.cdx.json").read_bytes(), item.path.read_bytes())
        self.assertEqual((self.calls, res["post_merge_reconciliation"]["summary"]["unique_matches"]), ([], 1))
        # Its bundle can start the next run, which then has the same layout as a full run.
        base, baselines = H.baselines_from_bundle(self.dir / "out")
        res = self.update(base, head, baselines, out="next")
        self.assertFalse(res["verbatim_reuse"])
        self.assertEqual((self.calls, res["harmonized_sbom"]["metadata"]["component"]["bom-ref"], coverage(res["harmonized_sbom"])), ([], S.DOCUMENT_REF, "complete"))

    def test_verbatim_reuse_cannot_restore_withheld_properties_or_historical_paths(self) -> None:
        base = self.snapshot({"api/pom.xml": pom("api", [("core", "1.0.0")])}, "base")
        for label, fields in (
            ("property", {"properties": [{"name": "strange", "value": "CANARY"}]}),
            ("history", {"pedigree": {"ancestors": [{"type": "library", "name": "prior", "evidence": {"occurrences": [{"location": "../CANARY"}]}}]}}),
        ):
            with self.subTest(label=label):
                doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["core:1.0.0"], "core:1.0.0": []})
                doc["components"][0].update(fields)
                item = self.attach(doc, base, "maven:api/pom.xml", name=label)
                res = self.update(base, base, [item], out=label)
                self.assertFalse(res["verbatim_reuse"])
                self.assertEqual(self.calls, [])
                record = O.read_bundle(self.dir / label)["reports"][0]["generation_record"]
                self.assertIsNone(record["exit_code"])  # The imported report has no observed exit code.
                self.assertNotIn(b"CANARY", (self.dir / label / "harmonized.cdx.json").read_bytes())
                self.assertEqual(component_purls(res["harmonized_sbom"]), purls("api:1.0.0", "core:1.0.0"))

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
        files = {f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in ("api", "bad", "demo")} | {"vendor/skip.jar": self.jar("skip", "1.0.0"), "zz/yarn.lock": "# yarn lockfile v1\n", "Dockerfile": "FROM scratch\n"}
        # What the first run recorded about a report has to survive being reused.
        files |= {"open/pom.xml": pom("open", [("lib", "1.0.0")])}
        caps = build_runner(tools=set(O.TOOLS) - {"cyclonedx-maven-plugin"}, exclude_paths={"demo": "example code", "vendor/skip.jar": "not shipped"})

        def generate(tool, subject, path, *_):
            graph = {f"{path}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}
            valid_ann = [{"subjects": [f"pkg:maven/org.example/{path}@1.0.0?type=jar"], "annotator": {"individual": {"name": "n"}}, "timestamp": "2026-01-01T00:00:00Z", "text": "t"}]
            doc = resolved_bom(f"{path}:1.0.0", graph, annotations=valid_ann)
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
        self.assertEqual(res["gaps"], ["excluded_by_policy:demo", "excluded_by_policy:maven:demo/pom.xml", "excluded_by_policy:vendor/skip.jar", "unresolved:Dockerfile", "unresolved:maven:bad/pom.xml", "unresolved:zz/yarn.lock"])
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
            ("another project", resolved_bom("other:1.0.0", {"other:1.0.0": ["z:1.0.0"], "z:1.0.0": []}), "wrong_root_identity"),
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
        inner = {"bom-ref": "y-inner", "type": "library", "name": "y-inner", "version": "9", "purl": "pkg:maven/org.example/y-inner@9"}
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
        same = {unit: lambda d: result("t", report("2.0.0", "Shim:8"), scope="all", framework="net8.0", has_resolved_graph=True)}
        res_mismatch = self.update(base, head, items, same, out="fw-mismatch")
        # H5: net8.0 succeeds and is retained while substituted net9.0 is rejected with framework_mismatch!
        self.assertDecision(res_mismatch, f"{unit};framework=net9.0", "disclose_unresolved", "framework_mismatch")
        self.assertIn(f"{unit};scope=all;framework=net8.0", res_mismatch["slices"])
        self.assertNotIn(f"{unit};scope=all;framework=net9.0", res_mismatch["slices"])
        # Substituting win-x64 for requested linux-x64 is also rejected (disclosed under its qualified config label).
        rt_items = [self.attach(report("1.0.0", "Shim:8"), base, unit, name="rt", scope="all", framework="net8.0", runtime="linux-x64")]
        bad_rt = {unit: lambda d: result("t", report("2.0.0", "Shim:8"), scope="all", framework="net8.0", runtime="win-x64", has_resolved_graph=True)}
        res_rt = self.update(base, head, rt_items, bad_rt, out="rt-mismatch")
        self.assertDecision(res_rt, f"{unit};framework=net8.0;runtime=linux-x64", "disclose_unresolved", "runtime_mismatch")
        self.assertDecision(res_rt, f"{unit};framework=net9.0", "disclose_unresolved", "framework_mismatch")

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
            found = [("pkg:generic/x@1", "/" + name)]
            if name == "good.zip":
                found.append(("pkg:generic/a@1", "/" + name + ":in/a.jar"))
            return result("syft", {**syft_bom(name, found)}, scope="all", scan_root="", has_resolved_graph=True)

        res = self.update(base, head, [], {n: scan(n) for n in ("good.zip", "odd.zip")})
        self.assertDecision(res, "in/a.jar", "covered_by_parent_archive")
        self.assertDecision(res, "in/b.jar", "disclose_unresolved", "parent_archive_not_fully_scanned")
        self.assertDecision(res, "in/c.jar", "disclose_unresolved", "parent_archive_not_fully_scanned")
        doubts = {v["inventory"]: v["doubts"] for v in res["slices"].values()}
        self.assertEqual(doubts, {"complete": [], "unknown": ["archive_membership_partial"]})
        # H7: Parent archive report with NO child evidence must leave nested child unresolved!
        res_no_ev = self.update(base, head, [], {"good.zip": result("syft", syft_bom("good.zip", [("pkg:generic/x@1", "/good.zip")]), scope="all", scan_root="", has_resolved_graph=True)}, out="no-ev")
        self.assertDecision(res_no_ev, "in/a.jar", "disclose_unresolved", "parent_report_lacks_child_evidence")

    def test_mixed_change_is_judged_subject_by_subject(self) -> None:
        jars = {f"vendor/extra-{n}.jar": self.jar(f"extra-{n}", "1.0.0") for n in range(6)}
        files = {"keep/pom.xml": pom("keep", [("k", "1.0.0")]), "gone/package.json": package_json("gone", {"x": "1.0.0"}), "Dockerfile": "FROM scratch\nCOPY run.sh /\n", "run.sh": "one", "zz/yarn.lock": "# yarn lockfile v1\n", "a-big.jar": self.jar("big", "1.0.0", b"A" * 8192 + b"1"), **jars}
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
        self.assertDecision(res, "unassigned:zz/yarn.lock", "disclose_unresolved")  # past the file limit, still listed
        self.assertEqual([r["harmonized_sha256"] for r in results], [res["harmonized_sha256"]] * 2)

    def test_fingerprint_cache_reuses_across_branches_and_refuses_incomplete_or_moving_units(self) -> None:
        unit = "maven:api/pom.xml"
        cache_dir = self.dir / "fp-cache"
        files_a = {"api/pom.xml": pom("api", [("lib", "1.0.0")]), "README.md": "branch-a"}
        files_b = {"api/pom.xml": pom("api", [("lib", "2.0.0")]), "README.md": "branch-b"}
        files_c = {"api/pom.xml": pom("api", [("lib", "1.0.0")]), "README.md": "branch-c-reverted"}

        # Populate cache from branch A via orchestrate.run_pipeline with real tool_digest + argv.
        self.commit(files_a)
        tool_sha = "a" * 64
        self.pipeline(
            lambda tool, *_: result(tool, resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}), has_resolved_graph=True, tool_digest=tool_sha),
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
            cache_tool_digest=tool_sha,
            freshness_bucket="2026-W52",
        )
        self.assertDecision(res_hit, unit, "cache_hit_unit", "complete_fingerprint_cache_hit")
        self.assertEqual(self.calls, [])
        self.assertEqual(coverage(res_hit["harmonized_sbom"]), "complete")
        self.assertEqual(res_hit["post_merge_reconciliation"]["summary"]["unique_matches"], 1)

        # Mutation checks (Claude 3.11):
        # 1. Different freshness bucket refuses cache;
        res_stale = self.update(
            snap_b, snap_c, [],
            {unit: resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})},
            out="cache-miss-bucket",
            cache_dir=cache_dir,
            cache_tool="cyclonedx-maven-plugin",
            cache_tool_digest=tool_sha,
            freshness_bucket="2027-W01",
        )
        self.assertDecision(res_stale, unit, "regenerate_unit")
        self.assertEqual(self.calls, [unit])
        # 2. freshness_ok=False (--baseline-expired) refuses cache too!
        res_exp = self.update(
            snap_b, snap_c, [],
            {unit: resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})},
            out="cache-miss-expired",
            freshness_ok=False,
            cache_dir=cache_dir,
            cache_tool="cyclonedx-maven-plugin",
            cache_tool_digest=tool_sha,
            freshness_bucket="2026-W52",
        )
        self.assertDecision(res_exp, unit, "regenerate_unit")
        # 3. Corrupt/truncated .meta.json or altered cached .cdx.json checksum is treated as a clean miss (no crash!).
        meta_file = next(p for p in cache_dir.glob("*.meta.json") if json.loads(p.read_text(encoding="utf-8")).get("freshness_bucket") == "2026-W52")
        orig_meta = meta_file.read_bytes()
        meta_file.write_text("{truncated", encoding="utf-8")
        res_corrupt = self.update(
            snap_b, snap_c, [],
            {unit: resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})},
            out="cache-corrupt-meta",
            cache_dir=cache_dir, cache_read_only=True,
            cache_tool="cyclonedx-maven-plugin", cache_tool_digest=tool_sha, freshness_bucket="2026-W52",
        )
        self.assertDecision(res_corrupt, unit, "regenerate_unit")
        meta_file.write_bytes(orig_meta)
        cdx_file = meta_file.with_name(meta_file.name.replace(".meta.json", ".cdx.json"))
        orig_cdx = cdx_file.read_bytes()
        cdx_file.write_bytes(orig_cdx + b" ")
        res_tamper = self.update(
            snap_b, snap_c, [],
            {unit: resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})},
            out="cache-tamper-cdx",
            cache_dir=cache_dir, cache_read_only=True,
            cache_tool="cyclonedx-maven-plugin", cache_tool_digest=tool_sha, freshness_bucket="2026-W52",
        )
        self.assertDecision(res_tamper, unit, "regenerate_unit")
        cdx_file.write_bytes(orig_cdx)

        # 4. Incomplete fingerprint, directory scan, empty tool_digest, and ALL floating versions refuse cache keys!
        dir_snap = json.loads(self.snapshot(files_c, "dir-c", source="directory").read_bytes())
        self.assertIsNone(S.unit_cache_key(dir_snap, S.snapshot_units(dir_snap)[unit], tool="t", tool_digest=tool_sha))
        self.assertIsNone(S.unit_cache_key(json.loads(snap_c.read_bytes()), S.snapshot_units(json.loads(snap_c.read_bytes()))[unit], tool="t", tool_digest=""))
        for label, bad_files, bad_unit in (
            ("maven-snapshot", {"api/pom.xml": pom("api", [("lib", "1.0.0-SNAPSHOT")])}, unit),
            ("maven-range", {"api/pom.xml": pom("api", [("lib", "[1.0,2.0)")])}, unit),
            ("maven-latest", {"api/pom.xml": pom("api", [("lib", "LATEST")])}, unit),
            ("nuget-wildcard", {"app/App.csproj": csproj({"LibA": "2.*"})}, "nuget:app/App.csproj"),
            ("npm-unlocked-caret", {"web/package.json": package_json("web", {"chalk": "^5.3.0"})}, "npm:web/package.json"),
        ):
            with self.subTest(floating=label):
                s = json.loads(self.snapshot(bad_files, f"flt-{label}").read_bytes())
                self.assertIsNone(S.unit_cache_key(s, S.snapshot_units(s)[bad_unit], tool="t", tool_digest=tool_sha))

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
        # Overlapping output/base/repo is rejected by harmonizer CLI too (Claude 3.11).
        with self.assertRaisesRegex(ValueError, "outside the repository"):
            H.main(["--dircue", str(self.binary), "--base", str(self.dir / "base"), "--out", str(self.dir / "base" / "nested"), "--tool", f"syft={launcher}", str(self.repo)])
        # A cache inside the repository or the saved bundle is refused too.
        for n, cache in enumerate((self.repo / "cache", self.dir / "base" / "cache")):
            with self.subTest(cache), self.assertRaisesRegex(ValueError, "outside the repository"):
                H.main(["--dircue", str(self.binary), "--base", str(self.dir / "base"), "--cache-dir", str(cache), "--out", str(self.dir / f"out-cache-{n}"), "--tool", f"syft={launcher}", str(self.repo)])

    # Adversarial review regressions (H3, H4, H5, H6, H8, H9, H10, H11, Claude 2.1-2.10, Final Scenario)

    def test_verbatim_shortcut_never_retains_removed_service_or_incomplete_graph_h4(self) -> None:
        api, web = "maven:api/pom.xml", "maven:web/pom.xml"
        files = {f"{n}/pom.xml": pom(n, [("lib" if n == "api" else "exclusive", "1.0.0")]) for n in ("api", "web")}
        base = self.snapshot(files, "base")
        head = self.snapshot({"api/pom.xml": files["api/pom.xml"]}, "head")
        doc, roots = shared_report(
            (api, resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})),
            (web, resolved_bom("web:1.0.0", {"web:1.0.0": ["exclusive:1.0.0"], "exclusive:1.0.0": []})),
        )
        next(c for c in doc["components"] if c["name"] == "exclusive")["evidence"] = {"occurrences": [{"location": "web/pom.xml"}]}
        doc["compositions"] = [{"aggregate": "complete"}]
        # Only api root is mapped; web is deleted at head. Verbatim shortcut MUST NOT fire!
        res = self.update(base, head, [self.attach(doc, base, api, web, root_refs={api: roots[api]})], out="h4-removed")
        self.assertFalse(res["verbatim_reuse"])
        self.assertNotIn("pkg:maven/org.example/exclusive@1.0.0?type=jar", component_purls(res["harmonized_sbom"]))
        self.assertDecision(res, web, "retire_removed_unit")
        # Producer claims complete while leaf adjacency is missing -> MUST NOT reuse verbatim!
        no_leaf = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"]}, compositions=[{"aggregate": "complete"}])
        res_nl = self.update(head, head, [self.attach(no_leaf, head, api, name="nl")], out="h4-noleaf")
        self.assertFalse(res_nl["verbatim_reuse"])
        self.assertNotEqual(coverage(res_nl["harmonized_sbom"]), "complete")

    def test_single_baseline_missing_root_and_member_ids_h3(self) -> None:
        api = "maven:api/pom.xml"
        base = self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0")])}, "base")
        doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        # Explicit nonexistent root_ref on a single-subject baseline MUST be refused.
        bad_root = self.attach(doc, base, api, root_refs={api: "nonexistent-root-ref"})
        res = self.update(base, base, [bad_root], {api: doc}, out="h3-missing-root")
        self.assertDecision(res, api, "regenerate_unit", "baseline_root_missing")
        # Member-only baseline attachment resolves unambiguously to its owning unit.
        member_only = H.BaselineAttachment(
            path=bad_root.path, member_ids=["api/pom.xml"],
            snapshot_sha256=S.sha256_bytes(base.read_bytes()), coverage="complete", tool="t", tool_version="1.0.0",
        )
        res_m = self.update(base, base, [member_only], out="h3-member-only")
        self.assertDecision(res_m, api, "carry_forward_unit")
        # Mismatched member_ids alongside unit_ids is refused.
        bad_m = self.attach(doc, base, api, member_ids=["other/pom.xml"])
        res_bm = self.update(base, base, [bad_m], {api: doc}, out="h3-bad-member")
        self.assertDecision(res_bm, api, "regenerate_unit", "baseline_member_list_mismatch")

    def test_second_member_context_change_is_detected_h5(self) -> None:
        parent_pom = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>reactor</artifactId><version>1.0.0</version><packaging>pom</packaging><modules><module>m1</module><module>m2</module></modules></project>\n'
        child = lambda name: f'<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><parent><groupId>org.example</groupId><artifactId>reactor</artifactId><version>1.0.0</version></parent><artifactId>{name}</artifactId><dependencies><dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>1.0.0</version></dependency></dependencies></project>\n'
        files = {"pom.xml": parent_pom, "m1/pom.xml": child("m1"), "m2/pom.xml": child("m2")}
        ctx_base = self.dir / "ctx-base.json"
        ctx_head = self.dir / "ctx-head.json"
        ctx_base.write_text(json.dumps([
            {"kind": "member", "id": "m1/pom.xml", "scope": "runtime", "sha256": "1" * 64},
            {"kind": "member", "id": "m2/pom.xml", "scope": "runtime", "sha256": "1" * 64},
        ]), encoding="utf-8")
        ctx_head.write_text(json.dumps([
            {"kind": "member", "id": "m1/pom.xml", "scope": "runtime", "sha256": "1" * 64},
            {"kind": "member", "id": "m2/pom.xml", "scope": "runtime", "sha256": "2" * 64},
        ]), encoding="utf-8")
        base = self.snapshot(files, "base", context_file=ctx_base)
        head = self.snapshot(files, "head", context_file=ctx_head)
        unit = "maven:pom.xml"
        doc = resolved_bom("reactor:1.0.0", {"reactor:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        item = self.attach(doc, base, unit, member_contexts=(("m1/pom.xml", "1" * 64), ("m2/pom.xml", "1" * 64)))
        res = self.update(base, head, [item], {unit: doc}, out="h5-member-ctx")
        self.assertDecision(res, unit, "regenerate_unit", "context_differs_or_unproven")
        self.assertEqual(self.calls, [unit])

    def test_deleted_loose_jar_inside_unchanged_unit_dir_invalidates_directory_scan_h6(self) -> None:
        unit = "maven:api/pom.xml"
        files_a = {"api/pom.xml": pom("api", [("core", "1.0.0")]), "api/lib/vendored.jar": self.jar("vendored", "1.0.0")}
        files_b = {"api/pom.xml": files_a["api/pom.xml"]}
        base = self.snapshot(files_a, "base")
        head = self.snapshot(files_b, "head")
        # Baseline produced by static directory scanner (syft) saw both core and vendored.jar.
        old_api = syft_bom("/scan", [("pkg:maven/org.example/core@1.0.0", "/pom.xml"), ("pkg:maven/org.example/vendored@1.0.0", "/lib/vendored.jar")])
        new_api = syft_bom("/scan", [("pkg:maven/org.example/core@1.0.0", "/pom.xml")])
        targets = {e["path"]: e["id"] for e in json.loads(base.read_bytes())["targets"]["entries"]}
        old_jar = syft_bom("vendored.jar", [("pkg:maven/org.example/vendored@1.0.0", "/vendored.jar")])
        items = [
            self.attach(old_api, base, unit, name="api", tool="syft", scan_root="api", coverage="unknown"),
            self.attach(old_jar, base, name="jar", target_ids=[targets["api/lib/vendored.jar"]], scope="all", tool="syft", scan_root="api/lib", coverage="unknown"),
        ]
        res = self.update(base, head, items, {unit: result("syft", new_api, scan_root="api")}, out="h6-jar")
        self.assertDecision(res, unit, "regenerate_unit", "nested_standalone_target_changed")
        self.assertNotIn("pkg:maven/org.example/vendored@1.0.0", component_purls(res["harmonized_sbom"]))

    def test_cli_cache_hit_provenance_upgrade_and_17_baseline_under_16_h8_h9_h11(self) -> None:
        # Full CLI A -> B -> C test:
        #   A: web/package.json (chalk 5.3.0) + api/pom.xml (lib 1.0.0) -> orchestrate.main populates cache & bundle A
        #   B: api/pom.xml changed to lib 2.0.0 -> harmonize.main regenerates api, carries web -> bundle B
        #   C: api/pom.xml reverted to lib 1.0.0 -> harmonize.main --base B --cache-dir --cache-read-only hits cache with ZERO invocations!
        files_a = {"api/pom.xml": pom("api", [("lib", "1.0.0")]), "web/package.json": package_json("web", {"chalk": "5.3.0"}), "web/package-lock.json": package_lock("web", {"chalk": "5.3.0"})}
        files_b = {**files_a, "api/pom.xml": pom("api", [("lib", "2.0.0")])}
        script = self.dir / "cli_syft.py"
        counter = self.dir / "runs.txt"
        script.write_text(
            "import json, pathlib, sys\n"
            "args = sys.argv[1:]\n"
            "ctr = pathlib.Path(sys.argv[1])\n"
            "ctr.write_text(str(int(ctr.read_text()) + 1 if ctr.exists() else 1))\n"
            "target = next(a for a in args if a.startswith('dir:'))[4:]\n"
            "out = pathlib.Path(next(a for a in args if 'cyclonedx-json@1.6=' in a).split('=', 1)[1])\n"
            "if pathlib.Path(target).name == 'api':\n"
            "    ver = '2.0.0' if '2.0.0' in (pathlib.Path(target) / 'pom.xml').read_text() else '1.0.0'\n"
            "    purls = [(f'pkg:maven/org.example/lib@{ver}', '/api/pom.xml')]\n"
            "else:\n"
            "    purls = [('pkg:npm/chalk@5.3.0', '/web/package-lock.json')]\n"
            "comps = [{'type':'library','bom-ref':p,'name':p.split('@')[0].split('/')[-1],'version':p.split('@')[1],'purl':p,'properties':[{'name':'syft:location:0:path','value':loc}]} for p, loc in purls]\n"
            "doc = {'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'metadata':{'component':{'type':'file','bom-ref':'root','name':target}},'components':comps}\n"
            "out.write_text(json.dumps(doc), encoding='utf-8')\n",
            encoding="utf-8",
        )
        launcher = write_launcher(self.dir, "syft", sys.executable, script, counter)
        cache_dir = self.dir / "cli-cache"
        self.commit(files_a)
        with redirect_stdout(io.StringIO()):
            self.assertEqual(O.main(["--dircue", str(self.binary), "--tool", f"syft={launcher}", "--cache-dir", str(cache_dir), "--freshness-bucket", "2026-W52", "--out", str(self.dir / "bundle-a"), str(self.repo)]), 0)
        self.assertEqual(int(counter.read_text()), 2)
        bundle_a = O.read_bundle(self.dir / "bundle-a")
        self.assertEqual(sorted(r["subject_id"] for r in bundle_a["reports"]), ["maven:api/pom.xml", "npm:web/package.json"])
        snap_a_sha = bundle_a["snapshot"]["sha256"]

        self.commit(files_b)
        with redirect_stdout(io.StringIO()):
            self.assertEqual(H.main(["--dircue", str(self.binary), "--base", str(self.dir / "bundle-a"), "--tool", f"syft={launcher}", "--cache-dir", str(cache_dir), "--freshness-bucket", "2026-W52", "--out", str(self.dir / "bundle-b"), str(self.repo)]), 0)
        self.assertEqual(int(counter.read_text()), 3)  # only api regenerated

        # H9: Relocate bundle-b, verify original generation_record for web still points back to snapshot A AND reports/ is intact!
        moved_b = (self.dir / "bundle-b").rename(self.dir / "bundle-b-moved")
        b_meta = O.read_bundle(moved_b)
        web_rep = next(r for r in b_meta["reports"] if r["subject_id"] == "npm:web/package.json")
        self.assertEqual(web_rep["generation_record"]["origin_snapshot_sha256"], snap_a_sha)
        self.assertTrue((moved_b / web_rep["original_report_path"]).is_file())
        # Tampering with reports/<orig_sha>.json causes read_bundle to fail!
        orig_raw_path = moved_b / web_rep["original_report_path"]
        orig_raw_bytes = orig_raw_path.read_bytes()
        orig_raw_path.write_bytes(orig_raw_bytes + b" ")
        with self.assertRaisesRegex(ValueError, "original_report_sha256"):
            O.read_bundle(moved_b)
        orig_raw_path.write_bytes(orig_raw_bytes)

        # C: revert api back to 1.0.0; PR lane uses --cache-read-only and hits A's cache entry with ZERO invocations!
        self.commit(files_a)
        buf = io.StringIO()
        with redirect_stdout(buf):
            self.assertEqual(H.main(["--dircue", str(self.binary), "--base", str(moved_b), "--tool", f"syft={launcher}", "--cache-dir", str(cache_dir), "--cache-read-only", "--freshness-bucket", "2026-W52", "--out", str(self.dir / "bundle-c"), str(self.repo)]), 0)
        self.assertEqual(int(counter.read_text()), 3)  # ZERO new generator calls!
        self.assertEqual(json.loads(buf.getvalue())["decisions"], {"cache_hit_unit": 1, "carry_forward_unit": 1})

        # An expired baseline generates everything again, even when the cache has an entry.
        buf = io.StringIO()
        with redirect_stdout(buf):
            self.assertEqual(H.main(["--dircue", str(self.binary), "--base", str(moved_b), "--baseline-expired", "--tool", f"syft={launcher}", "--cache-dir", str(cache_dir), "--cache-read-only", "--freshness-bucket", "2026-W52", "--out", str(self.dir / "bundle-expired"), str(self.repo)]), 0)
        self.assertEqual(json.loads(buf.getvalue())["decisions"], {"regenerate_unit": 2})
        self.assertEqual(int(counter.read_text()), 5)

        # Claude 2.7: Upgrading syft version in descriptor invalidates carry-forward so output matches fresh run!
        upgraded_desc = self.dir / "upgraded-tiers.json"
        desc_data = json.loads(ALL_TIERS.read_text(encoding="utf-8"))
        for d in desc_data["descriptors"]:
            if d["tool"] == "syft":
                d["tool_version"] = "1.60.0"
        upgraded_desc.write_text(json.dumps(desc_data), encoding="utf-8")
        buf_up = io.StringIO()
        with redirect_stdout(buf_up):
            self.assertEqual(H.main(["--dircue", str(self.binary), "--descriptor", str(upgraded_desc), "--base", str(self.dir / "bundle-a"), "--tool", f"syft={launcher}", "--out", str(self.dir / "bundle-up"), str(self.repo)]), 0)
        self.assertEqual(json.loads(buf_up.getvalue())["decisions"], {"regenerate_unit": 2})

        # Claude 2.10: A CycloneDX 1.7 baseline updated under --spec-version 1.6 must NOT crash with a traceback.
        snap_17 = self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0")])}, "snap-17")
        doc_17 = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}, specVersion="1.7")
        res_17_to_16 = self.update(snap_17, snap_17, [self.attach(doc_17, snap_17, "maven:api/pom.xml", name="b17")], out="downgrade-safe", spec_version="1.6")
        self.assertDecision(res_17_to_16, "maven:api/pom.xml", "disclose_unresolved", "baseline_spec_newer_than_target_spec")
        self.assertEqual(validate_official_cyclonedx(res_17_to_16["harmonized_sbom"]), [])

    def test_go_source_edit_invalidates_source_reading_baseline_claude_28(self) -> None:
        # Claude 2.8: cyclonedx-gomod reads .go imports, which dircue's go.mod/go.sum fingerprint does not hash.
        demo = HERE.parent / "sbom-pipeline" / "fixtures" / "polyglot-demo"
        files_a = {f"cmd/orders/{f}": (demo / "cmd/orders" / f).read_bytes() for f in ("go.mod", "go.sum", "main.go")}
        files_b = {**files_a, "cmd/orders/main.go": b"package main\nfunc main() {}\n"}
        self.commit(files_a)
        go_bom = json.loads((HERE.parent / "sbom-pipeline/pinned-outputs/cyclonedx-gomod-1.12.0-orders.cdx.json").read_text(encoding="utf-8"))
        self.pipeline(lambda tool, *_: result(tool, go_bom, scope="all", has_resolved_graph=True, tool_digest="b" * 64), build_runner(), out="go-base")
        base_snap, baselines = H.baselines_from_bundle(self.dir / "go-base")
        head_snap = self.snapshot(files_b, "go-head")
        # dircue sees go:cmd/orders/go.mod unchanged, yet unit_git_tree changed -> harmonizer detects unit_source_tree_changed!
        res = self.update(base_snap, head_snap, baselines, out="go-after-edit", repo_root=self.repo)
        self.assertDecision(res, "go:cmd/orders/go.mod", "disclose_unresolved", "unit_source_tree_changed")

    def test_cross_slice_provides_loss_is_disclosed_h10(self) -> None:
        api, web, new = "maven:api/pom.xml", "maven:web/pom.xml", "maven:new/pom.xml"
        files = {f"{n}/pom.xml": pom(n, [("lib", "1.0.0")]) for n in ("api", "web")}
        base = self.snapshot(files, "base")
        head = self.snapshot({**files, "new/pom.xml": pom("new", [])}, "head")
        doc, roots = shared_report(*((f"maven:{n}/pom.xml", resolved_bom(f"{n}:1.0.0", {f"{n}:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})) for n in ("api", "web")))
        next(d for d in doc["dependencies"] if d["ref"] == roots[api])["provides"] = [roots[web]]
        res = self.update(base, head, [self.attach(doc, base, api, web, root_refs=roots)], {new: resolved_bom("new:1.0.0", {"new:1.0.0": []})}, out="provides-loss")
        self.assertIn("cross_slice_provides_dropped", res["slices"][api + ";scope=runtime"]["gaps"])
        self.assertEqual(coverage(res["harmonized_sbom"]), "incomplete")

    def test_end_to_end_polyglot_reactor_jar_multiframework_independent_oracle(self) -> None:
        # Astra final scenario: profiled Maven reactor + nested loose JAR + two-framework .NET across A -> B -> C,
        # verified with independent graph-edge oracle AND official CycloneDX schema validation.
        parent = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>reactor</artifactId><version>1.0.0</version><packaging>pom</packaging><profiles><profile><id>prod</id></profile></profiles><modules><module>svc-a</module><module>svc-b</module></modules></project>\n'
        mod = lambda n: f'<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><parent><groupId>org.example</groupId><artifactId>reactor</artifactId><version>1.0.0</version></parent><artifactId>{n}</artifactId><dependencies><dependency><groupId>org.example</groupId><artifactId>core</artifactId><version>1.0.0</version></dependency></dependencies></project>\n'
        files_a = {
            "reactor/pom.xml": parent, "reactor/svc-a/pom.xml": mod("svc-a"), "reactor/svc-b/pom.xml": mod("svc-b"),
            "web/package.json": package_json("web", {"chalk": "5.3.0"}), "web/package-lock.json": package_lock("web", {"chalk": "5.3.0"}),
            "dotnet/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0"),
            "vendor/ext.jar": self.jar("ext", "1.0.0"),
        }
        files_b = {
            **{k: v for k, v in files_a.items() if k not in ("web/package.json", "web/package-lock.json", "vendor/ext.jar")},
            "dotnet/App.csproj": csproj({"LibA": "[2.0.0]"}, "net8.0;net9.0"),
        }
        files_c = {**files_b, "dotnet/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0")}

        ctx_a = self.dir / "ctx-a.json"
        ctx_b = self.dir / "ctx-b.json"
        ctx_a.write_text(json.dumps([
            {"kind": "member", "id": "reactor/svc-a/pom.xml", "scope": "runtime", "sha256": "1" * 64},
            {"kind": "member", "id": "reactor/svc-b/pom.xml", "scope": "runtime", "sha256": "1" * 64},
        ]), encoding="utf-8")
        ctx_b.write_text(json.dumps([
            {"kind": "member", "id": "reactor/svc-a/pom.xml", "scope": "runtime", "sha256": "1" * 64},
            {"kind": "member", "id": "reactor/svc-b/pom.xml", "scope": "runtime", "sha256": "9" * 64},
        ]), encoding="utf-8")

        snap_a = self.snapshot(files_a, "snap-a", context_file=ctx_a)
        snap_b = self.snapshot(files_b, "snap-b", context_file=ctx_b)
        snap_c = self.snapshot(files_c, "snap-c", context_file=ctx_b)

        dn_unit = "nuget:dotnet/App.csproj"
        rx_unit = "maven:reactor/pom.xml"
        web_unit = "npm:web/package.json"
        dn_doc = lambda v, fw: resolved_bom("App:1.0.0", {"App:1.0.0": [f"LibA:{v}"], f"LibA:{v}": [f"Shim:{fw}"], f"Shim:{fw}": []}, NUGET)
        rx_doc = resolved_bom("reactor:1.0.0", {"reactor:1.0.0": ["core:1.0.0"], "core:1.0.0": []})
        web_doc = resolved_bom("web:1.0.0", {"web:1.0.0": ["chalk:5.3.0"], "chalk:5.3.0": []}, NPM)
        jar_id = next(e["id"] for e in json.loads(snap_a.read_bytes())["targets"]["entries"] if e["path"] == "vendor/ext.jar")
        jar_doc = syft_bom("ext.jar", [("pkg:maven/org.example/ext@1.0.0", "/ext.jar")])

        tool_sha = "c" * 64
        cache_dir = self.dir / "e2e-cache"
        base_items = [
            self.attach(rx_doc, snap_a, rx_unit, name="rx", member_contexts=(("reactor/svc-a/pom.xml", "1" * 64), ("reactor/svc-b/pom.xml", "1" * 64))),
            self.attach(web_doc, snap_a, web_unit, name="web"),
            self.attach(dn_doc("1.0.0", "8"), snap_a, dn_unit, name="dn8", scope="all", framework="net8.0"),
            self.attach(dn_doc("1.0.0", "9"), snap_a, dn_unit, name="dn9", scope="all", framework="net9.0"),
            self.attach(jar_doc, snap_a, name="jar", target_ids=[jar_id], scope="all", scan_root="vendor", coverage="unknown"),
        ]
        # Prime cache with A's dotnet slices so C's revert can hit cache!
        cache = S.FingerprintCache(cache_dir)
        snap_a_doc = json.loads(snap_a.read_bytes())
        snap_a_sha = S.sha256_bytes(snap_a.read_bytes())
        for fw, n in (("net8.0", "8"), ("net9.0", "9")):
            subj = O.subject_for_unit(snap_a_doc, S.snapshot_units(snap_a_doc)[dn_unit], "all", fw)
            raw_dn = cdx_bytes(dn_doc("1.0.0", n))
            slc = S.make_slice(subj, dn_doc("1.0.0", n), result("t", dn_doc("1.0.0", n), scope="all", framework=fw, has_resolved_graph=True, tool_digest=tool_sha), report_sha256=S.sha256_bytes(raw_dn))
            slc.provenance["origin_snapshot_sha256"] = snap_a_sha
            slc.provenance["exit_code"] = 0
            slc.provenance["materialization_mode"] = "raw-git-tree-blobs-v1"
            ck = S.unit_cache_key(snap_a_doc, S.snapshot_units(snap_a_doc)[dn_unit], tool="t", tool_digest=tool_sha, scope="all", framework=fw, freshness_bucket="2026-W52")
            if ck:
                self.assertTrue(cache.store(ck, slc, tool_digest=tool_sha, freshness_bucket="2026-W52", raw_report_bytes=raw_dn))

        fresh_b = {
            rx_unit: result("t", rx_doc, has_resolved_graph=True, tool_digest=tool_sha),
            dn_unit: lambda d: result("t", dn_doc("2.0.0", d["framework"][3]), scope="all", framework=d["framework"], has_resolved_graph=True, tool_digest=tool_sha),
        }
        res_b = self.update(snap_a, snap_b, base_items, fresh_b, out="e2e-b", cache_dir=cache_dir, cache_tool="t", cache_tool_digest=tool_sha, freshness_bucket="2026-W52")
        self.assertDecision(res_b, web_unit, "retire_removed_unit")
        self.assertDecision(res_b, "vendor/ext.jar", "remove_standalone_target")
        self.assertDecision(res_b, rx_unit, "regenerate_unit", "context_differs_or_unproven")
        self.assertDecision(res_b, dn_unit, "regenerate_unit", "unit_changed")
        # Independent graph oracle checks exact vertices & edges per root at B AND official CycloneDX schema passes!
        self.assertEqual(validate_official_cyclonedx(res_b["harmonized_sbom"]), [])
        self.assertEqual(reachable_purl_vertices(res_b["harmonized_sbom"], f"{dn_unit};scope=all;framework=net8.0"), purls("App:1.0.0", "LibA:2.0.0", "Shim:8", form=NUGET))
        self.assertEqual(reachable_purl_vertices(res_b["harmonized_sbom"], f"{dn_unit};scope=all;framework=net9.0"), purls("App:1.0.0", "LibA:2.0.0", "Shim:9", form=NUGET))
        self.assertNotIn("pkg:maven/org.example/ext@1.0.0", component_purls(res_b["harmonized_sbom"]))
        # Profiled reactor has unevaluated maven_profile condition -> never falsely stamped complete!
        self.assertNotEqual(coverage(res_b["harmonized_sbom"]), "complete")

        # Relocate bundle B, revert dotnet to 1.0.0 at C -> reactor carries forward AND dotnet hits A's cache with ZERO calls!
        moved_b = (self.dir / "e2e-b").rename(self.dir / "e2e-b-relocated")
        b_snap, b_items = H.baselines_from_bundle(moved_b)
        res_c = self.update(b_snap, snap_c, b_items, {}, out="e2e-c", cache_dir=cache_dir, cache_read_only=True, cache_tool="t", cache_tool_digest=tool_sha, freshness_bucket="2026-W52")
        self.assertEqual(self.calls, [])
        self.assertDecision(res_c, rx_unit, "carry_forward_unit")
        self.assertDecision(res_c, dn_unit, "cache_hit_unit", "complete_fingerprint_cache_hit")
        self.assertEqual(validate_official_cyclonedx(res_c["harmonized_sbom"]), [])
        self.assertEqual(reachable_purl_vertices(res_c["harmonized_sbom"], f"{dn_unit};scope=all;framework=net8.0"), purls("App:1.0.0", "LibA:1.0.0", "Shim:8", form=NUGET))
        self.assertEqual(reachable_purl_vertices(res_c["harmonized_sbom"], f"{dn_unit};scope=all;framework=net9.0"), purls("App:1.0.0", "LibA:1.0.0", "Shim:9", form=NUGET))

    # Round 3 adversarial regressions (Astra #1, #2, #4, #5, #6, #7, #11, #13 & Gate)

    def test_saved_baseline_wrong_root_identity_rejected_astra_1(self) -> None:
        unit = "maven:api/pom.xml"
        base = self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0")])}, "base")
        good = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        wrong_name = resolved_bom("different:1.0.0", {"different:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        wrong_ver = resolved_bom("api:2.0.0", {"api:2.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        wrong_grp = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []}, purl="pkg:maven/org.other/{}@{}?type=jar")
        wrong_grp["components"][0]["purl"] = "pkg:maven/org.example/lib@1.0.0?type=jar"
        for label, bad_doc in (("wrong-name", wrong_name), ("wrong-version", wrong_ver), ("wrong-group", wrong_grp)):
            with self.subTest(label):
                item = self.attach(bad_doc, base, unit, name=f"bad-{label}")
                res = self.update(base, base, [item], {unit: good}, out=f"out-{label}")
                self.assertFalse(res["verbatim_reuse"])
                self.assertDecision(res, unit, "regenerate_unit", "wrong_root_identity")
                self.assertEqual(self.calls, [unit])

    def test_failed_framework_persists_and_recovers_plus_add_remove_rename_astra_2(self) -> None:
        unit = "nuget:app/App.csproj"
        snap_a = self.snapshot({"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0")}, "snap-a")
        snap_b = self.snapshot({"app/App.csproj": csproj({"LibA": "[2.0.0]"}, "net8.0;net9.0")}, "snap-b")
        snap_c = self.snapshot({"app/App.csproj": csproj({"LibA": "[2.0.0]"}, "net8.0;net9.0"), "README.md": "docs"}, "snap-c")
        snap_rename = self.snapshot({"app/App.csproj": csproj({"LibA": "[2.0.0]"}, "net8.0;net10.0")}, "snap-rename")
        snap_shrink = self.snapshot({"app/App.csproj": csproj({"LibA": "[2.0.0]"}, "net8.0")}, "snap-shrink")

        def dn(ver: str, fw: str) -> dict:
            tag = fw.replace("net", "").replace(".0", "")
            return resolved_bom("App:1.0.0", {"App:1.0.0": [f"LibA:{ver}"], f"LibA:{ver}": [f"Shim:{tag}"], f"Shim:{tag}": []}, NUGET)

        # A: save both net8.0 and net9.0 into bundle-a.
        items_a = [self.attach(dn("1.0.0", fw), snap_a, unit, name=fw, scope="all", framework=fw) for fw in ("net8.0", "net9.0")]
        # B: LibA changes 1.0 -> 2.0; net8.0 succeeds, net9.0 is unavailable -> B is incomplete!
        res_b = self.update(
            snap_a, snap_b, items_a,
            {unit: lambda d: result("t", dn("2.0.0", d["framework"]), scope="all", framework=d["framework"], has_resolved_graph=True) if d["framework"] == "net8.0" else None},
            out="bundle-b",
        )
        self.assertEqual(coverage(res_b["harmonized_sbom"]), "incomplete")
        self.assertIn(f"unresolved:{unit};framework=net9.0", res_b["gaps"])

        # C1: Load B via baselines_from_bundle, change ONLY README, keep net9.0 unavailable -> MUST stay incomplete!
        b_snap, b_items = H.baselines_from_bundle(self.dir / "bundle-b")
        res_c_still_fail = self.update(b_snap, snap_c, b_items, {unit: None}, out="bundle-c-fail")
        self.assertEqual(coverage(res_c_still_fail["harmonized_sbom"]), "incomplete")
        self.assertIn(f"unresolved:{unit};framework=net9.0", res_c_still_fail["gaps"])

        # C2: Restore generator at C -> net8.0 carries forward, net9.0 is retried and succeeds -> BOTH present and complete!
        asked_fws: list[str] = []

        def gen_c(d: dict) -> O.GeneratorResult:
            asked_fws.append(d["framework"])
            return result("t", dn("2.0.0", d["framework"]), scope="all", framework=d["framework"], has_resolved_graph=True)

        res_c_ok = self.update(b_snap, snap_c, b_items, {unit: gen_c}, out="bundle-c-ok")
        self.assertEqual(asked_fws, ["net9.0"])
        self.assertEqual(res_c_ok["gaps"], [])
        self.assertEqual(set(res_c_ok["slices"]), {f"{unit};scope=all;framework=net8.0", f"{unit};scope=all;framework=net9.0"})

        # Rename: net8.0;net9.0 -> net8.0;net10.0 requests net8.0 and net10.0 (NOT net9.0!).
        c_snap, c_items = H.baselines_from_bundle(self.dir / "bundle-c-ok")
        rename_fws: list[str] = []
        res_ren = self.update(
            c_snap, snap_rename, c_items,
            {unit: lambda d: (rename_fws.append(d["framework"]), result("t", dn("2.0.0", d["framework"]), scope="all", framework=d["framework"], has_resolved_graph=True))[1]},
            out="bundle-rename",
        )
        self.assertEqual(rename_fws, ["net10.0", "net8.0"])
        self.assertEqual(set(res_ren["slices"]), {f"{unit};scope=all;framework=net8.0", f"{unit};scope=all;framework=net10.0"})

        # Shrink: net8.0;net9.0 -> net8.0 retires net9.0 cleanly!
        shrink_fws: list[str] = []
        res_sh = self.update(
            c_snap, snap_shrink, c_items,
            {unit: lambda d: (shrink_fws.append(d["framework"]), result("t", dn("2.0.0", d["framework"]), scope="all", framework=d["framework"], has_resolved_graph=True))[1]},
            out="bundle-shrink",
        )
        self.assertEqual(shrink_fws, ["net8.0"])
        self.assertEqual(set(res_sh["slices"]), {f"{unit};scope=all;framework=net8.0"})

        # Non-framework project with caller-configured multi-runtime (linux-x64 + arm64): failed arm64 persists across bundles!
        m_unit = "maven:svc/pom.xml"
        m_a = self.snapshot({"svc/pom.xml": pom("svc", [("lib", "1.0.0")])}, "m-a")
        m_b = self.snapshot({"svc/pom.xml": pom("svc", [("lib", "2.0.0")])}, "m-b")
        m_c = self.snapshot({"svc/pom.xml": pom("svc", [("lib", "2.0.0")]), "README.md": "x"}, "m-c")
        m_doc = lambda v: resolved_bom("svc:1.0.0", {"svc:1.0.0": [f"lib:{v}"], f"lib:{v}": []})
        m_items = [self.attach(m_doc("1.0.0"), m_a, m_unit, name=f"m-{rt}", scope="runtime", runtime=rt) for rt in ("linux-x64", "arm64")]
        res_mb = self.update(
            m_a, m_b, m_items,
            {m_unit: lambda d: result("t", m_doc("2.0.0"), scope="runtime", runtime=d["runtime"], has_resolved_graph=True) if d["runtime"] == "linux-x64" else None},
            out="m-bundle-b",
        )
        self.assertEqual(coverage(res_mb["harmonized_sbom"]), "incomplete")
        mb_snap, mb_items = H.baselines_from_bundle(self.dir / "m-bundle-b")
        asked_rts: list[str] = []
        res_mc = self.update(
            mb_snap, m_c, mb_items,
            {m_unit: lambda d: (asked_rts.append(d["runtime"]), result("t", m_doc("2.0.0"), scope="runtime", runtime=d["runtime"], has_resolved_graph=True))[1]},
            out="m-bundle-c",
        )
        self.assertEqual(asked_rts, ["arm64"])
        self.assertEqual(coverage(res_mc["harmonized_sbom"]), "complete")

    def test_unverified_nested_jar_and_missing_repo_root_fail_closed_astra_4(self) -> None:
        # Nested JAR exceeding --target-file-bytes has unverified:prefix in both base & head -> directory scan MUST NOT carry!
        unit = "maven:api/pom.xml"
        lim = {"extra_args": ["--target-file-bytes", "4096"]}
        base = self.snapshot({"api/pom.xml": pom("api", [("core", "1.0.0")]), "api/vendor/x.jar": self.jar("v1", "1.0.0", b"Z" * 8192 + b"1")}, "unv-base", **lim)
        head = self.snapshot({"api/pom.xml": pom("api", [("core", "1.0.0")]), "api/vendor/x.jar": self.jar("v1", "2.0.0", b"Z" * 8192 + b"2")}, "unv-head", **lim)
        old_api = syft_bom("/scan", [("pkg:maven/org.example/core@1.0.0", "/pom.xml"), ("pkg:maven/org.example/v1@1.0.0", "/vendor/x.jar")])
        new_api = syft_bom("/scan", [("pkg:maven/org.example/core@1.0.0", "/pom.xml")])
        jar_id = next(e["id"] for e in json.loads(base.read_bytes())["targets"]["entries"] if e["path"] == "api/vendor/x.jar")
        old_jar = syft_bom("x.jar", [("pkg:maven/org.example/v1@1.0.0", "/x.jar")])
        new_jar = syft_bom("x.jar", [("pkg:maven/org.example/v1@2.0.0", "/x.jar")])
        items = [
            self.attach(old_api, base, unit, name="api", tool="syft", scan_root="api", coverage="unknown"),
            self.attach(old_jar, base, name="jar", target_ids=[jar_id], scope="all", tool="syft", scan_root="api/vendor", coverage="unknown"),
        ]
        res = self.update(base, head, items, {unit: result("syft", new_api, scan_root="api"), "api/vendor/x.jar": result("syft", new_jar, scope="all", scan_root="api/vendor")}, out="unv-out")
        self.assertDecision(res, unit, "regenerate_unit", "nested_standalone_target_unverified")
        self.assertNotIn("pkg:maven/org.example/v1@1.0.0", component_purls(res["harmonized_sbom"]))
        self.assertIn("pkg:maven/org.example/v1@2.0.0", component_purls(res["harmonized_sbom"]))

        # Source-reading tool (cyclonedx-gomod) updated with repo_root=None MUST fail closed (source_tree_unverified)!
        demo = HERE.parent / "sbom-pipeline" / "fixtures" / "polyglot-demo"
        go_files = {f"cmd/orders/{f}": (demo / "cmd/orders" / f).read_bytes() for f in ("go.mod", "go.sum", "main.go")}
        self.commit(go_files)
        go_bom = json.loads((HERE.parent / "sbom-pipeline/pinned-outputs/cyclonedx-gomod-1.12.0-orders.cdx.json").read_text(encoding="utf-8"))
        self.pipeline(lambda tool, *_: result(tool, go_bom, scope="all", has_resolved_graph=True, tool_digest="b" * 64), build_runner(), out="go-base-norepo")
        g_base, g_items = H.baselines_from_bundle(self.dir / "go-base-norepo")
        g_head = self.snapshot({**go_files, "cmd/orders/main.go": b"package main\nfunc main() {}\n"}, "go-head-norepo")
        res_nr = self.update(g_base, g_head, g_items, out="go-no-repo-root", repo_root=None)
        self.assertDecision(res_nr, "go:cmd/orders/go.mod", "disclose_unresolved", "source_tree_unverified")

    def test_external_baseline_plus_cache_hit_disables_verbatim_astra_5(self) -> None:
        api, web = "maven:api/pom.xml", "maven:web/pom.xml"
        files_a = {"api/pom.xml": pom("api", [("lib", "1.0.0")])}
        files_b = {**files_a, "web/pom.xml": pom("web", [("core", "1.0.0")])}
        snap_a = self.snapshot(files_a, "va")
        snap_b = self.snapshot(files_b, "vb")
        api_doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        web_doc = resolved_bom("web:1.0.0", {"web:1.0.0": ["core:1.0.0"], "core:1.0.0": []})
        tool_sha = "e" * 64
        cache_dir = self.dir / "v-cache"
        # Warm cache for web via orchestrate.run_pipeline.
        self.commit(files_b)
        self.pipeline(
            lambda tool, subj, path, *_: result(tool, api_doc if path == "api" else web_doc, has_resolved_graph=True, tool_digest=tool_sha),
            out="warm-v", cache_dir=cache_dir,
        )
        # External baseline covers ONLY api; head adds web which hits cache -> verbatim MUST be False and reconciliation valid!
        ext_api = self.attach(api_doc, snap_a, api, name="ext-api")
        res = self.update(snap_a, snap_b, [ext_api], {}, out="ext-plus-cache", cache_dir=cache_dir, cache_read_only=True, cache_tool="cyclonedx-maven-plugin", cache_tool_digest=tool_sha)
        self.assertFalse(res["verbatim_reuse"])
        self.assertEqual(self.calls, [])
        self.assertEqual(coverage(res["harmonized_sbom"]), "complete")
        self.assertEqual(res["post_merge_reconciliation"]["summary"]["unique_matches"], 2)
        O.read_bundle(self.dir / "ext-plus-cache")

    def test_full_and_incremental_cli_choose_identical_generator_with_shared_cache_astra_6(self) -> None:
        files_a = {"api/pom.xml": pom("api", [("lib", "1.0.0")])}
        files_b = {"api/pom.xml": pom("api", [("lib", "2.0.0")])}
        syft_script = self.dir / "p6_syft.py"
        syft_script.write_text(
            "import json, pathlib, sys\n"
            "args = sys.argv[1:]\n"
            "target = next(a for a in args if a.startswith('dir:'))[4:]\n"
            "out = pathlib.Path(next(a for a in args if 'cyclonedx-json@1.6=' in a).split('=', 1)[1])\n"
            "ver = '2.0.0' if '2.0.0' in (pathlib.Path(target) / 'pom.xml').read_text() else '1.0.0'\n"
            "doc = {'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'metadata':{'component':{'type':'file','bom-ref':'r','name':target}},'components':[{'type':'library','bom-ref':'c','name':'lib','version':ver,'purl':f'pkg:maven/org.example/lib@{ver}','properties':[{'name':'syft:location:0:path','value':'/api/pom.xml'}]}]}\n"
            "out.write_text(json.dumps(doc), encoding='utf-8')\n",
            encoding="utf-8",
        )
        mvn_script = self.dir / "p6_mvn.py"
        mvn_script.write_text(
            "import json, pathlib, sys\n"
            "args = sys.argv[1:]\n"
            "f_flag = '--file' if '--file' in args else '-f'\n"
            "pom_p = pathlib.Path(args[args.index(f_flag) + 1])\n"
            "out_dir = pathlib.Path(next(a for a in args if a.startswith('-DoutputDirectory=')).split('=', 1)[1])\n"
            "out_dir.mkdir(parents=True, exist_ok=True)\n"
            "ver = '2.0.0' if '2.0.0' in pom_p.read_text() else '1.0.0'\n"
            "root_ref = 'pkg:maven/org.example/api@1.0.0?type=jar'\n"
            "lib_ref = f'pkg:maven/org.example/lib@{ver}?type=jar'\n"
            "doc = {'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'metadata':{'component':{'type':'application','bom-ref':root_ref,'name':'api','version':'1.0.0','purl':root_ref}},'components':[{'type':'library','bom-ref':lib_ref,'name':'lib','version':ver,'purl':lib_ref}],'dependencies':[{'ref':root_ref,'dependsOn':[lib_ref]},{'ref':lib_ref,'dependsOn':[]}]}\n"
            "(out_dir / 'bom.json').write_text(json.dumps(doc), encoding='utf-8')\n",
            encoding="utf-8",
        )
        syft_bin = write_launcher(self.dir, "syft", sys.executable, syft_script)
        mvn_bin = write_launcher(self.dir, "mvn", sys.executable, mvn_script)
        cache_dir = self.dir / "shared-cache"

        # 1. Warm A in cache with Syft only.
        self.commit(files_a)
        with redirect_stdout(io.StringIO()):
            self.assertEqual(O.main(["--dircue", str(self.binary), "--tool", f"syft={syft_bin}", "--cache-dir", str(cache_dir), "--out", str(self.dir / "warm-a"), str(self.repo)]), 0)
        # 2. Build bundle B at lib:2.0.0 with Syft.
        self.commit(files_b)
        with redirect_stdout(io.StringIO()):
            self.assertEqual(O.main(["--dircue", str(self.binary), "--tool", f"syft={syft_bin}", "--out", str(self.dir / "bundle-b"), str(self.repo)]), 0)
        # 3. Revert to A. Run BOTH full and incremental with Maven + Syft + read-only cache!
        self.commit(files_a)
        common = ["--dircue", str(self.binary), "--tool", f"cyclonedx-maven-plugin={mvn_bin}", "--tool", f"syft={syft_bin}", "--sdk", "java", "--allow-build-execution", "--cache-dir", str(cache_dir), "--cache-read-only"]
        with redirect_stdout(io.StringIO()):
            self.assertEqual(O.main([*common, "--out", str(self.dir / "full-reverted"), str(self.repo)]), 0)
            self.assertEqual(H.main([*common, "--base", str(self.dir / "bundle-b"), "--out", str(self.dir / "inc-reverted"), str(self.repo)]), 0)
        full_doc = json.loads((self.dir / "full-reverted" / "merged.cdx.json").read_text(encoding="utf-8"))
        inc_doc = json.loads((self.dir / "inc-reverted" / "harmonized.cdx.json").read_text(encoding="utf-8"))
        self.assertEqual(coverage(full_doc), "complete")
        self.assertEqual(coverage(inc_doc), "complete")
        self.assertEqual(full_doc, inc_doc)

    def test_moving_specs_target_upgrades_and_bucket_transitions_astra_7(self) -> None:
        tool_sha = "f" * 64
        # Moving unlocked specs across npm, Python, Cargo must NEVER produce cache keys!
        for label, bad_files, uid in (
            ("npm-1x", {"web/package.json": package_json("web", {"a": "1.x"})}, "npm:web/package.json"),
            ("npm-12", {"web/package.json": package_json("web", {"b": "1.2"})}, "npm:web/package.json"),
            ("npm-tag", {"web/package.json": package_json("web", {"c": "beta"})}, "npm:web/package.json"),
            ("py-req", {"py/requirements.txt": "requests>=2.0\n"}, "python:py/requirements.txt"),
            ("py-toml", {"py/pyproject.toml": '[project]\nname = "app"\nversion = "1.0.0"\ndependencies = ["requests>=2.0"]\n'}, "python:py/pyproject.toml"),
            ("cargo-bare", {"rs/Cargo.toml": '[package]\nname = "rs"\nversion = "0.1.0"\n\n[dependencies]\nfoo = "1.2.3"\n'}, "cargo:rs/Cargo.toml"),
        ):
            with self.subTest(moving=label):
                s = json.loads(self.snapshot(bad_files, f"mv-{label}").read_bytes())
                unit = S.snapshot_units(s)[uid]
                self.assertTrue(S.has_moving_version(unit, s))
                self.assertIsNone(S.unit_cache_key(s, unit, tool="t", tool_digest=tool_sha))

        # Control: unlocked exact npm 1.2.3 and locked npm ^5.3.0 with a matching lockfile are eligible;
        # a mismatched lockfile (5.3.0 vs ^5.3.0 in root declaration table) is refused!
        s_exact = json.loads(self.snapshot({"web/package.json": package_json("web", {"chalk": "5.3.0"})}, "ok-exact").read_bytes())
        self.assertIsNotNone(S.unit_cache_key(s_exact, S.snapshot_units(s_exact)["npm:web/package.json"], tool="t", tool_digest=tool_sha))
        matching_lock = json.dumps({
            "name": "web", "version": "1.0.0", "lockfileVersion": 3,
            "packages": {"": {"name": "web", "version": "1.0.0", "dependencies": {"chalk": "^5.3.0"}}, "node_modules/chalk": {"version": "5.3.0"}},
        }) + "\n"
        s_locked = json.loads(self.snapshot({"web/package.json": package_json("web", {"chalk": "^5.3.0"}), "web/package-lock.json": matching_lock}, "ok-locked").read_bytes())
        self.assertIsNotNone(S.unit_cache_key(s_locked, S.snapshot_units(s_locked)["npm:web/package.json"], tool="t", tool_digest=tool_sha, repo_root=self.repo))
        s_stale = json.loads(self.snapshot({"web/package.json": package_json("web", {"chalk": "^5.3.0"}), "web/package-lock.json": package_lock("web", {"chalk": "5.3.0"})}, "stale-lock").read_bytes())
        self.assertIsNone(S.unit_cache_key(s_stale, S.snapshot_units(s_stale)["npm:web/package.json"], tool="t", tool_digest=tool_sha, repo_root=self.repo))

        # Standalone JAR scanner upgrade (syft 1.0.0 -> 2.0.0) triggers rescan (NOT verbatim carry!).
        jar_snap = self.snapshot({"vendor/plugin.jar": self.jar("plugin", "1.0.0")}, "jar-up")
        jar_id = next(e["id"] for e in json.loads(jar_snap.read_bytes())["targets"]["entries"] if e["path"] == "vendor/plugin.jar")
        jar_doc = syft_bom("plugin.jar", [("pkg:maven/org.example/plugin@1.0.0", "/plugin.jar")])
        jar_item = self.attach(jar_doc, jar_snap, name="jar1", target_ids=[jar_id], scope="all", tool="syft", tool_version="1.0.0", scan_root="vendor", coverage="unknown")
        res_jup = self.update(
            jar_snap, jar_snap, [jar_item],
            {"vendor/plugin.jar": result("syft", jar_doc, scope="all", scan_root="vendor")},
            out="jar-upgraded",
            expected_tool_identities=lambda meta, piece: ("syft", "2.0.0", "2" * 64, (), ""),
        )
        self.assertFalse(res_jup["verbatim_reuse"])
        self.assertDecision(res_jup, "vendor/plugin.jar", "scan_standalone_target", "generator_upgraded_or_changed")

        # Exact freshness bucket transitions: "" -> "2026-W52" AND "2026-W52" -> "" BOTH invalidate carry-forward!
        unit = "maven:api/pom.xml"
        s_api = self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0")])}, "bkt-api")
        doc_api = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        for label, old_bkt, new_bkt in (("adopt-bucket", "", "2026-W52"), ("drop-bucket", "2026-W52", ""), ("rotate-bucket", "2026-W52", "2027-W01")):
            with self.subTest(bucket=label):
                item = self.attach(doc_api, s_api, unit, name=f"b-{label}", generation_record={"freshness_bucket": old_bkt})
                res_bkt = self.update(s_api, s_api, [item], {unit: doc_api}, out=f"out-{label}", freshness_bucket=new_bkt)
                self.assertDecision(res_bkt, unit, "regenerate_unit", "freshness_bucket_changed")

    def test_malformed_json_cache_metadata_is_clean_miss_astra_11(self) -> None:
        unit = "maven:api/pom.xml"
        cache_dir = self.dir / "bad-meta-cache"
        self.commit({"api/pom.xml": pom("api", [("lib", "1.0.0")])})
        doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        tool_sha = "a" * 64
        self.pipeline(lambda tool, *_: result(tool, doc, has_resolved_graph=True, tool_digest=tool_sha), out="warm-m11", cache_dir=cache_dir)
        meta_path = next(cache_dir.glob("*.meta.json"))
        orig = json.loads(meta_path.read_text(encoding="utf-8"))
        for label, patch in (("int-member-contexts", {"member_contexts": [1]}), ("bad-argv-type", {"normalized_argv": "not-a-list"}), ("bad-sha", {"sha256": "not-64-hex"})):
            with self.subTest(label):
                meta_path.write_text(json.dumps({**orig, **patch}), encoding="utf-8")
                snap = self.dir / "warm-m11" / "snapshot.json"
                res = self.update(snap, snap, [], {unit: doc}, out=f"m11-{label}", cache_dir=cache_dir, cache_read_only=True, cache_tool="cyclonedx-maven-plugin", cache_tool_digest=tool_sha)
                self.assertDecision(res, unit, "regenerate_unit")

    def test_end_to_end_gate_directed_oracle_and_negative_edge_control_astra_13(self) -> None:
        # Full Gate scenario: genuine cache writer (no hand-preloading), nested prefix-only JAR inside unit,
        # second-member reactor context change, failed framework recovery across relocated bundle, checkout removal
        # replay, directed-edge oracle against fresh B & C runs, plus negative edge-mutation control.
        parent = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>reactor</artifactId><version>1.0.0</version><packaging>pom</packaging><modules><module>svc-a</module><module>svc-b</module></modules></project>\n'
        mod = lambda n: f'<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><parent><groupId>org.example</groupId><artifactId>reactor</artifactId><version>1.0.0</version></parent><artifactId>{n}</artifactId><dependencies><dependency><groupId>org.example</groupId><artifactId>core</artifactId><version>1.0.0</version></dependency></dependencies></project>\n'
        files_a = {
            "reactor/pom.xml": parent, "reactor/svc-a/pom.xml": mod("svc-a"), "reactor/svc-b/pom.xml": mod("svc-b"),
            "reactor/vendor/big.jar": self.jar("big", "1.0.0", b"B" * 8192 + b"1"),
            "dotnet/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0"),
            "web/package.json": package_json("web", {"chalk": "5.3.0"}), "web/package-lock.json": package_lock("web", {"chalk": "5.3.0"}),
        }
        files_b = {
            **{k: v for k, v in files_a.items() if not k.startswith("web/")},
            "reactor/vendor/big.jar": self.jar("big", "2.0.0", b"B" * 8192 + b"2"),
            "dotnet/App.csproj": csproj({"LibA": "[2.0.0]"}, "net8.0;net9.0"),
        }
        files_c = {**files_b, "dotnet/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0"), "web/package.json": files_a["web/package.json"], "web/package-lock.json": files_a["web/package-lock.json"]}
        ctx_a = self.dir / "g-ctx-a.json"
        ctx_b = self.dir / "g-ctx-b.json"
        ctx_a.write_text(json.dumps([{"kind": "member", "id": "reactor/svc-a/pom.xml", "scope": "runtime", "sha256": "1" * 64}, {"kind": "member", "id": "reactor/svc-b/pom.xml", "scope": "runtime", "sha256": "1" * 64}]), encoding="utf-8")
        ctx_b.write_text(json.dumps([{"kind": "member", "id": "reactor/svc-a/pom.xml", "scope": "runtime", "sha256": "1" * 64}, {"kind": "member", "id": "reactor/svc-b/pom.xml", "scope": "runtime", "sha256": "9" * 64}]), encoding="utf-8")
        lim = {"extra_args": ["--target-file-bytes", "4096"]}
        snap_a = self.snapshot(files_a, "g-a", context_file=ctx_a, **lim)
        snap_b = self.snapshot(files_b, "g-b", context_file=ctx_b, **lim)
        snap_c = self.snapshot(files_c, "g-c", context_file=ctx_b, **lim)

        rx_unit, dn_unit, web_unit = "maven:reactor/pom.xml", "nuget:dotnet/App.csproj", "npm:web/package.json"
        tool_sha = "7" * 64
        cache_dir = self.dir / "gate-cache"
        rx_doc = resolved_bom("reactor:1.0.0", {"reactor:1.0.0": ["core:1.0.0"], "core:1.0.0": []})
        dn_doc = lambda v, n: resolved_bom("App:1.0.0", {"App:1.0.0": [f"LibA:{v}"], f"LibA:{v}": [f"Shim:{n}"], f"Shim:{n}": []}, NUGET)
        web_doc = resolved_bom("web:1.0.0", {"web:1.0.0": ["chalk:5.3.0"], "chalk:5.3.0": []}, NPM)
        jar_doc = lambda v: syft_bom("big.jar", [(f"pkg:maven/org.example/big@{v}", "/big.jar")])

        # Build bundle A through harmonize's genuine writer (populates cache for dotnet + web naturally, ZERO hand-preloading!).
        gen_a = {
            rx_unit: result("cyclonedx-maven-plugin", rx_doc, has_resolved_graph=True, tool_digest=tool_sha),
            dn_unit: lambda d: result("t", dn_doc("1.0.0", d["framework"][3]), scope="all", framework=d["framework"], has_resolved_graph=True, tool_digest=tool_sha),
            web_unit: result("t", web_doc, has_resolved_graph=True, tool_digest=tool_sha),
            "reactor/vendor/big.jar": result("syft", jar_doc("1.0.0"), scope="all", scan_root="reactor/vendor", tool_digest=tool_sha),
        }
        res_a = self.update(snap_a, snap_a, [], gen_a, out="gate-a", cache_dir=cache_dir, cache_tool="t", cache_tool_digest=tool_sha, freshness_bucket="2026-W52")
        self.assertEqual(validate_official_cyclonedx(res_a["harmonized_sbom"]), [])

        # B: net9.0 unavailable, second reactor member context changed, nested big.jar tail changed, web removed.
        a_snap, a_items = H.baselines_from_bundle(self.dir / "gate-a")
        gen_b = {
            rx_unit: result("cyclonedx-maven-plugin", rx_doc, has_resolved_graph=True, tool_digest=tool_sha),
            dn_unit: lambda d: result("t", dn_doc("2.0.0", "8"), scope="all", framework="net8.0", has_resolved_graph=True, tool_digest=tool_sha) if d["framework"] == "net8.0" else None,
            "reactor/vendor/big.jar": result("syft", jar_doc("2.0.0"), scope="all", scan_root="reactor/vendor", tool_digest=tool_sha),
        }
        res_b = self.update(a_snap, snap_b, a_items, gen_b, out="gate-b", cache_dir=cache_dir, cache_tool="t", cache_tool_digest=tool_sha, freshness_bucket="2026-W52")
        self.assertDecision(res_b, web_unit, "retire_removed_unit")
        self.assertDecision(res_b, rx_unit, "regenerate_unit", "context_differs_or_unproven")
        self.assertDecision(res_b, "reactor/vendor/big.jar", "scan_standalone_target", "target_unverified")
        self.assertIn(f"unresolved:{dn_unit};framework=net9.0", res_b["gaps"])
        self.assertEqual(validate_official_cyclonedx(res_b["harmonized_sbom"]), [])

        # Relocate bundle B; C restores net9.0, adds back web (hits A's cache!), reverts dotnet to 1.0.0 (hits A's cache!).
        # Unverified prefix-only big.jar MUST be rescanned at C, while ALL THREE units incur ZERO invocations!
        moved_b = (self.dir / "gate-b").rename(self.dir / "gate-b-moved")
        b_snap, b_items = H.baselines_from_bundle(moved_b)
        res_c = self.update(
            b_snap, snap_c, b_items,
            {"reactor/vendor/big.jar": result("syft", jar_doc("2.0.0"), scope="all", scan_root="reactor/vendor", tool_digest=tool_sha)},
            out="gate-c", cache_dir=cache_dir, cache_read_only=True, cache_tool="t", cache_tool_digest=tool_sha, freshness_bucket="2026-W52",
        )
        self.assertEqual(self.calls, ["reactor/vendor/big.jar"])
        self.assertDecision(res_c, rx_unit, "carry_forward_unit")
        self.assertDecision(res_c, dn_unit, "cache_hit_unit", "complete_fingerprint_cache_hit")
        self.assertDecision(res_c, web_unit, "cache_hit_unit", "complete_fingerprint_cache_hit")
        self.assertDecision(res_c, "reactor/vendor/big.jar", "scan_standalone_target", "target_unverified")
        self.assertEqual(validate_official_cyclonedx(res_c["harmonized_sbom"]), [])

        # Verify every bundle and every raw original by digest, delete checkout, and replay audit_bundle!
        for bdir in (self.dir / "gate-a", moved_b, self.dir / "gate-c"):
            meta = O.read_bundle(bdir)
            for rep in meta["reports"]:
                self.assertTrue(rep["original_report_path"], rep)
                self.assertEqual(S.sha256_bytes((bdir / rep["original_report_path"]).read_bytes()), rep["original_report_sha256"])
        remove_tree(self.repo)
        audit_b = O.audit_bundle(self.binary, moved_b)
        self.assertGreater(len(audit_b["reports"][0]["comparisons"]), 0)
        self.assertEqual(audit_b["reports"][0]["source_status"], "matched_assertion")
        audit_c = O.audit_bundle(self.binary, self.dir / "gate-c")
        self.assertGreater(audit_c["summary"]["unique_matches"], 0)
        self.assertEqual(audit_c["reports"][0]["source_status"], "matched_assertion")

        # Independent verification at B and C:
        #   1) Fixed expected scoped vertices AND directed edges (independent of harmonizer code!)
        #   2) Direct archive subject check (reactor/vendor/big.jar by its own subject root bom-ref & occurrence)
        #   3) Independent fresh harmonizer AND orchestrate.run_pipeline full-generation reference!
        expected_b_edges = {
            f"{rx_unit};scope=runtime": {("pkg:maven/org.example/reactor@1.0.0?type=jar", "pkg:maven/org.example/core@1.0.0?type=jar")},
            f"{dn_unit};scope=all;framework=net8.0": {("pkg:nuget/App@1.0.0", "pkg:nuget/LibA@2.0.0"), ("pkg:nuget/LibA@2.0.0", "pkg:nuget/Shim@8")},
        }
        for root_key, want_edges in expected_b_edges.items():
            self.assertEqual(reachable_purl_edges(res_b["harmonized_sbom"], root_key), want_edges)
        big_jar_id_b = next(e["id"] for e in json.loads(snap_b.read_bytes())["targets"]["entries"] if e["path"] == "reactor/vendor/big.jar")
        self.assertIn(f"{big_jar_id_b};scope=all", res_b["slices"])
        big_comp_b = next(c for c in res_b["harmonized_sbom"]["components"] if c.get("bom-ref", "").startswith(f"{big_jar_id_b};scope=all#"))
        self.assertEqual(big_comp_b["purl"], "pkg:maven/org.example/big@2.0.0")
        self.assertEqual(big_comp_b["evidence"]["occurrences"], [{"location": "reactor/vendor/big.jar"}])

        expected_c_edges = {
            f"{rx_unit};scope=runtime": {("pkg:maven/org.example/reactor@1.0.0?type=jar", "pkg:maven/org.example/core@1.0.0?type=jar")},
            f"{dn_unit};scope=all;framework=net8.0": {("pkg:nuget/App@1.0.0", "pkg:nuget/LibA@1.0.0"), ("pkg:nuget/LibA@1.0.0", "pkg:nuget/Shim@8")},
            f"{dn_unit};scope=all;framework=net9.0": {("pkg:nuget/App@1.0.0", "pkg:nuget/LibA@1.0.0"), ("pkg:nuget/LibA@1.0.0", "pkg:nuget/Shim@9")},
            f"{web_unit};scope=runtime": {("pkg:npm/web@1.0.0", "pkg:npm/chalk@5.3.0")},
        }
        for root_key, want_edges in expected_c_edges.items():
            self.assertEqual(reachable_purl_edges(res_c["harmonized_sbom"], root_key), want_edges)
        big_jar_id_c = next(e["id"] for e in json.loads(snap_c.read_bytes())["targets"]["entries"] if e["path"] == "reactor/vendor/big.jar")
        self.assertIn(f"{big_jar_id_c};scope=all", res_c["slices"])
        big_comp_c = next(c for c in res_c["harmonized_sbom"]["components"] if c.get("bom-ref", "").startswith(f"{big_jar_id_c};scope=all#"))
        self.assertEqual(big_comp_c["purl"], "pkg:maven/org.example/big@2.0.0")
        self.assertEqual(big_comp_c["evidence"]["occurrences"], [{"location": "reactor/vendor/big.jar"}])

        fresh_b = self.update(snap_b, snap_b, [], gen_b, out="gate-fresh-b", freshness_bucket="2026-W52")
        self.assertEqual(coverage(res_b["harmonized_sbom"]), coverage(fresh_b["harmonized_sbom"]))
        for root_key in expected_b_edges:
            self.assertEqual(reachable_purl_vertices(res_b["harmonized_sbom"], root_key), reachable_purl_vertices(fresh_b["harmonized_sbom"], root_key))
            self.assertEqual(reachable_purl_edges(res_b["harmonized_sbom"], root_key), reachable_purl_edges(fresh_b["harmonized_sbom"], root_key))
        fresh_c = self.update(
            snap_c, snap_c, [],
            {**gen_a, "reactor/vendor/big.jar": result("syft", jar_doc("2.0.0"), scope="all", scan_root="reactor/vendor", tool_digest=tool_sha)},
            out="gate-fresh-c", freshness_bucket="2026-W52",
        )
        self.assertEqual(coverage(res_c["harmonized_sbom"]), coverage(fresh_c["harmonized_sbom"]))
        for root_key in expected_c_edges:
            self.assertEqual(reachable_purl_vertices(res_c["harmonized_sbom"], root_key), reachable_purl_vertices(fresh_c["harmonized_sbom"], root_key))
            self.assertEqual(reachable_purl_edges(res_c["harmonized_sbom"], root_key), reachable_purl_edges(fresh_c["harmonized_sbom"], root_key))

        # Independent full-pipeline reference (orchestrate.run_pipeline, separate from harmonize.py!) on C's web + reactor + big.jar!
        self.commit(files_c)
        pipe_c = O.run_pipeline(
            self.binary, self.repo, self.dir / "gate-pipe-c", ALL_TIERS, build_runner(),
            lambda tool, subj, path, eco, kind: (
                result(tool, rx_doc, has_resolved_graph=True) if subj == rx_unit
                else result(tool, web_doc, has_resolved_graph=True) if subj == web_unit
                else result(tool, dn_doc("1.0.0", "8"), scope="all", framework="net8.0", has_resolved_graph=True) if subj == dn_unit
                else result("syft", jar_doc("2.0.0"), scope="all", scan_root="reactor/vendor")
            ),
            context_file=ctx_b, extra_snapshot_args=["--target-file-bytes", "4096"],
        )
        for root_key in (f"{rx_unit};scope=runtime", f"{web_unit};scope=runtime", f"{dn_unit};scope=all;framework=net8.0"):
            self.assertEqual(reachable_purl_edges(res_c["harmonized_sbom"], root_key), reachable_purl_edges(pipe_c["merged_sbom"], root_key))
        pipe_big = next(c for c in pipe_c["merged_sbom"]["components"] if c.get("bom-ref", "").startswith(f"{big_jar_id_c};scope=all#"))
        self.assertEqual(pipe_big["purl"], "pkg:maven/org.example/big@2.0.0")

        # Negative control: mutate one directed edge (App -> Shim:8 -> LibA instead of App -> LibA -> Shim:8)
        # while keeping the EXACT same vertex set -> prove edge oracle catches it while vertex oracle alone would not!
        mutated = json.loads(json.dumps(fresh_c["harmonized_sbom"]))
        k8 = f"{dn_unit};scope=all;framework=net8.0"
        r_lib = f"{k8}#pkg:nuget/LibA@1.0.0"
        r_shim = f"{k8}#pkg:nuget/Shim@8"
        for dep in mutated["dependencies"]:
            if dep["ref"] == k8:
                dep["dependsOn"] = [r_shim]
            elif dep["ref"] == r_shim:
                dep["dependsOn"] = [r_lib]
            elif dep["ref"] == r_lib:
                dep["dependsOn"] = []
        self.assertEqual(reachable_purl_vertices(res_c["harmonized_sbom"], k8), reachable_purl_vertices(mutated, k8))
        self.assertNotEqual(reachable_purl_edges(res_c["harmonized_sbom"], k8), reachable_purl_edges(mutated, k8))

    # Round 4 adversarial regressions (Astra R4 #1, #2, #3, #5, #6)

    def test_unmapped_root_refs_and_shared_escaping_location_disable_verbatim_r4_1(self) -> None:
        api, web, gone = "maven:api/pom.xml", "maven:web/pom.xml", "maven:gone/pom.xml"
        files = {f"{n}/pom.xml": pom(n, [(f"{n}lib", "1.0.0")]) for n in ("api", "web")}
        base = self.snapshot(files, "r4-1-base")
        doc, roots = shared_report(
            (api, resolved_bom("api:1.0.0", {"api:1.0.0": ["apilib:1.0.0"], "apilib:1.0.0": []})),
            (web, resolved_bom("web:1.0.0", {"web:1.0.0": ["weblib:1.0.0"], "weblib:1.0.0": []})),
            (gone, resolved_bom("gone:1.0.0", {"gone:1.0.0": ["gonelib:1.0.0"], "gonelib:1.0.0": []})),
        )
        doc["compositions"] = [{"aggregate": "complete"}]
        # Bind ONLY api and web in unit_ids, keep all 3 in root_refs -> MUST NOT take verbatim shortcut!
        item = self.attach(doc, base, api, web, name="r4-extra-root", root_refs=roots)
        res = self.update(base, base, [item], out="r4-extra-out")
        self.assertFalse(res["verbatim_reuse"])
        self.assertIn("baseline_components_without_owner:2", res["gaps"])
        self.assertNotIn("pkg:maven/org.example/gone@1.0.0?type=jar", component_purls(res["harmonized_sbom"]))
        self.assertNotIn("pkg:maven/org.example/gonelib@1.0.0?type=jar", component_purls(res["harmonized_sbom"]))
        self.assertEqual(coverage(res["harmonized_sbom"]), "incomplete")

        # Conflicting alias mapping (unit_id and member_id pointing to two different refs) is refused.
        conflict_item = self.attach(doc, base, api, web, name="r4-conflict-root", root_refs={api: roots[api], "api/pom.xml": roots[web], web: roots[web]})
        res_conf = self.update(base, base, [conflict_item], out="r4-conflict-out")
        self.assertFalse(res_conf["verbatim_reuse"])
        self.assertDecision(res_conf, api, "disclose_unresolved", "conflicting_baseline_root_refs")

        # Shared 2-root doc with an escaping ../escape.xml occurrence on api MUST NOT pass verbatim as complete!
        doc_esc, roots_esc = shared_report(
            (api, resolved_bom("api:1.0.0", {"api:1.0.0": ["apilib:1.0.0"], "apilib:1.0.0": []})),
            (web, resolved_bom("web:1.0.0", {"web:1.0.0": ["weblib:1.0.0"], "weblib:1.0.0": []})),
        )
        next(c for c in doc_esc["components"] if c["name"] == "apilib")["evidence"] = {"occurrences": [{"location": "../escape.xml"}]}
        doc_esc["compositions"] = [{"aggregate": "complete"}]
        esc_item = self.attach(doc_esc, base, api, web, name="r4-esc-root", root_refs=roots_esc)
        res_esc = self.update(base, base, [esc_item], out="r4-esc-out")
        self.assertFalse(res_esc["verbatim_reuse"])
        self.assertNotEqual(coverage(res_esc["harmonized_sbom"]), "complete")
        self.assertDecision(res_esc, api, "disclose_unresolved", "baseline_unusable:location_outside_repository")

    def test_shared_configuration_plan_stock_syft_and_runtime_changes_r4_2(self) -> None:
        # 1. Stock Syft CLI on net8.0;net9.0 retains 1 unqualified slice; 2 README-only harmonizer runs make 0 calls!
        files = {"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0"), "README.md": "v1"}
        counter = self.dir / "r4_syft_cnt.txt"
        script = self.dir / "r4_syft_dn.py"
        script.write_text(
            "import json, pathlib, sys\n"
            "ctr = pathlib.Path(sys.argv[1])\n"
            "ctr.write_text(str(int(ctr.read_text()) + 1 if ctr.exists() else 1))\n"
            "out = pathlib.Path(next(a for a in sys.argv if 'cyclonedx-json@1.6=' in a).split('=', 1)[1])\n"
            "doc = {'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'metadata':{'component':{'type':'file','bom-ref':'r','name':'app'}},'components':[{'type':'library','bom-ref':'c','name':'LibA','version':'1.0.0','purl':'pkg:nuget/LibA@1.0.0','properties':[{'name':'syft:location:0:path','value':'/app/App.csproj'}]}]}\n"
            "out.write_text(json.dumps(doc), encoding='utf-8')\n",
            encoding="utf-8",
        )
        syft_bin = write_launcher(self.dir, "syft", sys.executable, script, counter)
        self.commit(files)
        with redirect_stdout(io.StringIO()):
            self.assertEqual(O.main(["--dircue", str(self.binary), "--tool", f"syft={syft_bin}", "--out", str(self.dir / "dn-b1"), str(self.repo)]), 0)
        self.assertEqual(int(counter.read_text()), 1)
        self.assertEqual(len(O.read_bundle(self.dir / "dn-b1")["reports"]), 1)

        # README change #1 -> 0 new Syft runs, keeps 1 unqualified slice + unresolved net8.0/net9.0!
        self.commit({**files, "README.md": "v2"})
        with redirect_stdout(io.StringIO()):
            self.assertEqual(H.main(["--dircue", str(self.binary), "--base", str(self.dir / "dn-b1"), "--tool", f"syft={syft_bin}", "--out", str(self.dir / "dn-b2"), str(self.repo)]), 0)
        self.assertEqual(int(counter.read_text()), 1)
        b2 = O.read_bundle(self.dir / "dn-b2")
        self.assertEqual(len(b2["reports"]), 1)
        self.assertEqual(b2["reports"][0]["root_ref"], "nuget:app/App.csproj;scope=all")
        self.assertIn("unresolved:nuget:app/App.csproj;framework=net8.0", b2["unresolved"])
        self.assertIn("unresolved:nuget:app/App.csproj;framework=net9.0", b2["unresolved"])

        # README change #2 -> STILL 0 new Syft runs!
        self.commit({**files, "README.md": "v3"})
        with redirect_stdout(io.StringIO()):
            self.assertEqual(H.main(["--dircue", str(self.binary), "--base", str(self.dir / "dn-b2"), "--tool", f"syft={syft_bin}", "--out", str(self.dir / "dn-b3"), str(self.repo)]), 0)
        self.assertEqual(int(counter.read_text()), 1)
        self.assertEqual(len(O.read_bundle(self.dir / "dn-b3")["reports"]), 1)

        # 2. Runtime additions and replacements in .NET RuntimeIdentifiers!
        unit = "nuget:app/App.csproj"
        s_x64 = self.snapshot({"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0", "linux-x64")}, "rt-x64")
        s_both = self.snapshot({"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0", "linux-x64;linux-arm64")}, "rt-both")
        s_arm = self.snapshot({"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0", "linux-arm64")}, "rt-arm")
        dn_rt = lambda rt: resolved_bom("App:1.0.0", {"App:1.0.0": ["LibA:1.0.0"], "LibA:1.0.0": [f"Native-{rt}:1.0.0"], f"Native-{rt}:1.0.0": []}, NUGET)
        item_x64 = self.attach(dn_rt("linux-x64"), s_x64, unit, name="rt-b1", scope="all", framework="net8.0", runtime="linux-x64")

        asked_add: list[tuple[str, str]] = []
        res_both = self.update(
            s_x64, s_both, [item_x64],
            {unit: lambda d: (asked_add.append((d["framework"], d["runtime"])), result("t", dn_rt(d["runtime"]), scope="all", framework=d["framework"], runtime=d["runtime"], has_resolved_graph=True))[1]},
            out="rt-add-out",
        )
        self.assertEqual(set(asked_add), {("net8.0", "linux-x64"), ("net8.0", "linux-arm64")})
        self.assertEqual(set(res_both["slices"]), {f"{unit};scope=all;framework=net8.0;runtime=linux-x64", f"{unit};scope=all;framework=net8.0;runtime=linux-arm64"})

        # Replace linux-x64 with linux-arm64 only -> requests ONLY linux-arm64 and retires linux-x64!
        b_snap, b_items = H.baselines_from_bundle(self.dir / "rt-add-out")
        asked_rep: list[tuple[str, str]] = []
        res_arm = self.update(
            b_snap, s_arm, b_items,
            {unit: lambda d: (asked_rep.append((d["framework"], d["runtime"])), result("t", dn_rt(d["runtime"]), scope="all", framework=d["framework"], runtime=d["runtime"], has_resolved_graph=True))[1]},
            out="rt-rep-out",
        )
        self.assertEqual(asked_rep, [("net8.0", "linux-arm64")])
        self.assertEqual(set(res_arm["slices"]), {f"{unit};scope=all;framework=net8.0;runtime=linux-arm64"})
        self.assertIn("pkg:nuget/Native-linux-arm64@1.0.0", component_purls(res_arm["harmonized_sbom"]))
        self.assertNotIn("pkg:nuget/Native-linux-x64@1.0.0", component_purls(res_arm["harmonized_sbom"]))

    def test_capped_target_inventory_invalidates_directory_baseline_r4_3(self) -> None:
        unit = "maven:api/pom.xml"
        lim = {"extra_args": ["--target-rows", "1"]}
        base = self.snapshot({"api/pom.xml": pom("api", [("core", "1.0.0")]), "api/vendor/y.jar": self.jar("y", "1.0.0")}, "cap-base", **lim)
        head = self.snapshot({"api/pom.xml": pom("api", [("core", "1.0.0")]), "api/vendor/y.jar": self.jar("y", "2.0.0")}, "cap-head", **lim)
        old_doc = syft_bom("/scan", [("pkg:maven/org.example/core@1.0.0", "/pom.xml"), ("pkg:maven/org.example/y@1.0.0", "/vendor/y.jar")])
        new_doc = syft_bom("/scan", [("pkg:maven/org.example/core@1.0.0", "/pom.xml"), ("pkg:maven/org.example/y@2.0.0", "/vendor/y.jar")])
        item = self.attach(old_doc, base, unit, name="cap-api", tool="syft", scan_root="api", coverage="unknown")
        res = self.update(base, head, [item], {unit: result("syft", new_doc, scan_root="api")}, out="cap-out", repo_root=self.repo)
        self.assertDecision(res, unit, "regenerate_unit", "nested_targets_omitted_unverified")
        self.assertIn("pkg:maven/org.example/y@2.0.0", component_purls(res["harmonized_sbom"]))
        self.assertNotIn("pkg:maven/org.example/y@1.0.0", component_purls(res["harmonized_sbom"]))

    def test_reactor_member_and_archive_child_exclusion_in_harmonizer_r4_5(self) -> None:
        parent = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>org.example</groupId><artifactId>root</artifactId><version>1.0.0</version><packaging>pom</packaging><modules><module>examples/demo</module></modules></project>\n'
        child = '<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><parent><groupId>org.example</groupId><artifactId>root</artifactId><version>1.0.0</version></parent><artifactId>demo</artifactId><dependencies><dependency><groupId>org.example</groupId><artifactId>d</artifactId><version>1.0.0</version></dependency></dependencies></project>\n'
        snap = self.snapshot({"pom.xml": parent, "examples/demo/pom.xml": child, "examples/demo/a.zip": archive("nested/inner.jar")}, "rx-h-snap")
        res = self.update(snap, snap, [], out="rx-h-out", exclude_paths={"examples/demo": "example reactor module and archive"})
        self.assertEqual(self.calls, [])
        self.assertDecision(res, "maven:pom.xml", "exclude_by_policy")
        self.assertDecision(res, "examples/demo/a.zip", "exclude_by_policy")
        self.assertDecision(res, "nested/inner.jar", "exclude_by_policy")
        self.assertFalse(any(g.startswith("unresolved:") for g in res["gaps"]), res["gaps"])

    def test_malformed_cache_sidecar_fields_and_nonempty_library_out_r4_6(self) -> None:
        unit = "maven:api/pom.xml"
        cache_dir = self.dir / "r4-cache"
        self.commit({"api/pom.xml": pom("api", [("lib", "1.0.0")])})
        doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        syft_script = self.dir / "r4_cache_syft.py"
        syft_script.write_text(
            "import json, pathlib, sys\n"
            "out = pathlib.Path(next(a for a in sys.argv if 'cyclonedx-json@1.6=' in a).split('=', 1)[1])\n"
            "out.write_text(pathlib.Path(sys.argv[1]).read_text(encoding='utf-8'), encoding='utf-8')\n",
            encoding="utf-8",
        )
        doc_p = self.dir / "r4_cache_doc.json"
        doc_p.write_text(json.dumps(syft_bom("/scan", [("pkg:maven/org.example/lib@1.0.0", "/api/pom.xml")])), encoding="utf-8")
        syft_bin = write_launcher(self.dir, "syft", sys.executable, syft_script, doc_p)
        res_w = O.run_pipeline(self.binary, self.repo, self.dir / "r4-warm", ALL_TIERS, O.RunnerCapabilities(tools={"syft"}), commands={"syft": [str(syft_bin)]}, cache_dir=cache_dir)
        meta_path = next(cache_dir.glob("*.meta.json"))
        orig_meta = json.loads(meta_path.read_text(encoding="utf-8"))
        cache_key = meta_path.name.removesuffix(".meta.json")
        tool_digest = res_w["handoff"]["reports"][0]["generation_record"]["tool_digest"]
        snap_p = self.dir / "r4-warm" / "snapshot.json"
        snap_d = json.loads(snap_p.read_bytes())
        u = S.snapshot_units(snap_d)[unit]

        # Positive control: intact cache entry hits cleanly with verified raw original!
        cache = S.FingerprintCache(cache_dir)
        u_paths = S.unit_paths(u, snap_d)
        self.assertIsNotNone(cache.lookup(cache_key, O.subject_for_unit(snap_d, u), expected_paths=u_paths))

        # Corrupt ONE sidecar field per trial -> every trial MUST be a clean miss with a recorded reason (ZERO TypeError!).
        trials = (
            ("extra-int", lambda m: m["provenance"].__setitem__("extra_input_digests", [1])),
            ("argv-int", lambda m: m["provenance"].__setitem__("normalized_argv", 1)),
            ("no-raw-flag", lambda m: m.__setitem__("has_raw_original", False)),
            ("bad-schema", lambda m: m.__setitem__("schema", "v99")),
            ("bad-origin-sha", lambda m: m["provenance"].__setitem__("origin_snapshot_sha256", "bad")),
        )
        for label, mutate in trials:
            with self.subTest(corrupt=label):
                bad_meta = json.loads(json.dumps(orig_meta))
                mutate(bad_meta)
                meta_path.write_text(json.dumps(bad_meta), encoding="utf-8")
                self.assertIsNone(cache.lookup(cache_key, O.subject_for_unit(snap_d, u), expected_paths=u_paths))
                self.assertTrue(cache.last_miss_reason, label)
                res_m = self.update(
                    snap_p, snap_p, [],
                    {unit: result("syft", doc, tool_digest=tool_digest)},
                    out=f"r4-miss-{label}", cache_dir=cache_dir, cache_read_only=True,
                    cache_tool="syft", cache_tool_digest=tool_digest,
                )
                self.assertDecision(res_m, unit, "regenerate_unit")
                self.assertTrue(O.read_bundle(self.dir / f"r4-miss-{label}")["reports"][0]["original_report_path"])
        meta_path.write_text(json.dumps(orig_meta), encoding="utf-8")

        # Incomplete writer (no raw_report_bytes or bad origin_snapshot_sha256) declines writing!
        slc = S.make_slice(O.subject_for_unit(snap_d, u), doc, result("t", doc, tool_digest="a" * 64), report_sha256=S.sha256_bytes(b"{}"))
        slc.provenance["origin_snapshot_sha256"] = "d" * 64
        self.assertFalse(cache.store("c" * 64, slc, tool_digest="a" * 64, raw_report_bytes=b""))
        self.assertFalse(cache.store("c" * 64, slc, tool_digest="a" * 64, raw_report_bytes=b"{}"))
        slc.provenance["exit_code"] = 0
        slc.provenance["origin_snapshot_sha256"] = "bad"
        self.assertFalse(cache.store("c" * 64, slc, tool_digest="a" * 64, raw_report_bytes=b"{}"))

        # Library H.harmonize() defaults to require_empty_out=True and rejects non-empty out_dir!
        nonempty = self.dir / "nonempty-out"
        nonempty.mkdir()
        (nonempty / "stale.json").write_text("{}", encoding="utf-8")
        with self.assertRaisesRegex(ValueError, "must be empty"):
            H.harmonize(self.binary, snap_p, snap_p, [], nonempty, lambda *_: None)

    # Round 5 adversarial regressions (Astra R5 #2, #3, #5 & Gate)

    def test_single_surviving_admitted_root_sheds_foreign_shared_graph_r5_3(self) -> None:
        api, gone = "maven:api/pom.xml", "maven:gone/pom.xml"
        base = self.snapshot({"api/pom.xml": pom("api", [("apilib", "1.0.0")])}, "r5-single-base")
        doc, roots = shared_report(
            (api, resolved_bom("api:1.0.0", {"api:1.0.0": ["apilib:1.0.0"], "apilib:1.0.0": []})),
            (gone, resolved_bom("gone:1.0.0", {"gone:1.0.0": ["gonelib:1.0.0"], "gonelib:1.0.0": []})),
        )
        # Admit ONLY api while root_refs maps BOTH api and gone -> MUST shed gone & gonelib and disclose leftover!
        item = self.attach(doc, base, api, name="r5-single-shared", root_refs=roots)
        res = self.update(base, base, [item], out="r5-single-out")
        self.assertFalse(res["verbatim_reuse"])
        self.assertIn("baseline_components_without_owner:2", res["gaps"])
        self.assertEqual(component_purls(res["harmonized_sbom"]), purls("api:1.0.0", "apilib:1.0.0"))
        self.assertNotIn("pkg:maven/org.example/gone@1.0.0?type=jar", component_purls(res["harmonized_sbom"]))
        self.assertNotIn("pkg:maven/org.example/gonelib@1.0.0?type=jar", component_purls(res["harmonized_sbom"]))
        self.assertEqual(coverage(res["harmonized_sbom"]), "incomplete")

    def test_runner_transitions_qualified_static_cdxgen_and_explicit_pair_policy_r5_2(self) -> None:
        unit = "nuget:app/App.csproj"
        files_v1 = {"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0"), "README.md": "v1"}
        files_v2 = {**files_v1, "README.md": "v2"}

        # 1. Qualified -> Static: Save two authoritative net8.0 & net9.0 graphs with distinct native deps,
        #    change ONLY README, run Syft-only incremental CLI -> 0 Syft calls, BOTH native deps preserved!
        snap_q1 = self.snapshot(files_v1, "r5-q1")
        dn_q = lambda n: resolved_bom("App:1.0.0", {"App:1.0.0": ["LibA:1.0.0"], "LibA:1.0.0": [f"Native{n}:1.0.0"], f"Native{n}:1.0.0": []}, NUGET)
        self.update(
            snap_q1, snap_q1, [],
            {unit: lambda d: result("dotnet-CycloneDX", dn_q(d["framework"][3]), scope="all", framework=d["framework"], has_resolved_graph=True)},
            out="r5-auth-bundle",
        )
        counter = self.dir / "r5_tr_cnt.txt"
        syft_script = self.dir / "r5_tr_syft.py"
        syft_script.write_text(
            "import json, pathlib, sys\n"
            "ctr = pathlib.Path(sys.argv[1])\n"
            "ctr.write_text(str(int(ctr.read_text()) + 1 if ctr.exists() else 1))\n"
            "out = pathlib.Path(next(a for a in sys.argv if 'cyclonedx-json@1.6=' in a).split('=', 1)[1])\n"
            "doc = {'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'metadata':{'component':{'type':'file','bom-ref':'r','name':'app'}},'components':[{'type':'library','bom-ref':'c','name':'LibA','version':'1.0.0','purl':'pkg:nuget/LibA@1.0.0','properties':[{'name':'syft:location:0:path','value':'/app/App.csproj'}]}]}\n"
            "out.write_text(json.dumps(doc), encoding='utf-8')\n",
            encoding="utf-8",
        )
        syft_bin = write_launcher(self.dir, "syft", sys.executable, syft_script, counter)
        self.commit(files_v2)
        with redirect_stdout(io.StringIO()):
            self.assertEqual(H.main(["--dircue", str(self.binary), "--base", str(self.dir / "r5-auth-bundle"), "--tool", f"syft={syft_bin}", "--out", str(self.dir / "r5-q-to-static"), str(self.repo)]), 0)
        self.assertFalse(counter.exists(), "Syft must NOT run when authoritative qualified baselines are unchanged!")
        q2s_doc = json.loads((self.dir / "r5-q-to-static" / "harmonized.cdx.json").read_text(encoding="utf-8"))
        self.assertIn("pkg:nuget/Native8@1.0.0", component_purls(q2s_doc))
        self.assertIn("pkg:nuget/Native9@1.0.0", component_purls(q2s_doc))
        self.assertEqual(O.read_bundle(self.dir / "r5-q-to-static")["unresolved"], [])

        # 2. Build-enabled fallback (syft + cdxgen, --sdk dotnet --allow-build-execution):
        #    Full CLI retains 1 unqualified cdxgen report + 2 unresolved frameworks; README-only incremental CLI makes 0 calls!
        cdx_cnt = self.dir / "r5_cdx_cnt.txt"
        cdx_script = self.dir / "r5_cdx_stub.py"
        cdx_script.write_text(
            "import json, pathlib, sys\n"
            "ctr = pathlib.Path(sys.argv[1])\n"
            "ctr.write_text(str(int(ctr.read_text()) + 1 if ctr.exists() else 1))\n"
            "args = sys.argv[2:]\n"
            "out = pathlib.Path(args[args.index('--output') + 1])\n"
            "doc = {'bomFormat':'CycloneDX','specVersion':'1.6','version':1,'metadata':{'component':{'type':'application','bom-ref':'pkg:nuget/App@1.0.0','name':'App','version':'1.0.0','purl':'pkg:nuget/App@1.0.0'}},'components':[{'type':'library','bom-ref':'pkg:nuget/LibA@1.0.0','name':'LibA','version':'1.0.0','purl':'pkg:nuget/LibA@1.0.0'}]}\n"
            "out.write_text(json.dumps(doc), encoding='utf-8')\n",
            encoding="utf-8",
        )
        cdx_bin = write_launcher(self.dir, "cdxgen", sys.executable, cdx_script, cdx_cnt)
        self.commit(files_v1)
        common_cdx = ["--dircue", str(self.binary), "--tool", f"syft={syft_bin}", "--tool", f"cdxgen={cdx_bin}", "--sdk", "dotnet", "--allow-build-execution"]
        with redirect_stdout(io.StringIO()):
            self.assertEqual(O.main([*common_cdx, "--out", str(self.dir / "r5-cdx-base"), str(self.repo)]), 0)
        self.assertEqual(int(cdx_cnt.read_text()), 1)
        self.assertEqual(len(O.read_bundle(self.dir / "r5-cdx-base")["reports"]), 1)
        self.commit(files_v2)
        with redirect_stdout(io.StringIO()):
            self.assertEqual(H.main([*common_cdx, "--base", str(self.dir / "r5-cdx-base"), "--out", str(self.dir / "r5-cdx-inc"), str(self.repo)]), 0)
        self.assertEqual(int(cdx_cnt.read_text()), 1)  # ZERO extra calls!
        self.assertEqual(len(O.read_bundle(self.dir / "r5-cdx-inc")["reports"]), 1)

        # 3. Static -> Qualified transition: reload unqualified bundle on a configuration-capable library runner -> produces BOTH net8.0 and net9.0!
        s_snap, s_items = H.baselines_from_bundle(self.dir / "r5-cdx-inc")
        s_reqs = H.bundle_required_configurations(self.dir / "r5-cdx-inc")
        res_s2q = self.update(
            s_snap, s_snap, s_items,
            {unit: lambda d: result("dotnet-CycloneDX", dn_q(d["framework"][3]), scope="all", framework=d["framework"], has_resolved_graph=True)},
            out="r5-static-to-q", required_configurations=s_reqs,
        )
        self.assertEqual(len(self.calls), 2)
        self.assertEqual(set(res_s2q["slices"]), {f"{unit};scope=all;framework=net8.0", f"{unit};scope=all;framework=net9.0"})
        self.assertIn("pkg:nuget/Native8@1.0.0", component_purls(res_s2q["harmonized_sbom"]))
        self.assertIn("pkg:nuget/Native9@1.0.0", component_purls(res_s2q["harmonized_sbom"]))

        # 3b. Unchanged Qualified -> Qualified transition: reload qualified bundle after README edit -> 0 calls, both configs intact!
        snap_q2 = self.snapshot(files_v2, "r5-q2")
        q2q_snap, q2q_items = H.baselines_from_bundle(self.dir / "r5-static-to-q")
        q2q_reqs = H.bundle_required_configurations(self.dir / "r5-static-to-q")
        res_q2q = self.update(q2q_snap, snap_q2, q2q_items, {}, out="r5-q-to-q", required_configurations=q2q_reqs)
        self.assertEqual(self.calls, [])
        self.assertEqual(set(res_q2q["slices"]), {f"{unit};scope=all;framework=net8.0", f"{unit};scope=all;framework=net9.0"})
        self.assertEqual(res_q2q["unresolved_cases"], [])

        # 3c. Partial failure -> recovery: net8.0 succeeds, net9.0 fails -> reload on README edit retries ONLY net9.0 (1 call) -> reload again (0 calls)!
        res_pf = self.update(
            snap_q1, snap_q1, [],
            {unit: lambda d: result("dotnet-CycloneDX", dn_q("8"), scope="all", framework="net8.0", has_resolved_graph=True) if d["framework"] == "net8.0" else None},
            out="r5-pf-1",
        )
        self.assertEqual(set(res_pf["slices"]), {f"{unit};scope=all;framework=net8.0"})
        self.assertEqual({(r["framework"], r["status"]) for r in res_pf["required_configurations"]}, {("net8.0", "handled"), ("net9.0", "unresolved")})
        pf_snap, pf_items = H.baselines_from_bundle(self.dir / "r5-pf-1")
        pf_reqs = H.bundle_required_configurations(self.dir / "r5-pf-1")
        res_rec = self.update(
            pf_snap, snap_q2, pf_items,
            {unit: lambda d: result("dotnet-CycloneDX", dn_q(d["framework"][3]), scope="all", framework=d["framework"], has_resolved_graph=True)},
            out="r5-pf-2", required_configurations=pf_reqs,
        )
        self.assertEqual(self.calls, [unit])  # ONLY net9.0 invoked (1 call)!
        self.assertEqual(set(res_rec["slices"]), {f"{unit};scope=all;framework=net8.0", f"{unit};scope=all;framework=net9.0"})
        self.assertEqual(res_rec["unresolved_cases"], [])
        rec_snap, rec_items = H.baselines_from_bundle(self.dir / "r5-pf-2")
        res_rec2 = self.update(rec_snap, snap_q2, rec_items, {}, out="r5-pf-3", required_configurations=H.bundle_required_configurations(self.dir / "r5-pf-2"))
        self.assertEqual(self.calls, [])

        # 4. Explicit two-pair policy (net8.0/linux-x64 + net9.0/linux-arm64) MUST NOT expand into cross-pairs on reload,
        #    and a new explicit policy cleanly supersedes persisted requirements (even a strict 1-pair subset)!
        snap_pair = self.snapshot({"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0", "linux-x64;linux-arm64")}, "r5-pair")
        dn_pr = lambda fw, rt: resolved_bom("App:1.0.0", {"App:1.0.0": ["LibA:1.0.0"], "LibA:1.0.0": [f"N-{fw}-{rt}:1.0.0"], f"N-{fw}-{rt}:1.0.0": []}, NUGET)
        pair_policy = [("all", "net8.0", "linux-x64"), ("all", "net9.0", "linux-arm64")]
        res_p1 = self.update(
            snap_pair, snap_pair, [],
            {unit: lambda d: result("t", dn_pr(d["framework"], d["runtime"]), scope="all", framework=d["framework"], runtime=d["runtime"], has_resolved_graph=True)},
            out="r5-pair-b1", explicit_configurations={unit: pair_policy},
        )
        self.assertEqual(set(res_p1["slices"]), {f"{unit};scope=all;framework=net8.0;runtime=linux-x64", f"{unit};scope=all;framework=net9.0;runtime=linux-arm64"})
        # Reload without repeating explicit_configurations -> ZERO calls, ZERO cross-pairs fabricated!
        p1_snap, p1_items = H.baselines_from_bundle(self.dir / "r5-pair-b1")
        p1_reqs = H.bundle_required_configurations(self.dir / "r5-pair-b1")
        res_p2 = self.update(p1_snap, snap_pair, p1_items, {}, out="r5-pair-b2", required_configurations=p1_reqs)
        self.assertEqual(self.calls, [])
        self.assertEqual(set(res_p2["slices"]), {f"{unit};scope=all;framework=net8.0;runtime=linux-x64", f"{unit};scope=all;framework=net9.0;runtime=linux-arm64"})
        # Supersede with a strict 1-pair explicit policy [(all, net8.0, linux-arm64)] -> replaces persisted requirements cleanly AND stays 1-pair on next reload!
        res_p3 = self.update(
            p1_snap, snap_pair, p1_items,
            {unit: lambda d: result("t", dn_pr(d["framework"], d["runtime"]), scope="all", framework=d["framework"], runtime=d["runtime"], has_resolved_graph=True)},
            out="r5-pair-b3", required_configurations=p1_reqs, explicit_configurations={unit: [("all", "net8.0", "linux-arm64")]},
        )
        self.assertEqual(set(res_p3["slices"]), {f"{unit};scope=all;framework=net8.0;runtime=linux-arm64"})
        p3_snap, p3_items = H.baselines_from_bundle(self.dir / "r5-pair-b3")
        res_p4 = self.update(p3_snap, snap_pair, p3_items, {}, out="r5-pair-b4", required_configurations=H.bundle_required_configurations(self.dir / "r5-pair-b3"))
        self.assertEqual(self.calls, [])
        self.assertEqual(set(res_p4["slices"]), {f"{unit};scope=all;framework=net8.0;runtime=linux-arm64"})

    def test_excluded_go_source_and_capped_unassigned_in_harmonizer_r5_5(self) -> None:
        demo = HERE.parent / "sbom-pipeline" / "fixtures" / "polyglot-demo" / "cmd" / "orders"
        snap_go = self.snapshot({"go.mod": (demo / "go.mod").read_bytes(), "go.sum": (demo / "go.sum").read_bytes(), "tools/main.go": (demo / "main.go").read_bytes()}, "r5-h-go")
        for label, excl in (("tools", {"tools": "no tools"}), ("gosum", {"go.sum": "no sum"})):
            with self.subTest(label=label):
                res = self.update(snap_go, snap_go, [], out=f"r5-h-go-{label}", exclude_paths=excl)
                self.assertEqual(self.calls, [])
                self.assertDecision(res, "go:go.mod", "exclude_by_policy")
        snap_cap = self.snapshot({"a.jar": self.jar("a", "1.0.0"), "zz/yarn.lock": "# yarn lockfile v1\n"}, "r5-h-cap", extra_args=["--target-rows", "1"])
        res_cap = self.update(snap_cap, snap_cap, [], out="r5-h-cap-out", exclude_paths={"zz/yarn.lock": "excluded lockfile"})
        self.assertDecision(res_cap, "unassigned:zz/yarn.lock", "exclude_by_policy", "excluded lockfile")
        self.assertIn("excluded_by_policy:zz/yarn.lock", res_cap["gaps"])
        self.assertIn("target_enumeration_incomplete", res_cap["gaps"])

    # Round 6 adversarial regressions (Astra R6 #1, #3, #4, #5, #6, #7)

    def test_incremental_planning_strict_tuple_bundle_reload_simultaneous_add_and_remove_all_rts_r6_3(self) -> None:
        # 1. Explicit Maven ("all","","") rejects callback returning ("all","one","")!
        m_unit = "maven:api/pom.xml"
        s_m = self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0")])}, "r6-m-scope")
        m_doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        res_bad_fw = self.update(
            s_m, s_m, [],
            {m_unit: result("t", m_doc, scope="all", framework="one", has_resolved_graph=True)},
            out="r6-m-bad-fw", explicit_configurations={m_unit: [("all", "", "")]},
        )
        self.assertEqual(res_bad_fw["slices"], {})
        self.assertEqual(coverage(res_bad_fw["harmonized_sbom"]), "unknown")
        self.assertIn(f"unresolved:{m_unit};scope=all", res_bad_fw["gaps"])
        self.assertDecision(res_bad_fw, f"{m_unit};scope=all", "disclose_unresolved", "framework_mismatch")
        # Passing exact control: ("all","","") succeeds cleanly!
        res_ok_fw = self.update(
            s_m, s_m, [],
            {m_unit: result("t", m_doc, scope="all", framework="", has_resolved_graph=True)},
            out="r6-m-ok-fw", explicit_configurations={m_unit: [("all", "", "")]},
        )
        self.assertEqual(coverage(res_ok_fw["harmonized_sbom"]), "complete")

        # 2. Persist 1-pair explicit policy (all,net8.0,linux-x64) in 2x2 project -> reload via baselines_from_bundle
        #    OMITTING required_configurations MUST preserve 1 pair with ZERO calls and policy=="explicit"!
        unit = "nuget:app/App.csproj"
        s_2x2 = self.snapshot({"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0", "linux-x64;linux-arm64")}, "r6-2x2")
        dn_pr = lambda fw, rt: resolved_bom("App:1.0.0", {"App:1.0.0": ["LibA:1.0.0"], "LibA:1.0.0": [f"N-{fw}-{rt or 'any'}:1.0.0"], f"N-{fw}-{rt or 'any'}:1.0.0": []}, NUGET)
        self.update(
            s_2x2, s_2x2, [],
            {unit: lambda d: result("t", dn_pr(d["framework"], d["runtime"]), scope="all", framework=d["framework"], runtime=d["runtime"], has_resolved_graph=True)},
            out="r6-exp-1pair", explicit_configurations={unit: [("all", "net8.0", "linux-x64")]},
        )
        b_snap, b_items = H.baselines_from_bundle(self.dir / "r6-exp-1pair")
        res_omit = self.update(b_snap, s_2x2, b_items, {}, out="r6-exp-1pair-reload")
        self.assertEqual(self.calls, [])
        self.assertEqual(set(res_omit["slices"]), {f"{unit};scope=all;framework=net8.0;runtime=linux-x64"})
        self.assertEqual(res_omit["required_configurations"][0]["policy"], "explicit")

        # 3. Declared 2x2 project adds net10.0 AND win-x64 simultaneously -> MUST request ALL 9 pairs (including net10.0/win-x64)!
        s_3x3 = self.snapshot({"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0;net10.0", "linux-x64;linux-arm64;win-x64")}, "r6-3x3")
        self.update(
            s_2x2, s_2x2, [],
            {unit: lambda d: result("t", dn_pr(d["framework"], d["runtime"]), scope="all", framework=d["framework"], runtime=d["runtime"], has_resolved_graph=True)},
            out="r6-decl-2x2",
        )
        d_snap, d_items = H.baselines_from_bundle(self.dir / "r6-decl-2x2")
        asked_3x3: list[tuple[str, str]] = []
        res_3x3 = self.update(
            d_snap, s_3x3, d_items,
            {unit: lambda d: (asked_3x3.append((d["framework"], d["runtime"])), result("t", dn_pr(d["framework"], d["runtime"]), scope="all", framework=d["framework"], runtime=d["runtime"], has_resolved_graph=True))[1]},
            out="r6-decl-3x3",
        )
        self.assertEqual(len(res_3x3["slices"]), 9)
        self.assertIn(f"{unit};scope=all;framework=net10.0;runtime=win-x64", res_3x3["slices"])
        self.assertIn("pkg:nuget/N-net10.0-win-x64@1.0.0", component_purls(res_3x3["harmonized_sbom"]))

        # 4. Remove ALL RuntimeIdentifiers while retaining 2 frameworks -> retires all 4 runtime pairs and produces 2 empty-runtime slices!
        s_no_rt = self.snapshot({"app/App.csproj": csproj({"LibA": "[1.0.0]"}, "net8.0;net9.0")}, "r6-no-rt")
        asked_nrt: list[tuple[str, str]] = []
        res_nrt = self.update(
            d_snap, s_no_rt, d_items,
            {unit: lambda d: (asked_nrt.append((d["framework"], d["runtime"])), result("t", dn_pr(d["framework"], d["runtime"]), scope="all", framework=d["framework"], runtime=d["runtime"], has_resolved_graph=True))[1]},
            out="r6-decl-no-rt",
        )
        self.assertEqual(set(asked_nrt), {("net8.0", ""), ("net9.0", "")})
        self.assertEqual(set(res_nrt["slices"]), {f"{unit};scope=all;framework=net8.0", f"{unit};scope=all;framework=net9.0"})

    def test_shared_report_keeps_metadata_root_and_its_service(self) -> None:
        api = "maven:api/pom.xml"
        base = self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0")])}, "base")
        doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        root_ref = doc["metadata"]["component"]["bom-ref"]
        doc["services"] = [{"name": "orders", "bom-ref": "orders"}]
        next(d for d in doc["dependencies"] if d["ref"] == root_ref)["dependsOn"].append("orders")
        doc["dependencies"].append({"ref": "orders", "dependsOn": []})
        gone = resolved_bom("gone:1.0.0", {"gone:1.0.0": ["left:1.0.0"], "left:1.0.0": []})
        doc["components"].extend([gone["metadata"]["component"], *gone["components"]])
        doc["dependencies"].extend(gone["dependencies"])
        res = self.update(base, base, [self.attach(doc, base, api)])
        self.assertFalse(res["verbatim_reuse"])
        self.assertIn("baseline_components_without_owner:2", res["gaps"])
        merged = res["harmonized_sbom"]
        self.assertEqual(component_purls(merged), purls("api:1.0.0", "lib:1.0.0"))
        key = api + ";scope=runtime"
        self.assertEqual([s["name"] for s in merged["services"]], ["orders"])
        self.assertEqual(reachable_purl_edges(merged, key), {
            (root_ref, doc["components"][0]["purl"]),
            (root_ref, merged["services"][0]["bom-ref"]),
        })

        # Only lib has independent location evidence when api's adjacency disappears.
        doc["components"][0]["evidence"] = {"occurrences": [{"location": "api/pom.xml"}]}
        doc["dependencies"] = [d for d in doc["dependencies"] if d["ref"] != root_ref]
        for label in ("partial", "flat"):
            if label == "flat":
                del doc["dependencies"]
            with self.subTest(label=label):
                res = self.update(base, base, [self.attach(doc, base, api)])
                self.assertFalse(res["verbatim_reuse"])
                self.assertTrue(any(g.startswith("baseline_components_without_owner:") for g in res["gaps"]))
                self.assertEqual(component_purls(res["harmonized_sbom"]), purls("api:1.0.0", "lib:1.0.0"))

    def test_retiring_the_last_explicit_pair_requires_a_replacement(self) -> None:
        unit = "nuget:app/App.csproj"

        def snapshot(fws: str, rts: str, label: str) -> Path:
            return self.snapshot({"app/App.csproj": csproj({"LibA": "[1.0.0]"}, fws, rts)}, label)

        def generate(details):
            fw, rt = details["framework"], details["runtime"]
            native = f"N-{fw}-{rt}:1.0.0"
            doc = resolved_bom("App:1.0.0", {"App:1.0.0": ["LibA:1.0.0"], "LibA:1.0.0": [native], native: []}, NUGET)
            return result("t", doc, scope="all", framework=fw, runtime=rt, has_resolved_graph=True)

        base = snapshot("net8.0;net9.0", "linux-x64;linux-arm64", "base")
        head = snapshot("net9.0;net10.0", "linux-x64;linux-arm64", "head")
        self.update(base, base, [], {unit: generate}, out="restricted", explicit_configurations={unit: [("all", "net8.0", "linux-x64")]})
        for label in ("restricted", "retired"):
            previous, items = H.baselines_from_bundle(self.dir / label)
            res = self.update(previous, head, items, {unit: generate}, out="retired" if label == "restricted" else "retry")
            self.assertEqual(self.calls, [])
            self.assertDecision(res, unit, "disclose_unresolved", "explicit_configurations_retired")
            self.assertEqual([(r["policy"], r["status"]) for r in res["required_configurations"]], [("explicit", "unresolved")])
        renewed = self.update(previous, head, items, {unit: generate}, explicit_configurations={unit: [("all", "net9.0", "linux-arm64")]})
        self.assertEqual(set(renewed["slices"]), {unit + ";scope=all;framework=net9.0;runtime=linux-arm64"})

        # The same singleton declared at head must select the same native dependencies either way.
        self.update(base, base, [], {unit: generate}, out="declared")
        previous, items = H.baselines_from_bundle(self.dir / "declared")
        single = snapshot("net9.0", "linux-arm64", "single")
        clean = self.update(single, single, [], {unit: generate})
        updated = self.update(previous, single, items, {unit: generate})
        self.assertEqual(clean["required_configurations"], updated["required_configurations"])
        self.assertEqual(set(clean["slices"]), set(renewed["slices"]))
        self.assertEqual(component_purls(clean["harmonized_sbom"]), component_purls(updated["harmonized_sbom"]))
        self.assertIn("pkg:nuget/N-net9.0-linux-arm64@1.0.0", component_purls(updated["harmonized_sbom"]))

    def test_unchanged_exclusions_keep_independent_archives_and_each_reason(self) -> None:
        base = self.snapshot({
            "a.jar": self.jar("a", "1.0.0"), "b.jar": self.jar("b", "1.0.0"),
            "api/pom.xml": pom("api", []), "api/src/A.java": "", "api/src/Z.java": "",
        }, "base")
        exclusions = {"b.jar": "test binary", "api/src/A.java": "sample A", "api/src/Z.java": "sample Z", "api/src": "example code"}
        report = result("syft", syft_bom("a.jar", [("pkg:maven/org.example/a@1.0.0", "/a.jar")]), scope="all", scan_root="")
        self.update(base, base, [], {"a.jar": report}, exclude_paths=exclusions, out="saved")
        previous, items = H.baselines_from_bundle(self.dir / "saved")
        res = self.update(previous, base, items, exclude_paths=exclusions)
        self.assertEqual(self.calls, [])
        self.assertDecision(res, "a.jar", "carry_forward_standalone_target")
        self.assertIn("pkg:maven/org.example/a@1.0.0", component_purls(res["harmonized_sbom"]))
        for path, reason in exclusions.items():
            self.assertDecision(res, f"exclude:{path}", "exclude_by_policy", reason)

    def test_single_mapping_shared_report_sheds_unmapped_app_and_unresolved_maven_baseline_r6_1_r6_4_r6_7(self) -> None:
        # 1. Shared 2-root report with ONLY {api: roots[api]} mapped -> MUST NOT verbatim reuse; sheds gone & gonelib!
        api, gone = "maven:api/pom.xml", "maven:gone/pom.xml"
        base = self.snapshot({"api/pom.xml": pom("api", [("apilib", "1.0.0")])}, "r6-s-base")
        doc, roots = shared_report(
            (api, resolved_bom("api:1.0.0", {"api:1.0.0": ["apilib:1.0.0"], "apilib:1.0.0": []})),
            (gone, resolved_bom("gone:1.0.0", {"gone:1.0.0": ["gonelib:1.0.0"], "gonelib:1.0.0": []})),
        )
        doc["compositions"] = [{"aggregate": "complete"}]
        item = self.attach(doc, base, api, name="r6-only-api-map", root_refs={api: roots[api]})
        res = self.update(base, base, [item], out="r6-only-api-out")
        self.assertFalse(res["verbatim_reuse"])
        self.assertIn("baseline_components_without_owner:2", res["gaps"])
        self.assertEqual(component_purls(res["harmonized_sbom"]), purls("api:1.0.0", "apilib:1.0.0"))
        self.assertEqual(coverage(res["harmonized_sbom"]), "incomplete")

        # 2. Explicitly unresolved Maven <version/> baseline intake stays uncertain (NEVER complete)!
        s_ev = self.snapshot({"api/pom.xml": pom("api", [("apilib", "1.0.0")]).replace("<version>1.0.0</version>", "<version/>", 1)}, "r6-ev")
        b_ev = self.attach(resolved_bom("api:9.9.9", {"api:9.9.9": ["apilib:1.0.0"], "apilib:1.0.0": []}), s_ev, api, name="r6-ev-doc")
        res_ev = self.update(s_ev, s_ev, [b_ev], out="r6-ev-out")
        self.assertNotEqual(coverage(res_ev["harmonized_sbom"]), "complete")
        self.assertIn("root_identity_unverified", res_ev["slices"][f"{api};scope=runtime"]["doubts"])

        # 3. Baseline with mixed valid + escaping occurrence disables verbatim reuse and adds location_outside_repository doubt!
        esc_doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["apilib:1.0.0"], "apilib:1.0.0": []})
        esc_doc["components"][0]["evidence"] = {"occurrences": [{"location": "/pom.xml"}, {"location": "../outside"}]}
        b_esc = self.attach(esc_doc, base, api, name="r6-esc-doc", scan_root="api")
        res_esc = self.update(base, base, [b_esc], out="r6-esc-out")
        self.assertFalse(res_esc["verbatim_reuse"])
        self.assertNotEqual(coverage(res_esc["harmonized_sbom"]), "complete")
        self.assertIn("location_outside_repository", res_esc["slices"][f"{api};scope=runtime"]["doubts"])

    def test_manifest_and_installed_versions_must_agree_for_reuse(self) -> None:
        unit = "npm:web/package.json"
        report = resolved_bom("web:1.0.0", {"web:1.0.0": ["lib:1.2.0"], "lib:1.2.0": []}, NPM)
        manifest = package_json("web", {"lib": "1.2.0"})
        for installed, action in (("1.2.0", "carry_forward_unit"), ("2.0.0", "regenerate_unit")):
            with self.subTest(installed=installed):
                lock = json.loads(package_lock("web", {"lib": installed}))
                lock["packages"][""]["dependencies"]["lib"] = "^" + installed
                snapshot = self.snapshot({"web/package.json": manifest, "web/package-lock.json": json.dumps(lock)}, installed)
                item = self.attach(report, snapshot, unit)
                result = self.update(snapshot, snapshot, [item], {unit: report}, repo_root=self.repo)
                self.assertDecision(result, unit, action)
                self.assertEqual(self.calls, [] if installed == "1.2.0" else [unit])

    def test_colocated_exclusion_exclude_invalidation_and_npm_contradiction_carry_forward_r6_5_r6_6(self) -> None:
        # 1. Co-located src/go.mod + src/pom.xml + --exclude src/tools/main.go excludes Go in harmonizer!
        demo = HERE.parent / "sbom-pipeline" / "fixtures" / "polyglot-demo" / "cmd" / "orders"
        s_co = self.snapshot({
            "src/go.mod": (demo / "go.mod").read_bytes(),
            "src/go.sum": (demo / "go.sum").read_bytes(),
            "src/tools/main.go": (demo / "main.go").read_bytes(),
            "src/pom.xml": pom("api", [("lib", "1.0.0")]),
        }, "r6-h-coloc")
        res_co = self.update(s_co, s_co, [], out="r6-h-coloc-out", exclude_paths={"src/tools/main.go": "excluded go source"})
        self.assertEqual(self.calls, [])
        self.assertDecision(res_co, "go:src/go.mod", "exclude_by_policy")

        # 2. Toggling exclude_paths between base and head invalidates baseline reuse (exclude_paths_changed)!
        s_ex = self.snapshot({"api/pom.xml": pom("api", [("lib", "1.0.0")]), "other/x.jar": self.jar("x", "1.0.0")}, "r6-h-ex")
        a_doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["lib:1.0.0"], "lib:1.0.0": []})
        self.update(s_ex, s_ex, [], {"maven:api/pom.xml": result("t", a_doc, has_resolved_graph=True)}, out="r6-h-ex-b1", exclude_paths={"other/x.jar": "skip jar"})
        b1_snap, b1_items = H.baselines_from_bundle(self.dir / "r6-h-ex-b1")
        res_tog = self.update(b1_snap, s_ex, b1_items, {"maven:api/pom.xml": result("t", a_doc, has_resolved_graph=True), "other/x.jar": result("syft", syft_bom("x.jar", [("pkg:maven/org.example/x@1.0.0", "/x.jar")]), scope="all", scan_root="other")}, out="r6-h-ex-b2")
        self.assertDecision(res_tog, "maven:api/pom.xml", "regenerate_unit", "exclude_paths_changed")

        # 3. Exact-pin npm project with contradictory transitive lockfile refuses carry-forward (while valid control carries)!
        web_unit = "npm:web/package.json"
        w_doc = resolved_bom("w:1.0.0", {"w:1.0.0": ["lib:1.3.0"], "lib:1.3.0": []}, NPM)
        bad_lock = json.dumps({"name": "w", "version": "1.0.0", "lockfileVersion": 3, "packages": {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "1.3.0"}}, "node_modules/lib": {"version": "1.3.0", "dependencies": {"other": "^2.0.0"}}, "node_modules/other": {"version": "3.0.0"}}}) + "\n"
        s_bad_npm = self.snapshot({"web/package.json": package_json("w", {"lib": "1.3.0"}), "web/package-lock.json": bad_lock}, "r6-npm-bad")
        res_bad_cf = self.update(s_bad_npm, s_bad_npm, [self.attach(w_doc, s_bad_npm, web_unit, name="r6-w-bad")], {web_unit: result("t", w_doc, has_resolved_graph=True)}, out="r6-npm-bad-out", repo_root=self.repo)
        self.assertDecision(res_bad_cf, web_unit, "regenerate_unit", "moving_or_floating_version")

        ok_lock = json.dumps({"name": "w", "version": "1.0.0", "lockfileVersion": 3, "packages": {"": {"name": "w", "version": "1.0.0", "dependencies": {"lib": "1.3.0"}}, "node_modules/lib": {"version": "1.3.0", "dependencies": {"other": "^2.0.0"}}, "node_modules/other": {"version": "2.1.0"}}}) + "\n"
        s_ok_npm = self.snapshot({"web/package.json": package_json("w", {"lib": "1.3.0"}), "web/package-lock.json": ok_lock}, "r6-npm-ok")
        res_ok_cf = self.update(s_ok_npm, s_ok_npm, [self.attach(w_doc, s_ok_npm, web_unit, name="r6-w-ok")], {}, out="r6-npm-ok-out", repo_root=self.repo)
        self.assertDecision(res_ok_cf, web_unit, "carry_forward_unit")
        self.assertEqual(self.calls, [])

    def test_hierarchical_umbrella_metadata_component_vs_unowned_metadata_app(self) -> None:
        api, bill = "maven:api/pom.xml", "maven:billing/pom.xml"
        base_files = {"api/pom.xml": pom("api", [("apilib", "1.0.0")]), "billing/pom.xml": pom("billing", [("billlib", "1.0.0")])}
        base = self.snapshot(base_files, "hier-base")
        head_only_api = self.snapshot({"api/pom.xml": base_files["api/pom.xml"]}, "hier-head")
        api_doc = resolved_bom("api:1.0.0", {"api:1.0.0": ["apilib:1.0.0"], "apilib:1.0.0": []})
        bill_doc = resolved_bom("billing:1.0.0", {"billing:1.0.0": ["billlib:1.0.0"], "billlib:1.0.0": []})
        hier, roots = shared_report((api, api_doc), (bill, bill_doc))
        hier["metadata"] = {"component": {"type": "application", "name": "monorepo", "bom-ref": "monorepo"}}
        hier["dependencies"].append({"ref": "monorepo", "dependsOn": [roots[api], roots[bill]]})

        # 1. Clean hierarchical umbrella with all roots admitted -> verbatim reuse, zero gaps.
        item = self.attach(hier, base, api, bill, name="hier-clean", root_refs=roots)
        res_same = self.update(base, base, [item], out="hier-same")
        self.assertTrue(res_same["verbatim_reuse"])
        self.assertEqual(res_same["gaps"], [])
        self.assertEqual(self.calls, [])

        # 2. Removing billing at head retires billing cleanly and keeps complete coverage on api.
        res_ret = self.update(base, head_only_api, [item], out="hier-ret")
        self.assertFalse(res_ret["verbatim_reuse"])
        self.assertEqual(res_ret["gaps"], [])
        self.assertEqual(coverage(res_ret["harmonized_sbom"]), "complete")
        self.assertEqual(component_purls(res_ret["harmonized_sbom"]), purls("api:1.0.0", "apilib:1.0.0"))
        self.assertDecision(res_ret, bill, "retire_removed_unit")

        # 3. Negative controls: metadata.component with a PURL, without edges, or pointing to an unmapped root stays unowned.
        with_purl = json.loads(json.dumps(hier))
        with_purl["metadata"]["component"]["purl"] = "pkg:maven/org.example/extra-app@1.0.0"
        res_purl = self.update(base, base, [self.attach(with_purl, base, api, bill, name="hier-purl", root_refs=roots)], out="hier-purl-out")
        self.assertFalse(res_purl["verbatim_reuse"])
        self.assertIn("baseline_components_without_owner:1", res_purl["gaps"])

        no_edge = json.loads(json.dumps(hier))
        no_edge["dependencies"] = [d for d in no_edge["dependencies"] if d["ref"] != "monorepo"]
        res_noedge = self.update(base, base, [self.attach(no_edge, base, api, bill, name="hier-noedge", root_refs=roots)], out="hier-noedge-out")
        self.assertFalse(res_noedge["verbatim_reuse"])
        self.assertIn("baseline_components_without_owner:1", res_noedge["gaps"])

        res_unmapped = self.update(base, base, [self.attach(hier, base, api, name="hier-unmapped", root_refs={api: roots[api]})], out="hier-unmapped-out")
        self.assertFalse(res_unmapped["verbatim_reuse"])
        self.assertIn("baseline_components_without_owner:3", res_unmapped["gaps"])
        self.assertEqual(component_purls(res_unmapped["harmonized_sbom"]), purls("api:1.0.0", "apilib:1.0.0"))


if __name__ == "__main__":
    unittest.main()
