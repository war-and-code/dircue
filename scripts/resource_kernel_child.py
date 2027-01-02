#!/usr/bin/env python3
"""Container-side probe: execute one selected binary under Docker's cgroup."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import resource
import subprocess
import tempfile
import time

CGROUP = Path('/sys/fs/cgroup')
MAX_OUTPUT = 64 << 20

def read_cgroup(name):
    try:
        return (CGROUP / name).read_text(encoding='ascii').strip()
    except OSError:
        return None

def run_probe(command, timeout):
    before = {name: read_cgroup(name) for name in ('memory.max', 'memory.peak', 'memory.events', 'cpu.max')}
    start = time.monotonic()
    with tempfile.TemporaryFile() as out, tempfile.TemporaryFile() as err:
        try:
            child = subprocess.run(command, stdout=out, stderr=err, timeout=timeout, check=False)
            status = child.returncode
            timed_out = False
        except subprocess.TimeoutExpired:
            status = None
            timed_out = True
        out_size = out.tell()
        err_size = err.tell()
        valid = False
        tree = coverage = digest = None
        if not timed_out and status == 0 and out_size <= MAX_OUTPUT:
            out.seek(0)
            data = out.read(MAX_OUTPUT + 1)
            try:
                report = json.loads(data)
                valid = isinstance(report, dict) and report.get('kind') == 'map'
                tree = report.get('source', {}).get('tree')
                coverage = report.get('status')
                digest = hashlib.sha256(data).hexdigest()
            except (ValueError, UnicodeError):
                pass
    after = {name: read_cgroup(name) for name in ('memory.max', 'memory.peak', 'memory.events', 'cpu.max')}
    return {'page_size_bytes': os.sysconf('SC_PAGE_SIZE'), 'exit_code': status, 'timed_out': timed_out, 'valid_map': valid,
            'source_tree': tree, 'map_status': coverage, 'map_sha256': digest,
            'stdout_bytes': out_size, 'stderr_bytes': err_size,
            'wall_seconds': time.monotonic() - start,
            'peak_rss_bytes': resource.getrusage(resource.RUSAGE_CHILDREN).ru_maxrss * 1024,
            'cgroup_before': before, 'cgroup_after': after}

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--tree', required=True)
    parser.add_argument('--preset', choices=('balanced', 'low-memory'), required=True)
    parser.add_argument('--memory-limit', default='256MiB')
    parser.add_argument('--timeout', type=int, default=600)
    args = parser.parse_args()
    if not 1 <= args.timeout <= 3600:
        parser.error('timeout must be 1..3600 seconds')
    command = ['/candidate/dircue', 'map', '--source', 'git', '--tree', args.tree,
               '--preset', args.preset, '--memory-limit', args.memory_limit, '--json', '/input']
    report = run_probe(command, args.timeout)
    print(json.dumps(report, sort_keys=True), flush=True)
    return 0 if report['valid_map'] and report['source_tree'] == args.tree else 1

if __name__ == '__main__':
    raise SystemExit(main())
