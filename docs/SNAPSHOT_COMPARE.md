# Compare two saved snapshots

Save a [snapshot](SNAPSHOT.md) for each revision. Keep these files outside the scanned root.
A first scan can use its [target inventory](TARGETS.md) immediately, even without a baseline or build manifest.

```sh
dircue snapshot --source git --rev HEAD~1 --targets . > ../base.json
dircue snapshot --source git --rev HEAD --targets . > ../head.json
dircue compare ../base.json ../head.json
dircue compare --json ../base.json ../head.json > ../changes.json
dircue capabilities --schema snapshot-compare
```

For snapshots the default output is Markdown. Use `--markdown` to request it explicitly.
A successful comparison returns zero even if there are changes or gaps.
Comparison opens only the supplied reports. It works after the checkout has been discarded.
It never follows evidence paths, evaluates a build, performs a restore or fetches dependencies.
To check package reports against a single saved revision, use [offline reconciliation](RECONCILE.md).
For an end-to-end incremental SBOM reuse and harmonization workflow driven by saved snapshot comparisons, see the [incremental SBOM harmonization guide](guides/INCREMENTAL_SBOM_HARMONIZATION.md) and the companion [CycloneDX SBOM pipeline guide](guides/CYCLONEDX_SBOM_PIPELINE.md).
Two aggregate [profiles](COMPARISON.md) still use the profile comparator.
Use `map compare` for standalone maps. Mixed document families fail.

## Read the evidence separately

The JSON result has kind `snapshot-comparison`. The `base` and `head` objects identify the exact
input bytes by SHA-256 and carry source mode, available Git IDs or directory digest,
selection settings, observer versions, registry scope, declaration limits and coverage.
Each unit carries the available adapter versions on both sides. Reformatting an input changes its
document digest. Local input fingerprints answer a separate question.

| Section | What to check |
| --- | --- |
| `resolution_units.units` | Unit fingerprint status, changed input paths, roles and observed bytes. An unmappable unit can retain a verified byte difference. Check each [direct-declaration delta](DEPENDENCY_DELTAS.md) and its structural signals even when a literal version bump is visible. |
| `targets.entries` | Path and enclosing archive identity, both retained entries, whole-file status and independent metadata status. Association and role changes remain visible on the two sides. |
| `unassigned.entries` | Paths entering or leaving the unassigned set, assignment reasons and available byte differences. Leaving this set may mean a manifest gained an owner. |
| `contexts.entries` | Caller assertions matched by kind, ID and scope. An omitted assertion gives no evidence about that context. |

For example, if A is the retained baseline, B changes a dependency and C changes only documentation,
compare A with C to see the dependency change. Comparing B with C can show unchanged local inputs
alongside different source trees. Keep A's original binding intact. A complete direct delta says
nothing about resolved transitive versions or the freshness of external inputs.

Each section reports `compatibility`, `coverage`, `reasons` and a count of omitted result rows.
Different source modes or selection digests make scopes incompatible. A missing observer or older
snapshot without selection evidence makes the relevant comparison unavailable. Different bounds
can limit coverage while leaving individual observations comparable. Worker count and read sharing
do not define scope. Check each input's `target_coverage`, `target_omissions` and `target_limits`
separately from `targets.omitted`, which counts rows dropped by the comparator.
For example, an input with eight known omitted targets can produce a comparison with
zero omitted rows. The comparison can describe every retained path while still missing candidates.
A partial population can still contain verified differences. A missing row alone cannot prove absence.

Read `targets.identity_coverage` for byte comparisons and
`targets.inspection_coverage` for metadata, membership and container context.
For example, a JAR or Dockerfile can have complete byte identity and partial
inspection. Both fields are `unavailable` when the populations cannot be compared.
Omitted comparison rows qualify both fields. The aggregate `targets.coverage`
also accounts for limits and association gaps.

Target additions and removals require complete opposite enumeration. For members of an existing
archive, the opposite archive must also establish membership. Matching prefixes, names, sizes and
embedded metadata cannot prove byte equality. When the enclosing archives have matching
complete digests and sizes, a member with the same path, kind and size is `unchanged`
with reason `enclosing_archive_unchanged`. This proves equality without reading the member
payload. A changed archive or missing whole-archive digest leaves that member `unverified`.
The original snapshot still records which member digests, metadata and nested listings
were unavailable. Those independent gaps can keep aggregate coverage partial.

`metadata_status` is `not_applicable` for manifests, container definitions and OCI paths
outside artifact inspection. Withheld artifact fields keep inspection partial. A changed
value for a uniquely paired metadata field can still be reported, but equal retained fields
cannot establish equality of partial observations. An opaque archive can have unchanged bytes and unknown
membership. Even an unchanged Dockerfile has unknown build context, including directory copies, ignore
rules and externally supplied paths. No comparison result authorizes reuse or skipping work.

## Supply external context

Use `--selection-sha256` for an optional caller-defined population digest stable across revisions.
Include the repository and selected subtree or selection policy in its derivation. Without a digest,
the caller must ensure that the two selected roots correspond. Directory observations are non-atomic.

Use `--context-file ../contexts.json` on each snapshot to record optional external conditions such as
a Maven profile, target framework, runtime, generator configuration or runner image.
For a root Maven unit a file could contain the following assertion with an illustrative digest.

```json
[
  {
    "kind": "unit",
    "id": "maven:pom.xml",
    "scope": "runtime",
    "sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  }
]
```

Use a retained unit ID, a member manifest path (`kind: "member"`) or a target ID (`kind: "target"`).
Use `--resolution-units` for unit and member IDs. `--targets` enables those observations too.
Each triple must be unique and must refer to an observed ID. Scope labels match
`[A-Za-z0-9][A-Za-z0-9_.-]{0,63}`. Digests are 64 lowercase hexadecimal digits.
The JSON array can contain up to 4,096 assertions and must fit 1 MiB before and after encoding.
Use opaque digests and non-sensitive labels. Keep raw environment values, host paths and credentials
out of this file. The caller owns digest derivation, authentication, freshness and cache policy.

Equal digests indicate agreement only for those supplied assertions. Coverage counts the union
of supplied keys. A scope present on one side only is unavailable. Subjects with no assertions
on either side have no equality evidence. With no matching scopes the section is unavailable.
A member that moved to a different unit or an unsupported unit adapter makes that context
incompatible. A target rule change affects target assertions independently. Inspect each row's
`reason` when compatible and incompatible assertions coexist.

## Compare earlier snapshots

Target inventory `1.3.0` reserves inspection budgets for artifacts and recognizes OCI
components within observed layouts. Comparisons with earlier target rules yield
`incompatible_target_rules`. Manifest facts version `3` adds ordered requirements and
Gradle declarations, decoded XML evidence and Gradle catalog table support.
Versions `1` and `2` remain readable, but direct deltas are unavailable for these
older facts with reason `incompatible_manifest_facts`.
The reader can still compare independent observations. To compare the affected sections,
capture both revisions with the same current observer.

## Go and limits

```go
options := dircuemap.SnapshotOptions{
    Map: dircuemap.Options{Source: "git", Revision: commit},
    Targets: &dircuemap.TargetLimits{Rows: 8192},
    Contexts: contexts,
    ScopeSHA256: selectionDigest,
}
snapshot, err := dircuemap.Snapshot(ctx, root, options)
```

Use `dircuemap.ParseGenerationContexts(data)` to parse the optional array.
Pass the original JSON byte slices to `dircuemap.CompareSnapshots(base, head)`.
Use `dircuemap.ReadSnapshot(data)` to validate and decode one document.
These APIs check the bundled schemas, source consistency, retained counts and cross-section
agreement on complete file digests. A conflicting complete read invalidates the saved document.
These checks cannot authenticate the producer.

Each input is limited to 32 MiB, one million JSON values, 64 nesting levels, 64 KiB strings
and 128-byte numeric tokens. Duplicate keys and invalid Unicode fail. Large snapshots can exceed
the comparison input limits. Select a narrower scope or omit unrelated observers on both sides.

**Narrowing scope can hide inherited inputs.** Prefer retaining the repository root
and omitting unrelated observers. A Git subtree and every directory scan set `selection.ancestor_inputs_uninspected`. The Markdown output adds a note when either side has it.

For a Git subtree, unit fingerprints and deltas become partial with `git_subtree_ancestor_inputs_uninspected`, and the unit comparison can be `unmappable` even when every selected file is identical.

A directory scan does not know whether it covers a whole repository, so the flag alone does not lower unit coverage. Local evidence can qualify units with `parent_outside_inventory`, `missing_central_package_input`, `msbuild_version_expression_unevaluated` or `outside_selected_inventory`. Some files above the scan root leave no reference inside it, including npm `overrides`, Yarn `resolutions`, a Go workspace and `Directory.Build.props`. A change to one of them can leave every unit `unchanged`. Scan from the common root to include those files.

Comparison retains at most 4,096 rows across sections, counting unit, input, declaration and
structural rows individually. Contexts and unassigned manifests each get up to 512 rows and
512 KiB. Changes take priority over gaps and equal rows within those sections. Units get up to 3 MiB, targets just under 4 MiB. Each delta is capped at 2,048 rows
and 1 MiB. Declaration values are limited to 2,048 bytes. Inspect `omitted_inputs` on units,
`delta_limit_reached` and the section reasons when limits bind. The output ceiling is 8 MiB.

Export the `snapshot`, `snapshot-compare`, `targets`, `manifest-facts` and `dependency-delta`
schemas with `dircue capabilities --schema NAME`. Use the producing executable's schema set.
