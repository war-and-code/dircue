# CycloneDX SBOM Pipeline Strategy Guide (`dircue` v2.0.0)

This guide describes how to combine `dircue` v2.0.0 with open-source SBOM generators to profile arbitrary repositories and content trees, pre-provision hardened CI runners, control outbound data sharing, generate per-unit CycloneDX 1.6 (or 1.5/1.7) JSON SBOMs, and verify results offline.

`dircue` stays strictly read-only, offline, deterministic, and non-executing. It sends nothing over the network. Tool selection, outbound network authorization, isolated build execution, SBOM assembly, signing, caching, and policy enforcement live in caller tooling outside `dircue`.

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

Copy `polyglot-demo/` into a standalone Git repository outside this checkout and commit it:

```sh
cp -R docs/examples/sbom-pipeline/fixtures/polyglot-demo /tmp/polyglot-demo
git -C /tmp/polyglot-demo init -b main
git -C /tmp/polyglot-demo add -A
git -C /tmp/polyglot-demo commit -m "initial polyglot demo"
REV="$(git -C /tmp/polyglot-demo rev-parse HEAD)"
```

Run the reference orchestrator against that exact commit (keep the output and cache directories outside the checkout, and pass `--namespace` so internal package names are recognized consistently):

```sh
# Optional inspection: inspect the raw snapshot and inert routes directly
dircue snapshot --source git --rev "$REV" \
  --resolution-units --targets --content --artifacts --projects --lockfiles \
  --namespace 'npm:@example/*' \
  --json /tmp/polyglot-demo > /tmp/inspect-snapshot.json

dircue map route \
  --descriptor docs/examples/sbom-pipeline/descriptors/all-tiers.json \
  --json /tmp/inspect-snapshot.json > /tmp/inspect-routes.json

# Authoritative pipeline run: captures its own snapshot at $REV, routes, generates,
# reconciles every unit and the combined deliverable, and populates the unit cache.
python3 docs/examples/sbom-pipeline/orchestrate.py \
  --rev "$REV" \
  --namespace 'npm:@example/*' \
  --tool syft \
  --tool cyclonedx-gomod \
  --sdk go \
  --cache-dir /tmp/sbom-cache \
  --freshness-bucket 2026-W52 \
  --name orders-platform \
  --out /tmp/sbom-base \
  /tmp/polyglot-demo
```

Typical JSON summary on stdout:

```json
{
  "accounting": {
    "excluded_by_policy": 3,
    "handled": 3
  },
  "bundle": "/tmp/sbom-base/bundle.json",
  "coverage": "incomplete",
  "sbom": "/tmp/sbom-base/merged.cdx.json",
  "unresolved": []
}
```

Why `"coverage": "incomplete"` is **expected** here:
- `cmd/orders` routes to `cyclonedx-gomod` (bound with `scope: "all"` per Go reconciliation rules), producing a verified `complete` Go module graph (and writing one verified entry to `/tmp/sbom-cache`).
- `web` has a verified `package-lock.json`, so offline `syft` runs first (with Go execution and update checks disabled) without invoking `npm install`. Because Syft is a static scanner, `web` stays `unknown` (never falsely stamped `complete`).
- `services/api` has no `--tool cyclonedx-maven-plugin` or `--tool cdxgen` named on the CLI, so those tools are recorded as `skipped_tool_unavailable`, and `osv-scanner` is skipped unless network resolvers are explicitly authorized. `syft` runs as a disclosed static fallback (`inventory: "incomplete"` because stronger tools were unavailable).
- To resolve `services/api` transitive Maven dependencies without Java or Maven installed, add `--spec-version 1.7 --tool osv-scanner --allow-network-resolvers --osv-setup B` (note: Setup B contacts Maven Central directly without sending data to OSV.dev or deps.dev; see [Core open-source tools and what each tool sends](#core-open-source-tools-and-what-each-tool-sends) and [Maven without Java or `mvn`](#maven-without-java-or-mvn-osv-scanner-281) before enabling any outbound network resolver!).
- The orchestrator audits every unit report individually via `dircue reconcile`, writes one SBOM per unit under `/tmp/sbom-base/subjects/`, preserves untouched raw tool outputs in `/tmp/sbom-base/reports/`, writes the isolated combined document at `/tmp/sbom-base/merged.cdx.json`, re-audits those exact delivered bytes against `/tmp/sbom-base/snapshot.json`, and writes a hash-checked portable `/tmp/sbom-base/bundle.json`.

You can discard `/tmp/polyglot-demo` completely and still replay the final audit offline from the saved bundle:

```sh
dircue reconcile /tmp/sbom-base/snapshot.json \
  --attach cyclonedx-json=/tmp/sbom-base/merged.cdx.json \
  --bindings /tmp/sbom-base/bindings.json \
  --json > /tmp/reconciliation.json
```

---

## Core Evidence Model

Before wiring up generators, establish three design rules in your caller pipeline.

### Four linked records outside `dircue`

Keep immutable, content-addressed files with strictly relative paths inside a portable bundle, and require an **empty** destination directory for each generation so stale subject files from deleted projects never survive alongside a new index. Never embed local machine paths, raw `stderr`, wall-clock timestamps, or elapsed timings inside deterministic SBOMs or handoff indices.

| Record | Contents and purpose |
| --- | --- |
| **Selection** | Exact Git commit/tree ID, `snapshot.json` SHA-256, observer versions, limits, omissions, `--selection-sha256`, `--namespace` patterns, and required target/configuration set (`required_configurations`). |
| **Generation** | Subject (`unit_id` or `target_id`), `member_id`, `scope`, `framework`/`runtime`, unit and member `context_sha256` digests, `origin_snapshot_sha256`, `origin_source_tree`, `materialization_mode` (`raw-git-tree-blobs-v1`), `descriptor_tool_version`, composite verified `tool_digest` (executable plus wrapper code payloads), redacted normalized `argv` template, `osv_setup`, observed raw process `exit_code`, and raw report SHA-256 (`reports/<sha256>.json`). Keep credentials outside this record. |
| **Transformation** | Deterministic mapping from each delivered `bom-ref` back to its originating subject, raw report digest, local `bom-ref`, and any fields not carried (such as top-level `annotations`, `vulnerabilities`, or stripped `component_signature`). |
| **Delivery** | Delivered SBOM byte digest, reconciled `bindings.json`, independent inventory and dependency-graph coverage claims per subject, unresolved gaps, and separate downstream analysis receipts. |

### Four distinct identities

Do not collapse distinct identity axes into one string:
1. **Declaration key:** answers whether two manifest requirements are comparable (e.g., Maven `group:artifact`).
2. **Qualified package variant:** distinguishes build/platform variants (`type`, `classifier`, Debian/RPM `arch`, `distro`, `epoch`, Go `goos`/`goarch`).
3. **Scoped graph occurrence:** identifies *which* unit, configuration, and root selected a package and what it reaches. Two services sharing `lib@1.0.0` can resolve different transitive children; never merge graph vertices across units by PURL.
4. **Artifact byte digest:** identifies exact file bytes (SHA-256 of a `.jar`, `.whl`, `.nupkg`, or report file).

### Spec version interoperability

Recommend **CycloneDX 1.6 JSON** as the default deliverable unless every downstream consumer in your pipeline is verified to accept **1.7**. Some vulnerability analyzers reject 1.7 or ignore components without a PURL. Never silently relabel a 1.7 document as 1.6 or 1.5; either enforce `specVersion <= target` before accepting a generator's output (custom descriptors targeting `1.5`, such as `cyclonedx-json@1.5=`, are recognized directly via `descriptor_spec_versions`) or run an explicit schema conversion (`cyclonedx convert`). Always validate `--timestamp` as strict RFC 3339 (`YYYY-MM-DDTHH:MM:SSZ` or numeric offset) before generation begins.

---

## 1. Runner Pre-Provisioning, Isolation, and Outbound Data Control

Stateless CI runners fail unpredictably when they download compilers, plugins, or generators on the fly, and they can leak private package names or stored credentials when tools run with default settings. Pin every binary and container image by digest ahead of time, and treat **code execution**, **outbound network resolution**, and **private feed access** as three separate permissions.

### Core open-source tools and what each tool sends

`dircue` itself sends nothing over the network. Most SBOM generators contact outside services by default unless explicitly restricted. "Non-executing" does not mean "private": evaluate both execution risk and outbound data sharing for every tool.

| Tool | Pinned release | Role | Execution risk | Contacts by default / what is sent | How to limit it |
| --- | --- | --- | --- | --- | --- |
| `dircue` | `2.0.0` | Offline profiling, target inventory, snapshot comparison, report reconciliation | Zero execution | Nothing (100% offline) | Always offline |
| `syft` | `1.58.0` | Tier 1 static/lockfile inspection; Tier 3 archive/binary/OCI scan | Runs `go` on Go repos unless disabled | Update server (tool name/version); Go proxy/sumdb if `golang.use-packages-lib` is left on | `check-for-app-update: false`, `golang.use-packages-lib: false`, explicit `--config` |
| `osv-scanner` | `2.8.1` | Tier 1.5 non-executing Maven POM transitive resolver (`transitivedependency/pomxml`) | No build execution | OSV.dev, deps.dev, Maven Central, and every `<repositories>` URL in the POM (names, versions, ecosystems, hashes) | Choose Setup A/B/C/D below + egress firewall + empty `HOME` + explicit `--config` |
| `cyclonedx-gomod` | `1.12.0` | Tier 1.5 Go module graph resolution | Runs `go list`/`go mod`; no `go generate` | `proxy.golang.org` and `sum.golang.org` (module names/versions, including private modules unless excluded) | Set `GOPRIVATE` / `GONOSUMDB` or internal `GOPROXY` |
| `cyclonedx-maven-plugin` | `2.9.3` | Tier 2 native Maven reactor graph | Runs Maven lifecycle and plugins | Repositories in POM and Maven settings (package names/versions) | Separate Phase 1 prefetch; `--offline` in Phase 2 |
| `cyclonedx-gradle-plugin` | `3.6.1` | Tier 2 native Gradle graph (via pinned init script, Gradle 8.4+) | Evaluates Gradle build scripts | Repositories in build/settings (package names/versions) | Separate Phase 1 prefetch; `--offline` + `GRADLE_RO_DEP_CACHE` in Phase 2 |
| `dotnet-CycloneDX` | `6.3.2` | Tier 2 native .NET solution/project SBOM | Runs NuGet restore / MSBuild evaluation | Configured feeds on restore, plus `api.nuget.org` for packages missing from local cache even from other feeds | Locked restore in Phase 1; `--disable-package-restore` + `--network=none` in Phase 2 (`--url` overrides fallback) |
| `cdxgen` | `13.12.0` | Tier 2 polyglot build-aware fallback | Installs deps by default unless `--no-install-deps` | Registries on install; `central.sonatype.com` (SHA-1 hashes) for unidentified JARs | `--no-install-deps`, `SEARCH_MAVEN_ORG=false`, keep `FETCH_LICENSE` off |
| `cargo-cyclonedx` | `0.5.10` | Tier 2 Rust Cargo workspace SBOM (`cargo cyclonedx`) | Reads `Cargo.lock` / runs `cargo metadata` | crates.io if unlocked/uncached | Prefetch `Cargo.lock` in Phase 1; `--offline` in Phase 2 |
| `cyclonedx-cli` | `0.33.1` | Format conversion (`convert`), schema validation (`validate`), hierarchical merge | Offline utility | Nothing | Always offline |

> **Three sensitivity tiers for outbound package metadata:** Keep external traffic in proportion. **Public OSS packages** are not secret (though full lists reveal exact versions in use). **Internal private packages** can reveal internal product names and expose dependency-confusion targets if queried against public registries. **Licensed commercial vendor packages** disclose which commercial components an application uses. Every contacted service also observes the runner's egress IP address.

Verify `dircue` release downloads with GitHub SLSA provenance (`gh attestation verify`) and keyless Sigstore signatures on `SHA256SUMS` (`cosign verify-blob`) using the exact verification commands in [README.md](../../README.md#install).

### Language toolchains mapped to `dircue` `environments` evidence

Use `profile.environments` in `snapshot.json` to map what your build runners need installed versus where offline static inspection suffices:

| `environments` signal | Pre-installed SDKs on build runners | Notes |
| --- | --- | --- |
| Java / Maven / Gradle | Temurin JDK 17, 21, and 25 + Maven 3.9+ / Gradle 8.4+ | Pre-warm `cyclonedx-maven-plugin:2.9.3` and `cyclonedx-gradle-plugin:3.6.1` in an immutable read-only local cache. |
| .NET (`global.json`, `TargetFramework`) | .NET SDK 10.0 LTS and 11.0 (keep 8.0/9.0 only for legacy projects; both reached EOL on 2026-11-10) + `dotnet-CycloneDX` | Honor `global.json` SDK feature bands and roll-forward policy; emit one SBOM per `(framework, runtime)`. |
| Node.js (`engines.node`, `packageManager`) | Node.js LTS (22, 24, and 26) + Corepack (`pnpm`, `yarn`) | Prefer committed lockfiles (`package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`) with offline `syft` before invoking any Node package manager. |
| Go (`go.mod` toolchain) | Go 1.24+ / 1.26+ + `cyclonedx-gomod` | `go.sum` is a checksum log, not a resolved module graph. `cyclonedx-gomod` requires a Go toolchain in the image. |
| Python (`requires-python`, `.python-version`) | Python 3.12+ / 3.14 + `uv` | Python 3.10 has reached end of life. Prefer `uv.lock` / `poetry.lock` / `pylock.toml` static scanning over executing `setup.py`. |
| Rust (`rust-toolchain.toml`) | Stable `rustup` toolchain + `cargo-cyclonedx` | `Cargo.lock` covers locked workspaces statically; run `cargo cyclonedx` for full metadata. |

### Raw Git blob export and hardened two-stage container recipe

**Never** run bare `git read-tree <tree> && git checkout-index --all --force` inside a developer or CI working checkout; it replaces the index and destroys unsaved edits, and even with `core.autocrlf=false` repository `.gitattributes` rules (`text eol=crlf` or smudge filters) can alter checked-out bytes relative to the raw Git blobs that `dircue` hashed.

Materialize the exact profiled Git tree directly from raw Git blob objects (`git ls-tree -r -z --full-tree` followed by 64 KiB chunked streaming of each blob payload through `git cat-file --batch`, confining symlinks inside the export directory, omitting caller-excluded paths, and bypassing `.gitattributes` completely). Default export limits cap each blob at **128 MiB** (`MAX_EXPORT_FILE_BYTES`) and total exported bytes at **1 GiB** (`MAX_EXPORT_TOTAL_BYTES`); note that blob payloads stream in 64 KiB chunks while the `git ls-tree` entry metadata list is buffered in memory. On any export limit breach, Git error, or I/O error, `_raw_git_blob_export` removes every partially written file from the destination directory and `orchestrate.py` returns a distinct bounded failure (`exit_code=125`: `export_limit_exceeded`, `export_git_failed`, or `export_io_failed`) without ever scanning a partial tree. `orchestrate.py` binds this mode as `materialization_mode: "raw-git-tree-blobs-v1"` into cache keys and provenance, deletes per-attempt `cwd-*`, `home-*`, `report-*`, and `tree-*` directories in a `finally` block (including on timeouts and failures), and gives every attempt a fresh export. For standalone scans, export just the selected artifact or OCI layout so a 40-JAR tree never needs 40 full checkouts.

```sh
set -e
EXPORT_TREE="$(mktemp -d)"
trap 'rm -rf "$EXPORT_TREE"' EXIT
# Raw Git blob export (bounded streaming, removes partial files on error, no .gitattributes rewrites):
python3 -c '
import pathlib, sys
sys.path.insert(0, "docs/examples/sbom-pipeline")
import orchestrate as O
O._raw_git_blob_export(pathlib.Path(sys.argv[1]), sys.argv[2], pathlib.Path(sys.argv[3]))
' /path/to/checkout "$TREE_OID" "$EXPORT_TREE"
```

Split build-aware generation into two hardened containers (note: this Dockerfile illustrates the two-stage pattern from documented flags; build and test the final image against your internal mirrors before production rollout):

```dockerfile
# syntax=docker/dockerfile:1.10
# Stage 1: immutable offline static/resolver runner (includes Go toolchain for cyclonedx-gomod)
FROM debian:bookworm-slim@sha256:0000000000000000000000000000000000000000000000000000000000000000 AS static-runner
RUN useradd --create-home --uid 10001 sbom
COPY --chmod=0755 dircue syft osv-scanner cyclonedx-gomod /usr/local/bin/
COPY --from=golang:1.26-bookworm@sha256:0000000000000000000000000000000000000000000000000000000000000000 /usr/local/go /usr/local/go
ENV PATH="/usr/local/go/bin:${PATH}" SYFT_GOLANG_USE_PACKAGES_LIB=false SYFT_CHECK_FOR_APP_UPDATE=false
USER sbom
WORKDIR /empty-cwd

# Stage 2: isolated build runner (add pinned JDK/Maven/Gradle/.NET SDKs from your mirror,
# and bake the reviewed Gradle init script at a fixed image path independent of WORKDIR)
FROM static-runner AS build-runner
COPY --chmod=0644 docs/examples/sbom-pipeline/descriptors/cyclonedx-init.gradle /opt/sbom/cyclonedx-init.gradle
USER sbom
WORKDIR /empty-cwd
```

Allocate a **fresh empty working directory and fresh empty `HOME` for every single generator invocation** (not one shared directory reused across attempts), so neither repository-local `.syft.yaml`/`osv-scanner.toml` nor files written by an earlier attempt can contaminate a later run. Never share a writable source tree across trust levels: give Phase 1 prefetch and Phase 2 offline generation **separate fresh raw-blob exports** (`SCRATCH_TREE_P1` vs. `SCRATCH_TREE_P2`), passing only the checked, read-only dependency cache (`RUN_CACHE:ro`) from Phase 1 into Phase 2:

```sh
# Phase 1 (prefetch: allowlisted egress proxy only, read-only feed credentials scoped to this phase,
# fresh raw-blob export $SCRATCH_TREE_P1 discarded after prefetch)
docker run --rm \
  --cap-drop=ALL --security-opt=no-new-privileges --pids-limit=256 \
  --read-only --tmpfs /tmp:rw,noexec,nosuid,size=512m \
  --tmpfs /empty-home:rw,noexec,nosuid,size=64m \
  -e HOME=/empty-home \
  -v "$SCRATCH_TREE_P1:/src:rw" \
  -v "$RUN_CACHE:/cache:rw" \
  --memory=4g --cpus=2 \
  "$BUILD_IMAGE@$DIGEST" ...

# Phase 2 (build/SBOM generation: zero network, zero credentials, read-only dependency cache,
# separate fresh raw-blob export $SCRATCH_TREE_P2 so Phase 1 cannot tamper with Phase 2 inputs;
# GRADLE_RO_DEP_CACHE points to /cache/gradle/caches, the parent directory containing modules-2)
docker run --rm \
  --network=none \
  --cap-drop=ALL --security-opt=no-new-privileges --pids-limit=256 \
  --read-only --tmpfs /tmp:rw,nosuid,size=1g \
  --tmpfs /empty-home:rw,nosuid,size=64m \
  -e HOME=/empty-home \
  -e GRADLE_RO_DEP_CACHE=/cache/gradle/caches \
  -v "$SCRATCH_TREE_P2:/src:rw" \
  -v "$RUN_CACHE:/cache:ro" \
  -v "$OUT_DIR:/out:rw" \
  --memory=4g --cpus=2 \
  "$BUILD_IMAGE@$DIGEST" ...
```

Also enforce proxy, outbound-setup, and Go module environment hygiene in the host runner:
- **Validate and canonicalize outbound setups and mirrors at every boundary (without echoing secrets):** `orchestrate.py` canonicalizes `osv_setup` once (trimming whitespace and uppercasing) for planning, tool identity, and dispatch, enforces one shared validator at CLI, library, and direct `CommandRunner` dispatch boundaries (refusing Setup C without an approved mirror, Setup D without `--allow-public-lookups`, Setup A, or missing `--allow-network-resolvers`), rejects malformed ports, embedded credentials, queries, fragments, whitespace, and known public origins including trailing-dot FQDNs (such as `repo.maven.apache.org.`), and reports validation errors cleanly without reflecting rejected URLs in stderr or tracebacks. Supply `--maven-registry` from your approved runner configuration. A hostname check alone cannot establish that a mirror is internal. Always pair Setup C with an independent container egress firewall.
- **Withhold credential- or token-bearing proxy variables and never fall back silently to direct egress:** `orchestrate.py` inspects `HTTP_PROXY`, `HTTPS_PROXY`, `ALL_PROXY` (both upper- and lowercase), and comma/pipe-separated `GOPROXY` entries for embedded userinfo (`http://u:p@host`, `//u:p@host`, `u:p@host:8080`) or query/fragment tokens (`?token=...`, `#...`), withholding them from every tool's environment unless explicitly opted in via `--pass-env`. When a required proxy is withheld, non-static tools refuse execution (`exit_code=126`, `credential_bearing_proxy_refused`) instead of silently falling back to direct internet egress, while offline static `syft` can still scan locally without seeing the withheld proxy variable.
- **Scope Go module controls strictly to Go-capable tools:** `orchestrate.py` forwards `GOPRIVATE`, `GOPROXY`, `GONOPROXY`, `GONOSUMDB`, `GOSUMDB`, and `GOTOOLCHAIN` (for example, `GOPROXY=off GOTOOLCHAIN=local` on air-gapped runners, paired with container `--network=none`) **only** to Go-capable tools (`cyclonedx-gomod`, `cdxgen`), even when explicitly listed in `--pass-env`, rather than leaking Go proxy/module variables into `syft` or Maven processes. Do not turn off `GOSUMDB` as a blanket fix; scope exclusions to private module prefixes via `GOPRIVATE`/`GONOSUMDB`. Note that `--allow-network-resolvers` and `--osv-setup` govern HTTP POM resolvers (`osv-scanner`), whereas Go module network boundaries are controlled by `GOPROXY`/`GOPRIVATE`/`GOTOOLCHAIN` and container network isolation.
- **Bind explicit tool code inputs and ordered command arguments:** Shell and Windows batch launcher parsing chooses quoting rules by launcher file format (`#!` POSIX shell vs. `@`/`.cmd`/`.bat` Windows launcher) rather than host OS, and remains best-effort only. `_composite_tool_digest` deduplicates file reads only while hashing the exact ordered command argument sequence (including multiplicity) and explicit `tool_code_inputs`; any missing declared `tool_code_inputs` file raises an immediate `FileNotFoundError` rather than silently hashing as empty. If redaction would collapse two different command arguments (e.g. `?mode=runtime` vs. `?mode=all`), skip reuse and regenerate.

### Registry environments, direct public registries, and licensed vendor feeds

Inspect `profile.registries.configurations[].declarations[].endpoint` and `map.resolution_units.units[].namespace_evidence` before scheduling builds:
- `dircue` reports endpoint status on `declarations[].endpoint.status` (such as `"origin"` or an unresolved/variable reference), not on `declarations[].status`. Compare observed origins against your public-registry allowlist, and treat unreadable or variable-interpolated endpoints as potentially private.
- `dircue` withholds credentials it recognizes in URLs and deployment sources; still review reports and logs before sharing, and strip URL userinfo and query parameters in caller projections. Never put tokens in descriptors, context files, or `bundle.json`.
- **Direct-to-public-registry pipelines:** If your runners connect directly to Maven Central, PyPI, npm, or NuGet without an internal mirror, run generation in one dedicated CI job with an empty `HOME` rather than on developer laptops or hosted coding agents (which hold personal credentials and produce environment-dependent graphs). Watch for registry rate limits (for example, heavy Maven Central traffic triggers HTTP 429 blocks), which makes incremental SBOM reuse across commits especially valuable. Record the credential-free registry or mirror address in `context_sha256` (`--context-file`) so switching between direct public feeds and an internal mirror invalidates stale baselines cleanly.
- **Mixed direct and mirrored pipelines:** Choose the outbound-data setup per pipeline (not globally), and use the same setup on both base and head of a comparison because a mirror may filter or omit packages differently from public registries.
- **Licensed or password-protected commercial feeds (`nuget.vendor.example`, `maven.example.com`):**
  1. **Prefer a committed lockfile** (`packages.lock.json`, `package-lock.json`, `pnpm-lock.yaml`, `uv.lock`, `Cargo.lock`) wherever the package manager supports one. Offline `syft` reads the locked vendor package names and versions with zero feed access, zero credentials, and zero data sharing.
  2. If a restore is unavoidable, provide the read-only feed credential **only** to Phase 1 prefetch, restricted to that single feed, then run Phase 2 generation with `--network=none` and no credentials.
  3. **Never pass a commercial product license key** to an SBOM job; feed access downloads the package, while runtime/build license keys are unnecessary for inventory generation.
  4. **Never send licensed, internal, or unverified package names to public lookup services** (OSV.dev, deps.dev, or public registries). Public databases rarely cover commercial packages and querying them leaks product usage. The reference orchestrator automatically detects unknown feeds in `nuget.config`, `.npmrc`, and `pom.xml`, `--namespace` matches, **incomplete or capped registry coverage** (`registry_evidence_incomplete`, `profile.registries.coverage.admitted_files < candidate_files`), and **partial or unknown `namespace_evidence`**, blocking public Setups B and D even when `--private-feeds-accessible` is set (routing only to offline Setup A or explicitly approved mirror-only Setup C with egress controls).
  5. Treat an unreachable vendor feed as an explicit gap (`incomplete` or `unknown`), never as "zero dependencies."
  6. Keep credentials and query tokens out of descriptors, context files, `bundle.json`, and stored logs.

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
  --json /path/to/checkout > /tmp/snapshot.json
```

> **Namespace syntax note:** npm scopes require a wildcard and shell quoting (`--namespace 'npm:@example/*'`); passing a bare scope like `npm:@example` exits `1`. Conversely, a wildcard excludes its bare prefix (`maven:com.example.*` matches `com.example.sub`, not bare `com.example`), so pass both `--namespace maven:com.example` and `--namespace 'maven:com.example.*'` when artifacts live under both. See [NAMESPACES.md](../NAMESPACES.md). Repeat the same `--namespace`, `--selection-sha256`, and `--context-file` policy on both initial and incremental runs so snapshots remain comparable.

### Content-shape triage and overflow handling

Inspect `snapshot.json` before dispatching generators:
- **Documentation-only or data-only tree:** `map.resolution_units.units` is empty, `unassigned` is empty, `targets.entries` is empty, boolean `map.resolution_units.inventory_complete == true`, string `targets.coverage.enumeration == "complete"`, and neither `content.overflow` nor inspection/identity limits were hit. Zero generators need to run; emit an empty inventory (or skip SBOM upload per policy) with clear audit evidence.
- **Examples, test fixtures, or vendored demos:** Exclude deliberately via `--exclude examples/demo="example code"`. Exclusion matching strips only exact leading `./` segments (preserving dot-prefixed directories such as `.demo` distinct from `demo`), rejects absolute or `..` selectors, applies segment-aware subtree matching across units (`examples/demo`, `examples/demo/nested`), recorded non-member inputs (`go.sum`), non-isolated unit source subtrees (`tools/` or `src/tools/main.go` inside a `go:go.mod` module, even when a co-located or nested Maven `pom.xml` or standalone JAR shares that directory), standalone targets (`examples/demo/lib.jar`), capped `unassigned` fallback entries (while preserving `target_enumeration_incomplete`/`targets_omitted`), and exported trees / `syft` directory scans (`--exclude ./.demo/**`). When an excluded member, non-member input, or non-isolated source subtree cannot be isolated from a unit's generator (such as a Maven reactor module or a Go source subtree), `orchestrate.py` withholds the entire owning resolution unit before any build runs, inherits caller exclusions down nested archive chains (`excluded_by_parent_archive:<chain>`), binds active `exclude_paths` into `extra_input_digests` so toggling exclusions invalidates reuse, and accounts explicitly for every caller selector (even unmatched ones) in accounting and top-level `compositions` (`excluded_by_policy:...`) so an exclusion never silently disappears under `complete` coverage.
- **Capped mixed repository (`content.overflow == true` or `targets.coverage.omitted > 0`):** `snapshot --content` bounds its path accumulator at 100,000 files and 32 MiB of path text. When `content.overflow` is `true`, stream aggregate counts and heavy directories without memory growth, then narrow work with bounded `map scope`:

```sh
# Stream aggregate totals above the snapshot path cap
dircue analyze content --source git --rev "$REV" --tree-size 100000 --top 20 --json /path/to/checkout

# Narrow to one subtree or Visual Studio solution at the repository root
dircue map scope --source git --rev "$REV" --subtree services/api --json /path/to/checkout
```

Narrowing a Git scan to a subdirectory sets `git_subtree_ancestor_inputs_uninspected` on affected units and keeps their version comparisons `indeterminate` in `reconcile`. Prefer scanning from the repository root and disabling unrelated observers (such as `--metrics`) before shrinking the root.

### Distinguishing complete enumeration, byte identity, and bounded inspection (the 40-JAR example)

A repository containing 40 loose `.jar` files and no build manifest needs no synthetic project. `dircue snapshot --targets` tracks three independent coverage axes (defaults: 4,096 rows, 16 MiB per target file, 32 MiB total hash bytes, 32 inspected files, 8 MiB inspection bytes):
- If all 40 JARs fit within the row, per-file, and 32 MiB total hash budgets (and the first 32 inspections fit within the 8 MiB `target-inspection-bytes` budget), `targets.coverage.enumeration` is `"complete"`, `targets.coverage.identity` is `"complete"`, `targets.coverage.omitted` is `0`, and `targets.coverage.inspection` is `"partial"` (because 8 JARs exceeded the 32-file metadata inspection cap). You know **every** JAR path and exact SHA-256 and can scan all 40 directly.
- By contrast, if `--target-rows 10` caps candidate rows (`omitted > 0`), or `--target-file-bytes` / `--target-hash-bytes` leaves a file prefix-only (`identity == "partial"`), the inventory is genuinely incomplete and must stay `incomplete` in downstream `compositions`.

---

## 3. Stage 2: Security-First Tiered Generation

No single OSS generator is optimal across every ecosystem and runner policy.

### Check lockfile state and encourage committed lockfiles

Commit lockfiles wherever the package manager supports them (such as `package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`, `Cargo.lock`, `uv.lock`, `poetry.lock`, `Gemfile.lock`, `composer.lock`, `Podfile.lock`, or opt-in NuGet `packages.lock.json`). Committed lockfiles pin transitive versions deterministically and make Tier 1 offline static scanning far more reliable without running install scripts or build plugins.

When a snapshot includes `unit.lockfile` (see [Lockfile state](../RESOLUTION.md#lockfile-state) and [Lockfile observations](../LOCKFILES.md)), inspect `state` before routing or reporting lockfile hygiene:
- Only `state == "missing"` establishes that a lockfile could exist and is absent. Keep `indeterminate` distinct from `not_applicable` (for example Maven, Go, or projects with no declared dependencies), and never treat `indeterminate` as either missing or passing.
- On workspace units with per-member lockfiles, `state` is `"observed"` whenever any member has one, while `reasons` includes `"members_without_lockfile"` and `expected_paths` names the members that certainly have none. Any other reason on such a unit means that more members could be uncovered.
- For an `indeterminate` unit, `reasons` says what to check by hand. For example, `unrecognized_lockfile_name` points at a lockfile with a custom name next to the project, `build_logic_uninspected` at Gradle convention code, and `package_manager_unknown` at a project that names no tool. Later releases can add codes, so treat an unfamiliar one as a qualification.
- An `"observed"` lockfile proves presence only, not freshness or validity. Newly recognized package managers can still have partial coverage and no generator route (such as `vcpkg.json`); keep those units `unresolved` until an adapter covers them.

Find every committed unit (or workspace member) missing a supported lockfile from `snapshot.json`:

```sh
jq -r '
  .map.resolution_units.units[]
  | select(.lockfile? and (
      .lockfile.state == "missing"
      or ((.lockfile.reasons // []) | index("members_without_lockfile"))
    ))
  | [.id, .lockfile.state, .lockfile.support, (.lockfile.expected_paths | join(","))]
  | @tsv
' /tmp/snapshot.json
```

List the units that need a manual look, with the reasons, so that they are not mistaken for a pass:

```sh
jq -r '
  .map.resolution_units.units[]
  | select(.lockfile.state? == "indeterminate")
  | [.id, .lockfile.manager, (.lockfile.reasons | join(","))]
  | @tsv
' /tmp/snapshot.json
```

(Scan a committed Git revision from the repository root rather than a single subdirectory or dirty working tree, so untracked local files do not mask missing lockfiles and workspace-root lockfiles stay visible.)

Follow a clear tiered policy per resolution unit:

1. **Tier 1 (Verified lockfile / offline static scan):** When a unit has a positive `profile.lockfiles.contexts[]` match (`association_state == "observed"` with all checks `"match"`), scan statically first with offline `syft` rather than invoking `npm install` or executing build code. Note what `dircue` checks natively today: `profile.lockfiles.contexts[]` currently provides built-in declaration-table / direct-presence checks for npm and NuGet (which do not themselves validate the full installed dependency graph), while Cargo, uv, Poetry, Composer, and Bundler lockfiles appear as `roles: ["lockfile"]` unit inputs with an empty `profile.lockfiles.contexts[]`. Under default build-enabled routing, a Cargo workspace with `Cargo.lock` therefore ranks `cdxgen` ahead of `syft` unless you add a caller-side lockfile verifier extension (or restrict the runner to offline `syft`). For fingerprint caching of resolving tools on npm, `sbom_slices.py` additionally reads the committed `package-lock.json` v2/v3 Git blob to verify every declared and transitive installed version satisfies its semver range, while keeping static `syft` scans cacheable under their narrower content-keyed `static-content-v1` guarantee.
2. **Tier 1.5 (Non-executing resolvers):** When no verified lockfile exists (such as Maven `pom.xml` or Go modules where `go.sum` is only a checksum log), run a non-executing resolver (`cyclonedx-gomod` for Go, or `osv-scanner` for Maven when `--allow-network-resolvers` and Setup B/C/D are explicitly authorized).
3. **Tier 2 (Authorized isolated builds):** Run native build-tool plugins (`cyclonedx-maven-plugin`, `cyclonedx-gradle-plugin`, `dotnet-CycloneDX`, `cargo cyclonedx`) or `cdxgen` **only** when `--allow-build-execution` is explicitly authorized on a two-stage isolated runner with the required SDK. **Graph-first when build execution is explicitly authorized:** on default or stateless runners, build tools are disabled so Tier 1 or Tier 1.5 runs with zero project code execution; when an operator explicitly provisions an isolated build runner with `--allow-build-execution` and `--sdk java`, native `cyclonedx-maven-plugin` ranks ahead of flat `osv-scanner` so the runner gets the authoritative transitive dependency graph and falls back to Tier 1.5 / Tier 1 only if the build fails.
4. **Tier 3 (Standalone targets):** Scan loose `.jar`/`.war`/`.ear`/`.whl`/`.nupkg`/binaries/archives/OCI layouts directly from `targets.entries[]`.

> **Bundled CLI descriptors vs. extended ecosystem recipes:** The bundled descriptors under `docs/examples/sbom-pipeline/descriptors/` route `syft`, `osv-scanner`, `cyclonedx-gomod`, `cyclonedx-maven-plugin`, and `cdxgen`. Native Gradle, .NET, and Cargo recipes below are documented from pinned tool releases for operators extending the descriptor set on language-specific runners.

### Using `dircue map route --descriptor`

`dircue map route --descriptor FILE snapshot.json --json` validates the descriptor and emits inert proposals under `proposals[]` (every proposal has `executable: false`). Each proposal carries `descriptor_id`, `unit_id`, `unit_root` (matching `map.resolution_units.units[].root`), `state`, `reasons`, `prerequisites[]`, and literal `argv` placeholders (`{source}`, `{unit_root}`, `{report}`).

Proposal states:
- `proposed`: every prerequisite in the descriptor was established from the saved snapshot.
- `unknown`: at least one prerequisite could not be established offline (for example `external_inputs` for resolvers/builds, or `tool_available`, which `dircue` never probes).
- `blocked`: `dircue` observed a concrete local gap (such as an incomplete unit or missing local member). Blocked routes never enter build execution or external resolution; only static evidence-only fallback may run, with explicit doubts.
- `not_applicable`: the descriptor does not cover this unit's ecosystem.

Always verify `routes.report_sha256` and `routes.descriptor_sha256` against the exact bytes on disk, dispatch using the selected proposal's `descriptor_id`, and preserve every unit's `conditions[]` (`path`, `code`, `state`) cleanly without assuming unevaluated conditions were resolved.

### Tier 1: Offline static and lockfile scanning (`syft` 1.58.0, live-verified)

```sh
SYFT_GOLANG_USE_PACKAGES_LIB=false \
SYFT_CHECK_FOR_APP_UPDATE=false \
HOME="$EMPTY_HOME" \
syft scan "dir:$EXPORT_TREE/$UNIT_ROOT" \
  --base-path "$EXPORT_TREE" \
  --config "$LOCKED_SYFT_YAML" \
  --exclude "./nested-unit/**" \
  --exclude "./lib/vendored.jar" \
  -o "cyclonedx-json@1.6=$REPORT_PATH"
```

Key operational rules verified against `syft 1.58.0`:
- **Disable Go execution and update checks explicitly:** In Syft 1.58.0, `golang.use-packages-lib` executes `go` on `PATH` (and can make network calls) unless disabled, and Syft checks its vendor's update server unless `check-for-app-update: false` is set. Pass both env vars AND a locked `--config` file from an empty working directory so a repository cannot plant `.syft.yaml` to suppress paths or re-enable network access.
- **Pass `--base-path "$EXPORT_TREE"`** so Syft reports repository-relative locations (`/web/package-lock.json`) and blocks symlink escapes above the repository root.
- **Exclude both nested units AND independently tracked standalone targets** (`./lib/vendored.jar`) sitting inside the unit folder so a directory scan neither double-counts nested units nor retains a deleted loose JAR inside an unchanged unit slice.
- Pin `@1.6` explicitly (`cyclonedx-json@1.6=...`). Syft writes locations in `syft:location:N:path` properties rather than `evidence.occurrences`, and generates a random `serialNumber` and current `timestamp` on every run. Normalize locations and strip volatile fields in your wrapper, or attach `--attach syft-json=...` directly when reconciling with `dircue`.

### Tier 1.5: Non-executing resolvers (`osv-scanner` 2.8.1 and `cyclonedx-gomod` 1.12.0, live-verified)

#### Maven without Java or `mvn` (`osv-scanner` 2.8.1)

`osv-scanner` embeds Google's `osv-scalibr` Maven resolver (now named `transitivedependency/pomxml`; its legacy name `pomxmlnet` survives in configuration). It resolves Maven parent POMs, imported BOMs, and transitive dependencies over HTTP without installing a JDK or executing Maven plugins.

**Before enabling `osv-scanner`, understand exactly what it sends and how to control it:**
- **OSV.dev** (contacted by `osv-scanner` by default): receives name, version, and ecosystem of every discovered package (including indirects), plus some Git commit IDs and C/C++ file hashes.
- **deps.dev** (turned on by `osv-scanner` by default; off in raw `osv-scalibr`): receives package names and versions during transitive resolution.
- **Maven Central / `--maven-registry` and EVERY `<repositories>` URL in the POM:** contacted for parent POMs, BOMs, and (under `--data-source=native`) all transitive POMs. **POM `<repositories>` URLs are tried BEFORE Maven Central regardless of `--data-source`.** `--maven-registry` replaces only the default Maven Central origin (or listed origins via `MIRROR[ORIGIN1,ORIGIN2]`); it does **not** block arbitrary hostile `<repositories>` in untrusted POMs. Only an egress firewall stops untrusted hosts.
- **Stored Maven password leak:** The resolver reads credentials from `~/.m2/settings.xml` and global Maven `settings.xml` **by repository `<id>`, not by host URL**. A hostile POM declaring a known repository ID (such as `internal-releases`) pointed at an attacker server can harvest that password. Always run with an **empty `HOME`** and no credentials in any global Maven settings file.

Choose one of four explicit setups (never assume one fits every pipeline):

| Setup | For whom | Finds indirect Maven deps | Who learns package names | Command posture (live-verified B & C on 2.8.1) |
| --- | --- | --- | --- | --- |
| **A. Offline (default)** | Default for all repos, and mandatory for sensitive names without a mirror | No | Nobody | Skip `osv-scanner` and use offline `syft` |
| **B. Direct Maven Central, zero Google services** | Public or non-sensitive Maven repos with no internal mirror | Yes | Maven Central + firewall-allowed POM repos | `--offline-vulnerabilities --data-source=native --x-disable-plugins=vulnmatch/osvlocal` + empty `HOME` + egress allowlist `repo.maven.apache.org` (refuse internal `--namespace` units!) |
| **C. Internal mirror only** | Pipelines with an internal Maven mirror | Yes | Internal mirror only | Setup B + `--maven-registry=https://maven.example.com/repo` + empty `HOME` + egress firewall allowing **only** the mirror |
| **D. Tool defaults** | Public OSS repos only (explicit owner opt-in) | Yes | OSV.dev, deps.dev, Maven Central, POM repos | `--data-source=deps.dev` (requires explicit `--allow-public-lookups`; strictly blocked for private namespaces/feeds) |

Live-verified **Setup B** invocation (zero OSV.dev contact, zero deps.dev contact, zero offline vulnerability DB download, zero Java/Maven, empty `HOME`, exits `0` on full resolution and `127` on unresolved 404 artifacts):

```sh
HOME="$EMPTY_HOME" osv-scanner scan source \
  --lockfile "$EXPORT_TREE/$UNIT_ROOT/pom.xml" \
  --format=cyclonedx-1 \
  --all-packages \
  --no-call-analysis=all \
  --offline-vulnerabilities \
  --data-source=native \
  --x-disable-plugins=vulnmatch/osvlocal \
  --config "$EMPTY_OSV_TOML" \
  --output-file "$REPORT_PATH"
```

Add `--maven-registry=https://maven.example.com/repo` (and restrict egress strictly to that mirror) for **Setup C**.

Empirical quirks verified live on `osv-scanner 2.8.1` (handled automatically in `orchestrate.py` and `sbom_slices.py`):
1. **Exit codes:** Under Setup B/C with `--x-disable-plugins=vulnmatch/osvlocal`, clean resolution exits `0` and unresolved 404 POMs exit `127` (rejected cleanly rather than accepted as partial). If vulnerability matching is left enabled (Setup D), exit `1` is normal when vulnerabilities are found while still writing `--output-file`.
2. **CycloneDX `1.7` flat output and random UUID `bom-ref`s:** `--format=cyclonedx-1` emits CycloneDX `1.7` without `dependencies[]` (`graph` stays `unknown`/`incomplete`), preserves `evidence.occurrences`, and assigns fresh random UUIDv4 `bom-ref`s on every run. Raw `osv-scanner` bytes therefore vary between runs; `sbom_slices.py` canonicalizes flat UUID refs deterministically by component identity so normalized slices and combined SBOMs are byte-identical. Do not silently relabel `1.7` output as `1.6`; either deliver `1.7` or run explicit `cyclonedx convert`. (Deprecated `--format=cyclonedx-1-6` emits `1.6` with PURL refs, but prints a deprecation warning and omits file locations entirely.)
3. **Host path prefix without leading slash:** `osv-scanner` writes `evidence.occurrences[].location` without a leading `/` (e.g., `tmp/dircue-polyglot-demo/services/api/pom.xml`). Rebase against `checkout.lstrip("/") + "/"` to recover `services/api/pom.xml`.
4. **Maven `group:artifact` packed into `component.name`:** `osv-scanner` omits `component.group` and writes `"name": "group:artifact"`. Split into `group` and `name` when the `pkg:maven/` PURL agrees so `dircue reconcile` matches cleanly.

#### Go modules (`cyclonedx-gomod` 1.12.0, live-verified)

```sh
GOPRIVATE="git.internal.example/*" \
cyclonedx-gomod mod \
  -json -output-version 1.6 \
  -noserial -notimestamp \
  -std=false -test=false \
  -output "$REPORT_PATH" \
  "$EXPORT_TREE/$UNIT_ROOT"
```

Operational notes for Go:
- Always preserve `GOPRIVATE` / `GONOSUMDB` / `GOSUMDB` / `GOTOOLCHAIN` (or an internal `GOPROXY`) in the runner environment so private module paths are never queried against `proxy.golang.org` or `sum.golang.org` and toolchains are not auto-downloaded unexpectedly.
- Bind Go reports with `scope: "all"` in `bindings.json` (required by [RECONCILE.md](../RECONCILE.md#L95-L101)).
- **Test-only Go modules stay `unknown` under `-test=false`:** `go.mod` does not separate test-only dependencies from runtime dependencies, so `-test=false` omits test-only modules that `dircue` sees in `go.mod`, leaving those declarations undecided unless `-test=true` is used.
- **Source-file boundary:** `cyclonedx-gomod` prunes modules using actual `.go` imports (`go mod why`), which `dircue`'s `go.mod`/`go.sum` fingerprint does not hash. Bind the unit folder's Git tree OID (`git rev-parse --verify <tree>:<unit_root>`) into cache keys and incremental reuse checks so `.go`-only edits invalidate stale Go SBOMs, and fail closed if the Git tree OID is unavailable.
- **Go workspaces (`go.work`):** A single-module `go.work` whose `go.mod` resides at `unit.root` (`use .`) is supported directly. For multi-module `go.work` workspaces (or a root `go.work` pointing only to subdirectory modules), invoke `cyclonedx-gomod mod` separately for each module directory rather than once at the workspace root (`orchestrate.py` explicitly refuses those shapes rather than silently scanning only one module).

### Tier 2: Ecosystem build recipes (isolated Phase 2 offline runners)

The commands below are derived from each pinned tool's upstream documentation and source (not executed in offline CI); verify them inside your own pinned container image before production rollout against representative fixtures covering a Maven parent POM + imported BOM + mirror and profile switch, a Gradle test-only dependency, .NET Central Package Management (`Directory.Packages.props`) with a removed override, and at least one forced offline failure confirming exact cache paths:

- **Maven multi-module reactor (`cyclonedx-maven-plugin` 2.9.3):**
  Because `mvn dependency:go-offline` resolves only dependencies and plugins declared in the effective POM (not a CLI-only plugin such as `org.cyclonedx:cyclonedx-maven-plugin:2.9.3`), pre-seed both the project and the CLI plugin into `/cache/m2` on `$SCRATCH_TREE_P1` in Phase 1 (or pre-bake the plugin into the image's read-only `/cache/m2`), then run offline on a fresh raw-blob export `$SCRATCH_TREE_P2` under an empty `HOME` in Phase 2. Validate both cold-to-offline success and missing-plugin failure in your runner image: omitting the plugin pre-seed causes Phase 2 `--offline` under `--network=none` to fail cleanly with a plugin resolution error rather than downloading over the network:
  ```sh
  # Phase 1 (allowlisted feeds on $SCRATCH_TREE_P1 -> /cache/m2):
  mvn --batch-mode dependency:go-offline \
    -Dmaven.repo.local=/cache/m2 \
    --file "$SCRATCH_TREE_P1/$UNIT_ROOT/pom.xml"
  # Pre-seed CLI-only cyclonedx-maven-plugin:2.9.3 and its plugin classpath (no BOM emitted):
  mvn --batch-mode \
    -Dmaven.repo.local=/cache/m2 \
    --file "$SCRATCH_TREE_P1/$UNIT_ROOT/pom.xml" \
    org.cyclonedx:cyclonedx-maven-plugin:2.9.3:makeAggregateBom \
    -Dcyclonedx.skip=true

  # Phase 2 (--network=none, fresh $SCRATCH_TREE_P2, empty HOME, read-only /cache/m2):
  mvn --batch-mode --offline \
    -Dmaven.repo.local=/cache/m2 \
    --file "$SCRATCH_TREE_P2/$UNIT_ROOT/pom.xml" \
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
    -Dcyclonedx.skipNotDeployed=false \
    -Dcyclonedx.skipAttach=true
  ```
  Pass `-DoutputDirectory` and `-DoutputName` separately (`outputName` is a filename stem; the plugin appends `.json`). Set `-DincludeProvidedScope=false` explicitly for runtime SBOMs (`provided` defaults to `true`), set `-Dcyclonedx.skipNotDeployed=false` so non-deployed reactor submodules are not skipped, and pin `-DschemaVersion=1.6` explicitly so future plugin upgrades cannot silently jump to `1.7` (2.9.3 itself defaults to `1.6`). Record active profiles (`-P ...`) in `context_sha256` (including per-member contexts in multi-module reactors). Compare reactor output against built `.jar`/`.war`/`.ear` artifacts to catch shaded or relocated dependencies.

- **Gradle (`cyclonedx-gradle-plugin` 3.6.1, Gradle 8.4+ via pinned init script):**
  Follow Gradle's shared read-only dependency cache layout: `GRADLE_USER_HOME=/cache/gradle` populates `/cache/gradle/caches/modules-2`, whereas `GRADLE_RO_DEP_CACHE` expects the parent directory of `modules-2` (`/cache/gradle/caches`). Bake [`descriptors/cyclonedx-init.gradle`](../examples/sbom-pipeline/descriptors/cyclonedx-init.gradle) into the build-runner image at `/opt/sbom/cyclonedx-init.gradle` (so `WORKDIR /empty-cwd` never relies on a relative path), apply it in **both** phases so Phase 1 seeds `org.cyclonedx:cyclonedx-gradle-plugin:3.6.1` and every subproject's required configurations into `/cache/gradle/caches/modules-2`, remove transient `*.lock` and `gc.properties` files before mounting `/cache:ro`, and run Phase 2 with `--offline`, `--network=none`, a writable `HOME=/empty-home`, and `GRADLE_RO_DEP_CACHE=/cache/gradle/caches` (validating both cold prefetch -> offline success and a missing-plugin negative control inside your build image):
  ```sh
  # Phase 1 (allowlisted feeds on $SCRATCH_TREE_P1 -> seeds /cache/gradle/caches/modules-2
  # with cyclonedx-gradle-plugin:3.6.1 and every subproject's runtimeClasspath artifacts):
  GRADLE_USER_HOME=/cache/gradle gradle --no-daemon \
    --project-dir "$SCRATCH_TREE_P1/$UNIT_ROOT" \
    --init-script /opt/sbom/cyclonedx-init.gradle \
    -PcyclonedxOutput=/tmp/prefetch-discard.cdx.json \
    cyclonedxBom
  find /cache/gradle/caches/modules-2 -type f \( -name '*.lock' -o -name 'gc.properties' \) -delete

  # Phase 2 (--network=none, fresh $SCRATCH_TREE_P2, writable HOME=/empty-home, read-only /cache/gradle):
  GRADLE_RO_DEP_CACHE=/cache/gradle/caches \
  gradle --no-daemon --offline \
    --project-dir "$SCRATCH_TREE_P2/$UNIT_ROOT" \
    --init-script /opt/sbom/cyclonedx-init.gradle \
    -PcyclonedxOutput="$REPORT_PATH" \
    cyclonedxBom
  ```
  Emit one SBOM per Gradle configuration cohort and bind each configuration in `context_sha256`.

- **.NET (`dotnet-CycloneDX` 6.3.2):**
  Pass the actual `.sln` or `.csproj` file (not a directory, which only searches legacy `packages.config`), pin `--spec-version 1.6` (6.3.2 defaults to `1.7`), and pass explicit `--framework` and `--runtime` per configuration (omitting them aggregates all targets into one graph). Because Phase 2 uses a fresh raw-blob export (`$SCRATCH_TREE_P2`) with no `obj/` from Phase 1, prefetch packages into `NUGET_PACKAGES=/cache/nuget` in Phase 1, then perform a locked offline restore from `/cache/nuget` inside Phase 2 (`--network=none`) to materialize `$SCRATCH_TREE_P2/obj/project.assets.json` before invoking `dotnet-CycloneDX --disable-package-restore` (preventing fallback queries to `api.nuget.org`):
  ```sh
  # Phase 1 (allowlisted feeds on $SCRATCH_TREE_P1 -> /cache/nuget):
  NUGET_PACKAGES=/cache/nuget \
  dotnet restore --locked-mode -r linux-x64 "$SCRATCH_TREE_P1/$UNIT_ROOT/App.csproj"

  # Phase 2 (--network=none, fresh $SCRATCH_TREE_P2, read-only /cache/nuget):
  NUGET_PACKAGES=/cache/nuget \
  dotnet restore --source /cache/nuget --locked-mode -r linux-x64 "$SCRATCH_TREE_P2/$UNIT_ROOT/App.csproj"

  NUGET_PACKAGES=/cache/nuget \
  dotnet-CycloneDX "$SCRATCH_TREE_P2/$UNIT_ROOT/App.csproj" \
    --disable-package-restore \
    --framework net10.0 --runtime linux-x64 \
    --spec-version 1.6 \
    -o "$REPORT_DIR" -fn bom.json -F Json \
    --set-type application
  ```
  Store one SBOM per `(framework, runtime)` pair and bind each with `scope: "all"`, `framework`, and `runtime` in `bindings.json`.

- **Polyglot fallback (`cdxgen` 13.12.0):**
  Separate static/locked mode (`--no-install-deps`) from isolated Phase 2 build mode (`--install-deps`, matching `descriptors/tier2-build-aware.json`), always pass `--no-recurse` and `SEARCH_MAVEN_ORG=false` (to prevent unidentified JAR SHA-1 lookups against `central.sonatype.com`), and keep `FETCH_LICENSE` disabled. The bundled runner sets both variables to `false`:
  ```sh
  # Static/locked mode (no dependency installation):
  SEARCH_MAVEN_ORG=false FETCH_LICENSE=false cdxgen --no-recurse --no-install-deps --fail-on-error \
    --spec-version 1.6 --output "$REPORT_PATH" "$EXPORT_TREE/$UNIT_ROOT"

  # Isolated build mode (only inside Phase 2 container on $SCRATCH_TREE_P2 with --allow-build-execution):
  SEARCH_MAVEN_ORG=false FETCH_LICENSE=false cdxgen --no-recurse --install-deps --fail-on-error \
    --spec-version 1.6 --output "$REPORT_PATH" "$SCRATCH_TREE_P2/$UNIT_ROOT"
  ```
  Because `cdxgen` silently falls back to flat manifest reading when a build fails, treat its graph coverage conservatively unless verified by `dircue reconcile`.

- **Node.js, Python, and Rust:**
  - **Node.js (no lockfile, isolated runner):** Use `npm install --package-lock-only --ignore-scripts --no-audit` (never `npm ci`, which fails without a lockfile; `--no-audit` suppresses npm's audit upload). Mark any generated lockfile as derived evidence, then scan with offline `syft` or `cdxgen --no-install-deps`.
  - **Python:** Prefer committed `uv.lock`/`poetry.lock`/`pylock.toml` with offline `syft`. If unlocked, resolve in an isolated container via `uv lock --no-build` (disabling sdist build execution; some legacy packages will fail cleanly rather than executing arbitrary `setup.py` code), then scan offline.
  - **Rust (`cargo-cyclonedx` 0.5.10):** Prefetch crates on `$SCRATCH_TREE_P1` in Phase 1, then run `cargo cyclonedx --format json --spec-version 1.6 --manifest-path "$SCRATCH_TREE_P2/$UNIT_ROOT/Cargo.toml"` (in `--offline` Phase 2). Note that `cargo cyclonedx` writes `<crate>.cdx.json` beside each crate's `Cargo.toml` rather than accepting an output-directory flag; copy the emitted file(s) from `$SCRATCH_TREE_P2` into `$REPORT_DIR`.

### Tier 3: Standalone artifacts, archives, containers, and unassigned inputs

Process `targets.entries[]` after resolution units, ordered shallowest-first by `parent_archive` depth:
- **Owned manifests:** mark covered by their owning resolution unit **only if** that unit succeeded or was explicitly excluded by caller policy.
- **Nested archive members (`parent_archive` set):** `dircue`'s `membership == "complete"` proves only that ZIP/archive *candidate enumeration* finished, NOT that the generator unpacked and scanned every child. Mark a nested archive member covered **only if** the enclosing archive succeeded, had `membership == "complete"`, **and** the enclosing archive's SBOM contains an explicit location matching both the enclosing archive path and the full normalized member chain (`:` or `!/` separators; never credit basename or loose suffix matches across sibling directories such as `first/x.jar` vs. `other/x.jar`). Otherwise leave it `unresolved` with `parent_report_lacks_child_evidence`.
- **Loose binaries, JARs, WARs, EARs, wheels, archives, OCI layouts:** scan directly with offline `syft scan file:...` (or `oci-dir:...`). Opaque archives (`membership == "unknown"`) keep `inventory: "unknown"`.
- **Container definitions (`Dockerfile`, `Containerfile`):** `dircue` sets `context_coverage: "unknown"` because `COPY`/`ADD` inputs, `.dockerignore` rules, and build args are not evaluated. Keep them `unresolved` until the built image is scanned separately.
- **Unassigned manifests (`unassigned[]`):** retain as `unresolved` even when `--target-rows` caps the target list.

### Scopes and multi-configuration policy

- Match each ecosystem's reconciliation scope contract in [RECONCILE.md](../RECONCILE.md): `all` for Go and NuGet, and `runtime` (or explicit `all`) for Maven, Gradle, npm, Python, and Cargo.
- Both `orchestrate.py` and `harmonize.py` share one head configuration planner (`sbom_slices.plan_unit_configurations`) driven by explicit caller policy and snapshot declarations (`.NET` `TargetFrameworks` and `RuntimeIdentifiers`, without assuming a blind Cartesian product). Enforce all **three** requested dimensions `(scope, framework, runtime)` strictly (including scope-only explicit requests such as `explicit_configurations={"maven:api/pom.xml": [("all", "", "")]}`), verify that the generator's returned tuple matches what was requested, and persist `"policy": "explicit"|"declared"` in `required_configurations` so explicit pair subsets never expand into cross-pairs on reload and are cleanly superseded by a new explicit policy. Only advertise `supports_configurations` on adapters that can actually select and attest `(framework, runtime)` (the bundled CLI descriptors set `supports_configurations=False`). When only an unqualified tool is available on a multi-framework unit, run it once to preserve one unqualified report while recording every unsupported configuration as `unresolved` in `required_configurations` so coverage never falsely reports `complete`.

---

## 4. Stage 3: Portable Handoff and Fingerprint Caching

Store **one SBOM per subject** (per configuration) under `subjects/`, the untouched raw generator outputs under `reports/<sha256>.json`, `snapshot.json`, `bindings.json`, and a hash-checked `bundle.json` containing strictly relative paths, a `required_configurations` ledger, and an immutable `generation_record` per subject (recording observed raw process `exit_code`, `descriptor_tool_version`, composite `tool_digest`, and `materialization_mode`). `write_bundle()` checks every written `subjects/*.cdx.json` and `bundle.json` for unredacted sensitive text and automatically self-verifies the finished directory via `read_bundle()` before returning success, checking path confinement and SHA-256 digests across `snapshot.json`, `bindings.json`, the combined deliverable, every `subjects/*.cdx.json`, **and** every referenced raw file in `reports/`.

Whenever a unit has `fingerprint.status == "complete"`, `coverage.local_membership == "complete"`, `coverage.local_inputs == "complete"`, `selection.ancestor_inputs_uninspected == false`, and verified extra inputs (binding `unit_git_tree` for source-reading tools and whenever `targets.coverage.enumeration` is incomplete or `omitted > 0` for directory scans, binding active `exclude_paths_sha256`, and refusing any `unverified:*` nested target), store both its verified per-unit SBOM **and** its verified raw original bytes (`<key>.raw.json`) atomically (`tmp` + `os.replace`) under `dircue-cache-meta-v3` (declining incomplete writes without paired raw bytes or valid 64-hex `origin_snapshot_sha256`). Separate static content-keyed caching (`static-content-v1`, for offline `syft` where output depends purely on committed manifest/lockfile bytes) from resolved-graph caching (`resolved-v1`, for resolving/build tools), which additionally requires **no floating, moving, or contradicted versions**: for npm lockfiles, verify from the committed `package-lock.json` v2/v3 Git blob that every direct, transitive, installed optional, and peer dependency satisfies its declared semver range (rejecting prerelease range matches conservatively and keeping missing platform-optional packages distinct from installed incompatible ones), and check differing root declarations against the committed `package.json` as well. Refuse resolved reuse on any contradiction, even for an exact pin. When unlocked or lacking verified installed-graph proof without contradiction, apply an exact-pin allowlist blocking Maven `-SNAPSHOT`/`LATEST`/`RELEASE`/ranges (`[1,3)`), Gradle dynamic specs in `unit.gradle_dependencies` (`1.+`, `latest.release`, `latest.integration`), NuGet wildcards and plain minimum versions (`1.0.0`, while admitting exact `[1.0.0]`), npm `^`/`~`/`1.x`/`1.2`/tags, Python `requests>=2.0`, and Cargo bare `1.2.3` or incomplete `=1`/`=1.2` (while admitting exact `=1.2.3`). On lookup, bind `caller_claims_resolved` to the producing adapter's actual contract (for static, `cdxgen`, `osv-scanner`, and resolving tools alike), require an observed `provenance.exit_code` matching the adapter's `ok_exit_codes`, treat sidecar `producer` labels as confidence-reducing strings only (never upgrading `unknown` to `complete`, crashing on non-string values, or passing `--require-complete`), and reject mismatched `extra_input_digests` or `materialization_mode`:

```text
SHA-256(
  unit_id + fingerprint.digest + fingerprint.rule_set + adapter_version
  + tool + composite_tool_digest + redacted_normalized_argv + osv_setup
  + scope + framework + runtime
  + unit_context_sha256 + all_member_contexts
  + extra_input_digests (unit Git tree OID for source-reading tools; complete nested target digests for directory scans)
  + freshness_bucket
  + materialization_mode
)
```

> **Cache write security:** Grant **write** access to the shared cache only on trusted default-branch runners. Run pull-request lanes with `--cache-read-only` so an untrusted pull request can never poison cache entries read by main-branch builds.

See [INCREMENTAL_SBOM_HARMONIZATION.md](INCREMENTAL_SBOM_HARMONIZATION.md) for the full cache and incremental update protocol.

---

## 5. Stage 4: Isolated Assembly, Offline Verification, Signing, and Benchmarking

### Keep unit graphs isolated when assembling a combined SBOM

Prefer keeping one SBOM per unit as your primary artifact. If a downstream consumer requires one repository-wide CycloneDX file:
- **Never deduplicate or merge graph nodes across units by PURL.** Merging `lib@1.0.0` across two services fabricates false reachability between unrelated transitive children.
- Use a strictly **injective (one-to-one)** `bom-ref` remap prefixed from the unit's canonical subject key (`{unit_id};scope={scope}[;framework=...][;runtime=...]#<local-ref>`), disambiguating collisions deterministically so edges never overwrite each other. Normalize fields and paths **before** hashing unnamed components or canonicalizing flat UUID refs, so different temporary checkout paths never alter delivered IDs.
- Attach a repository-level `metadata.component` root depending on each unit root. If you use `cyclonedx-cli merge`, use `--hierarchical` with `--name`, `--version`, and a root component in every input; flat merge does not remap colliding `bom-ref`s.
- Preserve `services`, `provides`, nested `components`, `scope`, `licenses`, `cpe`, OS qualifiers (`arch`, `distro`, `epoch`), and conflicting hashes. Keep raw reports and cached originals private; in every publishable projection (`subjects/*.cdx.json`, `merged.cdx.json`, `harmonized.cdx.json`, and `bundle.json`), apply a **publishable property allowlist** (`dircue:example:`, `syft:`, `cdx:`, `osv:`, `osv-scanner:`, `aquasecurity:`, withholding unknown arbitrary properties as `non_allowlisted_property_withheld`) paired with full structured redaction across all remaining strings, properties, and `bom-ref`s: strip credentials across all URL schemes, protocol-relative URLs (`//user:pass@host`), empty-authority `file:///...?token=...`, entire `Authorization:`/`Proxy-Authorization:` header values (`Basic`, `Bearer`, `token`, multi-parameter `Digest`), compound secret assignments (`aws_secret_access_key=...`, `token="..."`), JSON-in-string secret keys (`"password":"..."`), snake_case, camelCase, and acronym-prefixed sensitive property names (`DBPassword`, `GHToken`, `accessToken`, `clientSecret`, `api_key`), ambiguous `@` path/query/fragment segments (`[redacted-ambiguous-url]`), host-local `file:` PURL qualifiers (withheld before canonical ID hashing so outputs stay identical across checkout mount points while portable qualifiers such as `type=jar` survive), and percent-encoded credential-bearing PURLs anywhere in `purl` or opaque `bom-ref` strings (such as `node-1:pkg:maven/...?repository_url=...`, while preserving valid scoped npm PURLs such as `pkg:npm/%40acme/api@1.0.0`). Apply the same checks to nested properties and any verbatim baseline. Withhold historical `pedigree` locations separately (`historical_locations_withheld`) so they cannot establish occurrences in the current checkout. Strip invalidated `signature` blocks recursively across nested components, services, and `pedigree` trees (`ancestors`/`descendants`/`variants`, recording `not-carried: component_signature`), and record any dropped top-level sections (`annotations`, `vulnerabilities`, `formulation`, `signature`) explicitly.

### Validate generator outputs and default completeness to `unknown`

Never trust exit code `0` alone. Apply the same admission checks identically across fresh generator output, cache lookups, and saved baselines:
1. Validate every original, cached, baseline, verbatim, subject, and delivered document automatically at runtime against the bundled offline official CycloneDX `1.5`, `1.6`, or `1.7` JSON Schemas (including `spdx.schema.json`, `jsf-0.82.schema.json`, `cryptography-defs.schema.json`, and spec-specific hash algorithms such as CycloneDX `1.7` `Streebog-256`/`Streebog-512` derived from the vendored definitions), failing closed if schema files are absent, in addition to checking empty output, 16 MiB cap, nesting cap, array/element section types (including `vulnerabilities`), `specVersion <= target`, strict RFC 3339 timestamps (offset hours `00-23` and offset minutes `00-59`), property names, license choice exclusivity, document-wide duplicate/empty `bom-ref`s (including `metadata.supplier` and `compositions`), duplicate dependency entries, and **separate typed target reference sets** (`dependencies[].dependsOn`/`provides` and `compositions[].assemblies`/`dependencies` must reference actual `components` or `services` graph nodes, never `supplier` or metadata `bom-ref`s, while `compositions[].vulnerabilities` must reference declared `vulnerabilities[].bom-ref`s). (Linux CI also cross-validates the full example suites with pinned upstream `jsonschema` + `referencing` and explicit `uri` + `date-time` format checkers; note that optional JSON Schema format checks are supplemental to explicit runtime validators.)
2. Rebase nested component locations strictly once in a single traversal, validate file locations strictly against the unit's observed manifests and observed associated lockfiles from `snapshot.json` (allowing `:`/`!/` member chains **only** under observed archive paths and rejecting invented chains under manifests such as `pom.xml:some/other.jar` or `pom.xml:../bad`; never admitting arbitrary sibling files or unobserved lockfile basenames; propagating uncertainty via `location_outside_repository` and `unobserved_location_withheld` doubts whenever **any** occurrence on a node fails rebasing or is unobserved, even alongside a valid location, so coverage never falsely reports `complete`), reject reports whose only locations escape the repository (`..`), reject foreign unit files, normalize equivalent scoped npm roots (`@scope/name` vs. split `group`/`name`), normalize PURL scheme and type case-insensitively before checking ecosystem compatibility and coordinates (rejecting `PKG:nuget/api@1.0.0` and `pkg:Npm/foreign@1.0.0` on an `npm:` unit), and compare every positively known root identity field (`group`, `name`, literal `version`, and PURL coordinates) against the unit's declared project(s) with no wildcard fallback so contradictory root PURLs are rejected before stopping fallback. Preserve Maven requirement presence and state separately: allow parent inheritance only for genuinely omitted coordinates with a valid 3-part declared parent, and preserve uncertainty (`root_identity_unverified`) for explicitly unresolved coordinates (`<version/>`, `<groupId/>`, `${revision}`), omitted coordinates without a valid parent, units where the snapshot exposes no root tuple (such as `.csproj`), or a producer claiming resolution with only a `type="file"` root.
3. **Start every claim at `unknown`, never `complete`.** Producer sidecar metadata may only reduce confidence, never upgrade `unknown` to `complete`. Require `supported_match` (never promoting `indeterminate` presence to corroborated), verify graph closure strictly across **graph nodes** (top-level components, nested `components`, and `services`, requiring every component and service to carry a `bom-ref` and adjacency entry while excluding non-graph metadata `bom-ref`s on licenses, occurrences, or suppliers), and check `conflicting_identities`, `hash_conflict`, `graph_incomplete`, `unresolved_refs`, `opaque_nodes`, and every binding's `source_status`, `root_status`, and `context_status`.
4. **Preserve raw originals cleanly across cache hits and fallbacks:** return each accepted slice paired with its own verified original bytes (never taking bytes from a preceding failed attempt), and verify the finished bundle via `read_bundle()` before reporting success.

### Offline verification (`dircue reconcile`)

Audit **both** each per-unit slice (batched within `dircue`'s 32-report, 64 MiB, 1,024-binding limits) and the exact final delivered `merged.cdx.json` bytes, making the final reconciliation **strictly authoritative**: if final reconciliation contradicts any slice or aggregate claim, downgrade the affected slice and aggregate, regenerate `bindings.json` over the new bytes, and re-audit.

```sh
dircue reconcile /tmp/sbom-base/snapshot.json \
  --attach cyclonedx-json=/tmp/sbom-base/merged.cdx.json \
  --bindings /tmp/sbom-base/bindings.json \
  --max-components 100000 --max-edges 250000 --max-visits 1000000 --max-rows 65536 \
  --json > /tmp/reconciliation.json
```

Pay attention to `dircue reconcile`'s default bounds on large repositories (see [RECONCILE.md](../RECONCILE.md)): defaults are `25,000` components and `8,192` result rows. Raise `--max-components`, `--max-edges`, `--max-visits`, and `--max-rows` explicitly and check `omitted_rows`/`omitted_components`/`omitted_edges`/`omitted_traversals` before treating an audit as complete.

### Signing and attesting delivered SBOMs

Sign the final verified bytes **after** `dircue reconcile` succeeds (never reuse a raw producer signature over transformed or remapped bytes). For file artifacts, use `cosign sign-blob` or `cosign attest-blob --type cyclonedx` (note that `cosign attest` is for container images, not files).

> **Public transparency log warning:** Keyless Sigstore signing records the signer's OIDC identity and artifact digest in the **public Rekor transparency log permanently**. For private repositories where signer or workflow identities are sensitive, sign with an internal/private key and check whether your `cosign` command disables public transparency-log upload (`--tlog-upload=false` where appropriate for private verification).

### Measuring real generator accuracy (like-for-like)

Before locking in generator rankings, benchmark candidate generators on representative repositories using **like-for-like** runtime-scoped ground truth from each package manager on the same OS/architecture and build flags:

| Ecosystem | Like-for-like package-manager reference | Caveats to match across both sides |
| --- | --- | --- |
| Maven | `mvn dependency:tree -Dscope=runtime -DoutputType=json` | Match active profiles (`-P`) and compile+runtime scope (`provided`/`test`/`system` excluded for runtime). |
| npm | `npm ls --omit=dev --all --json` | Match optional/peer handling and workspace filters. |
| .NET / NuGet | `dotnet list package --include-transitive --framework <TFM> --format json` | Compare one `(framework, runtime)` pair at a time (`packages.lock.json` matches restore target). |
| Go | `go list -deps -json ./...` (mapped to containing modules via `Module`) | Do **not** use `go list -m all` as runtime ground truth; `go list -m all` includes pruned and test-only modules that the built binary never imports. |
| Cargo | `cargo metadata --format-version 1 --filter-platform <triple>` | Filter `resolve.nodes` to normal (non-dev, non-build) edges for the target platform and active `--features`. |

Measure missed packages, extra packages, direct-edge accuracy, runtime, and failure modes per generator version, and re-run the benchmark whenever upgrading a pinned generator image.

---

## 6. Runnable Reference Orchestrator, Schemas, and Real Tool Captures

The self-contained, zero-runtime-dependency Python reference implementation and offline CI test suite live in [`docs/examples/sbom-pipeline/`](../examples/sbom-pipeline/):

- [`orchestrate.py`](../examples/sbom-pipeline/orchestrate.py): CLI and library implementing Stages 1 to 4, bounded streaming raw Git blob export (`CommandRunner` with empty `cwd`, empty `HOME`, immediate attempt cleanup, locked `--config`, `SYFT_GOLANG_USE_PACKAGES_LIB=false`, `SYFT_CHECK_FOR_APP_UPDATE=false`, credential-bearing proxy refusal for non-static runs, and Go-tool-scoped env vars), three orthogonal permissions (`--allow-network-resolvers`, `--allow-public-lookups`, `--allow-build-execution`) with incomplete registry/namespace refusal, `--osv-setup A|B|C|D`, `--cache-dir`/`--cache-read-only`, nonempty `--out` refusal, and portable hash-checked `bundle.json` export.
- [`sbom_slices.py`](../examples/sbom-pipeline/sbom_slices.py): whole-unit `Slice` model, shared head configuration planner, CycloneDX 1.5/1.6/1.7 validation (including official SPDX IDs, spec-specific hash hex lengths, document-wide `bom-ref` uniqueness, and RFC 3339 timestamps), injective `bom-ref` remapping, deterministic flat UUID canonicalization, multi-scheme URL/secret/property and recursive pedigree signature sanitization, strict paired-original `FingerprintCache`, and authoritative batched `dircue reconcile` auditing.
- [`descriptors/`](../examples/sbom-pipeline/descriptors/all-tiers.json): `tier1-syft.json`, `tier2-build-aware.json`, `all-tiers.json`, and `cyclonedx-init.gradle` (3.6.1).
- [`schemas/`](../examples/sbom-pipeline/schemas/README.md): vendored Apache-2.0 official CycloneDX `1.5`, `1.6`, and `1.7` JSON Schemas (`bom-1.5/1.6/1.7.schema.json`, `spdx.schema.json`, `jsf-0.82.schema.json`, `cryptography-defs.schema.json`) validated offline on every test run.
- [`pinned-outputs/`](../examples/sbom-pipeline/pinned-outputs/provenance.json): genuine, unedited tool captures generated directly from [`fixtures/polyglot-demo/`](../examples/sbom-pipeline/fixtures/polyglot-demo/) by `cyclonedx-gomod` v1.12.0 (CycloneDX 1.5), `syft` v1.58.0 (CycloneDX 1.6), and `osv-scanner` v2.8.1 Setup B (CycloneDX 1.7, raw unedited output with empty `HOME`), plus a non-duplicated hash-pinned reference to [`tests/syft-oracle/fixtures/multi.syft.json`](../../tests/syft-oracle/fixtures/multi.syft.json) (Syft JSON `16.1.10`).
- [`test_pipeline.py`](../examples/sbom-pipeline/test_pipeline.py), [`test_cache.py`](../examples/sbom-pipeline/test_cache.py), [`test_publication.py`](../examples/sbom-pipeline/test_publication.py), [`test_runner.py`](../examples/sbom-pipeline/test_runner.py): offline acceptance suites exercising routing, privacy/publication boundaries on delivered bytes, dispatch/export isolation, manifest conditions, reconciliation contradictions, schema validation, real captures, and CLI flows against the real `dircue` v2.0.0 binary.

Run the offline suite against any built `dircue` binary:

```sh
DIRCUE_CANDIDATE=/path/to/dircue python3 -m unittest discover -s docs/examples/sbom-pipeline -p 'test_*.py' -v
```

Omit `DIRCUE_CANDIDATE` to build `dircue` automatically from the current Go checkout.

## Related Documentation

- [Incremental SBOM Harmonization Guide](INCREMENTAL_SBOM_HARMONIZATION.md) (companion v2.0.0 guide)
- [One repository snapshot](../SNAPSHOT.md) · [Saved target inventory](../TARGETS.md) · [Offline report reconciliation](../RECONCILE.md)
- [Dependency inputs](../RESOLUTION.md) · [Lockfile observations](../LOCKFILES.md) · [Supported package managers](../PACKAGE_MANAGERS.md) · [Package namespaces](../NAMESPACES.md) · [Scoped inputs](../SCOPED_INPUTS.md)
