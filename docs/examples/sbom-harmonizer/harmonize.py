#!/usr/bin/env python3
"""Reference incremental SBOM update driven by saved dircue evidence.

One rule: keep a subject whole or replace it whole. A subject is a dircue
resolution unit or a standalone file in one scope and configuration. Upgrading
one package can change which versions its siblings use, so an old graph is never
patched with part of a new one.

An old report is reused only when the caller says which snapshot it came from,
dircue finds the subject unchanged since that snapshot, and the report agrees
with what the snapshot declares. Everything else is generated again. What cannot
be generated is listed as unresolved.

  python3 harmonize.py --base ../sbom-main --out ../sbom-pr --tool syft /path/to/checkout

Python 3.10+ standard library only.
"""
from __future__ import annotations

import argparse
from collections import Counter
from dataclasses import dataclass, field, replace
import json
from pathlib import Path
import sys
import tempfile
import time
from typing import Any, Callable, Iterable

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent / "sbom-pipeline"))

import orchestrate  # noqa: E402
from sbom_slices import (  # noqa: E402
    RECONCILE_LIMITS, ROOT, Assembled, Check, FingerprintCache, GeneratorResult, Slice, Subject, _collect_refs, _locations, _rebase, accept_report, assemble, audit_slices, bindings_for, compute_reachable, dircue_json,
    document_problems, foreign_paths, json_bytes, make_slice, population_gaps, reconcile, saved_context, settle,
    sha256_bytes, sha256_text, snapshot_units, unit_cache_key, unit_paths, validate_report,
)

FreshSliceResult = GeneratorResult
validate_fresh_cyclonedx = validate_report

# Called with ("regenerate_unit" or "scan_standalone_target", subject id, details). None means nothing could run.
FreshGeneratorCallback = Callable[[str, str, dict[str, Any]], "GeneratorResult | None"]


@dataclass
class BaselineAttachment:
    """A saved report and what its caller knows about it. Nothing here is guessed when it is missing."""

    path: Path
    unit_ids: list[str] = field(default_factory=list)
    member_ids: list[str] = field(default_factory=list)
    target_ids: list[str] = field(default_factory=list)
    # The bom-ref of each unit's root, by unit ID or member path. Needed when one report covers several units.
    root_refs: dict[str, str] = field(default_factory=dict)
    # Which source produced the report. Without one of these it cannot be reused.
    snapshot_sha256: str = ""
    source_tree: str = ""
    # "complete" is the caller's word that the generator resolved everything in scope. It is still checked.
    coverage: str = "unknown"
    scope: str = "runtime"
    framework: str = ""
    runtime: str = ""
    context_sha256: str = ""
    tool: str = "unknown"
    tool_version: str = "unknown"
    original_report_sha256: str = ""
    scan_root: str | None = None


def compare_saved_snapshots(binary: Path, base: Path, head: Path) -> dict[str, Any]:
    return dircue_json(binary, ["compare", "--json", str(base), str(head)])


def reconcile_saved_snapshot(binary: Path, snapshot: Path, attachments: list[tuple[str, Path]], bindings: Path | None = None) -> dict[str, Any]:
    return reconcile(binary, snapshot, attachments, bindings)


@dataclass
class _Baseline:
    """Slices taken from the saved reports, with every reason one may not be reused."""

    pieces: dict[str, Slice] = field(default_factory=dict)
    source: dict[str, BaselineAttachment] = field(default_factory=dict)
    refused: dict[str, list[str]] = field(default_factory=dict)  # by subject ID
    leftover: dict[int, list[str]] = field(default_factory=dict)  # components of an attachment that belong to no subject
    documents: dict[int, tuple[bytes, dict[str, Any]]] = field(default_factory=dict)

    def refuse(self, subject_ids: Iterable[str], reason: str) -> None:
        for subject_id in subject_ids:
            self.refused.setdefault(subject_id, []).append(reason)

    def for_subject(self, subject_id: str) -> list[Slice]:
        return [p for p in self.pieces.values() if p.subject.id == subject_id]


def _refs_in(component: dict[str, Any]) -> list[str]:
    """The component's own bom-ref and those of the components inside it."""
    refs: Counter[str] = Counter()
    _collect_refs(component, refs)
    return list(refs)


def _component_paths(component: dict[str, Any], scan_root: str | None) -> set[str]:
    return {p for p in (_rebase(loc, scan_root, "") for loc in _locations(component)) if p}


def _read_baselines(baselines: list[BaselineAttachment], snapshot: dict[str, Any], snapshot_sha: str) -> _Baseline:
    units = snapshot_units(snapshot)
    tree = ((snapshot.get("map") or {}).get("source") or {}).get("tree", "")
    files = {e["id"]: e["path"] for e in (snapshot.get("targets") or {}).get("entries") or [] if e["kind"] not in ("manifest", "container_definition") and not e.get("parent_archive")}
    found = _Baseline()
    duplicates: Counter[str] = Counter()

    for index, item in enumerate(baselines):
        ids = [*item.unit_ids, *item.target_ids]
        raw = item.path.read_bytes()
        doc, issues = validate_report(raw)
        if doc is None:
            found.refuse(ids, f"baseline_unusable:{','.join(issues)}")
            continue
        claims = [claimed == actual for claimed, actual in ((item.snapshot_sha256, snapshot_sha), (item.source_tree, tree)) if claimed]
        if not claims or not all(claims):
            found.refuse(ids, "baseline_source_not_proven" if not claims else "baseline_source_mismatch")
            continue
        unknown = [i for i in ids if i not in units and i not in files]
        found.refuse(unknown, "subject_not_in_base_snapshot")
        ids = [i for i in ids if i not in unknown]
        found.documents[index] = (raw, doc)
        meta_ref = ((doc.get("metadata") or {}).get("component") or {}).get("bom-ref", "")
        result = GeneratorResult(item.tool, item.tool_version, 0, scope=item.scope, has_resolved_graph=item.coverage == "complete", scan_root=item.scan_root)

        def add(subject: Subject, piece: Slice) -> None:
            duplicates[subject.key] += 1
            found.pieces[subject.key] = piece
            found.source[subject.key] = item

        def subject_of(subject_id: str) -> Subject:
            unit = units.get(subject_id)
            return Subject(subject_id, "unit" if unit else "target", tuple(sorted((unit or {}).get("members") or [])), item.scope, item.framework, item.runtime, item.context_sha256)

        def root_of(subject: Subject) -> str:
            return next((item.root_refs[name] for name in (subject.id, *subject.members) if name in item.root_refs), "")

        def paths_of(subject_id: str) -> tuple[set[str], set[str]]:
            return (unit_paths(units[subject_id]), foreign_paths(subject_id, units)) if subject_id in units else ({files[subject_id]}, set())

        if len(ids) == 1:
            # The whole report describes one subject, so nothing in it can be left behind.
            subject = subject_of(ids[0])
            expected, foreign = paths_of(ids[0])
            root = root_of(subject)
            add(subject, make_slice(subject, doc, replace(result, root_ref="" if root == meta_ref else root), report_sha256=item.original_report_sha256 or sha256_bytes(raw), expected_paths=expected, foreign_paths=foreign))
            continue

        # One report for several subjects: a subject owns what its root reaches and what is located in its files.
        edges = {e["ref"]: list(e.get("dependsOn") or []) for e in doc.get("dependencies") or []}
        roots = {c.get("bom-ref") for c in doc["components"]}
        by_ref = {ref: n for n, c in enumerate(doc["components"]) for ref in _refs_in(c)}
        located = [_component_paths(c, item.scan_root) for c in doc["components"]]

        def closure(starts: Iterable[str]) -> set[int]:
            return {by_ref[r] for r in compute_reachable(starts, edges) if r in by_ref}

        owned = closure(item.root_refs.values())
        for subject_id in [*ids, *(t for t in files if t not in ids)]:
            subject = subject_of(subject_id)
            expected, foreign = paths_of(subject_id)
            root = root_of(subject)
            mine = {n for n, paths in enumerate(located) if paths & expected}
            mine |= closure({root, *(r for n in mine for r in _refs_in(doc["components"][n]))})
            if subject.kind == "unit" and root not in roots:
                owned |= mine
                found.refuse([subject_id], "baseline_root_missing" if root else "baseline_root_unknown")
                continue
            if not mine:
                if subject_id in ids:
                    found.refuse([subject_id], "subject_absent_from_baseline")
                continue
            owned |= mine
            add(subject, make_slice(subject, doc, replace(result, root_ref=root), report_sha256=item.original_report_sha256 or sha256_bytes(raw), expected_paths=expected, foreign_paths=foreign, kept=mine))
        # Nothing in a shared report says which subject a service belongs to.
        rest = [c for n, c in enumerate(doc["components"]) if n not in owned] + list(doc.get("services") or [])
        found.leftover[index] = sorted(str(c.get("purl") or c.get("bom-ref") or c.get("name")) for c in rest)

    for key, count in duplicates.items():
        if count > 1:
            found.refuse([found.pieces[key].subject.id], "several_baselines_for_one_configuration")
    return found


def _changes_by_id(section: dict[str, Any], rows: str, ids: Iterable[str]) -> list[dict[str, Any]]:
    """One row per subject at either commit. A subject dircue did not compare is never taken as unchanged."""
    comparable = section.get("compatibility") == "comparable"
    found = {row["id"]: row if comparable else {**row, "status": "not_compared"} for row in section.get(rows) or []}
    for subject_id in ids:
        found.setdefault(subject_id, {"id": subject_id, "status": "not_compared"})
    return [found[subject_id] for subject_id in sorted(found)]


def _context_reasons(piece: Slice, base: dict[str, Any], head: dict[str, Any]) -> list[str]:
    """A report made in one build context cannot stand in for another, or for an unstated one."""
    claimed, before, after = piece.subject.context_sha256, saved_context(base, piece.subject), saved_context(head, piece.subject)
    if not claimed and not before and not after:
        return []
    return [] if claimed == before == after else ["context_differs_or_unproven"]


def harmonize(
    binary: Path,
    base_snapshot_path: Path,
    head_snapshot_path: Path,
    baselines: list[BaselineAttachment],
    out_dir: Path,
    invoke_fresh: FreshGeneratorCallback,
    *,
    freshness_ok: bool = True,
    exclude_paths: dict[str, str] | None = None,
    spec_version: str = "1.6",
    name: str = "repository",
    timestamp: str | None = None,
    cache_dir: Path | None = None,
    cache_tool: str = "",
    cache_tool_digest: str = "",
    freshness_bucket: str = "",
) -> dict[str, Any]:
    """Update saved SBOMs from the base snapshot to the head snapshot.

    `freshness_ok` is the caller's answer to a question local files cannot
    settle: could a floating version resolve differently today? `exclude_paths`
    must repeat what the full run left out.
    """
    started = time.monotonic()
    excluded = exclude_paths or {}
    out_dir.mkdir(parents=True, exist_ok=True)
    base, head = (json.loads(p.read_bytes()) for p in (base_snapshot_path, head_snapshot_path))
    head_sha = sha256_bytes(head_snapshot_path.read_bytes())
    changes = compare_saved_snapshots(binary, base_snapshot_path, head_snapshot_path)
    saved = _read_baselines(baselines, base, sha256_bytes(base_snapshot_path.read_bytes()))
    head_units = snapshot_units(head)
    base_files, head_files = ({e["id"]: e for e in (s.get("targets") or {}).get("entries") or []} for s in (base, head))

    decisions: list[dict[str, Any]] = []
    unresolved: list[dict[str, Any]] = []
    pieces: list[Slice] = []
    checks: dict[str, Check] = {}
    raw_reports: dict[str, bytes] = {}
    reused: set[str] = set()
    runs = avoided = 0
    gaps = population_gaps(head)
    # What the head snapshot saw in full proves by itself that something is gone.
    seen_all = {kind: not any(g.startswith(names) for g in gaps) for kind, names in (("units", ("unit_inventory", "manifests_omitted")), ("targets", ("target",)))}

    def decide(subject_id: str, action: str, reasons: Iterable[str], **more: Any) -> None:
        decisions.append({"subject_id": subject_id, "action": action, "reasons": sorted(set(reasons)), **more})

    def give_up(subject_id: str, reasons: Iterable[str], **more: Any) -> None:
        reasons = sorted(set(reasons))
        decide(subject_id, "disclose_unresolved", reasons, **more)
        unresolved.append({"subject_id": subject_id, "reason": ",".join(reasons), **more})
        gaps.append(f"unresolved:{more.get('path') or subject_id}")

    def exclude(subject_id: str, reason: str, **more: Any) -> None:
        decide(subject_id, "exclude_by_policy", [reason], **more)
        gaps.append(f"excluded_by_policy:{more.get('path') or subject_id}")

    def gone(subject_id: str, action: str, reason: str, proven: bool, **more: Any) -> None:
        if proven:
            decide(subject_id, action, [reason], **more)
        else:
            give_up(subject_id, ["not_in_an_incomplete_inventory"], **more)

    with tempfile.TemporaryDirectory(prefix="sbom-harmonize-") as scratch:
        work = Path(scratch)
        base_checks = audit_slices(binary, base_snapshot_path, list(saved.pieces.values()), work / "base")

        def reuse_reasons(subject_id: str, old: list[Slice]) -> list[str]:
            """Every reason the saved report may not stand for this subject at head."""
            reasons = list(saved.refused.get(subject_id, []))
            if not old and not reasons:
                reasons.append("no_baseline_for_subject")
            if not freshness_ok:
                reasons.append("baseline_freshness_expired")
            # A snapshot version can be published again without any file here changing.
            references = (head_units.get(subject_id) or {}).get("external_references") or []
            reasons += [f"moving_version:{r['value']}" for r in references if str(r.get("value")).endswith("-SNAPSHOT")]
            for piece in old:
                reasons += _context_reasons(piece, base, head)
                check = base_checks.get(piece.subject.key, Check())
                if check.missing or check.conflicts:
                    reasons.append("baseline_contradicts_its_snapshot")
            return reasons

        def reuse(old: list[Slice]) -> None:
            for piece in old:
                unit = head_units.get(piece.subject.id)
                if unit:
                    piece = replace(piece, subject=replace(piece.subject, members=tuple(sorted(unit.get("members") or []))))
                pieces.append(piece)
                reused.add(piece.subject.key)

        def generate(action: str, subject_id: str, old: list[Slice], details: dict[str, Any], subject_for: Callable[[GeneratorResult], Subject], doubts: Iterable[str] = (), **paths: Any) -> list[str]:
            """Replace the subject in every configuration it had. Return why that failed, if it did."""
            nonlocal runs
            wanted = [(p.subject.scope, p.subject.framework, p.subject.runtime) for p in old] or [("", "", "")]
            fresh: list[Slice] = []
            raw: dict[str, bytes] = {}
            for scope, framework, runtime in wanted:
                runs += 1
                result = invoke_fresh(action, subject_id, {**details, "scope": scope, "framework": framework, "runtime": runtime})
                if result is None:
                    return ["generator_unavailable"]
                result = replace(result, doubts=(*result.doubts, *doubts))
                piece, issues = accept_report(binary, head_snapshot_path, work / "fresh", subject_for(result), result, max_spec_version=spec_version, **paths)
                if piece is None:
                    return issues
                if any(p.subject.key == piece.subject.key for p in fresh):
                    return ["configuration_generated_twice"]
                raw[piece.report_sha256] = result.output_bytes
                fresh.append(piece)
            pieces.extend(fresh)
            raw_reports.update(raw)
            return []

        cache = FingerprintCache(cache_dir) if cache_dir is not None else None
        for change in _changes_by_id(changes.get("resolution_units") or {}, "units", [*head_units, *snapshot_units(base)]):
            unit_id, status, unit, old = change["id"], change["status"], head_units.get(change["id"]), saved.for_subject(change["id"])
            if unit is None:
                gone(unit_id, "retire_removed_unit", "unit_removed", seen_all["units"])
                continue
            if unit["root"] in excluded:
                exclude(unit_id, excluded[unit["root"]])
                continue
            reasons = reuse_reasons(unit_id, old)
            if status != "unchanged":
                delta = change.get("dependency_delta") or {}
                reasons += [f"unit_{status}", *(f"structural:{s['code']}" for s in delta.get("structural_changes") or [])]
            if not reasons:
                reuse(old)
                avoided += len(old)
                decide(unit_id, "carry_forward_unit", ["unit_unchanged"])
                continue
            # Check content-addressed fingerprint cache (works across branches and A->B->C jumps when fingerprint is complete).
            if cache is not None and freshness_ok and cache_tool:
                subj = orchestrate.subject_for_unit(head, unit)
                ck = unit_cache_key(
                    head, unit, tool=cache_tool, tool_digest=cache_tool_digest,
                    scope=subj.scope, framework=subj.framework, runtime=subj.runtime,
                    context_sha256=subj.context_sha256, freshness_bucket=freshness_bucket,
                )
                cached = cache.lookup(ck, subj, expected_paths=unit_paths(unit), foreign_paths=foreign_paths(unit_id, head_units), max_spec_version=spec_version) if ck else None
                if cached is not None:
                    c_check = audit_slices(binary, head_snapshot_path, [cached], work / "cache").get(subj.key, Check())
                    if not c_check.missing and not c_check.conflicts:
                        pieces.append(settle(cached, c_check))
                        avoided += 1
                        decide(unit_id, "cache_hit_unit", ["complete_fingerprint_cache_hit"])
                        continue
            failed = generate(
                "regenerate_unit", unit_id, old, {"unit": unit, "status": status, "reasons": reasons},
                lambda r, unit=unit: orchestrate.subject_for_unit(head, unit, r.scope, r.framework, r.runtime),
                expected_paths=unit_paths(unit), foreign_paths=foreign_paths(unit_id, head_units),
            )
            if failed:
                give_up(unit_id, [*reasons, *failed])
            else:
                decide(unit_id, "regenerate_unit", reasons)
                if cache is not None and freshness_ok:
                    for piece in pieces:
                        if piece.subject.id == unit_id:
                            ck = unit_cache_key(
                                head, unit, tool=piece.tool, tool_digest=cache_tool_digest or piece.tool_version,
                                scope=piece.subject.scope, framework=piece.subject.framework, runtime=piece.subject.runtime,
                                context_sha256=piece.subject.context_sha256, freshness_bucket=freshness_bucket,
                            )
                            if ck:
                                cache.store(ck, piece, spec_version=spec_version, timestamp=timestamp)

        settled = {d["subject_id"]: d["action"] for d in decisions}
        # Containing archives come first, so a nested file is covered only by a parent that was really handled.
        for change in sorted(_changes_by_id(changes.get("targets") or {}, "entries", [*head_files, *base_files]), key=lambda t: _depth(t["id"], head_files)):
            target_id, status, entry = change["id"], change["status"], head_files.get(change["id"])
            if entry is None:
                old_entry = base_files[target_id]
                if old_entry["kind"] not in ("manifest", "container_definition"):
                    gone(target_id, "remove_standalone_target", "target_removed", seen_all["targets"], path=old_entry["path"])
                continue
            path, kind = entry["path"], entry["kind"]
            if path in excluded and not entry.get("parent_archive"):
                exclude(target_id, excluded[path], path=path)
                continue
            owners = {a["unit_id"] for a in entry.get("associations") or [] if a.get("relation") == "local_input"} | {u for u, unit in head_units.items() if path in unit_paths(unit)}
            if kind == "manifest" and owners:
                continue  # already decided with its unit
            if entry.get("parent_archive"):
                parent = head_files.get(entry["parent_archive"], {})
                if parent.get("membership") != "complete" or settled.get(entry["parent_archive"]) not in ("carry_forward_standalone_target", "scan_standalone_target", "covered_by_parent_archive"):
                    give_up(target_id, ["parent_archive_not_fully_scanned"], path=path)
                else:
                    decide(target_id, "covered_by_parent_archive", ["parent_archive_scanned"], path=path)
                settled[target_id] = decisions[-1]["action"]
                continue
            if kind == "container_definition":
                give_up(target_id, ["container_context_unknown"], path=path)
                continue
            if kind == "manifest":
                give_up(target_id, ["unassigned_or_unmodeled_target"], path=path)
                continue
            old = saved.for_subject(target_id)
            reasons = reuse_reasons(target_id, old) + ([] if status == "unchanged" else [f"target_{status}"])
            if not reasons:
                reuse(old)
                avoided += len(old)
                decide(target_id, "carry_forward_standalone_target", ["target_bytes_unchanged"], path=path)
            else:
                failed = generate(
                    "scan_standalone_target", target_id, old, {"target": change, "path": path, "kind": kind, "status": status, "reasons": reasons},
                    lambda r, target_id=target_id: orchestrate.subject_for_target(head, target_id, r.scope), orchestrate.archive_doubts(entry), expected_paths={path},
                )
                if failed:
                    give_up(target_id, [*reasons, *failed], path=path)
                else:
                    decide(target_id, "scan_standalone_target", reasons, path=path)
            settled[target_id] = decisions[-1]["action"]

        named = {d.get("path") for d in decisions}
        for item in ((head.get("map") or {}).get("resolution_units") or {}).get("unassigned") or []:
            if item["path"] not in named:
                give_up(f"unassigned:{item['path']}", [item["reason"]], path=item["path"])

        # Components no subject owns may belong to something that changed. Neither keep nor drop them quietly.
        reused_from = {id(saved.source[key]) for key in reused}
        for index, names in saved.leftover.items():
            if id(baselines[index]) in reused_from:
                for component in names[:20]:
                    unresolved.append({"subject_id": component, "reason": "baseline_component_has_no_owner"})
                if names:
                    gaps.append(f"baseline_components_without_owner:{len(names)}")

        checks = audit_slices(binary, head_snapshot_path, pieces, work / "head")
        pieces = [settle(p, checks.get(p.subject.key, Check())) for p in pieces]

    out, rows_out = out_dir / "harmonized.cdx.json", out_dir / "bindings.json"
    # Nothing changed and the caller's one report covers everything, so its exact bytes are the answer.
    # A bundle's reports are combined as usual, so the result always has the shape of a full run.
    verbatim = len(baselines) == 1 and not baselines[0].original_report_sha256 and not runs and not gaps and reused == set(saved.pieces) and bool(reused)
    if verbatim:
        raw, doc = saved.documents[0]
        rows = []
        for piece in pieces:
            root = _original_root(baselines[0], doc, piece)
            for row in bindings_for(piece, sha256_bytes(raw), head_sha, "partial"):
                row.pop("root_ref_sha256", None)
                rows.append({**row, "root_ref_sha256": sha256_text(root)} if root else row)
        out.write_bytes(raw)
        rows_out.write_bytes(json_bytes(rows))
        final = Assembled(doc, raw, rows, reconcile(binary, head_snapshot_path, [("cyclonedx-json", out)], rows_out if rows else None, RECONCILE_LIMITS), [], document_problems(doc))
    else:
        final = assemble(binary, head_snapshot_path, pieces, gaps, out, rows_out, checks, spec_version=spec_version, name=name, timestamp=timestamp)
    (out_dir / "snapshot.json").write_bytes(head_snapshot_path.read_bytes())
    orchestrate.write_bundle(
        out_dir, head_sha, ((head.get("map") or {}).get("source") or {}).get("tree", ""), pieces, raw_reports, decisions, final, out.name,
        spec_version=spec_version, timestamp=timestamp, extra={},
    )
    return {
        "verbatim_reuse": verbatim,
        "decisions": decisions,
        "unresolved_cases": unresolved,
        "gaps": final.gaps,
        "harmonized_path": str(out),
        "harmonized_sha256": sha256_bytes(final.raw),
        "harmonized_sbom": final.doc,
        "slices": {p.subject.key: {"inventory": p.inventory, "graph": p.graph, "gaps": p.gaps, "doubts": p.doubts} for p in pieces},
        "problems": final.problems,
        "comparison": changes,
        "post_merge_reconciliation": final.reconciliation,
        "telemetry": {"generator_invocations": runs, "generator_calls_avoided": avoided, "elapsed_ms": round((time.monotonic() - started) * 1000, 2)},
    }


def _depth(target_id: str, entries: dict[str, dict[str, Any]]) -> int:
    parent = entries.get(target_id, {}).get("parent_archive")
    return 1 + _depth(parent, entries) if parent else 0


def _original_root(item: BaselineAttachment, doc: dict[str, Any], piece: Slice) -> str:
    """The root's bom-ref as the untouched document spells it, when one root can stand for the subject."""
    if piece.subject.kind != "unit" or len(piece.subject.members) != 1 or ROOT not in piece.dependencies:
        return ""
    named = next((item.root_refs[n] for n in (piece.subject.id, *piece.subject.members) if n in item.root_refs), "")
    return named or ((doc.get("metadata") or {}).get("component") or {}).get("bom-ref", "")


def baselines_from_bundle(directory: Path) -> tuple[Path, list[BaselineAttachment]]:
    """Load what orchestrate.py or an earlier harmonize.py run saved, checking every file's hash."""
    bundle = orchestrate.read_bundle(directory)
    return directory / bundle["snapshot"]["path"], [
        BaselineAttachment(
            path=directory / r["path"], unit_ids=[r["subject_id"]] if r["subject_kind"] == "unit" else [], target_ids=[r["subject_id"]] if r["subject_kind"] != "unit" else [],
            member_ids=r["members"], root_refs={r["subject_id"]: r["root_ref"]}, snapshot_sha256=bundle["snapshot"]["sha256"], coverage="complete" if r["caller_claims_resolved"] else "unknown",
            scope=r["scope"], framework=r["framework"], runtime=r["runtime"], context_sha256=r["context_sha256"], tool=r["tool"], tool_version=r["tool_version"], original_report_sha256=r["original_report_sha256"],
        )
        for r in bundle["reports"]
    ]


def pipeline_generator(binary: Path, snapshot_path: Path, descriptor: Path, caps: orchestrate.RunnerCapabilities, invoke: orchestrate.GeneratorCallback, work: Path, *, spec_version: str = "1.6") -> FreshGeneratorCallback:
    """Generate changed subjects with the pipeline's own tool choice, so both lanes use the same tools."""
    snapshot = json.loads(snapshot_path.read_bytes())
    planner = orchestrate.Planner(snapshot, orchestrate.route_snapshot(binary, snapshot_path, descriptor), caps, spec_version=spec_version)

    def generate(action: str, subject_id: str, details: dict[str, Any]) -> GeneratorResult | None:
        if action == "scan_standalone_target":
            return invoke("syft", subject_id, details["path"], "artifact", details["kind"]) if "syft" in caps.tools else None
        unit = planner.units[subject_id]

        def accept(result: GeneratorResult) -> tuple[Slice | None, list[str]]:
            subject = orchestrate.subject_for_unit(snapshot, unit, result.scope, result.framework, result.runtime)
            return accept_report(binary, snapshot_path, work, subject, result, expected_paths=unit_paths(unit), foreign_paths=foreign_paths(subject_id, planner.units), max_spec_version=spec_version)

        _, _, results = orchestrate.run_unit(planner, subject_id, invoke, accept)
        return results[-1] if results else None  # the last one was accepted, or shows why none was

    return generate


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Update saved CycloneDX SBOMs for the parts of a repository that changed.")
    orchestrate.add_generator_options(parser)
    parser.add_argument("--base", type=Path, required=True, help="bundle directory saved for the earlier commit")
    parser.add_argument("--rev", default="HEAD")
    parser.add_argument("--context-file", type=Path)
    parser.add_argument("--baseline-expired", action="store_true", help="generate everything again, for example because floating versions may have moved")
    parser.add_argument("repository", type=Path)
    args = parser.parse_args(argv)
    binary, caps, options = orchestrate.generator_options(args)
    orchestrate.ensure_disjoint_output(args.repository, args.out)
    orchestrate.ensure_disjoint_output(args.base, args.out)
    base_snapshot, baselines = baselines_from_bundle(args.base)
    with tempfile.TemporaryDirectory(prefix="sbom-head-", ignore_cleanup_errors=True) as scratch:
        work = Path(scratch)
        head = work / "head.json"
        snapshot, _, _ = orchestrate.capture_snapshot(binary, args.repository, head, rev=args.rev, context_file=args.context_file)
        invoke = orchestrate.CommandRunner(args.repository, snapshot, args.descriptor, work / "runs", **options)
        result = harmonize(
            binary, base_snapshot, head, baselines, args.out, pipeline_generator(binary, head, args.descriptor, caps, invoke, work / "audit"),
            freshness_ok=not args.baseline_expired, exclude_paths=caps.exclude_paths, spec_version=args.spec_version,
            name=args.name, timestamp=args.timestamp, cache_dir=args.cache_dir, freshness_bucket=args.freshness_bucket,
        )
    actions = Counter(d["action"] for d in result["decisions"])
    return orchestrate.report_and_exit_code(result["harmonized_sbom"], {"decisions": dict(actions), "unresolved": result["gaps"], "sbom": result["harmonized_path"]}, args.require_complete)


if __name__ == "__main__":
    sys.exit(main())
