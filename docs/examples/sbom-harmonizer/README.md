# Reference Incremental SBOM Harmonizer

This directory contains the runnable, offline CI-validated reference harmonizer accompanying [docs/guides/INCREMENTAL_SBOM_HARMONIZATION.md](../../guides/INCREMENTAL_SBOM_HARMONIZATION.md).

## Contents

- `harmonize.py` — zero-runtime-dependency Python reference harmonizer implementing:
  - offline baseline intake from a saved pipeline bundle (verifying every subject and untouched `reports/<sha256>.json` original, recovering a single `required_configurations` ledger with `"policy": "explicit"|"declared"` without conflating incidental fallback slices, shedding foreign application subgraphs from shared baselines even when only one root mapping is supplied, and enforcing the same official CycloneDX schema, typed reference, case-normalized PURL-ecosystem, and root-identity admission gate as fresh intake),
  - offline `base -> head` comparison via `dircue compare` enforcing the `A -> B -> C` baseline-tree pairing rule,
  - shared ordered planner-then-cache resolution (`orchestrate.run_unit`) with `--cache-dir` / `--cache-read-only` (`FingerprintCache`) storing paired slices and raw originals under `dircue-cache-meta-v3`, validating `producer` labels as confidence-reducing only, distinguishing static content-keyed scans from verified-lockfile resolved scans with adapter-bound `expected_resolved` and required `exit_code`, and keying on `dircue`'s complete local unit fingerprint, ordered composite tool digest (`dircue-tool-digest-v4`), normalized argv, full unit/member contexts, active `exclude_paths_sha256`, source tree OID for Go, complete nested target digests for directory scans, `materialization_mode`, and `freshness_bucket`,
  - one decision per unit or standalone file and configuration: evaluate reusable authoritative qualified baselines first (preserving native dependencies on lighter PR runners with zero generator calls), carry forward whole (preserving immutable original `generation_record` and raw reports), reuse a verified fingerprint cache hit, regenerate whole, retire when proven absent (including when all `<RuntimeIdentifiers>` or `<TargetFrameworks>` are removed, while pairing simultaneous two-axis additions across active axes and enforcing exact three-dimensional tuples), or disclose as unresolved (persisting missing configurations and explicit pair policies so reloads never fabricate cross-pairs and subsequent updates retry missing configs). An existing graph is never patched with part of a new one,
  - batched per-slice and authoritative final `dircue reconcile` verification, injective stable `bom-ref` remapping, honest CycloneDX `compositions`, and `read_bundle()` self-verification before returning success.
- `test_harmonizer.py` — offline unit test suite checking these decisions against the real `dircue` v2.0.0 CLI, an independent graph-edge oracle, and the vendored official CycloneDX 1.5/1.6/1.7 schemas. No real generator runs in these tests.

It shares `sbom_slices.py` and `schemas/` with [`../sbom-pipeline/`](../sbom-pipeline/), so keep the two directories side by side.

## Updating a saved SBOM

```sh
python3 docs/examples/sbom-harmonizer/harmonize.py \
  --base /tmp/sbom-main --out /tmp/sbom-pr \
  --cache-dir /tmp/sbom-cache --cache-read-only \
  --tool syft /path/to/checkout
```

`--base` is the output directory of an earlier `orchestrate.py` or `harmonize.py` run. Repeat the same `--spec-version`, `--namespace`, `--selection-sha256`, `--context-file`, and `--exclude` flags as that run. `--out` must be an empty directory outside the checkout, `--base`, and `--cache-dir`. Add `--baseline-expired` (or rotate `--freshness-bucket`) when floating versions may have moved.

## Running the tests offline

```sh
DIRCUE_CANDIDATE=/path/to/dircue python3 -m unittest discover -s docs/examples/sbom-harmonizer -p 'test_*.py' -v
```

Omit `DIRCUE_CANDIDATE` to build `dircue` automatically from the current Go checkout. Requires Python 3.10+ and Git (no third-party Python packages and no network access).
