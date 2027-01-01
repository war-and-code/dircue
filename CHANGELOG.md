# Changelog

## 2.0.0 (candidate)

- Combine a graph, profile and optional content in a [versioned snapshot](docs/SNAPSHOT.md) from one source selection.
- Inventory [generation targets](docs/TARGETS.md) and [compare saved snapshots](docs/SNAPSHOT_COMPARE.md) for local input, direct declaration, artifact and caller context changes.
- [Reconcile](docs/RECONCILE.md) CycloneDX and Syft reports with a saved snapshot. A result stays `indeterminate` when build logic, configuration or an incomplete report could explain it, and coverage is partial when a declaration has no row.
- Report for every dependency unit whether its package manager supports a [lockfile](docs/RESOLUTION.md#lockfile-state) and whether one is present, missing or impossible to determine.
- Recognize the projects of 48 more package managers and list all [supported package managers](docs/PACKAGE_MANAGERS.md) and [languages](docs/LANGUAGES.md). Flag lockfile names that no rule covers.
- Keep raw `NuGetLockFilePath`, Import and package item text out of lockfile diagnostics, because those values can hold credentials.
- Carry the 1.12.1 and 1.12.2 map fixes into snapshots. Screen credential-like prerelease and build identifiers, including Cargo package and workspace versions. Preserve pinned Helm image digests.
- Record in a snapshot when files above the scan root were not inspected, and say so in comparisons.
- Raise the default registry configuration limit from 64 to 512 files per ecosystem. Repositories above the old limit can report more declarations and more complete coverage. See the [compatibility policy](docs/COMPATIBILITY.md) to keep the 1.x default.
- Add end-to-end strategy guides and offline, stdlib-only reference implementations for [CycloneDX SBOM pipeline orchestration](docs/guides/CYCLONEDX_SBOM_PIPELINE.md) (`docs/examples/sbom-pipeline`) and [incremental SBOM harmonization](docs/guides/INCREMENTAL_SBOM_HARMONIZATION.md) (`docs/examples/sbom-harmonizer`).
- Use the [Go API](docs/GO_API.md) through `dircuemap`, `pkg/mapdoc` and `schema` under `github.com/war-and-code/dircue/v2`.
- Call the bundled executable through the typed [Python API](docs/PYTHON_API.md) with no extra runtime dependencies.
- Verify installed wheel behavior and retry fresh `uvx` checks when a partial catalog omits the verified host wheel.
- Prepare [prereleases](docs/DISTRIBUTION.md#try-a-prerelease) with the same signing, wheel verification and PyPI approval steps as final releases.
- Add optional Linux cgroup v2 enforcement, fractional CPU limits, progress and Go runtime diagnostics.
- Check coverage, native ARM64 tests, worker lint, independent archive reproducibility and release evidence.
- Carry the 1.12.3 directory fix and the 1.12.3 and 1.12.4 privacy fixes into snapshots. Content and targets are partial when a directory such as `C:` is left out.
- Check a `NuGetLockFilePath` value after property expansion as well. An expanded value that is too long no longer stops the analysis. Keep the leading dot of a directory such as `.src` in `$(MSBuildProjectDirectory)` and `$(MSBuildThisFileDirectory)`.
- Ignore a Helm chart, Compose or Serverless Framework service, CloudFormation or Kubernetes resource or Skaffold image without a visible name. Maps reported a deployable without a name.

## 1.12.4 (2027-01-01)

- Withhold a `NuGetLockFilePath` value that looks like a URL or a credential from `analyze lockfiles`, `analyze assessment` and `analyze all` with either module. 1.12.3 still repeated some of these values.
- Report the lockfile of such a project as `indeterminate`. An overlong value no longer stops the analysis.
- Affected reports can change. Regenerate baselines after upgrading and review earlier reports before sharing them. See the [release notes](docs/releases/1.12.4.md).

## 1.12.3 (2027-01-01)

- Withhold URLs that carry credentials, a query or a fragment, and credential-like versions, from .NET, Maven and Gradle project observations, NuGet lockfile diagnostics and NuGet links. Withhold image references that start with `user:password@`. Ordinary paths, versions and URLs are unchanged.
- Produce a map when a repository has a top-level directory named like a Windows drive, such as `C:`. The directory is left out with a `nonportable_path` warning and coverage is partial. Earlier versions failed.
- Affected reports can change. Regenerate baselines after upgrading and review earlier reports before sharing them. See the [release notes](docs/releases/1.12.3.md).

## 1.12.2 (2026-12-30)

- Preserve Docker action image tags and supported digests while screening credential-bearing references. Exclude withheld image values from relationship matching.
- Restore project ownership of builds and interfaces alongside native build targets. Keep Cargo executable names distinct from Python distribution names and recognize matching implicit maturin binaries.
- Correct two public corpus expectations and refresh the [labeled results](docs/GOLDEN.md). See the [release notes](docs/releases/1.12.2.md) for baseline guidance.

## 1.12.1 (2026-12-30)

- Remove URL credentials and request parameters from deployment observations, including image references, names and evidence. Withhold ambiguous remote sources and GitLab include inputs. Classify remote build contexts as external.
- Screen sensitive Maven versions, archive names, registry labels and Python dependency markers before reporting them. Bound Maven archive name expansion.
- Affected reports and derived identifiers can change. Regenerate baselines after upgrading and review earlier reports before sharing them. See the [release notes](docs/releases/1.12.1.md).

## 1.12.0 (2026-12-29)

**Git selection change.** When scanning a linked worktree or submodule directly, `--source auto` now fails if Git metadata lives outside the scan root. For a trusted checkout use `dircue map --source git <path>` to retain the committed view. See [migration guidance](docs/GIT_SOURCE_LAYOUTS.md).

- Select ancestor-aware subtrees, solutions and changed Git resolution inputs.
- Expose map settings provenance, optional language caching, bounded history and forest details.
- Reuse eligible Git reads across observers and expose the memory budget as `git.shared_read_bytes`.
- Support explicit Git subtrees, exact tree replay and bare repositories. Qualify subtree language coverage and warn when automatic selection scans a bare store as directory files.
- Retain Git source warnings alongside `tree_size_limit`, including the fallback warning for a checkout with no commits.

## 1.11.0 (2026-12-28)

- Link Cargo workspace inputs, Gradle build logic, version catalogs and Visual Studio solution members to local resolution evidence.
- Compare solution membership and manifest changes separately from per-project restore inputs.
- Expand qualified dependency and infrastructure observations. Read migration inputs only under matching configurations.
- Count cells and embedded outputs in supported notebooks up to 1 MiB with format observer 1.2.0.
- Map literal native build targets and static COBOL and JCL references with explicit uncertainty.

## 1.10.0 (2026-12-28)

- Stream regular-file and byte totals, category and extension counts, project-role hints, size thresholds and heavy directories above the ordinary tree limit.
- Add optional shape observations for JSON Lines and XML and selected static metadata for Java archives and ELF64 Go artifacts.
- Extend format evidence with compressed archive signatures, Docker, OCI, JAR, WAR, EAR and PEM header observations.
- Expose isolated, configurable manifest, registry and lockfile limits with omission accounting.

## 1.9.0 (2026-12-28)

- Show same-path byte differences in partial saved inventories while retaining uncertainty and exit behavior.
- Link Maven declarations to local management candidates and NuGet references to central declarations and per-target lock requests.
- Extend caller-selected package namespaces to Gradle, NuGet, npm, Python, Go and Cargo. Preserve existing Maven pattern IDs.
- Retry the verified pinned-version tool resolver failure during fresh-cache release verification.

## 1.8.0 (2026-12-28)

- Extend the optional dependency input inventory to Gradle, npm, pnpm, Yarn, NuGet, Go, Python, Ruby and Pub. Track local ownership, shared files, observed conditions and uncertainty by adapter. Comparing inventories with incompatible rules reports uncertainty.
- Preserve literal Gradle configuration names, catalog references, constraints and platform declarations. Record selected npm lifecycle and Python setup scripts without their contents.
- Report simultaneous NuGet lockfile qualifications together. Multiple target groups remain visible when the same lockfile contains unexamined project or central transitive entries.
- Accept explicit versioned descriptors in `map route` for unit-level proposals. Report prerequisites and source and input bindings. Proposals never execute commands.

## 1.7.0 (2026-12-28)

- Import bounded CycloneDX 1.5 and 1.6 JSON. Bind attached package reports to an explicit Git tree and exact report SHA-256. Compare direct Maven declarations by unit member and scope, retaining unmatched or uncertain evidence.
- Separate Syft package IDs by attachment and artifact. IDs change from 1.6.0, but unrelated report edits no longer rename unchanged packages. Rebuild both sides of a map comparison with the same version.
- Preserve Maven classifiers, distinguish exact variant matches, and verify saved comparisons against their retained evidence. Replay comparisons without reading reports through `mapdoc.WithDependencyReconciliation`.
- Add caller-selected Maven namespace patterns via repeated `--namespace` flags or `NamespacePatterns []string` (making Go `Options` non-comparable), static resolution conditions and source origins to dependency units. No package manager or build runs.
- Keep unrelated archives and OCI or Docker image digests from obscuring Maven comparisons. Associate nested Syft Java archive entries with their physical archives when both paths agree.
- Include applicable Maven settings origins in resolution units. Distinguish incomplete source extraction from repository metadata and recognize simple division in Groovy return expressions.
- Advance registry rules to 1.2.0 with selected POM, Gradle and pip declarations. Four inherited registry JSON cases differ only in the observer version and the three added supported configuration labels. Exit statuses and diagnostics stay the same.

## 1.6.0 (2026-12-28)

- Add the supported Go entry point `dircuemap.Build` and share map construction with the CLI. The supported document model stays in `pkg/mapdoc`. The other 32 previously unsupported implementation packages have moved from `pkg/` to `internal/`. External code importing them must migrate.
- Preserve declared Maven scope, optionality and type. Report managed dependencies and imported BOMs separately from direct dependencies.
- Add opt-in `map --resolution-units` for Maven projects, shared local inputs, SHA-256 fingerprints, external references and explicit uncertainty. Compare saved inventories with `map compare`. Existing maps remain readable. Older strict readers may reject new fields.
- Update the release compiler and source build minimum to Go 1.26.12 and refresh the optional structural worker’s locked dependencies.

## 1.5.0 (2026-10-07)

- Expand optional repository assessment with ecosystem/role populations for filename candidates, parsed projects, distinct roots, and explicit workspace and solution groups. Group totals are separate from bounded member samples; directory nesting does not establish membership or independence.
- Summarize definite local project dependencies, qualified references, and connected groups in the observed dependency graph. A dependency section or scope (npm `devDependencies`, Cargo `dev-dependencies`, a uv group) is not a condition; platform targets, Cargo `optional = true`, Python markers and extras, Maven profiles, and MSBuild conditions are. A Maven parent counts only when the child's declared coordinates match the parent POM. A Go replacement without a matching direct `require` remains qualified instead of establishing a dependency on its own. .NET `<Reference>` items whose name matches one local project's assembly name join groups in `connected_groups_with_qualified`, a separate count that is never presented as definite. Each graph metric states whether it is complete, a lower bound, an upper bound, or observed only.
- Include supported manifest and deployment entry points in the same offline assessment invocation. Only declarations of something that can be built, run, or deployed are listed; CI workflows, Kubernetes Services and configuration, Helm library charts, and other supporting resources are counted by kind in `excluded_non_entry_kinds`. `entry_point_count` counts distinct declarations, `entry_point_association_count` counts rows with a project association, and `entry_point_row_count` includes unassociated rows. Declared Skaffold build contexts are matched to project roots. Script bodies are withheld; source entry-point scanning remains outside this catalog and its coverage is explicit.
- Separate NuGet candidate presence, lock ownership, and named-check status. A static model evaluates the supported subset of `Directory.Build.props`, the project body, `Directory.Build.targets`, and confined imports in MSBuild order, so properties set in project-level `Choose` blocks or targets and SDK imports such as Arcade are no longer mistaken for definite results. Each uncertain project names the file and reason behind it in `nuget_evidence.causes`, and the assessment aggregates those causes, the check partition, and presence. Ambiguity is decided per lock path rather than for the whole repository. Two 1.4.0 reason codes are replaced by specific ones.
- Advance assessment and lockfile providers to `1.1.0`, assessment aggregate profiles to `1.10.0`, and the deployable observer to `1.3.0`. Current readers retain older report forms. Built-in help, schemas, comparison, and compatibility notes describe the additional evidence and intentional changes to lockfile and map output.
- In the map, local `member_of` and `depends_on_local` edges whose only "condition" was a dependency section become complete, and a Maven `parent` edge whose declared coordinates do not match the POM at its path becomes a qualified reference. CloudFormation functions and container tasks and Helm library charts receive their own deployable kinds, and a Skaffold artifact without `context` uses Skaffold's default context.
- Add hand-labeled mixed-ecosystem fixtures, sample-limit accounting checks, false-attribution regressions, optional isolated .NET SDK property/item queries, and a 2,000-project NuGet timing check. Event-driven CI and packaged-core checks exercise the new contracts; runtime analysis still requires no SDK, Git, Syft, network, or build execution.

## 1.4.0 (2026-10-05)

- Add optional `analyze assessment` and `analyze all --assessment` reports combining existing language statistics with selected file and logical-byte totals (including Linguist-vendored subsets), filename-selected manifest counts with ecosystem and kind, parsed project roots with per-role breakdowns, explicit workspace and local references, and npm/NuGet lockfile associations with per-role and outcome-reason detail. Each metric states its population and completeness; capped evidence samples remain separate from incomplete counts. The module works without Git, Syft, build execution, or package restoration and emits no monorepo or size verdict.
- Add `--npm-workspace-locks` to `analyze lockfiles` and `analyze all`. It applies npm's workspace-root selection, checked against npm 11.12.1: the nearest ancestor whose `workspaces` list a project owns its lockfile, and the member is compared with its own entry there. The module's `semantics` array then names `npm-workspace-member-lock-descriptors-v1`. Assessment always applies it.
- Report projects governed by Yarn, pnpm, Bun, or Rush files, or by a non-npm `packageManager`, as `unsupported` or `indeterminate` instead of `missing`, and npm projects whose dependency fields cannot be read as `indeterminate` instead of `not_applicable`. Give `.fsproj` and `.vbproj` projects NuGet lockfile contexts. Stop unrelated declaration omissions from making NuGet associations indeterminate. [COMPATIBILITY.md](docs/COMPATIBILITY.md) lists these refinements to default lockfile output.
- Introduce aggregate schema `1.9.0` and assessment component version `1.0.0`, with offline schema exports, built-in help, saved-report comparison, and inert follow-up planning. Correct the profile schema to accept existing discovery commit identity and summarized-tree fields without changing their output.
- Evaluate Linguist's vendor path rules once per file, in the parallel workers, when discovery runs. Discovery output is unchanged.
- Add a pinned public-repository corpus check (`tests/assessment/corpus`) whose npm labels come from npm itself. Fetching needs the network, so CI does not run it.
- Fail CI, and `make fmt-check`, on unformatted Go source.
- Accept a leading UTF-8 byte-order mark in npm manifests. Stop treating MSBuild `Update` items as new package declarations, and retain unknown NuGet outcomes when shared build inputs may introduce packages. Preserve empty Python build-system tables when distinguishing packages from tool configuration.
- Keep benchmark input-rejection tests valid on Python 3.12 and 3.14, and make formatting-tool failures fail the local formatting gate.
- Add generated population and relationship checks, accounting validators, parser/evidence-limit tests, source-selection tests, and optional-provider independence checks to event-driven cross-platform CI. Existing language and default aggregate paths remain unchanged.

## 1.3.1 (2026-10-04)

- Reuse cleared, bounded import-lexer token buffers without changing detected imports, coverage or language results. Dense-token growth also stays within the existing retained-token limit.
- Enforce reviewed deterministic map-work budgets in event-driven CI. Changed fixtures, missing statistics and unexpected counters fail instead of silently weakening the comparison; timings and heap measurements remain descriptive.
- Test seeded mixed-ecosystem trees and equivalent Git storage layouts, including deep paths, Unicode, relocation, worker counts and resource limits. A larger seed set remains available on demand.
- Verify fresh `uvx` installation on each publication runner with bounded PyPI propagation retries and retained diagnostics. Wrong versions, hash mismatches, unrecognized failures, execution timeouts and exhausted retries fail the check.

## 1.3.0 (2026-10-04)

- Map literal Gradle settings includes to selected Gradle projects with `member_of` relationships. Settings-only workspace roots remain partial; dynamic directories, missing manifests, duplicate settings and ambiguous project roots stay qualified. The settings observer does not evaluate Gradle or composite builds.
- Recognize processes declared in a root `Procfile`. Supported literal Python and Node entry files can produce partial `runs` relationships to their unique owning project. Commands, arguments and environment values are withheld; unsupported launch forms, duplicate process names and inventory limits remain visible.
- Replace name-only Aspire project attribution with bounded C# observations corroborated by an AppHost SDK declaration and a direct, selected `ProjectReference`. Conditional, custom-name, ambiguous and unsupported calls do not establish run relationships. This corrects earlier heuristic links rather than treating an `AddProject` spelling as execution evidence; relationships that remain supported retain their edge IDs.
- Advance the deployable observer to 1.2.0 and expose Procfile and Aspire parser ceilings through `map settings --json`. Existing map field meanings and the language-only and default aggregate paths remain unchanged.
- Guard Procfile attribution against non-shell whitespace and attached Gunicorn configuration/search-path flags. Withhold Aspire attribution for escaped or reassigned builders, tuple shadowing, selected project-wide aliases, incomplete context and customized `ProjectReference Update` metadata. Limit reasons remain visible instead of producing a confident link from incomplete evidence.
- Expand topology regression checks with exact relationship destinations, supporting evidence, coverage and independently checked graph identities. Add parser benchmarks, focused mutation checks and a paired whole-CLI benchmark harness that withholds timing comparisons when outputs or inputs differ. Full Linux CI exercises the harness and benchmark assertions; manual performance and mutation workflows preserve tool failures. No scheduled workflows are introduced.
- Wait for both public PyPI catalogs and a fresh `uv` lock to contain all seven verified wheel hashes before running installation smokes. Incomplete catalogs and transient transport failures receive bounded retries; a hash mismatch fails immediately. Publication and its protected environment are unchanged.

## 1.2.0 (2026-10-03)

- Add `analyze lockfiles` and `analyze all --lockfiles`. The optional module associates supported npm and NuGet lockfiles with statically observed projects and reports named checks separately from association: exact npm direct-dependency declaration text, and observed NuGet direct-package presence. Ambiguous workspaces, shared MSBuild inputs, custom lock paths and parser limits remain explicit. The module does not verify dependency resolution, freshness or restore success. Aggregate profiles containing it use schema version 1.8.0.
- Expand `analyze environments` with selected `.python-version`, `.node-version`, `.nvmrc`, `rust-toolchain` and `rust-toolchain.toml` declarations. Preserve nested scopes and conflicts without guessing manager precedence or installed versions. The environment provider advances to 1.1.0; existing .NET selection semantics remain unchanged, and current readers retain support for older 1.0.0 environment reports.
- Expand `analyze registries` with selected Maven `settings.xml` and Cargo `.cargo/config` / `.cargo/config.toml`. Keep declarations separate from effective configuration, preserve unresolved applicability, and sanitize qualified identifiers and URL origins under the existing disclosure rules. The registry rule version advances to 1.1.0. No user-home configuration, package-manager execution or network lookup is introduced.
- Disclose passive-module inventory exhaustion as skipped work instead of aborting unrelated analysis. NuGet ownership remains indeterminate with omitted project inventory or case-variant lockfile names. Identify npm 11 shrinkwrap selection explicitly; npm 12 selection is not modeled. Environment and lockfile text reports show diagnostic codes, and environment boundaries identify their source paths when no project is associated.
- Reject conflicting declaration-source identities in the new analyzers and saved aggregate reports. Validate current environment Git-tree identities while retaining legacy report loading. Duplicate NuGet package IDs and ambiguous Maven singleton fields cannot produce certain observations; unsupported Cargo configuration includes make coverage partial without reading the referenced files.
- Include the new observations in saved-profile comparison, inert follow-up planning, offline schemas, command help and the CLI capability catalog. The language-only path and default `analyze all` remain unchanged.
- Correct the declarations schema to accept its existing optional interface `start_line` and `end_line` fields. Report content and the declaration provider version are unchanged.

## 1.1.0 (2026-10-03)

- Identify supported capabilities from Java, Kotlin, C#, Visual Basic, JavaScript and TypeScript imports within documented parsing limits. Comments, unrelated strings and template contents do not supply import evidence; unsupported syntax is omitted. Known namespace matches respect boundaries and language casing. Imports describe source syntax, not execution or installed packages.
- Qualify capability evidence from test-path conventions and TypeScript type-only imports. `test_only_evidence` describes retained evidence under those conventions; it does not prove that production code never uses the capability. Runtime dependency or configuration evidence prevents that qualifier. Observation limits remain visible in coverage.
- Count distinct source paths in capability `evidence_path_count`, rather than repeated observations from one file. Retained evidence, its display bound and capability qualifiers are unchanged.
- Exclude literal Maven test-scope dependencies from map capability inference without dropping them from project or declaration reports. Their existing JSON shape is unchanged.
- Add `.NET` application interfaces for explicit `OutputType` declarations, retaining conditions and unresolved values. Dockerfile `deployable_reference` facts named `docker_entrypoint`, `docker_cmd`, and their `_arguments` variants disclose the stage and shell/exec form, with arbitrary executables and arguments withheld. CronJob `cron_schedule`, `cron_suspend` and `cron_timezone` references retain bounded schedule declarations and suspend values; timezone values are withheld. These declarations do not establish an effective runtime command or prove that a controller accepts a schedule.
- Add selected local JAR/DLL references from Maven system-scope `systemPath` (including plugin dependencies) and .NET `HintPath` declarations in elements or attributes, with `artifact_reference` facts and partial `references_artifact` edges. Project/declaration `references` arrays may contain `local-artifact` entries. Missing, unresolved and inventory-limited targets remain explicit; no archive/package identity is inferred.
- Read declared ISO-8859-1 (including `ISO8859-1`) and US-ASCII Maven XML without guessing encodings. Unsupported or contradictory encodings remain diagnostics.
- Add bounded literal build-context links from Compose, supported GitHub Actions inputs and root Makefiles, local Terraform module edges, maturin binary-binding interfaces, and narrower Cargo co-location attribution from final-stage builds. Unsupported nested Makefiles do not consume the deployable-file limit, continued recipes, `.ONESHELL` recipes and commands with unresolved Make variables are omitted, and foreign workflow checkouts do not establish local build ownership. Docker Bake and arbitrary build/shell evaluation remain unsupported. New reference kinds include `dockerfile`, `module_source` and explicit action `build_context`; build-context edges carry `declared_context_matches_component_root` and remain partial.
- Strengthened Cargo build edges use `dockerfile_copy_and_build_evidence_matches_cargo_component` while preserving the prior ID when the edge endpoints survive. Ambiguous or conflicting literal targets do not establish crate ownership.
- Inspect at most 16,384 import tokens per file. Truncation makes coverage partial; JavaScript with a truncated token stream does not infer CommonJS imports that a later declaration could shadow.
- Match JavaScript/TypeScript imports by canonical, case-sensitive npm package root. Their `import` property retains that root, with `import_representation=package_root`; subpaths remain source evidence rather than part of the package identity.
- Add `map compare --exit-code`: observed unchanged results exit 0, changed results exit 1, and uncertain comparisons exit 2. With that option, handled errors exit 3 with a diagnostic; default invocations retain error exit 1. Coverage decreases, incomplete source binding and differing observer identities are uncertain. `--on-uncertain allow` explicitly uses the observed outcome while retaining the report's caveats. The default comparison exit behavior and JSON remain unchanged; output errors take precedence.
- Expose fixed parser, inventory and storage bounds through `map settings`. They are read-only and do not enable optional modules. Tests distinguish performance-only preferences that preserve answers from limits that change coverage; CPU and memory settings remain cooperative preferences rather than enforced quotas.
- Retry pinned Go module downloads up to three times in native release builds, with a timeout per attempt. The retries run in the same isolated module cache used for compilation. Failed downloads show a bounded diagnostic excerpt, with URL credentials, query strings and private URL paths withheld; the workflow verifies that module inputs remain unchanged. No scheduled workflow was added.
- Correct the map-comparison schema to accept its existing `indeterminate` output status. `incomparable` remains a reserved schema value; unsupported input versions are rejected with diagnostics.
- Reduce import-lexer allocation by reserving fewer token slots; retention limits, ordering and observations are unchanged.
- Advance capability and deployable observer versions to 1.1.0. Cross-version comparisons therefore disclose the observer change separately from source changes. Existing map schema fields retain their meanings; older strict readers may reject new optional facts or enum values.

## 1.0.1 (2026-09-29)

- Add a manually dispatched PyPI publishing workflow for the exact wheels in a verified GitHub Release. Publishing requires approval in the protected `pypi` environment and a PyPI Trusted Publisher; pushing a tag or publishing a GitHub Release does not upload to PyPI.
- Check wheel provenance, checksums, package metadata and bundled executable identity before upload, then test one shared `uv.lock` with fresh `uv sync` and `uvx` installations on the supported Linux, macOS and Windows runners.
- Update the README's distribution wording so it remains accurate after PyPI publication. CLI behavior and map output are unchanged from 1.0.0.
- Resolve repository-relative README links against the release tag in wheel metadata, so the PyPI project description links to the intended documentation and images.

## 1.0.0 (2026-09-28)

dircue 1.0 adds **the map**. One deterministic, offline command answers what an unfamiliar directory contains and how it is built and run: projects, deployables, declared interfaces and capabilities, and the relationships between them. Every fact carries evidence identifying its source file and rule; a source span is included when the analyzer can locate one. Every question has a coverage status. The strict Linguist-compatible language commands remain available with their 0.9 output contract; changes to other commands are listed below.

### The map
- **`dircue map [path]`** writes a portable map document (`schema/map.schema.json`, schema version 1.0.0) for a committed Git tree or an ordinary directory. Redirected output defaults to JSON; a terminal gets a one-screen summary (`--summary`). Inspected content is never executed.
- **Output.** Nodes (content populations, components, deployables, interfaces, capabilities, packages) and edges (`contains`, `member_of`, `depends_on_local`, `depends_on`, `builds`, `runs`, `exposes`, `declares`, `uses_capability`, `packaged_in`, `analyzed_by`) have stable IDs derived from paths and declared names. Evidence identifies the source file and rule, with a span when available. Coverage (`complete`, `partial`, `unknown`, `not_run`, `tool_error`) includes named reasons.
- **What `complete` means.** A question, node or edge says `complete` only when its evidence is exhaustive for its scope. Heuristic attribution, such as a capability credited to a component by directory containment or a Dockerfile shared by several projects, is `partial`, with a named reason. Content problems never abort a map; they degrade coverage.
- **Components** come from static, bounded parsing of 36 component kinds, reported under 27 `ecosystem` values:
  - npm, Go, Cargo and Python (pyproject, uv, `setup.cfg` with project metadata, `Pipfile`, requirements files and their `-r` includes);
  - Maven, Gradle, .NET and Kbuild;
  - Ruby (Bundler, gemspec, Rails application name) and PHP (Composer);
  - Swift, Dart (including `path:` dependencies), Elixir, Erlang, Scala (sbt) and Haskell;
  - CMake, Meson and Autoconf;
  - Deno, Bazel, Zig, Julia, R, Clojure and Perl.

  Each component has a `role`: `primary`, `test`, `fixture`, `example`, `vendored`, `docs` or `tooling`. The summary leads with primary components. Local project relationships (`depends_on_local`) come from path, workspace and module references, including Maven reactor sibling dependencies and pub `path:` dependencies.
- **Deployables:**
  - Dockerfiles (named by directory);
  - Compose services;
  - Kubernetes objects, one per kind, name and namespace, with every declaring manifest as evidence;
  - Helm charts, one per chart, with static `values.yaml` images;
  - Terraform modules, one per directory;
  - SAM and Serverless functions, .NET Aspire app hosts, and CI workflows;
  - Maven WAR and EAR packaging, as `archive` deployables named by `finalName` or Maven's `artifactId-version` default, with same-file properties resolved.
- **Dockerfile copy sources.** Dockerfile `COPY` instructions now add deployable references for local build-context sources (`copy_source`) and build-stage sources (`copy_source_stage`). These references are additive map output; `COPY . .` is retained as a source fact. In the `google/microservices-demo` corpus checkout, these references add 45 facts (about 3% more JSON).
- **How things build and run.** `builds` and `runs` edges come from static declarations:
  - Dockerfile co-location;
  - Dockerfile copies that identify a Maven WAR/EAR artifact (`dockerfile_copy_source_matches_maven_archive`);
  - Skaffold artifacts and exact image references;
  - SAM `CodeUri`;
  - Aspire `AddProject<>()`;
  - Maven WAR/EAR packaging;
  - GitHub Actions working directories.

  A `CodeUri` or working directory belongs to the nearest enclosing project root. When that root holds more than one project, the path leaves the repository, or a working directory is created at run time rather than committed, no edge is emitted and the reference is `partial` with a named reason.
- **Interfaces:**
  - Go `package main` binaries;
  - Rust, npm and Python entry points;
  - Spring Boot applications and Maven/Gradle main classes;
  - module-level Flask application objects;
  - declared ports (`EXPOSE`, including `ARG`/`ENV` defaults; Compose `ports`/`expose`; Kubernetes `containerPort`; application listener keys);
  - gRPC services and operations;
  - OpenAPI and Swagger documents and their operations;
  - AsyncAPI documents and GraphQL schemas.

  Runtime prerequisites (npm `engines`, `requires-python`) and build backends are recorded as component properties (`runtime_requirements`, `build_backend`, `build_script`), not as interfaces.
- **Capabilities** (datastores, caches, messaging, search, object storage, auth, HTTP clients, cloud SDKs and more) come from an ecosystem-aware catalog of the most common packages per ecosystem, from declared configuration keys, connection strings and Prisma datasource providers, and from top-level Go and Python imports (including `sqlite3`). Because Go's `net/http` also serves inbound requests, it counts as an HTTP client only where a file references a client API; `net/http/pprof`, `httptest`, `fcgi` and `cgi` never do ([rule](docs/MAP.md#go-nethttp-rule)). There is one capability node per owning component. Optional dependencies (extras, optional and peer dependencies) are `conditional`. Development-only ones (npm `devDependencies`, PEP 735 dependency groups, pub `dev_dependencies`, Pipfile `[dev-packages]`, Gemfile `development` and `test` groups) are excluded. Maven `test` scope is not yet distinguished (#150).

### Source identity, forests and hostile filesystems
- Directory maps carry a **Git-compatible tree ID** computed without Git. A clean checkout has the same ID as its commit's tree, so `map compare` recognizes the same source across Git and directory maps. Control it with `--set source.digest=git|raw|off`. On Windows, where Git checks out without executable bits or symlinks and matches names case-insensitively, the digest is `partial` (`windows_checkout_semantics`).
- **`map --forest`** discovers nested, bare and submodule Git roots, summarizes dependency and build-output trees (`node_modules`, virtualenvs, `target/`, …), and accounts for every remaining file. Remote credentials are redacted.
- FIFOs, sockets, devices, symlink loops, escaping symlinks and unreadable directories are skipped with warnings and `partial` coverage, never followed or fatal.

### Joining deeper tools, without importing findings
- **`map --attach KIND=PATH`** joins saved Syft, SARIF 2.1.0, OWASP Noir and Bifrost reports:
  - Only facts and run coverage are imported: packages, endpoints, covered files and run state. Findings and verdicts never are.
  - SARIF revision provenance binds a report to the selected commit. `--attach-binding caller-asserted` records an explicit caller assertion for fully digested directories.
  - Per-attachment record limits degrade coverage instead of failing.
- **`map route`** writes inert follow-up plans. **`map compare`** compares maps by stable identity; `--format markdown` gives a readable pull-request summary, and `.github/actions/map-diff` is a reusable action. **`map locate`** annotates SARIF locations with map ownership, with `--source-uri` and `--uri-base` for tools that emit container paths or undeclared bases.

### Control and measurement
- **Presets:**
  - `balanced` (the default);
  - `low-memory` (fewer workers, a smaller Git object cache, a lower per-file cap; about 60% less peak memory on the Linux kernel);
  - `thorough` (larger inventory and observation budgets).

  Every setting is typed and visible with `map settings`, and each is labeled performance-only or coverage-affecting.
- `--stats-json PATH` writes deterministic cost counters and timings to a separate document, and `--cpuprofile`/`--memprofile` write Go profiles. The map document itself is byte-identical across worker counts, locations, locales and time zones.

### Git reading
- The binary excludes go-git's transport client, and a build contract test checks the linked executable. The embedded fork's `go.mod` still downloads unused SSH transport modules. Release binaries are about 11% smaller than 0.9.0, despite the map.
- Git-mode peak memory on the Linux kernel dropped by about 35%.
- SHA-256 object-format repositories and corrupt Git directories fall back to directory mode with a warning.

### Distribution
- **Two command names.** `dirq` is a shorter name for `dircue`: the same program, flags, exit statuses and machine-readable output, with help text showing the invoked name. Release archives include `dirq` (a symlink on Linux and macOS, a copy of the executable on Windows), wheels install both commands, an image built from the `Dockerfile` has both, and `go install github.com/war-and-code/dircue/cmd/dirq@v1.0.0` installs `dirq`.
- The module path is now `github.com/war-and-code/dircue`. The maintained Enry, go-git and scc snapshots are embedded in the module with recorded provenance, so no `replace` directives are needed.
- Release archives for Linux, macOS and Windows (amd64 and arm64 where supported) come with `SHA256SUMS` and matching Python wheels. See `RELEASING.md`.
- Every release asset carries a **GitHub SLSA build-provenance attestation** (`gh attestation verify <file> --repo war-and-code/dircue`). `SHA256SUMS` is additionally signed with keyless Sigstore cosign; the bundle (`SHA256SUMS.sigstore.json`) is attached to the release. See `README.md` for exact verification commands.
- Bulky evidence receipt files from prior performance and release runs are assets of the `evidence-archive-1` prerelease; `make fetch-receipts` restores them. No test or CI job reads them from the working tree.

### Evidence
- **Linguist parity.** Across the 38-repository atlas, dircue matches Linguist 9.7.0 exactly on all 355 language totals. Against scc 4.1.0, 261,081 of 262,575 shared per-file counters are identical. Every remaining difference is a file where dircue follows its Linguist language to a different scc grammar, recorded per file (`tests/atlas/results/1.0.0`).
- **Map accuracy** is measured per question against hand-written labels for seven repositories (`docs/GOLDEN.md`). The labeled set also informed map development, so these results are not an independent evaluation. Every question meets the gate of precision ≥ 0.90 and recall ≥ 0.80:
  - components, deployables and capabilities: 1.00 / 1.00;
  - interfaces: 1.00 / 0.98;
  - relationships: 0.995 / 0.98 (216 matched, 1 extra, 4 missed).

  The map never claimed `complete` where the labels did not.
- **Holdouts labeled before dircue ran.** Four repositories were labeled from source before any map run: OWASP BenchmarkJava and BenchmarkPython, AppFlowy editor (Dart) and AWS CardDemo (COBOL). The first run found 5 of 18 labeled facts. The map work they prompted finds 12 of 18 against those original labels, and 18 of 18 after the labels were restated in the map's documented vocabulary, with each change citing the source (`tests/map_corpus/holdout_labels`).
- **A fresh blind check.** Four repositories (OpenMRS core, a Flask application, the bloc Dart monorepo and a Prisma/Express application) were labeled blind before the first candidate run (`tests/map_corpus/fresh_labels`). On the frozen labels, the first run scored 0.38 precision / 0.88 recall for relationships; recall was 1.00 for components, interfaces and capabilities, and 0.80 for deployables. Re-scoring those relationship labels with the updated scorer and original binary gives 0.40 / 0.94; the updated binary and scorer give 0.425 / 1.00. These are regression comparisons, not independent estimates. The scorer and Dockerfile-attribution changes account for part of the movement. Source-checked label corrections produce 1.00 / 1.00 for relationships and capabilities, but these repositories have informed development. Procfiles remain a known gap (#146); the Dockerfile attribution and scorer issues tracked as #147 and #149 are addressed.
- Committed fixtures from pinned Syft, OWASP Noir, ruff and Semgrep exercise attachment, routing and location behavior (`tests/syft-oracle`, `tests/tools`).
- **A source-first review slice.** Four more repositories (chi, FastAPI, changedetection.io and Umami) were labeled from source before the candidate ran on them, by the team that develops dircue (`tests/map_corpus/review_holdout`). On its first run the map matched 27 of 29 selected positive facts after vocabulary normalization (15 raw-exact) and contradicted none of the 10 scorable bounded negatives (2 fell outside their oracle scope). Source review later dropped the two misses, both Compose `runs` labels inferred from name similarity, as label errors; the first-run score remains the measurement. CI reproduces the score from the committed receipts.
- **Test strength.** The suites include 14 metamorphic invariants, mutation-testing baselines, on-demand fuzz campaigns (including dircue's Git index reader) and executable regression checks from committed receipts.

### Fixes
- **`make fuzz-campaign`** target runs each Go fuzz function for a configurable duration (`FUZZ_TIME`, default 60 s); accepts `FUZZ_PKG` and `FUZZ_CACHE` overrides. Replaces ad-hoc per-function invocations.
- **`pyproject.toml` tool-only files** (those with `[dependency-groups]` but no `[build-system]`, runtime dependencies, or packaging layout) are now treated as non-component manifests, consistent with how `setup.cfg` tool-only files were already handled.
- **Gemfile conditional gems**: gems inside `if`/`unless`/`case` blocks, one-line blocks, trailing `if`/`unless` modifiers and `optional: true` groups are marked `conditional`, so a capability they alone support is no longer reported as `complete`. Gems in `group` blocks carry a `gemfile-group:<names>` condition; groups made only of `development` and `test` do not contribute capabilities, while other groups (such as `production`) still do.
- **`--summary` duplicate component names**: components that share a name and ecosystem in sibling directories are labeled with their root path (e.g. `api (modules/billing/api)`) instead of being silently dropped; a solution and its same-named member project are still shown once.
- **Cargo auxiliary target roles**: `[[bench]]` targets receive `role: tooling`, `[[test]]` integration targets receive `role: test`, and `[[example]]` targets receive `role: example`, consistent with path-segment-derived roles for other ecosystems. The `role` property and its allowed values are now documented in `docs/MAP.md`.
- **Map availability**: a workflow, Kubernetes manifest or other configuration file whose name starts with `readme`, `changelog` or `contributing` (for example `.github/workflows/changelog.yml`) was treated as documentation, and the map aborted with no output. Only Markdown-family files and plain-text README, CHANGELOG and CONTRIBUTING files are documentation now. `make corpus-availability` requires every repository in a corpus to map successfully.
- **Go `net/http` client evidence**: importing `net/http` no longer implies `net:http-client`; the file must reference a client API, and the evidence cites that line with basis `code_syntax`. `net/http/pprof`, `httptest`, `fcgi` and `cgi` imports never imply a client, `httputil` needs a reverse-proxy or client reference, and `http.NewRequest` alone is not client evidence.
- **Project attribution at ambiguous roots**: a `CodeUri` or workflow working directory inside a directory with two projects was attributed to a broader ancestor project. It now stops at the nearest root and records `ambiguous_component_root`; a reference that resolves outside the repository (such as a root-level `CodeUri: ..`) is never attributed and records `path_outside_repository`. Workflow working directories created at run time, such as a checkout that names a `repository:` or a `git clone` target, were attributed to the enclosing project; they now record `named_repository_checkout` or `path_not_in_repository`, while a directory inside a checkout of this repository maps back to its repository path.

### Compatibility
- Against the published 0.9.0 executable, 227 of 278 compatibility cases produce identical stdout and stderr; 51 have output changes, with no exit-status changes. Eighteen cases expose a new warning when an unborn Git repository falls back to directory mode in structured analysis. Eighteen add a Gradle root name from `settings.gradle.kts`. Fifteen reflect declaration changes: wider ecosystem support, Maven names, uv manifest classification, and removal of Go-version and npm developer-task interfaces. Strict raw Linguist output matches for committed trees, ordinary directories and unborn repositories. See the [comparison receipt](tests/compatibility_v100/results/v090-compatibility.json).
- `dircue compare` (saved profiles) and `dircue map compare` (maps) reject each other's documents with a pointer to the right command.

## 0.9.0 (2026-09-22)

- Match pinned Linguist 9.7.0 candidate narrowing for filename and extension strategies, defer its 23 generic extensions to later strategies, and limit content heuristics to the first 50 KiB. These corrections intentionally change affected language labels and totals, including Perl scripts and headers in the Linux kernel. Generate generic-extension rules from upstream data rather than a separate maintained list. Verify the classifier's existing 50 KiB window with a regression test. Metadata-only discovery retains its filename hints; those hints do not claim content-confirmed language detection.
- Treat pattern-only `.gitattributes` lines as silent no-ops, accept Cargo's edition-aware inherited `default-features` forms with precise diagnostics, and report added or removed languages when a warning-free comparison input proves the language population ran. Present compound comparison IDs as readable quoted components in text while retaining their JSON identities.
- Enforce event-only GitHub Actions triggers and full commit-hash pins for external Actions with a lightweight CI contract test.
- Publish a [proposed 1.0 compatibility policy](docs/COMPATIBILITY.md) for discussion. The legacy Linguist CLI remains a compatibility target; whether existing `analyze` reports become a frozen legacy profile in 1.x remains an owner decision under [#81](https://github.com/war-and-code/dircue/issues/81). The proposal covers JSON schema families and their `schema_version` semantics, exit statuses, and boundary guarantees. Publish a [security policy](SECURITY.md), a [contribution guide](CONTRIBUTING.md), issue templates, and a pull request template. Rewrite the README front matter to lead with a quick example and a real install story (release archives with checksums, clone-and-build, Python wheel from a GitHub Release URL; `go install` is unsupported because go.mod carries replace directives for the maintained forks). Document the current boundaries (`--source auto` fallback disclosure, absent-focus-query, registry adapter coverage, environment adapter breadth, structural worker isolation) in [docs/CAPABILITIES.md](docs/CAPABILITIES.md#known-boundaries-at-10) and cross-link from the relevant module docs.
- Move the CLI ergonomics evidence tree from `agent_ergonomics_audit/` (a repository-root directory) to `tests/ergonomics_v100/`. Redact captured absolute home paths in the audit transcripts. No shipped module reads from the audit tree; the regression harness continues to work against a caller-supplied dircue binary.
- Add an offline CLI guide, a command and option catalog, and standalone JSON Schema export through explicit `capabilities` views. Keep the original planner descriptor and existing analysis output contracts.
- Improve command help, bounded spelling hints, saved-report diagnostics, and plain-text plans. Suggested corrections never execute automatically; plans remain inert argument templates requiring caller revalidation.
- Escape terminal controls in final CLI errors while preserving underlying error causes and ordinary diagnostic text. Retain causes behind privacy-safe saved-report errors, and publish finite option choices in the CLI catalog. Explain which inherited flags framework help ignores. Reject invalid explanation error policies and explicitly empty tree selectors before scanning.
- Correct the directory-language schema to accept the existing `"NaN"` string percentage for attributed zero-byte files, without changing language output. Reject undefined percentages for nonempty entries and numeric values outside the emitted 0–100 range.
- Accept the existing `focus_scope_partial` metrics marker when validating saved profiles, so partial focused reports can be read back for explanation.
- Bound retained Git pack readers and close them on success, failure and cancellation. An [earlier cache-only experiment](tests/performance/v100_preparation/OPTIMIZATION.md) showed 20–43% lower elapsed time on five selected Git workloads; its XML directory control was unchanged. Preserve classification, output and source-selection behavior. Fix a maintained go-git descriptor leak on cache insertion failure.
- Avoid replaying seekable Git delta bases in the maintained go-git fork, and decode blobs through up to three independent object lanes when workers can use them. A one-worker scan retains the prior eight-reader cache; concurrent lanes retain at most two pack readers each. The retained-reader limit does not cap transient readers during nested delta resolution. On a pinned Linux kernel tree, [final-source measurements](tests/performance/kernel_git/README.md) put Git-source code metrics at 10.07 seconds versus 6.99 seconds from the same tree as a directory, and language profiling at 8.13 versus 6.87 seconds (16 workers, three runs per Git command, case-sensitive APFS). Output hashes remained stable across each Git run. Opt-in read counters and regression tests make future Git-read changes measurable without changing report JSON.
- Preserve the directory tree-size preflight and per-file regular-file check. Add regressions for unreadable attributes, detector calls on oversized trees, and symlinks to regular files; reject proposed optimizations that weakened these behaviors.
- Honor `--on-error continue` uniformly. Previously a single unreadable manifest aborted the whole `analyze all` run even under `continue`, because formats, declarations, registries and the environments `global.json` selection returned plain read errors. Under `continue` the unreadable file is now a per-module omission (`file_read_error`) plus the same-shaped top-level warning, the module reports `partial`, and the remaining modules keep their evidence. Under `continue` only, a per-file structural worker timeout or non-zero exit becomes a `structural_timeout` or `structural_worker_failure` omission instead of ending the scan. Cancellation, worker startup failures, and protocol violations remain fatal. Recoverable worker warnings omit raw worker stderr. Cache failed global.json selections once per analysis and deduplicate file-read warnings without quadratic scans.
- Preserve Linguist-compatible `--tree-size` edge behavior: nonpositive values behave as 1 for directory scans, while single-file inspection ignores the directory-only limit.
- Suggest nearby values for finite option choices (`--source`, `--on-error`, `--metrics-scope`, `--module`), two-edit typos of longer command names, and an unknown first token that is not a path. Give `analyze explain --report` the same unreadable-report hint as `plan` and `compare`. Name the object kind when `--tree` resolves to a commit or blob. Advertise the `--guide`, `--cli` and `--schema` capability views through explicit help, record signal termination (SIGPIPE on a closed stdout) truthfully in the CLI catalog exit codes, and add a catalog drift test so a new flag cannot ship without its documented semantics.
- Report a `global.json` accepted through the JSONC path (comments, trailing commas) with a `global-json-lenient-syntax` diagnostic. Allow complete environment coverage only when all upstream gaps are independently resolved strict-JSON rejections; retain partial status for omitted or malformed project requirements. Consider only `global.json` files that are nearest ancestors of a modeled .NET invocation context, so a Jekyll or Hugo `_data/global.json` no longer receives a .NET diagnostic.
- Add fuzz targets with seed corpora for the gitattributes parser, the `global.json` and `requires-python` readers, saved-report planning input and the capability descriptor, asserting bounded output and determinism.

## 0.8.0 (2026-09-21)

- Add opt-in environment requirement observations from supported project declarations, with bounded .NET `global.json` selection for modeled project-directory invocation contexts. Keep SDK selection, target frameworks, advisory toolchains and unresolved declarations distinct; do not probe installed tools or run builds.
- Add offline follow-up planning from a saved profile and explicit caller questions or modules. Bind decisions to report bytes and source evidence, expose a machine-readable capability registry, and emit inert argument templates with prerequisites and coverage qualifications.
- Extend offline comparison to focused project populations, separate line metrics, affected-project observations, and source-availability evidence. Changed scope, policy and incomplete coverage qualify differences; environment and explanation comparison remain explicitly unsupported.
- Use aggregate schema 1.7.0 only when environment evidence is requested. Existing profiling commands retain their schemas and process contracts.

## 0.7.0 (2026-09-21)

- Add focused .NET and Python/uv project profiling with original-root attribute context, qualified ownership boundaries, and explicit shared declarations. Count primary and explicitly selected related projects separately with optional scc metrics.
- Add bounded source-availability observations for Git LFS pointers, Gitlinks, submodule declarations, and supported local sparse-checkout metadata, without fetching or hydrating content.
- Add fresh language decision traces and bounded explanations of retained project, focus, and availability evidence. Saved-report queries never reopen source paths.
- Use aggregate schema 1.6.0 only for the new capabilities. Preserve existing command schemas; reject new targeted reports in comparison until their population semantics are supported.
- Isolate ordinary draft CI concurrency from full validation, preserving inexpensive draft checks.

## 0.6.1 (2026-09-20)

- Reduce allocation in bounded file reads using capped size hints, while preserving read limits and handling files that grow or shrink. [Measurements](tests/performance/bounded_reader/README.md) record workload-specific speed gains and memory tradeoffs.
- Strengthen aggregation tests with independent full-population references and mutation checks. Add optional checked Bend models with explicit proof boundaries; Bend is not a runtime or ordinary CI dependency.
- Document [design principles](docs/DESIGN_PRINCIPLES.md) and the distinction between analysis scope, execution preferences, and externally enforced resource limits.

## 0.6.0 (2026-09-20)

- Add explicit bounded format inspection for mixed directories, with filename hints, signatures, parsed prefixes and complete supported syntax checks kept distinct. Include vendor/data files, selected-source provenance, read accounting and omissions without archive expansion or content execution.
- Add optional function hotspot distributions using the existing BCA parse. Compute exact fixed-bin counts and top-ten evidence before retention, separated by language/grammar and clean/recovered syntax. Preserve nested-space overlap, bounded names/paths and missing populations.
- Extend offline comparison to format observations and qualified hotspot distributions. Ranking changes do not establish function additions or removals.
- Fix saved-report import for per-file structural provider metrics. Existing structural reports can now be loaded without rejecting their embedded JSON objects.
- Use aggregate schema 1.5.0 only for the new modules; retain existing output contracts. Probe hotspot worker capabilities explicitly, including on empty scans.
- Extend native release and installed-wheel verification with the new capabilities while retaining source and artifact identity checks.

## 0.5.0 (2026-09-20)

- Add opt-in project declaration profiling for npm, Go, Python/uv and Cargo, alongside the existing .NET/Maven/Gradle readers. Report manifest identities, workspace membership, supported local relationships, requirements and named interfaces with their evidence and limitations. Script bodies are withheld; build logic is not executed.
- Add `analyze declarations` for bounded manifest reads without classifying unrelated file contents, and `analyze all --declarations` for combined profiling. Supported manifests have a separate population from language statistics; installed `node_modules` manifests are excluded.
- Add offline `compare` for two saved aggregate reports. Compare supported observations by module, separate provider and policy differences, and qualify incomplete coverage or missing provenance. Source directories and evidence paths are not opened; valid differences retain exit status zero.
- Compare project/workspace declarations, requirements, interfaces, language/content observations, registry and caller-rule observations, imported package evidence, and aggregate/per-file line metrics. Detailed structural/function and graph comparison remain unsupported; renames are not inferred.
- Use aggregate schema `1.4.0` only when declarations are requested, plus separate comparison schema `1.0.0`. Existing profiling commands keep their prior JSON and process contracts.
- Require five additional packaged-core declaration/comparison smoke receipts for release assembly from 0.5.0 onward. Verify executable and fixture identities, expected manifest facts, unchanged defaults, offline comparison, malformed inputs and qualified coverage; retain earlier-version gates unchanged.

## 0.4.0 (2026-09-20)

This release extends the optional profilers while preserving existing command contracts. The [validation report](docs/releases/0.4.0-validation.md) records candidate evidence. The [release preparation](https://github.com/war-and-code/dircue/actions/runs/35478628605) passed all seven jobs and verified all 39 assets before publication.

- Add explicit metadata discovery that includes regular files outside language statistics, with candidate manifest/artifact hints and declared omissions.
- Add static .NET project-graph components, cycles, and degrees while keeping conditional and unresolved references separate.
- Import existing native Syft JSON through `analyze packages --syft-report FILE`, with bounded parsing, credential redaction, explicit coordinate mapping, and caller-provided source binding. Importing does not execute Syft.
- Add caller-supplied observation rules through `--rules-file`, with deterministic metadata/content matching, an exact policy digest, hashes for matched content, selected-source metadata, and coverage limits. Repository files cannot enable rules automatically or disable other modules.
- Add explicit bounded NuGet/npm package-source declarations, with sanitized origins, syntax qualification, deterministic selection, and no package-manager execution.
- Add optional BCA function-space metrics with source spans and hashes. Reuse the native parse, preserve nested-metric semantics, and qualify bounded evidence rather than assigning quality grades.
- Reduce redundant JSON traversal in function-response decoding. [Retained measurements](tests/functions/decode-performance/RESULTS.md) show a 26.3% median decoder-time reduction for the 128-entry fixture; this is not a whole-scan or peak-memory claim.
- Reuse lazy canonical field tables in the optional Syft importer. The [20,000-package fixture](tests/packageevidence/field-table-performance/README.md) allocates 6.41 MiB less per import (1.65%); measured latency remains within the noise threshold. A separate capacity experiment was rejected after increasing memory on malformed inputs.
- Use aggregate schema 1.3.0 only when a new optional module is requested. Existing command output and exit contracts remain regression gates; the integrated development binary matches 209 retained 0.3.0 cases.
- Add a manual workflow for verified draft-release assembly, including packaged native smoke checks and artifact provenance. It does not publish to PyPI or change repository visibility. The five native platform jobs passed in both the release-candidate rehearsal and final release preparation; the published assets matched the verified draft assets.
- Document measured container CPU/memory behavior, conservative evidence interpretation, and the limits of each optional module.

## 0.3.0 (2026-09-17)

- Add opt-in project mapping through `analyze projects` and `analyze all --projects`, including .NET/Maven declarations, conservative Gradle observations, and broader manifest discovery.
- Report declared project and solution relationships, reference target presence, unevaluated conditions, configuration candidates, and ambiguous or unassigned directory attribution.
- Describe selected content by source, test, configuration, generated, vendor, documentation, data, binary, and unknown categories with the basis for each classification.
- Add optional structural analysis across 20 source languages through `analyze structure` and `analyze all --structure`. A separate native worker uses one BCA-owned Tree-sitter parse per file for syntax observations and BCA metrics. Java/C# additionally receive custom declaration counts; unavailable declaration fields remain absent for other languages.
- Report structural omissions, syntax recovery, parser versions, and per-file metrics. Limit worker admission to one process, bound source/output sizes, and enforce a per-file deadline.
- Add native-worker packaging with pinned dependency sources, license notices, checksums, and runtime provenance. The core binary and Python wheels remain usable without this add-on.
- Use aggregate schema 1.2.0 when projects or structure are requested. Existing language JSON, plain `analyze all`, and metrics-only schema 1.1.0 retain their contracts.
- Document staged analysis with a tested report consumer that suggests independent follow-ups and preserves incomplete or unknown evidence for review.

Project mapping reads declarations without running build tools or restoring packages. Structural analysis has documented grammar and per-language observation limits; it does not perform compiler type resolution or construct cross-file call graphs.

## 0.2.0 (2026-09-16)

- Add opt-in scc code metrics through `analyze metrics` and `analyze all --metrics`, with code, comment, blank, and total lines, bytes, file counts, and lexical complexity estimates.
- Report metrics by language and immediate parent directory, with optional per-file rows and explicit coverage and skip reasons.
- Count source files by default, with a broader text scope and bounded full-file reads. XML logs remain excluded from default counting unless attributes include them.
- Extend the aggregate JSON schema to 1.1.0 when metrics are requested. Existing language output and reports without metrics retain their contracts.
- Backport a go-git streaming delta fix: backward copies could reconstruct incorrect bytes from packed Git objects without reporting an error. The fix preserves bounded reads and applies to both language profiling and metrics.
- Close Git object and linked-worktree metadata files on success and error paths, preventing descriptor leaks and Windows cleanup failures.

## 0.1.0 (2026-09-08)

First release as dircue, renamed from auragaze before publication. Language profiling targets GitHub Linguist 9.7.0.

- Portable Go CLI with legacy language output, JSON/breakdown/strategy flags, single-file metadata, and Git revision selection.
- Committed Git-tree analysis by default at repository roots, plus arbitrary directories and explicit working-directory mode.
- Nested Linguist attributes, bounded concurrent classification, generated/vendor/documentation filtering, and language grouping.
- Maintained Enry compatibility fork with pinned Linguist data, centroid classification, pure-Go tokenizer, regeneration provenance, and license notices.
- Ecosystem, framework, and layout detectors with a versioned aggregate JSON schema.
- Differential checks against the actual Ruby CLI and upstream samples, pinned public-repository comparisons, cross-platform builds, and an unprivileged minimal Docker image.
- Java/.NET coverage and synthetic GiB-scale ETL-pipeline/XML, interconnected project, packed-object, and 100,000-file cases, including regressions for binary-prefix detection and tree-size cutoffs.
- Local release packaging for Linux, macOS, and Windows, plus Python wheels containing the same binaries for installation with uv or pip.

Compatibility results apply to Linguist 9.7.0 and the recorded inputs. See the [conformance results](tests/conformance/results/latest.md), [classifier results](tests/conformance/results/samples.md), [final performance results](tests/performance/results/final/README.md), and [documented differences](tests/conformance/DISCREPANCIES.md). Attribute/resource limits, refusal to inspect symlink files, and arbitrary-directory support are intentional differences. Future Linguist releases require renewed comparison.

The [large-input methodology](tests/stress/README.md) distinguishes synthetic scale evidence from the real Java and .NET projects in the public corpus.
