# Bounded worker read sharing

The scanner's worker phase plans the largest active classification prefix and eligible full-file need. For metrics or structure, a file no larger than 1 MiB can be read once and the same bytes used by classification and the active worker consumers. Larger files retain the existing bounded classification-prefix followed by an eligible full read. Existing per-consumer byte limits and detector-visible prefixes remain in force. Read-ahead is per active worker and occurs only when metrics or structure is explicitly enabled; it can read more bytes for files ultimately excluded by classification, so its bounded memory and I/O tradeoff is intentional.

The opt-in `--stats-json` counters `deterministic_costs.worker_source_reads` and `worker_source_bytes` count source read calls and returned bytes in the worker phase, including classification lookahead for directory reads. They exclude deferred declaration, format, availability, registry, focused-analysis, resolution, and digest reads. Git storage cache, object inflation, and pack delta work require the separate Git read metrics. These are instrumentation, not a count of all physical disk I/O or a proof of one read per file for the complete map pipeline.

## Deferred Git reads

A Git map can reuse complete immutable files across the worker and later consumers, including format, declaration and registry readers. Scoped Git inventories can reuse manifest reads. Admission follows stored tree order with at most 4,096 slots and 1 MiB per file. The additional retained payload budget is 4 MiB by default and 1 MiB with `low-memory`. Set `--set git.shared_read_bytes=0` to disable this sharing or choose a ceiling up to 64 MiB. The Go library uses `GitSharedReadBytes: -1` to disable it because zero selects defaults.

Each consumer gets a private slice within its original byte limit. A short read, an error or a size mismatch cannot populate a slot. Collectors still apply their own admission rules and budgets. The worker counters exclude deferred reads, including hits on these slots.

## Verification

Run the synthetic benchmarks with Go on a local filesystem.

```sh
go test ./internal/scanner -run '^$' -bench 'GitDeferredReads|WorkerFanoutMetrics' -benchmem
go test ./dircuemap -run '^$' -bench '^BenchmarkScope$' -benchmem
```

The 100-file worker fixture checks report parity across worker counts and one worker read per eligible file. The Git fixture compares an identical 256-file inventory with sharing enabled and disabled. These fixtures do not establish a whole-pipeline speed target against scc or Linguist. Pack-order scheduling, streaming larger blobs and corpus-wide memory measurements remain open.

## Snapshot sharing across observers

For Git, snapshots use the same budget and opt-out described above. For live directories, the v2 snapshot shares selected file reads with deferred observers that use the same bounded reader, including declarations, format checks and content inspection. It admits files in directory walk order, up to 64 KiB each, and stops after 4,096 readers or 16 MiB of accounted bytes, including a charge per reader and path. This is an internal reuse budget. The limits do not cap the Go heap or modify observer selection. A larger request can extend a prefix after checking the selected size, requested extent and previously observed bytes. A failed read stays failed for that reader. Consumers get isolated byte slices.

Outside that budget, observers can reopen selected files. Streaming reads and optional digest walks are separate. These optimizations do not freeze a live directory or guarantee a single physical read per file.
