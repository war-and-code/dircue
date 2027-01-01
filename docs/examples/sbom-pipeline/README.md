# Reference CycloneDX SBOM Pipeline Example

This directory contains the runnable, offline CI-validated reference implementation accompanying [docs/guides/CYCLONEDX_SBOM_PIPELINE.md](../../guides/CYCLONEDX_SBOM_PIPELINE.md).

## Contents

- `descriptors/tier1-syft.json` — `unit-route-descriptor` v1.0.0 routing static/lockfile-backed units to offline `syft` (`--base-path {source}`).
- `descriptors/tier2-build-aware.json` — `unit-route-descriptor` v1.0.0 routing Maven to `osv-scanner` (Setup B default: native Maven Central, zero OSV.dev/deps.dev contact, no Java/Maven required) and `cyclonedx-maven-plugin` (`--offline`), Go to `cyclonedx-gomod`, and polyglot build-aware units to `cdxgen`.
- `descriptors/all-tiers.json` — combined descriptor bundle showing overlapping inert routes preserved by `dircue map route --descriptor`.
- `descriptors/cyclonedx-init.gradle` — pinned Gradle init script for `cyclonedx-gradle-plugin` 3.6.1 (Gradle 8.4+), configuring `includeConfigs`/`skipConfigs` on `cyclonedxDirectBom` and `jsonOutput` on the root `cyclonedxBom` task.
- `fixtures/polyglot-demo/` — small committed Go + npm + Maven repository used as the shared worked example across both strategy guides and for real tool captures.
- `schemas/` — vendored Apache-2.0 official CycloneDX `1.5`, `1.6`, and `1.7` JSON Schemas (including `spdx.schema.json`, `jsf-0.82.schema.json`, and `cryptography-defs.schema.json`) enforced automatically at runtime by `sbom_slices.py` and cross-validated in Linux CI against pinned `jsonschema` + `referencing`.
- `pinned-outputs/` — genuine, unedited SBOM outputs captured directly from `cyclonedx-gomod` v1.12.0 (CycloneDX 1.5), `syft` v1.58.0 (CycloneDX 1.6), and `osv-scanner` v2.8.1 Setup B (CycloneDX 1.7, empty `HOME`), plus a non-duplicated hash-pinned reference to `tests/syft-oracle/fixtures/multi.syft.json` (Syft JSON `16.1.10`) in `provenance.json`.
- `orchestrate.py` — zero-runtime-dependency Python reference orchestrator covering Stage 1 (`dircue snapshot`), Stage 2 (`dircue map route --descriptor`, bounded streaming raw Git blob export `raw-git-tree-blobs-v1` with immediate partial-file cleanup and distinct bounded errors `export_limit_exceeded`/`export_git_failed`/`export_io_failed`, per-attempt isolated `cwd`/`HOME`, unified CLI/library canonical outbound setup & mirror validation enforced at both planning and dispatch, credential/query-bearing proxy refusal including `ALL_PROXY`/`all_proxy`, Go-tool-scoped env controls, locked `--config`, three orthogonal permissions with incomplete registry/namespace refusal, ordered composite tool digests `dircue-tool-digest-v4`, dot-preserving segment-aware `--exclude` across members/inputs/source subtrees/co-located projects/capped unassigned entries/exported trees with effective exclusions bound into reuse keys and unmatched selectors accounted explicitly, shared three-dimensional head configuration planning, and per-candidate accounting), Stage 3 (`--cache-dir` / `--cache-read-only` fingerprint cache storing paired slices and raw originals under `dircue-cache-meta-v3`, separating static content-keyed scans from verified-lockfile resolved scans with adapter-bound `expected_resolved` and required `exit_code`), Stage 4 (isolated CycloneDX assembly + authoritative `dircue reconcile`), and self-verified portable `bundle.json` export with `required_configurations` for [`../sbom-harmonizer/`](../sbom-harmonizer/).
- `sbom_slices.py` — automatic runtime official CycloneDX 1.5/1.6/1.7 JSON Schema validation (including version-specific hash algorithms and strict RFC 3339 timestamps), separate typed graph/vulnerability reference checks, unified case-normalized PURL-ecosystem/root-identity (distinguishing explicitly unresolved Maven coordinates from genuinely omitted inherited ones) and single-pass archive-only observed-path admission (propagating uncertainty from any escaping occurrence), document-wide `bom-ref` uniqueness, graph-node-only closure checks, mountpoint-invariant flat UUID canonicalization (stripping local `file:` PURL qualifiers), injective `bom-ref` remapping, publishable property allowlisting plus multi-scheme URL/acronym-camelCase/full-`Authorization:`/JSON-secret/embedded-PURL/decoded-PURL-qualifier and recursive pedigree signature sanitization, strict prerelease/peer/optional npm lockfile verification separating positive contradictions from absent proof, strict confidence-reducing-only paired-original `FingerprintCache`, authoritative batched `dircue reconcile` auditing, and isolated assembly shared with the harmonizer.
- `example_fixtures.py` — synthetic repositories, independent graph-edge oracle, and official Draft-7 CycloneDX schema cross-checker (delegating the stdlib path to `sbom_slices.validate_official_cyclonedx` and cross-checking with `jsonschema` + `referencing` when installed) shared by both test suites.
- `test_pipeline.py` — offline unit test suite validating every descriptor, privacy/permission boundary, manifest condition, reconciliation gate, schema check, pinned capture, and CLI flow against the real `dircue` v2.0.0 CLI. No real generator runs in these tests.

## Generating an SBOM

```sh
python3 docs/examples/sbom-pipeline/orchestrate.py --out /tmp/sbom --tool syft /path/to/checkout
```

By default only strictly offline static inspection with `syft` is allowed (`SYFT_GOLANG_USE_PACKAGES_LIB=false`, `SYFT_CHECK_FOR_APP_UPDATE=false`, empty `cwd` and empty `HOME`). Name additional tools/SDKs with `--tool` and `--sdk`. Pass `--allow-network-resolvers --osv-setup B|C|D` to authorize `osv-scanner` (`--allow-public-lookups` is also required for Setup D), `--private-feeds-accessible` when private registries are reachable (never enables public lookups), and `--allow-build-execution` only on an isolated runner. `--out` must be an empty directory outside the checkout and cache. `--require-complete` exits 3 unless the whole document is `complete`.

## Running the tests offline

```sh
DIRCUE_CANDIDATE=/path/to/dircue python3 -m unittest discover -s docs/examples/sbom-pipeline -p 'test_*.py' -v
```

Omit `DIRCUE_CANDIDATE` to build `dircue` automatically from the current Go checkout. Requires Python 3.10+ and Git (no third-party Python packages and no network access).
