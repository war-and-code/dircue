# Reference CycloneDX SBOM Pipeline Example

This directory contains the runnable, offline CI-validated reference implementation accompanying [docs/guides/CYCLONEDX_SBOM_PIPELINE.md](../../guides/CYCLONEDX_SBOM_PIPELINE.md).

## Contents

- `descriptors/tier1-syft.json` — `unit-route-descriptor` v1.0.0 routing static/lockfile-backed units to `syft` (`--base-path {source}`).
- `descriptors/tier2-build-aware.json` — `unit-route-descriptor` v1.0.0 routing Maven to `osv-scanner` (non-executing transitive POM resolver, no Java/Maven required) and `cyclonedx-maven-plugin`, Go to `cyclonedx-gomod`, and polyglot build-aware units to `cdxgen`.
- `descriptors/all-tiers.json` — combined descriptor bundle showing overlapping inert routes preserved by `dircue map route --descriptor`.
- `descriptors/cyclonedx-init.gradle` — pinned Gradle init script for `cyclonedx-gradle-plugin` 3.6.1 without editing repository build files.
- `fixtures/polyglot-demo/` — small committed Go + npm + Maven repository used as the shared worked example across both strategy guides and for real tool captures.
- `pinned-outputs/` — real, verified SBOM outputs captured from `cyclonedx-gomod` v1.12.0 (CycloneDX 1.5), `syft` v1.58.0 (CycloneDX 1.6), and `osv-scanner` v2.8.1 (CycloneDX 1.7), plus a non-duplicated hash-pinned reference to `tests/syft-oracle/fixtures/multi.syft.json` (Syft JSON `16.1.10`) in `provenance.json`.
- `orchestrate.py` — zero-dependency Python reference orchestrator covering Stage 1 (`dircue snapshot`), Stage 2 (`dircue map route --descriptor` + tool choice and execution + per-candidate accounting), optional fingerprint cache population (`--cache-dir`), Stage 4 (deterministic CycloneDX assembly + honest `compositions` + offline `dircue reconcile`), and handoff bundle export for [`../sbom-harmonizer/`](../sbom-harmonizer/).
- `sbom_slices.py` — report validation, content-addressed `FingerprintCache` (`unit_cache_key`), per-report `dircue reconcile` audit, coverage claims, and assembly shared with the harmonizer. Each generator report is kept whole; reports are never merged by package identity.
- `example_fixtures.py` — synthetic repositories and report shapes shared by both test suites.
- `test_pipeline.py` — offline unit test suite validating every descriptor, coverage distinction, failure fallback, pinned output, and handoff scenario against the real `dircue` v2.0.0 CLI. No real generator runs in these tests.

## Generating an SBOM

```sh
python3 docs/examples/sbom-pipeline/orchestrate.py --out ../sbom --tool syft /path/to/checkout
```

By default only static inspection with `syft` is allowed. Name each additional tool and SDK the runner has with `--tool` and `--sdk`, and add `--allow-build-execution` only on an isolated runner, because those tools can run project code. Generator logs go to standard error. `--require-complete` exits 3 unless the whole document is `complete`. The output directory holds one SBOM per unit or standalone file in `subjects/`, the combined `merged.cdx.json`, the untouched generator reports in `reports/`, and `bundle.json` with the accounting.

## Running the tests offline

```sh
DIRCUE_CANDIDATE=/path/to/dircue python3 -m unittest discover -s docs/examples/sbom-pipeline -p 'test_*.py' -v
```

Omit `DIRCUE_CANDIDATE` to build `dircue` automatically from the current Go checkout. Requires Python 3.10+ and Git (no third-party Python packages and no network access).
