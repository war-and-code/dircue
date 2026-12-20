# Dependency inputs

Use two saved maps to see which local dependency inputs changed. Save the output outside the inspected tree.

```sh
dircue map --resolution-units --json --rev HEAD~1 . > /tmp/before.json
dircue map --resolution-units --json --rev HEAD . > /tmp/after.json
dircue map compare --json /tmp/before.json /tmp/after.json
```

The Go equivalent sets `ResolutionUnits` on [the map options](GO_API.md). The default language path does no additional work. Forest mode does not accept this option.

## Reading the inventory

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

The declaration reader accepts up to 1 MiB per manifest and 64 MiB in total across ecosystems. It retains the first 4,096 supported manifests in path order. The resolution inventory also retains up to 4,096 Maven candidate paths. The optional `omitted_manifests` count covers additional Maven paths and those the inventory cannot represent. A retained candidate without a usable read appears under `unassigned`. A lower `content.file_bytes` setting also limits manifest reads. If `--budget-files` stops the scan, the inventory is incomplete. A directory preflight can stop before any files are observed. Git may retain names already encountered. Neither case establishes absence.

By default, grouping and collecting evidence share 100,000 traversal steps. Visits, relationships and repeated evidence from shared inputs consume steps. The path and relationship text budget is 16 MiB. Exceeding either budget marks the inventory incomplete and withholds fingerprints. To allow more graph work, use a value from 1 to 1,000,000.

```sh
dircue map --resolution-units --set resolution.work=250000 --json .
```

The Go option is `ResolutionWork`. Zero selects the default. Adjusting the graph budget leaves the file and byte limits unchanged. Use `dircue map settings --json` to inspect effective settings.

## Fingerprints and comparison

The `path-content-sha256-v1` preimage begins with the ASCII bytes `dircue-resolution-inputs`, NUL, `path-content-sha256-v1`, NUL. For each unique input path in ascending byte order append its unsigned 64-bit big-endian UTF-8 byte length, its root-relative slash-separated UTF-8 bytes and the 32 raw bytes of SHA-256 of the file. Hash that stream with SHA-256. An input named `pom.xml` containing exactly `<project/>` yields `51aa03e5c04bc0c75acb6269f5794888d58e4657786a51a5d2d02e1f5e28c799`. Compare the adapter rule set as well as the fingerprint rule.

`map compare` reports changes under `resolution_units.units` and includes paths and roles from both sides, including deleted files. A stable ID can be unchanged or changed. A root move normally appears as a removal and addition. An old map lacking an inventory, incompatible rules or incomplete evidence can make a comparison unmappable. In that case the comparison retains observed paths and roles from both sides. An unobserved path alone does not establish a deletion. With `--exit-code`, uncertainty takes precedence unless the caller selects `--on-uncertain allow`. Both maps may omit the new section for the original comparison behavior.

## Comparing adapters

Version 1.8 uses `multi-ecosystem-local-inputs-v1` and records an `adapter_version` on each unit. Earlier Maven-only maps remain readable. Generate both maps with the same rules for an actionable comparison. The scanner retains up to 4,096 additional candidate files and 16 MiB of selected bytes, with a 1 MiB per-file limit or a smaller caller limit. Candidate paths include text files that may be referenced from requirements. The scanner excludes `node_modules`. Exceeding the path budget makes the inventory incomplete. Changed, skipped and oversized inputs cannot support a complete digest.

Conditions are observations. A nonempty string under an npm install or prepare lifecycle key yields `npm_lifecycle_script`, and a selected `setup.py` yields `python_setup_script`. Neither establishes that a build uses the script. Uninterpreted Gradle logic is attributed to its script, and selected wrapper properties record presence alone. Script text and wrapper URLs are omitted.

## Gradle inputs and declarations

Gradle units start at selected `settings.gradle[.kts]` or, for an unclaimed build, `build.gradle[.kts]`. The passive settings reader recognizes its bounded literal `include` and `projectDir` subset; ambiguous membership is unassigned and qualified. A settings-only root is retained. Nested settings form independent roots unless explicit membership creates ambiguity. These are observed declarations, not an evaluated Gradle project graph.

The adapter includes the selected settings and member build scripts, root `gradle.properties` and `gradle.lockfile`, member-local properties and lockfiles, `gradle/wrapper/gradle-wrapper.properties`, `gradle/*.versions.toml`, and `gradle/dependency-locks/*.lockfile`. The default `gradle/libs.versions.toml` catalog is available to each supported member; editing it changes the unit fingerprint when the inventory is complete. Custom catalog wiring, included builds, scripts applied from elsewhere, plugins and other computed build logic remain qualified. Inputs outside the selected source and user Gradle settings are not read.

`gradle_dependencies` preserves the configuration name, literal coordinate or `libs.*` accessor, declaration kind, evidence path, and declared or unresolved state. Direct dependencies, constraints and platform wrappers remain distinct; configuration names are not translated into Maven scopes or optionality. Unknown aliases, computed expressions and unsupported syntax are unresolved. Catalog aliases are checked against the default catalog without evaluating versions or fetching packages. The tokenizer skips comments and strings and rejects unsupported quoting; no Gradle process or repository code runs.

## Context for a unit

Starting in 1.7, the optional inventory lists observed wrapper and Maven configuration files, profile and activation kinds, plugin extensions, version ranges and supported property references in `conditions`. Each entry records an input path, a fixed code and a state. For example, a wrapper is `observed`, a missing property is `unresolved` and a profile activation is `unevaluated`. A wrapper can be present without ever being invoked. Dircue does not evaluate profile activation against the host.

Markers apply to POMs in the same directory and its descendants, including shared parent and BOM inputs. Unrelated sibling markers do not propagate. At most 4,096 selected Maven marker paths and 65,536 combined condition and package-source observations are retained across units, subject to a separate text budget. Marker overflow discards the marker set so worker arrival order cannot determine which paths survive. Affected units have `context_limit`, partial local inputs and no complete fingerprint. See [registries](REGISTRIES.md) for the origin-only package sources attributed through a selected input.

```sh
dircue map --json --namespace 'maven:org.example.*' .
```

This repeatable flag implies resolution units. The Go option `NamespacePatterns` accepts the same expressions separated by commas. Up to 64 patterns of at most 256 bytes each are accepted. Matching is case sensitive. The example matches `org.example.lib`, and excludes both `org.example` and `org.examples.lib`. Supply the exact group as a separate rule to include it. The only wildcard is a final whole segment. Pattern IDs are the first 16 bytes of SHA-256 over each literal expression, in hexadecimal. The rule-set digest covers the sorted, deduplicated expressions joined by NUL after the prefix `namespace-v1` and NUL.

The inventory associates direct, managed, parent and BOM coordinates with the manifest that supplied them, including shared inputs. Matches are deduplicated and sorted by manifest, declaration kind, coordinate and rule ID. A namespace match cannot establish a registry requirement. Unsupported units and incomplete evidence have explicit statuses. Unknown group IDs cannot establish a negative answer. The comparison is capped at 100,000 combined requirement visits and retained matches, with at most 1,024 matches per unit.

See [package evidence comparisons](DEPENDENCY_RECONCILIATION.md) for source-bound report matching.

## Additional local-input adapters

The opt-in inventory also supports the adapters below. Each unit records its
own `adapter_version`; comparison must check it in addition to the common
fingerprint rule set. Sharing an input does not merge independent invocation
roots. These are syntactic inventories of the selected source, not evaluated
resolver results.

| Adapter version | Ownership and selected inputs | Deliberate limits |
| --- | --- | --- |
| `npm-local-inputs-v1` | A standalone `package.json`, or a root with explicitly listed workspace members and exclusions. npm shrinkwrap takes precedence over package-lock. Selected root `.npmrc` and literal `file:` directory dependency manifests contribute. | npm workspace rules do not establish pnpm membership. Lifecycle hooks, conflicting managers, nested member locks, overrides and unsupported patterns qualify the inventory. |
| `pnpm-local-inputs-v1` | `pnpm-workspace.yaml` supplies membership and exclusions; a package-manager declaration or pnpm lock can identify a standalone root. The root owns `pnpm-lock.yaml`; root `.npmrc`, workspace configuration and literal `file:`/`link:` package manifests contribute. | `package.json` workspaces are not interpreted as pnpm membership. Hooks remain unevaluated. Nested or competing roots/locks stay ambiguous. |
| `yarn-local-inputs-v1` | Explicit package workspaces and exclusions belong to the root's `yarn.lock`. Root `.yarnrc.yml`, `.npmrc` and literal `file:`/`link:`/`portal:` directory manifests contribute. | Yarn classic/modern lock headers are recognized; unsupported configuration, plugins, patterns and nested locks remain qualified. No Yarn process runs. |
| `nuget-local-inputs-v1` | Each selected C#/F#/VB project remains an independent restore unit. It includes literal supported `.props`/`.targets` imports and project references, the nearest `Directory.Packages.props`, `Directory.Build.props`, `Directory.Build.targets` and `global.json`, ancestor selected NuGet configs and conventional project lockfiles. | Conditions, dynamic/wildcard imports and custom NuGet lock paths remain partial. Multiple target frameworks are preserved in project bytes; they are not collapsed into an asserted effective restore result. A nearer central file shadows an ancestor unless explicitly imported. |
| `go-local-inputs-v1` | A standalone `go.mod`, or literal `go.work` use members, with applicable `go.sum`/`go.work.sum`. Literal local replacements add selected target module manifests and checksum inputs without merging independent roots. | Uses the existing upstream Go module grammar. External/platform-dependent paths, cycles, missing targets and overlapping workspaces remain qualified. External replacements/artifacts are outside local input coverage. |
| `python-local-inputs-v1` | Separate requirements environments follow selected literal `-r` includes and `-c` constraints, including transitive includes. A pyproject owns adjacent environment/lock configuration; explicit uv workspace members and exclusions group selected pyprojects. Literal uv path sources may contribute to several units. | Markers and extras remain in hashed declarations. `setup.py` is unevaluated and partial; `setup.cfg`/Pipfile environment semantics remain partial. Relative requirement includes may name selected `.txt` files outside conventional requirements directories. Compact/equal-sign constraint forms are tracked and conservatively qualified by the existing parser. |
| `ruby-local-inputs-v1` | Gemfile and standalone gemspec candidates remain separately attributable. A Gemfile includes its lockfile, statically selected local gemspecs and supported selected literal `eval_gemfile` targets. | Ruby is never evaluated. Ruby units therefore expose input hashes and relationships while withholding an unqualified unit fingerprint. Dynamic gemspec selection is explicit uncertainty. |
| `pub-local-inputs-v1` | A standalone pubspec, or literal workspace lists with member `resolution: workspace`, owns its lockfile. Selected local path dependency manifests and override files contribute. | Glob/ambiguous workspace ownership, missing member resolution, nested locks and unevaluated overrides remain partial. |

npm and NuGet lock syntax reuses the existing bounded lockfile readers. The other
adapters inventory documented static inputs without claiming package graph or
lockfile consistency. Unsupported syntax never becomes a complete inventory.
Auxiliary manifests already retained as adjacent inputs (for example a
pyproject's setup.py/setup.cfg) are accounted for without redundant unassigned
entries. An input may legitimately contribute to several units.

The adapters inspect only source-relative selected observations. They exclude
all paths beneath a `node_modules` segment. They never reopen a host path or
fetch a referenced file. The shared adapter selection retains at most 4,096
files and 16 MiB of bytes; one file is capped at 1 MiB, recursive input traversal
at depth 64, workspace patterns at 128, YAML structure at 8,192 nodes/depth 64,
and shared graph work at 100,000 operations. A unit retains at most 4,096 input
paths. Limits and incomplete selected reads withhold full fingerprints. Symlinks
and other nonregular entries contribute uncertainty, never target bytes.
All selected `.txt` files are eligible for bounded include reads, but only
requirements/constraints candidates become standalone Python environments;
unrelated text files never contribute merely because they were selected.

Independent fixtures and deterministic full-output goldens live in
`internal/resolution/testdata/adapters/`. They cover all eight adapter versions,
shared-input changes, unrelated files, deletion, incomplete reads, manager
exclusions, nearest .NET configuration, unsupported syntax and ownership/budget
limits. Equivalent selected byte observations produce identical results across
caller source modes and observation order. Actual selected Git/directory
traversal and worker parity are checked separately by scanner integration tests.
