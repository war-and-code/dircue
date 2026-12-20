# Go map API

Go programs can build a map without invoking a subprocess:

```go
options := dircuemap.DefaultOptions()
options.Source = "directory"
doc, err := dircuemap.Build(ctx, path, options)
```

Import `github.com/war-and-code/dircue/dircuemap`. `Build` returns a normalized, validated `pkg/mapdoc.Document` and an error. Use `mapdoc.Marshal` for the same JSON encoding as `dircue map --json`. The zero `Options` value uses the balanced CLI defaults. Start with `DefaultOptions` before changing settings. Partially specified options retain balanced defaults. Set `DisableTreeSummary` to `true` to walk installed trees in full. Zero `DigestBytes` selects the 16 GiB limit even with an explicit digest scope. Use `DigestBytes: -1` to remove the byte limit, equivalent to `--set source.digest_bytes=0` on the CLI. `ResolutionUnits` opts into dependency resolution unit observations. Context cancellation stops the scan. Provider attachments and forest documents are CLI-only; warnings and CLI run statistics are not returned by this API. The library does not change process-wide CPU or memory limits.

Source and error policies correspond to `--source` and `--on-error`; resource bounds correspond to the settings shown by `dircue map settings --json`. `DigestScope` accepts `git`, `raw`, or `off`, and `DigestFormat` accepts `sha1` or `sha256`. Set `Revision` or `Tree` to select committed Git content; they are incompatible with a directory source. `ResolutionWork` limits dependency input traversal when `ResolutionUnits` is enabled. Zero uses the default of 100,000 steps. Explicit values range from 1 to 1,000,000. Exceeding the limit marks the inventory incomplete. Partial coverage is represented in the returned document, not as an error.
