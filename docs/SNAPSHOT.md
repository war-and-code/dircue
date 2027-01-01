# One repository snapshot

Use `snapshot` to select a source once and get a graph and a profile in one JSON document. For example, to inspect the manifests, local dependency inputs, lockfiles and content of a committed tree, run

```sh
dircue snapshot --source git --rev HEAD --projects --resolution-units \
  --lockfiles --content --json . > ../snapshot.json
dircue capabilities --schema snapshot > ../snapshot.schema.json
```

The command always emits JSON. You can omit `--json` or pass it explicitly. Passing `--json=false` fails before scanning. Write output outside the input directory. Check the exit status before consuming stdout. For reproducible runs pin the executable and use a full commit ID with `--rev` or a tree ID with `--tree`. The default `auto` policy can select the working directory. For a directory without Git, pass `--source directory`.

The CLI warns on stderr when the saved output exceeds 33,554,432 bytes (32 MiB,
including the final newline) or 1,000,000 JSON values. The full JSON still goes
to stdout. Both `compare` and `reconcile` reject inputs over either limit.
See [comparison limits and scope](SNAPSHOT_COMPARE.md) before reducing the selection.

## Reading the result

Check for `kind: "snapshot"` and `schema_version: "2.0.0"`. Each nested document keeps its own version and coverage. An omitted optional section means it was not requested or was unavailable. Inspect warnings, coverage reasons, limits and omissions before inferring absence. There is no combined success score.

| Section | Included by default | Optional observations |
| --- | --- | --- |
| `map` | Source, entities, relationships, deployables, interfaces and capabilities | `--resolution-units`, repeatable `--namespace`, directory `--digest git` or `--digest raw` |
| `profile` | Languages, discovery, declarations, formats, availability, registries and environments | `--projects`, `--metrics`, `--lockfiles`, `--npm-workspace-locks`, `--assessment`, `--structural-worker PATH` |
| `selection` | Effective source limits, selection version and whether files above the scan root were left [uninspected](SNAPSHOT_COMPARE.md) | `--selection-sha256` for caller-defined source scope |
| `manifest_facts` | Off | `--resolution-units` captures structural hashes and bounded order evidence alongside unit fingerprints |
| `targets` | Off | `--targets` enables the [target inventory](TARGETS.md) and resolution units |
| `contexts` | Off | `--context-file` binds scoped caller digests to observed IDs |
| `content` | Off | `--content`, `--shapes` for XML and JSON Lines, `--artifacts` for selected binary and archive metadata |

Use `--shapes --suppress-names` to omit shape field names. Other sections still include paths and declared identifiers. Choose `--metrics --metrics-scope text --files` for per-file text metrics. Functions and hotspots require an explicitly selected trusted local worker. The built-in profilers run offline and do not execute inspected content. See `snapshot --help` for per-observer limits.

## Go migration

Change the module requirement to `github.com/war-and-code/dircue/v2`. Update imports of both `dircuemap` and `pkg/mapdoc` together. A v1 package and a v2 package with the same exported names have distinct Go types. Build a checkout with `make build`, or use the [tagged install commands](DISTRIBUTION.md#go-module-installation).

```go
import "github.com/war-and-code/dircue/v2/dircuemap"

report, err := dircuemap.Snapshot(ctx, root, dircuemap.SnapshotOptions{
    Map: dircuemap.Options{Source: "git", Revision: commit, ResolutionUnits: true},
    Projects: true, Lockfiles: true, Content: true,
})
if err != nil {
    return err
}
// Pass report.Map to existing v2 map consumers.
```

The zero snapshot options select automatic source detection and skip the optional directory digest. Setting `Map` to `dircuemap.DefaultOptions()` explicitly selects the map's Git-style directory digest. Use keyed literals. Provide a cancellation context for bounded caller lifetimes.

The language-only CLI, `analyze`, `map`, the Go `Build` API and their individual JSON formats remain available. Use `map` for provider attachments, forest mode, invocation settings, CLI run statistics and OS resource controls. Give saved-map readers the nested map and profile readers the nested profile when the selected modules are supported. Passing the whole snapshot to a 1.x reader is unsupported. Older strict schemas may reject newly added fields, so export schemas from the producing executable.

## Working with a saved snapshot

See [Compare two saved snapshots](SNAPSHOT_COMPARE.md) for the offline CLI, Go API, context format and limits. For complete end-to-end SBOM orchestration and incremental baseline-reuse workflows built on saved snapshots, see the [CycloneDX SBOM pipeline guide](guides/CYCLONEDX_SBOM_PIPELINE.md) and the [incremental SBOM harmonization guide](guides/INCREMENTAL_SBOM_HARMONIZATION.md).

The graph, profile and optional content are separate fields of `dircuemap.SnapshotReport`. A saved snapshot keeps the original declarations and their coverage alongside graph identities and artifact observations. Retain these sections together. A map projection alone loses profile and content evidence. The existing `map compare` accepts saved maps only.

For a decoded JSON object, `schema.ValidateSnapshot` checks the bundled schemas and agreement on source mode, tree and commit wherever those identifiers are reported. It loads no external resources. Before decoding untrusted bytes, bound the size, nesting and numeric inputs and reject duplicate keys. Use `mapdoc.Validate` for graph invariants. These checks cannot authenticate an input or prove that a directory stayed unchanged.

## Cache and runtime controls

Use `--cache DIR` for an opt-in fact cache outside the selected source. As with `map`, `--cpu-limit` accepts up to 1024 logical CPUs and rounds fractions up for Go scheduling. `--memory-limit` accepts bytes or KiB, MiB and GiB suffixes with a minimum nonzero size of 1 MiB. Both default to zero to inherit the runtime settings. These controls are cooperative. They do not impose an OS quota. The Go library leaves process-wide settings alone.

## Reading and consistency limits

The graph and profile use one scanner selection. Worker observers [share eligible reads](SHARED_READS.md). Deferred observers can reopen files, especially for larger inputs, streaming readers and exhausted cache budgets. A directory can change between reads. A requested directory digest takes another walk and carries partial source binding with `live_directory_not_atomic`. Use immutable Git objects when consistency across sections matters.

A top-level directory named like a Windows drive, such as `C:`, is left out. Content and targets then record a `nonportable_path` omission and are partial.

For directories, `--summarize-trees=false` selects individual files under recognized environment and build-output trees. The default summarizes those trees and records `summarized_tree` omissions in content. In Go set `Map.DisableTreeSummary` to expand them. For Git, `--git-shared-read-bytes` controls deferred read reuse from 0 (disabled) through 64 MiB. The default is 4 MiB. In Go use `Map.GitSharedReadBytes: -1` to disable sharing because zero selects the default.

The snapshot content observer retains up to 100,000 selected jobs and 32 MiB of path bytes. Exceeding either limit omits that population with `snapshot_inventory_limit` rather than reporting a scheduling-dependent subset. `content.overflow` is true when the inventory exceeds either cap or the scan reaches the tree size limit. Tree limits and summarized directories can reduce coverage earlier. For a streaming inventory above these bounds use `dircue analyze content --json` separately.
