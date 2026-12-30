# Optional fact cache and local Git history

## Cache

By default, scans perform no cache writes. Forest scans ignore the cache environment variable and reject a nonempty `--cache` flag. Use `snapshot --cache DIR` for an explicit snapshot cache. Snapshot ignores the cache environment variable. Give `map` or `history` a dedicated directory with `--cache DIR` or `DIRCUE_CACHE_DIR`. An explicit flag takes precedence, including `--cache=` to opt out. Keep the cache separate from the selected source, its containing Git checkout and Git metadata. Neither directory may contain the other, including through existing symlink aliases. An invalid placement fails before any entry is written. `map --forest` does not support a cache.

```sh
dircue map --source git --cache "$HOME/.cache/dircue" /checkout
dircue cache stats --cache "$HOME/.cache/dircue"
dircue cache prune --cache "$HOME/.cache/dircue" --max-bytes 104857600
```

Each entry stores only the language detector result and its strategy. The SHA-256 key covers the classified prefix hash, basename, prefix rule version, detector and Enry source fingerprint including the embedded model, Go version, platform and regex engine. A source-audit test guards the fingerprint. Invalid UTF-8 filenames bypass caching. Changing attributes, worker counts or coverage settings never reuses an old final classification. Each scan applies its own limits and recomputes attributes, generated and vendor classification, roles, line metrics, parsers, project relationships and aggregation.

Entries contain their key and checksum. Confined atomic writes, a 1 MiB entry limit and canonical decoding protect against interrupted writes and accidental corruption. Cache I/O failures and foreign versions are misses. Treat the cache as private local data. Entries can reveal filenames, and checksums do not authenticate the writer.

A store stops admitting disk entries at approximately 1 GiB or 100,000 entries. Concurrent processes can race these cooperative limits. History also reuses up to 32,768 small results in memory, each at most 256 bytes before indexing overhead. Every scan reads the selected prefixes before cache lookup. This saves detector work on hits. It does not eliminate Git object reads or guarantee a warm speedup.

`cache stats` reports counts and bytes for regular files named `dircue-fact-<62 lowercase hex digits>.json` in two-digit hexadecimal shards. Inspection stops after 200,000 shard entries and reports `complete: false` on an incomplete inventory. `cache prune` refuses to proceed on incomplete inventories. Otherwise it deletes oldest entries by modification time, breaking ties by path, then reports the remaining usage. Use `--max-bytes 0` to clear all recognized entries. Stop concurrent writers first for an exact target.

## History

```sh
dircue history --tags 'v*' --composition --cache "$HOME/.cache/dircue" /checkout
dircue history --first-parent --revs v1..HEAD --every 2 --max-revisions 50 /repo.git
dircue history --tags 'release/*' --preset thorough --set inventory.files=500000 /checkout
```

Use a self-contained local Git checkout or bare repository. No network access, remote fetch or checkout is required. Linked worktrees, alternate object stores, SHA-256 object stores and symlinked refs are unsupported. Metadata checks cover HEAD, MERGE_HEAD and individual loose refs up to 4 KiB, config and shallow boundaries up to 1 MiB each, packed and loose refs up to 16 MiB each, and 200,000 loose reference entries up to 64 directories deep. The metadata check leaves loose objects for on-demand reads.

- `--tags GLOB` selects local tag names in lexical order, including annotated and packed tags. A star matches within one path segment. Use `release/*` for tags such as `release/v1`.
- `--first-parent` samples from HEAD or the end of `--revs A..B` backwards, starting with B and excluding A. It emits the selected commits oldest first. A must equal B or appear on its first-parent chain. Reversed or divergent ranges are rejected before emitting any rows, even when the output limit is smaller than the range. `--every N` accepts 1 through 1,000.
- `--max-revisions` defaults to 100 and accepts 1 through 1,000. Larger selections are partial. Selection visits up to 200,000 references or walks up to 100,000 first-parent steps.
- `--preset`, repeatable `--set`, `--cpu-limit` and `--memory-limit` use the [map settings](MAP.md) registry. The ordinary JSONL output contains a `history_revision` record with a full CLI map, including effective settings, for each emitted revision. `--composition` substitutes compact `history_composition` rows with line totals, language counts, observed component counts by ecosystem, and separate metric and map coverage.

Inspect the final `history_coverage` record for revision selection and emission. It includes the number emitted and reports `partial` with `revision_limit`, `history_limit` or `history_unavailable` for truncation, inaccessible revisions or missing ancestry. An explicit range yields zero rows with partial coverage when its endpoints or first-parent relationship cannot be verified because of a shallow boundary, unavailable ancestry or the walk limit. Revision suffixes such as `~2` and `^` respect shallow boundaries even when earlier objects remain in local storage. With no explicit range the accessible part of a shallow history is still emitted. A complete selection can still contain partial maps or metrics. Each revision is scanned independently. Pack-order scheduling and diff-only scans remain future work.
