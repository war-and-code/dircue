#!/usr/bin/env python3
"""Measure --stats-json overhead on the checked-in compact map corpus.

No timing threshold is enforced. Each enabled/disabled pair uses the same
fixture; order alternates and fixture order rotates between rounds.
"""

import argparse
import hashlib
import json
import math
import os
from pathlib import Path
import platform
import random
import statistics
import subprocess
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
FIXTURES = HERE / "fixtures"
MAX_OUTPUT = 16 << 20


def digest_file(filename):
    with filename.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def corpus_identity(root, ids):
    h = hashlib.sha256()
    for name in sorted(ids):
        directory = root / name
        if directory.is_symlink() or not directory.is_dir():
            raise ValueError(f"missing or unsafe fixture: {name}")
        for filename in sorted(directory.rglob("*")):
            if filename.is_symlink():
                raise ValueError(f"symlink excluded from fixture: {filename}")
            if filename.is_file():
                relative = filename.relative_to(root).as_posix().encode()
                h.update(len(relative).to_bytes(8, "big"))
                h.update(relative)
                h.update(bytes.fromhex(digest_file(filename)))
    return h.hexdigest()


def read_fixtures(root):
    manifest = json.loads((root / "manifest.json").read_text(encoding="utf-8"))
    ids = [item["id"] for item in manifest["fixtures"]]
    if (
        not ids
        or len(ids) != len(set(ids))
        or any(not x or x in (".", "..") or "/" in x or "\\" in x for x in ids)
    ):
        raise ValueError("invalid fixture manifest")
    return ids


def run_one(binary, fixture, enabled, stats_path, timeout):
    argv = [str(binary), "map", "--source", "directory", "--json", "--workers", "1"]
    if enabled:
        argv.extend(["--stats-json", str(stats_path)])
    argv.append(str(fixture))
    start = time.perf_counter_ns()
    result = subprocess.run(
        argv, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=timeout
    )
    elapsed = time.perf_counter_ns() - start
    if result.returncode != 0 or len(result.stdout) > MAX_OUTPUT:
        raise ValueError(
            f"{fixture.name}: run failed ({result.returncode}): {result.stderr[:512]!r}"
        )
    try:
        document = json.loads(result.stdout)
    except (ValueError, UnicodeError) as e:
        raise ValueError(f"{fixture.name}: invalid map JSON") from e
    if (
        not isinstance(document, dict)
        or document.get("kind") != "map"
        or not document.get("schema_version")
    ):
        raise ValueError(f"{fixture.name}: invalid map envelope")
    if enabled:
        try:
            stats = json.loads(stats_path.read_bytes())
        except (OSError, ValueError) as e:
            raise ValueError(
                f"{fixture.name}: missing or invalid stats document"
            ) from e
        if stats.get("kind") != "run-stats" or not isinstance(
            stats.get("deterministic_costs"), dict
        ):
            raise ValueError(f"{fixture.name}: invalid stats envelope")
        stats_path.unlink()
    return elapsed, hashlib.sha256(result.stdout).hexdigest()


def estimate(rounds, bootstrap=10000, seed=1218):
    """Ratio of total paired runtimes; bootstrap resamples whole rounds."""
    if not rounds or any(a <= 0 or b <= 0 for a, b in rounds):
        raise ValueError("positive paired runtimes required")

    def pct(pairs):
        base = sum(a for a, _ in pairs)
        enabled = sum(b for _, b in pairs)
        return 100 * (enabled / base - 1)

    result = pct(rounds)
    rng = random.Random(seed)
    samples = sorted(
        pct([rounds[rng.randrange(len(rounds))] for _ in rounds])
        for _ in range(bootstrap)
    )
    lo, hi = (
        samples[int(0.025 * (bootstrap - 1))],
        samples[int(0.975 * (bootstrap - 1))],
    )
    return result, lo, hi


def run(binary, fixture_root, ids, warmups, rounds, timeout):
    baseline = {}
    rows = []
    with tempfile.TemporaryDirectory(prefix="dircue-stats-overhead-") as tmp:
        stats_path = Path(tmp) / "stats.json"
        for r in range(-warmups, rounds):
            order = ids[r % len(ids) :] + ids[: r % len(ids)]
            totals = {"disabled": 0, "enabled": 0}
            for fixture in order:
                enabled_first = (r + ids.index(fixture)) % 2 == 0
                for enabled in (enabled_first, not enabled_first):
                    elapsed, output_hash = run_one(
                        binary, fixture_root / fixture, enabled, stats_path, timeout
                    )
                    old = baseline.setdefault(fixture, output_hash)
                    if output_hash != old:
                        raise ValueError(f"{fixture}: map changed across measured runs")
                    if r >= 0:
                        mode = "enabled" if enabled else "disabled"
                        totals[mode] += elapsed
                        rows.append(
                            {
                                "round": r,
                                "fixture": fixture,
                                "mode": mode,
                                "elapsed_ns": elapsed,
                                "first_in_pair": enabled == enabled_first,
                            }
                        )
            if r >= 0:
                yield totals["disabled"], totals["enabled"], rows
                rows = []


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--binary", type=Path, default=ROOT / ".cache/release-smoke/dircue")
    p.add_argument("--fixtures", type=Path, default=FIXTURES)
    p.add_argument("--warmups", type=int, default=2)
    p.add_argument("--rounds", type=int, default=20)
    p.add_argument("--timeout", type=float, default=60)
    p.add_argument("--output", type=Path)
    args = p.parse_args(argv)
    if (
        not 0 <= args.warmups <= 20
        or not 2 <= args.rounds <= 1000
        or not math.isfinite(args.timeout)
        or not 0 < args.timeout <= 600
    ):
        p.error("warmups 0..20, rounds 2..1000, timeout 0..600 required")
    binary, root = args.binary.resolve(strict=True), args.fixtures.resolve(strict=True)
    if not binary.is_file() or not os.access(binary, os.X_OK):
        p.error("binary must be an executable file")
    ids = read_fixtures(root)
    corpus_hash = corpus_identity(root, ids)
    binary_hash = digest_file(binary)
    rounds, rows = [], []
    for a, b, batch in run(binary, root, ids, args.warmups, args.rounds, args.timeout):
        rounds.append((a, b))
        rows.extend(batch)
    if corpus_identity(root, ids) != corpus_hash or digest_file(binary) != binary_hash:
        raise ValueError("binary or fixture corpus changed during measurement")
    overhead, low, high = estimate(rounds)
    receipt = {
        "schema_version": "1",
        "scope": "checked-in compact map fixtures; not the public repository corpus",
        "binary_sha256": binary_hash,
        "corpus_sha256": corpus_hash,
        "fixtures": ids,
        "workers": 1,
        "warmups": args.warmups,
        "rounds": args.rounds,
        "platform": platform.platform(),
        "python": platform.python_version(),
        "overhead_percent": overhead,
        "bootstrap_95_percent_interval": [low, high],
        "disabled_median_round_ms": statistics.median(a for a, _ in rounds) / 1e6,
        "enabled_median_round_ms": statistics.median(b for _, b in rounds) / 1e6,
        "round_totals_ns": [{"disabled": a, "enabled": b} for a, b in rounds],
        "runs": rows,
        "qualification": "observational timing; interval resamples paired rounds and does not cover systematic bias; no timing gate",
    }
    encoded = json.dumps(receipt, indent=2, sort_keys=True) + "\n"
    if args.output:
        args.output.write_text(encoded, encoding="utf-8")
    print(
        json.dumps(
            {k: v for k, v in receipt.items() if k not in ("runs", "round_totals_ns")},
            indent=2,
            sort_keys=True,
        )
    )
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, ValueError, subprocess.SubprocessError) as e:
        print(f"stats overhead: {e}", file=sys.stderr)
        raise SystemExit(1)
