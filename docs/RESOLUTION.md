# Dependency inputs

Use two saved maps to see which local dependency inputs changed. Save the output outside the inspected tree.

```sh
dircue map --resolution-units --json --rev HEAD~1 . > /tmp/before.json
dircue map --resolution-units --json --rev HEAD . > /tmp/after.json
dircue map compare --json /tmp/before.json /tmp/after.json
```

The Go equivalent sets `ResolutionUnits` on [the map options](GO_API.md). The default language path does no additional work. Forest mode does not accept this option.

For end-to-end workflows that combine resolution-unit inventories with external SBOM generators, see the [CycloneDX SBOM pipeline guide](guides/CYCLONEDX_SBOM_PIPELINE.md) and the [incremental SBOM harmonization guide](guides/INCREMENTAL_SBOM_HARMONIZATION.md).

## Reading the inventory

The `multi-ecosystem-local-inputs-v2` rule set supports Maven, Gradle, npm, pnpm, Yarn, Bun, NuGet, Go, Python, Ruby, Pub, Cargo, Composer, Swift, Mix, sbt, Terraform/OpenTofu, Helm, dbt, Flyway and Liquibase with their own ownership rules. Since 2.0.0 the other entries in [supported package managers](PACKAGE_MANAGERS.md) form one unit for each directory. Conda and opam form one unit per manifest file. Check the rule set and `inventory_complete` before interpreting an empty inventory. For example, v2 enumerates [Cargo workspaces and lockfiles](CARGO_RESOLUTION.md) with or without a namespace rule. Earlier inventories cannot establish Cargo absence.

See [Gradle inputs and solution groups](GRADLE_SOLUTION_INVENTORY.md), [Composer](COMPOSER_RESOLUTION.md) and [additional inputs](ADDITIONAL_RESOLUTION_INPUTS.md) for the supported forms. Some adapters always report partial coverage because evaluating build logic would require running inspected code.

With `--resolution-units`, `resolution_units.unassigned` lists the files that belong to no unit. Each entry carries `sha256` on a complete read, so saved snapshot comparison can detect a byte change even without `--targets`. A missing digest leaves identity unverified. These entries establish neither a project owner nor a resolved package graph.

| Reason | Meaning |
| --- | --- |
| `unowned_lockfile` | A known lockfile without a manifest that claims it. |
| `unrecognized_lockfile_name` | A [name that looks like a lockfile](#names-that-look-like-lockfiles), such as `tool.lock` or `tool-lock.json`, that no supported package manager uses. The repository may use one that dircue does not know. The name alone does not prove that the file is a lockfile. |
| `unmodeled_manifest` | A Gradle version catalog without a build, or a `packages.config` without a C#, F# or Visual Basic project. |
| `adapter_manifest_uninspected` | A manifest that could not be read or grouped. |

[Supported package managers](PACKAGE_MANAGERS.md) lists every recognized manifest and lockfile name. The inventory does not recognize `project.assets.json`, `app.deps.json`, `app.nuspec`, `docker-compose.yml` or `.github/workflows/ci.yml` as standalone resolution inputs. Other observers can still identify those files.

A semicolon-separated NuGet item list requires MSBuild evaluation.
`nuget-id-list-withheld` marks the omitted list and qualifies link coverage.
A single package ID in a sibling reference remains usable.

For Maven, the inventory uses the following ownership rules. Each root has an ID derived from its manifest path. A reactor owns unconditional module members. A local parent or matching BOM may contribute to several units without merging those roots. A local coordinate match describes a candidate in the selected inventory. It cannot establish which bytes a build would load from a registry. The module list, dependency management and dependency declarations describe different relationships.

For example, if A and B share a local parent POM, editing that parent changes both fingerprints. Editing a README leaves them alone. A BOM imported by coordinate alone stays visible even if its contents are unavailable. External input coverage remains unknown. Only selected `pom.xml` files contribute bytes to `maven-local-inputs-v1`. Registry state, settings, profile activation, plugin behavior and resolver versions are outside the digest. A match establishes equality of the observed local inputs under the stated rules.

Read `inventory_complete`, `unassigned`, unit coverage and reason codes before using a result. A missing, capped, ambiguous or changing input can prevent a complete fingerprint. An uninspected system-scoped JAR or a possible BOM import with unresolved qualifiers leaves the affected unit partial. A skipped subtree qualifies the inventory when it could contain a selected manifest. Installed npm contents under `node_modules` are excluded from declaration selection. The reader uses the same bytes as the declaration parser. It never runs a build or follows a manifest symlink. A live directory cannot provide an atomic snapshot. Select a Git revision when you need repeatable input.

## Lockfile state

Since 2.0.0 each unit has a `lockfile` object. It says whether the package manager supports a lockfile, whether the selected source contains one and, if not, where it would be. Flyway and Liquibase units omit it because migrations are not packages. Both `dircue map` and `dircue snapshot` need `--resolution-units` to include units.

```json
"lockfile": {
  "manager": "poetry",
  "support": "default",
  "state": "missing",
  "expected_paths": ["services/api/poetry.lock"],
  "paths": [],
  "reasons": []
}
```

| Field | Values |
| --- | --- |
| `manager` | The package manager, which can be more specific than the unit's ecosystem. `unknown` means that the project does not name one. |
| `support` | `default` when normal use writes a lockfile, `opt_in` when the project or a separate command has to ask for it, `none` when the manager has no lockfile, and `unknown` with an unknown manager. |
| `state` | `observed`, `missing`, `indeterminate` or `not_applicable`. |
| `expected_paths` | Where the manager would write a lockfile that is absent. With an unknown manager, one path for each likely tool. |
| `paths` | Observed lockfiles. Each one is also an input of the unit. |
| `reasons` | Codes that qualify the state. Later releases can add more, so treat an unfamiliar code as a qualification. |

`missing` is the only state that says a lockfile could exist and does not. It requires a declared dependency, a manager that supports lockfiles and no sign that the lockfile is elsewhere. `indeterminate` means that dircue cannot tell. Never read it as `missing` or as a pass. `not_applicable` covers managers without lockfiles, such as Maven and Go, and projects without declared dependencies.

An observed lockfile is present. Its content can still be stale or invalid. When a setting names another lockfile, a file at the usual place does not count. When a setting only might do so, or turns the lockfile off, the file counts and `reasons` names the setting. A workspace has one unit, so its members never appear as separate missing lockfiles. With separate lockfiles for each member, `state` is `observed` when any member has one, and `members_without_lockfile` and `expected_paths` name the others.

The names in `expected_paths` of an observed unit are confirmed gaps. A member is left out when its lockfile could exist after all, for example as a symbolic link, beside a file with an unrecognized lockfile name or in a part of the inventory that was cut off. The reason says so.

Gradle lockfile state covers the configurations of each project. An included project counts even without a build script. Locking is `locking_enabled` only when a script calls `lockAllConfigurations` or `activateDependencyLocking` in code that always runs. That is the top level of a script or a block such as `allprojects`, `configurations`, `configurations.all` or `afterEvaluate`. In any other block, a condition, a method or a task it is `locking_unresolved`. The same applies when another call turns locking off. Calls in a `buildscript` block only lock plugins and do not count. `buildscript-gradle.lockfile` and `settings-gradle.lockfile` are unit inputs, but they lock plugins and do not count as the project's lockfile. Rye writes `requirements.lock` and `requirements-dev.lock`, and either one counts. A `pylock.toml` counts only when no other tool is configured or PDM selects that format, because other tools export it. PDM then uses `pdm.lock` only while `pylock.toml` is absent. The root of a PDM workspace locks its members, so a member never reports a missing lockfile. Pipenv uses the files that `lock_format` or the older `use_pylock` selects in the `Pipfile`.

NuGet units and [lockfile contexts](LOCKFILES.md) use the same static evaluation of project files. It follows property order, conditions and imports. A `NuGetLockFilePath` setting therefore changes the expected path, and a `packages.lock.json` that the project does not use is listed under `unassigned`. The unit inventory selects files by name. If the configured name does not look like a lockfile name, such as `locks/app.json`, the state is `indeterminate` even when the lockfile context can tell whether the file exists. The same applies to a value with a backslash, which is a directory separator only on Windows, and to a value that looks like a URL or a credential. The output never repeats the latter.

Node projects name their manager in `packageManager` or, without that field, in `devEngines.packageManager`. Since version 11, pnpm takes only registry, credential and network settings from `.npmrc`, so dircue ignores lockfile settings there when the project names such a version. Only Yarn 2 and 3 read `lockfileFilename`, and only classic Yarn reads `.yarnrc`.

Each answer other than a plain `missing` or `observed` names its reasons. A reason marked yes rules out `missing`. The others explain an answer without changing it.

| Reason | Rules out `missing` | Meaning |
| --- | --- | --- |
| `disabled_by_setting` | no | A committed setting turns the lockfile off. |
| `locking_enabled`, `locking_not_enabled`, `locking_unresolved` | no | Whether the project turns on Gradle or NuGet locking. It is unresolved when a condition or an import that dircue cannot evaluate decides. |
| `package_manager_assumed` | no | No Node project file names a manager. Dircue uses the enclosing project's manager or npm. |
| `expected_paths_truncated`, `paths_truncated` | no | The list was cut to 64 expected or 4096 observed paths. |
| `members_without_lockfile` | n/a | Some members of an observed unit have no lockfile. `expected_paths` names them. |
| `no_declared_dependencies`, `lockfile_not_supported`, `packages_config_lists_versions` | n/a | No lockfile is expected. |
| `dependencies_unknown` | yes | The manifest is a program, uses dynamic dependencies or could not be read. |
| `package_manager_unknown`, `several_package_managers`, `other_manager_lockfile`, `other_manager_project` | yes | Another tool could own the project. This includes a Deno configuration in or above a `package.json` that names no manager, and a `bunfig.toml` beside it. |
| `lockfile_uninspected` | yes | The lockfile is a symbolic link or was not read. A link never counts as observed. A regular file that was too large to read does, with this reason. |
| `lockfile_location_configured` | yes | A setting moves or renames the lockfile. On an observed lockfile, the setting might not apply to it. |
| `lockfile_settings_uninspected`, `lockfile_settings_unresolved` | yes | A settings file was not read, or a setting uses a variable, an invalid value or spellings that disagree. |
| `rush_configuration_unresolved` | yes | `rush.json` and `subspaces.json` do not settle which lockfile the project uses. |
| `ancestor_workspace_uninspected`, `ancestor_project`, `monorepo_tool_unevaluated`, `nested_lockfiles`, `workspace_root_unobserved`, `possible_owner_elsewhere`, `root_module_unconfirmed`, `competing_roots` | yes | Another project can hold the lockfile. |
| `unrecognized_lockfile_name` | yes | A file next to the project is named like a lockfile but matches no rule. A plugin or another tool may have written it. |
| `build_logic_uninspected` | yes | Convention code can enable locking or move the lockfile. |
| `vendored_source` | yes | The project sits below a directory such as `vendor` or `third_party`. |
| `lockfile_association_unresolved` | yes | A lockfile exists but the files do not show that it belongs to this project alone. |
| `expected_path_unknown` | yes | No single path follows from the files. |
| `inventory_incomplete`, `adapter_limit`, `context_limit`, `git_subtree_ancestor_inputs_uninspected` | yes | Not every relevant file was read. |

A snapshot can add the reasons for [missing parent inputs](SNAPSHOT_COMPARE.md), such as `parent_outside_inventory`. They rule out `missing` too.

List each project that could commit a lockfile and has none:

```sh
dircue map --resolution-units --json . |
  jq -r '.resolution_units.units[] | select(.lockfile.state == "missing") | [.id, .lockfile.support, .lockfile.expected_paths[]] | @tsv'
```

Select a Git revision to ask what is committed. A directory scan also sees untracked and ignored files, so a lockfile that exists only on disk counts as observed there. Scan from the repository root. A directory scan of one workspace member cannot see the lockfile above it.

A workspace in which every member keeps a lockfile is `observed` when one member has it. To include its gaps, select `.lockfile.state == "missing" or (.lockfile.reasons | index("members_without_lockfile"))` instead.

A tree ID does not say where the tree sits in a repository. With `--tree` and the ID of a subdirectory, dircue cannot know that parent workspaces and lockfiles exist. Pass a commit, or run dircue from the subdirectory.

Dircue does not install packages or generate lockfiles. [Supported package managers](PACKAGE_MANAGERS.md) shows which other tools read each package manager, so you can pass a unit's `root` and `lockfile.paths` to one of them.

### Names that look like lockfiles

Case does not matter. A file matches when its name has one of these forms:

- `lockfile`, `*.lock` or `*.lockfile`
- `*-lock` or `*.lock`, followed by `.json`, `.json5`, `.yaml`, `.yml` or `.toml`
- `pnpm-lock.*.yaml`, which pnpm writes for a Git branch

Other names, such as `custom.locked` or `versions.txt`, are not reported.

## Maven lookup and uncertainty

- An empty `<relativePath/>` disables local parent lookup. An explicit nonempty path must point to an inspected POM with matching coordinates.
- Omitting `relativePath` in a 4.0 model uses the default `../pom.xml`. If a complete inventory proves that path is absent, the unit reports `repository_parent`. At the selected root, the default points outside the inventory and the unit reports `parent_outside_inventory`. Both permit a fingerprint of the **selected local POMs** when the parent coordinates are literal. Neither establishes where a build obtains its parent. The reader never checks the directory above the selected root. Model 4.1 default lookup remains conditional.
- A matching local BOM must be unique. If an unresolved coordinate could match the requested group, artifact and version, the consumer stays partial even when one other candidate matches exactly. Literal parent coordinates declared in the same POM can supply missing `project.groupId` and `project.version` aliases.
- A system scope, unresolved scope or declared system path can hide a local file in direct, managed or plugin dependencies. These files are not hashed. A possible system dependency keeps the unit partial and retains an external reference if the scope is uncertain.
- The presence of `.mvn/maven.config`, `.mvn/jvm.config`, `.mvn/extensions.xml`, `.mvn/settings.xml` or `settings.xml` qualifies POMs in that project directory and below, including units that share those inputs. The inventory records `maven_config_uninspected` without exposing configuration values. If more than 4,096 distinct configuration directories would need to be tracked, the qualification applies to every unit. Declared build extensions and plugins with an `<extensions>` flag produce `maven_extension_uninspected`, including in profiles and plugin management. A plugin flag is ignored only when it resolves unambiguously to `false` (case-insensitive). These signals prevent a complete fingerprint. Arbitrary custom settings locations, command-line overrides and extension code are not evaluated.

## Resource limits

The declaration reader accepts up to 1 MiB per manifest, 64 MiB in total and 4,096 manifests in path order. Resolution tracks up to 4,096 Maven candidates separately. The other adapters reuse declaration reads. When the declaration reader skips a candidate entirely, the adapter can still read its original selected source. A failed or changed read is never retried.

Each adapter family has its own allowance. npm, pnpm, Yarn and Bun share the Node allowance because they can claim the same packages. Flyway and Liquibase share the migration allowance. The following settings apply only when the inventory is enabled.

| CLI setting | Go option | Default | Maximum | Applies to |
| --- | --- | ---: | ---: | --- |
| `resolution.work` | `ResolutionWork` | 100,000 | 1,000,000 | Traversal steps for the Maven graph and each additional family |
| `resolution.max_files` | `ResolutionMaxFiles` | 4,096 | 16,384 | Selected files per additional family |
| `resolution.max_bytes` | `ResolutionMaxBytes` | 16 MiB | 64 MiB | Retained manifest and configuration bytes per additional family |
| `resolution.lockfile_bytes` | `ResolutionLockfileBytes` | 16 MiB | 32 MiB | Individual lockfiles and Go checksum files in these families |

The CLI accepts positive limits. Go uses zero for the default. Byte overrides accept integers or binary units such as `MiB`. A smaller `content.file_bytes` limit takes precedence. Inspect the effective values with `dircue map settings --json`.

```sh
dircue map --resolution-units --set resolution.work=250000 \
  --set resolution.max_files=8192 --set resolution.max_bytes=32MiB \
  --set resolution.lockfile_bytes=24MiB --json .
```

Non-lockfile inputs retain their 1 MiB per-file bound. Large locks contribute a digest and any syntax qualification. Directory scans stream the digest and only buffer locks that need a syntax check. Git scans use the selected blob. Neither retains raw lockfile bytes after inspection. A separate total lock read allowance per family is the larger of four times `resolution.max_bytes` and one `resolution.lockfile_bytes`. These limits bound the selected data. They do not predict peak process memory or serialized output size.

The adapters prioritize primary files over potential requirements includes and choose paths in byte order. For example, with a ten-file Python limit and eight primary files, the first two auxiliary text paths remain eligible regardless of worker count. Only referenced includes are read. The optional `omitted_manifests` count records omitted manifest candidates. References beyond a selection cutoff have status `adapter_limit` when absence cannot be established. Unrelated text files alone do not invalidate an inventory.

A family that exhausts its selection, traversal or retention allowance makes the inventory incomplete. Other families can still have complete fingerprints. A source-wide omission such as a skipped subtree affects every family. A directory preflight can stop before observing any files. Git may retain paths already encountered.

## Fingerprints and comparison

The `path-content-sha256-v1` preimage begins with the ASCII bytes `dircue-resolution-inputs`, NUL, `path-content-sha256-v1`, NUL. For each unique input path in ascending byte order append its unsigned 64-bit big-endian UTF-8 byte length, its root-relative slash-separated UTF-8 bytes and the 32 raw bytes of SHA-256 of the file. Hash that stream with SHA-256. An input named `pom.xml` containing exactly `<project/>` yields `51aa03e5c04bc0c75acb6269f5794888d58e4657786a51a5d2d02e1f5e28c799`. Compare the adapter rule set as well as the fingerprint rule.

`map compare` reports changes under `resolution_units.units` and includes paths and roles from both sides, including deleted files. A stable ID can be unchanged or changed. A root move normally appears as a removal and addition. An old map lacking an inventory, incompatible rules or incomplete evidence can make a comparison unmappable. In that case the comparison retains observed paths and roles from both sides. With the current inventory rules, a complete unit present in both maps can still compare as changed or unchanged when another family is incomplete. The comparison remains uncertain overall. Missing units cannot establish additions or removals in that case. With `--exit-code`, uncertainty takes precedence unless the caller selects `--on-uncertain allow`. Both maps may omit the new section for the original comparison behavior.

## Comparing adapters

Since 1.9, each reported input can also carry `observed_bytes`. A pair of complete SHA-256 observations for the same path in the same unit under compatible rules yields `equal` or `different`. A role change can therefore have equal bytes. One-sided, unreadable or incompatible observations in uncertain units yield `unavailable`. Missing fields in older reports provide no observation. Text and Markdown append the same label. Equal bytes say nothing about unobserved inputs, build equivalence or cache reuse. A shared file is counted separately for each consumer. The unit status, uncertainty and exit policy are independent of this label.

Optional [Maven management candidates](MAVEN_MANAGEMENT.md) and [NuGet direct links](NUGET_LINKS.md) retain local provenance in saved maps. Neither changes fingerprint semantics or identity-only package comparisons.

[Solution groups](GRADLE_SOLUTION_INVENTORY.md) compare separately under `resolution_units.solution_groups`. A change to solution bytes appears as `solution_manifest`. Changes to declared associations or filter base appear as `solution_membership`. A partial group preserves any comparable file digest observation and makes the comparison uncertain.

Version 1.11 uses `multi-ecosystem-local-inputs-v2` and records an `adapter_version` on each unit. Earlier Maven-only and `multi-ecosystem-local-inputs-v1` maps remain readable. Comparing one with a new inventory yields `incompatible_rules` even for unchanged POMs. To compare two revisions, generate both maps with the same rules. See [compatibility](COMPATIBILITY.md#18-dependency-adapters-and-routing).

Conditions are observations. A nonempty string under an npm install or prepare lifecycle key yields `npm_lifecycle_script`, and a selected `setup.py` yields `python_setup_script`. Neither establishes that a build uses the script. Uninterpreted Gradle logic is attributed to its script, and selected wrapper properties record presence alone. Script text and wrapper URLs are omitted.

## Gradle inputs and declarations

A selected `settings.gradle` or `settings.gradle.kts` creates a unit, even without a root build script. The reader recognizes literal `include` calls across balanced lines, including a trailing comma, and supported `projectDir` overrides. An unclaimed `build.gradle` or `build.gradle.kts` can form its own unit. Nested settings are independent unless explicit claims overlap. Competing owners, both build-script variants in one directory or uncertain settings can leave a build unassigned. If both settings variants exist in one directory, both units stay partial. Nested `include` calls, `includeFlat`, build script name overrides and settings lifecycle hooks prevent a complete fingerprint. A literal flat include also qualifies the named sibling. For a computed name, any immediate sibling could be involved. Unclaimed builds with uncertain ownership remain unassigned. Conditional settings, settings plugins and calls such as `dependencies.add(...)` also prevent complete fingerprints.

A build script can change what its own declarations resolve to. Forced versions, substitutions, component selection, dependency locking, exclusions on a configuration and unrecognized calls on a configuration record `gradle_build_logic_unresolved`. A loop, condition or other nested block inside `dependencies` records `gradle_declaration_unread`, because it can declare packages that the reader does not retain. So does one call that can name several packages, such as a list, a catalog bundle or a variable. A call that is retained without a usable coordinate, such as `project(":lib")`, records `gradle_dependency_unresolved` instead. Creating or reading a configuration, caching settings and an exclusion inside a single dependency leave the fingerprint complete.

The `gradle-local-inputs-v2` adapter selects settings, member build scripts, root and member `gradle.properties`, `gradle.lockfile`, `buildscript-gradle.lockfile`, `settings-gradle.lockfile` and `gradle/dependency-locks/*.lockfile`. Root `gradle/wrapper/gradle-wrapper.properties` and `gradle/*.versions.toml` also contribute. Readers accept both `v1` and `v2` units; comparing a `v1` unit with a `v2` unit reports `incompatible_rules` rather than changed inputs. A change to the default `gradle/libs.versions.toml` catalog therefore reaches the whole owning unit. A selected path under a root’s `buildSrc/` qualifies that build even when the convention code has no build script. Custom catalog wiring, included builds, applied scripts, settings `buildscript` or `dependencyResolutionManagement` blocks, plugins and computed build logic remain qualified. The reader never runs Gradle or reads user settings outside the selected source.

`gradle_dependencies` retains the configuration name, literal coordinate or `libs.*` accessor, declaration kind, evidence path and state. For example, `testImplementation(platform("org.example:base:3"))` retains the literal configuration and platform kind. Constraints are distinct from direct dependencies. The adapter does not infer Maven scopes or optionality. Kotlin literal calls such as `"implementation"("org.example:base:3")` preserve the configuration. The default catalog supports literal versions, `version.ref` and rich constraints using `strictly`, `require`, `prefer` and `reject`. Missing versions, colliding accessors, unknown aliases and computed or conditional calls cannot establish unconditional declarations.

## Context for a unit

Starting in 1.7, the optional inventory lists observed wrapper and Maven configuration files, profile and activation kinds, plugin extensions, version ranges and supported property references in `conditions`. Each entry records an input path, a fixed code and a state. An optional `package` limits the condition to one declared package. For example, npm `overrides` add a `node_overrides_unevaluated` entry for each package they name. Without `package`, the condition covers every declaration in the unit. For example, a wrapper is `observed`, a missing property is `unresolved` and a profile activation is `unevaluated`. A wrapper can be present without ever being invoked. Dircue does not evaluate profile activation against the host.

Markers apply to POMs in the same directory and its descendants, including shared parent and BOM inputs. Unrelated sibling markers do not propagate. At most 4,096 selected Maven marker paths and 65,536 combined condition and package-source observations are retained across units, subject to a separate text budget. Marker overflow discards the marker set so worker arrival order cannot determine which paths survive. Affected units have `context_limit`, partial local inputs and no complete fingerprint.

The unit’s `package_sources` list includes sanitized repository and plugin repository origins from input POMs and applicable settings files, plus settings mirrors. Each observation retains its path and section. Settings files are observed markers outside the fingerprint input list. Their presence does not establish that Maven loaded them.

A missing configuration, incomplete file enumeration, incomplete syntax or declaration counts, or omitted declarations add `registry_evidence_incomplete` at the affected path. In that case, treat the list as incomplete even when the local input fingerprint is complete. An omission unrelated to source extraction, such as ignored server credentials, can leave the registry report partial without triggering this condition. See [registries](REGISTRIES.md) for source selection and disclosure limits.

```sh
dircue map --json --namespace 'maven:org.example.*' .
```

This repeatable flag implies resolution units. Supply one expression per flag or per element of the Go `NamespacePatterns` slice. Commas are invalid. Up to 64 patterns of at most 256 bytes each are accepted. Maven matching is case sensitive. See [namespace patterns](NAMESPACES.md) for Gradle, NuGet, npm, Python, Go and Cargo rules. The example matches `org.example.lib`, and excludes both `org.example` and `org.examples.lib`. Supply the exact group as a separate rule to include it. For Maven the only wildcard is a final whole segment. Pattern IDs are the first 16 bytes of SHA-256 over each literal expression, in hexadecimal. The rule-set digest covers the sorted, deduplicated expressions joined by NUL after the prefix `namespace-v1` and NUL.

The inventory associates direct, managed, parent and BOM coordinates with the manifest that supplied them, including shared inputs. Matches are deduplicated and sorted by manifest, declaration kind, coordinate and rule ID. Under the current rules, a file limit in another adapter family leaves complete Maven namespace evidence intact. Exhausting the shared diagnostic list loses manifest attribution and makes namespace coverage partial. Incomplete Maven membership or local inputs still make that evidence partial. A namespace match cannot establish a registry requirement. Unsupported units and incomplete evidence have explicit statuses. Unknown group IDs cannot establish a negative answer. Declaration matching and shared-file inspection each have a 100,000-step budget. Each unit retains at most 1,024 matches across both passes.

See [package evidence comparisons](DEPENDENCY_RECONCILIATION.md) for source-bound report matching.

## Additional local-input adapters

Unit IDs combine the ecosystem and the selected root manifest path. A file can contribute to several units without merging their roots. Compare the recorded adapter version as well as the fingerprint rule.

| Adapter version | Ownership and selected inputs | When evidence is limited |
| --- | --- | --- |
| `npm-local-inputs-v1` | A standalone `package.json` or a workspace root and explicitly listed members. Exclusions take precedence. Shrinkwrap takes precedence over package-lock. Root `.npmrc` and literal `file:` directory manifests contribute. | Lifecycle hooks, conflicting managers, nested member locks, overrides, repeated workspace names and unsupported patterns qualify the result. |
| `pnpm-local-inputs-v1` | `pnpm-workspace.yaml` supplies membership and exclusions even without a root package manifest. A manager declaration or pnpm lock can identify a standalone project. The root owns `pnpm-lock.yaml`. Root `.npmrc`, workspace configuration and literal `file:` or `link:` manifests contribute. | Membership never comes from the npm workspace field. Configuration beyond the supported package list, hooks and competing roots or locks stay qualified. |
| `yarn-local-inputs-v1` | Explicit package workspaces and exclusions belong to the root's `yarn.lock`. Root `.yarnrc.yml`, `.npmrc` and literal `file:`, `link:` or `portal:` manifests contribute. | The reader recognizes classic and modern lock headers. Nonempty configuration (including `yarnPath`), plugins, unsupported patterns and nested locks remain qualified. |
| `nuget-local-inputs-v1` | Each C#, F# or VB project retains a separate restore unit. Literal project references bring their own applicable inputs. The reader follows selected `.props` and `.targets` imports, nearest automatic files, ancestor NuGet configs and conventional locks. | Conditions, redirects, dynamic imports, imported project references, competing lock owners and case ambiguity can leave a unit partial. Target frameworks remain in project bytes. The inventory does not predict a restore result for each framework. |
| `go-local-inputs-v1` | A standalone `go.mod` or literal `go.work` use members supply the applicable `go.sum` and `go.work.sum`. A local replacement contributes its target `go.mod`. | Replacement-only modules do not supply their own checksums or further replacement rules. Missing or out-of-tree targets, duplicate module identities and competing workspaces limit coverage. |
| `python-local-inputs-v1` | Requirements environments follow literal includes and constraints. Explicit uv workspace members and exclusions group selected pyprojects. Local source packages contribute selected build metadata. Pipfile owns its own Pipfile.lock. | Markers and extras remain in hashed declarations. Unevaluated `setup.py`, `setup.cfg`, Pipfile and unmodeled configuration stay partial. Conditional sources and overlapping environments cannot establish a single resolved environment. |
| `ruby-local-inputs-v1` | Gemfiles, `gems.rb` files and standalone gemspecs remain separately attributable. A Gemfile includes its lock and can reference local gemspecs or a literal `eval_gemfile` target. | The reader follows only a small whole-file grammar of simple calls and comments. Ruby remains unevaluated, so the inventory exposes individual input hashes and withholds a complete unit fingerprint. |
| `pub-local-inputs-v1` | A standalone pubspec or a literal workspace with `resolution: workspace` members owns its lock. Local path dependency manifests and selected override files contribute. | Glob patterns, repeated package names, missing member resolution, invalid lock structure, nested locks and unevaluated overrides stay partial. |

Uncertain ancestor membership in a Node, Go or uv workspace prevents unclaimed descendants from establishing independent complete fingerprints. For Node packages the reader also checks member and ancestor `.npmrc` files. Unmodeled configuration redirects, classic `.yarnrc`, Bun locks and `rush.json` qualify the affected unit. The Go adapter includes selected `vendor/modules.txt` files for the workspace and its main modules.

### NuGet restore boundaries

The nearest `Directory.Packages.props`, `Directory.Build.props`, `Directory.Build.targets` and `global.json` are selected independently. A closer file shadows the ancestor of the same name unless a literal import brings it back. The reader handles relative Windows separators and a leading `$(MSBuildThisFileDirectory)` in supported imports. It considers selected NuGet configuration files from the project directory through the inventory root. Each project also contributes its selected `.csproj.user`, `.fsproj.user` or `.vbproj.user` file and supported imports, including those of referenced projects. A `RestoreConfigFile` redirect leaves the input set partial.

The reader includes co-located legacy `packages.config` and project-specific `packages.<project name>.config` files. It checks both literal spaces and their underscore replacements. A project reference brings the referenced project’s configuration, even within a shared directory. Case or ownership ambiguity in a project-specific configuration keeps the unit partial. Custom or versioned project SDKs and `ProjectReference` updates or removals stay partial. A shared MSBuild file is parsed once. Each consumer pays for the events it replays. The adapter caches directory searches and records repeated qualifications once per file.

The project-specific `packages.<project>.lock.json` takes precedence over `packages.lock.json`. Spaces in the project name become underscores. If only a case variant exists, both the specific candidate and a possible generic fallback remain visible. Two projects can legitimately share a central props file. Competing claims to one lock cannot establish unique lock ownership.

### Python environments

A file with a `.txt` or `.in` suffix is a standalone candidate if its basename starts with `requirements` or `constraints`, or if its immediate directory is `requirements`. Other selected text files are read by this adapter only through reachable `-r` or `-c` links, including transitive links. The reader also recognizes the corresponding long options. Short options can use equals signs, as in `-r=base.txt` and `-c=constraints.txt`.

A pyproject can own adjacent `uv.toml`, `uv.lock`, `poetry.lock`, `setup.cfg` and `setup.py`. The reader retains `pdm.lock`, `pixi.lock`, `requirements.lock`, `pylock.toml` and `pylock.<name>.toml` as evidence with unmodeled lock semantics. A referenced local source can contribute its pyproject and adjacent setup files to several environments. Its own package lock does not govern the importer. Nested uv workspace roots retain their separate claims. Setting `tool.uv.managed` to false prevents automatic uv ownership.

### Limits and cost

The adapters use selected source-relative observations and skip `node_modules`. They never follow a symlink, fetch a reference or run a resolver. Recursive input traversal stops at depth 64. Workspace lists are bounded at 128 patterns and a unit retains up to 4,096 input paths. YAML requires a single mapping document without aliases or merge keys, depth at most 64 and up to 8,192 nodes for configuration or 250,000 for locks. pnpm and Pub inspect the validated YAML mapping directly for a non-null `lockfileVersion` or a `packages` mapping, respectively. npm and NuGet reuse the bounded lockfile readers. The other adapters inspect the documented local evidence without checking whether a lock describes the effective package graph.

The following local measurements use the macOS ARM64 CLI on an Apple M1 Max. Each cell gives median elapsed time and median peak RSS over 27 warm directory runs, with `GOMAXPROCS=2`, `--workers 2` and output discarded. The plain and opt-in maps both used `--json`. The second tree adds eight copies of the adapter fixtures and small Maven and Gradle projects to the first tree. Timing ranges overlap, so small differences on one machine should not be treated as a speedup or a regression. Filesystem caches and repository layout affect other runs.

| Tree | Default language scan | Plain map | Map with `--resolution-units` |
| --- | ---: | ---: | ---: |
| 1,200 source and text files, no units | 117 ms / 25.6 MiB | 294 ms / 28.8 MiB | 292 ms / 28.9 MiB |
| 1,528 files, 160 units across ten ecosystems | 173 ms / 25.9 MiB | 504 ms / 33.1 MiB | 520 ms / 34.7 MiB |

`BenchmarkAdapterSelection` isolates additional reader calls. It performs zero content reads for 2,000 unrelated source files or 2,000 unrelated text files. With a requirements file pointing to one other text file, it reads exactly those two files (32 bytes in the fixture). Run the selection and shared-input benchmarks locally with the following commands.

```sh
go test ./internal/scanner -run '^$' -bench '^BenchmarkAdapterSelection$' -benchmem
go test ./internal/resolution -run '^$' -bench '^Benchmark(NuGetSharedImports|PythonSharedSource)$' -benchmem
```

Independent [fixtures and expected inventories](../internal/resolution/testdata/adapters/) exercise shared and unrelated edits, deletions, incomplete reads and unsupported syntax. Integration tests compare selected Git and directory bytes and different worker counts.
