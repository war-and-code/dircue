# Incremental SBOM Reuse and Multi-Generator Harmonization Guide (`dircue` v2.0.0)

This guide shows how to use `dircue` v2.0.0's saved snapshots, offline snapshot comparison (`dircue compare`), complete unit fingerprints, and offline reconciliation (`dircue reconcile`) to reuse high-fidelity SBOMs across commits and branches, regenerate only what actually changed, and keep pull-request findings consistent with default-branch scans.

**One ironclad rule governs the entire design:**

> **Never mix two generators, or two points in time, inside one resolution unit. Keep a unit whole, or replace it whole.**

`dircue` remains strictly read-only, offline, deterministic, and non-executing. All SBOM caching, reuse decisions, generator execution, and CycloneDX assembly live in caller tooling outside `dircue`.

For runner pre-provisioning, tiered generator selection, and initial baseline generation, see the companion guide [CYCLONEDX_SBOM_PIPELINE.md](CYCLONEDX_SBOM_PIPELINE.md).

---

## Quickstart: Worked Incremental Update

Continuing directly from the `polyglot-demo` baseline bundle created in [CYCLONEDX_SBOM_PIPELINE.md](CYCLONEDX_SBOM_PIPELINE.md#quickstart-worked-end-to-end-example):

```sh
# Scenario A: A pull request edits README.md only.
# harmonize.py compares ../sbom-base/snapshot.json against HEAD, sees all three units
# unchanged, invokes ZERO generators, and outputs byte-identical harmonized.cdx.json.
python3 docs/examples/sbom-harmonizer/harmonize.py \
  --base ../sbom-base \
  --cache-dir ../sbom-cache \
  --freshness-bucket 2026-W52 \
  --tool syft \
  --tool cyclonedx-gomod \
  --sdk go \
  --name orders-platform \
  --out ../sbom-pr \
  /tmp/polyglot-demo

# Scenario B: A pull request edits web/package.json + web/package-lock.json only.
# cmd/orders (Go) and services/api (Maven) carry forward whole from ../sbom-base.
# Only web/ is regenerated whole and re-audited against the head snapshot.
```

If a later branch or revert restores `web/` to its earlier inputs, `harmonize.py` checks `../sbom-cache` using `dircue`'s complete unit fingerprint and reuses the verified cached unit SBOM directly without invoking a generator.

---

## 1. Preventing Alert Flapping: Like-for-Like Lanes and Fingerprint Caching

A frequent operational problem occurs when a slower, build-backed generator runs on the default branch while pull requests run a lighter static scanner. Comparing a deep default-branch SBOM directly against a shallow PR SBOM causes findings to appear and vanish across runs, creating noise in downstream code-scanning platforms.

Do not try to solve this by stitching pieces from two different generators together inside the same project. Use three clean practices instead:

### 1. Separate authoritative and differential lanes

- **Authoritative lane (default branch):** Run one pinned generator per resolution unit and store one authoritative SBOM per unit (plus a combined bundle if needed). Only this lane updates default-branch alert state.
- **Pull-request lane:**
  - For every **unchanged** unit, reuse the authoritative SBOM from the baseline bundle or fingerprint cache.
  - For every **changed** unit, if the PR runner has the same pinned generator as the authoritative lane, regenerate that unit whole. If the PR runner only has a lighter fallback generator, run that **same fallback generator on both base and head** for the changed unit and report only the differential findings; generator bias appears on both sides and largely cancels out (while explicitly noting that a lighter generator can still miss deep transitive changes, and marking the unit's head SBOM `incomplete` rather than authoritative).
- **Platform categories and fingerprints:** When uploading SARIF results to a code-scanning platform, give the authoritative lane and the PR differential lane distinct SARIF categories and stable rule/package fingerprints. Whether a mismatched upload auto-closes an existing alert depends on the receiving platform's branch and category policy; isolating lanes by category prevents PR runs from interfering with default-branch alert lifecycles.

### 2. Use `dircue`'s complete unit fingerprint as a content-addressed cache key

`dircue`'s strongest primitive for incremental reuse is `map.resolution_units.units[].fingerprint`. Store each verified per-unit SBOM in a content-addressed cache keyed on:

```text
SHA-256(
  unit_id
  + fingerprint.digest
  + fingerprint.rule_set
  + adapter_version
  + tool + tool_digest (or pinned container image digest)
  + normalized_argv
  + scope + framework + runtime
  + context_sha256
  + freshness_bucket
)
```

Only allow a cache write or cache hit when **all** of the following hold:
- `unit.fingerprint.status == "complete"` and `unit.fingerprint.digest` is present.
- `unit.coverage.local_membership == "complete"` and `unit.coverage.local_inputs == "complete"`.
- `selection.ancestor_inputs_uninspected` is `false` and `git_subtree_ancestor_inputs_uninspected` is absent.
- No moving/floating version (such as a Maven `-SNAPSHOT` in `unit.external_references`) is present.
- The caller's `freshness_bucket` (TTL window) matches, because local files cannot prove that a floating range or remote registry metadata did not change upstream.

A fingerprint cache handles `A -> B -> C` history jumps, cross-branch PRs, and reverted commits without hunting for a single ancestor baseline commit, while `dircue compare` still explains *why* a unit missed cache and tracks loose standalone artifacts and unassigned manifests.

### 3. Keep inventory reuse independent from vulnerability-analysis freshness

Reusing an unchanged SBOM does **not** mean skipping vulnerability scanning. Even when every unit carries forward verbatim with zero generator invocations, feed the reused SBOM into fresh downstream vulnerability/advisory analysis so newly published CVEs are caught immediately.

---

## 2. Immutable Baseline Intake and the `A -> B -> C` Rule

Never assume a saved baseline SBOM came from the commit you think it did. Always preserve the raw baseline bytes and original bindings immutably, and audit every baseline against the exact saved snapshot that produced it:

```sh
dircue reconcile ../base-snapshot.json \
  --attach cyclonedx-json=../base-api.cdx.json \
  --attach cyclonedx-json=../base-web.cdx.json \
  --bindings ../base-bindings.json \
  --max-components 100000 --max-edges 250000 --max-visits 1000000 --max-rows 65536 \
  --json > ../baseline-audit.json
```

Check these fields before trusting any baseline slice:
- **Source proof:** Every baseline attachment must explicitly state its producing `snapshot_sha256` or `source_tree` (40-hex SHA-1 or 64-hex SHA-256 in bindings; note `dircue snapshot --source git` currently supports SHA-1 repositories). Never fill in a missing `snapshot_sha256` from the snapshot under review. Confirm `reports[].source_status == "matched_assertion"`.
- **Attachment batching:** `dircue reconcile` accepts at most **32** reports, **16 MiB** per report, **64 MiB** total attachment bytes, and **1,024** bindings per invocation. Batch larger baseline sets and binary-split if `omitted_rows` or `omitted_components` is nonzero.
- **Integrity signals:** Inspect `reports[].conflicting_identities` (report-level count) and `reports[].components[].hash_conflict` (per-component flag), plus `opaque_nodes`, `unresolved_refs`, `ambiguous`, `inventory_coverage`, `graph_coverage`, and `comparisons[]`. Any baseline that contradicts its own base snapshot (`missing_from_report` or `version_conflict`) is refused for reuse.
- **Conflicting baselines:** If two supplied baseline reports describe the same `(subject, scope, framework, runtime, context)` tuple, refuse both deterministically (independent of input order) and regenerate.

### Always compare from the commit that actually produced the baseline

```text
  Commit A (baseline SBOM generated) ---> Commit B (edits pom.xml) ---> Commit C (PR edits README.md)

  WRONG pair: compare(B, C) -> reports resolution units unchanged, hiding Commit B's dependency change.
  RIGHT pair: compare(A, C) -> compares baseline source A directly against head C and catches the change.
```

If commit `A`'s snapshot is missing or the baseline's producing tree is unknown, refuse baseline reuse and fall back to the fingerprint cache (if populated with verified complete units) or fresh generation.

---

## 3. Four-Case Per-Target Incremental Decision Matrix (`dircue compare`)

Run offline snapshot comparison between the baseline-producing snapshot and the head snapshot (works completely offline after deleting the checkout):

```sh
dircue compare --json ../base-snapshot.json ../head-snapshot.json > ../changes.json
```

Evaluate every resolution unit, standalone target, container definition, and unassigned manifest independently. A single PR can carry forward three untouched units, retire one removed service, rescan one modified loose `.jar`, and keep an unchanged `Dockerfile` unresolved without one gap erasing verified facts in another scope.

| Case | Condition from `changes.json`, baseline audit, and cache | Action |
| --- | --- | --- |
| **1. Unchanged unit** | Baseline source proven, `status == "unchanged"`, matching `contexts`, no `-SNAPSHOT`, freshness valid, and baseline agrees with base snapshot (or verified complete-fingerprint cache hit). | Carry forward the unit SBOM whole (or return the single baseline verbatim if it is the entire repository answer). Zero generator calls; eligible for fresh downstream vulnerability analysis. |
| **2. Added, changed, or removed unit** | Unit `added`, `changed`, or `removed` (including any structural or direct-dependency change). | **Added/changed:** replace the unit whole using the pipeline's tiered generator ladder (or like-for-like differential fallback + honest `incomplete` disclosure if only a weaker runner is available). **Removed:** retire the unit only when head `inventory_complete` proves absence; otherwise disclose `unresolved`. |
| **3. Standalone files and containers** | `targets.entries[]` shows loose archives, binaries, OCI layouts, or `Dockerfile`/`Containerfile`, or `unassigned.entries[]` lists orphan locks/manifests. | Reuse unchanged standalone artifacts **only** if proven present in the baseline with complete whole-file identity (`identity_coverage == "complete"`, `status == "unchanged"`, or `enclosing_archive_unchanged`). Rescan added, changed, or prefix-only `unverified` artifacts. Never mark nested archive members covered unless their parent archive succeeded with `membership == "complete"`. Always keep `container_definition` (`context_coverage: "unknown"`) and `unassigned` manifests unresolved. |
| **4. Partial, unpinned, conflicting, or capped evidence** | Incompatible scopes, `unmappable` or omitted units (`comparison_coverage.omitted > 0`), `observed_bytes` mismatch, context mismatch, `git_subtree_ancestor_inputs_uninspected`, `-SNAPSHOT`, unowned components in a shared baseline, or invalid generator output on exit `0`. | Refuse narrow reuse and silent pruning. Regenerate the affected scope whole or disclose `incomplete`/`unknown` honestly in `compositions` and caller accounting. |

### Why sub-unit graph surgery fails (and why the resolution unit is the smallest safe boundary)

It is tempting to try patching inside a changed unit's old baseline SBOM when only one direct dependency line changed in `pom.xml` or `App.csproj` (snipping out the old direct edge and grafting in a partial graph for the new dependency). **Do not do this.** Both Maven and NuGet resolution are unit-global, so editing one direct dependency can silently change what an **untouched sibling** resolves to:

- **Maven transitive mediation on upgrade or removal:** Suppose `api/pom.xml` declares `A 1.0` and `B 1.0`, and `B 1.0` transitively pulls in vulnerable `X 1.0`. A PR upgrades `A` to `2.0`, which pulls in patched `X 2.0`. Under Maven's nearest-definition rule, Maven now selects **`X 2.0` for `B` as well**, so `X 1.0` is completely gone. `dircue compare` rightly reports a clean direct delta on `A` with zero structural changes. Sub-unit patching preserves untouched `B`'s baseline edge (`B -> X 1.0`), unions in `A 2.0 -> X 2.0`, and leaves vulnerable `X 1.0` stuck in the SBOM while stamping it `complete`. Removing `A` when `A -> X 1.0` was overriding `B -> X 2.0` fails the same way.
- **Maven declaration reordering and NuGet direct overrides:** Swapping `A` and `B` in `pom.xml` (`declaration_order_changed`) flips equal-depth mediation; removing a direct `<PackageReference Include="LibX" Version="2.0.0" />` in `.csproj` lets an untouched sibling's transitive `LibX 1.5.0` re-emerge. Any structural change (see all 17 codes in [DEPENDENCY_DELTAS.md](../DEPENDENCY_DELTAS.md)) or lockfile edit (`lockfile_changed`) invalidates sub-unit assumptions completely.
- **No safe upside:** If you already have an authoritative head SBOM for the changed unit, replacing the unit whole is simpler and exact. If you only have a weak static scan, patching it into a deep baseline fabricates a hybrid graph that never existed in any build; run the static scan like-for-like on base and head for the PR diff instead, disclose `incomplete` coverage, and archive the last authoritative baseline separately with its original commit provenance.

### Slicing shared multi-unit baselines cleanly

When a single legacy baseline SBOM covers several units in one document, extract each unchanged unit by starting from its explicit root `bom-ref` (plus any component located strictly inside that unit's files) and computing **cycle-safe BFS/DFS reachability** with a `visited` set:
- Root-based reachability retires removed units cleanly even when they contain internal cycles (`C -> D -> C`), whereas reference counting leaks unreachable cycles as ghost components.
- An older package version still needed by another surviving unit remains intact under that unit's own isolated slice.
- Any component or service in a shared baseline that belongs to no known subject is never silently dropped or silently carried; record it explicitly as `baseline_component_has_no_owner` (`incomplete`).

---

## 4. Multi-Generator Assembly and Preservation Discipline

Follow four strict rules whenever assembling per-unit slices into a combined CycloneDX document:

1. **Never merge graph nodes across units by PURL.** Keep each unit's graph isolated under deterministic unit-scoped `bom-ref`s (`{unit_id};scope={scope}[;framework=...][;runtime=...]#<local-ref>`). Two unchanged services sharing `lib@1.0.0` keep separate nodes, scopes, hashes, and transitive children, so neither can pollute the other's reachability. Because prefixes derive from the stable subject key rather than report hashes, reruns with new timestamps or `serialNumber`s produce byte-identical `bom-ref`s and outputs.
2. **Match `dircue`'s exact ecosystem PURL normalization when joining declarations to reports** (see `internal/offlinebom/normalize.go` and [RECONCILE.md](../RECONCILE.md)):
   - **Maven / Gradle (`pkg:maven`):** case-sensitive `group:artifact[:type][:classifier]` (default `type=jar`). In v2 `dircue reconcile`, unknown qualifiers such as `repository_url` are **withheld** (`indeterminate`) rather than silently discarded, because arbitrary URL qualifiers can carry credentials or change identity.
   - **NuGet (`pkg:nuget`):** case-insensitive package ID.
   - **Python (`pkg:pypi`):** PEP 503 lowercase name with runs of `[-_.]+` normalized to `-`; PEP 440 version comparison ignores both leading zeros and trailing zero segments (`1.0 == 1.0.0`).
   - **Cargo (`pkg:cargo`):** lowercase name mapping `_` to `-`.
   - **npm / pnpm / Yarn / Bun (`pkg:npm`):** exact `[@scope/]name`.
   - **Go (`pkg:golang`):** case-sensitive full module path; allows literal `type=module`, `goarch`, and `goos`.
   - **OS packages (`pkg:deb`, `pkg:rpm`, `pkg:apk`):** preserve `arch`, `distro`, and `epoch` qualifiers so distinct platform builds never collapse into one record.
3. **Preserve component and graph fidelity.** Carry `services`, `provides`, nested `components`, `scope`, `licenses`, `cpe`, `hashes`, and non-sensitive `properties` verbatim inside each slice; never drop disconnected components from a flat inventory; never silently downgrade CycloneDX `1.7` to `1.6` or `1.5`; record any unsupported top-level sections (`annotations`, `vulnerabilities`, `formulation`, `signature`) as `not-carried`.
4. **Honest `compositions`.** Assess inventory and dependency relationships independently per subject, and compute the top-level document composition as the weakest claim across all subjects plus any repository-wide omissions (`unit_inventory_incomplete`, `target_enumeration_incomplete`, `targets_omitted`, `content_inventory_overflow`, `ancestor_inputs_uninspected`, caller exclusions, or unresolved subjects).

---

## 5. Post-Merge Verification and Shadow-Rollout Discipline

Audit every reused and regenerated slice individually (batched within 32 reports), assemble `harmonized.cdx.json`, and then audit those **exact delivered bytes** offline against `head-snapshot.json`:

```sh
dircue reconcile ../head-snapshot.json \
  --attach cyclonedx-json=../harmonized.cdx.json \
  --bindings ../head-bindings.json \
  --max-components 100000 --max-edges 250000 --max-visits 1000000 --max-rows 65536 \
  --json > ../post-merge-reconciliation.json
```

Separate executable checks from rollout controls:
- **Automated post-merge checks (run on every update):**
  - Zero duplicate or dangling `bom-ref`s across `components`, `services`, `dependencies`, and `compositions` (`document_problems`).
  - Zero declarations present in an individual slice audit that disappeared from the combined deliverable (`lost_in_combined_document`).
  - Zero `missing_from_report` or `version_conflict` findings on any unit marked `complete`.
  - On deterministic fixtures, exact equality of per-root reachable vertices and directed edges against an independent full-generation run (byte-for-byte identical when using the same tools).
- **Shadow rollout in production:** Before relying on cache/baseline reuse across an entire organization, run a shadow sampling program that regenerates a stratified random sample (by ecosystem, monorepo vs. single-service, and fallback tier) of ostensibly unchanged units. Track scoped component/edge drift, false-completeness rate, latency percentiles, peak memory, and actual generator calls avoided. Whenever drift appears (for example from a floating range or unmodeled external config), narrow cache eligibility and rotate `freshness_bucket` to invalidate that cohort immediately.

---

## 6. Runnable, CI-Validated Reference Harmonizer

The self-contained, zero-dependency Python reference harmonizer and offline CI test suite live in [`docs/examples/sbom-harmonizer/`](../examples/sbom-harmonizer/):

- [`harmonize.py`](../examples/sbom-harmonizer/harmonize.py): CLI and library implementing immutable baseline intake (from a pipeline `bundle.json`, single repo-wide SBOM, or per-manifest SBOMs), `dircue compare` `A -> B -> C` enforcement, optional `--cache-dir` `FingerprintCache` lookup/population, strict whole-unit reuse or replacement, batched `dircue reconcile` auditing, isolated multi-unit assembly, and final post-merge verification.
- [`test_harmonizer.py`](../examples/sbom-harmonizer/test_harmonizer.py): offline test suite against the real `dircue` v2.0.0 binary proving:
  - byte-for-byte identity between incremental updates and full runs,
  - zero-change verbatim reuse after deleting the checkout,
  - cross-branch and revert reuse via `FingerprintCache` (and strict refusal for incomplete fingerprints, directory scans, moving `-SNAPSHOT` versions, and expired buckets),
  - whole-unit replacement across Maven mediation upgrades/removals/reordering and NuGet direct-override removal,
  - preservation of older versions still needed by another root,
  - refusal of missing/mismatched provenance, conflicting baselines (order-independent), context mismatches, and moving versions,
  - batching past the 32-report limit and handling large-repo row/component limits,
  - independent multi-framework (.NET) configurations, flat inventories, standalone JAR changes, archive membership boundaries, capped inventories, post-prefix archive changes, and unchanged `Dockerfile`s.

Run the offline suite against any built `dircue` binary:

```sh
DIRCUE_CANDIDATE=/path/to/dircue python3 -m unittest discover -s docs/examples/sbom-harmonizer -p 'test_*.py' -v
```

Omit `DIRCUE_CANDIDATE` to build `dircue` automatically from the current Go checkout.

## Related Documentation

- [CycloneDX SBOM Pipeline Strategy Guide](CYCLONEDX_SBOM_PIPELINE.md) (companion v2.0.0 guide)
- [Compare two saved snapshots](../SNAPSHOT_COMPARE.md) · [Direct-declaration deltas](../DEPENDENCY_DELTAS.md) · [Offline report reconciliation](../RECONCILE.md)
- [Dependency inputs](../RESOLUTION.md) · [Saved target inventory](../TARGETS.md) · [Compare saved profiles](../COMPARISON.md)
