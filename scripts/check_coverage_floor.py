#!/usr/bin/env python3
"""Fail if first-party statement coverage is below the committed floor."""
import argparse
from decimal import Decimal, InvalidOperation
from pathlib import Path
import re
import sys

EXCLUDED = ('/third_party/', '/internal/jsonschema/', '/internal/codemetrics/internal/sccprocessor/')
ROW = re.compile(r'^(.+):\d+\.\d+,\d+\.\d+ ([0-9]+) ([0-9]+)$')

def measure(profile: str) -> tuple[int, int]:
    lines = profile.splitlines()
    if not lines or lines[0] not in ('mode: set', 'mode: count', 'mode: atomic'):
        raise ValueError('invalid coverage profile header')
    covered = total = 0
    for line in lines[1:]:
        match = ROW.fullmatch(line)
        if not match:
            raise ValueError('invalid coverage profile row')
        name, statements, count = match.groups()
        if not name.startswith('github.com/war-and-code/dircue/'):
            raise ValueError('unexpected coverage package')
        if any(part in '/' + name for part in EXCLUDED):
            continue
        total += int(statements)
        if int(count):
            covered += int(statements)
    if not total:
        raise ValueError('coverage profile has no first-party statements')
    return covered, total

def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('profile', type=Path)
    parser.add_argument('--floor', type=Path, default=Path('tests/ci/coverage-floor.txt'))
    args = parser.parse_args()
    try:
        floor = Decimal(args.floor.read_text(encoding='utf-8').strip())
        if not floor.is_finite() or floor < 0 or floor > 100:
            raise ValueError('floor must be between 0 and 100')
        covered, total = measure(args.profile.read_text(encoding='utf-8'))
        percent = Decimal(100) * covered / total
        print(f'First-party statement coverage: {covered}/{total} = {percent:.3f}% (floor {floor}%)')
        if percent < floor:
            raise ValueError('coverage below floor')
        return 0
    except (OSError, ValueError, InvalidOperation) as error:
        print(f'coverage floor: {error}', file=sys.stderr)
        return 1

if __name__ == '__main__':
    raise SystemExit(main())
