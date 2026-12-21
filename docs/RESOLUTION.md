# Dependency inputs

Use two saved maps to see which local dependency inputs changed. Save the output outside the inspected tree.

```sh
dircue map --resolution-units --json --rev HEAD~1 . > /tmp/before.json
dircue map --resolution-units --json --rev HEAD . > /tmp/after.json
dircue map compare --json /tmp/before.json /tmp/after.json
```

The Go equivalent sets `ResolutionUnits` on [the map options](GO_API.md). The default language path does no additional work. Forest mode does not accept this option.

## Reading the inventory

Inventory completeness and comparison results cover only the supported adapter rules for Maven, Gradle, npm, pnpm, Yarn, NuGet, Go, Python, Ruby and Pub. For example, a Cargo-only repository can have `inventory_complete: true` with no units. A change to its `Cargo.lock` will then produce no unit changes. Check that the expected projects appear as members before relying on a comparison.

For Maven, the inventory uses the following ownership rules. Each root has an ID derived from its manifest path. A reactor owns unconditional module members. A local parent or matching BOM may contribute to several units without merging those roots. A local coordinate match describes a candidate in the selected inventory. It cannot establish which bytes a build would load from a registry. The module list, dependency management and dependency declarations describe different relationships.

For example, if A and B share a local parent POM, editing that parent changes both fingerprints. Editing a README leaves them alone. A BOM imported by coordinate alone stays visible even if its contents are unavailable. External input coverage remains unknown. Only selected `pom.xml` files contribute bytes to `maven-local-inputs-v1`. Registry state, settings, profile activation, plugin behavior and resolver versions are outside the digest. A match establishes equality of the observed local inputs under the stated rules.

Read `inventory_complete`, `unassigned`, unit coverage and reason codes before using a result. A missing, capped, ambiguous or changing input can prevent a complete fingerprint. An uninspected system-scoped JAR or a possible BOM import with unresolved qualifiers leaves the affected unit partial. A skipped subtree qualifies the inventory when it could contain a selected manifest. Installed npm contents under `node_modules` are excluded from declaration selection. The reader uses the same bytes as the declaration parser. It never runs a build or follows a manifest symlink. A live directory cannot provide an atomic snapshot. Select a Git revision when you need repeatable input.

## Maven lookup and uncertainty

- An empty `<relativePath/>` disables local parent lookup. An explicit nonempty path must point to an inspected POM with matching coordinates.
- Omitting `relativePath` in a 4.0 model uses the default `../pom.xml`. If a complete inventory proves that path is absent, the unit reports `repository_parent`. At the selected root, the default points outside the inventory and the unit reports `parent_outside_inventory`. Both permit a fingerprint of the **selected local POMs** when the parent coordinates are literal. Neither establishes where a build obtains its parent. The reader never checks the directory above the selected root. Model 4.1 default lookup remains conditional.
- A matching local BOM must be unique. If an unresolved coordinate could match the requested group, artifact and version, the consumer stays partial even when one other candidate matches exactly. Literal parent coordinates declared in the same POM can supply missing `project.groupId` and `project.version` aliases.
- A system scope, unresolved scope or declared system path can hide a local file in direct, managed or plugin dependencies. These files are not hashed. A possible system dependency keeps the unit partial and retains an external reference if the scope is uncertain.
- The presence of `.mvn/maven.config`, `.mvn/jvm.config`, `.mvn/extensions.xml`, `.mvn/settings.xml` or `settings.xml` qualifies POMs in that project directory and below, including units that share those inputs. The inventory records `maven_config_uninspected` without exposing configuration values. If more than 4,096 distinct configuration directories would need to be tracked, the qualification applies to every unit. Declared build extensions and plugins with an `<extensions>` flag produce `maven_extension_uninspected`, including in profiles and plugin management. A plugin flag is ignored only when it resolves unambiguously to `false` (case-insensitive). These signals prevent a complete fingerprint. Arbitrary custom settings locations, command-line overrides and extension code are not evaluated.

## Resource limits

The declaration reader accepts up to 1 MiB per manifest and 64 MiB across ecosystems. It retains the first 4,096 supported manifests in path order. Resolution also tracks up to 4,096 Maven candidates and a separate 4,096 candidates shared by Gradle and the other adapters. The optional `omitted_manifests` count includes unsupported paths and manifests dropped by these resolution limits. A retained candidate without usable bytes can appear under `unassigned` or as an incomplete input of its unit.

The additional adapters prioritize manifests, configuration and lockfiles over potential auxiliary text files. Within each group, earlier paths in byte order take precedence. They retain up to 16 MiB of selected bytes and accept at most 1 MiB per file. A smaller `content.file_bytes` setting applies to both readers. Reaching the path cap on primary candidates makes the inventory incomplete. A reference beyond a selection cutoff reports `adapter_limit` when absence cannot be established. Unrelated auxiliary text alone does not invalidate the inventory.

If `--budget-files` stops the scan, the inventory is incomplete. A directory preflight can stop before any files are observed. Git may retain names already encountered. Neither case establishes absence.

The `resolution.work` setting applies separately to the Maven graph, Gradle membership and the other adapters as a group. Each allowance defaults to 100,000 steps. Visits and relationships consume work even when several projects share one parsed file. Separate retention budgets limit repeated paths, relationships and other records. These are accounting limits, not a cap on process memory or the serialized map. Exhausting a shared traversal or retention budget makes the inventory incomplete and withholds full fingerprints. To allow more traversal work, choose a value from 1 to 1,000,000.

```sh
dircue map --resolution-units --set resolution.work=250000 --json .
```

The Go option is `ResolutionWork`. Zero selects the default. Adjusting the graph budget leaves the file and byte limits unchanged. Use `dircue map settings --json` to inspect effective settings.

## Fingerprints and comparison

The `path-content-sha256-v1` preimage begins with the ASCII bytes `dircue-resolution-inputs`, NUL, `path-content-sha256-v1`, NUL. For each unique input path in ascending byte order append its unsigned 64-bit big-endian UTF-8 byte length, its root-relative slash-separated UTF-8 bytes and the 32 raw bytes of SHA-256 of the file. Hash that stream with SHA-256. An input named `pom.xml` containing exactly `<project/>` yields `51aa03e5c04bc0c75acb6269f5794888d58e4657786a51a5d2d02e1f5e28c799`. Compare the adapter rule set as well as the fingerprint rule.

`map compare` reports changes under `resolution_units.units` and includes paths and roles from both sides, including deleted files. A stable ID can be unchanged or changed. A root move normally appears as a removal and addition. An old map lacking an inventory, incompatible rules or incomplete evidence can make a comparison unmappable. In that case the comparison retains observed paths and roles from both sides. An unobserved path alone does not establish a deletion. With `--exit-code`, uncertainty takes precedence unless the caller selects `--on-uncertain allow`. Both maps may omit the new section for the original comparison behavior.

## Comparing adapters

Version 1.8 uses `multi-ecosystem-local-inputs-v1` and records an `adapter_version` on each unit. Earlier Maven-only maps remain readable. Comparing one with a new inventory yields `incompatible_rules` even for unchanged POMs. To compare two revisions, generate both maps with the same rules. See [compatibility](COMPATIBILITY.md#18-dependency-adapters-and-routing).

Conditions are observations. A nonempty string under an npm install or prepare lifecycle key yields `npm_lifecycle_script`, and a selected `setup.py` yields `python_setup_script`. Neither establishes that a build uses the script. Uninterpreted Gradle logic is attributed to its script, and selected wrapper properties record presence alone. Script text and wrapper URLs are omitted.

## Gradle inputs and declarations

A selected `settings.gradle` or `settings.gradle.kts` creates a unit, even without a root build script. The reader recognizes literal `include` calls and supported `projectDir` overrides. An unclaimed `build.gradle` or `build.gradle.kts` can form its own unit. Nested settings are independent unless explicit claims overlap. Competing owners, both build-script variants in one directory or uncertain settings can leave a build unassigned. If both settings variants exist in one directory, both units stay partial. Conditional settings, settings plugins and calls such as `dependencies.add(...)` also prevent complete fingerprints.

The `gradle-local-inputs-v1` adapter selects settings, member build scripts, root and member `gradle.properties`, `gradle.lockfile` and `gradle/dependency-locks/*.lockfile`. Root `gradle/wrapper/gradle-wrapper.properties` and `gradle/*.versions.toml` also contribute. A change to the default `gradle/libs.versions.toml` catalog therefore reaches the whole owning unit. Custom catalog wiring, included builds, applied scripts, plugins and computed build logic remain qualified. The reader never runs Gradle or reads user settings outside the selected source.

`gradle_dependencies` retains the configuration name, literal coordinate or `libs.*` accessor, declaration kind, evidence path and state. For example, `testImplementation(platform("org.example:base:3"))` retains the literal configuration and platform kind. Constraints are distinct from direct dependencies. The adapter does not infer Maven scopes or optionality. It checks supported catalog library shapes and simple `version.ref` entries against the default catalog. Missing versions, colliding accessors, unknown aliases and computed or conditional calls cannot establish unconditional declarations.

## Context for a unit

Starting in 1.7, the optional inventory lists observed wrapper and Maven configuration files, profile and activation kinds, plugin extensions, version ranges and supported property references in `conditions`. Each entry records an input path, a fixed code and a state. For example, a wrapper is `observed`, a missing property is `unresolved` and a profile activation is `unevaluated`. A wrapper can be present without ever being invoked. Dircue does not evaluate profile activation against the host.

Markers apply to POMs in the same directory and its descendants, including shared parent and BOM inputs. Unrelated sibling markers do not propagate. At most 4,096 selected Maven marker paths and 65,536 combined condition and package-source observations are retained across units, subject to a separate text budget. Marker overflow discards the marker set so worker arrival order cannot determine which paths survive. Affected units have `context_limit`, partial local inputs and no complete fingerprint.

The unit’s `package_sources` list includes sanitized repository and plugin repository origins from input POMs and applicable settings files, plus settings mirrors. Each observation retains its path and section. Settings files are observed markers outside the fingerprint input list. Their presence does not establish that Maven loaded them.

A missing configuration, incomplete file enumeration, incomplete syntax or declaration counts, or omitted declarations add `registry_evidence_incomplete` at the affected path. In that case, treat the list as incomplete even when the local input fingerprint is complete. An omission unrelated to source extraction, such as ignored server credentials, can leave the registry report partial without triggering this condition. See [registries](REGISTRIES.md) for source selection and disclosure limits.

```sh
dircue map --json --namespace 'maven:org.example.*' .
```

This repeatable flag implies resolution units. Supply one expression per flag or per element of the Go `NamespacePatterns` slice. Commas are invalid. Up to 64 patterns of at most 256 bytes each are accepted. Matching is case sensitive. The example matches `org.example.lib`, and excludes both `org.example` and `org.examples.lib`. Supply the exact group as a separate rule to include it. The only wildcard is a final whole segment. Pattern IDs are the first 16 bytes of SHA-256 over each literal expression, in hexadecimal. The rule-set digest covers the sorted, deduplicated expressions joined by NUL after the prefix `namespace-v1` and NUL.

The inventory associates direct, managed, parent and BOM coordinates with the manifest that supplied them, including shared inputs. Matches are deduplicated and sorted by manifest, declaration kind, coordinate and rule ID. A namespace match cannot establish a registry requirement. Unsupported units and incomplete evidence have explicit statuses. Unknown group IDs cannot establish a negative answer. The comparison is capped at 100,000 combined requirement visits and retained matches, with at most 1,024 matches per unit.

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
| `ruby-local-inputs-v1` | Gemfiles and standalone gemspecs remain separately attributable. A Gemfile includes its lock and can reference local gemspecs or a literal `eval_gemfile` target. | The reader follows only a small whole-file grammar of simple calls and comments. Ruby remains unevaluated, so the inventory exposes individual input hashes and withholds a complete unit fingerprint. |
| `pub-local-inputs-v1` | A standalone pubspec or a literal workspace with `resolution: workspace` members owns its lock. Local path dependency manifests and selected override files contribute. | Glob patterns, repeated package names, missing member resolution, invalid lock structure, nested locks and unevaluated overrides stay partial. |

### NuGet restore boundaries

The nearest `Directory.Packages.props`, `Directory.Build.props`, `Directory.Build.targets` and `global.json` are selected independently. A closer file shadows the ancestor of the same name unless a literal import brings it back. The reader handles relative Windows separators and a leading `$(MSBuildThisFileDirectory)` in supported imports. It considers selected NuGet configuration files from the project directory through the inventory root. Each project also contributes its selected `.csproj.user`, `.fsproj.user` or `.vbproj.user` file and supported imports, including those of referenced projects. A `RestoreConfigFile` redirect leaves the input set partial.

The project-specific `packages.<project>.lock.json` takes precedence over `packages.lock.json`. Spaces in the project name become underscores. If only a case variant exists, both the specific candidate and a possible generic fallback remain visible. Two projects can legitimately share a central props file. Competing claims to one lock cannot establish unique lock ownership.

### Python environments

A file with a `.txt` or `.in` suffix is a standalone candidate if its basename starts with `requirements` or `constraints`, or if its immediate directory is `requirements`. Other selected text files are read by this adapter only through reachable `-r` or `-c` links, including transitive links. The reader also recognizes the corresponding long options. Compact and equals-sign forms can still receive a declaration qualification.

A pyproject can own adjacent `uv.toml`, `uv.lock`, `poetry.lock`, `setup.cfg` and `setup.py`. A referenced local source can contribute its pyproject and adjacent setup files to several environments. Its own package lock does not govern the importer. Nested uv workspace roots retain their separate claims. Setting `tool.uv.managed` to false prevents automatic uv ownership.

### Limits and cost

The adapters use selected source-relative observations and skip `node_modules`. They never follow a symlink, fetch a reference or run a resolver. Recursive input traversal stops at depth 64. Workspace lists are bounded at 128 patterns and a unit retains up to 4,096 input paths. YAML requires a single mapping document without aliases or merge keys, up to 8,192 nodes and depth 64. npm and NuGet reuse the bounded lockfile readers. The other adapters inspect the documented local evidence without checking whether a lock describes the effective package graph.

The following local measurements use the macOS ARM64 CLI on an Apple M1 Max. Each cell gives median elapsed time and median peak RSS over 27 warm directory runs, with `GOMAXPROCS=2`, `--workers 2` and output discarded. The plain and opt-in maps both used `--json`. The second tree adds eight copies of the adapter fixtures and small Maven and Gradle projects to the first tree. Timing ranges overlap, so small differences on one machine should not be treated as a speedup or a regression. Filesystem caches and repository layout affect other runs.

| Tree | Default language scan | Plain map | Map with `--resolution-units` |
| --- | ---: | ---: | ---: |
| 1,200 source and text files, no units | 103 ms / 25.6 MiB | 261 ms / 28.8 MiB | 261 ms / 28.6 MiB |
| 1,528 files, 160 units across ten ecosystems | 146 ms / 25.9 MiB | 435 ms / 33.0 MiB | 452 ms / 34.6 MiB |

`BenchmarkAdapterSelection` isolates additional reader calls. It performs zero content reads for 2,000 unrelated source files or 2,000 unrelated text files. With a requirements file pointing to one other text file, it reads exactly those two files (32 bytes in the fixture). Run the selection and shared-input benchmarks locally with the following commands.

```sh
go test ./internal/scanner -run '^$' -bench '^BenchmarkAdapterSelection$' -benchmem
go test ./internal/resolution -run '^$' -bench '^Benchmark(NuGetSharedImports|PythonSharedSource)$' -benchmem
```

Independent [fixtures and expected inventories](../internal/resolution/testdata/adapters/) exercise shared and unrelated edits, deletions, incomplete reads and unsupported syntax. Integration tests compare selected Git and directory bytes and different worker counts.
