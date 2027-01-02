# Compatibility policy

## Version 2

The Go module is `github.com/war-and-code/dircue/v2`. The complete supported Go library surface is `github.com/war-and-code/dircue/v2/dircuemap`, `github.com/war-and-code/dircue/v2/pkg/mapdoc` and `github.com/war-and-code/dircue/v2/schema`. Go treats v1 and v2 types as distinct. See the [Go API](GO_API.md) and [snapshot migration guide](SNAPSHOT.md).

Across v2 releases the documented Go functions, types and fields remain source compatible. Use keyed struct literals to allow additive fields. The root package and `cmd/dirq` are commands. All `internal/` packages, including build-system parsers and embedded dependencies, are private.

The [Python wheel API](PYTHON_API.md) supports Python 3.10+ on the published wheel platforms. The `dircue` functions `get_binary_path`, `version`, `run`, `snapshot`, `compare_snapshots`, `reconcile`, `map` and `scope`, their documented arguments and returns, and the `DircueError` hierarchy and diagnostic attributes are supported throughout v2. New optional keywords may be added. Private modules, exception wording and the installation path are implementation details. Returned JSON follows the corresponding CLI document versions. Check coverage before interpreting missing evidence.

Install either command from the v2.0.0 tag, or build a checkout with `make build`.

```sh
go install github.com/war-and-code/dircue/v2@v2.0.0
go install github.com/war-and-code/dircue/v2/cmd/dirq@v2.0.0
```

Some report values changed from 1.12.0 in four maintenance releases.

- [1.12.1](releases/1.12.1.md) removed user information, queries and fragments from supported deployment URLs. Terraform `ref=` and build context fragments can still retain recognizable Git revisions. Remote build contexts became `external`. The patch also screened sensitive Maven versions, archive names, registry labels and Python dependency markers.
- [1.12.2](releases/1.12.2.md) restored Docker action tags and supported digests, excluded withheld images from relationship matching, and corrected project ownership and executable naming.
- [1.12.3](releases/1.12.3.md) withheld credentials written in .NET, Maven and Gradle project files. It also maps a repository with a top-level directory named like a Windows drive, without that directory, where earlier versions failed.
- [1.12.4](releases/1.12.4.md) withheld `NuGetLockFilePath` values that look like a URL or a credential from every lockfile report and reports such a lockfile as `indeterminate`.

Version 2.0.0 carries these fixes into snapshots and extends version screening to credential-like prerelease and build identifiers, including Cargo package and workspace versions. A resolution condition can name one `package`. Gradle settings and build logic that can change dependency resolution qualify the unit fingerprint and version comparisons. Regenerate saved snapshots to capture the new conditions and use the same version for both sides of a comparison.

Version 2.0.0 raises the default registry configuration limit from 64 to 512 files per ecosystem. The maximum stays 4,096. A repository with more than 64 of these files in one ecosystem can report more declarations, and its registry coverage can change from `partial` to `complete`. For other repositories only the recorded limit changes, so saved registry reports and maps can still differ from 1.12 in that value. To keep the 1.x default:

- Pass `--registry-configurations-per-ecosystem 64` to `analyze registries`, `analyze all --registries` or `snapshot`.
- Pass `--set registries.max_configurations=64` to `map`.
- Set `RegistryMaxConfigurations` to 64 on `dircuemap.Options` in Go.

See [ecosystem budgets](ECOSYSTEM_BUDGETS.md) for the other limits.

Version 2.0.0 adds a [`lockfile`](RESOLUTION.md#lockfile-state) object to dependency units and more [package managers](PACKAGE_MANAGERS.md) to the inventory. The rule set name stays the same.

- Projects of package managers that 1.12 ignored, such as CocoaPods, Conan and Conda, become units. These units always have partial coverage, so a comparison of a repository that uses one is uncertain.
- Known lockfiles without an owner appear under `unassigned` as `unowned_lockfile`.
- Files named like a lockfile that no rule covers appear under `unassigned` as `unrecognized_lockfile_name`.
- New reason codes, managers and units can appear in any later 2.x release. Accept values that you do not know.
- The Gradle adapter moves from `gradle-local-inputs-v1` to `gradle-local-inputs-v2` because a complete digest now includes `buildscript-gradle.lockfile` and `settings-gradle.lockfile`. Readers accept both versions. Comparing a unit from each reports incompatible rules, not changed inputs. Maps from versions before 2.0.0 have no `lockfile` object and remain readable.

Readers accept maps and snapshots without the `lockfile` object.

Version 2 retains the documented legacy commands. The new `snapshot` command emits a JSON envelope with its own schema version. Read each nested section according to its own version and coverage. See the [release notes](releases/2.0.0.md).

## 1.x compatibility surfaces

dircue 1.0 establishes a public contract centered on the directory map ([issue #81](https://github.com/war-and-code/dircue/issues/81)). This document lists the surfaces that keep their documented meaning across 1.x releases, and what is deliberately excluded. It complements [DESIGN_PRINCIPLES.md](DESIGN_PRINCIPLES.md), which explains why documented compatibility surfaces matter.

Anything not listed here is not covered. If a downstream consumer depends on unspecified behavior, the right next step is an [issue](https://github.com/war-and-code/dircue/issues) proposing that we cover it explicitly.

The surfaces below retain their documented meanings across 1.x releases. Compatibility tests compare exact outputs for fixed fixtures where applicable. That does not freeze classification data, detected findings, tool versions, or all report bytes: upstream language patterns and supported analysis can improve. Changes belong in `CHANGELOG.md` and focused regression tests. A harness exception does not authorize breaking an established CLI or report contract: those changes require the versioning and migration described below. Diagnostic-text exceptions apply only to wording explicitly left unfrozen.

- **Go packages in 1.x.** The supported packages were `dircuemap` and `pkg/mapdoc` under the original module path without the `/v2` suffix. Packages under `internal/` are private. Use keyed literals for exported structures because new fields may be added.
- **Command names.** `dircue` and `dirq` run the same program with the same flags, exit statuses and machine-readable output. Help and usage text show the invoked name. Both names ship in archives, wheels and images built from the `Dockerfile`. For 1.x only, the two `go install` entry points were the original module root and its `cmd/dirq` subpackage.
- **The directory map.** `dircue map` and its subcommands (`map compare`, `map locate`, `map route`, `map settings`), with their documented flags, `--preset` names, `--set` setting names, and `--attach` report kinds. The map document (`schema/map.schema.json`, `schema_version` 1.0.0), the forest document (`schema/forest.schema.json`), the comparison document (`schema/map-compare.schema.json`) and the run-statistics document (`schema/stats.schema.json`) keep every documented field, type and meaning. Also frozen:
  - node kinds, edge types and coverage statuses: `complete`, `partial`, `unknown`, `not_run`, `tool_error`;
  - the rule that `complete` means exhaustive evidence for its scope;
  - stable node and edge IDs, derived from paths, declared names and kinds, so the same tree yields the same IDs at any location, worker count or host.

  New node kinds, edge types, properties, coverage reasons and interface or capability names may be added. Consumers must ignore values they do not recognize. Reason codes are stable in the same additive sense as warning codes. The set of facts the map observes improves within 1.x: a newer release may find more, or classify something more precisely. Such changes are listed in `CHANGELOG.md`.
- **Legacy Linguist CLI.** `dircue` with no subcommand emits the language-keyed directory JSON when invoked with `--json`, and the Linguist plain-text layout otherwise. These flags keep their documented behavior, defaults, and short forms: `-j/--json`, `-b/--breakdown`, `-s/--strategies`, `-r/--rev`, `--tree`, `-t/--tree-size`, `--source`, `--on-error`, `--workers`, `--max-file-bytes`, `-v/--version` and `-h/--help`. The language-percentage string encoding, including the legacy `"NaN"` for an attribute-forced language on an empty file, is part of the contract.
- **`analyze` subcommands and flags.** The names, applicable flags, and documented output shapes of `analyze languages`, `analyze ecosystems`, `analyze frameworks`, `analyze discovery`, `analyze metrics`, `analyze projects`, `analyze declarations`, `analyze environments`, `analyze focus`, `analyze availability`, `analyze explain`, `analyze graph`, `analyze packages`, `analyze rules`, `analyze registries`, `analyze formats`, `analyze structure`, and `analyze all` (with its module toggles) are frozen. Enum values (`--source auto|git|directory`, `--on-error fail|continue`, `--metrics-scope source|text`) are frozen as well; adding a new value counts as an additive change.
- **`compare` and `plan`.** The saved-report readers accept the JSON their producers emit for the documented supported profile versions and input families, with the documented `--module` names and positional argument shapes. A valid aggregate report is not necessarily supported by every comparison or planning module.
- **`capabilities` outputs.** `capabilities --json` (planner descriptor), `capabilities --cli --json` (CLI catalog), `capabilities --guide[ --json]` (offline guide), and `capabilities --schema NAME` (Draft 2020-12 schema export) keep their documented `kind`, top-level fields, and schema identifier scheme (`https://dircue.invalid/schema/…`). The set of valid schema names is additive-only.
- **JSON schema families.** The bundled schemas under `schema/` are the reference for what a dircue JSON output contains: the aggregate `profile` and the standalone `languages`, `assessment`, `lockfiles`, `availability`, `capabilities`, `cli-capabilities`, `comparison`, `declarations`, `environments`, `explanation`, `findings`, `focus`, `formats`, `guide`, `hotspots`, `planning`, `map`, `map-compare`, `map-scope`, `content`, `manifest-facts`, `dependency-delta`, `snapshot`, `snapshot-compare`, `targets`, `reconciliation`, `report-bindings`, `forest` and `stats` documents. Fields present in a 1.x schema stay present, with the same types and semantics. The reserved `$defs["_dircue_bundled_resources"]` key is part of the export contract; do not add a definition with that name to a source schema.
- **`schema_version`.** Versioned report families carry a `schema_version`; legacy language JSON does not. JSON Schema documents also carry their own identifiers. An incompatible report change requires an explicit migration rather than silently reusing an existing version. The aggregate profile schema currently tops out at `1.10.0`; adding a new module in a 1.x release bumps that minor version. Standalone schemas keep their own numbers.
- **Exit statuses.** `0` on success, `1` for handled errors. The `check exit before consuming stdout` rule from the README is part of the contract. `map compare --exit-code`, added in 1.1, explicitly selects outcome exits: `0` for observed unchanged, `1` for observed changed, `2` for uncertainty under its default policy, and `3` for handled errors. Comparison outcomes follow a complete report on stdout and have no error diagnostic; handled errors write diagnostics to stderr. Without the flag, handled errors keep exit `1`. Note the SIGPIPE caveat below.
- **stdout/stderr discipline.** Machine-readable output goes to stdout only; process diagnostics go to stderr. Module diagnostics may also be represented in reports. Legacy language JSON has no warning field, so its warnings are available only on stderr.
- **Boundary guarantees.** Built-in profiling is offline and does not execute inspected content. Directory containment, explicit caller inputs, Git object storage, and the trusted optional worker have distinct boundaries; see [SECURITY.md](../SECURITY.md). Documented resource controls retain their meanings. They are not hard operating-system memory or CPU limits.

### Git source selection in 1.12

Automatic selection now confines Git metadata to the requested scan root. Earlier versions could follow an external `.git` or `commondir` pointer. A direct scan of such a linked worktree or submodule now fails instead of opening that storage implicitly. To keep using committed content in a trusted checkout, pass `--source git` or set `Options.Source` to `"git"` in `dircuemap.Build`. This does not override the confinement of scope, history or forest scans. See [Git source layouts](GIT_SOURCE_LAYOUTS.md).

A bare store still selects directory mode under `auto`. The new `git_bare_directory` warning and map content reason distinguish this case. Explicit Git subtree maps mark content and language coverage partial with `git_subtree_ancestor_attributes_uninspected`. This qualification leaves the selected tree identity intact.

### SIGPIPE caveat

When stdout is closed by a downstream reader (`dircue --json . | head`), dircue may exit with the standard Unix SIGPIPE status (`141`) rather than `0`. Consumers that must treat that case as success should read all of stdout before closing. This matches Go's default runtime behavior and is not classified as an error.

## Exclusions from the 1.x contract

- **stderr text.** The exact wording of warnings, spelling suggestions, and diagnostic messages is not part of the contract. Warning **codes** (for example `tree_size_limit`, `file_read_error`, `non_regular_file`, `invalid-global-json`) are stable. New codes may be added; codes are not silently removed within 1.x.
- **Warning presence in JSON.** Warnings in a report's `warnings[]` array are diagnostic evidence. Their code set is stable in the additive sense above. Consumers should preserve unknown codes and use module status and coverage to determine completeness; an unfamiliar warning must not be treated as evidence that analysis succeeded completely.
- **Help text and long descriptions.** The commands and their flags are contract; the copy that explains them is not.
- **JSON object-key order.** As stated in the README, key order is not part of the contract. Ordering of arrays is documented per-module (the language and metrics arrays are stably ordered, file breakdowns follow Linguist's rules, and so on).
- **Performance.** Measured elapsed time, allocation, and peak RSS are workload- and host-dependent. We record the workload and the result when claiming a speedup and investigate regressions before release. No universal latency or memory guarantee is implied.
- **The structural worker protocol.** The wire format between the Go CLI and the native structural worker is not a public integration surface. Third-party workers are unsupported.
- **Text output for non-`--json` invocations of new subcommands.** Legacy `dircue` (no subcommand) text output is frozen; text rendering of `analyze all`, `plan`, `compare`, and `capabilities` is stable in shape but not byte-identical.

## Additive changes and `schema_version`

New optional modules and commands can be added without changing existing invocations. In 1.1, the map adds `references_artifact` to the edge enum while retaining `schema_version: "1.0.0"`: this is an additive observation under the policy above, with existing edge meanings unchanged. An older strict schema or saved-report reader may reject a 1.1 map containing that edge. Use the current bundled schema and a reader that preserves unknown values; dircue 1.1 reads existing 1.0 maps. This does not promise forward readability by old binaries.

In 1.2, `--lockfiles` and `analyze lockfiles` explicitly select an aggregate profile at `schema_version: "1.8.0"`. Profiles without this module keep their existing aggregate version selection. The environment observer advances to provider version `1.1.0` and adds source-scoped Python, Node and Rust toolchain declarations; the registry observer advances to rule version `1.1.0` and adds selected Maven/Cargo configuration. These optional module reports intentionally change, even when no new supported files are present, because their provider metadata and declared scope describe the expanded observers. Existing .NET environment selections and NuGet/npm registry facts retain their meanings. Current readers accept the documented older environment/profile forms; older strict readers may reject the newer aggregate version, module metadata or fields. Legacy language commands and default `analyze all` do not opt into these modules.

In 1.3, the map adds partial Gradle settings-backed workspace membership, root Procfile `process` deployables and declaration-backed Aspire `runs` relationships. Existing map schema version 1.0.0 and edge types are retained. New settings-only Gradle components and membership facts use `dircue/gradle-workspace@1.0.0`; the deployable observer advances to 1.2.0. Its version metadata changes even when an input has none of the newly supported files. Aspire name-only relationships are corrected: a call must now have supported syntax, an AppHost SDK declaration and an unambiguous direct selected project reference. Unsupported forms can therefore lose earlier heuristic nodes or links. New read-only `map settings` bounds describe these observers. Default language output and default `analyze all` remain unchanged. As with other additive observations, consumers should use the current schema and tolerate unknown properties and provider values; old binaries are not promised to load newer reports.

New fields, warning codes, or enum values still require a review of producer schemas and saved-report readers: a strict existing reader may reject them. Report versioning and consumer guidance must describe that impact. A newer binary reads the report versions it documents; an older binary is not promised to accept reports emitted by a newer version.

Removing a field, tightening an enum or narrowing accepted input requires a major version change and a migration note.

## Deprecation policy

- A deprecation is announced in a CHANGELOG entry that names the surface, the replacement, and the earliest release the surface might be removed in.
- The deprecated surface keeps working for at least two subsequent minor releases after the announcement. A shorter window requires a security or correctness justification, called out in the CHANGELOG.
- `dircue` prints a deprecation notice to stderr on invocations that touch the deprecated surface. `--json` output is never mutated to carry a deprecation message.
- Removal happens no earlier than the next major release.

## Major releases

Changes to a documented CLI flag, JSON type, saved-report support, exit status or legacy Linguist output that break existing consumers require a major release. Release notes must identify each breaking change and explain how to migrate.

## Supported platforms and toolchains

Core release archives and wheels are prepared for:

- Linux amd64 (glibc-compatible, and musl through the packaged `musllinux` wheel tag).
- Linux arm64 (glibc-compatible, and musl).
- macOS 12+ on Apple Silicon and Intel.
- Windows 10 / Server 2016 and newer, amd64.

The Go module requires Go 1.26.0 or later. Release builds use the exact `toolchain` pin in `go.mod` (currently `go1.26.12`). The Python wheel launcher needs Python 3.10 or newer. The optional structural worker is packaged separately and has its own build toolchain (Rust 1.94.0, pinned in the [worker guide](STRUCTURE.md)).

The Dockerfile supports local image builds; no container registry publication is currently part of the release process.

See the [distribution guide](DISTRIBUTION.md) for the packaging matrix and the [release automation guide](RELEASE_AUTOMATION.md) for which of these platforms the release workflow builds and validates.

<a id="known-boundaries-at-10"></a>

## Current boundaries

These are current limitations and follow-up work. They do not establish support for untested inputs or override the coverage reported by each module.

- [Git layouts](GIT_SOURCE_LAYOUTS.md) support explicit bare and subdirectory selection in 1.12. Automatic directory scans stay at the selected root. Unsupported SHA-256 and unborn checkouts can fall back with warnings. Alternates are rejected and `GIT_DIR` is ignored. See [#66](https://github.com/war-and-code/dircue/issues/66).
- `analyze focus --affected-by <path>` for a path with no matching declaration returns `status: complete` and echoes the query rather than emitting a dedicated "no match" sentinel. Tracked in [#67](https://github.com/war-and-code/dircue/issues/67).
- Registry adapters cover selected NuGet, npm, Maven, Gradle, pip and Cargo inputs. See [registry coverage](REGISTRIES.md) for exact file selection and limits. Additional sources such as Yarn configuration remain under [#68](https://github.com/war-and-code/dircue/issues/68).
- Environment adapter breadth: `analyze environments` covers the dimensions listed in [ENVIRONMENTS.md](ENVIRONMENTS.md); other ecosystems' environment declarations are not modeled yet. Tracked in [#65](https://github.com/war-and-code/dircue/issues/65).
- Structural worker isolation: the worker inherits the caller's process environment and working directory and is not sandboxed; the caller is responsible for the worker binary's origin. Tracked in [#69](https://github.com/war-and-code/dircue/issues/69).

## 1.4 repository measurements

`analyze assessment` and `analyze all --assessment` opt into aggregate schema `1.9.0`, with an `assessment` component at version `1.0.0`. The component adds file and logical-byte populations, vendored-file and vendored-byte totals, filename-selected manifest counts with ecosystem and kind, parsed project roots, explicit local relationships, and supported lockfile association totals with per-metric completeness and per-role breakdowns. Older strict profile readers may reject it. Profiles without this opt-in keep their existing version selection.

Assessment and `--npm-workspace-locks` enable shared npm v2/v3 workspace-lock ownership checks when selected declarations establish one owner and the lock contains the member's own package entry. The additional association check and preservation of literal POSIX backslashes in selected paths are disclosed in the lockfile module's semantics array; older strict lockfile readers may reject that opt-in semantics array.

The following behaviors differ from 1.3.1 in the default `analyze lockfiles` and `analyze all --lockfiles` output (without `--npm-workspace-locks`):

- Yarn, pnpm, Bun, and Rush files (`yarn.lock`, `pnpm-lock.yaml`, `bun.lock`, `bun.lockb`, `pnpm-workspace.yaml`, `rush.json`) and non-npm `packageManager` declarations now yield `unsupported` or `indeterminate` outcomes; 1.3.1 usually reported these projects as `missing`.
- A project whose own `package.json` declares a non-npm `packageManager` is `unsupported` even beside its own npm lockfile, which 1.3.1 reported as `observed` with a named check.
- An npm project with no readable dependency declarations whose dependency or workspace fields have diagnostics is `indeterminate` (`npm-manifest-declarations-unresolved`); 1.3.1 reported it as `not_applicable`.
- `.fsproj` and `.vbproj` projects receive NuGet lockfile contexts alongside `.csproj` projects.
- An omitted path that cannot be an MSBuild project file in the project's directory no longer makes a NuGet association indeterminate.
- A NuGet project with no direct package declarations and selected shared MSBuild inputs is now `indeterminate`, rather than `not_applicable`, because those inputs may introduce packages. An `Update`-only item no longer creates a direct package declaration: without a lockfile or shared/imported inputs it is `not_applicable`, rather than `missing`.
- The module's `inventory_paths` coverage count includes those Yarn, pnpm, Bun, and Rush files.

Npm manifests beginning with a UTF-8 byte-order mark are now parsed as npm parses them. This can add declaration, project, or map observations that older versions omitted. MSBuild `PackageReference` and `PackageVersion` `Update` items no longer introduce package observations; `Include` declarations remain. These are parser corrections, not changes to the map's field semantics.

Optional Syft evidence stays separate and does not establish native ownership or completeness.

The command catalog, workflow guide, schema exports, module capability registry and inert planner gain assessment entries. Saved-profile comparison accepts schema `1.9.0` and compares assessment aggregates; capped example lists remain metadata. Legacy language output, default `analyze all`, map field semantics, and existing exit codes are unchanged.

## 1.5 structural assessment

Assessment opt-ins use aggregate schema `1.10.0` with assessment version `1.1.0`. Existing fields retain their definitions; the new `structure` object adds ecosystem/role populations, explicit workspace and solution groups, definite local edges, qualified-reference counts, observed connected groups, static entry-point observations, and scoped coverage. Current readers accept the earlier assessment version `1.0.0`; older strict readers may reject the new aggregate version and fields. Commands without assessment retain their previous aggregate version selection.

Connected-group counts describe the retained observed graph. They do not count independent applications or estimate an unknown full graph. Assessment qualifies Maven coordinate-only relationships without an explicitly declared reactor even when the map retains its coordinate-based relationship. Entry points reuse supported manifest/deployment rules, omit script bodies, and disclose that source-code entry-point inspection did not run.

The map keeps schema version 1.0.0 and its edge types, but some edges and deployables change. A `member_of` or `depends_on_local` edge whose `condition` holds only a dependency section or scope (npm, Go replacements, Dart, Cargo scopes, uv groups) is now complete instead of partial when the declaration establishes a local relationship. A Go local replacement without a matching `require` in the same `go.mod` is retained as a qualified reference (`go_replacement_activation_unresolved`), rather than being promoted to a dependency on the directive alone. Workspace (`go.work`) replacement observations retain partial coverage; workspace activation is not evaluated. A Maven `parent` edge whose declared parent coordinates differ from the POM at its path becomes a `qualified_local_reference` fact with `parent_coordinates_mismatch` or `parent_version_mismatch`, and one whose declared parent uses a property or leaves coordinates for Maven 4 to infer becomes partial. The deployable observer advances to 1.3.0: CloudFormation `AWS::Serverless::Function` and `AWS::Lambda::Function` resources have kind `function`, ECS task definitions, Batch job definitions, and App Runner services have kind `container_task`, Helm charts with `type: library` have kind `library`, and a Skaffold artifact without `context` is recorded with Skaffold's default context instead of being skipped. Its version metadata changes even when an input has none of these files. Map text summaries count non-compute CloudFormation resources and Helm libraries as supporting declarations rather than runnable deployables.

Lockfile observations advance to provider version `1.1.0`. Profiles selecting lockfiles without assessment remain aggregate schema `1.8.0`; provider versions describe the additional module fields. Current readers also accept lockfile provider `1.0.0`. NuGet contexts add `nuget_evidence`, separating candidate presence and ownership from the existing named-check result. This intentionally changes optional lockfile output even on inputs that receive no more specific conclusion.

Compared with 1.4.0, supported literal custom lock paths, harmless shared MSBuild inputs, version-only central package declarations, and confined unconditional imports can now produce an observed association or a named direct-ID check where the older analyzer returned indeterminate. A path collision qualifies only the owners of that path. Unsupported expressions, SDK imports outside the static model, version-qualified SDK identities and selected project-SDK overrides, shared package items, and incomplete selected inputs remain indeterminate. The codes `nuget-imported-project-input-unresolved` and `nuget-shared-inputs-or-custom-lock-path-unresolved` are retired in favor of `nuget-msbuild-input-unmodeled`, `nuget-lock-path-conditional`, `nuget-package-reference-conditional`, `nuget-package-reference-dynamic`, and the existing specific codes. Outcomes can also change where MSBuild's own rules now apply, for example when a project disables `Directory.Build.targets` that sets a lock path, or when a shared file's name differs from `Directory.Build.props` only by letter case, which is a possible import on a case-insensitive file system and is now qualified. These are static evidence refinements, not claims about successful restore, effective package versions, or dependency freshness; [LOCKFILES.md](LOCKFILES.md) defines the exact subset.

Saved-report comparison includes structural aggregates, scoped coverage, distinct entry-point, row, and project-association totals, and the NuGet check and presence partitions. Bounded group/member/edge/entry-point examples and lockfile causes remain metadata, so trimming samples cannot look like removed projects. Default languages, default `analyze all`, map field meanings, and exit codes retain their contracts. The optional assessment performs additional bounded deployment observation and joins; its cost is separate from the preserved language-only path.

## 1.6 dependency inputs and Go API

The optional [resolution inventory](RESOLUTION.md) is independently versioned. Map and comparison schema 1.0.0 gain additive properties and comparisons may identify a `resolution_unit` entity. Maven requirement qualifiers, managed entries and BOM imports are additive evidence. Older strict readers may reject these additions. The [Go API](GO_API.md) now supports map construction and the document model. External importers of other previously unsupported packages must migrate to the public API or CLI.

## 1.7 package evidence

The registry observer advances from 1.1.0 to 1.2.0. Its supported configuration list adds Maven POMs, Gradle scripts and Python pip inputs, including on skipped or empty inventories. This intentionally changes four inherited registry JSON captures. Existing scope, diagnostic and exit meanings remain. The map gains optional resolution context, namespace evidence and direct-dependency comparisons. Older strict readers may reject these additions. Only caller-supplied report and source identities establish a verified package report binding.

Syft package node IDs change across the 1.6 to 1.7 upgrade. Rebuild both sides with the same version before comparing package IDs. The new IDs distinguish attachment positions and repeated artifacts. Byte-identical Syft attachments share the first position for their package IDs. The discriminator uses the parsed artifact fields and an ordinal among identical records. Changing an unrelated artifact or report metadata leaves existing package IDs stable. Changing that artifact’s identity or locations, or moving its attachment to a different position, can change its ID. Unasserted 1.6 Syft maps remain readable and replay with unknown scope and coverage.

The new `[]string` namespace field makes `dircuemap.Options` non-comparable. Use keyed literals and compare the fields you rely on. See the [Go API guide](GO_API.md).

## 1.8 dependency adapters and routing

The optional resolution inventory now uses `multi-ecosystem-local-inputs-v1`. The original version 1 Maven-only documents remain readable. A comparison across different inventory rules or adapter versions cannot establish equivalent inputs. Generate both maps with matching rules when comparing revisions. Per-unit `adapter_version` and `gradle_dependencies` are additive. Earlier strict readers can reject a 1.8 inventory. The 1.8 strict reader rejects duplicate JSON keys, case aliases of record fields and malformed Unicode. User-supplied property names retain their original spelling. A known adapter must have a matching root manifest and complete members must carry the corresponding input role. Unknown versions remain readable but cannot establish comparable evidence or support a positive route. The opt-in [custom route format](MAP.md) has its own version. Omitting the descriptor preserves built-in routing.
