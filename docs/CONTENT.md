# Streaming content inventory

Run `dircue analyze content --source directory --json .` for a metadata inventory. An explicit Git revision or tree uses the selected objects. The default follows the usual auto source policy. Export its standalone schema with `dircue capabilities --schema content --json`.

`total` counts selected regular-file paths and logical bytes. Hard links count once per path. Symlinks, special files and Git metadata directories are outside this population. Divide each population's integer file or byte numerator by the corresponding total for an exact share. A zero denominator has no share. The categories partition the observed population. Extensions are lowercased, with `(none)` for extensionless files. Above 1,024 distinct extensions or 64 bytes per extension, remaining detail is aggregated under `(other)` and qualified. Top-level directories rank by descending logical bytes then path. Use `--top` from 1 to 100. Files directly under the root contribute to totals only. A dominant category or extension ranks by bytes, then files, then lexical order. Distribution thresholds are strictly greater than 1, 10 and 100 MiB.

Filename conventions identify manifest candidates and their primary or auxiliary layout roles. A programming extension under a candidate directory contributes to project source. Other programming extensions count as unattached source. The source and manifest role tables are subsets of categories. These hints cannot establish buildability, workspace ownership or file validity. Use the assessment and dependency inventory for stronger evidence.

Reaching `--tree-size` sets `overflow` and continues counting. This explicit command leaves ordinary 1.x traversal defaults unchanged. Directory enumeration uses batches of 128 entries, bounded depth and a preliminary names pass where needed to find manifests. Git uses the repository reader's tree frames and object cache. Neither mode builds an inventory row per file. Directory changes during enumeration can affect counts. Prefer a Git tree for repeatability.

## Optional reads

- `--shapes` selects XML, JSONL and NDJSON paths. Each prefix is at most 1 MiB, with an 8 MiB total. `--suppress-names` hides field names. See [observed structure](OBSERVED_SHAPES.md).
- `--artifacts` selects conventional binary, Java archive, ZIP, executable and extensionless paths. The limits are 16 MiB per file and 64 MiB total. See [artifact metadata](ARTIFACT_METADATA.md).
- Each reader selects up to 32 paths in lexical order with a 2,048-byte path bound. `--max-file-bytes` can omit large files from inspection while retaining metadata counts. Omitted and incomplete observations qualify the report. Selected prefixes are deterministic samples. They cannot establish absence from the rest of the file or tree.

Use [ecosystem budgets](ECOSYSTEM_BUDGETS.md) for the separate manifest, registry and lockfile readers.
