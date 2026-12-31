# Reference Incremental SBOM Harmonizer

This directory contains the runnable, offline CI-validated reference harmonizer accompanying [docs/guides/INCREMENTAL_SBOM_HARMONIZATION.md](../../guides/INCREMENTAL_SBOM_HARMONIZATION.md).

## Contents

- `harmonize.py` — zero-dependency Python reference harmonizer implementing:
  - offline baseline intake from a saved pipeline bundle, a single aggregated SBOM, or per-manifest SBOMs, with a required claim about the snapshot or tree each came from,
  - offline `base → head` comparison via `dircue compare` enforcing the A→B→C baseline-tree pairing rule,
  - optional content-addressed unit cache (`--cache-dir`, `FingerprintCache`) keyed strictly on `dircue`'s complete local unit fingerprint for cross-branch and revert reuse,
  - one decision per unit or standalone file and configuration: carry it forward whole, reuse a verified fingerprint cache hit, regenerate it whole, retire it, or disclose it as unresolved. An existing graph is never patched with part of a new one,
  - an audit of every reused and regenerated report with `dircue reconcile`, stable `bom-ref` values, honest CycloneDX `compositions`, and a final offline audit of the combined file.
- `test_harmonizer.py` — offline unit test suite checking these decisions against the real `dircue` v2.0.0 CLI, including that an incremental update writes the same bytes as a full run. No real generator runs in these tests.

It shares `sbom_slices.py` with [`../sbom-pipeline/`](../sbom-pipeline/), so keep the two directories side by side.

## Updating a saved SBOM

```sh
python3 docs/examples/sbom-harmonizer/harmonize.py --base ../sbom-main --out ../sbom-pr --tool syft /path/to/checkout
```

`--base` is the output directory of an earlier `orchestrate.py` or `harmonize.py` run. Pass the same tools, permissions, and exclusions as that run. Add `--baseline-expired` when floating versions may have moved since then.

## Running the tests offline

```sh
DIRCUE_CANDIDATE=/path/to/dircue python3 -m unittest discover -s docs/examples/sbom-harmonizer -p 'test_*.py' -v
```

Omit `DIRCUE_CANDIDATE` to build `dircue` automatically from the current Go checkout. Requires Python 3.10+ and Git (no third-party Python packages and no network access).
