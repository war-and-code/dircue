#!/usr/bin/env python3
"""Retry a fresh, exact-version uvx smoke while public PyPI views converge."""

import argparse
import os
from pathlib import Path
import re
import subprocess
import sys
import time
from urllib.parse import urlsplit

import pypi_index_ready
import pypi_release
import smoke_process
import wheels


MAX_ATTEMPTS = 6
RETRY_DELAY = 5
UVX_TIMEOUT = 180
RETRY_DEADLINE = 5 * 60
MAX_DIAGNOSTIC_BYTES = 64 * 1024
PUBLIC_INDEX = 'https://pypi.org/simple'


class RetryableUvFailure(Exception):
    """A recognized resolver or transport signature that may be safe to retry."""


def uv_environment(source=None):
    """Remove ambient Python, package-index, and tool configuration from uvx."""
    source = os.environ if source is None else source
    return {key: value for key, value in source.items()
            if not key.upper().startswith(('PYTHON', 'UV_', 'PIP_'))}


def redact_diagnostic(data):
    """Redact URL userinfo before retaining subprocess output as CI diagnostics."""
    if isinstance(data, bytes):
        text = data.decode('utf-8', errors='replace')
    else:
        text = str(data)
    # The subprocess has no configured private index, but guard retained logs
    # against a future uv error that prints credentials from another source.
    text = re.sub(r'(?i)(https?://)[^/\s]+@', r'\1<redacted>@', text)
    text = re.sub(r'(?i)(https?://[^\s?#]+)[?#]\S+', r'\1?<redacted>', text)
    encoded = text.encode('utf-8', errors='replace')
    if len(encoded) > MAX_DIAGNOSTIC_BYTES:
        encoded = encoded[:MAX_DIAGNOSTIC_BYTES] + b'\n...[diagnostic truncated]\n'
    return encoded


def public_pypi_url(value):
    """Accept only an uncredentialed URL on a public PyPI HTTPS host."""
    try:
        parsed = urlsplit(value)
        host = parsed.hostname
        return (parsed.scheme.lower() == 'https'
                and host in {'pypi.org', 'files.pythonhosted.org'}
                and parsed.username is None and parsed.password is None
                and parsed.netloc.lower() in (host, host + ':443'))
    except ValueError:
        return False


def native_transport_failure(output):
    """Recognize a complete uv network error chain, never arbitrary causes."""
    if 'hash' in output.lower():
        return False
    lines = output.strip().splitlines()
    if not lines or len(lines) > 24:
        return False
    while lines and re.fullmatch(
            r'WARN Retry attempt #\d+\. Sleeping \d+(?:\.\d+)?s before the next attempt', lines[0]):
        lines.pop(0)
    if not lines:
        return False
    retry = r'Request failed after \d+ retries(?: in \d+(?:\.\d+)?s)?'
    fetch_message = r'Failed to fetch:? (?P<quote>`?)(?P<url>https://[^`\s<>"\']+)(?P=quote)'
    header = re.fullmatch('error: ' + retry, lines[0])
    fetch = re.fullmatch('error: ' + fetch_message, lines[0])
    if not header and not fetch:
        return False
    urls = [fetch.group("url")] if fetch else []
    network = bool(header)
    for line in lines[1:]:
        cause = re.fullmatch(r'  Caused by: (.+)', line)
        if not cause:
            return False
        value = cause.group(1)
        fetch = re.fullmatch(fetch_message, value)
        request = re.fullmatch(r'error sending request for url \((?P<url>[^\s()]+)\)', value)
        if fetch or request:
            urls.append((fetch or request).group("url"))
        elif re.fullmatch(retry, value):
            network = True
        elif value in {'client error (Connect)', 'tunnel error: failed to create underlying connection',
                       'tcp connect error'}:
            continue
        elif re.fullmatch(r'(?:Connection refused|Connection reset by peer|Network is unreachable|'
                          r'Name or service not known|Temporary failure in name resolution|'
                          r'dns lookup failed|operation timed out|timed out|TLS handshake failed)'
                          r'(?: \(os error \d+\))?', value, re.IGNORECASE):
            network = True
        else:
            return False
    return network and bool(urls) and all(public_pypi_url(url) for url in urls) and len(set(urls)) == 1


def host_platforms():
    """Discover compatible wheel tags only for a candidate platform retry."""
    try:
        try:
            from packaging.tags import platform_tags
        except ImportError:
            # setup-python includes pip even without a separate packaging install.
            from pip._vendor.packaging.tags import platform_tags
        return tuple(platform_tags())
    except (ImportError, OSError, RuntimeError, ValueError):
        return ()


def missing_platform(version, expected, message):
    """Return the single verified compatible wheel missing from uv's partial view."""
    if not isinstance(expected, dict) or not expected:
        return None
    pin = re.escape(wheels.python_version(version))
    tag = r'`[a-z0-9_]+`'
    match = re.fullmatch(
        r'× No solution found when resolving tool dependencies: '
        rf'╰─▶ Because dircue=={pin} has no wheels with a matching platform tag '
        rf'\(e\.g\., (?P<example>{tag})\) and you require dircue=={pin}, '
        r'we can conclude that your requirements are unsatisfiable\. '
        rf'hint: Wheels are available for `dircue` \(v{pin}\) on the following '
        rf'(?:platform: (?P<single>{tag})|platforms: (?P<multi>{tag}(?:, {tag})+))', message)
    if not match:
        return None
    inventory = pypi_release.expected_wheels(version)
    if inventory.keys() != expected.keys():
        return None
    targets = {platform: (system, arch) for system, arch, platform in inventory.values()}
    entries = (match['single'] or match['multi']).split(', ')
    listed = {entry[1:-1] for entry in entries}
    if len(listed) != len(entries) or not listed < targets.keys():
        return None

    platforms = host_platforms()
    compatible = targets.keys() & set(platforms)
    if len(compatible) != 1:
        return None
    target = compatible.pop()
    if target in listed:
        return None
    system, arch = targets[target]
    if os.environ.get('GITHUB_ACTIONS') == 'true':
        runner_os = {'Linux': 'linux', 'macOS': 'darwin', 'Windows': 'windows'}.get(os.getenv('RUNNER_OS'))
        runner_arch = {'X64': 'amd64', 'ARM64': 'arm64'}.get(os.getenv('RUNNER_ARCH'))
        if (runner_os, runner_arch) != (system, arch):
            return None

    # uvx may select a different interpreter. Its example must agree with
    # the host's native family and architecture and meet the signed wheel's
    # minimum OS/libc version. Packaging lists preferred tags first.
    example = match['example'][1:-1]
    if example != target:
        versioned = re.fullmatch(r'([a-z]+)_[0-9]+_[0-9]+_(.+)', target)
        if (not versioned or example not in platforms[:platforms.index(target)] or
                not re.fullmatch(rf'{versioned[1]}_[0-9]+_[0-9]+_{versioned[2]}', example)):
            return None
    return target


def classify_uv_failure(version, returncode, stdout, stderr, *, expected=None):
    """Recognize retryable-looking uv stderr; merged output cannot prove pre-execution."""
    # stdout means the command may have started the package executable. Never
    # retry it, even when stderr also contains a uv-looking diagnostic.
    if returncode not in (1, 2) or stdout or len(stderr) > MAX_DIAGNOSTIC_BYTES:
        return
    output = stderr.decode('utf-8', errors='replace')
    package_version = wheels.python_version(version)
    if returncode == 1:
        # Only the tool resolver's pinned-version diagnostic is known to
        # use exit 1. Do not extend transport retries to application errors.
        # uv wraps this message to the terminal width, including in the
        # middle of the explanation. Match every token and both pins.
        unavailable = (
            "× No solution found when resolving tool dependencies: "
            f"╰─▶ Because there is no version of dircue=={package_version} and you require "
            f"dircue=={package_version}, we can conclude that your requirements are unsatisfiable."
        )
        message = ' '.join(output.split())
        if message == unavailable:
            raise RetryableUvFailure('uv could not resolve the pinned dircue tool version')
        missing = missing_platform(version, expected, message)
        if missing:
            raise RetryableUvFailure(f'uv listed only a subset of verified wheels, missing {missing}')
        return
    # A mixed diagnostic can include unrelated application errors.
    pin = re.escape(package_version)
    if re.fullmatch(
            r'\s*(?:×\s*)?(?:error:\s*)?No solution found when resolving dependencies\s*:\s*'
            rf'Because there is no version of dircue\s*==\s*{pin} and you require it\.\s*',
            output, re.IGNORECASE):
        raise RetryableUvFailure('uv could not resolve the exact dircue version from its public index')

    # Accept only complete uv transport diagnostics on public PyPI hosts.
    match = re.fullmatch(
        r'\s*error:\s*Request failed after\s+\d+\s+retries:\s*(https://[^\s<>"\']+)\s*',
        output, re.IGNORECASE)
    if match and 'hash' not in output.lower() and public_pypi_url(match.group(1)):
        raise RetryableUvFailure('uv could not connect to public PyPI')
    if native_transport_failure(output):
        raise RetryableUvFailure('uv could not connect to public PyPI')


def save_attempt(directory, attempt, stdout=b'', stderr=b'', note=''):
    """Write bounded, sanitized diagnostics for one attempt."""
    folder = directory / f'attempt-{attempt}'
    folder.mkdir()
    (folder / 'stdout.txt').write_bytes(redact_diagnostic(stdout))
    (folder / 'stderr.txt').write_bytes(redact_diagnostic(stderr))
    (folder / 'result.txt').write_bytes(redact_diagnostic(note + '\n'))


def smoke(version, expected, output, fetch=pypi_index_ready.fetch_json,
          run=smoke_process.run, sleep=time.sleep, monotonic=time.monotonic):
    """Check both public catalogs, then run a fresh exact-version uvx attempt."""
    package_version = wheels.python_version(version)
    release_url = f'https://pypi.org/pypi/dircue/{package_version}/json'
    if output.exists() or output.is_symlink():
        raise ValueError('diagnostics output directory must be fresh')
    output.mkdir(parents=True)
    deadline = monotonic() + RETRY_DEADLINE
    for attempt in range(1, MAX_ATTEMPTS + 1):
        stdout = stderr = b''
        # Catalog fetches have socket timeouts, not whole-response deadlines.
        # Check the cooperative budget between requests and cap uvx by the
        # remaining time. The workflow's job timeout supplies the wall cap.
        if deadline - monotonic() <= 2 * pypi_index_ready.REQUEST_TIMEOUT:
            raise ValueError(f'PyPI uvx smoke reached its {RETRY_DEADLINE}s global retry deadline')
        try:
            pypi_index_ready.validate_catalog(fetch(release_url), package_version, expected, False)
            if deadline - monotonic() <= pypi_index_ready.REQUEST_TIMEOUT:
                raise ValueError('global retry deadline leaves no time for the second public catalog request')
            pypi_index_ready.validate_catalog(
                fetch('https://pypi.org/simple/dircue/'), package_version, expected, True)
        except pypi_index_ready.NotReady as error:
            note = f'public catalogs are not ready: {error}'
        except (ValueError, TypeError, OSError) as error:
            save_attempt(output, attempt, note=f'public catalog validation failed: {error}')
            raise
        else:
            command = ['uvx', '--no-cache', '--no-config', '--default-index', PUBLIC_INDEX,
                       '--from', f'dircue=={package_version}', 'dircue', '--version']
            remaining = deadline - monotonic()
            if remaining <= 0:
                save_attempt(output, attempt, note='global retry deadline expired before uvx execution')
                raise ValueError(f'PyPI uvx smoke reached its {RETRY_DEADLINE}s global retry deadline')
            try:
                result = run(command, env=uv_environment(), cwd=output,
                             timeout=min(UVX_TIMEOUT, remaining), capture_output=True, check=False)
            except subprocess.TimeoutExpired as error:
                # A timeout may mean a hung native executable after uvx has
                # started it, so it is intentionally never retried.
                save_attempt(output, attempt, error.stdout or b'', error.stderr or b'',
                             'uvx timed out (fatal; execution state is unknown)')
                raise ValueError(f'uvx attempt {attempt} timed out; execution state is unknown') from error
            except OSError as error:
                save_attempt(output, attempt, note=f'uvx could not be started ({type(error).__name__})')
                raise ValueError(f'uvx could not be started; see attempt-{attempt} diagnostics') from error
            stdout = result.stdout or b''
            stderr = result.stderr or b''
            if result.returncode == 0:
                expected_output = f'dircue {version}\n'.encode()
                if stdout != expected_output:
                    save_attempt(output, attempt, stdout, stderr,
                                 f'uvx exited successfully but reported an unexpected version; expected {expected_output!r}')
                    raise ValueError(f'uvx returned an unexpected executable version; see attempt-{attempt} diagnostics')
                save_attempt(output, attempt, stdout, stderr, 'success')
                print(f'Fresh public-PyPI uvx smoke passed for dircue {version}.', flush=True)
                return
            try:
                classify_uv_failure(version, result.returncode, stdout, stderr, expected=expected)
            except RetryableUvFailure as error:
                note = f'retryable resolver/transport failure: {error}; uv exit {result.returncode}'
            else:
                save_attempt(output, attempt, stdout, stderr,
                             f'uvx failed with exit {result.returncode}; not a recognized retryable resolver/transport failure')
                raise ValueError(f'uvx failed with exit {result.returncode}; see attempt-{attempt} diagnostics')

        save_attempt(output, attempt, stdout, stderr, note)
        print(f'PyPI uvx smoke attempt {attempt}/{MAX_ATTEMPTS}: {note}', file=sys.stderr, flush=True)
        if attempt == MAX_ATTEMPTS:
            raise ValueError(f'public PyPI did not provide a successful fresh uvx install within {MAX_ATTEMPTS} attempts')
        remaining = deadline - monotonic()
        if remaining <= 0:
            raise ValueError(f'PyPI uvx smoke reached its {RETRY_DEADLINE}s global retry deadline')
        sleep(min(RETRY_DELAY, remaining))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--version', required=True)
    parser.add_argument('--output', type=Path, required=True,
                        help='fresh directory for bounded per-attempt diagnostics')
    args = parser.parse_args()
    try:
        expected = pypi_index_ready.expected_inventory(
            args.version, os.environ.get('EXPECTED_WHEELS_JSON', ''))
        smoke(args.version, expected, args.output.absolute())
    except (OSError, TypeError, ValueError) as error:
        print(f'PyPI uvx smoke failed: {error}', file=sys.stderr)
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
