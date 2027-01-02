# Incremental SBOM Reuse and Multi-Generator Harmonization Guide (`dircue` v2.0.0)

This guide shows how to use `dircue` v2.0.0's saved snapshots, offline snapshot comparison (`dircue compare`), complete unit fingerprints, and offline reconciliation (`dircue reconcile`) to reuse high-fidelity SBOMs across commits and branches, regenerate only what actually changed, and keep pull-request findings consistent with default-branch scans.

**One ironclad rule governs the entire design:**

> **Never mix two generators, or two points in time, inside one resolution unit. Keep a unit whole, or replace it whole.**

`dircue` remains strictly read-only, offline, deterministic, and non-executing. All SBOM caching, reuse decisions, generator execution, and CycloneDX assembly live in caller tooling outside `dircue`.

For runner pre-provisioning, outbound data controls, tiered generator selection, and initial baseline generation, see the companion guide [CYCLONEDX_SBOM_PIPELINE.md](CYCLONEDX_SBOM_PIPELINE.md).

---

## Quickstart: Worked Incremental Update (`A -> B -> C`)

Continuing directly from the `/tmp/polyglot-demo` baseline bundle (`/tmp/sbom-base`) and cache (`/tmp/sbom-cache`) created in [CYCLONEDX_SBOM_PIPELINE.md](CYCLONEDX_SBOM_PIPELINE.md#quickstart-worked-end-to-end-example):

```sh
# Scenario A: Pull request edits README.md only.
# harmonize.py compares /tmp/sbom-base/snapshot.json against HEAD, sees all three units
# unchanged, invokes ZERO generators, and outputs byte-identical harmonized.cdx.json.
echo "docs note" >> /tmp/polyglot-demo/README.md
git -C /tmp/polyglot-demo add README.md && git -C /tmp/polyglot-demo commit -m "docs update"

python3 docs/examples/sbom-harmonizer/harmonize.py \
  --base /tmp/sbom-base \
  --namespace 'npm:@example/*' \
  --cache-dir /tmp/sbom-cache \
  --cache-read-only \
  --freshness-bucket 2026-W52 \
  --tool syft \
  --tool cyclonedx-gomod \
  --sdk go \
  --name orders-platform \
  --out /tmp/sbom-pr-a \
  /tmp/polyglot-demo

# Scenario B: Pull request updates web/package.json and web/package-lock.json (chalk 5.3.0 -> 5.4.1),
# updating both the version/tarball URL and chalk@5.4.1's real npm registry SHA-512 integrity hash.
# cmd/orders (Go) and services/api (Maven) carry forward whole from /tmp/sbom-base;
# only web/ is regenerated whole and re-audited against HEAD.
python3 -c '
import json, pathlib
root = pathlib.Path("/tmp/polyglot-demo/web")
pkg = json.loads((root / "package.json").read_text())
pkg["dependencies"]["chalk"] = "5.4.1"
(root / "package.json").write_text(json.dumps(pkg, indent=2) + "\n")
lock = json.loads((root / "package-lock.json").read_text())
lock["packages"][""]["dependencies"]["chalk"] = "5.4.1"
lock["packages"]["node_modules/chalk"].update({
    "version": "5.4.1",
    "resolved": "https://registry.npmjs.org/chalk/-/chalk-5.4.1.tgz",
    "integrity": "sha512-zgVZuo2WcZgfUEmsn6eO3kINexW8RAE4maiQ8QNs8CtpPCSyMiYsULR3HQYkm3w8FIA3SberyMJMSldGsW+U3w==",
})
(root / "package-lock.json").write_text(json.dumps(lock, indent=2) + "\n")
'
git -C /tmp/polyglot-demo add web && git -C /tmp/polyglot-demo commit -m "bump chalk"

python3 docs/examples/sbom-harmonizer/harmonize.py \
  --base /tmp/sbom-base \
  --namespace 'npm:@example/*' \
  --cache-dir /tmp/sbom-cache \
  --cache-read-only \
  --freshness-bucket 2026-W52 \
  --tool syft \
  --tool cyclonedx-gomod \
  --sdk go \
  --name orders-platform \
  --out /tmp/sbom-pr-b \
  /tmp/polyglot-demo

# Scenario C (Revert): Revert web/ back to chalk 5.3.0 using /tmp/sbom-pr-b as the baseline.
# Even though /tmp/sbom-pr-b has chalk 5.4.1, /tmp/sbom-cache holds the verified 5.3.0 unit
# from A under its complete fingerprint, so harmonize.py hits cache with ZERO generator calls!
git -C /tmp/polyglot-demo revert --no-edit HEAD
python3 docs/examples/sbom-harmonizer/harmonize.py \
  --base /tmp/sbom-pr-b \
  --namespace 'npm:@example/*' \
  --cache-dir /tmp/sbom-cache \
  --cache-read-only \
  --freshness-bucket 2026-W52 \
  --tool syft \
  --tool cyclonedx-gomod \
  --sdk go \
  --name orders-platform \
  --out /tmp/sbom-pr-c \
  /tmp/polyglot-demo
```

Repeat the same `--spec-version`, `--namespace`, `--selection-sha256`, `--context-file`, and `--exclude` flags across baseline and incremental runs. Each output directory (`--out`, and `harmonize()`'s library default `require_empty_out=True`) must be empty and outside the repository, base bundle, input snapshot/baseline files, and cache directory.

---

## 1. Preventing Alert Flapping: Like-for-Like Lanes and Fingerprint Caching

A frequent operational problem occurs when a slower, build-backed generator runs on the default branch while pull requests run a lighter static scanner. Comparing a deep default-branch SBOM directly against a shallow PR SBOM causes findings to appear and vanish across runs, creating noise in downstream code-scanning platforms.

Do not try to solve this by stitching pieces from two different generators together inside the same project. Use three clean practices instead:

### 1. Separate authoritative and differential lanes

- **Authoritative lane (default branch):** Run one pinned generator per resolution unit, store one authoritative SBOM per unit (plus a combined bundle if needed), and write verified complete-fingerprint units into the shared cache. Only this lane updates default-branch alert state.
- **Pull-request lane (`--cache-read-only`):**
  - For every **unchanged** unit, carry forward the authoritative SBOM from the baseline bundle (or reuse a verified hit from the read-only fingerprint cache). Never downgrade or discard an unchanged authoritative unit just because the PR runner lacks a heavier build tool.
  - For every **changed** unit: if the PR runner has the same pinned generator as the authoritative lane, regenerate that unit whole with `harmonize.py`. If the PR runner only has a lighter fallback generator, run that **same fallback generator on both base and head** for the changed unit and report only the differential findings (generator bias appears on both sides and largely cancels out, while remembering that a lighter scanner can still miss deep transitive changes, and keeping the head unit SBOM `incomplete` rather than authoritative):

```sh
# Like-for-like PR differential lane (separate from harmonize.py's head-only bundle):
# Run the identical lightweight fallback tool on BOTH base ($BASE_REV) and head ($HEAD_REV),
# then diff the two per-unit SBOMs (or run downstream SCA on both and report new findings only).
python3 docs/examples/sbom-pipeline/orchestrate.py \
  --rev "$BASE_REV" --tool syft --out /tmp/pr-diff-base /tmp/polyglot-demo
python3 docs/examples/sbom-pipeline/orchestrate.py \
  --rev "$HEAD_REV" --tool syft --out /tmp/pr-diff-head /tmp/polyglot-demo
```

- **Full and incremental policy parity:** Both `orchestrate.py` and `harmonize.py` share the exact same ordered per-tool loop (`orchestrate.run_unit`): for each eligible generator in planner order, check the fingerprint cache for **that** tool first and run **that** tool on miss before falling back to a weaker tool's cache or scan. An incremental run with a working higher-ranked generator never settles for a weaker cached fallback when a full run would invoke the higher-ranked generator.

- **Platform categories and fingerprints:** When uploading SARIF results to a code-scanning platform, give the authoritative lane and the PR differential lane distinct SARIF categories and stable rule/package fingerprints so PR runs do not interfere with default-branch alert lifecycles.

### 2. Use `dircue`'s complete unit fingerprint as a content-addressed cache key

`dircue`'s strongest primitive for incremental reuse is `map.resolution_units.units[].fingerprint`. Store each verified per-unit SBOM **paired with its verified raw original bytes** (`<key>.raw.json`) atomically (`tmp` + `os.replace`) in a content-addressed cache keyed on:

```text
SHA-256(
  unit_id
  + fingerprint.digest
  + fingerprint.rule_set
  + adapter_version
  + tool + composite_tool_digest (executable + code/wrapper payloads + descriptor version)
  + redacted_normalized_argv + osv_setup
  + scope + framework + runtime
  + unit_context_sha256 + all_member_contexts
  + extra_input_digests (unit Git tree OID for source-reading tools; complete nested target digests for directory scans)
  + freshness_bucket
  + materialization_mode
)
```

Only allow a cache write or cache hit when **all** of the following hold:
- `unit.fingerprint.status == "complete"` and `unit.fingerprint.digest` is present.
- `unit.coverage.local_membership == "complete"` and `unit.coverage.local_inputs == "complete"`.
- `selection.ancestor_inputs_uninspected` is `false` and `git_subtree_ancestor_inputs_uninspected` is absent.
- Real composite tool identity (`tool` + `tool_digest`, hashing the ordered command argument sequence with multiplicity and explicit `tool_code_inputs`, or immutable container image digests rather than relying on launcher parsing alone; missing declared `tool_code_inputs` raises immediately) is known.
- Cache class and lockfile distinction: separate narrow content-keyed static scanning (`static-content-v1`, for offline `syft` where output depends solely on committed repository files) from resolved-graph caching (`resolved-v1`, for resolving/build tools). For resolving tools, never treat `dircue`'s npm/NuGet declaration-table match alone (or raw presence of an unparsed lockfile such as `Cargo.lock`) as proof of an immutable installed graph: `sbom_slices.py` reads committed `package-lock.json` v2/v3 Git blobs to verify direct, transitive, installed optional, and peer dependencies against declared semver ranges (conservatively rejecting prerelease range matches and distinguishing absent platform-optional packages from installed incompatible ones), and treats any positive lockfile contradiction as an immediate refusal rather than falling back to exact-pin approval; when unlocked or lacking verified installed-graph proof without contradiction, applies an **exact-pin allowlist**: block Maven `-SNAPSHOT`, `LATEST`, `RELEASE`, and ranges (`[1,3)`), Gradle dynamic specs in `unit.gradle_dependencies` (`1.+`, `latest.release`, `latest.integration`), NuGet `*` wildcards and plain minimum versions (`1.0.0`, while admitting exact `[1.0.0]`), npm `^`/`~`/`1.x`/`1.2`/tags (`beta`), Python single-token ranges (`requests>=2.0`), and Cargo bare versions (`1.2.3`) or incomplete equality comparators (`=1`, `=1.2`, while admitting exact `=1.2.3`).
- Every extra input read by the generator is complete and verified: any `unverified:*` nested standalone target digest, capped target enumeration (`targets.coverage.enumeration != "complete"` or `omitted > 0`) without a verified bound `unit_git_tree`, changed `--exclude` selectors (`exclude_paths_sha256`), or unavailable source tree disables caching and carry-forward rather than comparing two incomplete markers as equal.
- `materialization_mode` matches (`raw-git-tree-blobs-v1` bypasses `.gitattributes` CRLF/smudge rewrites so scanned bytes match Git blob digests).
- The caller's `freshness_bucket` matches **exactly** (adopting a bucket on an unbucketed baseline, dropping a bucket, or rotating buckets all invalidate reuse) and `--baseline-expired` is not set.
- `dircue-cache-meta-v3` sidecars are validated across all top-level and nested `provenance` fields (known schema, typed booleans, `caller_claims_resolved` bound to the producing adapter's actual contract across static, `cdxgen`, `osv-scanner`, and resolving tools, valid string-only `producer` labels restricted to confidence-reducing values that can never upgrade `unknown` to `complete`, crash on unhashable values, or pass `--require-complete`, valid 64-hex `origin_snapshot_sha256`, exact `extra_input_digests` match, required observed `exit_code` checked against the producing adapter's `ok_exit_codes`, `materialization_mode` match, valid `normalized_argv`, and paired verified raw originals). Writers without paired raw originals or valid `origin_snapshot_sha256` decline storing, and a failed consistency check (including a descriptor version mismatch) yields a reason-tagged miss (`last_miss_reason`). These checks cannot authenticate a cache writer.
- **Read-only PR access:** Only trusted default-branch jobs write to the shared cache; pull-request runners pass `--cache-read-only` so an untrusted PR cannot poison cache entries.

A fingerprint cache handles `A -> B -> C` history jumps, cross-branch PRs, and reverted commits without hunting for a single ancestor baseline commit, while `dircue compare` explains *why* a unit missed cache and tracks loose standalone artifacts and unassigned manifests. It also cuts external registry traffic (reducing Maven Central HTTP 429 throttling).

### 3. Keep inventory reuse independent from vulnerability-analysis freshness

Reusing an unchanged SBOM does **not** mean skipping vulnerability scanning. Even when every unit carries forward verbatim with zero generator invocations, feed the reused SBOM into fresh downstream vulnerability/advisory analysis so newly published CVEs are caught immediately.

---

## 2. Immutable Baseline Intake, Provenance, and the `A -> B -> C` Rule

Never assume a saved baseline SBOM came from the commit you think it did. Always preserve the raw baseline bytes (`reports/<sha256>.json`), immutable per-slice `generation_record` (`origin_snapshot_sha256`, `origin_source_tree`, tool binary SHA-256, redacted normalized `argv`, `osv_setup`, `freshness_bucket`, `exit_code` or `null` if unknown on import), and original bindings immutably across updates, and audit every baseline against the exact saved snapshot that produced it:

```sh
dircue reconcile /tmp/base-snapshot.json \
  --attach cyclonedx-json=/tmp/base-api.cdx.json \
  --attach cyclonedx-json=/tmp/base-web.cdx.json \
  --bindings /tmp/base-bindings.json \
  --max-components 100000 --max-edges 250000 --max-visits 1000000 --max-rows 65536 \
  --json > /tmp/baseline-audit.json
```

Check these fields before trusting any baseline slice:
- **Source proof:** Every baseline attachment must explicitly state its producing `snapshot_sha256` or `source_tree` (40-hex SHA-1 or 64-hex SHA-256 in bindings; note `dircue snapshot --source git` currently supports SHA-1 repositories). Never fill in a missing `snapshot_sha256` from the snapshot under review. Note that a matching caller assertion or bundle hash checks integrity against corruption, not producer authentication. Confirm `reports[].source_status == "matched_assertion"`.
- **Attachment batching:** `dircue reconcile` accepts at most **32** reports, **16 MiB** per report, **64 MiB** total attachment bytes, and **1,024** bindings per invocation. Batch larger baseline sets and binary-split if `omitted_rows` or `omitted_components` is nonzero.
- **Unified admission across fresh, cached, and baseline slices:** Saved baselines pass the identical official CycloneDX `1.5`/`1.6`/`1.7` schema gate, typed graph/vulnerability reference checks, observed archive-only path validation, PURL ecosystem-family verification, and strict root-identity admission check (`group`, `name`, literal `version`, preserving `root_identity_unverified` when the snapshot exposes no root tuple such as `.csproj`) as fresh generator output. A wrong-project or wrong-ecosystem baseline sharing a direct dependency is refused with `wrong_root_identity` even on an unchanged commit.
- **Integrity, roots, and contexts:** Inspect `reports[].conflicting_identities`, `reports[].components[].hash_conflict`, `opaque_nodes`, `unresolved_refs`, `ambiguous`, `inventory_coverage`, `graph_coverage`, `comparisons[]`, and every binding's `root_status` (`missing` or `ambiguous` refuses reuse!) and `context_status` (`mismatch` refuses reuse!). Compare **both** unit-level context digests **and** every member-level context digest (so changing the second module's profile in a Maven reactor always triggers regeneration).
- **Shared head configuration planner, runner transitions, and persisted policy (`required_configurations`):** Both `orchestrate.py` and `harmonize.py` use `sbom_slices.plan_unit_configurations` to derive valid `(scope, framework, runtime)` configurations from explicit caller policy and head snapshot declarations (`.NET` `TargetFrameworks` and `RuntimeIdentifiers`), enforcing all three dimensions strictly (including empty framework/runtime dimensions on scope-only explicit requests) and recovering both `"policy": "explicit"|"declared"` and required tuples from one persisted ledger in `bundle.json` (even when library callers omit the optional `required_configurations` argument after `baselines_from_bundle`, and keeping incidental fallback reports separate from persisted requirements). Always evaluate reusable authoritative qualified baselines **first** before considering any unqualified fallback: when an authoritative baseline with `net8.0` and `net9.0` native dependencies is handed to a lighter Syft-only PR runner on an unchanged unit, both qualified slices carry forward verbatim with **zero** generator invocations. If `net9.0` fails at commit `B` while `net8.0` succeeds, commit `C` (even a `README.md`-only edit) carries `net8.0` forward and **retries `net9.0`** (or keeps it `unresolved`) rather than silently becoming `complete` with only `net8.0`. Simultaneous additions across both axes (e.g. adding `net10.0` and `win-x64` together) and removing all declared `RuntimeIdentifiers` update declared configurations accurately (retiring obsolete runtime-qualified pairs while preserving independent caller overrides on projects that never declared runtimes), while an explicit pair policy (such as `(net8.0, linux-x64)`) persists as `policy: "explicit"`, never expands into cross-pairs on reload, and is cleanly superseded whenever the caller supplies a new `explicit_configurations` policy. If the head retires every explicit pair, record `explicit_configurations_retired` and supply a new policy before regenerating. Only adapters that can select and attest `(framework, runtime)` advertise `supports_configurations`; when only an unqualified tool (such as stock `syft` or default `cdxgen`) is available and qualified baselines cannot be carried forward, one unqualified report is retained and carried forward without repeated `framework_mismatch` loops while all unsupported dimensions remain `unresolved`.
- **Generator upgrades and freshness transitions:** Check the **actual producing tool** for both resolution units and standalone targets whenever that tool is still available on the current runner (preserving the deliberate exception for an unavailable authoritative baseline tool on a lighter PR runner). If the producing tool upgraded (`syft` 1.58.0 -> 1.60.0), changed composite binary/wrapper digest, arguments, `osv_setup`, or `materialization_mode`, or if `--freshness-bucket` changed in any direction (`"" -> bucket`, `bucket -> ""`, or `bucket1 -> bucket2`) or `--baseline-expired` is passed, invalidate baseline reuse so incremental output matches a fresh run.
- **Spec-version compatibility:** If a baseline contains CycloneDX `1.7` slices and the update targets `--spec-version 1.6`, refuse reuse of those `1.7` slices cleanly (`baseline_spec_newer_than_target_spec`) and regenerate at `1.6` (or disclose unresolved) rather than crashing or relabeling.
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
dircue compare --json /tmp/base-snapshot.json /tmp/head-snapshot.json > /tmp/changes.json
```

Evaluate every resolution unit, standalone target, container definition, and unassigned manifest independently. A single PR can carry forward untouched units, retire a removed service, rescan a modified loose `.jar`, and keep an unchanged `Dockerfile` unresolved without one gap erasing verified facts in another scope.

| Case | Condition from `changes.json`, baseline audit, and cache | Action |
| --- | --- | --- |
| **1. Unchanged unit** | Baseline source proven, `status == "unchanged"`, all required configurations present (or single unqualified static fallback when no configuration-aware generator is available), passes unified schema/root/location admission, all unit and member contexts match, no floating/moving versions, no changed, `unverified`, or capped/omitted nested standalone target inside a directory-scanned unit without positive `--exclude` receipt or verified bound `unit_git_tree`, verified unit source tree unchanged for source-reading tools (`cyclonedx-gomod`, failing closed if `repo_root` is unavailable), same generator version/config/bucket/materialization, and baseline agrees with base snapshot (or verified complete-fingerprint cache hit). | Carry forward the unit SBOM whole (preserving its immutable `generation_record` and raw `reports/<sha>.json`), or return a single external baseline verbatim **only** when zero fresh runs and zero cache hits occurred, every `root_refs` alias resolves unambiguously to an admitted canonical subject with zero unmapped roots, every extracted slice passes observed/confined location checks, the delivered configuration set equals the exact reused baseline set, zero subjects were retired/refused/unowned, the original bytes pass the same publication and schema checks as a fresh report, and producer claims are not overstated. Zero generator calls; feed into fresh downstream vulnerability analysis. |
| **2. Added, changed, or removed unit** | Unit `added`, `changed`, or `removed` (including any structural, direct-dependency, or target-framework change). | **Added/changed:** resolve missing/changed configurations whole using the shared ordered planner-then-cache loop (checking each requested `(scope, framework, runtime)` strictly, retaining independent successful configurations, and persisting failures in `required_configurations`). **Removed:** retire only when head `inventory_complete` proves absence; otherwise disclose `unresolved`. |
| **3. Standalone artifacts and archives** | `targets.entries[]` shows loose archives, binaries, or OCI layouts (`container_definition` and `unassigned` always stay unresolved). | Carry forward an unchanged standalone artifact **only** when proven present in the baseline, whole-file identity is complete (`identity_coverage == "complete"`), `status == "unchanged"` (or `enclosing_archive_unchanged`), and the scanning tool has not upgraded. Rescan added, changed, or prefix-only `unverified` artifacts. Mark nested archive members covered **only** if the parent archive succeeded, had `membership == "complete"`, **and** its SBOM contains an explicit location matching both the enclosing archive and full normalized member chain (`:` or `!/`). |
| **4. Partial, unpinned, conflicting, or capped evidence** | Incompatible scopes, `unmappable` or omitted entries (`resolution_units.omitted > 0`, `targets.omitted > 0`, `unassigned.omitted > 0`), `observed_bytes` mismatch, context or root mismatch, `git_subtree_ancestor_inputs_uninspected`, floating versions, unowned components or dropped cross-slice `provides` edges in a shared baseline, or invalid generator output on exit `0`. | Refuse narrow reuse and silent pruning. Regenerate the affected scope whole or disclose `incomplete`/`unknown` honestly in `compositions` and caller accounting. |

### Why sub-unit graph surgery fails (and why the resolution unit is the smallest safe boundary)

It is tempting to try patching inside a changed unit's old baseline SBOM when only one direct dependency line changed in `pom.xml` or `App.csproj`. **Do not do this.** Both Maven and NuGet resolution are unit-global, so editing one direct dependency can silently change what an **untouched sibling** resolves to:

- **Maven transitive mediation on upgrade or removal:** Suppose `api/pom.xml` declares `A 1.0` first and `B 1.0` second, and `B 1.0` transitively pulls in vulnerable `X 1.0`. A PR upgrades `A` to `2.0`, which pulls in patched `X 2.0` at equal or shallower depth. Under Maven's nearest-definition (and first-declaration tie-break) rule, Maven now selects **`X 2.0` for `B` as well**, so `X 1.0` is completely gone. `dircue compare` rightly reports a clean direct delta on `A` with zero structural changes. Sub-unit patching preserves untouched `B`'s baseline edge (`B -> X 1.0`), unions in `A 2.0 -> X 2.0`, and leaves vulnerable `X 1.0` stuck in the SBOM while stamping it `complete`. Removing `A` when `A -> X 1.0` was overriding `B -> X 2.0` fails the same way.
- **Maven declaration reordering and NuGet direct overrides:** Swapping `A` and `B` in `pom.xml` (`declaration_order_changed`) flips equal-depth mediation; removing a direct `<PackageReference Include="LibX" Version="2.0.0" />` in `.csproj` lets an untouched sibling's transitive `LibX 1.5.0` re-emerge. Any structural change (see all 17 codes in [DEPENDENCY_DELTAS.md](../DEPENDENCY_DELTAS.md)) or lockfile edit (`lockfile_changed`) invalidates sub-unit assumptions completely.
- **No safe upside:** If you already have an authoritative head SBOM for the changed unit, replacing the unit whole is simpler and exact. If you only have a weak static scan, patching it into a deep baseline fabricates a hybrid graph that never existed in any build; run the static scan like-for-like on base and head for the PR diff instead, disclose `incomplete` coverage, and archive the last authoritative baseline separately with its original commit provenance.

### Slicing shared multi-unit baselines cleanly

When a single legacy baseline SBOM covers several units in one document (detected from the actual document structure, including a component root distinct from `metadata.component` or independent application roots/subgraphs outside the admitted closure, even when only one root mapping is supplied), first resolve every `root_refs` alias to a canonical admitted subject ID (refusing conflicting aliases via `conflicting_baseline_root_refs` and never crediting unmapped or retired roots toward ownership), validate locations inside every extracted slice (`validate_node_locations` plus rejecting escaping paths), and extract each unchanged unit by starting from its admitted root `bom-ref` (plus any component located strictly inside that unit's files) using **cycle-safe BFS/DFS reachability** with a `visited` set:
- Root-based reachability retires removed units cleanly even when they contain internal cycles (`C -> D -> C`) and sheds foreign application subgraphs even if their external `root_refs` mapping is omitted (while preserving genuinely single-root flat library inventories as a separate case).
- Keep an admitted `metadata.component` root and its reachable services when slicing. Treat a pure hierarchical repository umbrella in `metadata.component` (no `purl`, `cpe`, nested components, locations, or `provides`, pointing solely at admitted unit roots) as a wrapper rather than an unowned application, while still disclosing any unmapped application root even when the dependency graph is partial or absent.
- An older package version still needed by another surviving unit remains intact under that unit's own isolated slice.
- Any component, service, or unmapped root subgraph in a shared baseline that belongs to no admitted subject is never silently dropped or carried verbatim; record it explicitly as `baseline_component_has_no_owner` (`baseline_components_without_owner`, disabling verbatim reuse and marking coverage `incomplete`). Any cross-slice `provides` edge dropped during slicing is disclosed explicitly (`cross_slice_provides_dropped`, `incomplete`). Exclusion policy follows the same rules as `orchestrate.py`: excluding a Maven reactor member, a recorded non-member input (`go.sum`), or a non-isolated source subtree (`src/tools/main.go` inside `go:src/go.mod`, even alongside a co-located or nested `pom.xml`) excludes the owning unit whole, active `exclude_paths` are bound into unit reuse decisions (`exclude_paths_changed`), every caller exclusion selector is accounted for explicitly, capped `unassigned` fallback entries honor caller exclusions while keeping `target_enumeration_incomplete`, and excluding an archive inherits exclusion through its nested archive chain.

---

## 4. Multi-Generator Assembly and Preservation Discipline

Follow four strict rules whenever assembling per-unit slices into a combined CycloneDX document:

1. **Never merge graph nodes across units by PURL.** Keep each unit's graph isolated under strictly injective unit-scoped `bom-ref`s (`{unit_id};scope={scope}[;framework=...][;runtime=...]#<local-ref>`). Normalize paths and fields before hashing unnamed components or canonicalizing flat UUID refs (such as `osv-scanner --format=cyclonedx-1`) so reruns across different checkout directories produce byte-identical normalized outputs.
2. **Match `dircue`'s exact ecosystem PURL normalization when joining declarations to reports** (see `internal/offlinebom/normalize.go` and [RECONCILE.md](../RECONCILE.md)):
   - **Maven / Gradle (`pkg:maven`):** case-sensitive `group:artifact[:type][:classifier]` (default `type=jar`). Unknown qualifiers such as `repository_url` are **withheld** (`indeterminate`) rather than silently discarded, because arbitrary URL qualifiers can carry credentials or change identity.
   - **NuGet (`pkg:nuget`):** case-insensitive package ID (`scope: "all"`).
   - **Python (`pkg:pypi`):** PEP 503 lowercase name with runs of `[-_.]+` normalized to `-`; PEP 440 version comparison ignores leading zeros and trailing zero segments (`1.0 == 1.0.0`).
   - **Cargo (`pkg:cargo`):** lowercase name mapping `_` to `-`.
   - **npm / pnpm / Yarn / Bun (`pkg:npm`):** exact `[@scope/]name`.
   - **Go (`pkg:golang`):** case-sensitive full module path (`scope: "all"`); allows literal `type=module`, `goarch`, and `goos`.
   - **OS packages (`pkg:deb`, `pkg:rpm`, `pkg:apk`):** preserve `arch`, `distro`, and `epoch` qualifiers so distinct platform builds never collapse into one record.
3. **Preserve component and graph fidelity.** Carry `services`, `provides`, nested `components`, `scope`, `licenses`, `cpe`, `hashes`, and redacted `properties` verbatim inside each slice; strip invalidated nested `signature` blocks on `bom-ref` rewrite (`not-carried: component_signature`); never drop disconnected components from a flat inventory; never silently downgrade CycloneDX `1.7` to `1.6` or `1.5`.
4. **Honest `compositions`.** Assess inventory and dependency relationships independently per subject, and compute the top-level document composition as the weakest claim across all subjects plus any repository-wide omissions (`unit_inventory_incomplete`, `target_enumeration_incomplete`, `targets_omitted`, `content_inventory_overflow`, `ancestor_inputs_uninspected`, caller exclusions, or unresolved subjects).

---

## 5. Post-Merge Verification and Shadow-Rollout Discipline

Audit every reused and regenerated slice individually (batched within 32 reports), assemble `harmonized.cdx.json`, self-verify the written bundle via `read_bundle()`, and audit those **exact delivered bytes** offline against the bundle's `snapshot.json` (re-writing and re-auditing if final reconciliation contradicts any slice claim):

```sh
dircue reconcile /tmp/sbom-pr-b/snapshot.json \
  --attach cyclonedx-json=/tmp/sbom-pr-b/harmonized.cdx.json \
  --bindings /tmp/sbom-pr-b/bindings.json \
  --max-components 100000 --max-edges 250000 --max-visits 1000000 --max-rows 65536 \
  --json > /tmp/post-merge-reconciliation.json
```

Separate executable checks from CI fixture verification and production rollout controls:
- **Automated post-merge checks (run automatically on every update):**
  - Automatic offline official CycloneDX `1.5`/`1.6`/`1.7` JSON Schema validation (including SPDX IDs, JSF-0.82 signatures, property names, RFC 3339 timestamps, and version-specific hash hex lengths such as CycloneDX `1.7` `Streebog-256`/`Streebog-512`) plus zero document-wide duplicate or dangling `bom-ref`s across `components`, `services`, `dependencies`, `metadata`, and `compositions` (`document_problems`), cross-checked in Linux CI against pinned upstream `jsonschema` + `referencing` (`uri` and `date-time` format checkers).
  - Zero scoped declarations present in an individual slice audit that disappeared from the combined deliverable (`lost_in_combined_document`).
  - Zero `missing_from_report`, `version_conflict`, `conflicting_identities`, `hash_conflict`, `root_status=missing`, or `context_status=mismatch` findings on any unit marked `complete`.
- **Offline CI and fixture oracle checks (not run on every production update):**
  - On deterministic fixtures in CI with the same generator versions and settings, verify exact equality of per-root reachable vertices, directed edges (checked against fixed expected graphs, an independent graph-edge oracle, AND an independent `orchestrate.run_pipeline` full-generation reference separate from `harmonize.py`), coverage, and standalone archive subjects (verified directly by subject root `bom-ref` and occurrence location), plus byte-for-byte identity when using deterministic tool outputs.
- **Shadow rollout in production:** Before relying on cache/baseline reuse across an entire organization, run a shadow sampling program that regenerates a stratified random sample (by ecosystem, monorepo vs. single-service, and fallback tier) of ostensibly unchanged units. Track scoped component/edge drift, false-completeness rate, latency percentiles, peak memory, and actual generator calls avoided. Whenever drift appears (for example from a floating range or unmodeled external config), narrow cache eligibility, rotate `--freshness-bucket` (which invalidates both cache lookups and bucket-tagged baseline reuse), or pass `--baseline-expired`.

---

## 6. Runnable, CI-Validated Reference Harmonizer

The self-contained, zero-runtime-dependency Python reference harmonizer and offline CI test suite live in [`docs/examples/sbom-harmonizer/`](../examples/sbom-harmonizer/):

- [`harmonize.py`](../examples/sbom-harmonizer/harmonize.py): CLI and library implementing immutable baseline intake (preserving `generation_record` and `reports/<sha>.json` originals), `dircue compare` `A -> B -> C` enforcement, unified CLI/library `FingerprintCache` lookup in planner order with `--cache-read-only`, generator-upgrade and bucket-rotation detection, source-tree invalidation for `cyclonedx-gomod`, nested loose-artifact invalidation, multi-member context and multi-framework `.NET` configuration handling, strict whole-unit reuse or replacement, batched `dircue reconcile` auditing, and authoritative final post-merge verification.
- [`test_harmonizer.py`](../examples/sbom-harmonizer/test_harmonizer.py): offline test suite against the real `dircue` v2.0.0 binary with an independent graph-edge oracle and bundled official CycloneDX `1.5`/`1.6`/`1.7` schemas, proving:
  - byte-for-byte identity between incremental updates and full runs,
  - zero-change verbatim reuse (and strict refusal when any unit was retired, refused, unowned, or overstated by the producer),
  - full CLI `A -> B -> C` revert cache hit with `--cache-read-only` (and strict refusal for incomplete fingerprints, directory scans, floating/range versions, binary/argv/version upgrades, bucket rotation, `--baseline-expired`, and corrupt cache files),
  - whole-unit replacement across Maven mediation upgrades/removals/reordering, NuGet direct-override removal, second-member reactor context changes, deleted nested loose JARs, and Go `.go` source edits,
  - immutable relocated-bundle provenance and `reports/<sha>.json` tamper detection,
  - graceful handling of CycloneDX `1.7` baselines under `--spec-version 1.6`, cross-slice `provides` disclosure, multi-framework partial retention, archive child evidence proof, and a full end-to-end polyglot + profiled reactor + JAR + multi-framework `A -> B -> C` integration test.

Run the offline suite against any built `dircue` binary:

```sh
DIRCUE_CANDIDATE=/path/to/dircue python3 -m unittest discover -s docs/examples/sbom-harmonizer -p 'test_*.py' -v
```

Omit `DIRCUE_CANDIDATE` to build `dircue` automatically from the current Go checkout.

## Related Documentation

- [CycloneDX SBOM Pipeline Strategy Guide](CYCLONEDX_SBOM_PIPELINE.md) (companion v2.0.0 guide)
- [Compare two saved snapshots](../SNAPSHOT_COMPARE.md) · [Direct-declaration deltas](../DEPENDENCY_DELTAS.md) · [Offline report reconciliation](../RECONCILE.md)
- [Dependency inputs](../RESOLUTION.md) · [Saved target inventory](../TARGETS.md) · [Compare saved profiles](../COMPARISON.md)
