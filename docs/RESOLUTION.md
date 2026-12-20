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

Read `inventory_complete`, `unassigned`, unit coverage and reason codes before using a result. A missing, capped, ambiguous or changing input can prevent a complete fingerprint. A skipped subtree also qualifies the inventory. The initial reader uses the declaration parser's selected bytes and limits, retains at most 4,096 candidate paths and caps graph work at 100,000 visits and evidence entries. It never runs a build. A live directory cannot provide an atomic snapshot.

## Fingerprints and comparison

The `path-content-sha256-v1` preimage begins with the ASCII bytes `dircue-resolution-inputs`, NUL, `path-content-sha256-v1`, NUL. For each unique input path in ascending byte order append its unsigned 64-bit big-endian UTF-8 byte length, its root-relative slash-separated UTF-8 bytes and the 32 raw bytes of SHA-256 of the file. Hash that stream with SHA-256. An input named `pom.xml` containing exactly `<project/>` yields `51aa03e5c04bc0c75acb6269f5794888d58e4657786a51a5d2d02e1f5e28c799`. Compare the adapter rule set as well as the fingerprint rule.

`map compare` reports changes under `resolution_units.units` and includes paths and roles from both sides, including deleted files. A stable ID can be unchanged or changed. A root move normally appears as a removal and addition. An old map lacking an inventory, incompatible rules or incomplete evidence can make a comparison unmappable. With `--exit-code`, uncertainty takes precedence unless the caller selects `--on-uncertain allow`. Both maps may omit the new section for the original comparison behavior.

## Context for a unit

Starting in 1.7, the optional inventory lists observed wrapper and Maven configuration files, profile and activation kinds, plugin extensions, version ranges and supported property references in `conditions`. Each entry has a path and a fixed code. A wrapper can be present without ever being invoked. No activation condition is evaluated against the host. The list is bounded, and a `context_limit` reason identifies exhausted retention. See [registries](REGISTRIES.md) for the origin-only package sources attributed through a selected input.

```sh
dircue map --json --namespace 'maven:org.example.*' .
```

This repeatable flag implies resolution units. The Go option `NamespacePatterns` accepts the same expressions separated by commas. Up to 64 patterns of at most 256 bytes each are accepted. Matching is case sensitive. The example matches `org.example.lib`, and excludes both `org.example` and `org.examples.lib`. Supply the exact group as a separate rule to include it. The only wildcard is a final whole segment. Pattern IDs are the first 16 bytes of SHA-256 over each literal expression, in hexadecimal. The rule-set digest covers the sorted, deduplicated expressions joined by NUL after the prefix `namespace-v1` and NUL.

The inventory associates direct, managed, parent and BOM coordinates with the manifest that supplied them, including shared inputs. A namespace match cannot establish a registry requirement. Unsupported units and incomplete evidence have explicit statuses. Unknown group IDs cannot establish a negative answer. The comparison is capped at 100,000 combined requirement visits and retained matches, with at most 1,024 matches per unit.

See [package evidence comparisons](DEPENDENCY_RECONCILIATION.md) for source-bound report matching.
