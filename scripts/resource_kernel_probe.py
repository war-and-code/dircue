#!/usr/bin/env python3
"""Operator-run Linux-kernel preset measurement in read-only cgroup containers."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys

PIN = 'fe2ec83746e501645709761605c2464a44fd2929'
HERE = Path(__file__).resolve().parent

def git(checkout, *args):
    env = os.environ.copy()
    for name in ('GIT_DIR', 'GIT_WORK_TREE', 'GIT_COMMON_DIR', 'GIT_OBJECT_DIRECTORY', 'GIT_ALTERNATE_OBJECT_DIRECTORIES', 'GIT_INDEX_FILE'):
        env.pop(name, None)
    env.update(GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL=os.devnull)
    p = subprocess.run(['git', '-C', str(checkout), *args], stdout=subprocess.PIPE,
                       stderr=subprocess.PIPE, text=True, env=env, timeout=30, check=True)
    return p.stdout.strip()

def identity(checkout, expected):
    if not re.fullmatch(r'[0-9a-f]{40}', expected):
        raise ValueError('expected commit must be a full lowercase SHA-1')
    if (checkout / '.git').is_symlink() or not (checkout / '.git').is_dir():
        raise ValueError('checkout must be a repository root with a local .git directory')
    if (checkout / '.git/objects/info/alternates').exists():
        raise ValueError('alternate object stores are not supported')
    if Path(git(checkout, 'rev-parse', '--show-toplevel')).resolve() != checkout:
        raise ValueError('checkout must be the repository root')
    commit = git(checkout, 'rev-parse', '--verify', 'HEAD^{commit}')
    if commit != expected:
        raise ValueError(f'HEAD mismatch: expected {expected}, got {commit}')
    tree = git(checkout, 'rev-parse', '--verify', 'HEAD^{tree}')
    if not re.fullmatch(r'[0-9a-f]{40}', tree):
        raise ValueError('unsupported tree identity')
    return commit, tree

def command(args, tree, preset):
    return ['docker', 'run', '--rm', '--pull=never', '--network=none', '--read-only',
            '--user=65534:65534', '--cap-drop=ALL', '--security-opt=no-new-privileges',
            '--pids-limit=128', '--memory=' + args.memory, '--memory-swap=' + args.memory,
            '--cpus=' + args.cpus, '--tmpfs', '/tmp:rw,noexec,nosuid,size=128m',
            '--mount', f'type=bind,src={args.binary},dst=/candidate/dircue,readonly',
            '--mount', f'type=bind,src={args.checkout},dst=/input,readonly',
            '--mount', f'type=bind,src={HERE},dst=/probe,readonly', args.image,
            'python3', '/probe/resource_kernel_child.py', '--tree', tree,
            '--preset', preset, '--memory-limit', args.go_memory, '--timeout', str(args.timeout)]

def memory_bytes(value):
    match = re.fullmatch(r'([1-9][0-9]*)([kKmMgG]?)', value)
    if not match:
        raise ValueError('memory must be bytes or a positive Docker k/m/g value')
    return int(match.group(1)) * {'': 1, 'k': 1 << 10, 'm': 1 << 20, 'g': 1 << 30}[match.group(2).lower()]

def accepted_probe(probe, tree, memory):
    if not probe or not probe.get('valid_map') or probe.get('source_tree') != tree or not probe.get('peak_rss_bytes'):
        return False
    before, after = probe.get('cgroup_before', {}), probe.get('cgroup_after', {})
    try:
        page_size = probe['page_size_bytes']
        if type(page_size) is not int or page_size <= 0 or type(memory) is not int or memory < page_size:
            return False
        effective = str(memory - memory % page_size)
        if before['memory.max'] != effective or after['memory.max'] != effective:
            return False
        def events(text):
            result = {}
            for line in text.splitlines():
                fields = line.split()
                if len(fields) != 2:
                    raise ValueError('invalid memory.events line')
                key, value = fields
                if key in result or not value.isascii() or not value.isdecimal():
                    raise ValueError('invalid or duplicate memory.events counter')
                result[key] = int(value)
            return result
        b, a = events(before['memory.events']), events(after['memory.events'])
        required = ('oom', 'oom_kill')
        if any(key not in b or key not in a for key in required):
            return False
        if ('oom_group_kill' in b) != ('oom_group_kill' in a):
            return False
        keys = required + (('oom_group_kill',) if 'oom_group_kill' in b else ())
        return all(a[key] == b[key] for key in keys)
    except (KeyError, ValueError, TypeError, AttributeError):
        return False

def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('--binary', type=Path, required=True)
    ap.add_argument('--checkout', type=Path, required=True)
    ap.add_argument('--image', required=True, help='pre-existing local Linux image with python3')
    ap.add_argument('--expected-commit', default=PIN)
    ap.add_argument('--memory', default='512m')
    ap.add_argument('--go-memory', default='256MiB')
    ap.add_argument('--cpus', default='1')
    ap.add_argument('--timeout', type=int, default=600)
    ap.add_argument('--output', type=Path, required=True)
    ap.add_argument('--dry-run', action='store_true')
    args = ap.parse_args(argv)
    args.checkout = args.checkout.resolve(strict=True)
    args.binary = args.binary.resolve(strict=True)
    if not args.binary.is_file() or not 1 <= args.timeout <= 3600:
        ap.error('binary must be a file and timeout 1..3600')
    memory_limit=memory_bytes(args.memory)
    commit, tree = identity(args.checkout, args.expected_commit)
    with args.binary.open('rb') as f:
        binary_hash = hashlib.file_digest(f, 'sha256').hexdigest()
    cmds = {preset: command(args, tree, preset) for preset in ('balanced', 'low-memory')}
    if args.dry_run:
        print(json.dumps({'commit': commit, 'tree': tree, 'binary_sha256': binary_hash, 'commands': cmds}, indent=2))
        return 0
    image_id = subprocess.run(['docker', 'image', 'inspect', '--format', '{{.Id}}', args.image],
                              check=True, capture_output=True, text=True, timeout=30).stdout.strip()
    receipt = {'schema_version': '1', 'commit': commit, 'tree': tree, 'binary_sha256': binary_hash,
               'image_id': image_id, 'memory': args.memory, 'go_memory': args.go_memory,
               'cpus': args.cpus, 'results': {}}
    for preset, cmd in cmds.items():
        try:
            p = subprocess.run(cmd, capture_output=True, text=True, timeout=args.timeout + 30)
            result = {'container_exit': p.returncode, 'stderr': p.stderr[:4096]}
            try:
                result['probe'] = json.loads(p.stdout)
            except ValueError:
                result['probe'] = None
            result['accepted'] = bool(p.returncode == 0 and accepted_probe(result['probe'], tree, memory_limit))
        except subprocess.TimeoutExpired:
            result = {'container_exit': None, 'probe': None, 'accepted': False, 'reason': 'container_timeout'}
        receipt['results'][preset] = result
    low = receipt['results']['low-memory'].get('probe')
    base = receipt['results']['balanced'].get('probe')
    receipt['rss_delta_bytes'] = (low['peak_rss_bytes'] - base['peak_rss_bytes']) if low and base else None
    args.output.write_text(json.dumps(receipt, indent=2, sort_keys=True) + '\n', encoding='utf-8')
    return 0 if all(v['accepted'] for v in receipt['results'].values()) else 1

if __name__ == '__main__':
    try:
        raise SystemExit(main())
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print(f'probe: {error}', file=sys.stderr)
        raise SystemExit(1)
