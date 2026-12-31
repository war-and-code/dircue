#!/usr/bin/env python3
"""Reference incremental SBOM update driven by saved dircue evidence.

One rule: keep a subject whole or replace it whole. A subject is a dircue
resolution unit or a standalone file in one scope and configuration. Upgrading
one package can change which versions its siblings use, so an old graph is never
patched with part of a new one.

An old report is reused only when the caller says which snapshot it came from,
dircue finds the subject unchanged since that snapshot, build contexts and tool
identity match, and the report agrees with what the snapshot declares.
Everything else is resolved from a verified complete-fingerprint cache or
generated again. What cannot be generated is listed as unresolved.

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
    RECONCILE_LIMITS, ROOT, Assembled, Check, FingerprintCache, GeneratorResult, Slice, Subject, _collect_refs, _locations,
    _rebase, accept_report, assemble, audit_slices, bindings_for, compute_reachable, dircue_json, document_problems,
    expected_root_identities, foreign_paths, has_moving_version, json_bytes, make_slice, population_gaps, reconcile,
    saved_contexts, settle, sha256_bytes, sha256_text, snapshot_units, unit_cache_key, unit_paths, validate_report,
)

FreshSliceResult = GeneratorResult
validate_fresh_cyclonedx = validate_report

# Called with ("regenerate_unit" or "scan_standalone_target", subject id, details). None means nothing could run.
FreshGeneratorCallback = Callable[[str, str, dict[str, Any]], "GeneratorResult | None"]
CacheCandidatesCallback = Callable[[dict[str, Any]], list[tuple[str, str, tuple[str, ...], str]]]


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
    member_contexts: tuple[tuple[str, str], ...] = ()
    tool: str = "unknown"
    tool_version: str = "unknown"
    original_report_sha256: str = ""
    original_report_bytes: bytes | None = None
    generation_record: dict[str, Any] = field(default_factory=dict)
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
    raw_originals: dict[str, bytes] = field(default_factory=dict)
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


def _resolve_attachment_ids(item: BaselineAttachment, units: dict[str, dict[str, Any]]) -> tuple[list[str], list[tuple[str, str]]]:
    """Resolve unit_ids, target_ids, and unambiguous member_ids without ignoring mismatched member lists."""
    ids = [*item.unit_ids, *item.target_ids]
    errors: list[tuple[str, str]] = []
    if item.member_ids:
        member_to_units: dict[str, list[str]] = {}
        for uid, unit in units.items():
            for member in unit.get("members") or []:
                member_to_units.setdefault(member, []).append(uid)
        if not item.unit_ids:
            resolved_units: set[str] = set()
            for m in item.member_ids:
                owners = member_to_units.get(m, [])
                if len(owners) == 1:
                    resolved_units.add(owners[0])
                elif not owners:
                    errors.append((m, "member_not_in_base_snapshot"))
                else:
                    errors.append((m, "member_unit_ambiguous"))
            ids = [*sorted(resolved_units), *ids]
        else:
            known_members = {m for uid in item.unit_ids if uid in units for m in units[uid].get("members") or []}
            bad = [m for m in item.member_ids if m not in known_members]
            if bad:
                for uid in item.unit_ids:
                    errors.append((uid, "baseline_member_list_mismatch"))
    return ids, errors


def _read_baselines(baselines: list[BaselineAttachment], snapshot: dict[str, Any], snapshot_sha: str) -> _Baseline:
    units = snapshot_units(snapshot)
    tree = ((snapshot.get("map") or {}).get("source") or {}).get("tree", "")
    files = {e["id"]: e["path"] for e in (snapshot.get("targets") or {}).get("entries") or [] if e["kind"] not in ("manifest", "container_definition") and not e.get("parent_archive")}
    found = _Baseline()
    duplicates: Counter[str] = Counter()

    for index, item in enumerate(baselines):
        ids, member_errors = _resolve_attachment_ids(item, units)
        for sid, reason in member_errors:
            found.refuse([sid], reason)
        raw = item.path.read_bytes()
        doc, issues = validate_report(raw)
        if doc is None:
            found.refuse(ids, f"baseline_unusable:{','.join(issues)}")
            continue
        claims = [claimed == actual for claimed, actual in ((item.snapshot_sha256, snapshot_sha), (item.source_tree, tree)) if claimed]
        if not claims or not all(claims):
            found.refuse(ids, "baseline_source_not_proven" if not claims else "baseline_source_mismatch")
            continue
        if member_errors:
            continue
        unknown = [i for i in ids if i not in units and i not in files]
        found.refuse(unknown, "subject_not_in_base_snapshot")
        ids = [i for i in ids if i not in unknown]
        found.documents[index] = (raw, doc)
        meta_ref = ((doc.get("metadata") or {}).get("component") or {}).get("bom-ref", "")
        all_refs: Counter[str] = Counter()
        _collect_refs([doc.get("metadata") or {}, doc.get("components") or [], doc.get("services") or []], all_refs)
        gen_rec = dict(item.generation_record or {})
        gen_rec.setdefault("origin_snapshot_sha256", item.snapshot_sha256 or snapshot_sha)
        gen_rec.setdefault("origin_source_tree", item.source_tree or tree)
        gen_rec.setdefault("tool", item.tool)
        gen_rec.setdefault("tool_version", item.tool_version)
        result = GeneratorResult(
            item.tool, item.tool_version, 0, scope=item.scope, has_resolved_graph=item.coverage == "complete",
            framework=item.framework, runtime=item.runtime, scan_root=item.scan_root,
            tool_digest=str(gen_rec.get("tool_digest") or ""),
            normalized_argv=tuple(gen_rec.get("normalized_argv") or ()),
            osv_setup=str(gen_rec.get("osv_setup") or ""),
        )

        def add(subject: Subject, piece: Slice) -> None:
            duplicates[subject.key] += 1
            found.pieces[subject.key] = piece
            found.source[subject.key] = item
            if item.original_report_bytes is not None:
                found.raw_originals[piece.report_sha256] = item.original_report_bytes
            elif not item.original_report_sha256:
                found.raw_originals[piece.report_sha256] = raw

        def subject_of(subject_id: str) -> Subject:
            unit = units.get(subject_id)
            return Subject(
                subject_id, "unit" if unit else "target",
                tuple(sorted((unit or {}).get("members") or [])),
                item.scope, item.framework, item.runtime, item.context_sha256, tuple(sorted(item.member_contexts)),
            )

        def root_of(subject: Subject) -> str:
            return next((item.root_refs[name] for name in (subject.id, *subject.members) if name in item.root_refs), "")

        def paths_of(subject_id: str) -> tuple[set[str], set[str]]:
            return (unit_paths(units[subject_id], snapshot), foreign_paths(subject_id, units, snapshot)) if subject_id in units else ({files[subject_id]}, set())

        if len(ids) == 1:
            subject = subject_of(ids[0])
            expected, foreign = paths_of(ids[0])
            root = root_of(subject)
            if root and root not in all_refs:
                found.refuse([ids[0]], "baseline_root_missing")
                continue
            orig_sha = item.original_report_sha256 or sha256_bytes(raw)
            gen_rec.setdefault("original_report_sha256", orig_sha)
            add(subject, make_slice(
                subject, doc, replace(result, root_ref="" if root == meta_ref else root),
                report_sha256=orig_sha, expected_paths=expected, foreign_paths=foreign, provenance=gen_rec,
            ))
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
            orig_sha = item.original_report_sha256 or sha256_bytes(raw)
            gen_rec_copy = {**gen_rec, "original_report_sha256": orig_sha}
            add(subject, make_slice(
                subject, doc, replace(result, root_ref=root),
                report_sha256=orig_sha, expected_paths=expected, foreign_paths=foreign, kept=mine, provenance=gen_rec_copy,
            ))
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
    """Compare unit context AND all member contexts across claimed, base, and head."""
    base_unit, base_members = saved_contexts(base, piece.subject)
    head_unit, head_members = saved_contexts(head, piece.subject)
    claimed_unit = piece.subject.context_sha256
    claimed_members = tuple(sorted(piece.subject.member_contexts))
    # Backward compatibility: single-member legacy baselines may only populate context_sha256.
    if not claimed_members and claimed_unit and len(base_members) == 1 and not base_unit and base_members[0][1] == claimed_unit:
        claimed_members = base_members
        claimed_unit = ""
    if (claimed_unit, claimed_members) == (base_unit, base_members) == (head_unit, head_members):
        return []
    return ["context_differs_or_unproven"]


def _nested_target_snapshot(snapshot: dict[str, Any], unit: dict[str, Any]) -> list[tuple[str, str]]:
    """Identities of independently tracked standalone targets inside a unit's directory."""
    out = []
    for entry in orchestrate.nested_standalone_targets(snapshot, unit):
        ident = entry.get("identity") or {}
        dig = ident.get("sha256") if ident.get("status") == "complete" else f"unverified:{ident.get('status') or 'unknown'}"
        out.append((entry["path"], str(dig)))
    return out


def _producer_stronger_than_evaluated(doc: dict[str, Any], pieces: list[Slice]) -> bool:
    """Whether the untouched producer document asserts complete when our evaluation is weaker."""
    for comp in doc.get("compositions") or []:
        if comp.get("aggregate") == "complete":
            if any(p.inventory != "complete" or p.graph != "complete" for p in pieces):
                return True
    return False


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
    cache_read_only: bool = False,
    cache_tool: str = "",
    cache_tool_digest: str = "",
    cache_candidates: CacheCandidatesCallback | None = None,
    expected_tool_identities: Callable[[dict[str, Any], Slice], tuple[str, str, str, tuple[str, ...], str] | None] | None = None,
    freshness_bucket: str = "",
    repo_root: Path | None = None,
    require_empty_out: bool = False,
    attempt_counter: Callable[[], int] | None = None,
) -> dict[str, Any]:
    """Update saved SBOMs from the base snapshot to the head snapshot.

    `freshness_ok` is the caller's answer to a question local files cannot
    settle: could a floating version resolve differently today? `exclude_paths`
    must repeat what the full run left out.
    """
    started = time.monotonic()
    if require_empty_out and out_dir.exists() and any(out_dir.iterdir()):
        raise ValueError("output directory must be empty so stale subject files cannot survive")
    excluded = exclude_paths or {}
    out_dir.mkdir(parents=True, exist_ok=True)
    base, head = (json.loads(p.read_bytes()) for p in (base_snapshot_path, head_snapshot_path))
    head_sha = sha256_bytes(head_snapshot_path.read_bytes())
    head_tree = ((head.get("map") or {}).get("source") or {}).get("tree", "")
    changes = compare_saved_snapshots(binary, base_snapshot_path, head_snapshot_path)
    saved = _read_baselines(baselines, base, sha256_bytes(base_snapshot_path.read_bytes()))
    base_units, head_units = snapshot_units(base), snapshot_units(head)
    base_files, head_files = ({e["id"]: e for e in (s.get("targets") or {}).get("entries") or []} for s in (base, head))

    decisions: list[dict[str, Any]] = []
    unresolved: list[dict[str, Any]] = []
    pieces: list[Slice] = []
    checks: dict[str, Check] = {}
    raw_reports: dict[str, bytes] = {}
    reused: set[str] = set()
    target_slices: dict[str, Slice] = {}
    runs = avoided = 0
    retired_or_removed = False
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
        nonlocal retired_or_removed
        retired_or_removed = True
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
            head_unit = head_units.get(subject_id)
            if head_unit is not None:
                for ref in head_unit.get("external_references") or []:
                    val = str(ref.get("value") or "")
                    if val.endswith("-SNAPSHOT"):
                        reasons.append(f"moving_version:{val}")
                if has_moving_version(head_unit, head):
                    reasons.append("moving_or_floating_version")
            # If any loose standalone target inside a unit directory changed/was added/deleted, directory-scanned unit
            # baselines cannot be assumed free of that artifact unless already proven excluded.
            if head_unit is not None and subject_id in base_units:
                if _nested_target_snapshot(base, base_units[subject_id]) != _nested_target_snapshot(head, head_unit):
                    if any(p.tool in ("syft", "cdxgen", "unknown") or not p.provenance.get("normalized_argv") for p in old):
                        reasons.append("nested_standalone_target_changed")
            for piece in old:
                if piece.spec_version > spec_version:
                    reasons.append("baseline_spec_newer_than_target_spec")
                reasons += _context_reasons(piece, base, head)
                if freshness_bucket:
                    old_bucket = str(piece.provenance.get("freshness_bucket") or "")
                    if old_bucket and old_bucket != freshness_bucket:
                        reasons.append("freshness_bucket_changed")
                # Check source-reading generators (e.g., cyclonedx-gomod) against unit folder Git tree OID.
                if head_unit is not None and orchestrate.TOOLS.get(piece.tool, orchestrate._UNKNOWN_TOOL).reads_source_files and repo_root is not None:
                    old_extras = dict(piece.provenance.get("extra_input_digests") or ())
                    cur_tree = orchestrate.unit_git_tree_oid(repo_root, head, head_unit["root"])
                    if cur_tree and old_extras.get("unit_git_tree") != cur_tree:
                        reasons.append("unit_source_tree_changed")
                # Check whether the SAME generator upgraded or changed binary/args/setup since baseline.
                # Do not discard a stronger authoritative default-branch baseline just because a lighter PR runner lacks it.
                if head_unit is not None and expected_tool_identities is not None:
                    exp = expected_tool_identities(head_unit, piece)
                    if exp is not None:
                        exp_tool, exp_ver, exp_digest, exp_argv, exp_setup = exp
                        old_digest = str(piece.provenance.get("tool_digest") or "")
                        old_argv = tuple(piece.provenance.get("normalized_argv") or ())
                        old_setup = str(piece.provenance.get("osv_setup") or "")
                        if piece.tool == exp_tool:
                            if exp_ver and piece.tool_version != exp_ver:
                                reasons.append("generator_upgraded_or_changed")
                            elif exp_digest and old_digest and old_digest != exp_digest:
                                reasons.append("generator_binary_changed")
                            elif exp_argv and old_argv and old_argv != exp_argv:
                                reasons.append("generator_arguments_changed")
                            elif exp_setup != old_setup:
                                reasons.append("generator_setup_changed")
                check = base_checks.get(piece.subject.key, Check())
                if check.missing or check.conflicts or check.root_missing or check.context_mismatch:
                    reasons.append("baseline_contradicts_its_snapshot")
            return reasons

        def reuse(old: list[Slice]) -> None:
            for piece in old:
                unit = head_units.get(piece.subject.id)
                if unit:
                    subj = replace(piece.subject, members=tuple(sorted(unit.get("members") or [])))
                    unit_ctx, member_ctxs = saved_contexts(head, subj)
                    piece = replace(piece, subject=replace(subj, context_sha256=unit_ctx, member_contexts=member_ctxs))
                pieces.append(piece)
                reused.add(piece.subject.key)
                if piece.subject.kind != "unit":
                    target_slices[piece.subject.id] = piece
                if piece.report_sha256 in saved.raw_originals:
                    raw_reports[piece.report_sha256] = saved.raw_originals[piece.report_sha256]

        def generate(
            action: str,
            subject_id: str,
            old: list[Slice],
            details: dict[str, Any],
            subject_for: Callable[[GeneratorResult], Subject],
            doubts: Iterable[str] = (),
            *,
            expected_paths: Iterable[str],
            foreign_paths: Iterable[str] = (),
            expected_roots: set[tuple[str, str]] | None = None,
        ) -> tuple[list[Slice], list[tuple[str, list[str]]]]:
            """Replace the subject across all its configurations, retaining independent successes."""
            nonlocal runs
            wanted = [(p.subject.scope, p.subject.framework, p.subject.runtime) for p in old] or [("", "", "")]
            fresh: list[Slice] = []
            failures: list[tuple[str, list[str]]] = []
            for scope, framework, runtime in wanted:
                before_attempts = attempt_counter() if attempt_counter else None
                result = invoke_fresh(action, subject_id, {**details, "scope": scope, "framework": framework, "runtime": runtime})
                if attempt_counter is not None and before_attempts is not None:
                    delta = attempt_counter() - before_attempts
                    runs += delta if delta > 0 else (1 if result is not None else 0)
                else:
                    runs += 1
                cfg_label = ";".join(x for x in (subject_id, f"framework={framework}" if framework else "", f"runtime={runtime}" if runtime else "") if x)
                if result is None:
                    failures.append((cfg_label, ["generator_unavailable"]))
                    continue
                if scope and result.scope != scope:
                    failures.append((cfg_label, ["scope_mismatch"]))
                    continue
                if framework and result.framework != framework:
                    failures.append((cfg_label, ["framework_mismatch"]))
                    continue
                if runtime and result.runtime != runtime:
                    failures.append((cfg_label, ["runtime_mismatch"]))
                    continue
                result = replace(result, doubts=(*result.doubts, *doubts))
                extras = orchestrate.unit_extra_input_digests(repo_root, head, head_units[subject_id], result.tool) if subject_id in head_units else []
                prov = {
                    "origin_snapshot_sha256": head_sha,
                    "origin_source_tree": head_tree,
                    "tool_digest": result.tool_digest,
                    "normalized_argv": list(result.normalized_argv),
                    "osv_setup": result.osv_setup,
                    "extra_input_digests": [list(p) for p in extras],
                    "freshness_bucket": freshness_bucket,
                }
                piece, issues = accept_report(
                    binary, head_snapshot_path, work / "fresh", subject_for(result), result,
                    expected_paths=expected_paths, foreign_paths=foreign_paths, max_spec_version=spec_version,
                    expected_roots=expected_roots, provenance=prov,
                )
                if piece is None:
                    failures.append((cfg_label, issues))
                    continue
                if any(p.subject.key == piece.subject.key for p in fresh):
                    failures.append((cfg_label, ["configuration_generated_twice"]))
                    continue
                raw_reports[piece.report_sha256] = result.output_bytes
                fresh.append(piece)
            pieces.extend(fresh)
            return fresh, failures

        cache = FingerprintCache(cache_dir, read_only=cache_read_only) if cache_dir is not None else None
        for change in _changes_by_id(changes.get("resolution_units") or {}, "units", [*head_units, *base_units]):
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

            # Content-addressed fingerprint cache lookup in planner order (works across branches and A->B->C reverts).
            cache_hit = False
            if cache is not None and freshness_ok:
                candidates = cache_candidates(unit) if cache_candidates is not None else ([(cache_tool, cache_tool_digest, (), "")] if cache_tool and cache_tool_digest else [])
                wanted_cfgs = [(p.subject.scope, p.subject.framework, p.subject.runtime) for p in old] or [(None, "", "")]
                exp_paths = unit_paths(unit, head)
                for_paths = foreign_paths(unit_id, head_units, head)
                for tool_name, tdigest, norm_argv, osv_setup in candidates:
                    if not tool_name or not tdigest:
                        continue
                    hit_slices: list[Slice] = []
                    extras = orchestrate.unit_extra_input_digests(repo_root, head, unit, tool_name)
                    for cfg_scope, cfg_fw, cfg_rt in wanted_cfgs:
                        subj = orchestrate.subject_for_unit(head, unit, cfg_scope, cfg_fw, cfg_rt)
                        ck = unit_cache_key(
                            head, unit, tool=tool_name, tool_digest=tdigest,
                            normalized_argv=norm_argv, osv_setup=osv_setup,
                            scope=subj.scope, framework=subj.framework, runtime=subj.runtime,
                            context_sha256=subj.context_sha256, member_contexts=subj.member_contexts,
                            extra_input_digests=extras, freshness_bucket=freshness_bucket,
                        )
                        if not ck:
                            break
                        cached = cache.lookup(
                            ck, subj, expected_paths=exp_paths, foreign_paths=for_paths, max_spec_version=spec_version,
                            expected_tool=tool_name, expected_tool_digest=tdigest, expected_argv=norm_argv if norm_argv else None,
                            expected_osv_setup=osv_setup, expected_freshness_bucket=freshness_bucket,
                        )
                        if cached is None:
                            break
                        c_check = audit_slices(binary, head_snapshot_path, [cached], work / "cache").get(subj.key, Check())
                        if c_check.missing or c_check.conflicts or c_check.root_missing or c_check.context_mismatch:
                            break
                        hit_slices.append(settle(cached, c_check))
                    if len(hit_slices) == len(wanted_cfgs):
                        pieces.extend(hit_slices)
                        avoided += len(hit_slices)
                        decide(unit_id, "cache_hit_unit", ["complete_fingerprint_cache_hit"])
                        cache_hit = True
                        break
            if cache_hit:
                continue

            fresh_slices, failures = generate(
                "regenerate_unit", unit_id, old, {"unit": unit, "status": status, "reasons": reasons},
                lambda r, unit=unit: orchestrate.subject_for_unit(head, unit, r.scope, r.framework, r.runtime),
                expected_paths=unit_paths(unit, head), foreign_paths=foreign_paths(unit_id, head_units, head),
                expected_roots=expected_root_identities(head, unit),
            )
            if fresh_slices:
                decide(unit_id, "regenerate_unit", reasons)
                if cache is not None and not cache.read_only and freshness_ok:
                    for piece in fresh_slices:
                        tdigest = piece.provenance.get("tool_digest") or cache_tool_digest
                        norm_argv = tuple(piece.provenance.get("normalized_argv") or ())
                        osv_setup = str(piece.provenance.get("osv_setup") or "")
                        extras = orchestrate.unit_extra_input_digests(repo_root, head, unit, piece.tool)
                        ck = unit_cache_key(
                            head, unit, tool=piece.tool, tool_digest=tdigest,
                            normalized_argv=norm_argv, osv_setup=osv_setup,
                            scope=piece.subject.scope, framework=piece.subject.framework, runtime=piece.subject.runtime,
                            context_sha256=piece.subject.context_sha256, member_contexts=piece.subject.member_contexts,
                            extra_input_digests=extras, freshness_bucket=freshness_bucket,
                        )
                        if ck:
                            cache.store(
                                ck, piece, spec_version=spec_version, timestamp=timestamp,
                                tool_digest=tdigest, normalized_argv=norm_argv, osv_setup=osv_setup, freshness_bucket=freshness_bucket,
                            )
            for cfg_label, errs in failures:
                give_up(cfg_label if fresh_slices else unit_id, [*reasons, *errs])

        settled = {d["subject_id"]: d["action"] for d in decisions}
        # Containing archives come first, so a nested file is covered only when the parent archive succeeded,
        # had complete enumeration, AND its SBOM actually contains evidence of that child entry.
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
            owners = {a["unit_id"] for a in entry.get("associations") or [] if a.get("relation") == "local_input"} | {u for u, unit in head_units.items() if path in unit_paths(unit, head)}
            if kind == "manifest" and owners:
                continue  # already decided with its unit
            if entry.get("parent_archive"):
                parent_id = entry["parent_archive"]
                parent = head_files.get(parent_id, {})
                parent_ok = parent.get("membership") == "complete" and settled.get(parent_id) in ("carry_forward_standalone_target", "scan_standalone_target", "covered_by_parent_archive")
                child_evidenced = parent_ok and orchestrate._parent_slice_has_child_evidence(target_slices.get(parent_id), entry, parent)
                if not child_evidenced:
                    reason = "parent_report_lacks_child_evidence" if parent_ok else "parent_archive_not_fully_scanned"
                    give_up(target_id, [reason], path=path)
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
                fresh_slices, failures = generate(
                    "scan_standalone_target", target_id, old, {"target": change, "path": path, "kind": kind, "status": status, "reasons": reasons},
                    lambda r, target_id=target_id: orchestrate.subject_for_target(head, target_id, r.scope),
                    orchestrate.archive_doubts(entry), expected_paths={path},
                )
                if fresh_slices:
                    target_slices[target_id] = fresh_slices[0]
                    decide(target_id, "scan_standalone_target", reasons, path=path)
                for _, errs in failures:
                    give_up(target_id, [*reasons, *errs], path=path)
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
    # Verbatim reuse requires that EVERY subject and component of the single original baseline is positively accounted
    # for, unchanged, not retired/refused/unowned, compatible with spec_version, and not overstated by the producer.
    can_verbatim = (
        len(baselines) == 1
        and not baselines[0].original_report_sha256
        and 0 in saved.documents
        and not runs
        and not gaps
        and not saved.refused
        and not any(saved.leftover.values())
        and not retired_or_removed
        and reused == set(saved.pieces)
        and bool(reused)
        and saved.documents[0][1].get("specVersion", "1.6") <= spec_version
        and not _producer_stronger_than_evaluated(saved.documents[0][1], pieces)
    )
    verbatim = False
    if can_verbatim:
        raw, doc = saved.documents[0]
        rows = []
        for piece in pieces:
            root = _original_root(baselines[0], doc, piece)
            for row in bindings_for(piece, sha256_bytes(raw), head_sha, "complete" if piece.inventory == piece.graph == "complete" else "partial"):
                row.pop("root_ref_sha256", None)
                rows.append({**row, "root_ref_sha256": sha256_text(root)} if root else row)
        out.write_bytes(raw)
        rows_out.write_bytes(json_bytes(rows))
        v_rec = reconcile(binary, head_snapshot_path, [("cyclonedx-json", out)], rows_out if rows else None, RECONCILE_LIMITS)
        v_rep = v_rec["reports"][0]
        v_probs = document_problems(doc)
        v_bad = bool(v_probs) or bool(v_rep.get("conflicting_identities")) or any(
            b.get("root_status") in ("missing", "ambiguous") or b.get("context_status") == "mismatch"
            for b in v_rep.get("bindings") or []
        )
        if not v_bad:
            verbatim = True
            final = Assembled(doc, raw, rows, v_rec, [], v_probs)
    if not verbatim:
        final = assemble(binary, head_snapshot_path, pieces, gaps, out, rows_out, checks, spec_version=spec_version, name=name, timestamp=timestamp)
    (out_dir / "snapshot.json").write_bytes(head_snapshot_path.read_bytes())
    orchestrate.write_bundle(
        out_dir, head_sha, head_tree, pieces, raw_reports, decisions, final, out.name,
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
    """Load what orchestrate.py or an earlier harmonize.py run saved, checking every file and raw original hash."""
    bundle = orchestrate.read_bundle(directory)
    attachments: list[BaselineAttachment] = []
    for r in bundle["reports"]:
        orig_path = r.get("original_report_path") or (r.get("generation_record") or {}).get("original_report_path") or ""
        orig_bytes = (directory / orig_path).read_bytes() if orig_path and (directory / orig_path).is_file() else None
        attachments.append(BaselineAttachment(
            path=directory / r["path"],
            unit_ids=[r["subject_id"]] if r["subject_kind"] == "unit" else [],
            target_ids=[r["subject_id"]] if r["subject_kind"] != "unit" else [],
            member_ids=r["members"],
            root_refs={r["subject_id"]: r["root_ref"]},
            snapshot_sha256=bundle["snapshot"]["sha256"],
            source_tree=bundle.get("source_tree", ""),
            coverage="complete" if r["caller_claims_resolved"] else "unknown",
            scope=r["scope"],
            framework=r["framework"],
            runtime=r["runtime"],
            context_sha256=r["context_sha256"],
            member_contexts=tuple(tuple(p) for p in r.get("member_contexts") or ()),
            tool=r["tool"],
            tool_version=r["tool_version"],
            original_report_sha256=r["original_report_sha256"],
            original_report_bytes=orig_bytes,
            generation_record=dict(r.get("generation_record") or {}),
        ))
    return directory / bundle["snapshot"]["path"], attachments


def pipeline_generator(
    binary: Path,
    snapshot_path: Path,
    descriptor: Path,
    caps: orchestrate.RunnerCapabilities,
    invoke: orchestrate.GeneratorCallback,
    work: Path,
    *,
    spec_version: str = "1.6",
    routes: dict[str, Any] | None = None,
) -> FreshGeneratorCallback:
    """Generate changed subjects with the pipeline's own tool choice, so both lanes use the same tools."""
    snapshot = json.loads(snapshot_path.read_bytes())
    resolved_routes = routes if routes is not None else orchestrate.route_snapshot(binary, snapshot_path, descriptor)
    planner = orchestrate.Planner(snapshot, resolved_routes, caps, spec_version=spec_version)

    def generate(action: str, subject_id: str, details: dict[str, Any]) -> GeneratorResult | None:
        if action == "scan_standalone_target":
            return invoke("syft", subject_id, details["path"], "artifact", details["kind"]) if "syft" in caps.tools else None
        unit = planner.units[subject_id]

        def accept(result: GeneratorResult) -> tuple[Slice | None, list[str]]:
            subject = orchestrate.subject_for_unit(snapshot, unit, result.scope, result.framework, result.runtime)
            return accept_report(
                binary, snapshot_path, work, subject, result,
                expected_paths=unit_paths(unit, snapshot), foreign_paths=foreign_paths(subject_id, planner.units, snapshot),
                max_spec_version=spec_version, expected_roots=expected_root_identities(snapshot, unit),
            )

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
    other_paths = [args.base, *([args.cache_dir] if args.cache_dir is not None else [])]
    orchestrate.ensure_disjoint_output(args.repository, args.out, require_empty=True, other_paths=other_paths)
    if args.cache_dir is not None:
        orchestrate.ensure_disjoint_output(args.repository, args.cache_dir, require_empty=False, other_paths=[args.base])
    base_snapshot, baselines = baselines_from_bundle(args.base)
    with tempfile.TemporaryDirectory(prefix="sbom-head-", ignore_cleanup_errors=True) as scratch:
        work = Path(scratch)
        head = work / "head.json"
        snapshot, _, _ = orchestrate.capture_snapshot(
            binary, args.repository, head, rev=args.rev, selection_sha256=args.selection_sha256,
            context_file=args.context_file, namespaces=args.namespace,
        )
        routes = orchestrate.route_snapshot(binary, head, args.descriptor)
        planner = orchestrate.Planner(snapshot, routes, caps, spec_version=args.spec_version)
        cmd_runner = orchestrate.CommandRunner(args.repository, snapshot, args.descriptor, work / "runs", caps=caps, routes=routes, **options)

        def candidates_for(unit: dict[str, Any]) -> list[tuple[str, str, tuple[str, ...], str]]:
            out_list = []
            for tool_name in planner.order(unit["id"]):
                if planner.refusal(unit["id"], tool_name):
                    continue
                tdigest, norm_argv, osv_setup = cmd_runner.tool_identity(tool_name, unit["id"], unit["root"], unit["ecosystem"], "unit")
                if tdigest:
                    out_list.append((tool_name, tdigest, norm_argv, osv_setup))
            return out_list

        def expected_tool_for(unit: dict[str, Any], _piece: Slice) -> tuple[str, str, str, tuple[str, ...], str] | None:
            for tool_name in planner.order(unit["id"]):
                if planner.refusal(unit["id"], tool_name):
                    continue
                tpl = cmd_runner._template_for(tool_name, unit["id"], unit["ecosystem"], "unit")
                tdigest, norm_argv, osv_setup = cmd_runner.tool_identity(tool_name, unit["id"], unit["root"], unit["ecosystem"], "unit")
                return (tool_name, tpl["tool_version"] if tpl else "", tdigest, norm_argv, osv_setup)
            return None

        result = harmonize(
            binary, base_snapshot, head, baselines, args.out,
            pipeline_generator(binary, head, args.descriptor, caps, cmd_runner, work / "audit", spec_version=args.spec_version, routes=routes),
            freshness_ok=not args.baseline_expired, exclude_paths=caps.exclude_paths, spec_version=args.spec_version,
            name=args.name, timestamp=args.timestamp, cache_dir=args.cache_dir, cache_read_only=args.cache_read_only,
            cache_candidates=candidates_for, expected_tool_identities=expected_tool_for,
            freshness_bucket=args.freshness_bucket, repo_root=args.repository, require_empty_out=True,
            attempt_counter=lambda: cmd_runner.runs,
        )
    actions = Counter(d["action"] for d in result["decisions"])
    return orchestrate.report_and_exit_code(result["harmonized_sbom"], {"decisions": dict(actions), "unresolved": result["gaps"], "sbom": result["harmonized_path"]}, args.require_complete)


if __name__ == "__main__":
    sys.exit(main())
