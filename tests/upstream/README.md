# Released-upstream audit probes

These standalone Go modules compare the maintained local implementations with pinned, unmodified released upstream packages. They do not modify upstream source or submit data. They may download those modules on the first run; subsequent runs can use a populated Go module cache. The root module and production dependencies are unchanged. The combined reader probe resolves go-billy v5.9.2 for both implementations, so it does not by itself verify the root module’s v5.9.0 dependency graph.

```sh
cd tests/upstream/go_git
go test -race -v ./...
go test -run '^$' -bench 'Benchmark(Released|Maintained)' -benchmem
# This stricter gate currently fails for documented upstream differences:
DIRCUE_UPSTREAM_RETIREMENT_GATE=1 go test -v ./...
```

Default audit tests assert the maintained reader's expected behavior, check the released rewind fix, and log currently observed upstream discrepancies without treating them as project test failures. The explicit retirement gate fails until the pinned release has all probed behaviors. Bump its module version deliberately to assess a newer release; do not interpret a passing probe as complete compatibility.

```sh
cd tests/upstream/jsonschema
./measure.sh
```

The schema probe builds three tiny binaries and prints Go's initialization trace for a blank program, the maintained runtime, and unmodified jsonschema/v6. It is a package-initialization microprobe, not an end-to-end CLI benchmark. Runs are host- and cache-sensitive; use repeated paired measurements for performance conclusions.
