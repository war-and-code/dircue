# Saved target inventory

The optional snapshot target observer inventories generation inputs independently of
resolution-unit proposals. A repository containing only loose JAR files needs no
synthetic project. Enable `--targets` on snapshot profiling; the Go snapshot API
accepts target limits. The resulting `targets` observation is validated against
[`targets.schema.json`](../schema/targets.schema.json).
The target inventory version is `1.3.0`. Saved `1.0.0`, `1.1.0` and
`1.2.0` inventories remain readable with their original rules.

Each retained physical path has one stable `target:` identity derived from its
root-relative path. Its kind, selected size, role evidence and unit associations
are saved. Archives, compiled artifacts, executable files, container definitions,
OCI marker/index/blob candidates, manifests and unassigned resolution manifests
are eligible. Vendor, tests, fixtures, examples and generated-output directories
remain eligible. Roles describe evidence, not ownership or generator decisions.
Manifest names include the existing project readers and declaration readers,
including Makefile, Pipfile and pubspec.yaml. Container filename candidates
include Dockerfile/Containerfile prefix and suffix forms, such as .Dockerfile,
app.Containerfile and Dockerfile.debug. Extensionless ZIP/7z and fat Mach-O
signature candidates remain independently addressable.
OCI index and SHA-256 blob paths are candidates only when the corresponding
layout root contains an `oci-layout` marker in the selected inventory. This also
applies to paths listed in a ZIP directory. These observations do
not authenticate an OCI graph or imply that all image blobs were observed.

Unit associations distinguish a declared local relationship, a local unit input,
and an enclosing unit scope hint. A scope hint does not assign ownership. Multiple
unit scopes remain visible with an overlapping-scope role. Existing member paths
are retained when a declared reference originates from that member. The snapshot assembler performs this join against the finished map document, after resolution adapters complete. Generator selection, execution and report bindings remain with the caller. See the [CycloneDX SBOM pipeline guide](guides/CYCLONEDX_SBOM_PIPELINE.md) and the [incremental SBOM harmonization guide](guides/INCREMENTAL_SBOM_HARMONIZATION.md) for reference caller architectures built on `--targets`.

Enumeration, whole-file identity and metadata inspection have independent coverage.
A complete SHA-256 appears only in `identity.sha256` with `status: complete` and an
extent equal to the selected file size. A prefix digest appears in
`identity.prefix_sha256`; matching prefixes never establish whole-file equality.
The metadata observation also identifies its exact complete or prefix extent.
Only archives, compiled artifacts and executables use metadata inspection slots
and bytes. Other kinds record `unsupported` / `not_artifact_format` and remain
independently hashable. Complete inspection coverage means all eligible artifact
inspections completed; unsupported artifact formats and uninspected artifact
members still make coverage partial. Exhausting inspection bytes leaves unused
slots available for empty artifacts. An admitted read that fails consumes its
attempt and records the failure. The omitted target count includes
candidate members already observed when an entire parent row exceeds the output
budget. Skipped subtrees have separate omission reasons because their candidate
counts are unknown.

ZIP central directories are inspected only when the complete container fits the
inspection budget and passes the existing bounded index validator. Candidate
members receive independent target IDs and a `parent_archive` containing the
parent target ID. A member path is relative to that archive. Member payloads are
never extracted or hashed, and nested archives are never expanded. `membership:
complete` describes candidate enumeration in the observed ZIP directory only;
member identities may remain uninspected. Invalid names, duplicate candidates,
row/output caps or incomplete indexes preserve partial/unknown membership.
Other compressed archives remain opaque and explicitly have unknown membership.
OCI marker byte identity similarly leaves graph membership unknown.

Container definition identity describes definition bytes only. Every observed
container definition records `context_coverage: unknown`: COPY/ADD inputs,
directory copies, ignore rules and unresolved external paths are not enumerated
as a build context. Equal definition bytes cannot establish build-context parity.

Default limits are 4,096 retained rows, 32 MiB admitted hash bytes, 32 metadata
inspection attempts, 16 MiB admitted inspection bytes, 16 MiB per-file extent,
and 8 MiB encoded inventory. Configurable maxima are 65,536 rows, 1 GiB admitted
hash bytes, 4,096 metadata attempts, 256 MiB inspection bytes, 64 MiB per-file
extent and 64 MiB output. Metadata inspection never exceeds 16 MiB per file.
These byte ceilings are independent, even when a scanner reader shares the same
bytes. File data uses bounded selected-source readers, with at most the admitted
per-file extent live for this observer. ZIP indexes are capped at 4,096 members
and 2 MiB of central-directory bytes; metadata expansion uses the existing bounded
artifact inspector. An explicit scanner max-file-bytes ceiling also skips target reads for larger
files while retaining their paths, and marks candidate enumeration partial
because hidden signatures may be unobserved. Symlinks and special files are
never followed; their skipped scopes remain explicit. Candidate detection uses
named formats, executable bits and signatures from scanner prefixes. When
language detection skips a vendored file with no recognized target name, the
scanner checks up to 262 bytes for signatures independently of text metrics.
An archive signature takes precedence over an executable bit. Other binary
encodings may go undetected.
The selected path accumulator additionally caps at 100,000
files and 32 MiB of path text; overflow discards that accumulator deterministically.
At most 256 associations are retained per target. Association indexes admit at
most 65,536 references (also constrained by output size), and joining caps work
at 1,048,576 operations. Output space is reserved before each association is
retained; incomplete joins report an association-limit omission.

An overflowing association bucket qualifies only targets that depend on that
path, root or member. Exhausting the shared work or bookkeeping budget can
still leave other joins unverified.

Traversal follows the source selection of the snapshot and never reopens a
worktree in place of a selected Git revision. Sorted path order determines budget
admission; worker count does not change evidence. Summarized directories, tree
caps, unreadable scopes and accumulator overflow make enumeration partial.
`coverage.observed` is then only a lower bound on candidate observations.
`coverage.omitted` counts known omitted target rows; omissions for summarized or
unreadable scopes count affected scopes and do not invent missing target totals.
An empty retained list with partial enumeration cannot establish absence.

Retry deterministically by selecting a narrower source scope or increasing the
independent limits. Save the new snapshot and retain any remaining gaps; do not
treat a retry as establishing completeness merely because it found no new rows.
Observers that were disabled or absent in older snapshots provide unavailable
evidence, not an empty target population.

Focused verification includes 40 loose JAR paths with 32 inspection slots, root
manifest presence/absence, full versus prefix identities with equal-prefix changed
tails, ZIP member associations, row/tree caps, repeated-run stability and worker
parity. `go test ./internal/scanner -run '^$' -bench '^BenchmarkSnapshotTargets$'
-benchmem` compares optional inventory enabled/disabled. On a local Apple M1 Max,
100 iterations over 40 tiny opaque JAR files measured approximately 2.05 ms and
208 KB allocated per scan disabled, versus 2.10 ms and 290 KB enabled. These are
fixture observations, not performance guarantees. The inventory itself admits 600
hash bytes and 480 inspection bytes for this fixture; shared selected reads avoid
an additional physical read for the small files when read sharing is enabled.
