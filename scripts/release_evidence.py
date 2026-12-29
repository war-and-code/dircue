"""Verify, prepare and attach release-quality evidence without publishing."""

import argparse
import hashlib
import importlib.util
import json
import math
import re
import statistics
from pathlib import Path

import draft_release as draft
import wheels

SYFT_IMAGE = "anchore/syft@sha256:500e2d872ac019436926e8322b4fc1f39441d94d21f6f4046c6ff29b30e8cb02"
NAMES = draft.SBOM_NAMES
REBUILD_SCOPE = (
    "linux-amd64 core archive; native Linux build independently rebuilt on macOS"
)
MAX_EVIDENCE = 32 * 1024 * 1024


def document(data):
    def unique_fields(pairs):
        result = dict(pairs)
        draft.checked(len(result) == len(pairs), "duplicate JSON member")
        return result

    def finite(value):
        number = float(value)
        draft.checked(math.isfinite(number), "nonfinite JSON number")
        return number

    obj = json.loads(
        data, object_pairs_hook=unique_fields, parse_float=finite, parse_constant=finite
    )
    draft.checked(isinstance(obj, dict), "expected a JSON object")
    return obj


def read(path):
    if not path.is_file() or path.is_symlink() or path.stat().st_size > MAX_EVIDENCE:
        raise ValueError(f"missing, nonregular or oversized evidence: {path.name}")
    return path.read_bytes()


def hash_file(path):
    if (
        not path.is_file()
        or path.is_symlink()
        or path.stat().st_size > draft.MAX_ARCHIVE_BYTES
    ):
        raise ValueError(f"invalid asset: {path.name}")
    h = hashlib.sha256()
    with path.open("rb") as f:
        for block in iter(lambda: f.read(1024 * 1024), b""):
            h.update(block)
    return h.hexdigest()


def hash_bytes(value):
    return hashlib.sha256(value).hexdigest()


def core_info(folder, version, commit):
    prov, _, _, loaded = wheels.load_release(folder)
    draft.checked(
        prov["version"] == version
        and prov["git_revision"] == commit
        and len(loaded) == 1,
        "core identity mismatch",
    )
    row, payload, _ = loaded[0]
    draft.checked(
        row["os"] == "linux" and row["arch"] == "amd64", "expected linux/amd64 core"
    )
    return row, payload


def compare(reference, rebuilt, version, commit):
    left, _ = core_info(reference, version, commit)
    right, _ = core_info(rebuilt, version, commit)
    draft.checked(left["name"] == right["name"], "rebuild archive name mismatch")
    a, b = hash_file(reference / left["name"]), hash_file(rebuilt / right["name"])
    draft.checked(
        a == left["sha256"] and b == right["sha256"],
        "archive provenance checksum mismatch",
    )
    draft.checked(a == b, "independent archive rebuild differs")
    return {
        "schema_version": "1.0.0",
        "version": version,
        "commit": commit,
        "status": "match",
        "scope": REBUILD_SCOPE,
        "archive": left["name"],
        "sha256": a,
    }


def prepare(candidate, output, version, commit):
    draft.release.require_fresh(output)
    row, core = core_info(candidate / "core", version, commit)
    worker_name = f"dircue-structural-worker_{version}_linux-amd64.tar.gz"
    worker, payload = draft.verify_worker(
        candidate / "worker" / worker_name, "linux-amd64", version, commit
    )
    output.mkdir(parents=True)
    for directory in ("core", "worker"):
        (output / directory).mkdir()
    (output / "core/dircue").write_bytes(core["dircue"])
    (output / "core/dircue").chmod(0o755)
    for name in ("Cargo.toml", "Cargo.lock"):
        (output / "worker" / name).write_bytes(payload["source/" + name])
    (output / "worker/dircue-structural-worker").write_bytes(
        payload["dircue-structural-worker"]
    )
    return {
        "core_sha256": row["binary_sha256"],
        "worker_sha256": worker["binary_sha256"],
        "worker_lock_sha256": hash_bytes(payload["source/Cargo.lock"]),
    }


def validate_sbom(name, data, version, binary_sha):
    """Check the pinned generator's document shape and subject, not full spec conformance."""
    obj = document(data)
    draft.checked(name in NAMES, "unexpected SBOM")

    def has_strings(row, *keys):
        return isinstance(row, dict) and all(
            isinstance(row.get(k), str) and row[k].strip() for k in keys
        )

    subject = f"dircue-{name.split('.')[0]}-{binary_sha}"
    if name.endswith(".spdx.json"):
        packages = obj.get("packages")
        draft.checked(
            obj.get("spdxVersion") == "SPDX-2.3"
            and obj.get("SPDXID") == "SPDXRef-DOCUMENT"
            and obj.get("name") == subject
            and isinstance(packages, list)
            and len(packages) > 1
            and all(
                has_strings(p, "name", "SPDXID", "downloadLocation") for p in packages
            )
            and len({p["SPDXID"] for p in packages}) == len(packages),
            "invalid or empty SPDX document",
        )
        roots = [
            p["SPDXID"]
            for p in packages
            if p["name"] == subject and p.get("versionInfo") == version
        ]
        draft.checked(
            len(roots) == 1
            and any(
                r.get("spdxElementId") == obj["SPDXID"]
                and r.get("relationshipType") == "DESCRIBES"
                and r.get("relatedSpdxElement") == roots[0]
                for r in obj.get("relationships", [])
                if isinstance(r, dict)
            ),
            "SPDX subject mismatch",
        )
    else:
        root = obj.get("metadata", {}).get("component", {})
        components = obj.get("components")
        draft.checked(
            obj.get("bomFormat") == "CycloneDX"
            and obj.get("specVersion") == "1.7"
            and type(obj.get("version")) is int
            and obj["version"] == 1
            and root.get("name") == subject
            and root.get("version") == version
            and isinstance(components, list)
            and components
            and all(has_strings(p, "name", "type", "bom-ref") for p in components)
            and len({p["bom-ref"] for p in components}) == len(components),
            "invalid or empty CycloneDX document",
        )
        if name == "core.cdx.json":
            draft.checked(
                any(
                    p["type"] == "library"
                    and isinstance(p.get("purl"), str)
                    and re.fullmatch(
                        r"pkg:golang/(?:[^/@\s]+/)+[^/@\s]+@[^@\s]+", p["purl"]
                    )
                    for p in components
                ),
                "core CycloneDX document lacks a versioned Go module dependency",
            )


def benchmark_harness():
    spec = importlib.util.spec_from_file_location(
        "release_benchmark", draft.ROOT / "tests/bench/run.py"
    )
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def validate_benchmark(bench, candidate_sha):
    harness = benchmark_harness()
    manifest = read(draft.ROOT / "tests/bench/scenarios.json")
    expected = document(manifest)["scenarios"]
    inputs = {
        s["name"]: {
            path: harness.digest_tree(draft.ROOT, path, s.get("exclude", []))
            for path in s["inputs"]
        }
        for s in expected
    }
    binaries = bench.get("binaries", {})
    baseline = binaries.get("baseline", {}).get("sha256", "")
    method = bench.get("methodology", {})
    scenarios = bench.get("scenarios", [])
    draft.checked(
        bench.get("schema_version") == "1.0.0"
        and bench.get("passed") is True
        and bench.get("performance_passed") is None
        and bench.get("corpus_inputs_before")
        == bench.get("corpus_inputs_after")
        == inputs
        and bench.get("status") == "complete"
        and bench.get("manifest_sha256") == hash_bytes(manifest)
        and binaries.get("candidate", {}).get("sha256") == candidate_sha
        and re.fullmatch(r"[0-9a-f]{64}", baseline)
        and baseline != candidate_sha
        and type(method.get("runs")) is int
        and method["runs"] == 3
        and type(method.get("warmup")) is int
        and method["warmup"] == 1
        and [s["name"] for s in scenarios] == [s["name"] for s in expected],
        "benchmark identity, scenario inventory or status mismatch",
    )
    medians = {}
    for scenario, plan in zip(scenarios, expected, strict=True):
        name = plan["name"]
        draft.checked(
            scenario.get("inputs") == inputs[name]
            and scenario.get("excluded_input_paths") == plan.get("exclude", [])
            and scenario.get("env_overrides") == plan.get("env", {})
            and scenario.get("provenance") == plan.get("provenance", {}),
            "benchmark scenario inputs mismatch",
        )
        outputs = scenario["outputs"]
        signature = outputs["baseline"]
        draft.checked(
            signature == outputs["candidate"]
            and type(signature.get("exit_code")) is int
            and signature["exit_code"] == 0
            and all(
                type(signature.get(stream + "_bytes")) is int
                and signature[stream + "_bytes"] >= 0
                and re.fullmatch(r"[0-9a-f]{64}", signature.get(stream + "_sha256", ""))
                for stream in ("stdout", "stderr")
            ),
            "invalid benchmark preflight",
        )
        medians[name] = {}
        cwd = harness.resolve_cwd(plan.get("cwd", "{corpus}"), draft.ROOT)
        args = [harness.expand(arg, draft.ROOT, cwd) for arg in plan["args"]]
        for role in ("baseline", "candidate"):
            draft.checked(
                scenario["commands"][role]
                == {
                    "argv": [binaries[role]["path"], *args],
                    "cwd": str(cwd),
                },
                "benchmark command mismatch",
            )
            timing = scenario["timing"][role]
            samples = timing["samples"]
            draft.checked(
                timing["runs"] == len(samples) == method["runs"],
                "incomplete benchmark timings",
            )
            for index, sample in enumerate(samples):
                time = sample.get("seconds")
                draft.checked(
                    type(sample.get("iteration")) is int
                    and sample["iteration"] == index
                    and sample.get("order")
                    == (
                        ["baseline", "candidate"]
                        if index % 2 == 0
                        else ["candidate", "baseline"]
                    )
                    and type(time) in (int, float)
                    and math.isfinite(time)
                    and time > 0
                    and all(sample.get(k) == v for k, v in signature.items()),
                    "invalid benchmark sample",
                )
            summary = harness.timing_summary(samples)
            draft.checked(
                all(timing.get(key) == value for key, value in summary.items()),
                "benchmark timing summary mismatch",
            )
            medians[name][role] = summary["median_seconds"]
        pairs = [
            a["seconds"] / b["seconds"]
            for a, b in zip(
                scenario["timing"]["baseline"]["samples"],
                scenario["timing"]["candidate"]["samples"],
            )
        ]
        draft.checked(
            scenario.get("paired_speedups") == pairs
            and scenario.get("paired_speedup_median") == statistics.median(pairs),
            "benchmark paired timings mismatch",
        )
    return medians


def finalize(assets, evidence, version, commit):
    receipt_path = assets / "release-candidate.json"
    receipt = document(read(receipt_path))
    draft.checked(
        receipt["version"] == version
        and receipt["commit"] == commit
        and receipt["draft_only"] is True,
        "release receipt identity mismatch",
    )
    sums = draft.checksums(read(assets / "SHA256SUMS"))
    draft.checked(
        set(sums) == {p.name for p in assets.iterdir()} - {"SHA256SUMS"},
        "asset inventory mismatch",
    )
    for name, expected in sums.items():
        draft.checked(hash_file(assets / name) == expected, "asset checksum mismatch")
    draft.checked(
        receipt["assets"] == {k: v for k, v in sums.items() if k != receipt_path.name},
        "receipt asset inventory mismatch",
    )
    additions = {
        name: read(evidence / name)
        for name in draft.QUALITY_NAMES
        if name != "release-quality.json"
    }
    rebuild = document(additions["reproducibility.json"])
    archive = f"dircue_{version}_linux_amd64.tar.gz"
    draft.checked(
        rebuild.get("schema_version") == "1.0.0"
        and rebuild.get("scope") == REBUILD_SCOPE
        and rebuild.get("status") == "match"
        and rebuild.get("version") == version
        and rebuild.get("commit") == commit
        and rebuild.get("archive") == archive
        and archive in sums
        and sums[archive] == rebuild.get("sha256"),
        "rebuild proof mismatch",
    )
    rows = [p for p in receipt["platforms"] if p["platform"] == "linux-amd64"]
    draft.checked(len(rows) == 1, "expected one linux-amd64 platform")
    row = rows[0]
    worker_name = f"dircue-structural-worker_{version}_linux-amd64.tar.gz"
    worker, payload = draft.verify_worker(
        assets / worker_name, "linux-amd64", version, commit
    )
    core = wheels.archive_payload((assets / archive).read_bytes(), False)
    inputs = document(read(evidence / "inputs.json"))
    draft.checked(
        set(inputs) == {"core_sha256", "worker_sha256", "worker_lock_sha256"}
        and inputs.get("core_sha256")
        == row["core_sha256"]
        == hash_bytes(core["dircue"])
        and inputs.get("worker_sha256")
        == row["worker_sha256"]
        == worker["binary_sha256"]
        and inputs.get("worker_lock_sha256")
        == hash_bytes(payload["source/Cargo.lock"]),
        "SBOM input identity mismatch",
    )
    medians = validate_benchmark(
        document(additions["benchmark.json"]), row["core_sha256"]
    )
    for name in NAMES:
        validate_sbom(
            name, additions[name], version, inputs[name.split(".")[0] + "_sha256"]
        )
    metadata = {
        "schema_version": "1.0.0",
        "version": version,
        "commit": commit,
        "syft_image": SYFT_IMAGE,
        "scope": "SBOMs cover linux-amd64 core binary and worker binary plus committed Cargo lock; lock may include non-runtime dependencies",
        "quality_scope": "same-source differently packaged binaries; descriptive timings, no speedup or regression claim",
        "benchmark_median_seconds": medians,
        "sbom_inputs": inputs,
        "files": {k: hash_bytes(v) for k, v in sorted(additions.items())},
    }
    additions["release-quality.json"] = (json.dumps(metadata, indent=2) + "\n").encode()
    draft.checked(
        not (set(additions) & set(sums)), "evidence collides with existing assets"
    )
    for name, data in additions.items():
        (assets / name).write_bytes(data)
        receipt["assets"][name] = hash_bytes(data)
    receipt_path.write_text(json.dumps(receipt, indent=2) + "\n")
    sums = {p.name: hash_file(p) for p in assets.iterdir() if p.name != "SHA256SUMS"}
    (assets / "SHA256SUMS").write_text(
        "".join(f"{value}  {name}\n" for name, value in sorted(sums.items()))
    )


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("operation", choices=("compare", "prepare", "finalize"))
    p.add_argument("--version", required=True)
    p.add_argument("--commit", required=True)
    p.add_argument("--reference", type=Path)
    p.add_argument("--rebuilt", type=Path)
    p.add_argument("--candidate", type=Path)
    p.add_argument("--assets", type=Path)
    p.add_argument("--evidence", type=Path)
    p.add_argument("--output", type=Path)
    a = p.parse_args()
    required = {
        "compare": ("reference", "rebuilt", "output"),
        "prepare": ("candidate", "output"),
        "finalize": ("assets", "evidence"),
    }
    for name in required[a.operation]:
        if getattr(a, name) is None:
            p.error(f"{a.operation} requires --{name}")
    try:
        if not re.fullmatch(r"[0-9a-f]{40}", a.commit):
            raise ValueError("commit must be a full Git SHA")
        if a.operation == "compare":
            a.output.write_text(
                json.dumps(
                    compare(a.reference, a.rebuilt, a.version, a.commit), indent=2
                )
                + "\n"
            )
        elif a.operation == "prepare":
            print(json.dumps(prepare(a.candidate, a.output, a.version, a.commit)))
        else:
            finalize(a.assets, a.evidence, a.version, a.commit)
    except (
        OSError,
        ValueError,
        KeyError,
        TypeError,
        AttributeError,
        OverflowError,
    ) as e:
        p.exit(1, f"release evidence: {e}\n")


if __name__ == "__main__":
    main()
