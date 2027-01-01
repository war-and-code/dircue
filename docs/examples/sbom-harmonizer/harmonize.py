#!/usr/bin/env python3
"""Reference incremental SBOM update driven by saved dircue evidence.

One rule: keep a subject whole or replace it whole. A subject is a dircue
resolution unit or a standalone file in one scope and configuration. Upgrading
one package can change which versions its siblings use, so an old graph is never
patched with part of a new one.

An old report is reused only when the caller says which snapshot it came from,
it passes the same official CycloneDX schema and root/location admission checks
as fresh output, dircue finds the subject unchanged since that snapshot, build
contexts and tool identity match, and the report agrees with what the snapshot
declares. Everything else is resolved through the same shared configuration
planner and ordered planner + cache loop as the full pipeline. What cannot be
generated is listed as unresolved and persisted in required_configurations so
later runs never forget it.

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
    _rebase, accept_report, admit_slice_root, assemble, audit_slices, bindings_for, compute_reachable, contains_sensitive_text,
    default_unit_scope, dircue_json, document_problems, expected_root_identities, expected_unit_frameworks, expected_unit_runtimes,
    foreign_paths, has_moving_version, json_bytes, make_slice, plan_unit_configurations, population_gaps, reconcile, saved_contexts,
    settle, sha256_bytes, sha256_text, snapshot_units, unit_cache_key, unit_paths, validate_node_locations,
    validate_official_cyclonedx, validate_report, validate_timestamp,
)

FreshSliceResult = GeneratorResult
validate_fresh_cyclonedx = validate_report

# Called with ("regenerate_unit" or "scan_standalone_target", subject id, details). None means nothing could run.
FreshGeneratorCallback = Callable[[str, str, dict[str, Any]], "GeneratorResult | None"]
CacheCandidatesCallback = Callable[[dict[str, Any]], list[tuple[str, str, tuple[str, ...], str]]]
# Ordered per-tool resolver matching orchestrate.run_unit: returns (piece, raw_bytes, outcome_tag, issues, run_count).
UnitResolverCallback = Callable[[dict[str, Any], str, str, str], tuple[Slice | None, bytes | None, str, list[str], int]]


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
    unmapped_roots: dict[int, list[str]] = field(default_factory=dict)  # extra root_refs aliases not admitted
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


def _resolve_root_refs(
    item: BaselineAttachment,
    admitted_ids: list[str],
    units: dict[str, dict[str, Any]],
) -> tuple[dict[str, str], list[str], dict[str, str]]:
    """Map root_refs aliases strictly to canonical admitted subject IDs.

    Returns (canonical_root_by_id, unmapped_alias_keys, conflicting_subject_reasons).
    """
    alias_to_id: dict[str, set[str]] = {}
    for sid in admitted_ids:
        alias_to_id.setdefault(sid, set()).add(sid)
        if sid in units:
            for member in units[sid].get("members") or []:
                alias_to_id.setdefault(member, set()).add(sid)
    canonical: dict[str, str] = {}
    unmapped: list[str] = []
    conflicts: dict[str, str] = {}
    for alias, ref in sorted(item.root_refs.items()):
        targets = alias_to_id.get(alias)
        if not targets:
            unmapped.append(alias)
            continue
        if len(targets) > 1:
            for sid in sorted(targets):
                conflicts[sid] = "ambiguous_baseline_root_alias"
            continue
        sid = next(iter(targets))
        if sid in canonical and canonical[sid] != ref:
            conflicts[sid] = "conflicting_baseline_root_refs"
            continue
        canonical[sid] = ref
    return canonical, unmapped, conflicts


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
        canonical_roots, unmapped_aliases, root_conflicts = _resolve_root_refs(item, ids, units)
        if unmapped_aliases:
            found.unmapped_roots[index] = unmapped_aliases
        for sid, reason in root_conflicts.items():
            found.refuse([sid], reason)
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

        def add(subject: Subject, piece: Slice) -> bool:
            exp_roots = expected_root_identities(snapshot, units[subject.id]) if subject.id in units else None
            root_issues = admit_slice_root(piece, exp_roots)
            if root_issues:
                found.refuse([subject.id], root_issues[0])
                return False
            duplicates[subject.key] += 1
            found.pieces[subject.key] = piece
            found.source[subject.key] = item
            if item.original_report_bytes is not None:
                found.raw_originals[piece.report_sha256] = item.original_report_bytes
            elif not item.original_report_sha256:
                found.raw_originals[piece.report_sha256] = raw
            return True

        def subject_of(subject_id: str) -> Subject:
            unit = units.get(subject_id)
            return Subject(
                subject_id, "unit" if unit else "target",
                tuple(sorted((unit or {}).get("members") or [])),
                item.scope, item.framework, item.runtime, item.context_sha256, tuple(sorted(item.member_contexts)),
            )

        def paths_of(subject_id: str) -> tuple[set[str], set[str]]:
            return (unit_paths(units[subject_id], snapshot), foreign_paths(subject_id, units, snapshot)) if subject_id in units else ({files[subject_id]}, set())

        comp_refs = {c.get("bom-ref") for c in doc["components"] if c.get("bom-ref")}
        single_root = canonical_roots.get(ids[0], "") if len(ids) == 1 else ""
        has_non_meta_root = bool(single_root and single_root != meta_ref and single_root in comp_refs)
        is_multi_root_doc = len(ids) > 1 or bool(unmapped_aliases) or len(item.root_refs) > 1 or has_non_meta_root
        if len(ids) == 1 and not is_multi_root_doc:
            sid = ids[0]
            if sid in root_conflicts:
                continue
            subject = subject_of(sid)
            expected, foreign = paths_of(sid)
            _, path_issues = validate_report(raw, expected_paths=expected, foreign_paths=foreign, scan_root=item.scan_root, enforce_official_schema=False)
            if path_issues:
                found.refuse([sid], f"baseline_unusable:{','.join(path_issues)}")
                continue
            root = canonical_roots.get(sid, "")
            if root and root not in all_refs:
                found.refuse([sid], "baseline_root_missing")
                continue
            # Even with one admitted subject, inspect the actual document for independent application roots
            # or unowned subgraphs outside the admitted closure (preserving ordinary flat library inventories).
            edges_single = {e["ref"]: list(e.get("dependsOn") or []) for e in doc.get("dependencies") or []}
            start_single = root or meta_ref
            kept_single: set[int] | None = None
            if start_single and edges_single and start_single in edges_single:
                reach_single = compute_reachable({start_single}, edges_single)
                foreign_app_or_sub = [
                    n for n, c in enumerate(doc["components"])
                    if c.get("bom-ref") not in reach_single
                    and (c.get("type") == "application" or c.get("bom-ref") in edges_single)
                ]
                if foreign_app_or_sub:
                    by_ref_s = {ref: n for n, c in enumerate(doc["components"]) for ref in _refs_in(c)}
                    owned_s = {by_ref_s[r] for r in reach_single if r in by_ref_s}
                    for n, c in enumerate(doc["components"]):
                        if _component_paths(c, item.scan_root) & expected:
                            owned_s.add(n)
                    rest_s = [c for n, c in enumerate(doc["components"]) if n not in owned_s]
                    if rest_s:
                        kept_single = owned_s
                        found.leftover[index] = sorted(str(c.get("purl") or c.get("bom-ref") or c.get("name")) for c in rest_s)
            orig_sha = item.original_report_sha256 or sha256_bytes(raw)
            gen_rec.setdefault("original_report_sha256", orig_sha)
            add(subject, make_slice(
                subject, doc, replace(result, root_ref="" if root == meta_ref else root),
                report_sha256=orig_sha, expected_paths=expected, kept=kept_single, provenance=gen_rec,
            ))
            continue

        # One report for several subjects: ONLY credit ownership for canonical admitted subjects.
        # Unmapped extra entries in item.root_refs (e.g. a removed/foreign root) are NEVER credited to `owned`,
        # so their components surface in `leftover` and prevent verbatim reuse.
        edges = {e["ref"]: list(e.get("dependsOn") or []) for e in doc.get("dependencies") or []}
        roots = {c.get("bom-ref") for c in doc["components"]}
        by_ref = {ref: n for n, c in enumerate(doc["components"]) for ref in _refs_in(c)}
        located = [_component_paths(c, item.scan_root) for c in doc["components"]]

        def closure(starts: Iterable[str]) -> set[int]:
            return {by_ref[r] for r in compute_reachable(starts, edges) if r in by_ref}

        owned: set[int] = set()
        for subject_id in [*ids, *(t for t in files if t not in ids)]:
            if subject_id in root_conflicts:
                continue
            subject = subject_of(subject_id)
            expected, foreign = paths_of(subject_id)
            root = canonical_roots.get(subject_id, "")
            mine = {n for n, paths in enumerate(located) if paths & expected}
            mine |= closure({root, *(r for n in mine for r in _refs_in(doc["components"][n]))})
            if subject.kind == "unit" and root not in roots:
                if subject_id in ids:
                    owned |= mine
                found.refuse([subject_id], "baseline_root_missing" if root else "baseline_root_unknown")
                continue
            if not mine:
                if subject_id in ids:
                    found.refuse([subject_id], "subject_absent_from_baseline")
                continue
            # Validate locations of EVERY extracted shared slice identically to single-subject intake!
            slice_nodes = [doc["components"][n] for n in sorted(mine)]
            path_issues = validate_node_locations(slice_nodes, expected_paths=expected, foreign_paths=foreign, scan_root=item.scan_root)
            if path_issues:
                if subject_id in ids:
                    owned |= mine
                found.refuse([subject_id], f"baseline_unusable:{','.join(path_issues)}")
                continue
            # Also reject any component in this extracted slice that carries an escaping ('..') location alongside a valid one.
            if any(_rebase(loc, item.scan_root, "") is None for node in slice_nodes for loc in _locations(node)):
                if subject_id in ids:
                    owned |= mine
                found.refuse([subject_id], "baseline_unusable:location_outside_repository")
                continue
            owned |= mine
            orig_sha = item.original_report_sha256 or sha256_bytes(raw)
            gen_rec_copy = {**gen_rec, "original_report_sha256": orig_sha}
            add(subject, make_slice(
                subject, doc, replace(result, root_ref=root),
                report_sha256=orig_sha, expected_paths=expected, kept=mine, provenance=gen_rec_copy,
            ))
        # Components and services not owned by any admitted subject cannot be kept or dropped silently.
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


def _baseline_positively_excluded(piece: Slice, unit_root: str, target_path: str) -> bool:
    """Whether a directory-scanner baseline's recorded normalized argv explicitly excluded target_path."""
    argv = list(piece.provenance.get("normalized_argv") or ())
    if not argv or piece.tool != "syft":
        return False
    prefix = "" if unit_root in ("", ".") else unit_root + "/"
    rel = target_path[len(prefix):] if prefix and target_path.startswith(prefix) else target_path
    want = {f"./{rel}", f"./{rel}/**"}
    for i, tok in enumerate(argv):
        if tok == "--exclude" and i + 1 < len(argv) and argv[i + 1] in want:
            return True
    return False


def _producer_stronger_than_evaluated(doc: dict[str, Any], pieces: list[Slice]) -> bool:
    """Whether the untouched producer document asserts complete when our evaluation is weaker."""
    for comp in doc.get("compositions") or []:
        if comp.get("aggregate") == "complete":
            if any(p.inventory != "complete" or p.graph != "complete" for p in pieces):
                return True
    return False


def _load_bundle_required_configs(base_snapshot_path: Path, base_snapshot_sha: str) -> list[dict[str, Any]]:
    """Automatically recover persisted required_configurations when base_snapshot_path comes from a bundle."""
    bundle_path = base_snapshot_path.parent / orchestrate.BUNDLE
    if not bundle_path.is_file():
        return []
    try:
        bundle = json.loads(bundle_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return []
    if not isinstance(bundle, dict) or (bundle.get("snapshot") or {}).get("sha256") != base_snapshot_sha:
        return []
    reqs = bundle.get("required_configurations")
    return [r for r in reqs if isinstance(r, dict)] if isinstance(reqs, list) else []


def _targets_enumeration_capped(snapshot: dict[str, Any]) -> bool:
    cov = (snapshot.get("targets") or {}).get("coverage") or {}
    return cov.get("enumeration") != "complete" or (cov.get("omitted") or 0) > 0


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
    unit_resolver: UnitResolverCallback | None = None,
    unit_supports_configurations: Callable[[dict[str, Any]], bool] | None = None,
    expected_tool_identities: Callable[[dict[str, Any], Slice], tuple[str, str, str, tuple[str, ...], str] | None] | None = None,
    required_configurations: list[dict[str, Any]] | None = None,
    explicit_configurations: dict[str, list[tuple[str, str, str]]] | None = None,
    freshness_bucket: str = "",
    repo_root: Path | None = None,
    require_empty_out: bool = True,
    attempt_counter: Callable[[], int] | None = None,
) -> dict[str, Any]:
    """Update saved SBOMs from the base snapshot to the head snapshot.

    `freshness_ok` is the caller's answer to a question local files cannot
    settle: could a floating version resolve differently today? `exclude_paths`
    must repeat what the full run left out (segment-aware subtree matching).
    """
    started = time.monotonic()
    validate_timestamp(timestamp)
    excluded = orchestrate.validate_exclude_paths(exclude_paths or {}) if exclude_paths else {}
    # Enforce empty & disjoint output directory by default for both CLI and library callers.
    disjoint_others: list[Path] = []
    if cache_dir is not None:
        disjoint_others.append(cache_dir)
    if (base_snapshot_path.parent / orchestrate.BUNDLE).is_file():
        disjoint_others.append(base_snapshot_path.parent)
    orchestrate.ensure_disjoint_output(repo_root, out_dir, require_empty=require_empty_out, other_paths=disjoint_others)
    out_resolved = out_dir.resolve()
    for inp in (base_snapshot_path, head_snapshot_path, *(b.path for b in baselines)):
        if out_resolved in inp.resolve().parents or inp.resolve() == out_resolved:
            raise ValueError("output directory must not contain input snapshots or baseline files")

    out_dir.mkdir(parents=True, exist_ok=True)
    base_raw, head_raw = base_snapshot_path.read_bytes(), head_snapshot_path.read_bytes()
    base, head = json.loads(base_raw), json.loads(head_raw)
    base_sha, head_sha = sha256_bytes(base_raw), sha256_bytes(head_raw)
    head_tree = ((head.get("map") or {}).get("source") or {}).get("tree", "")
    head_mat_mode = orchestrate.snapshot_materialization_mode(head)
    changes = compare_saved_snapshots(binary, base_snapshot_path, head_snapshot_path)
    saved = _read_baselines(baselines, base, base_sha)
    base_units, head_units = snapshot_units(base), snapshot_units(head)
    base_files, head_files = ({e["id"]: e for e in (s.get("targets") or {}).get("entries") or []} for s in (base, head))

    persisted_list = required_configurations if required_configurations is not None else _load_bundle_required_configs(base_snapshot_path, base_sha)
    persisted_by_unit: dict[str, list[tuple[str, str, str]]] = {}
    for entry in persisted_list:
        sid = str(entry.get("subject_id") or "")
        if sid and entry.get("subject_kind", "unit") == "unit" and entry.get("status") != "excluded":
            persisted_by_unit.setdefault(sid, []).append((str(entry.get("scope") or ""), str(entry.get("framework") or ""), str(entry.get("runtime") or "")))

    decisions: list[dict[str, Any]] = []
    unresolved: list[dict[str, Any]] = []
    required_configs_out: list[dict[str, Any]] = []
    pieces: list[Slice] = []
    checks: dict[str, Check] = {}
    raw_reports: dict[str, bytes] = {}
    reused: set[str] = set()
    target_slices: dict[str, Slice] = {}
    runs = avoided = cache_hits = 0
    retired_or_removed = False
    gaps = population_gaps(head)
    seen_all = {kind: not any(g.startswith(names) for g in gaps) for kind, names in (("units", ("unit_inventory", "manifests_omitted")), ("targets", ("target",)))}

    def record_req(subject_id: str, subject_kind: str, scope: str, framework: str, runtime: str, status: str, policy: str = "declared") -> None:
        required_configs_out.append({
            "subject_id": subject_id,
            "subject_kind": subject_kind,
            "scope": scope,
            "framework": framework,
            "runtime": runtime,
            "status": status,
            "policy": policy,
        })

    def decide(subject_id: str, action: str, reasons: Iterable[str], **more: Any) -> None:
        decisions.append({"subject_id": subject_id, "action": action, "reasons": sorted(set(reasons)), **more})

    def give_up(subject_id: str, reasons: Iterable[str], **more: Any) -> None:
        reasons = sorted(set(reasons))
        decide(subject_id, "disclose_unresolved", reasons, **more)
        unresolved.append({"subject_id": subject_id, "reason": ",".join(reasons), **more})
        gaps.append(f"unresolved:{more.get('path') or subject_id}")

    def exclude(subject_id: str, reason: str, *, record_gap: bool = True, **more: Any) -> None:
        decide(subject_id, "exclude_by_policy", [reason], **more)
        if record_gap:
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

        def slice_reuse_reasons(subject_id: str, piece: Slice) -> list[str]:
            """Every reason one saved slice may not stand at head."""
            reasons: list[str] = []
            head_unit = head_units.get(subject_id)
            head_entry = head_files.get(subject_id)
            if piece.spec_version > spec_version:
                reasons.append("baseline_spec_newer_than_target_spec")
            reasons += _context_reasons(piece, base, head)
            old_bucket = str(piece.provenance.get("freshness_bucket") or "")
            if old_bucket != freshness_bucket:
                reasons.append("freshness_bucket_changed")
            old_mat = str(piece.provenance.get("materialization_mode") or "")
            if old_mat and old_mat != head_mat_mode:
                reasons.append("materialization_mode_changed")
            cur_excl_hash = sha256_bytes(json_bytes(sorted(excluded))) if excluded else ""
            old_excl_hash = dict(piece.provenance.get("extra_input_digests") or ()).get("exclude_paths_sha256", "")
            if old_excl_hash != cur_excl_hash:
                reasons.append("exclude_paths_changed")
            # Fail closed on nested standalone targets AND capped target enumeration for directory-scanned units.
            if head_unit is not None and subject_id in base_units:
                if orchestrate.is_directory_scanner(piece.tool):
                    if _targets_enumeration_capped(base) or _targets_enumeration_capped(head):
                        old_extras = dict(piece.provenance.get("extra_input_digests") or ())
                        cur_tree = orchestrate.unit_git_tree_oid(repo_root, head, head_unit["root"]) if repo_root is not None else ""
                        if not cur_tree or old_extras.get("unit_git_tree") != cur_tree:
                            reasons.append("nested_targets_omitted_unverified")
                    base_nested = _nested_target_snapshot(base, base_units[subject_id])
                    head_nested = _nested_target_snapshot(head, head_unit)
                    unexcluded_base = [(p, d) for p, d in base_nested if not _baseline_positively_excluded(piece, head_unit["root"], p)]
                    unexcluded_head = [(p, d) for p, d in head_nested if not _baseline_positively_excluded(piece, head_unit["root"], p)]
                    if any(d.startswith("unverified:") for _, d in [*unexcluded_base, *unexcluded_head]):
                        reasons.append("nested_standalone_target_unverified")
                    elif unexcluded_base != unexcluded_head:
                        reasons.append("nested_standalone_target_changed")
            # Source-reading tools (e.g. cyclonedx-gomod) require a verified unit Git tree OID; fail closed if absent.
            if head_unit is not None and orchestrate.TOOLS.get(piece.tool, orchestrate._UNKNOWN_TOOL).reads_source_files:
                old_extras = dict(piece.provenance.get("extra_input_digests") or ())
                if repo_root is None:
                    reasons.append("source_tree_unverified")
                else:
                    cur_tree = orchestrate.unit_git_tree_oid(repo_root, head, head_unit["root"])
                    if not cur_tree or old_extras.get("unit_git_tree") != cur_tree:
                        reasons.append("unit_source_tree_changed")
            subject_meta = head_unit if head_unit is not None else head_entry
            if subject_meta is not None and expected_tool_identities is not None:
                exp = expected_tool_identities(subject_meta, piece)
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
            tmeta = orchestrate.TOOLS.get(piece.tool, orchestrate._UNKNOWN_TOOL)
            if head_unit is not None and not (tmeta.kind == "static" and not piece.resolved):
                if has_moving_version(head_unit, head, repo_root=repo_root):
                    reasons.append("moving_or_floating_version")
            check = base_checks.get(piece.subject.key, Check())
            if check.missing or check.conflicts or check.root_missing or check.context_mismatch:
                reasons.append("baseline_contradicts_its_snapshot")
            return reasons

        def subject_reuse_reasons(subject_id: str) -> list[str]:
            """Subject-wide reasons independent of individual configuration slices."""
            reasons = list(saved.refused.get(subject_id, []))
            if not freshness_ok:
                reasons.append("baseline_freshness_expired")
            head_unit = head_units.get(subject_id)
            if head_unit is not None:
                for ref in head_unit.get("external_references") or []:
                    val = str(ref.get("value") or "")
                    if val.endswith("-SNAPSHOT"):
                        reasons.append(f"moving_version:{val}")
            return reasons

        def reuse(old_list: list[Slice]) -> None:
            for piece in old_list:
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

        def generate_configs(
            action: str,
            subject_id: str,
            wanted_cfgs: list[tuple[str, str, str]],
            details: dict[str, Any],
            subject_for: Callable[[GeneratorResult], Subject],
            doubts: Iterable[str] = (),
            *,
            expected_paths: Iterable[str],
            foreign_paths: Iterable[str] = (),
            expected_roots: set[tuple[str, str, str]] | None = None,
        ) -> tuple[list[Slice], list[tuple[tuple[str, str, str], list[str]]]]:
            """Generate the requested configurations via `invoke_fresh`, retaining independent successes."""
            nonlocal runs
            fresh: list[Slice] = []
            failures: list[tuple[tuple[str, str, str], list[str]]] = []
            for scope, framework, runtime in wanted_cfgs:
                before_attempts = attempt_counter() if attempt_counter else None
                result = invoke_fresh(action, subject_id, {**details, "scope": scope, "framework": framework, "runtime": runtime})
                if attempt_counter is not None and before_attempts is not None:
                    delta = attempt_counter() - before_attempts
                    runs += delta if delta > 0 else (1 if result is not None else 0)
                else:
                    runs += 1
                if result is None:
                    failures.append(((scope, framework, runtime), ["generator_unavailable"]))
                    continue
                if scope and result.scope != scope:
                    failures.append(((scope, framework, runtime), ["scope_mismatch"]))
                    continue
                strict_tuple = bool(scope or framework or runtime)
                if (strict_tuple or framework) and result.framework != framework:
                    failures.append(((scope, framework, runtime), ["framework_mismatch"]))
                    continue
                if (strict_tuple or runtime) and result.runtime != runtime:
                    failures.append(((scope, framework, runtime), ["runtime_mismatch"]))
                    continue
                result = replace(result, doubts=(*result.doubts, *doubts))
                extras = orchestrate.unit_extra_input_digests(repo_root, head, head_units[subject_id], result.tool, exclude_paths=excluded or None) if subject_id in head_units else []
                prov = {
                    "origin_snapshot_sha256": head_sha,
                    "origin_source_tree": head_tree,
                    "descriptor_tool_version": result.tool_version,
                    "tool_digest": result.tool_digest,
                    "normalized_argv": list(result.normalized_argv),
                    "osv_setup": result.osv_setup,
                    "extra_input_digests": [list(p) for p in extras],
                    "freshness_bucket": freshness_bucket,
                    "materialization_mode": head_mat_mode,
                    "exit_code": result.raw_exit_code if result.raw_exit_code is not None else result.exit_code,
                }
                piece, issues = accept_report(
                    binary, head_snapshot_path, work / "fresh", subject_for(result), result,
                    expected_paths=expected_paths, foreign_paths=foreign_paths, max_spec_version=spec_version,
                    expected_roots=expected_roots, provenance=prov,
                )
                if piece is None:
                    failures.append(((scope, framework, runtime), issues))
                    continue
                if any(p.subject.key == piece.subject.key for p in fresh):
                    failures.append(((scope, framework, runtime), ["configuration_generated_twice"]))
                    continue
                raw_reports[piece.report_sha256] = result.output_bytes
                fresh.append(piece)
            pieces.extend(fresh)
            return fresh, failures

        # Use the SINGLE recovered ledger (persisted_list) for BOTH policy and tuples so omitting optional
        # required_configurations after baselines_from_bundle never changes policy from explicit to declared!
        persisted_policy_by_unit: dict[str, str] = {}
        for req in persisted_list:
            if isinstance(req, dict) and req.get("subject_kind", "unit") == "unit" and req.get("policy") == "explicit":
                persisted_policy_by_unit[str(req.get("subject_id") or "")] = "explicit"

        cache = FingerprintCache(cache_dir, read_only=cache_read_only) if cache_dir is not None else None
        for change in _changes_by_id(changes.get("resolution_units") or {}, "units", [*head_units, *base_units]):
            unit_id, status, unit, old = change["id"], change["status"], head_units.get(change["id"]), saved.for_subject(change["id"])
            if unit is None:
                gone(unit_id, "retire_removed_unit", "unit_removed", seen_all["units"])
                continue
            excl_unit = orchestrate.unit_exclusion_reason(excluded, unit, head, head_units)
            if excl_unit is not None:
                exclude(unit_id, excl_unit)
                record_req(unit_id, "unit", "", "", "", "excluded")
                continue

            explicit_for_unit = explicit_configurations.get(unit_id) if explicit_configurations else None
            unit_policy = "explicit" if explicit_for_unit is not None else persisted_policy_by_unit.get(unit_id, "declared")
            # Keep requested tuples separate from incidental fallback reports: when a persisted ledger exists for
            # this unit (especially under explicit policy), plan from persisted_configs rather than letting a
            # fallback runtime slice become a new requirement!
            qualified_old = [p for p in old if p.subject.framework or p.subject.runtime]
            persisted_for_unit = persisted_by_unit.get(unit_id, [])
            existing_for_plan = (
                [] if (persisted_for_unit and unit_policy == "explicit")
                else [(p.subject.scope, p.subject.framework, p.subject.runtime) for p in qualified_old or old]
            )
            unqualified_old = [p for p in old if not p.subject.framework and not p.subject.runtime]
            base_u = base_units.get(unit_id)
            wanted_cfgs, retired_cfgs = plan_unit_configurations(
                head, unit,
                existing_configs=existing_for_plan,
                persisted_configs=persisted_for_unit,
                explicit_configs=explicit_for_unit,
                persisted_policy=unit_policy,
                base_declared_fws=expected_unit_frameworks(base, base_u) if base_u is not None else None,
                base_declared_rts=expected_unit_runtimes(base, base_u) if base_u is not None else None,
            )
            if retired_cfgs:
                retired_or_removed = True
            multi_cfg = any(fw or rt for _, fw, rt in wanted_cfgs)

            unit_reasons = subject_reuse_reasons(unit_id)
            if status != "unchanged":
                delta = change.get("dependency_delta") or {}
                unit_reasons += [f"unit_{status}", *(f"structural:{s['code']}" for s in delta.get("structural_changes") or [])]

            # Evaluate reusable qualified/exact baseline slices FIRST so an authoritative baseline on a lighter
            # runner (e.g. saved net8.0 + net9.0 carried forward on a Syft-only PR runner) is NEVER replaced by
            # weaker static evidence or discarded when unchanged!
            carried_cfgs: list[Slice] = []
            need_cfgs: list[tuple[tuple[str, str, str], list[str]]] = []
            for cfg in wanted_cfgs:
                cfg_scope, cfg_fw, cfg_rt = cfg
                matching_old = [
                    p for p in old
                    if (not cfg_scope and not cfg_fw and not cfg_rt)
                    or (p.subject.scope == cfg_scope and p.subject.framework == cfg_fw and p.subject.runtime == cfg_rt)
                ]
                cfg_reasons = list(unit_reasons)
                if not matching_old:
                    if not cfg_reasons:
                        cfg_reasons.append("missing_required_configuration" if old else "no_baseline_for_subject")
                else:
                    for p in matching_old:
                        cfg_reasons += slice_reuse_reasons(unit_id, p)
                if not cfg_reasons:
                    carried_cfgs.extend(matching_old)
                else:
                    need_cfgs.append((cfg, cfg_reasons))

            if carried_cfgs:
                reuse(carried_cfgs)
                avoided += len(carried_cfgs)
                for p in carried_cfgs:
                    record_req(unit_id, "unit", p.subject.scope, p.subject.framework, p.subject.runtime, "handled", unit_policy)

            if not need_cfgs:
                decide(unit_id, "carry_forward_unit", ["unit_unchanged"])
                continue

            # Unqualified-only CLI path (when no eligible tool on this runner can select/attest (framework, runtime)):
            # Only entered when at least one required configuration could NOT be carried forward. Preserves any
            # carried qualified slices; if none survived, carries or runs ONE unqualified fallback without looping.
            if multi_cfg and unit_resolver is not None and unit_supports_configurations is not None and not unit_supports_configurations(unit):
                if not carried_cfgs:
                    unq_reasons = list(unit_reasons)
                    if not unqualified_old:
                        if not unq_reasons:
                            unq_reasons.append("no_baseline_for_subject")
                    else:
                        for p in unqualified_old:
                            unq_reasons += slice_reuse_reasons(unit_id, p)
                    if not unq_reasons:
                        reuse(unqualified_old)
                        avoided += len(unqualified_old)
                        decide(unit_id, "carry_forward_unit", ["unit_unchanged"])
                    else:
                        piece, raw_b, outcome, errs, used_runs = unit_resolver(unit, "", "", "")
                        runs += used_runs
                        if piece is not None:
                            pieces.append(piece)
                            if raw_b is not None:
                                raw_reports[piece.report_sha256] = raw_b
                            if outcome == "cache_hit_unit":
                                avoided += 1
                                cache_hits += 1
                                decide(unit_id, "cache_hit_unit", ["complete_fingerprint_cache_hit"])
                            else:
                                decide(unit_id, "regenerate_unit", unq_reasons)
                        else:
                            give_up(unit_id, [*unq_reasons, *errs])
                else:
                    decide(unit_id, "carry_forward_unit", ["unit_unchanged"])
                for (req_scope, req_fw, req_rt), _ in need_cfgs:
                    eff_scope = req_scope or default_unit_scope(unit["ecosystem"])
                    record_req(unit_id, "unit", eff_scope, req_fw, req_rt, "unresolved", unit_policy)
                    lbl_scope = eff_scope if not req_fw and not req_rt else ""
                    give_up(orchestrate.cfg_label(unit_id, req_fw, req_rt, scope=lbl_scope), ["configuration_not_resolved"])
                continue

            all_need_reasons = sorted({r for _, rs in need_cfgs for r in rs})
            exp_paths = unit_paths(unit, head)
            for_paths = foreign_paths(unit_id, head_units, head)
            exp_roots = expected_root_identities(head, unit)

            # Shared ordered planner+cache path (guarantees 100% parity with orchestrate.py).
            if unit_resolver is not None:
                resolved_fresh: list[Slice] = []
                resolved_cache: list[Slice] = []
                resolver_failures: list[tuple[tuple[str, str, str], list[str]]] = []
                for cfg, cfg_reasons in need_cfgs:
                    cfg_scope, cfg_fw, cfg_rt = cfg
                    piece, raw_b, outcome, errs, used_runs = unit_resolver(unit, cfg_scope, cfg_fw, cfg_rt)
                    runs += used_runs
                    if piece is not None:
                        pieces.append(piece)
                        if raw_b is not None:
                            raw_reports[piece.report_sha256] = raw_b
                        record_req(unit_id, "unit", piece.subject.scope, piece.subject.framework, piece.subject.runtime, "handled", unit_policy)
                        if outcome == "cache_hit_unit":
                            avoided += 1
                            cache_hits += 1
                            resolved_cache.append(piece)
                        else:
                            resolved_fresh.append(piece)
                    else:
                        record_req(unit_id, "unit", cfg_scope or default_unit_scope(unit["ecosystem"]), cfg_fw, cfg_rt, "unresolved", unit_policy)
                        resolver_failures.append((cfg, [*cfg_reasons, *errs]))
                if resolved_cache and not resolved_fresh and not carried_cfgs and not resolver_failures:
                    decide(unit_id, "cache_hit_unit", ["complete_fingerprint_cache_hit"])
                else:
                    if carried_cfgs:
                        decide(unit_id, "carry_forward_unit", ["unit_unchanged"])
                    if resolved_cache:
                        decide(unit_id, "cache_hit_unit", ["complete_fingerprint_cache_hit"])
                    if resolved_fresh:
                        decide(unit_id, "regenerate_unit", all_need_reasons)
                any_ok = bool(carried_cfgs or resolved_fresh or resolved_cache)
                for (cfg_scope, cfg_fw, cfg_rt), errs in resolver_failures:
                    lbl_scope = cfg_scope if (cfg_scope and not cfg_fw and not cfg_rt and (any_ok or len(wanted_cfgs) > 1 or explicit_for_unit is not None)) else ""
                    label = orchestrate.cfg_label(unit_id, cfg_fw, cfg_rt, scope=lbl_scope) if (any_ok or len(wanted_cfgs) > 1 or explicit_for_unit is not None) else unit_id
                    give_up(label, errs)
                continue

            # Library path (custom invoke_fresh + optional cache_dir).
            still_needed: list[tuple[tuple[str, str, str], list[str]]] = []
            hit_slices: list[Slice] = []
            if cache is not None and freshness_ok:
                candidates = cache_candidates(unit) if cache_candidates is not None else ([(cache_tool, cache_tool_digest, (), "")] if cache_tool and cache_tool_digest else [])
                for cfg, cfg_reasons in need_cfgs:
                    cfg_scope, cfg_fw, cfg_rt = cfg
                    found_hit: tuple[Slice, bytes] | None = None
                    for tool_name, tdigest, norm_argv, osv_setup in candidates:
                        if not tool_name or not tdigest:
                            continue
                        subj = orchestrate.subject_for_unit(head, unit, cfg_scope or None, cfg_fw, cfg_rt)
                        extras = orchestrate.unit_extra_input_digests(repo_root, head, unit, tool_name, exclude_paths=excluded or None)
                        tmeta = orchestrate.TOOLS.get(tool_name, orchestrate._UNKNOWN_TOOL)
                        ck = unit_cache_key(
                            head, unit, tool=tool_name, tool_digest=tdigest,
                            normalized_argv=norm_argv, osv_setup=osv_setup,
                            scope=subj.scope, framework=subj.framework, runtime=subj.runtime,
                            context_sha256=subj.context_sha256, member_contexts=subj.member_contexts,
                            extra_input_digests=extras, freshness_bucket=freshness_bucket, materialization_mode=head_mat_mode,
                            repo_root=repo_root, content_keyed_static=(tmeta.kind == "static"),
                        )
                        if not ck:
                            continue
                        lookup_res = cache.lookup(
                            ck, subj, expected_paths=exp_paths, foreign_paths=for_paths, max_spec_version=spec_version,
                            expected_roots=exp_roots, expected_tool=tool_name, expected_tool_digest=tdigest,
                            expected_argv=norm_argv if norm_argv else None,
                            expected_osv_setup=osv_setup, expected_freshness_bucket=freshness_bucket,
                            expected_extra_input_digests=extras, accepted_exit_codes=tmeta.ok_exit_codes,
                            expected_materialization_mode=head_mat_mode if head_mat_mode else None,
                            expected_resolved=(tmeta.resolves if tool_name in orchestrate.TOOLS else None),
                        )
                        if lookup_res is None:
                            continue
                        cached_piece, cached_raw = lookup_res
                        c_check = audit_slices(binary, head_snapshot_path, [cached_piece], work / "cache").get(subj.key, Check())
                        if c_check.missing or c_check.conflicts or c_check.root_missing or c_check.context_mismatch:
                            continue
                        found_hit = (settle(cached_piece, c_check), cached_raw)
                        break
                    if found_hit is not None:
                        c_piece, c_raw = found_hit
                        pieces.append(c_piece)
                        raw_reports[c_piece.report_sha256] = c_raw
                        hit_slices.append(c_piece)
                        record_req(unit_id, "unit", c_piece.subject.scope, c_piece.subject.framework, c_piece.subject.runtime, "handled", unit_policy)
                    else:
                        still_needed.append((cfg, cfg_reasons))
            else:
                still_needed = need_cfgs

            if hit_slices:
                avoided += len(hit_slices)
                cache_hits += len(hit_slices)
                decide(unit_id, "cache_hit_unit", ["complete_fingerprint_cache_hit"])

            if not still_needed:
                if carried_cfgs:
                    decide(unit_id, "carry_forward_unit", ["unit_unchanged"])
                continue

            fresh_slices, failures = generate_configs(
                "regenerate_unit", unit_id, [cfg for cfg, _ in still_needed],
                {"unit": unit, "status": status, "reasons": all_need_reasons},
                lambda r, unit=unit: orchestrate.subject_for_unit(head, unit, r.scope, r.framework, r.runtime),
                expected_paths=exp_paths, foreign_paths=for_paths, expected_roots=exp_roots,
            )
            if carried_cfgs:
                decide(unit_id, "carry_forward_unit", ["unit_unchanged"])
            if fresh_slices:
                decide(unit_id, "regenerate_unit", all_need_reasons)
                for piece in fresh_slices:
                    record_req(unit_id, "unit", piece.subject.scope, piece.subject.framework, piece.subject.runtime, "handled", unit_policy)
                if cache is not None and not cache.read_only and freshness_ok:
                    for piece in fresh_slices:
                        tdigest = piece.provenance.get("tool_digest") or cache_tool_digest
                        norm_argv = tuple(piece.provenance.get("normalized_argv") or ())
                        osv_setup = str(piece.provenance.get("osv_setup") or "")
                        extras = orchestrate.unit_extra_input_digests(repo_root, head, unit, piece.tool, exclude_paths=excluded or None)
                        tmeta = orchestrate.TOOLS.get(piece.tool, orchestrate._UNKNOWN_TOOL)
                        ck = unit_cache_key(
                            head, unit, tool=piece.tool, tool_digest=tdigest,
                            normalized_argv=norm_argv, osv_setup=osv_setup,
                            scope=piece.subject.scope, framework=piece.subject.framework, runtime=piece.subject.runtime,
                            context_sha256=piece.subject.context_sha256, member_contexts=piece.subject.member_contexts,
                            extra_input_digests=extras, freshness_bucket=freshness_bucket, materialization_mode=head_mat_mode,
                            repo_root=repo_root, content_keyed_static=(tmeta.kind == "static"),
                        )
                        if ck:
                            cache.store(
                                ck, piece, raw_report_bytes=raw_reports.get(piece.report_sha256),
                                spec_version=spec_version, timestamp=timestamp,
                                tool_digest=tdigest, normalized_argv=norm_argv, osv_setup=osv_setup, freshness_bucket=freshness_bucket,
                            )
            any_ok = bool(carried_cfgs or hit_slices or fresh_slices)
            for (cfg_scope, cfg_fw, cfg_rt), errs in failures:
                eff_scope = cfg_scope or default_unit_scope(unit["ecosystem"])
                record_req(unit_id, "unit", eff_scope, cfg_fw, cfg_rt, "unresolved", unit_policy)
                lbl_scope = eff_scope if (not cfg_fw and not cfg_rt and (any_ok or len(wanted_cfgs) > 1 or explicit_for_unit is not None)) else ""
                label = orchestrate.cfg_label(unit_id, cfg_fw, cfg_rt, scope=lbl_scope) if (any_ok or len(wanted_cfgs) > 1 or explicit_for_unit is not None) else unit_id
                give_up(label, [*all_need_reasons, *errs])

        settled = {d["subject_id"]: d["action"] for d in decisions}

        def root_archive_slice(entry: dict[str, Any]) -> Slice | None:
            cur = entry
            while cur.get("parent_archive") in head_files:
                pid = cur["parent_archive"]
                if pid in target_slices:
                    return target_slices[pid]
                cur = head_files[pid]
            return None

        def parent_excluded_chain(entry: dict[str, Any]) -> str | None:
            cur = entry
            chain_paths: list[str] = [str(entry.get("path") or "")]
            while cur.get("parent_archive") in head_files:
                pid = cur["parent_archive"]
                parent_e = head_files[pid]
                chain_paths.append(str(parent_e.get("path") or ""))
                if settled.get(pid) == "exclude_by_policy":
                    chain_paths.reverse()
                    return ":".join(chain_paths)
                cur = parent_e
            return None

        # Containing archives come first, so nested files inherit caller exclusions or require exact chain evidence.
        for change in sorted(_changes_by_id(changes.get("targets") or {}, "entries", [*head_files, *base_files]), key=lambda t: _depth(t["id"], head_files)):
            target_id, status, entry = change["id"], change["status"], head_files.get(change["id"])
            if entry is None:
                old_entry = base_files[target_id]
                if old_entry["kind"] not in ("manifest", "container_definition"):
                    gone(target_id, "remove_standalone_target", "target_removed", seen_all["targets"], path=old_entry["path"])
                continue
            path, kind = entry["path"], entry["kind"]
            owners = {a["unit_id"] for a in entry.get("associations") or [] if a.get("relation") == "local_input"} | {u for u, unit in head_units.items() if path in unit_paths(unit, head)}
            if kind == "manifest" and owners:
                continue
            if entry.get("parent_archive"):
                excl_chain = parent_excluded_chain(entry)
                if excl_chain is not None:
                    exclude(target_id, f"excluded_by_parent_archive:{excl_chain}", record_gap=False, path=path)
                else:
                    parent_id = entry["parent_archive"]
                    parent = head_files.get(parent_id, {})
                    parent_ok = parent.get("membership") == "complete" and settled.get(parent_id) in ("carry_forward_standalone_target", "scan_standalone_target", "covered_by_parent_archive")
                    child_evidenced = parent_ok and orchestrate._parent_slice_has_child_evidence(root_archive_slice(entry), entry, parent, head_files)
                    if not child_evidenced:
                        reason = "parent_report_lacks_child_evidence" if parent_ok else "parent_archive_not_fully_scanned"
                        give_up(target_id, [reason], path=path)
                    else:
                        decide(target_id, "covered_by_parent_archive", ["parent_archive_scanned"], path=path)
                settled[target_id] = decisions[-1]["action"]
                continue
            excl_target = orchestrate.exclusion_reason(excluded, path)
            if excl_target is not None:
                exclude(target_id, excl_target, path=path)
                settled[target_id] = "exclude_by_policy"
                continue
            if kind == "container_definition":
                give_up(target_id, ["container_context_unknown"], path=path)
                continue
            if kind == "manifest":
                give_up(target_id, ["unassigned_or_unmodeled_target"], path=path)
                continue
            old = saved.for_subject(target_id)
            reasons = subject_reuse_reasons(target_id)
            if not old and not reasons:
                reasons.append("no_baseline_for_subject")
            for p in old:
                reasons += slice_reuse_reasons(target_id, p)
            if status != "unchanged":
                reasons.append(f"target_{status}")
            if not reasons:
                reuse(old)
                avoided += len(old)
                for p in old:
                    record_req(target_id, kind, p.subject.scope, "", "", "handled")
                decide(target_id, "carry_forward_standalone_target", ["target_bytes_unchanged"], path=path)
            else:
                target_cfgs = [(p.subject.scope, p.subject.framework, p.subject.runtime) for p in old] or [("", "", "")]
                fresh_slices, failures = generate_configs(
                    "scan_standalone_target", target_id, target_cfgs,
                    {"target": change, "path": path, "kind": kind, "status": status, "reasons": reasons},
                    lambda r, target_id=target_id: orchestrate.subject_for_target(head, target_id, r.scope),
                    orchestrate.archive_doubts(entry), expected_paths={path},
                )
                if fresh_slices:
                    target_slices[target_id] = fresh_slices[0]
                    record_req(target_id, kind, fresh_slices[0].subject.scope, "", "", "handled")
                    decide(target_id, "scan_standalone_target", reasons, path=path)
                for _, errs in failures:
                    record_req(target_id, kind, "all", "", "", "unresolved")
                    give_up(target_id, [*reasons, *errs], path=path)
            settled[target_id] = decisions[-1]["action"]

        named = {d.get("path") for d in decisions}
        for item in ((head.get("map") or {}).get("resolution_units") or {}).get("unassigned") or []:
            if item["path"] not in named:
                excl_u = orchestrate.exclusion_reason(excluded, item["path"])
                if excl_u is not None:
                    exclude(f"unassigned:{item['path']}", excl_u, path=item["path"])
                else:
                    give_up(f"unassigned:{item['path']}", [item["reason"]], path=item["path"])

        # Account explicitly for every caller --exclude selector even when it matched no unit/target/unassigned entry.
        if excluded:
            excl_rows = [d for d in decisions if d.get("action") == "exclude_by_policy"]
            excl_paths = {str(d.get("path") or "") for d in excl_rows}
            excl_reasons = " ".join(r for d in excl_rows for r in d.get("reasons") or [])
            excl_roots = {orchestrate._norm_rel(head_units[d["subject_id"]]["root"]) for d in excl_rows if d["subject_id"] in head_units}
            for raw_excl, reason in sorted(excluded.items()):
                ex = orchestrate._norm_rel(raw_excl, strict=True) or "."
                already = (
                    ex in excl_paths
                    or ex in excl_roots
                    or f":{ex}:" in excl_reasons
                    or any(p == ex or p.startswith(ex + "/") for p in excl_paths if p)
                    or any(r == ex or r.startswith(ex + "/") or (ex != "." and ex.startswith(r + "/")) for r in excl_roots if r)
                )
                if not already:
                    exclude(f"exclude:{ex}", reason, path=ex)

        # Components no admitted subject owns (including extra unmapped roots) cannot be kept or dropped quietly.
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
    # Verbatim reuse requires that EVERY delivered subject/configuration equals the exact reused single-baseline set,
    # zero fresh runs, zero cache hits, zero gaps/refusals/leftovers/unmapped roots, zero withheld/escaping locations,
    # zero sensitive text, valid official schema, and producer claims not overstated.
    delivered_keys = {p.subject.key for p in pieces}
    had_location_strip = any(
        "unobserved_location_withheld" in p.not_carried or "location_outside_repository" in p.not_carried
        for p in pieces
    )
    can_verbatim = (
        len(baselines) == 1
        and not baselines[0].original_report_sha256
        and 0 in saved.documents
        and not runs
        and not cache_hits
        and not gaps
        and not saved.refused
        and not any(saved.leftover.values())
        and not any(saved.unmapped_roots.values())
        and not retired_or_removed
        and not had_location_strip
        and not any(p.doubts or p.gaps for p in pieces)
        and delivered_keys == reused == set(saved.pieces)
        and bool(reused)
        and saved.documents[0][1].get("specVersion", "1.6") <= spec_version
        and not _producer_stronger_than_evaluated(saved.documents[0][1], pieces)
        and not contains_sensitive_text(saved.documents[0][1])
        and not validate_official_cyclonedx(saved.documents[0][1])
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
        required_configurations=required_configs_out,
    )
    return {
        "verbatim_reuse": verbatim,
        "decisions": decisions,
        "unresolved_cases": unresolved,
        "required_configurations": required_configs_out,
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


def bundle_required_configurations(directory: Path) -> list[dict[str, Any]]:
    """Read the persisted required_configurations ledger from a verified bundle."""
    bundle = orchestrate.read_bundle(directory)
    reqs = bundle.get("required_configurations")
    return [r for r in reqs if isinstance(r, dict)] if isinstance(reqs, list) else []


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
    planner = orchestrate.Planner(snapshot, resolved_routes, caps, spec_version=spec_version, descriptor_spec_versions=orchestrate.descriptor_spec_versions(descriptor))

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

        _, _, _, results = orchestrate.run_unit(planner, subject_id, invoke, accept)
        return results[-1] if results else None

    return generate


def pipeline_unit_resolver(
    binary: Path,
    snapshot_path: Path,
    snapshot: dict[str, Any],
    snapshot_sha: str,
    source_tree: str,
    planner: orchestrate.Planner,
    cmd_runner: orchestrate.CommandRunner,
    work: Path,
    *,
    repo_root: Path,
    cache: FingerprintCache | None = None,
    freshness_ok: bool = True,
    freshness_bucket: str = "",
    spec_version: str = "1.6",
    timestamp: str | None = None,
) -> UnitResolverCallback:
    """Shared ordered per-tool cache-then-generate resolver matching orchestrate.run_unit exactly."""
    units = planner.units
    mat_mode = orchestrate.snapshot_materialization_mode(snapshot)

    def resolve_one(unit: dict[str, Any], cfg_scope: str, cfg_fw: str, cfg_rt: str) -> tuple[Slice | None, bytes | None, str, list[str], int]:
        unit_id = unit["id"]
        exp_paths = unit_paths(unit, snapshot)
        for_paths = foreign_paths(unit_id, units, snapshot)
        exp_roots = expected_root_identities(snapshot, unit)

        def cache_lookup(tool_name: str) -> tuple[Slice, bytes | None] | None:
            if cache is None or not freshness_ok:
                return None
            tdigest, norm_argv, osv_setup = cmd_runner.tool_identity(tool_name, unit_id, unit["root"], unit["ecosystem"], "unit")
            if not tdigest:
                return None
            subj = orchestrate.subject_for_unit(snapshot, unit, cfg_scope or None, cfg_fw, cfg_rt)
            extras = orchestrate.unit_extra_input_digests(repo_root, snapshot, unit, tool_name, exclude_paths=planner.caps.exclude_paths or None)
            tmeta = orchestrate.TOOLS.get(tool_name, orchestrate._UNKNOWN_TOOL)
            ck = unit_cache_key(
                snapshot, unit, tool=tool_name, tool_digest=tdigest,
                normalized_argv=norm_argv, osv_setup=osv_setup,
                scope=subj.scope, framework=subj.framework, runtime=subj.runtime,
                context_sha256=subj.context_sha256, member_contexts=subj.member_contexts,
                extra_input_digests=extras, freshness_bucket=freshness_bucket, materialization_mode=mat_mode,
                repo_root=repo_root, content_keyed_static=(tmeta.kind == "static"),
            )
            if not ck:
                return None
            hit = cache.lookup(
                ck, subj, expected_paths=exp_paths, foreign_paths=for_paths, max_spec_version=spec_version,
                expected_roots=exp_roots, expected_tool=tool_name, expected_tool_digest=tdigest,
                expected_argv=norm_argv, expected_osv_setup=osv_setup, expected_freshness_bucket=freshness_bucket,
                expected_extra_input_digests=extras, accepted_exit_codes=tmeta.ok_exit_codes,
                expected_materialization_mode=mat_mode, expected_resolved=(tmeta.resolves if tool_name in orchestrate.TOOLS else None),
            )
            if hit is None:
                return None
            cached_piece, cached_raw = hit
            chk = audit_slices(binary, snapshot_path, [cached_piece], work / "cache-audit").get(subj.key, Check())
            if chk.missing or chk.conflicts or chk.root_missing or chk.context_mismatch:
                return None
            return settle(cached_piece, chk), cached_raw

        def accept(result: GeneratorResult) -> tuple[Slice | None, list[str]]:
            if cfg_scope and result.scope != cfg_scope:
                return None, ["scope_mismatch"]
            strict_tuple = bool(cfg_scope or cfg_fw or cfg_rt)
            if (strict_tuple or cfg_fw) and result.framework != cfg_fw:
                return None, ["framework_mismatch"]
            if (strict_tuple or cfg_rt) and result.runtime != cfg_rt:
                return None, ["runtime_mismatch"]
            subject = orchestrate.subject_for_unit(snapshot, unit, result.scope, result.framework, result.runtime)
            extras = orchestrate.unit_extra_input_digests(repo_root, snapshot, unit, result.tool, exclude_paths=planner.caps.exclude_paths or None)
            prov = {
                "origin_snapshot_sha256": snapshot_sha,
                "origin_source_tree": source_tree,
                "descriptor_tool_version": result.tool_version,
                "tool_digest": result.tool_digest,
                "normalized_argv": list(result.normalized_argv),
                "osv_setup": result.osv_setup,
                "extra_input_digests": [list(p) for p in extras],
                "freshness_bucket": freshness_bucket,
                "materialization_mode": mat_mode,
                "exit_code": result.raw_exit_code if result.raw_exit_code is not None else result.exit_code,
            }
            return accept_report(
                binary, snapshot_path, work, subject, result,
                expected_paths=exp_paths, foreign_paths=for_paths, max_spec_version=spec_version,
                expected_roots=exp_roots, provenance=prov,
            )

        piece, accepted_raw, row, results = orchestrate.run_unit(planner, unit_id, cmd_runner, accept, cache_lookup=cache_lookup)
        if piece is None:
            errs = list(row.get("population_gaps") or [])
            if results and results[-1].exit_code:
                errs.append("nonzero_exit")
            return None, None, "disclose_unresolved", sorted(set(errs)) or ["generator_unavailable"], len(results)

        hit_cache = any(a.get("outcome") == "cache_hit" for a in row.get("attempted_generators") or [])
        if not hit_cache and cache is not None and not cache.read_only and freshness_ok:
            tdigest = str(piece.provenance.get("tool_digest") or "")
            norm_argv = tuple(piece.provenance.get("normalized_argv") or ())
            osv_setup = str(piece.provenance.get("osv_setup") or "")
            extras = orchestrate.unit_extra_input_digests(repo_root, snapshot, unit, piece.tool, exclude_paths=planner.caps.exclude_paths or None)
            tmeta = orchestrate.TOOLS.get(piece.tool, orchestrate._UNKNOWN_TOOL)
            ck = unit_cache_key(
                snapshot, unit, tool=piece.tool, tool_digest=tdigest,
                normalized_argv=norm_argv, osv_setup=osv_setup,
                scope=piece.subject.scope, framework=piece.subject.framework, runtime=piece.subject.runtime,
                context_sha256=piece.subject.context_sha256, member_contexts=piece.subject.member_contexts,
                extra_input_digests=extras, freshness_bucket=freshness_bucket, materialization_mode=mat_mode,
                repo_root=repo_root, content_keyed_static=(tmeta.kind == "static"),
            )
            if ck:
                cache.store(
                    ck, piece, raw_report_bytes=accepted_raw, spec_version=spec_version, timestamp=timestamp,
                    tool_digest=tdigest, normalized_argv=norm_argv, osv_setup=osv_setup, freshness_bucket=freshness_bucket,
                )
        return piece, accepted_raw, ("cache_hit_unit" if hit_cache else "regenerate_unit"), [], len(results)

    return resolve_one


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
    req_cfgs = bundle_required_configurations(args.base)
    with tempfile.TemporaryDirectory(prefix="sbom-head-", ignore_cleanup_errors=True) as scratch:
        work = Path(scratch)
        head = work / "head.json"
        snapshot, head_raw, _ = orchestrate.capture_snapshot(
            binary, args.repository, head, rev=args.rev, selection_sha256=args.selection_sha256,
            context_file=args.context_file, namespaces=args.namespace,
        )
        head_sha = sha256_bytes(head_raw)
        head_tree = ((snapshot.get("map") or {}).get("source") or {}).get("tree", "")
        routes = orchestrate.route_snapshot(binary, head, args.descriptor)
        planner = orchestrate.Planner(snapshot, routes, caps, spec_version=args.spec_version, descriptor_spec_versions=orchestrate.descriptor_spec_versions(args.descriptor))
        cmd_runner = orchestrate.CommandRunner(args.repository, snapshot, args.descriptor, work / "runs", caps=caps, routes=routes, **options)
        cache = FingerprintCache(args.cache_dir, read_only=args.cache_read_only) if args.cache_dir is not None else None

        def expected_tool_for(subject_meta: dict[str, Any], piece: Slice) -> tuple[str, str, str, tuple[str, ...], str] | None:
            tool_name = piece.tool
            if piece.subject.kind != "unit":
                if tool_name not in caps.tools:
                    return None
                kind = str(subject_meta.get("kind") or "archive")
                path = str(subject_meta.get("path") or "")
                tpl = cmd_runner._template_for(tool_name, piece.subject.id, "artifact", kind)
                tdigest, norm_argv, osv_setup = cmd_runner.tool_identity(tool_name, piece.subject.id, path, "artifact", kind)
                return (tool_name, tpl["tool_version"] if tpl else "", tdigest, norm_argv, osv_setup)
            unit_id = str(subject_meta["id"])
            if tool_name in planner.routed(unit_id) and not planner.refusal(unit_id, tool_name):
                tpl = cmd_runner._template_for(tool_name, unit_id, subject_meta["ecosystem"], "unit")
                tdigest, norm_argv, osv_setup = cmd_runner.tool_identity(tool_name, unit_id, subject_meta["root"], subject_meta["ecosystem"], "unit")
                return (tool_name, tpl["tool_version"] if tpl else "", tdigest, norm_argv, osv_setup)
            return None

        def supports_configs(unit: dict[str, Any]) -> bool:
            return any(
                orchestrate.TOOLS.get(t, orchestrate._UNKNOWN_TOOL).supports_configurations
                for t in planner.order(unit["id"])
                if not planner.refusal(unit["id"], t)
            )

        resolver = pipeline_unit_resolver(
            binary, head, snapshot, head_sha, head_tree, planner, cmd_runner, work / "audit",
            repo_root=args.repository, cache=cache, freshness_ok=not args.baseline_expired,
            freshness_bucket=args.freshness_bucket, spec_version=args.spec_version, timestamp=args.timestamp,
        )

        result = harmonize(
            binary, base_snapshot, head, baselines, args.out,
            pipeline_generator(binary, head, args.descriptor, caps, cmd_runner, work / "audit", spec_version=args.spec_version, routes=routes),
            freshness_ok=not args.baseline_expired, exclude_paths=caps.exclude_paths, spec_version=args.spec_version,
            name=args.name, timestamp=args.timestamp, cache_dir=args.cache_dir, cache_read_only=args.cache_read_only,
            unit_resolver=resolver, unit_supports_configurations=supports_configs,
            expected_tool_identities=expected_tool_for, required_configurations=req_cfgs,
            freshness_bucket=args.freshness_bucket, repo_root=args.repository, require_empty_out=True,
            attempt_counter=lambda: cmd_runner.runs,
        )
    actions = Counter(d["action"] for d in result["decisions"])
    return orchestrate.report_and_exit_code(result["harmonized_sbom"], {"decisions": dict(actions), "unresolved": result["gaps"], "sbom": result["harmonized_path"]}, args.require_complete)


if __name__ == "__main__":
    sys.exit(main())
