# Dependency inputs

Use two saved maps to see which local Maven inputs changed. Save the output outside the inspected tree.

```sh
dircue map --resolution-units --json --rev HEAD~1 . > /tmp/before.json
dircue map --resolution-units --json --rev HEAD . > /tmp/after.json
dircue map compare --json /tmp/before.json /tmp/after.json
```

The Go equivalent sets `ResolutionUnits` on [the map options](GO_API.md). The default language path does no additional work. Forest mode does not accept this option.

## Reading the inventory

Version 1 of `resolution_units` starts with Maven. Each root has an ID derived from its manifest path. A reactor owns unconditional module members. A local parent or matching BOM may contribute to several units without merging those roots. A local coordinate match describes a candidate in the selected inventory. It cannot establish which bytes a build would load from a registry. The module list, dependency management and dependency declarations describe different relationships.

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
