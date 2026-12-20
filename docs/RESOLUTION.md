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

For example, if A and B share a local parent POM, editing that parent changes both fingerprints. Editing a README leaves them alone. A BOM imported by coordinate alone stays visible even if its contents are unavailable. External input coverage remains unknown. Registry state, settings outside the selected source, activation, plugins and resolver versions are outside the fingerprint. A match establishes equality of the observed local inputs under the stated rules.

Read `inventory_complete`, `unassigned`, unit coverage and reason codes before using a result. A missing, capped, ambiguous or changing input can prevent a complete fingerprint. An uninspected system-scoped JAR or a possible BOM import with unresolved qualifiers leaves the affected unit partial. A skipped subtree qualifies the inventory when it could contain a selected manifest. Installed npm contents under `node_modules` are excluded from declaration selection. The reader uses the same bytes as the declaration parser. It never runs a build or follows a manifest symlink. A live directory cannot provide an atomic snapshot. Select a Git revision when you need repeatable input.

## Resource limits

The declaration reader accepts up to 1 MiB per manifest and 64 MiB in total across ecosystems. It retains the first 4,096 supported manifests in path order. The resolution inventory also retains up to 4,096 Maven candidate paths. The optional `omitted_manifests` count covers additional Maven paths and those the inventory cannot represent. A retained candidate without a usable read appears under `unassigned`. A lower `content.file_bytes` setting also limits manifest reads.

By default, grouping and collecting evidence share 100,000 traversal steps. Visits, relationships and repeated evidence from shared inputs consume steps. The path and relationship text budget is 16 MiB. Exceeding either budget marks the inventory incomplete and withholds fingerprints. To allow more graph work, use a value from 1 to 1,000,000.

```sh
dircue map --resolution-units --set resolution.work=250000 --json .
```

The Go option is `ResolutionWork`. Zero selects the default. Adjusting the graph budget leaves the file and byte limits unchanged. Use `dircue map settings --json` to inspect effective settings.

## Fingerprints and comparison

The `path-content-sha256-v1` preimage begins with the ASCII bytes `dircue-resolution-inputs`, NUL, `path-content-sha256-v1`, NUL. For each unique input path in ascending byte order append its unsigned 64-bit big-endian UTF-8 byte length, its root-relative slash-separated UTF-8 bytes and the 32 raw bytes of SHA-256 of the file. Hash that stream with SHA-256. An input named `pom.xml` containing exactly `<project/>` yields `51aa03e5c04bc0c75acb6269f5794888d58e4657786a51a5d2d02e1f5e28c799`. Compare the adapter rule set as well as the fingerprint rule.

`map compare` reports changes under `resolution_units.units` and includes paths and roles from both sides, including deleted files. A stable ID can be unchanged or changed. A root move normally appears as a removal and addition. An old map lacking an inventory, incompatible rules or incomplete evidence can make a comparison unmappable. In that case the comparison retains observed paths and roles from both sides. An unobserved path alone does not establish a deletion. With `--exit-code`, uncertainty takes precedence unless the caller selects `--on-uncertain allow`. Both maps may omit the new section for the original comparison behavior.
