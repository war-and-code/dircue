# Go API

The staged v2 module supports exactly three library packages. Import them with the `github.com/war-and-code/dircue/v2/` prefix.

| Package | Use |
| --- | --- |
| `dircuemap` | Build maps, scope a selection, capture and compare snapshots, reconcile package reports |
| `pkg/mapdoc` | Inspect, validate, normalize and encode graph documents |
| `schema` | List and export bundled schemas and validate decoded JSON documents offline |

Within v2, documented functions, types and fields remain source compatible. Use keyed struct literals so that new fields can be added. Some exported names alias internal types. Use the public names and access nested fields through the returned values. Internal import paths and type names from reflection are implementation details. The module root and `cmd/dirq` build executables. See the [compatibility policy](COMPATIBILITY.md).

## Capture and reuse evidence

- `Scope` selects local evidence for a subtree, solution or revision pair. Check the selection and coverage before using it to narrow work.
- `Snapshot` combines the graph and profile. Set `SnapshotOptions.Targets` to `&dircuemap.TargetLimits{}` to request default target budgets. For caller assertions, pass the result of `ParseGenerationContexts` as `Contexts`.
- Keep the original serialized bytes. `ReadSnapshot` checks saved input and `CompareSnapshots(base, head)` computes changes offline. The [comparison guide](SNAPSHOT_COMPARE.md) explains partial and unavailable results.
- For [offline reconciliation](RECONCILE.md), pass the saved bytes, a slice of `ReportAttachment` values and `ReconcileOptions` to `Reconcile`. Use `ParseReportBindings` for a caller-supplied JSON array. Call `limits.Validate()` on a `dircuemap.ReconcileLimits` value to check budgets before processing. Zero selects defaults. Re-encoding can change SHA-256 bindings even when the JSON means the same thing.
- `schema.Names()` and `schema.Export(name)` expose the bundled definitions. Pass JSON decoded into `any` to `ValidateProfile`, `ValidateSnapshot`, `ValidateSnapshotComparison`, `ValidateReportBindings` and `ValidateReconciliation` in `schema`. Use the strict readers on the original bytes for cross-field checks and duplicate-key rejection before decoding can discard information.

Run the [examples](../dircuemap/example_test.go) with `go test ./dircuemap -run '^Example' -v`. The [external consumer test](../internal/buildcontract/testdata/consumer_test.go) exercises all three packages from another module after deleting the scanned source.

## Build a map

See the [v2 snapshot guide](SNAPSHOT.md) to request a graph and profile together. For saved JSON, use [ReadSnapshot and CompareSnapshots](SNAPSHOT_COMPARE.md#go-and-limits). To build just the map, call `Build` directly.

```go
options := dircuemap.DefaultOptions()
options.Source = "directory"
doc, err := dircuemap.Build(ctx, path, options)
```

Import `github.com/war-and-code/dircue/v2/dircuemap`. `Build` returns a normalized, validated `pkg/mapdoc.Document` and an error. Use `mapdoc.Marshal` to encode the map as JSON. CLI maps also record invocation-specific `effective_settings`, which direct library calls omit. The zero `Options` value uses the balanced CLI defaults. Start with `DefaultOptions` before changing settings. Partially specified options retain balanced defaults. Set `DisableTreeSummary` to `true` to walk installed trees in full. Zero `DigestBytes` selects the 16 GiB limit even with an explicit digest scope. Use `DigestBytes: -1` to remove the byte limit, equivalent to `--set source.digest_bytes=0` on the CLI. `ResolutionUnits` opts into dependency resolution unit observations. Context cancellation stops the scan. Adding provider attachments during `Build` and constructing forest documents are CLI-only. Warnings and CLI run statistics are not returned by this API. The library does not change process-wide CPU or memory limits.

For `Build`, set `options.Source = "git"` to select committed files from a bare store, a repository subdirectory or a trusted checkout with external metadata. Starting in 1.12, automatic selection rejects external metadata. See [Git source layouts](GIT_SOURCE_LAYOUTS.md) for coverage reasons and the stricter boundary of `Scope`.

Source and error policies correspond to `--source` and `--on-error`; resource bounds correspond to the settings shown by `dircue map settings --json`. `DigestScope` accepts `git`, `raw`, or `off`, and `DigestFormat` accepts `sha1` or `sha256`. Set `Revision` or `Tree` to select committed Git content; they are incompatible with a directory source. The opt-in inventory has independent traversal and retention budgets. Set `ResolutionWork`, `ResolutionMaxFiles`, `ResolutionMaxBytes` and `ResolutionLockfileBytes` to tune them. Zero selects the default. See [resource limits](RESOLUTION.md#resource-limits) for ranges, CLI equivalents and the scope of each allowance. Check the inventory and each unit for partial coverage even when the call succeeds.

## Dependency evidence

Use `doc.ResolutionUnits` to inspect [unit ownership and local input fingerprints](RESOLUTION.md). Check `InventoryComplete`, `Unassigned`, unit coverage and the rule versions before comparing digests. For a supported adapter, `mapdoc.UnmarshalStrict` checks the manifest identity, member roles and complete fingerprints against the recorded inputs. The reader rejects duplicate object keys, noncanonical record field names and malformed Unicode. Caller-defined keys in `properties` keep their spelling.

Set `options.NamespacePatterns = []string{"maven:org.example", "maven:org.example.*"}` to enable resolution units and [namespace matching across ecosystems](NAMESPACES.md). A nil or empty slice selects no rules. Supply one pattern per element. Empty entries and comma-separated expressions return an error. The caller’s slice stays unchanged. Because `Options` contains a slice, it cannot be compared with `==` or used as a Go map key.

A saved map can carry the evidence needed to [compare Maven declarations with attached reports](DEPENDENCY_RECONCILIATION.md). `mapdoc.UnmarshalStrict` checks existing comparisons against retained declarations, package nodes, ownership edges and source assertions. To derive an omitted comparison section from those inputs, call `mapdoc.WithDependencyReconciliation(doc)`. It returns a normalized copy, leaves the input untouched and opens no files. A map without Maven units or supported attached evidence has no comparison section. Consistency checks cannot authenticate a caller's assertion about a report.
