# Maintained upstream patches: release audit and handoff

Release selection dates from 2026-12-22. The probes and patch sizes were checked again on 2026-12-29. This is a local, read-only assessment; no issue, PR, comment, upload, or source submission was made. Retain all three snapshots for now. The [upstream audit probes](../tests/upstream/README.md) pin released packages in separate test-only modules and leave production dependencies unchanged.

## go-git

The maintained snapshot is based on v5.19.2. The newest v5 release checked was [v5.19.5](https://github.com/go-git/go-git/releases/tag/v5.19.5), commit `903c4d4114f4bb8cc3a8c6c743ff5260b79efc09`. Its release notes identify the v5 rewind backport [#2703](https://github.com/go-git/go-git/pull/2703); the related main-branch fix [#2379](https://github.com/go-git/go-git/pull/2379) was merged. The release also includes a REF-delta change and an `x/net` update that must be reviewed when refreshing the snapshot; this audit does not assess their applicability to dircue's offline transport-free build.

The isolated probe confirms backward/forward copies and failed reopen behavior in v5.19.5. It also independently reproduces three remaining retirement blockers: a truncated delta insertion and a short base can yield partial bytes with a nil error, and successful loose-object size lookup leaves its underlying file open. The maintained reader rejects the first two and closes that file. The upstream release contains the linked-worktree `commondir` close fix, but that does not establish equivalence for malformed loose or packed readers and cache-eviction cleanup. Those retained tests must be run against a candidate refresh. The maintained fork also has reader metrics and transport removal that are not upstream-equivalent and have distinct project requirements.

On this Apple M1 Max, an illustrative in-memory 1 MiB base with 16 large backward/forward seeks measured about 315 µs/op upstream and 24 µs/op maintained, using `BenchmarkReleasedLongRewinds` and `BenchmarkMaintainedLongRewinds`. This is a synthetic reader microbenchmark, not packed-repository throughput or an RSS measurement. Recheck the corpus and real packfiles before adopting a change. The currently recorded patch has 2,095 lines and 63,259 bytes including tests and instrumentation; it is not a count of production-only changes.

Suggested upstream handoff, subject to maintainer authorization: send independently reviewable minimal reports for (1) short copy and truncated insertion handling, using the two retirement-gate tests, and (2) loose-file ownership on success and error, using `loose_test.go` and the existing maintained file-lifecycle regressions. Link the existing merged rewind work rather than offering it again. Reader metrics and transport exclusion remain separate local decisions. Preserve error precedence and close ownership in any proposed fix.

## JSON Schema

The latest v5 release checked remains v5.3.1; the released major version checked was [v6.0.3](https://github.com/santhosh-tekuri/jsonschema/releases/tag/v6.0.3), commit `b0fc661f4939578bc429f408c18202573dbafcc4`. Its `draft.go` still compiles bundled draft schemas in `init`, so the lazy-initialization criterion is not met. On one Apple M1 Max init-trace run, the v6 package initialization reported 2.3 ms and approximately 1.70 MB of allocations, compared with 0.045 ms and approximately 10 KB for the maintained package. These are single package-init observations, not comparable full-CLI latency or an acceptance-semantics comparison. The v6 migration changes APIs and has not passed the complete versioned-schema, invalid-input, historical-report, denied-reference, concurrency, and CLI parity gates. The 88-line, 2,409-byte maintained patch and provenance remain in place.

## Enry

The latest release checked remains [v2.9.6](https://github.com/go-enry/go-enry/releases/tag/v2.9.6), commit `71719e4bdde528496011d030354a97b7f3ed4ff6`; its release notes identify Linguist 9.5.0 data, while the maintained snapshot targets Linguist 9.7.0. The small independent probe shows four differences in first modeline, Vimball, `exec` with flags, and generic extension handling. It is a counterexample set, not a corpus-wide parity measurement. The retained patch is 2,030 lines and 72,432 bytes including tests and generated changes.

Suggested handoff after authorization: first discuss a Linguist 9.7 refresh; then separate data generation, pure-Go tokenizer, centroid classifier, and individually justified heuristic/modeline changes. Pair each with its pinned Ruby reference and ordered-token or classifier differential tests, rather than treating the whole patch as one upstream change. The existing provenance hashes and conformance receipts remain the source of truth.

## Remaining retirement gates

- Refresh into a disposable checkout against a specific later release; port and run all maintained lifecycle and malformed-input regressions, including early close and failed reopen.
- Run the independent full-file Git-byte comparisons, Java/C#/Visual Basic regressions, Linguist conformance, report-boundary tests and race tests. Measure language-only and map time and peak memory on packed delta chains and large fixtures.
- For a schema candidate, inspect actual released initialization, verify all versioned schemas and historical reports against the unmodified upstream, test denied external references and concurrent first use, and run source-bound CLI and startup comparisons.
- Review the release's remaining functional and dependency changes, regenerate snapshot provenance and notices only after verification, and record any intended semantics change separately. Passing these small probes alone is insufficient to retire a snapshot.
