# Official CycloneDX JSON Schemas (Offline Test Fixtures)

This directory contains official Apache-2.0 CycloneDX JSON Schema files used offline by [`../test_pipeline.py`](../test_pipeline.py) and [`../../sbom-harmonizer/test_harmonizer.py`](../../sbom-harmonizer/test_harmonizer.py) to validate generated and pinned CycloneDX 1.5, 1.6, and 1.7 SBOM outputs (including external `$ref` targets `spdx.schema.json`, `jsf-0.82.schema.json`, and `cryptography-defs.schema.json`).

- Upstream source: [CycloneDX/specification](https://github.com/CycloneDX/specification) (`schema/`).
- License: Apache License 2.0 (see upstream `LICENSE`).
- Runtime scripts (`orchestrate.py`, `sbom_slices.py`, `harmonize.py`) remain 100% Python standard-library-only and do not import third-party schema packages at runtime.
