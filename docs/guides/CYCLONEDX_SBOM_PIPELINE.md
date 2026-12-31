# CycloneDX SBOM Pipeline Strategy Guide (`dircue` v2.0.0)

This guide describes how to combine `dircue` v2.0.0 with open-source SBOM generators to profile arbitrary repositories and content trees, pre-provision hardened runners, generate per-unit CycloneDX 1.6 (or 1.5/1.7) JSON SBOMs, and verify results offline.

`dircue` stays strictly read-only, offline, deterministic, and non-executing. It profiles source trees, inventories generation targets, proposes inert routes, compares saved snapshots, and audits attached package reports. Tool selection, isolated build execution, SBOM assembly, signing, caching, and policy enforcement live in caller tooling outside `dircue`.

For cross-commit reuse, fingerprint caching, and multi-generator assembly on pull requests, see the companion guide [INCREMENTAL_SBOM_HARMONIZATION.md](INCREMENTAL_SBOM_HARMONIZATION.md).

---

## Quickstart: Worked End-to-End Example

Both strategy guides share one committed synthetic repository at [`docs/examples/sbom-pipeline/fixtures/polyglot-demo/`](../examples/sbom-pipeline/fixtures/polyglot-demo/):

```text
polyglot-demo/
├── cmd/orders/        (Go module: go.mod + go.sum + main.go -> github.com/google/uuid v1.6.0)
├── services/api/      (Maven POM: pom.xml -> com.fasterxml.jackson.core:jackson-databind:2.18.2)
└── web/               (npm app: package.json + package-lock.json -> chalk 5.3.0)
```

Copy `polyglot-demo/` into a standalone Git repository and commit it (or pass `--source directory` for a quick local tryout), then run the full pipeline from snapshot to offline verification:

```sh
# 1. Resolve the commit once and capture one authoritative snapshot outside the checkout
REV="$(git -C /tmp/polyglot-demo rev-parse HEAD)"
dircue snapshot --source git --rev "$REV" \
  --resolution-units --targets --content --artifacts --projects --lockfiles \
  --namespace 'npm:@example/*' \
  --json /tmp/polyglot-demo > base-snapshot.json

# 2. Generate inert unit-level route proposals from the saved snapshot
dircue map route \
  --descriptor docs/examples/sbom-pipeline/descriptors/all-tiers.json \
  --json base-snapshot.json > routes.json

# 3. Run the reference orchestrator (static-only by default; opt into Go resolver + cache)
python3 docs/examples/sbom-pipeline/orchestrate.py \
  --tool syft \
  --tool cyclonedx-gomod \
  --sdk go \
  --cache-dir ../sbom-cache \
  --freshness-bucket 2026-W52 \
  --name orders-platform \
  --out ../sbom-base \
  /tmp/polyglot-demo
```

What happens in step 3:
- `cmd/orders` routes to `cyclonedx-gomod` (non-executing Go module resolver, emitting CycloneDX 1.6 with `-noserial -notimestamp`).
- `web` has a current `package-lock.json`, so static inspection via `syft` (`--base-path {source}`) runs first without invoking `npm install`.
- `services/api` has no Java SDK and `--allow-build-execution` is off, so `cyclonedx-maven-plugin` and `cdxgen` are skipped with explicit gaps, and `syft` runs as a disclosed static fallback. (Passing `--spec-version 1.7 --tool osv-scanner` runs `osv-scanner` to resolve Maven transitive dependencies over HTTP with zero Java/Maven installed; see [Tier 1.5](#tier-15-non-executing-resolvers-osv-scanner-281-and-cyclonedx-gomod-1120).)
- The orchestrator audits every unit report individually via `dircue reconcile`, writes one SBOM per unit under `../sbom-base/subjects/`, writes the isolated combined document at `../sbom-base/merged.cdx.json`, audits those exact delivered bytes against `../sbom-base/snapshot.json`, populates `../sbom-cache` for every unit with a `complete` fingerprint, and emits a hash-checked portable `../sbom-base/bundle.json`.

You can discard `polyglot-demo` completely and still replay the audit offline from the saved bundle:

```sh
dircue reconcile ../sbom-base/snapshot.json \
  --attach cyclonedx-json=../sbom-base/merged.cdx.json \
  --bindings ../sbom-base/bindings.json \
  --json > ../reconciliation.json
```

---

## Core Evidence Model

Before wiring up generators, establish two design rules in your caller pipeline.

### Four linked records outside `dircue`

Keep immutable, content-addressed files with strictly relative paths inside a portable bundle. Never embed local machine paths, raw `stderr`, wall-clock timestamps, or elapsed timings inside deterministic SBOMs or handoff indices.

| Record | Contents and purpose |
| --- | --- |
| **Selection** | Exact Git commit/tree ID, `snapshot.json` SHA-256, observer versions, limits, omissions, `--selection-sha256`, and required target set. |
| **Generation** | Subject (`unit_id` or `target_id`), `member_id`, `scope`, `framework`/`runtime`, `context_sha256`, generator version/image digest, exact expanded `argv`, exit code, and raw report SHA-256. Keep credentials outside this record. |
| **Transformation** | Deterministic mapping from each delivered `bom-ref` back to its originating subject, raw report digest, local `bom-ref`, and any fields not carried (such as top-level `annotations` or `vulnerabilities`). |
| **Delivery** | Delivered SBOM byte digest, reconciled `bindings.json`, independent inventory and dependency-graph coverage claims per subject, unresolved gaps, and separate downstream analysis receipts. |

### Four distinct identities

Do not collapse distinct identity axes into one string:
1. **Declaration key:** answers whether two manifest requirements are comparable (e.g., Maven `group:artifact`).
2. **Qualified package variant:** distinguishes build/platform variants (`type`, `classifier`, Debian/RPM `arch`, `distro`, `epoch`, Go `goos`/`goarch`).
3. **Scoped graph occurrence:** identifies *which* unit, configuration, and root selected a package and what it reaches. Two services sharing `lib@1.0.0` can resolve different transitive children; never merge graph vertices across units by PURL.
4. **Artifact byte digest:** identifies exact file bytes (SHA-256 of a `.jar`, `.whl`, `.nupkg`, or report file).

### Spec version interoperability

Recommend **CycloneDX 1.6 JSON** as the default deliverable unless every downstream consumer in your pipeline is verified to accept **1.7**. Some vulnerability analyzers reject 1.7 or ignore components without a PURL. Never silently relabel a 1.7 document as 1.6 or 1.5; either enforce `specVersion <= target` before accepting a generator's output or run an explicit schema conversion (`cyclonedx convert`).

---

## 1. Runner and Container Image Pre-Provisioning Blueprint

Stateless AppSec runners fail unpredictably when they download compilers, plugins, or generators on the fly. Pin every binary and container image by digest ahead of time.

### Core open-source tools (verified releases)

| Tool | Pinned release | Role | Execution risk |
| --- | --- | --- | --- |
| `dircue` | `2.0.0` | Offline profiling, target inventory, snapshot comparison, report reconciliation | Read-only, offline, zero execution |
| `syft` | `1.58.0` | Tier 1 static/lockfile inspection and Tier 3 archive/binary/OCI scanning | Read-only filesystem inspection |
| `osv-scanner` | `2.8.1` | Tier 1.5 non-executing Maven POM transitive resolver (`osv-scalibr` `pomxmlnet`) | No build execution; outbound HTTP (guard against SSRF) |
| `cyclonedx-gomod` | `1.12.0` | Tier 1.5 Go module graph resolution | Runs `go list`/`go mod`; no `go generate` |
| `cyclonedx-maven-plugin` | `2.9.3` | Tier 2 native Maven reactor graph generation | Runs Maven lifecycle and plugins |
| `cyclonedx-gradle-plugin` | `3.6.1` | Tier 2 native Gradle graph generation (via pinned init script) | Evaluates Gradle build scripts |
| `dotnet-CycloneDX` | `6.3.2` | Tier 2 native .NET solution/project SBOM generation | Runs NuGet restore / MSBuild evaluation |
| `cdxgen` | `13.12.0` | Tier 2 polyglot build-aware fallback | Installs dependencies by default unless `--no-install-deps` |
| `cargo-cyclonedx` | `0.5.10` | Tier 2 Rust Cargo workspace SBOM (`cargo cyclonedx`) | Reads `Cargo.lock` / runs `cargo metadata` |
| `cyclonedx-cli` | `0.33.1` | Format conversion (`convert`), schema validation (`validate`), hierarchical merge | Offline utility |

Verify `dircue` release downloads with GitHub SLSA provenance (`gh attestation verify`) and keyless Sigstore signatures on `SHA256SUMS` (`cosign verify-blob`) using the exact verification commands in [README.md](../../README.md#install).

### Language toolchains mapped to `dircue` `environments` evidence

Use `profile.environments` in `snapshot.json` to map what your runner fleet needs installed versus where static inspection suffices:

| `environments` signal | Pre-installed SDKs on build runners | Notes |
| --- | --- | --- |
| Java / Maven / Gradle | Temurin JDK 17, 21, and 25 + Maven 3.9+ / Gradle 8+ | Pre-warm `cyclonedx-maven-plugin:2.9.3` and `cyclonedx-gradle-plugin:3.6.1` in an immutable read-only local repository cache. |
| .NET (`global.json`, `TargetFramework`) | .NET SDK 8.0, 9.0, and 10.0 + `dotnet-CycloneDX` | Match `global.json` major version; preserve separate SBOMs per target framework and runtime identifier (RID). |
| Node.js (`engines.node`, `packageManager`) | Node.js LTS (22/24) + Corepack (`pnpm`, `yarn`) | Prefer static lockfile scanning before invoking any Node package manager. |
| Go (`go.mod` toolchain) | Go 1.24+ / 1.26+ + `cyclonedx-gomod` | `go.sum` is a checksum record, not a resolved module graph. |
| Python (`requires-python`, `.python-version`) | Python 3.12+ / 3.14 + `uv` | Python 3.10 has reached end of life. Prefer `uv.lock` / `poetry.lock` / `pylock.toml` static scanning over executing `setup.py`. |
| Rust (`rust-toolchain.toml`) | Stable `rustup` toolchain + `cargo-cyclonedx` | `Cargo.lock` covers locked workspaces statically; run `cargo cyclonedx` for full metadata. |

### Hardened two-stage container recipe

Separate read-only profiling and static scanning from build execution. Whenever build-aware generation is explicitly authorized for a repository, split dependency acquisition from project execution into two isolated container stages:

```dockerfile
# syntax=docker/dockerfile:1.10
# Stage A: immutable base with digest-pinned tools (replace digests from your internal mirror)
FROM debian:bookworm-slim@sha256:0000000000000000000000000000000000000000000000000000000000000000 AS runner-base
RUN useradd --create-home --uid 10001 sbom
COPY --chmod=0755 dircue syft osv-scanner cyclonedx-gomod /usr/local/bin/
USER sbom
WORKDIR /work
```

Run build-aware generation in two isolated invocations against a materialized export of the exact Git tree (`git read-tree <tree> && git checkout-index --all --force`, never a dirty working directory):

```sh
# Phase 1 (prefetch, allowlisted egress only, no project code execution where supported):
# Fetch dependencies into a disposable per-run cache volume using a proxy that blocks
# internal metadata services and private hosts outside your approved artifact mirrors.
docker run --rm \
  --read-only --tmpfs /tmp:rw,noexec,nosuid,size=512m \
  -v "$EXPORT_TREE:/src:ro" \
  -v "$RUN_CACHE:/cache:rw" \
  --memory=4g --cpus=2 \
  "$PREFETCH_IMAGE@$DIGEST" ...

# Phase 2 (build/resolve, zero network egress, read-only source, disposable scratch overlay,
# zero ambient credentials in env):
docker run --rm \
  --network=none \
  --read-only --tmpfs /tmp:rw,nosuid,size=1g \
  -v "$EXPORT_TREE:/src:ro" \
  -v "$RUN_CACHE:/cache:ro" \
  -v "$OUT_DIR:/out:rw" \
  --memory=4g --cpus=2 \
  "$BUILD_IMAGE@$DIGEST" ...
```

### Private registries, namespaces, and execution authorization

Inspect `profile.registries.configurations[].declarations[].endpoint` and `map.resolution_units.units[].namespace_evidence` before scheduling builds:
- `dircue` reports endpoint status on `declarations[].endpoint.status` (such as `"origin"` or an unresolved/variable reference), not on `declarations[].status`. An observed origin alone does not prove a feed is private or reachable; compare against your allowlist of public registries, and treat unreadable or variable-interpolated endpoints as potentially private.
- `dircue` withholds credentials from all profile, map, snapshot, and comparison outputs. Never place tokens in descriptors, context files, or `bundle.json`.
- Default every runner to **static-only / non-executing**. Require explicit authorization before running build-aware tools, especially when `units[].conditions` reports execution risks such as `npm_lifecycle_script`, `maven_extension_uninspected`, or `gradle_build_logic_unresolved`.

---

## 2. Stage 1: One-Shot Pre-Flight Profiling (`dircue snapshot`)

Always profile from a pinned Git commit (`--source git --rev <full-SHA>`) or tree (`--tree <tree-OID>`). Directory mode is non-atomic and sets `selection.ancestor_inputs_uninspected: true` because files above the scan root are not inspected.

```sh
dircue snapshot --source git --rev "$REV" \
  --resolution-units --targets --content --artifacts --projects --lockfiles \
  --namespace 'maven:com.example.*' \
  --namespace 'npm:@example/*' \
  --selection-sha256 "$SELECTION_SHA256" \
  --context-file contexts.json \
  --json /path/to/checkout > ../snapshot.json
```

> **Namespace syntax note:** npm scopes require a wildcard and shell quoting (`--namespace 'npm:@example/*'`). Passing a bare scope like `npm:@example` exits `1`. See [NAMESPACES.md](../NAMESPACES.md).

### Content-shape triage and overflow handling

Inspect these fields in `snapshot.json` before dispatching generators:
- `map.resolution_units`: check `inventory_complete`, `units[]` (note `units[].root` is the unit directory; `omitted_manifests` is present only when nonzero), and `unassigned[]` (orphan lockfiles and unmodeled manifests such as `vcpkg.json` or `conanfile.txt`).
- `targets`: check `coverage.enumeration`, `coverage.identity`, `coverage.inspection`, `coverage.omitted`, and `entries[]`.
- `content.overflow`: `snapshot --content` bounds its path accumulator at 100,000 files and 32 MiB of path text. When `content.overflow` is `true`, stream aggregate counts and heavy directories without memory growth, then narrow work with bounded `map scope`:

```sh
# Stream aggregate totals above the snapshot path cap
dircue analyze content --source git --rev "$REV" --tree-size 100000 --top 20 --json /path/to/checkout

# Narrow to one subtree or Visual Studio solution at the repository root
dircue map scope --source git --rev "$REV" --subtree services/api --json /path/to/checkout
```

Remember that narrowing a Git scan to a subdirectory sets `git_subtree_ancestor_inputs_uninspected` on affected units and keeps their version comparisons `indeterminate` in `reconcile`. Prefer scanning from the repository root and disabling unrelated observers (such as `--metrics`) before shrinking the root.

### Distinguishing complete enumeration from bounded inspection (the 40-JAR example)

A repository containing 40 loose `.jar` files and no build manifest needs no synthetic project. With default `--targets` limits (4,096 rows, 32 MiB admitted hash bytes, 32 metadata inspection slots):
- If all 40 JARs fit within the 32 MiB hash budget, `targets.coverage.enumeration` is `"complete"`, `targets.coverage.identity` is `"complete"`, `targets.coverage.omitted` is `0`, and `targets.coverage.inspection` is `"partial"` (because 8 JARs exceeded the 32-slot metadata inspection budget). You know **every** JAR path and exact SHA-256 and can scan all 40 directly.
- By contrast, if `--target-rows 10` or the 32 MiB hash budget binds, `targets.coverage.omitted > 0` or `targets.coverage.identity == "partial"`. That is a genuinely incomplete inventory and must stay `incomplete` in downstream `compositions`.

---

## 3. Stage 2: Security-First Tiered Generation

No single OSS generator is best across every ecosystem and content shape. Follow a strict security-first ladder per resolution unit:

1. **Tier 1 (Verified lockfile / static scan):** When a unit has a current, matching lockfile (for example `package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`, `Cargo.lock`, `uv.lock`, `poetry.lock`, `packages.lock.json`, `composer.lock`, checked against `profile.lockfiles.contexts[]`), scan statically first with `syft`. Never invoke `npm install` or build scripts when a verified lockfile already answers the graph.
2. **Tier 1.5 (Non-executing resolvers):** When no complete lockfile exists (such as Maven `pom.xml`, or Go modules where `go.sum` is only a checksum log), prefer a resolver that computes transitive dependencies without executing project build code.
3. **Tier 2 (Authorized isolated builds):** Run native build-tool plugins (`cyclonedx-maven-plugin`, `cyclonedx-gradle-plugin`, `dotnet-CycloneDX`, `cargo cyclonedx`) or `cdxgen` **only** when explicitly authorized on an isolated runner with the required SDK and approved feed access.
4. **Tier 3 (Standalone targets):** Scan loose `.jar`/`.war`/`.ear`/`.whl`/`.nupkg`/binaries/archives/OCI layouts directly from `targets.entries[]`.

### Using `dircue map route --descriptor`

`dircue map route --descriptor FILE snapshot.json --json` validates the descriptor and emits inert proposals under `proposals[]` (every proposal has `executable: false`). Each proposal carries `unit_id`, `unit_root` (matching `map.resolution_units.units[].root`), `state`, `reasons`, `prerequisites[]`, and literal `argv` containing `{source}`, `{unit_root}`, and `{report}` placeholders that the caller expands against an exported copy of the profiled Git tree.

Understand the proposal states:
- `proposed`: every prerequisite in the descriptor was established from the saved snapshot.
- `unknown`: at least one prerequisite could not be established offline (for example `external_inputs` for resolvers/builds, or `tool_available`, which `dircue` never probes on the host). Do not list `tool_available` in descriptors if you want static routes to report `proposed`; otherwise, your caller must explicitly verify tool availability and settle `unknown` prerequisites.
- `blocked`: `dircue` observed a concrete local gap (such as an incomplete unit or missing local member).
- `not_applicable`: the descriptor does not cover this unit's ecosystem.

Keep overlapping proposals visible in caller accounting. Always verify `routes.report_sha256` and `routes.descriptor_sha256` against the exact bytes on disk.

### Tier 1: Static and lockfile scanning (`syft` 1.58.0)

```sh
syft scan "dir:$EXPORT_TREE/$UNIT_ROOT" \
  --base-path "$EXPORT_TREE" \
  --exclude "./nested-unit/**" \
  -o "cyclonedx-json@1.6=$REPORT_PATH"
```

Key operational details verified against `syft 1.58.0`:
- Always pass `--base-path "$EXPORT_TREE"` so Syft reports repository-relative locations (e.g., `/web/package-lock.json`) instead of stripping the directory prefix to `/package-lock.json`, and refuses symlink escapes above the repository root.
- Always pass `--exclude` for nested resolution units inside the same directory tree so a root scan does not double-count child projects.
- Pin `@1.6` explicitly (`cyclonedx-json@1.6=...`). Syft writes locations in `syft:location:N:path` properties rather than `evidence.occurrences`, and emits a random `serialNumber` and current `timestamp` on every run. Either normalize locations and strip volatile fields in your wrapper, or attach `--attach syft-json=...` directly when reconciling with `dircue`.

### Tier 1.5: Non-executing resolvers (`osv-scanner` 2.8.1 and `cyclonedx-gomod` 1.12.0)

#### Maven without Java or `mvn` (`osv-scanner` 2.8.1)

`osv-scanner` embeds Google's `osv-scalibr` (`pomxmlnet` / `transitivedependency/pomxml` enricher), which resolves Maven parent POMs, BOM imports, and transitive dependencies over HTTP without installing a JDK or executing Maven plugins:

```sh
osv-scanner scan source \
  --lockfile "$EXPORT_TREE/$UNIT_ROOT/pom.xml" \
  --format=cyclonedx-1 \
  --all-packages \
  --no-call-analysis=all \
  --data-source=deps.dev \
  --output-file "$REPORT_PATH"
```

Five empirical quirks verified on `osv-scanner 2.8.1` (handled automatically in `orchestrate.py` and `sbom_slices.py`):
1. **Exit code `1` is normal when vulnerabilities are found.** Check whether `--output-file` was written rather than rejecting exit `1` as a failure.
2. **Emits CycloneDX `1.7` flat inventory (`dependencies` omitted).** It resolves transitive packages accurately (`jackson-databind` -> `jackson-annotations` + `jackson-core` on `polyglot-demo`), but does not emit a dependency graph (`graph` stays `unknown`/`incomplete`). Do not silently relabel 1.7 output as 1.6; convert explicitly via `cyclonedx convert` if downstream requires 1.6.
3. **Host path prefix without leading slash.** `osv-scanner` writes `evidence.occurrences[].location` as an absolute path minus the leading `/` (e.g., `tmp/export/services/api/pom.xml`). Rebase against `checkout.lstrip("/") + "/"` to recover `services/api/pom.xml`.
4. **Maven `group:artifact` packed into `component.name`.** `osv-scanner` omits `component.group` and writes `"name": "group:artifact"`. Split into `group` and `name` when the `pkg:maven/` PURL agrees so `dircue reconcile` matches cleanly instead of flagging an identity conflict.
5. **Outbound HTTP / SSRF risk on untrusted POMs.** Untrusted `pom.xml` files can declare arbitrary `<repositories>` URLs. Always prefer `--data-source=deps.dev` (or point `--maven-registry` at your internal Maven Central mirror) and route outbound traffic through an allowlisted egress proxy that blocks private RFC1918 and cloud metadata addresses.

#### Go modules (`cyclonedx-gomod` 1.12.0)

```sh
cyclonedx-gomod mod \
  -json -output-version 1.6 \
  -noserial -notimestamp \
  -std=false -test=false \
  -output "$REPORT_PATH" \
  "$EXPORT_TREE/$UNIT_ROOT"
```

Pass `-noserial -notimestamp` for reproducible exports. For multi-module `go.work` workspaces, invoke `cyclonedx-gomod mod` separately for each module directory rather than scanning only the workspace root. Note that `cyclonedx-gomod` emits no `evidence.occurrences`; bind it explicitly via `root_ref_sha256` and `member_id` for `dircue reconcile`.

### Tier 2: Verified ecosystem recipes (isolated builds)

Use these exact verified invocations inside an isolated runner after explicit authorization:

- **Maven multi-module reactor (`cyclonedx-maven-plugin` 2.9.3):**
  ```sh
  mvn --batch-mode --offline \
    --file "$EXPORT_TREE/$UNIT_ROOT/pom.xml" \
    org.cyclonedx:cyclonedx-maven-plugin:2.9.3:makeAggregateBom \
    -DoutputFormat=json \
    -DoutputDirectory="$REPORT_DIR" \
    -DoutputName=bom \
    -DschemaVersion=1.6 \
    -DincludeCompileScope=true \
    -DincludeRuntimeScope=true \
    -DincludeProvidedScope=false \
    -DincludeTestScope=false \
    -DincludeSystemScope=false \
    -DoutputReactorProjects=false \
    -Dcyclonedx.skipAttach=true
  ```
  Pass `-DoutputDirectory` and `-DoutputName` separately (`outputName` is a filename stem; the plugin appends `.json`). Set `-DincludeProvidedScope=false` explicitly for runtime SBOMs because `provided` defaults to `true`, and pin `-DschemaVersion=1.6` because recent versions default to `1.7`. Record active profiles (`-P ...`) in `context_sha256`. Compare reactor output against built `.jar`/`.war`/`.ear` artifacts to catch shaded or relocated dependencies.

- **Gradle (`cyclonedx-gradle-plugin` 3.6.1 via pinned init script):**
  Gradle has no built-in `--output` flag and target repositories rarely declare the CycloneDX plugin. Apply it non-invasively using [`descriptors/cyclonedx-init.gradle`](../examples/sbom-pipeline/descriptors/cyclonedx-init.gradle):
  ```sh
  gradle --no-daemon --offline \
    --project-dir "$EXPORT_TREE/$UNIT_ROOT" \
    --init-script docs/examples/sbom-pipeline/descriptors/cyclonedx-init.gradle \
    -PcyclonedxOutput="$REPORT_PATH" \
    cyclonedxBom
  ```
  Emit one SBOM per Gradle configuration cohort (`runtimeClasspath` vs. `testRuntimeClasspath`) and bind each configuration in `context_sha256`.

- **.NET (`dotnet-CycloneDX` 6.3.2):**
  Pass the actual `.sln` or `.csproj` file, **not** a directory (directory mode only searches legacy `packages.config` and misses SDK-style projects!):
  ```sh
  dotnet restore --locked-mode "$EXPORT_TREE/$UNIT_ROOT/App.csproj"
  dotnet-CycloneDX "$EXPORT_TREE/$UNIT_ROOT/App.csproj" \
    -o "$REPORT_DIR" -fn bom.json -F Json \
    --set-type application
  ```
  For multi-targeted projects (`<TargetFrameworks>net8.0;net9.0</TargetFrameworks>`) or runtime-specific publishes (`linux-x64`, `win-x64`), generate and store **one SBOM per `(framework, runtime)` pair** and bind each with `framework` and `runtime` in `bindings.json`.

- **Polyglot fallback (`cdxgen` 13.12.0):**
  Always pass `--no-recurse` (prevents double-counting nested units) and explicitly choose `--no-install-deps` (static/locked mode) or `--install-deps` (isolated build mode only):
  ```sh
  cdxgen --no-recurse --no-install-deps --fail-on-error \
    --spec-version 1.6 --output "$REPORT_PATH" \
    "$EXPORT_TREE/$UNIT_ROOT"
  ```
  Because `cdxgen` silently falls back to flat manifest reading when a build fails, treat its graph coverage conservatively unless verified by `dircue reconcile`.

- **Node.js, Python, and Rust no-exec vs. build commands:**
  - Node.js (when lockfile is absent and build is authorized): `npm ci --ignore-scripts` (or `npm install --package-lock-only --ignore-scripts`) before scanning with `syft` or `cdxgen --no-install-deps`.
  - Python: prefer static `syft` on `uv.lock`/`poetry.lock`/`pylock.toml`; if lockfile is absent, resolve in an isolated container via `uv lock` before scanning.
  - Rust: `cargo cyclonedx --format json --spec-version 1.6 --manifest-path "$EXPORT_TREE/$UNIT_ROOT/Cargo.toml"` (from `cargo-cyclonedx` 0.5.10).

### Tier 3: Standalone artifacts, archives, containers, and unassigned inputs

Process `targets.entries[]` after resolution units, ordered shallowest-first by `parent_archive` depth:
- **Owned manifests:** mark covered by their owning resolution unit **only if** that unit succeeded or was explicitly excluded by caller policy. If the owning unit failed, leave the manifest `unresolved`.
- **Nested archive members (`parent_archive` set):** mark covered by the enclosing archive **only if** the parent archive succeeded **and** had `membership == "complete"`. If the parent archive failed or had `partial`/`unknown` membership, mark nested entries `unresolved`.
- **Loose binaries, JARs, WARs, EARs, wheels, archives, OCI layouts:** scan directly with `syft scan file:...` (or `oci-dir:...`). Opaque archives (`membership == "unknown"`) keep `inventory: "unknown"` rather than `"complete"`.
- **Container definitions (`Dockerfile`, `Containerfile`):** `dircue` always sets `context_coverage: "unknown"` because `COPY`/`ADD` inputs, `.dockerignore` rules, and external build args are not evaluated. Keep container definitions `unresolved` until a built image is scanned separately.
- **Unassigned manifests (`unassigned[]`):** retain as `unresolved` even when `--target-rows` caps the target list.

### Scopes and multi-configuration policy

- Decide explicitly per lane whether you emit `runtime` (excluding `test`, `devDependencies`, `dev-dependencies`, `build-dependencies`) or `all` dependencies, and pass matching `scope` values in `bindings.json`.
- For multi-framework (.NET), multi-profile (Maven), or multi-configuration (Gradle) projects, emit **one SBOM per configuration** rather than collapsing incompatible graphs into one flat list.

---

## 4. Stage 3: Portable Handoff and Fingerprint Caching

Store **one SBOM per subject** (unit or standalone target, per configuration) under `subjects/` alongside the untouched raw reports in `reports/`, `snapshot.json`, `bindings.json`, and a hash-checked `bundle.json` containing strictly relative paths.

Whenever a unit has `fingerprint.status == "complete"`, `coverage.local_membership == "complete"`, `coverage.local_inputs == "complete"`, `selection.ancestor_inputs_uninspected == false`, and no `-SNAPSHOT` moving versions, store its verified per-unit SBOM in a content-addressed cache keyed by:

```text
SHA-256(
  unit_id + fingerprint.digest + fingerprint.rule_set + adapter_version
  + tool + tool_digest + normalized_argv + scope + framework + runtime
  + context_sha256 + freshness_bucket
)
```

This lets any subsequent PR or branch reuse unchanged units without repeating generation. See [INCREMENTAL_SBOM_HARMONIZATION.md](INCREMENTAL_SBOM_HARMONIZATION.md) for the full cache and incremental update protocol.

---

## 5. Stage 4: Isolated Assembly, Offline Verification, Signing, and Benchmarking

### Keep unit graphs isolated when assembling a combined SBOM

Prefer keeping one SBOM per unit as your primary artifact. If a downstream consumer requires one repository-wide CycloneDX file:
- **Never deduplicate or merge graph nodes across units by PURL.** If Service A resolves `lib@1.0.0 -> x@2.0.0` and Service B resolves `lib@1.0.0 -> x@1.0.0`, merging `lib` into one vertex fabricates false reachability (`Service A -> x@1.0.0` and `Service B -> x@2.0.0`).
- Prefix every unit's internal `bom-ref`s deterministically from the unit's canonical subject key (`{unit_id};scope={scope}[;framework=...][;runtime=...]#<local-ref>`), never from volatile report hashes that change with timestamps or `serialNumber`s.
- Attach a repository-level `metadata.component` root depending on each unit root. If you use `cyclonedx-cli merge`, use `--hierarchical` with `--name`, `--version`, and a root component in every input; `cyclonedx-cli`'s default flat merge does **not** remap colliding `bom-ref`s.
- Preserve `services`, `provides`, nested `components`, `scope`, `licenses`, `cpe`, OS qualifiers (`arch`, `distro`, `epoch`), and conflicting hashes. Explicitly record any unsupported top-level sections (such as `annotations` or `vulnerabilities`) as `not-carried`.

### Validate generator outputs and default completeness to `unknown`

Never trust exit code `0` alone:
1. Reject empty output, files above 16 MiB, malformed JSON, nesting above 100 levels, unsupported `specVersion`, `specVersion` newer than your target output version, invalid version-specific component `type` or `compositions[].aggregate` values, duplicate or empty `bom-ref`s, duplicate dependency entries, and dangling `dependsOn`/`provides` targets.
2. Validate that reported file locations match the subject (rebasing `syft:location:N:path` and rejecting `..` traversals, foreign unit manifests, or unowned paths; note a lockfile in the same directory belongs to a unit, while a standalone file matches only itself or nested archive members).
3. Handle genuinely dependency-free projects cleanly: zero components is valid when `dircue` confirms zero declared dependencies, whereas zero components for a project with declared dependencies fails with `empty_components`.
4. **Start every claim at `unknown`, never `complete`.** Promote a unit to `complete` only when the caller vouches for full resolution, the report itself makes no `incomplete`/`unknown` composition claim, all nodes are reachable with recorded leaf entries, no prerequisite or execution gap exists, and `dircue reconcile` finds zero missing, conflicting, or undecided declarations. Assess component inventory and dependency relationships independently.

### Offline verification (`dircue reconcile`)

Audit **both** each per-unit slice (batched within `dircue`'s 32-report per-invocation limit) and the exact final delivered `merged.cdx.json` bytes:

```sh
# Audit CycloneDX output (and optionally native syft-json for full Syft file locations)
dircue reconcile ../sbom-base/snapshot.json \
  --attach cyclonedx-json=../sbom-base/merged.cdx.json \
  --bindings ../sbom-base/bindings.json \
  --max-components 100000 --max-edges 250000 --max-visits 1000000 --max-rows 65536 \
  --json > ../reconciliation.json

# Native Syft JSON carries file locations directly when CycloneDX output omits them
dircue reconcile ../sbom-base/snapshot.json \
  --attach syft-json=../web.syft.json \
  --bindings ../syft-bindings.json \
  --json > ../reconciliation-syft.json
```

Pay attention to `dircue reconcile`'s default bounds on large repositories (see [RECONCILE.md](../RECONCILE.md)):
- **Attachment limits:** at most `32` reports per invocation, `16 MiB` per report, `64 MiB` aggregate attachment bytes, and `1,024` bindings. Batch per-unit audits above 32 reports and binary-split if row or component budgets bind.
- **Work limits:** defaults are `25,000` components and `8,192` result rows (a 100-project repository with 5,100 components can hit the default row cap). Raise `--max-components`, `--max-edges`, `--max-visits`, and `--max-rows` explicitly for large repositories, and check `omitted_rows`/`omitted_components`/`omitted_edges`/`omitted_traversals` before treating an audit as complete.
- **Reading comparison rows:** each row under `reports[].comparisons[]` reports `presence` (`present`, `absent`, `unknown`), `attribution` (`attributed`, `unattributed`, `ambiguous`), `direct_edge` (`direct`, `transitive_only`, `unreachable`, `unknown`), and `status` (`supported_match`, `version_conflict`, `missing_from_report`, `scope_excluded`, `indeterminate`, `not_direct`). For example, unresolved Gradle build logic (`gradle_build_logic_unresolved` in the snapshot) surfaces as `unevaluated_resolution_conditions` in reconciliation. Treat any `missing_from_report` or `version_conflict` as a hard gate preventing `complete`.

### Signing and attesting delivered SBOMs

Sign each delivered SBOM (or per-unit SBOM) and bind its SHA-256 to the exact Git tree OID, `snapshot.json` SHA-256, and pinned generator image digest using keyless Sigstore (`cosign sign-blob`) or in-toto attestations (`cosign attest --type cyclonedx`). Never apply a raw producer signature to a transformed or re-serialized document; sign the final verified bytes after `dircue reconcile` succeeds.

### Measuring real generator accuracy

Do not guess which generator performs best on your repositories. Before locking in your runner rankings, run an evaluation harness on a fixed set of representative repositories comparing each candidate generator against each package manager's own authoritative ground truth:

| Ecosystem | Authoritative package-manager ground truth |
| --- | --- |
| Maven | `mvn dependency:tree -DoutputType=json` (or `dot`) |
| npm | `npm ls --all --json` |
| .NET / NuGet | `dotnet list package --include-transitive --format json` |
| Go | `go list -m -json all` |
| Cargo | `cargo metadata --format-version 1` |

Measure missed packages, extra packages, direct-edge accuracy, runtime, and failure modes per generator version, and re-run that benchmark whenever upgrading a pinned generator image.

---

## 6. Runnable Reference Orchestrator and Real Tool Captures

The self-contained, zero-dependency Python reference implementation and offline CI test suite live in [`docs/examples/sbom-pipeline/`](../examples/sbom-pipeline/):

- [`orchestrate.py`](../examples/sbom-pipeline/orchestrate.py): CLI and library implementing Stages 1 to 4, exact Git tree export (`CommandRunner`), default static-only execution, `osv-scanner` Tier 1.5 resolution, optional `--cache-dir` fingerprint caching, per-candidate accounting, and portable hash-checked `bundle.json` export.
- [`sbom_slices.py`](../examples/sbom-pipeline/sbom_slices.py): whole-unit `Slice` model, CycloneDX 1.5/1.6/1.7 validation, `FingerprintCache`, batched `dircue reconcile` auditing, and isolated document assembly.
- [`descriptors/`](../examples/sbom-pipeline/descriptors/all-tiers.json): `tier1-syft.json`, `tier2-build-aware.json`, `all-tiers.json`, and `cyclonedx-init.gradle`.
- [`pinned-outputs/`](../examples/sbom-pipeline/pinned-outputs/provenance.json): genuine, schema-verified tool captures generated directly from [`fixtures/polyglot-demo/`](../examples/sbom-pipeline/fixtures/polyglot-demo/) by `cyclonedx-gomod` v1.12.0 (CycloneDX 1.5), `syft` v1.58.0 (CycloneDX 1.6), and `osv-scanner` v2.8.1 (CycloneDX 1.7), plus a non-duplicated hash-pinned reference to [`tests/syft-oracle/fixtures/multi.syft.json`](../../tests/syft-oracle/fixtures/multi.syft.json) (Syft JSON schema `16.1.10`).
- [`test_pipeline.py`](../examples/sbom-pipeline/test_pipeline.py): offline test suite exercising every routing rule, failure mode, real pinned output, CLI flow, and optional official CycloneDX JSON Schema validation (`CYCLONEDX_SCHEMAS=/path/to/schemas`).

Run the offline suite against any built `dircue` binary:

```sh
DIRCUE_CANDIDATE=/path/to/dircue python3 -m unittest discover -s docs/examples/sbom-pipeline -p 'test_*.py' -v
```

Omit `DIRCUE_CANDIDATE` to build `dircue` automatically from the current Go checkout.

## Related Documentation

- [Incremental SBOM Harmonization Guide](INCREMENTAL_SBOM_HARMONIZATION.md) (companion v2.0.0 guide)
- [One repository snapshot](../SNAPSHOT.md) · [Saved target inventory](../TARGETS.md) · [Offline report reconciliation](../RECONCILE.md)
- [Dependency inputs](../RESOLUTION.md) · [Package namespaces](../NAMESPACES.md) · [Scoped inputs](../SCOPED_INPUTS.md)
