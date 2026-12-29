# Offline report reconciliation

`dircue reconcile` compares saved snapshot evidence with explicitly supplied package reports. It reads only the named snapshot, report and bindings files; it does not open paths found inside those documents or run package managers or report generators. Reports and bindings are data, and caller assertions do not authenticate their producers.

Capture a snapshot with targets, then reconcile it later, including after removing the checkout:

```sh
dircue snapshot --source git --rev HEAD --targets . > snapshot.json
dircue reconcile snapshot.json --attach cyclonedx-json=bom.json --bindings bindings.json --json > reconciliation.json
```

Repeat `--attach KIND=PATH` to compare multiple reports. Supported kinds are `cyclonedx-json` and `syft-json`. `--bindings FILE` reads a JSON array of caller assertions that associate a report SHA-256 with source and target information. An omitted binding does not assert complete coverage. Input files must be regular files. Attachment count, individual and aggregate bytes, JSON processing and output are bounded. Invalid or unsupported inputs return an error.

To scan a source and reconcile in one invocation, explicitly choose `--source directory` or `--source git` and supply the root path:

```sh
dircue reconcile --source git --rev HEAD --attach cyclonedx-json=bom.json --bindings bindings.json .
dircue reconcile --source directory --context-file contexts.json --selection-sha256 "$SELECTION_SHA256" --attach syft-json=report.json . --json
```

Live mode checks reconciliation limits, parses the bindings file and reads the bounded attachment files before scanning the source. It then captures target inventory and resolution evidence. Report decoding and checks against the snapshot use the same reconciliation path as saved mode. Git accepts `--rev` or `--tree`; live mode also accepts source controls such as `--workers`, `--tree-size`, `--max-file-bytes` and `--on-error`. `--git-shared-read-bytes` and the `--target-*` flags control live observer budgets using the same defaults as `snapshot --targets`. `--context-file` supplies scoped generation contexts, and `--selection-sha256` identifies the selected scope. These scan flags apply only to live mode.

Markdown is the default output; use `--json` for the structured result. `--max-components`, `--max-edges`, `--max-visits`, `--max-rows` and `--max-output-bytes` set shared reconciliation budgets; zero selects each default. Check coverage, reasons and omission counts before drawing conclusions from missing evidence.

## Bind a report to evidence

Use the exact lower-case SHA-256 of each input, including any trailing newline. In Git mode a caller can instead assert the exact Git tree object ID from the source. A commit ID, timestamp, file path or generator version cannot substitute for a tree. If both source assertions are supplied both must agree.

For example, when the project is `app/pom.xml`, this creates an assertion file using only local bytes. Set `coverage` to `complete` only when the caller can attest that the report covers that member and scope.

```sh
python3 - <<'PY' > bindings.json
import hashlib, json
from pathlib import Path

def digest(name):
    return hashlib.sha256(Path(name).read_bytes()).hexdigest()

print(json.dumps([{
    "report_sha256": digest("bom.json"),
    "snapshot_sha256": digest("snapshot.json"),
    "member_id": "app/pom.xml",
    "scope": "runtime",
    "coverage": "complete"
}]))
PY
```

- Read `unit_id` and `member_id` from `map.resolution_units.units[].id` and its `members`. A unique member implies its unit. A solution or workspace alone cannot assert coverage of an individual project.
- `target_id` identifies a `targets.entries[].id`, including loose artifacts. A binding that also supplies a member or unit must name an association recorded on that target and reproducible from the saved map. A scope hint is insufficient. An occurrence at the manifest can still identify a single binding to that manifest’s own target ID. It cannot identify a related artifact or distinguish multiple configurations for the same member. Target IDs are limited to 2,048 bytes.
- `source_tree` and `snapshot_sha256` describe caller assertions. `matched_assertion` records consistency with saved evidence. No producer identity, signature, completeness or freshness is authenticated. Unbound reports still show inventory and graph facts.
- `scope` names the package population. `framework` and `runtime` identify a target when applicable. These labels are caller assertions. `observed_frameworks` and `observed_runtimes` come from saved declarations. Multiple targets can name identical report bytes.
- `context_sha256` is an opaque caller digest for a generation configuration, such as a selected set of Maven profiles. Supply the same digest and scope when [saving contexts](SNAPSHOT_COMPARE.md). The most specific subject with saved contexts wins, in target, member, unit order. A different scope, missing counterpart or differing digest qualifies the result. A snapshot predating optional contexts can still support literal comparisons. When neither side includes context the state is `absent` and establishes no configuration equality.
- Use `root_ref_sha256` for a report-local root. Hash the UTF-8 bytes of the decoded CycloneDX `bom-ref` or Syft ID without surrounding quotes. A root can identify only one combination of unit, member, target, framework and runtime within a report. Use distinct roots for separate targets in an aggregate graph. Raw references and report paths are never followed.
- `coverage` is `unknown` by default. Use `partial` for selected subsets. An assertion of `complete` requires `scope` and cannot repair missing or ambiguous evidence.

Duplicate assertion keys, incompatible member or target selections, differing source identities asserted for the same bytes, and hashes that name no attachment are errors. A well-formed assertion that disagrees with the saved source is retained as a mismatch. The `report-bindings` and `reconciliation` schemas are available from `dircue capabilities --schema NAME`. Parsing also checks uniqueness, byte budgets and cross-document references that JSON Schema cannot express.

## Interpret a result

Reports are ordered by the SHA-256 of the exact bytes. Repeated identical bytes have a `copies` count, retain every distinct binding and contribute one inventory. Compare component indices and reference hashes only inside their originating report. Each `bindings[].id` identifies one canonical assertion. The `summary` combines observations, counts equivalent supported matches once per declaration and target context, and counts a disagreement when statuses differ or the same observation has distinct, nonequivalent package versions. Two different conflicts can therefore count as one disagreement. Inspect the individual rows even when there is agreement on a version. No report repairs an omission or a conflict in another report.

`shape` reflects observed input paths and caller subjects. A single subject is `per_target`, several independent subjects are `repo_wide`, and a lack of attribution is `unknown`. This says nothing about completeness. The set distinguishes a collection of per-target reports from an aggregate report. Each unit lists the number of components associated with it and the number of distinct reports claiming it, including zero. Consult omissions before interpreting missing rows.

- `components` includes metadata roots when present. `components_missing_purl` counts missing or withheld identities. `opaque_nodes` excludes document roots. `duplicate_purl_count` counts additional normalized occurrences, including across distinct documents in the summary. `hash_conflict` flags incompatible known hashes for a normalized identity anywhere in the set. This does not rewrite the local version evidence.
- `attributions` separates occurrences at exact normalized inputs, explicit caller mappings and graph traversal. A single target can claim unlocated components in a flat inventory. When occurrence locations and graph roots point to disjoint sets of members, attribution remains ambiguous. The result retains both observations. Several targets can share a descendant. Each `unattributed_sample` contains at most eight distinct normalized PURLs. Repeated occurrences still contribute to counts.
- `has_dependencies_graph` indicates a nonempty CycloneDX dependencies array or Syft dependency relationships. An identifiable root needs a caller reference, an attributable document root or an application with a unique observed location. Participation in an edge alone is insufficient. `rooted_units` distinguishes a missing entry from an explicit empty adjacency. `depth` records shortest observed distance from a root, including through cycles. `unreachable` counts disconnected components only when traversal from every identified root is complete. Check `graph_coverage`, unresolved references and traversal omissions separately from inventory and attribution coverage.
- Each comparison separates report-wide `presence`, member/target `attribution` and `direct_edge`. A flat inventory can support a literal package match with an unknown edge. A root cannot satisfy its own dependency. When a graph is present, a match or version conflict requires an observed direct edge from a root identified for that member and target. An unknown root, a transitive-only path, an unreachable component or missing relationship evidence leaves the comparison indeterminate, even with an exact manifest occurrence. An explicit root takes precedence over any inferred root. The optional field `observed_version` records an attributable version even when the declaration cannot be resolved. `version_conflict` describes different observed and declared literal versions, without claiming which version a build would restore.
- `missing_from_report` requires a matching source assertion, explicit member, compatible target and scope, complete caller coverage, a supported resolution adapter, a complete unit fingerprint, usable saved observations and a sufficiently comparable inventory. A misplaced, ambiguous, partial or unsupported observation stays `indeterminate`. An undeclared transitive package produces no unexpected-package finding.

## Literal rules

Each rule ID ends in `-direct-package-comparison-v1`. Comparisons use exact strings after safe PURL decoding unless a rule below specifies otherwise. No ranges, environment markers, build scripts, conditions, substitutions, restore graphs or package feeds are evaluated. `all` means all dependency scopes for the selected target. Exact supported declaration scope names can also be used.

For Go modules a CycloneDX group and name must reconstruct the exact module path when joined with a slash. For example, `example.org` and `lib/v2` identify `example.org/lib/v2`. Without a group the full path or its final segment can corroborate the PURL. PyPI, NuGet and Cargo package IDs have no group in these rules. A nonempty group makes the identity uncertain.

| Rule prefix | Identity and supported source forms | Limits and narrower scopes |
| --- | --- | --- |
| `maven` | `pkg:maven` group and artifact, literal direct version, default JAR | Runtime includes compile and runtime. Optional, classified, non-JAR and unresolved declarations remain qualified. The existing `map` attachment contract is unchanged. |
| `gradle` | `pkg:maven`, literal dependency or unambiguous default `libs.*` catalog entry | Runtime includes API, implementation and runtime configurations. Test configurations remain separate. Dynamic, platform, constraint and unsupported configuration evidence cannot establish a literal match. |
| `nuget` | `pkg:nuget`, case-insensitive IDs, literal `PackageReference` or unambiguous centrally supplied version | Use `all` and identify observed framework and runtime. A plain version is a minimum request. A different resolved version is indeterminate. The [direct link observer](NUGET_LINKS.md) supports `packages.lock.json` versions 1 and 2. Contradictory reference metadata prevents a definitive match. Conditions, private assets, floating versions, ambiguous metadata and legacy `packages.config` directness remain qualified. |
| `npm`, `pnpm`, `yarn` | `pkg:npm`, exact package or scoped name and pinned three-part version | Runtime covers dependencies. Test or development covers dev dependencies. Peer, optional, workspace ranges and aliases that require evaluation remain uncertain. |
| `go` | `pkg:golang`, case-sensitive full module path and direct semantic version | Use `all`. Ignore indirect requirements and check module path and major version compatibility. A different selected version or a replacement leaves the comparison indeterminate. |
| `python` | `pkg:pypi`, lower-case name with runs of dots, underscores and hyphens normalized to a hyphen, literal `==` pin | Runtime dependencies only. Numeric release tuples ignore leading zeros in each part and trailing zero parts. Other differing versions remain indeterminate. Conditional markers, extras and nonliteral versions cannot establish absence. |
| `cargo` | `pkg:cargo`, lower-case package name with underscores mapped to hyphens, including renamed registry dependencies with `=x.y.z` | Runtime, test and build correspond to normal, dev and build dependencies. Bare versions are ranges. Target-specific, optional and nonregistry declarations stay qualified. |

## Go API and resource bounds

Import `github.com/war-and-code/dircue/v2/dircuemap`. Supply bytes from the caller's own storage.

```go
bindings, err := dircuemap.ParseReportBindings(bindingBytes)
if err != nil {
    return err
}
result, err := dircuemap.Reconcile(snapshotBytes, []dircuemap.ReportAttachment{
    {Kind: "cyclonedx-json", Data: bomBytes},
    {Kind: "syft-json", Data: syftBytes},
}, dircuemap.ReconcileOptions{Bindings: bindings})
if err != nil {
    return err
}
return json.NewEncoder(w).Encode(result)
```

The decoder checks the supported CycloneDX 1.5/1.6 or Syft JSON envelope and consumed field shapes, including duplicate keys throughout. CycloneDX generator summaries accept legacy tool arrays, components and services, including scoped names such as `@cyclonedx/cdxgen`. Distinct retained producers or versions yield `multiple`. Unknown producer fields are bounded and ignored. Full upstream conformance validation remains outside the importer. Syft schema 16.1.10 is supported. An absent Syft schema limits coverage. Unsafe text, unmodeled qualifiers and inconsistent identities can withhold evidence.

A snapshot is bounded at 32 MiB. Supply at most 32 reports of up to 16 MiB each and 64 MiB total. Report JSON is limited to depth 64 and two million values in aggregate. Up to 1,024 assertions fit in a 1 MiB bindings file. Declaration and attribution joins share a one-million-step limit, including repeated target framework and runtime entries.

| `ReconcileLimits` field | CLI flag | Default | Maximum |
| --- | --- | ---: | ---: |
| `Components` | `--max-components` | 25,000 | 100,000 |
| `Edges` | `--max-edges` | 100,000 | 250,000 |
| `Visits` | `--max-visits` | 250,000 | 1,000,000 |
| `Rows` | `--max-rows` | 8,192 | 65,536 |
| `OutputBytes` | `--max-output-bytes` | 8,388,608 | 8,388,608 |

Zero selects defaults. Go callers can check the ranges before collecting evidence with `ReconcileLimits.Validate()`. Limits apply across the entire set in digest order. Comparisons and unit totals take priority over detailed component and attribution lists. Evidence limits qualify coverage and expose omissions, including when detail rows no longer fit. Counts can include processed observations whose detail rows were omitted. The summary tracks up to 65,536 distinct comparison keys. Malformed inputs, hard input limits or an output budget too small for the result envelope return an error.
