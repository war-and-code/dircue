# Saved direct-declaration deltas

Unified comparison attaches a `dependency_delta` to changed or unmappable
resolution units. Comparison uses the two saved snapshots only. It never reopens
the checkout, executes build tools, evaluates scripts, or fetches dependencies.

`added` and `removed` contain manifest-attributed direct declarations. `changed`
contains `base_value` and `head_value` records. Records retain a normalized
identity `key`, the observed `coordinate`, declared version/specification and
available scope, optionality, type and classifier. An omitted version means no
version was retained on that direct declaration; it does not mean any resolved
version is absent. Central package management records and Maven managed
dependencies are structural evidence rather than direct dependencies. Go
requirements marked `indirect` are excluded from the direct population.

Identities follow case-sensitive Maven group/artifact plus type/classifier,
case-insensitive NuGet IDs, PEP 503 Python names, Cargo ASCII case folding and
underscore/dash equivalence, exact npm and Go names, and literal Gradle group/artifact names.
Python extras such as `requests[security]` remain in the saved declarations.
The direct delta omits these unsupported combinations and reports partial coverage.
An extras edit alone cannot establish that the package was added or removed.
The four npm dependency sections retain their section as scope, including in
pnpm and Yarn units. Gradle declarations use the saved resolution adapter's
literal observations, including supported default catalog entries. No custom
catalog or script evaluation is performed.

Default Gradle catalogs retain bounded safe `catalog_entries` in manifest
facts. These entries support literal `group:artifact:version` strings,
`module` or `group`/`name` forms, and `version.ref` pointing to a literal
`[versions]` value. Accessor aliases normalize dash/underscore to dots. The
comparator binds the catalog to a complete unit input digest before resolving
`libs` accessors; a changed catalog therefore preserves a direct version delta
even when the build script is byte-identical. Changed catalog entries also produce
`central_management_changed`. The structural digest retains alias and coordinate
changes, unreferenced versions and versions shared with plugins.
Missing, ambiguous, unsafe,
rich-version, or capped catalog evidence stays partial. Capture retains at
most 128 entries per file and one MiB across all catalog records, with
deterministic omission when the aggregate bound is exceeded. Version strings
with recognizable credential prefixes or assignments are withheld. As with
other declared identifiers, arbitrary opaque secrets cannot be identified reliably.

## Joining comparison and reconciliation

Use the same snapshot side and bind its SHA-256. Join the unit `id` to
`unit_id` and the declaring `manifest` to `member_id` within that unit.
For Maven and Gradle, join `coordinate` (group and artifact) to the reconciliation
`key`. The Maven delta `key` also includes the type (default `jar`) and any
classifier. For other supported ecosystems use the normalized `key` on both
sides. Retain variants, inherited sources, bindings, scopes and frameworks
when a join has multiple candidates. A shared identity alone cannot establish
version agreement.

Python and Cargo declaration deltas retain the pin operators `==` and `=`
and normalize surrounding whitespace. Reconciliation extracts the literal
`declared_version` without that operator. A conditional declaration such as
a profile-only Maven dependency can carry `condition` with the marker
`condition-present; expression-withheld`. This does not assert activation.
Recognizable credential-bearing versions are withheld during snapshot capture,
including in map and profile evidence.

## Matching changes

When a whole unit is added or removed, structural evidence is required only
on the observed side once the opposite inventory establishes absence. A
removed unit can therefore have a complete delta.

Matching first cancels identical records. A remaining old/new pair for one
manifest and normalized package identity becomes a change only when the match
is unambiguous. Maven type/classifier changes can pair through their common
group/artifact when exactly one old and new record remain. Ambiguous variants
retain separate removals and additions and the `ambiguous_declaration_match`
qualification. Variant identity changes also require complete declaration and
bound structural evidence. Limited coverage preserves only independently
supported removals and additions.
Input serialization order and worker scheduling do not choose
the match.

`structural_changes` is a list of factual codes and optional input paths:

- `parent_or_bom_changed`, `central_management_changed`,
  `build_or_toolchain_config_changed`, `lockfile_changed`, and
  `workspace_membership_changed` identify changed resolution-sensitive inputs.
- `unexplained_input_change` retains changes in the independently captured
  manifest remainder, including properties and other configuration. A literal
  dependency bump does not suppress this evidence.
- `exclusions_changed`, `property_or_version_indirection_changed`,
  `profiles_changed`, and `conditional_imports_changed` retain independent
  category evidence. Maven BOM imports use `parent_or_bom_changed`.
- `declaration_order_changed` identifies changed source order where the saved
  evidence retains that order. Hashed identity tokens compare relative order
  among common declarations even when others are added or removed. This includes
  Maven direct dependencies, plain Python requirements and Gradle literal
  dependencies in supported blocks. Retention is bounded at 128 tokens per file
  and 65,536 per snapshot. Ambiguous duplicates or changed sequences without
  sufficient tokens produce `declaration_order_unknown`.
  Maven ordering can alter equal-depth transitive mediation. This observation
  does not describe the mediated version. A removal reports the removed direct
  declaration without predicting which transitive dependency wins afterward.
- `unmodeled_or_conditional_declaration`, `missing_or_truncated_input`, and
  `declaration_order_unknown` describe unavailable or incomplete static evidence.
- `delta_limit_reached` means observations were omitted to respect bounds.
- `conflicting_declaration_evidence` qualifies different saved direct
  declarations when every supporting unit input has identical complete bytes.
  Changed supporting inputs, such as a Gradle catalog, do not establish this
  contradiction. Ambiguous duplicate order tokens qualify order as unknown
  without asserting that a source reorder occurred.

The snapshot's manifest facts retain whole-input hashes and, for supported
static forms, independent remainder and order hashes. These hashes contain no
source text. Maven and MSBuild structural readers decode the same supported XML
encodings as the declaration readers, including ISO-8859-1 and BOM-marked
UTF-16. The whole-input digest always covers the original bytes.
A fact is usable only when its whole-input digest matches the
corresponding complete resolution input. A member manifest with missing,
conflicting or unseparated facts keeps coverage partial even when its direct
declarations are unchanged. Unsupported syntax, expressions, conditional imports,
missing facts, and older snapshots receive explicit qualifications. The
observer never assumes that a matching direct dependency set explains every
changed byte.

`coverage` is `complete`, `partial`, or `unavailable`. Complete concerns the
retained static direct declarations and structural evidence for this unit;
it does not establish effective, resolved or transitive graph coverage. A
conditional observation or omitted declaration makes coverage partial.
Maven dependencies with an explicitly empty version or a dynamic
`RELEASE` or `LATEST` selector also qualify coverage. A missing version
element can instead reflect dependency management. MSBuild import evidence
covers project files and shared `.props`, `.targets` and `.user` inputs.
The entire shared configuration remains structural evidence.
Missing declaration observations or incompatible comparison scope make it
unavailable. Missing observations never establish an empty dependency set. An unmatched record is
reported as added or removed only when the opposite manifest retains complete
direct-declaration evidence, or its absence from the unit has independently been
established. Missing projects, affected-manifest diagnostics and lost diagnostic
coverage suppress such absence claims with `declaration_absence_unverified`.
Observed matched changes remain visible. Unrelated omitted manifests and partial
resolved-graph evidence do not suppress a retained manifest's literal deltas.
The supported Gradle literal/catalog population is checked separately from its
overall static-subset qualification.
Even a complete delta without structural changes cannot establish transitive
equivalence, authenticate a report producer, or authorize reuse of a baseline
SBOM. Those decisions require independent head evidence and caller policy.

The reusable internal API is `NewIndex(declarations, manifestFacts)` followed
by `Compare(baseUnit, headUnit, baseIndex, headIndex, limits, scopeReasons...)`. Indexing happens
once per saved snapshot. A nil unit is accepted only after the caller proves
absence in a compatible complete inventory. The caller handles incompatible
scope with `Unavailable(reason)`. `Limits` defaults to 2048 combined rows,
4096 bytes per retained string and one MiB per unit; envelope comparison applies
its own aggregate bounds. Oversized values omit entire observations rather
than producing truncated identities. Raw URLs, expressions and credentials
are withheld; structural output contains fixed codes, relative paths and
non-reversible digests.
