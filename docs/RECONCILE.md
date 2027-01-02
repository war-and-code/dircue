# Offline report reconciliation

`dircue reconcile` compares saved snapshot evidence with explicitly supplied package reports. It reads only the named snapshot, report and bindings files; it does not open paths found inside those documents or run package managers or report generators. Reports and bindings are data, and caller assertions do not authenticate their producers. For complete SBOM pipeline and baseline-harmonization architectures that use `reconcile` as an offline verification step, see the [CycloneDX SBOM pipeline guide](guides/CYCLONEDX_SBOM_PIPELINE.md) and the [incremental SBOM harmonization guide](guides/INCREMENTAL_SBOM_HARMONIZATION.md).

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
- `has_dependencies_graph` indicates a nonempty CycloneDX dependencies array or Syft dependency relationships. An identifiable root needs a caller reference, an attributable document root or an application with a unique observed location. Participation in an edge alone is insufficient. `rooted_units` distinguishes an absent entry from a recorded leaf. A CycloneDX entry without `dependsOn` is a leaf, as is an empty list. `depth` records shortest observed distance from a root, including through cycles. `unreachable` counts disconnected components only when traversal from every identified root is complete. Check `graph_coverage`, unresolved references and traversal omissions separately from inventory and attribution coverage.
- Each comparison separates report-wide `presence`, member/target `attribution` and `direct_edge`. A flat inventory can support a literal package match with an unknown edge. A root cannot satisfy its own dependency. When a graph covers that package ecosystem, a match or version conflict requires an observed direct edge from a root identified for that member and target. An unknown root, a transitive-only path, an unreachable component or missing relationship evidence leaves the comparison indeterminate, even with an exact manifest occurrence. An explicit root takes precedence over any inferred root. The optional field `observed_version` records an attributable version even when the declaration cannot be resolved. `version_conflict` describes different observed and declared literal versions, without claiming which version a build would restore.
- `missing_from_report` requires a matching source assertion, explicit member, compatible target and scope, complete caller coverage, a supported resolution adapter, a complete unit fingerprint, usable saved observations and a sufficiently comparable inventory. A misplaced, ambiguous, partial or unsupported observation stays `indeterminate`. An undeclared transitive package produces no unexpected-package finding.
- `snapshot.selection.ancestor_inputs_uninspected` is true for a directory scan. An npm override or shared build file above the scan root could then change a result without leaving evidence in the snapshot. Capture the common root when one exists.
- A Git subtree snapshot records `git_subtree_ancestor_inputs_uninspected` on affected units. Every ecosystem treats their version comparisons as `indeterminate`, even if a reported version equals the literal in a selected manifest. Reconcile a fresh snapshot of the repository root to include ancestor inputs.

A package range or managed version can establish presence, directness and absence independently of version equality. Among multiple versions, a depth-one candidate takes precedence over deeper candidates. Conflicting direct versions remain ambiguous. A missing version preserves known attribution and directness. If the root lost outgoing edges, another direct version could be hidden. In either case the comparison stays indeterminate. All candidate indices are retained. A graph confined to another ecosystem leaves flat evidence usable. When no participating ecosystem can be identified, graph checks remain conservative.

CycloneDX `composition_aggregates` records distinct aggregate claims. Unknown or incomplete compositions make `inventory_coverage` partial and block absence. Components they list can still match. An aggregate this version does not recognize counts as incomplete, and its text is not retained. Complete and unspecified compositions still require independent coverage evidence. Component `scope` is retained when present and excluded components cannot support runtime matches. Unknown component types remain opaque. Non-package records such as files, containers and operating systems still contribute to counts. They do not block absence when they have no PURL or no dependency entry. A package without a dependency entry makes `graph_coverage` partial, but it cannot hide another package from the inventory.

## Literal rules

Each rule ID ends in `-direct-package-comparison-v1`. Comparisons use exact strings after safe PURL decoding unless a rule below specifies otherwise. No ranges, environment markers, build scripts, conditions, substitutions, restore graphs or package feeds are evaluated. `all` means all dependency scopes for the selected target. Exact supported declaration scope names can also be used.

Only NuGet lock contents participate in direct version comparison. Other lockfiles can affect unit coverage or identity. A stale NuGet request or conflicting resolution blocks a match. Shared MSBuild declarations require evaluation and qualify coverage. In-scope Maven parents contribute inherited declarations and managed scope. A parent with unmodeled dependency expressions cannot establish an inherited version match. Local BOM imports contribute managed scopes only. Conflicting imported scopes, an unavailable BOM that could supply the scope, an unresolved parent, or a child redeclaration that omits a parent’s explicit scope leave the scope unknown. An unknown scope prevents `missing_from_report`, because a test or provided dependency can be absent for good reason. It does not prevent a match or a version conflict. A child's explicit scope remains usable when the parent is the only input gap.

Maven arguments, JVM options and settings can change a property. They cannot change a version or identity that a POM states literally, so `maven_config_uninspected` qualifies only declarations that use a property. Maven extensions can run code and still qualify the whole unit. Unevaluated profiles and activation conditions can affect a child through the reactor root, a resolved parent or an imported BOM. In those cases the comparison stays `indeterminate` with `unevaluated_resolution_conditions`.

Literal Gradle plugin blocks and plugin applications are accepted only for `java`, `java-library`, `application`, `war`, `groovy` and `scala`. Kotlin, Spring Boot, convention and third-party plugins remain qualified. Gradle settings plugins, applied scripts and settings code that uses the `gradle` object qualify the entire build, including members with only core JVM plugins. Catalog overrides, conditional or interpolated settings, build file redirects and non-repository directives in `dependencyResolutionManagement` can change versions throughout the build. A plain `repositories { ... }` block and a literal `repositoriesMode` leave version comparisons available. Rules in a build script can also change what a declaration resolves to. A forced version, substitution, exclusion, dependency lock, change to a configuration's dependencies or unrecognized call on a configuration qualifies the whole build. Reading a configuration, caching settings and an exclusion inside one dependency do not.

Python uv overrides, constraints, exclusions and sources qualify the named packages. So do npm `overrides`, Yarn `resolutions`, pnpm overrides and patched dependencies. A pnpm selector such as `foo@1.0.0 > bar` qualifies both named packages. A selector that cannot be safely parsed qualifies every declaration in the unit. A lifecycle script at the Node workspace root can affect every member. A member's script alone does not qualify its siblings.

Reconciliation reads only the saved evidence. Regenerate a snapshot after upgrading dircue to capture updated selector and settings qualifications.

For Go modules `goarch`, `goos` and `type=module` may qualify a PURL without changing the module key. A CycloneDX group and name must reconstruct the exact module path when joined with a slash. For example, `example.org` and `lib/v2` identify `example.org/lib/v2`. Without a group the full path or its final segment can corroborate the PURL. PyPI, NuGet and Cargo package IDs have no group in these rules. A nonempty group makes the identity uncertain.

| Rule prefix | Identity and supported source forms | Limits and narrower scopes |
| --- | --- | --- |
| `maven` | `pkg:maven` group and artifact, literal direct version, default JAR | Runtime includes compile and runtime. Optional, classified, non-JAR and unresolved declarations remain qualified. The existing `map` attachment contract is unchanged. |
| `gradle` | `pkg:maven`, literal dependency or unambiguous default `libs.*` catalog entry | Runtime includes API, implementation and runtime configurations. Test configurations remain separate. A plain version is a minimum request, so a different reported version is indeterminate. Dynamic, platform, constraint and unsupported configuration evidence cannot establish a literal match. |
| `nuget` | `pkg:nuget`, case-insensitive IDs, literal `PackageReference` or unambiguous centrally supplied version | Use `all` and identify observed framework and runtime. A plain version is a minimum request. A different resolved version is indeterminate. The [direct link observer](NUGET_LINKS.md) supports `packages.lock.json` versions 1 and 2. Contradictory reference metadata prevents a definitive match. Conditions, private assets, floating versions, ambiguous metadata and legacy `packages.config` directness remain qualified. |
| `npm`, `pnpm`, `yarn` | `pkg:npm`, exact package or scoped name and pinned three-part version | Runtime covers dependencies. Test or development covers dev dependencies. Peer, optional, workspace ranges and aliases that require evaluation remain uncertain. An optional entry can replace a regular entry with the same name, so it also prevents absence for that entry. |
| `go` | `pkg:golang`, case-sensitive full module path and direct semantic version | Use `all`. Ignore indirect requirements and check module path and major version compatibility. A different selected version or a replacement leaves the comparison indeterminate. |
| `python` | `pkg:pypi`, lower-case name with runs of dots, underscores and hyphens normalized to a hyphen, literal `==` pin | Runtime dependencies only. Numeric release tuples ignore leading zeros in each part and trailing zero parts. Other differing versions remain indeterminate. Conditional markers and extras remain qualified. |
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

The decoder checks the supported CycloneDX 1.5/1.6/1.7 or Syft JSON envelope and consumed field shapes, including duplicate keys throughout. CycloneDX generator summaries accept legacy tool arrays, components and services, including scoped names such as `@cyclonedx/cdxgen`. Distinct retained producers or versions yield `multiple`. Unknown producer fields are bounded and ignored. Full upstream conformance validation remains outside the importer. Syft schema 16.1.10 is tested. Other 16.x.y schemas must pass the same shape checks and carry a partial-coverage warning. A 16.1.x report can still establish absence. Another revision can support a match but not absence, because it could describe packages in a way this reader does not see. An absent Syft schema limits coverage. Unsafe text, unmodeled qualifiers and inconsistent identities can withhold evidence.

A snapshot is bounded at 32 MiB and 1,000,000 JSON values. See [joining direct deltas](DEPENDENCY_DELTAS.md#joining-comparison-and-reconciliation) for the member and package keys. Supply at most 32 reports of up to 16 MiB each and 64 MiB total. Report JSON is limited to depth 64 and two million values in aggregate. Up to 1,024 assertions fit in a 1 MiB bindings file. Declaration and attribution joins share a one-million-step limit, including repeated target framework and runtime entries.

| `ReconcileLimits` field | CLI flag | Default | Maximum |
| --- | --- | ---: | ---: |
| `Components` | `--max-components` | 25,000 | 100,000 |
| `Edges` | `--max-edges` | 100,000 | 250,000 |
| `Visits` | `--max-visits` | 250,000 | 1,000,000 |
| `Rows` | `--max-rows` | 8,192 | 65,536 |
| `OutputBytes` | `--max-output-bytes` | 8,388,608 | 8,388,608 |

Zero selects defaults. Go callers can check the ranges before collecting evidence with `ReconcileLimits.Validate()`. Limits apply across the entire set in digest order. Comparisons and unit totals take priority over detailed component and attribution lists. Evidence limits qualify coverage and expose omissions, including when detail rows no longer fit. Counts can include processed observations whose detail rows were omitted. The summary tracks up to 65,536 distinct comparison keys. Malformed inputs, hard input limits or an output budget too small for the result envelope return an error.

Use `errors.Is` with `dircuemap.ErrReportTooLarge`, `ErrUnsupportedReportVersion`, `ErrInvalidReportFormat` or `ErrInvalidReportBinding`. Attachment diagnostics use the original zero-based input index and SHA-256 of the exact bytes when available. Oversized and unreadable inputs can fail before hashing. `ReconciliationSchemaVersion` identifies the result contract.

## Reason catalog

Reasons can appear on the result, individual reports or comparison rows. New codes may be added. Preserve unknown codes and use the accompanying coverage and status when interpreting them.

| Code | Meaning | Suggested check |
| --- | --- | --- |
| `ambiguous_manifest_declarations` | Several observations describe one manifest. | Remove duplicate project IDs or regenerate the snapshot. |
| `ambiguous_subject_roots` | Multiple roots describe the same subject. | Bind one unique root per target. |
| `ambiguous_unit_inputs` | Input paths repeat within a unit. | Rebuild the inventory with unique paths. |
| `attribution_incomplete` | Some components lack a unique owner. | Supply member bindings or exact manifest occurrences. |
| `cargo_configuration_unevaluated` | Cargo configuration can redirect packages. | Check patch and source tables. |
| `component_excluded_from_runtime` | Only excluded components support the candidate. | Inspect the producer's runtime selection. |
| `component_limit_reached` | The shared component budget ran out. | Raise --max-components or split reports. |
| `component_location_withheld_or_unconfined` | A location is unsafe or conflicts with its access path. | Regenerate source-relative occurrences. |
| `composition_incomplete` | The producer describes an incomplete or unknown composition. | Supply an inventory covering the requested population. |
| `conditional_or_nonregistry_cargo_dependency` | Cargo uses target, optional or nonregistry semantics. | Inspect features, targets and source selection. |
| `conditional_or_unresolved_declaration` | A declaration needs evaluation. | Check active conditions in the generating build. |
| `conflicting_component_identity` | Component identity fields or hashes conflict. | Check producer metadata and duplicate references. |
| `conflicting_package_hashes` | One package has incompatible hashes in the report set. | Verify artifact provenance across reports. |
| `context_unverified_or_mismatched` | A generation digest or scope lacks a matching assertion. | Bind the same scoped context on both sides. |
| `declaration_limits_changed` | Declaration observer budgets differ. | Use the same budgets for both observations. |
| `declaration_member_unobserved` | Evidence is outside the retained member list. | Capture the owning build. |
| `declaration_retention_incomplete` | Files, facts or diagnostics were omitted. | Inspect snapshot limits and regenerate. |
| `declaration_value_limit` | A declaration field exceeds the retained size. | Inspect long paths or values at source. |
| `declaration_work_limit` | The static declaration work budget ran out. | Reduce the number of inputs per snapshot. |
| `dependency_scope_incompatible_or_unmodeled` | The requested scope does not establish this dependency. | Select a compatible report population. |
| `dependency_scope_not_attested` | The assertion lacks a known scope. | Provide the actual scope in the binding. |
| `different_literal_version` | Comparable literal versions differ. | Review the observed artifact and manifest. |
| `direct_relationship_not_observed` | Only a deeper path or a disconnected component was observed. | Inspect the root and direct edges. |
| `duplicate_component_reference` | A reference identifies several nodes. | Generate unique document-local references. |
| `duplicate_or_colliding_declarations` | Several declarations normalize to the same key and scope. | Disambiguate declarations at source. |
| `edge_limit_reached` | The report set exceeded the edge budget. | Raise --max-edges or supply smaller graphs. |
| `git_subtree_ancestor_inputs_uninspected` | The selected Git subtree excludes potential ancestor inputs. | Capture the full repository and bind the report to that snapshot. |
| `go_replacement_unevaluated` | A module replacement can alter the selected package. | Check go.mod and go.work replacements. |
| `gradle_platform_or_constraint_not_direct` | The evidence describes a platform or constraint. | Check direct Gradle dependencies separately. |
| `graph_entry_ambiguous` | A dependency adjacency is specified more than once. | Consolidate entries by reference. |
| `graph_incomplete` | Some graph relationships remain unknown. | Check missing nodes, adjacency entries and limits. |
| `graph_root_unknown` | The dependency graph lacks an attributable root. | Identify the report root in a binding. |
| `incompatible_declaration_ecosystem` | The declaration and resolution adapter disagree. | Regenerate matching project and unit evidence. |
| `incompatible_declarations` | Declaration providers or selections differ. | Use a supported declaration provider. |
| `incompatible_manifest_facts` | Manifest fact formats differ or are unsupported. | Regenerate facts with a compatible version. |
| `incompatible_resolution_adapter` | The unit adapter version is unsupported. | Use a matching snapshot producer. |
| `incompatible_rules` | Resolution rule sets are incompatible. | Use the same supported resolution rules. |
| `incomplete_inventory` | The resolution inventory is partial. | Inspect file selection and inventory limits. |
| `incomplete_manifest_input` | The member lacks a complete observed input. | Include its readable manifest in the snapshot. |
| `incomplete_member_coverage` | A complete member population is unproven. | Check unit inputs, fingerprint and coverage assertion. |
| `incomplete_package_evidence` | Identity, graph or composition gaps prevent absence. | Inspect report reasons and supply complete evidence. |
| `incomplete_report_evidence` | Inventory, root edges or traversal were incomplete. | Inspect report schema, omissions and visit limits. |
| `incomplete_static_declarations` | The unit can declare packages that have no row, or static parsing produced diagnostics for this member. | Inspect declaration diagnostics, build logic, dynamic fields and parents outside the scan. |
| `inherited_declarations_unreconciled` | Shared or imported declarations require build evaluation. | Check imports and effective dependencies for the member. |
| `inventory_missing` | Only metadata identifies the inventory. | Include an explicit components array. |
| `join_work_limit` | Attribution and comparison work exhausted the shared budget. | Reduce fan-out or split the report set. |
| `legacy_member_unobserved` | A legacy packages file lacks a confirmed project. | Capture its project and association. |
| `legacy_packages_config_directness_unknown` | A legacy package may be transitive. | Check project references or migrate to PackageReference. |
| `legacy_packages_directness_unknown` | The snapshot contains packages.config evidence. | Inspect legacy directness separately. |
| `manager_hook_unevaluated` | A package manager hook can affect resolution. | Inspect the hook outside dircue. |
| `manager_plugins_unevaluated` | Package manager plugins can affect resolution. | Inspect plugin behavior. |
| `maven_config_uninspected` | Project Maven configuration may change a property that this declaration uses, or an extension may change the build. | Review effective Maven arguments and settings. |
| `maven_extension_uninspected` | A Maven extension can change the model. | Inspect the extension and effective POM. |
| `maven_inherited_scope_unknown` | The package is absent, but inheritance or BOM management leaves its scope uncertain. | Capture the parent and BOM chains or state the scope explicitly. |
| `member_coverage_unverified` | No matching member was asserted. | Bind the exact observed member. |
| `missing_declaration_observation` | Declarations are absent or unsupported. | Capture declarations with the current producer. |
| `missing_inventory` | Resolution inventory was not captured. | Include resolution units in the snapshot. |
| `missing_legacy_packages_declarations` | The legacy package file has no retained declarations. | Check selection and declaration limits. |
| `missing_manifest_declarations` | The member lacks saved declarations. | Inspect manifest support and omissions. |
| `missing_manifest_facts` | Static manifest evidence is unavailable. | Capture a new snapshot with resolution units. |
| `missing_or_ambiguous_default_catalog` | A Gradle alias cannot be identified uniquely. | Check the default version catalog. |
| `missing_or_truncated_input` | Manifest facts were truncated. | Review observer limits and reduce input size. |
| `missing_selection` | Snapshot selection details are absent. | Regenerate with the current snapshot command. |
| `missing_unit_observation` | Unit details are unavailable. | Include the relevant unit in the scan. |
| `node_overrides_unevaluated` | A Node override names this package, or its selectors cannot be limited to named packages. | Inspect overrides in the workspace. |
| `nuget_dependency_scope_unobserved` | PackageReference alone cannot identify the requested asset population. | Use all only for a complete all-scope report. |
| `nuget_lock_request_differs` | The lock request differs from the declaration. | Refresh the lock for the bound target. |
| `nuget_lock_resolution_differs` | The reported version contradicts a lock resolution. | Verify target groups and the reported restore. |
| `nuget_metadata_or_static_semantics_unavailable` | Reference metadata or lock semantics are uncertain. | Inspect conditions, central inputs and lock diagnostics. |
| `occurrence_graph_disagreement` | Graph ownership conflicts with occurrence paths. | Verify root bindings and producer locations. |
| `optional_or_peer_dependency` | Optional or peer installation is uncertain, including an optional entry that repeats a regular one. | Inspect the selected installation. |
| `optional_or_unresolved_dependency` | Maven optionality precludes a definitive result. | Check the effective POM. |
| `output_limit_reached` | Detail rows did not fit. | Increase row or byte budgets within bounds. |
| `package_attribution_or_identity_uncertain` | Ownership, directness or version identity is ambiguous. | Inspect component indices, occurrences and root edges. |
| `package_url_withheld_or_invalid` | An identity is missing or unsafe to retain. | Inspect the original report and supply safe PURLs. |
| `partial_report` | One or more reports have limited coverage. | Inspect each report's reasons. |
| `registry_observer_changed` | Registry evidence uses different scopes or versions. | Regenerate with consistent registry settings. |
| `report_schema_unavailable` | The Syft report omits its schema. | Use a schema-stamped report. |
| `report_schema_untested` | A shape-compatible Syft 16.x version differs from the tested version. Outside 16.1.x it also prevents absence. | Verify producer compatibility or use 16.1.10. |
| `resolution_inventory_incomplete` | The unit inventory omitted manifests or has incomplete selection. | Review unassigned evidence and scan budgets. |
| `resolution_limits_changed` | Resolution observer limits differ. | Use consistent scan settings. |
| `resolution_units_unavailable` | The snapshot has no resolution units. | Capture with --resolution-units or --targets. |
| `root_binding_unresolved` | The asserted root is missing, conflicting or ambiguous. | Check the reference digest and local ownership. |
| `runtime_identifier_incompatible` | The asserted runtime is outside the observed list. | Bind an observed runtime. |
| `runtime_identifier_not_attested` | The project names runtimes but none was asserted. | Specify the generating runtime. |
| `selection_limits_changed` | Selection controls differ. | Align scan limits and error policies. |
| `selection_scope_changed` | Source mode or caller selection digest differs. | Reproduce the requested selection. |
| `source_unverified_or_mismatched` | No matching source assertion exists. | Check the snapshot digest or source tree. |
| `summary_limit_reached` | Distinct observations exceeded the summary limit. | Split the inputs and inspect rows. |
| `target_context_limit` | Framework or runtime evidence exceeded its limit. | Narrow the target population. |
| `target_framework_incompatible` | The asserted framework was not observed. | Bind the generating framework. |
| `target_framework_not_attested` | A framework assertion is required. | Specify the observed target framework. |
| `unevaluated_resolution_conditions` | Build logic or configuration can affect resolution. | Inspect conditions, plugins and configuration inputs. |
| `unreachable_components` | Some components are disconnected from known roots. | Check root coverage and graph structure. |
| `unresolved_declaration_identity` | A package key is not safely comparable. | Check literal names and withheld values. |
| `unresolved_declaration_version` | The version is missing, managed, ranged or otherwise nonliteral. | Inspect presence and directness independently. |
| `unresolved_dependency_scope` | The dependency population is unclear. | Inspect explicit or inherited scope. |
| `unresolved_graph_reference` | An edge endpoint cannot be resolved uniquely. | Correct dangling or duplicate references. |
| `unresolved_target_context` | Framework or runtime expressions are unresolved. | Check effective build properties. |
| `unsupported_cargo_dependency_scope` | The Cargo section is unsupported. | Check the manifest section and targets. |
| `unsupported_component_type` | An unknown component kind was retained as opaque. | Inspect the original component type. |
| `unsupported_composition_aggregate` | A composition uses an aggregate value that this version does not recognize. | Treat the inventory as incomplete, or check the producer. |
| `unsupported_dependency_classifier` | The Maven classifier needs separate artifact selection. | Verify the classified artifact. |
| `unsupported_dependency_type` | The declaration requires a non-default Maven artifact. | Inspect packaging and type. |
| `unsupported_ecosystem` | No comparison rule covers the unit. | Inspect declarations and report evidence directly. |
| `unsupported_gradle_configuration` | A configuration has no supported scope mapping. | Check the build's dependency configuration. |
| `unsupported_python_environment_syntax` | Python environment configuration is not fully modeled. | Inspect uv.toml and environment options. |
| `unsupported_python_extras` | Python extras change the requested dependency set. | Inspect selected extras. |
| `uv_constraint_dependencies_unevaluated` | uv constrains the selected package. | Check the normalized package in constraint-dependencies. |
| `uv_exclude_dependencies_unevaluated` | uv excludes the selected package. | Check the normalized package in exclude-dependencies. |
| `uv_override_dependencies_unevaluated` | uv overrides this package's requirement. | Check the normalized package in override-dependencies. |
| `uv_sources_unevaluated` | uv redirects this package's source. | Inspect its tool.uv.sources entry. |
| `version_comparison_unresolved` | The version rule cannot establish equivalence or conflict. | Check for a missing version or an unsupported constraint. |
| `visit_limit_reached` | Traversal exhausted the visit budget. | Raise --max-visits or reduce roots. |
