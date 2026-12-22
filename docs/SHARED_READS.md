# Bounded worker read sharing

The scanner's worker phase plans the largest active classification prefix and eligible full-file need. For metrics or structure, a file no larger than 1 MiB can be read once and the same bytes used by classification and the active worker consumers. Larger files retain the existing bounded classification-prefix followed by an eligible full read. Existing per-consumer byte limits and detector-visible prefixes remain in force. Read-ahead is per active worker and occurs only when metrics or structure is explicitly enabled; it can read more bytes for files ultimately excluded by classification, so its bounded memory and I/O tradeoff is intentional.

The opt-in `RunCounters.WorkerSourceReads` and `WorkerSourceBytes` count source read calls and returned bytes in the worker phase, including classification lookahead for directory reads. They exclude deferred declaration, format, availability, registry, focused-analysis, resolution, and digest reads. Git storage cache, object inflation, and pack delta work require the separate Git read metrics. These are instrumentation, not a count of all physical disk I/O or a proof of one read per file for the complete map pipeline.

A 100-file synthetic fixture tests worker-count parity for language, metrics, and formats and one worker read per eligible file. Parser and source-mode parity suites remain required; no speed or memory target against scc or Linguist has been established by this change. Pack-order scheduling, streaming large blobs, preset redesign, and corpus-wide speed and RSS measurements remain future work. No mmap is used.

## Snapshot sharing across observers

The v2 snapshot also shares selected file reads with deferred observers that use the same bounded reader, including declarations, format checks and content inspection. It admits files of at most 64 KiB and stops after 4,096 readers or 16 MiB of accounted bytes, including a charge per reader and path. This is an internal reuse budget. The limits do not cap the Go heap or modify observer selection. A larger request can extend a prefix after checking size and the previously observed bytes. A failed read stays failed for that reader. Consumers get isolated byte slices.

Outside that budget, observers can reopen selected files. Streaming reads and optional digest walks are separate. These optimizations do not freeze a live directory or guarantee a single physical read per file.
