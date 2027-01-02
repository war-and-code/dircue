"""Bounded fresh uvx installation checks against the public PyPI catalogs."""

import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'scripts'))
import pypi_index_ready
import pypi_release
import pypi_uvx_ready as ready


VERSION = '1.3.0'
EXPECTED = {name: 'a' * 64 for name in pypi_release.expected_wheels(VERSION)}

# Captured resolver messages from issue #257, including terminal wrapping.
EXPECTED_110 = {name: 'b' * 64 for name in pypi_release.expected_wheels('1.10.0')}
WRAPPED = """  × No solution found when resolving tool dependencies:
  ╰─▶ Because there is no version of dircue==1.10.0 and you require
      dircue==1.10.0, we can conclude that your requirements are
      unsatisfiable.
""".encode()
PARTIAL = """  × No solution found when resolving tool dependencies:
  ╰─▶ Because dircue==1.10.0 has no wheels with a matching platform tag (e.g.,
      `macosx_15_0_x86_64`) and you require dircue==1.10.0, we can conclude
      that your requirements are unsatisfiable.

      hint: Wheels are available for `dircue` (v1.10.0) on the following
      platforms: `manylinux_2_17_x86_64`, `musllinux_1_2_aarch64`,
      `musllinux_1_2_x86_64`, `win_amd64`
""".encode()
SINGLE = PARTIAL.split(b'platforms:')[0] + b'platform: `win_amd64`\n'
MAC_RUNNER = {'GITHUB_ACTIONS': 'true', 'RUNNER_OS': 'macOS', 'RUNNER_ARCH': 'X64'}
MAC_PLATFORMS = ('macosx_15_0_x86_64', 'macosx_15_0_universal2', 'macosx_12_0_x86_64', 'macosx_11_0_x86_64')


def catalog(simple=False, missing=0, mutation=None, *, version=VERSION, expected=EXPECTED):
    entries = [{'filename': name,
                'hashes' if simple else 'digests': {'sha256': digest},
                'yanked': False}
               for name, digest in sorted(expected.items())[missing:]]
    if mutation == 'hash':
        entries[0]['hashes' if simple else 'digests']['sha256'] = 'b' * 64
    if mutation == 'malformed':
        entries[0] = None
    if simple:
        return {'meta': {'api-version': '1.4'}, 'files': entries}
    return {'info': {'name': 'dircue', 'version': version}, 'urls': entries}


def responses(*, missing=0):
    queue = [catalog(False, missing), catalog(True, missing)]
    return lambda _url: queue.pop(0)


def success(command, stdout=None, stderr=b''):
    return subprocess.CompletedProcess(command, 0,
                                       f'dircue {VERSION}\n'.encode() if stdout is None else stdout,
                                       stderr)


class PyPIUvxReadinessTests(unittest.TestCase):
    def test_prerelease_retries_python_pin_and_checks_binary_version(self):
        version = '2.0.0-rc.1'
        expected = {name: 'a' * 64 for name in pypi_release.expected_wheels(version)}
        catalogs = {'https://pypi.org/pypi/dircue/2.0.0rc1/json': catalog(version='2.0.0rc1', expected=expected),
                    'https://pypi.org/simple/dircue/': catalog(True, expected=expected)}
        missing = (b'error: No solution found when resolving dependencies:\n'
                   b'Because there is no version of dircue==2.0.0rc1 and you require it.')
        run = mock.Mock(side_effect=[
            subprocess.CompletedProcess(['uvx'], 1, b'', WRAPPED.replace(b'1.10.0', b'2.0.0rc1')),
            subprocess.CompletedProcess(['uvx'], 1, b'', PARTIAL.replace(b'1.10.0', b'2.0.0rc1')),
            subprocess.CompletedProcess(['uvx'], 2, b'', missing),
            success(['uvx'], b'dircue 2.0.0-rc.1\n'),
        ])
        sleeps = []
        with tempfile.TemporaryDirectory() as tmp, mock.patch.dict(ready.os.environ, MAC_RUNNER), \
                mock.patch.object(ready, 'host_platforms', return_value=MAC_PLATFORMS):
            ready.smoke(version, expected, Path(tmp) / 'success', fetch=catalogs.__getitem__,
                        run=run, sleep=sleeps.append)
            for call in run.call_args_list:
                self.assertEqual(call.args[0][-4:], ['--from', 'dircue==2.0.0rc1', 'dircue', '--version'])
            with self.assertRaisesRegex(ValueError, 'unexpected executable version'):
                ready.smoke(version, expected, Path(tmp) / 'wrong', fetch=catalogs.__getitem__,
                            run=mock.Mock(return_value=success(['uvx'], b'dircue 2.0.0rc1\n')), sleep=sleeps.append)
            self.assertEqual(sleeps, [ready.RETRY_DELAY] * 3)
            wrong = PARTIAL.replace(b'1.10.0', version.encode())
            self.assertIsNone(ready.classify_uv_failure(version, 1, b'', wrong, expected=expected))

    def test_stale_catalog_then_current_catalog_runs_fresh_uvx_once(self):
        replies = [catalog(False, missing=1), catalog(False), catalog(True)]
        fetched, commands, sleeps = [], [], []

        def fetch(url):
            fetched.append(url)
            return replies.pop(0)

        def run(command, **options):
            commands.append((command, options))
            return success(command)

        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary) / 'diagnostics'
            ready.smoke(VERSION, EXPECTED, output, fetch=fetch, run=run, sleep=sleeps.append)
            self.assertCountEqual([p.name for p in output.iterdir()], ['attempt-1', 'attempt-2'])
            self.assertIn('missing', (output / 'attempt-1/result.txt').read_text())
            self.assertEqual((output / 'attempt-2/result.txt').read_text(), 'success\n')

        self.assertEqual(len(fetched), 3)
        self.assertEqual(len(commands), 1)
        command, options = commands[0]
        self.assertEqual(command, ['uvx', '--no-cache', '--no-config', '--default-index',
                                   'https://pypi.org/simple', '--from', 'dircue==1.3.0',
                                   'dircue', '--version'])
        self.assertEqual(options['timeout'], ready.UVX_TIMEOUT)
        self.assertTrue(options['capture_output'])
        self.assertEqual(sleeps, [ready.RETRY_DELAY])

    def test_permanent_catalog_unavailability_is_bounded(self):
        calls, sleeps = [], []

        def fetch(url):
            calls.append(url)
            return catalog(url.endswith('/simple/dircue/'), missing=1)

        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary) / 'diagnostics'
            with self.assertRaisesRegex(ValueError, 'within 6 attempts'):
                ready.smoke(VERSION, EXPECTED, output, fetch=fetch,
                            run=lambda *_args, **_kwargs: self.fail('uvx must not run'),
                            sleep=sleeps.append)
            self.assertEqual(len(list(output.iterdir())), ready.MAX_ATTEMPTS)
        self.assertEqual(len(calls), ready.MAX_ATTEMPTS)
        self.assertEqual(len(sleeps), ready.MAX_ATTEMPTS - 1)

    def test_transport_failure_retries_then_succeeds(self):
        calls, sleeps = [], []

        def run(command, **_options):
            calls.append(command)
            if len(calls) == 1:
                return subprocess.CompletedProcess(
                    command, 2, b'', b'error: Request failed after 3 retries: https://pypi.org/simple/dircue/')
            return success(command)

        with tempfile.TemporaryDirectory() as temporary:
            ready.smoke(VERSION, EXPECTED, Path(temporary) / 'diagnostics',
                        fetch=lambda url: catalog(url.endswith('/simple/dircue/')),
                        run=run, sleep=sleeps.append)
        self.assertEqual(len(calls), 2)
        self.assertEqual(sleeps, [ready.RETRY_DELAY])

    def test_issue_257_diagnostics_retry_with_fresh_catalogs_and_receipts(self):
        for name, diagnostic, note in (
                ('wrapped', WRAPPED, 'pinned dircue tool version'),
                ('one platform', SINGLE, 'macosx_12_0_x86_64'),
                ('multiple platforms', PARTIAL, 'macosx_12_0_x86_64')):
            calls, sleeps, fetched = [], [], []
            error = diagnostic.replace(b'1.10.0', VERSION.encode())

            def run(command, **options):
                calls.append(command)
                self.assertIn('--no-cache', command)
                self.assertIn('--no-config', command)
                self.assertTrue(options['capture_output'])
                self.assertEqual(command[-4:], ['--from', f'dircue=={VERSION}', 'dircue', '--version'])
                self.assertEqual(len(fetched), len(calls) * 2)
                if len(calls) == 1:
                    return subprocess.CompletedProcess(command, 1, b'', error)
                return success(command)

            def fetch(url):
                fetched.append(url)
                return catalog(url.endswith('/simple/dircue/'))

            with self.subTest(name=name), tempfile.TemporaryDirectory() as tmp, \
                    mock.patch.dict(ready.os.environ, MAC_RUNNER), \
                    mock.patch.object(ready, 'host_platforms', return_value=MAC_PLATFORMS):
                with self.assertRaisesRegex(ready.RetryableUvFailure, note):
                    ready.classify_uv_failure('1.10.0', 1, b'', diagnostic, expected=EXPECTED_110)
                output = Path(tmp) / 'receipts'
                ready.smoke(VERSION, EXPECTED, output, fetch=fetch, run=run, sleep=sleeps.append)
                self.assertEqual(fetched, [f'https://pypi.org/pypi/dircue/{VERSION}/json',
                                           'https://pypi.org/simple/dircue/'] * 2)
                self.assertEqual(len(calls), 2)
                self.assertEqual(sleeps, [ready.RETRY_DELAY])
                self.assertEqual((output / 'attempt-1/stdout.txt').read_bytes(), b'')
                self.assertEqual((output / 'attempt-1/stderr.txt').read_bytes(), error)
                self.assertIn(note, (output / 'attempt-1/result.txt').read_text())
                self.assertEqual((output / 'attempt-2/result.txt').read_text(), 'success\n')
                self.assertEqual((output / 'attempt-2/stdout.txt').read_bytes(), f'dircue {VERSION}\n'.encode())

    def test_supported_platforms_and_flexible_wrapping(self):
        for runner, arch, target, example in (
                ('macOS', 'X64', 'macosx_12_0_x86_64', 'macosx_15_0_x86_64'),
                ('macOS', 'ARM64', 'macosx_12_0_arm64', 'macosx_15_0_arm64'),
                ('Linux', 'X64', 'manylinux_2_17_x86_64', 'manylinux_2_39_x86_64'),
                ('Linux', 'ARM64', 'manylinux_2_17_aarch64', 'manylinux_2_39_aarch64'),
                ('Linux', 'X64', 'musllinux_1_2_x86_64', 'musllinux_1_2_x86_64'),
                ('Linux', 'ARM64', 'musllinux_1_2_aarch64', 'musllinux_1_2_aarch64'),
                ('Windows', 'X64', 'win_amd64', 'win_amd64')):
            env = {'GITHUB_ACTIONS': 'true', 'RUNNER_OS': runner, 'RUNNER_ARCH': arch}
            error = SINGLE
            if runner == 'Windows':
                error = error.replace(b'win_amd64', b'manylinux_2_17_x86_64')
            error = error.replace(b'macosx_15_0_x86_64', example.encode())
            with self.subTest(target=target), mock.patch.dict(ready.os.environ, env), \
                    mock.patch.object(ready, 'host_platforms', return_value=(example, target)), \
                    self.assertRaisesRegex(ready.RetryableUvFailure, target):
                ready.classify_uv_failure('1.10.0', 1, b'', b'\r\n  '.join(error.split()), expected=EXPECTED_110)

    def test_partial_diagnostic_must_be_exact_and_unmixed(self):
        with mock.patch.dict(ready.os.environ, MAC_RUNNER), \
                mock.patch.object(ready, 'host_platforms', return_value=MAC_PLATFORMS):
            for error in (
                    SINGLE.replace(b'platform:', b'platforms:'),
                    SINGLE.replace(b'win_amd64', b'macosx_12_0_x86_64'),
                    SINGLE.replace(b'win_amd64', b'win32'),
                    PARTIAL.replace(b'platforms:', b'platform:'),
                    PARTIAL.replace(b'1.10.0', b'1.10.1', 1),
                    PARTIAL.replace(b'1.10.0,', b'1.10.1,'),
                    PARTIAL.replace(b'v1.10.0', b'v1.10.1'),
                    PARTIAL.replace(b'`dircue`', b'`other`'),
                    PARTIAL.replace(b'win_amd64', b'macosx_12_0_x86_64'),
                    PARTIAL.replace(b'win_amd64', b'musllinux_1_2_x86_64'),
                    PARTIAL.replace(b'win_amd64', b'win32'),
                    PARTIAL.rstrip() + b', `macosx_12_0_arm64`, `macosx_12_0_x86_64`, `manylinux_2_17_aarch64`',
                    PARTIAL.replace(b'`win_amd64`', b'win_amd64'),
                    PARTIAL.split(b'hint:')[0], PARTIAL.split(b'platforms:')[0] + b'platforms:',
                    PARTIAL.replace(b'macosx_15_0_x86_64', b'macosx_15_0_universal2'),
                    PARTIAL.replace(b'macosx_15_0_x86_64', b'macosx_11_0_x86_64'),
                    PARTIAL.replace(b'macosx_15_0_x86_64', b'macosx_16_0_x86_64'),
                    b'hash mismatch\n' + PARTIAL, PARTIAL + b'\ndircue crashed', PARTIAL + WRAPPED,
                    PARTIAL + b' ' * ready.MAX_DIAGNOSTIC_BYTES):
                with self.subTest(error=error[:160]):
                    self.assertIsNone(ready.classify_uv_failure('1.10.0', 1, b'', error, expected=EXPECTED_110))
            for status, stdout in ((1, b'\n'), (2, b''), (126, b''), (-9, b'')):
                self.assertIsNone(ready.classify_uv_failure('1.10.0', status, stdout, PARTIAL, expected=EXPECTED_110))
            for inventory in (None, {}, EXPECTED, dict(EXPECTED_110, extra='a' * 64)):
                self.assertIsNone(ready.classify_uv_failure('1.10.0', 1, b'', PARTIAL, expected=inventory))

    def test_partial_diagnostic_needs_proven_runner_compatibility(self):
        with mock.patch.dict(sys.modules, {'packaging.tags': None, 'pip._vendor.packaging.tags': None}):
            self.assertEqual(ready.host_platforms(), ())
        vendored_tags = mock.Mock(platform_tags=lambda: MAC_PLATFORMS)
        with mock.patch.dict(sys.modules, {'packaging.tags': None, 'pip._vendor.packaging.tags': vendored_tags}):
            self.assertEqual(ready.host_platforms(), MAC_PLATFORMS)
        for platforms, env in (
                ((), MAC_RUNNER),
                (('macosx_15_0_x86_64',), MAC_RUNNER),
                (('macosx_15_0_arm64', 'macosx_12_0_arm64'), MAC_RUNNER),
                (MAC_PLATFORMS + ('macosx_12_0_arm64',), MAC_RUNNER),
                (MAC_PLATFORMS, dict(MAC_RUNNER, RUNNER_ARCH='ARM64')),
                (MAC_PLATFORMS, dict(MAC_RUNNER, RUNNER_OS='Linux')),
                (MAC_PLATFORMS, dict(MAC_RUNNER, RUNNER_ARCH=''))):
            with self.subTest(platforms=platforms, env=env), mock.patch.dict(ready.os.environ, env), \
                    mock.patch.object(ready, 'host_platforms', return_value=platforms):
                self.assertIsNone(ready.classify_uv_failure('1.10.0', 1, b'', PARTIAL, expected=EXPECTED_110))

    def test_partial_retry_fails_on_changed_catalog_hash(self):
        replies = [catalog(), catalog(True), catalog(), catalog(True, mutation='hash')]
        run = mock.Mock(return_value=subprocess.CompletedProcess(
            ['uvx'], 1, b'', PARTIAL.replace(b'1.10.0', VERSION.encode())))
        with tempfile.TemporaryDirectory() as tmp, mock.patch.dict(ready.os.environ, MAC_RUNNER), \
                mock.patch.object(ready, 'host_platforms', return_value=MAC_PLATFORMS):
            output = Path(tmp) / 'receipts'
            with self.assertRaisesRegex(ValueError, 'hash differs'):
                ready.smoke(VERSION, EXPECTED, output, fetch=lambda url: replies.pop(0),
                            run=run, sleep=lambda duration: None)
            self.assertIn('hash differs', (output / 'attempt-2/result.txt').read_text())
        run.assert_called_once()
        self.assertEqual(replies, [])

    def test_tool_resolver_wraps_at_terminal_width(self):
        error = ('  × No solution found when resolving tool dependencies:\n'
                 '  ╰─▶ Because there is no version of dircue==1.12.0 and you require\n'
                 '      dircue==1.12.0, we can conclude that your requirements are\n'
                 '      unsatisfiable.\n').encode()
        with self.assertRaises(ready.RetryableUvFailure):
            ready.classify_uv_failure('1.12.0', 1, b'', error)
        for invalid in (error.replace(b'1.12.0,', b'1.12.1,'), error + b'uvx crashed'):
            self.assertIsNone(ready.classify_uv_failure('1.12.0', 1, b'', invalid))

    def test_tool_resolver_propagation(self):
        error = ('× No solution found when resolving tool dependencies:\n'
                 '╰─▶ Because there is no version of dircue==1.5.0 and you require\n'
                 '    dircue==1.5.0, we can conclude that your requirements are unsatisfiable.\n').encode()
        with self.assertRaises(ready.RetryableUvFailure):
            ready.classify_uv_failure('1.5.0', 1, b'', error)
        for diagnostic in (error.replace(b'1.5.0', b'1.5.01', 1),
                           error.replace(b'1.5.0,', b'1.4.0,'),
                           error + b'wheel hash mismatch', error + b'dircue failed',
                           b'error: connection refused https://pypi.org/simple/dircue/'):
            self.assertIsNone(ready.classify_uv_failure('1.5.0', 1, b'', diagnostic))
        self.assertIsNone(ready.classify_uv_failure('1.5.0', 1, b'dircue 1.5.0', error))
        self.assertIsNone(ready.classify_uv_failure('1.5.0', 2, b'', error))
        calls, sleeps = [], []
        error = error.replace(b'1.5.0', VERSION.encode())

        def run(command, **options):
            calls.append(command)
            self.assertIn('--no-cache', command)
            if len(calls) == 1:
                return subprocess.CompletedProcess(command, 1, b'', error)
            return success(command)

        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / 'results'
            ready.smoke(VERSION, EXPECTED, out, fetch=lambda url: catalog(url.endswith('/simple/dircue/')),
                        run=run, sleep=sleeps.append)
            self.assertEqual((out / 'attempt-1/stderr.txt').read_bytes(), error)
            self.assertIn('retryable', (out / 'attempt-1/result.txt').read_text())
            self.assertEqual((out / 'attempt-2/result.txt').read_text(), 'success\n')
        self.assertEqual(len(calls), 2)
        self.assertEqual(sleeps, [ready.RETRY_DELAY])

    def test_only_exact_missing_pinned_version_is_retryable(self):
        retry = (b'error: No solution found when resolving dependencies:\n'
                 b'Because there is no version of dircue==1.3.0 and you require it.')
        with self.assertRaises(ready.RetryableUvFailure):
            ready.classify_uv_failure(VERSION, 2, b'', retry)
        for failure in (
                retry.replace(b'1.3.0', b'1.2.9'),
                retry.replace(b'1.3.0', b'1.3.0.1'),
                b'error: No solution found when resolving dependencies: incompatible dependency',
                b'error: No solution found when resolving dependencies:\n'
                b'Because there is no version of dircue==1.3.0 and you require it. wheel hash mismatch',
                b'error: Request failed after 3 retries: https://other.example/simple',
                b'error: Request failed after 3 retries: https://evilpypi.org.attacker.invalid/simple',
                b'error: Request failed after 3 retries: https://pypi.org.attacker.invalid/simple',
                b'error: command failed: https://evilpypi.org.attacker.invalid/simple; application timed out',
                b'error: Request failed after 3 retries: https://user:pass@pypi.org/simple',
                b'error: Request failed after 3 retries: https://pypi.org:444/simple',
                b'error: Request failed after 3 retries: http://pypi.org/simple',
                b'error: Application timed out while opening https://other.example/error/pypi.org',
                b'error: Request failed after 3 retries: https://pypi.org:bad/simple',
                b'dircue exited with an application error'):
            with self.subTest(failure=failure):
                self.assertIsNone(ready.classify_uv_failure(VERSION, 2, b'', failure))
        with self.assertRaises(ready.RetryableUvFailure):
            ready.classify_uv_failure(
                VERSION, 2, b'', b'error: Request failed after 3 retries: https://pypi.org/simple')
        for public_url in (b'https://pypi.org:443/simple/dircue/',
                           b'https://files.pythonhosted.org/packages/dircue.whl'):
            with self.subTest(public_url=public_url), self.assertRaises(ready.RetryableUvFailure):
                ready.classify_uv_failure(
                    VERSION, 2, b'', b'error: Request failed after 3 retries: ' + public_url)
        for returncode, stdout, stderr in (
                (1, b'', retry), (126, b'', retry), (127, b'', retry), (-9, b'', retry),
                (2, b'dircue 1.2.9\n', retry)):
            with self.subTest(returncode=returncode, stdout=stdout):
                self.assertIsNone(ready.classify_uv_failure(VERSION, returncode, stdout, stderr))
        self.assertIsNone(ready.classify_uv_failure(
            VERSION, 2, b'', b'error: Failed to download https://pypi.org/simple/dircue/'))

    def test_mixed_or_application_diagnostics_never_retry(self):
        missing = (b'error: No solution found when resolving dependencies:\n'
                   b'Because there is no version of dircue==1.3.0 and you require it.')
        transport = b'error: Request failed after 3 retries: https://pypi.org/simple/dircue/'
        for failure in (
                missing + b'\nerror: dircue crashed',
                b'error: incompatible dependency\n' + missing,
                missing + b'\nBecause dircue==1.2.9 is required.',
                transport + b'\nerror: wheel digest mismatch',
                transport + b'\nerror: execution failed',
                b'error: application timed out while fetching https://pypi.org/simple/dircue/',
                b'error: connection refused https://pypi.org/simple/dircue/',
                b'error: Request failed after 3 retries: https://pypi.org/hash-mismatch',
                b'error: Request failed after 3 retries: https://pypi.org/simple/dircue/ hash mismatch',
                b'error: Request failed after 3 retries: https://pypi.org/simple/dircue/\n' + missing):
            with self.subTest(failure=failure):
                self.assertIsNone(ready.classify_uv_failure(VERSION, 2, b'', failure))
        for diagnostic in (missing, transport):
            self.assertIsNone(ready.classify_uv_failure(VERSION, 2, b'application output', diagnostic))

    def test_native_multiline_transport_failure(self):
        url = b'https://pypi.org/simple/dircue/'
        chain = (b'WARN Retry attempt #0. Sleeping 1.5s before the next attempt\n'
                 b'error: Request failed after 3 retries in 8.4s\n'
                 b'  Caused by: Failed to fetch: `' + url + b'`\n'
                 b'  Caused by: error sending request for url (' + url + b')\n'
                 b'  Caused by: client error (Connect)\n'
                 b'  Caused by: tunnel error: failed to create underlying connection\n'
                 b'  Caused by: tcp connect error\n'
                 b'  Caused by: Connection refused (os error 61)\n')
        with self.assertRaises(ready.RetryableUvFailure):
            ready.classify_uv_failure(VERSION, 2, b'', chain)
        alternate = (b'error: Failed to fetch: `' + url + b'`\n'
                     b'  Caused by: Request failed after 3 retries\n'
                     b'  Caused by: dns lookup failed\n')
        with self.assertRaises(ready.RetryableUvFailure):
            ready.classify_uv_failure(VERSION, 2, b'', alternate)
        for label in (b'Failed to fetch: `' + url + b'`', b'Failed to fetch ' + url,
                      b'Failed to fetch: ' + url):
            with self.subTest(label=label), self.assertRaises(ready.RetryableUvFailure):
                ready.classify_uv_failure(
                    VERSION, 2, b'', b'error: ' + label + b'\n  Caused by: Request failed after 3 retries')
        for failure in (
                chain + b'error: application failed\n',
                chain + b'  Caused by: hash mismatch\n',
                chain.replace(url, b'https://pypi.org.attacker.invalid/simple'),
                chain.replace(url, b'https://user:pass@pypi.org/simple'),
                chain.replace(url, b'https://pypi.org:444/simple'),
                chain.replace(url, b'http://pypi.org/simple'),
                chain.replace(url, b'https://files.pythonhosted.org/other', 1),
                chain.replace(b'Connection refused (os error 61)', b'application timeout'),
                chain.replace(b'error: Request failed', b'error: application Request failed'),
                chain.replace(b'  Caused by: client error (Connect)\n', b'  Caused by: executable failed\n')):
            with self.subTest(failure=failure):
                self.assertIsNone(ready.classify_uv_failure(VERSION, 2, b'', failure))
        self.assertIsNone(ready.classify_uv_failure(VERSION, 2, b'application output', chain))
        self.assertIsNone(ready.classify_uv_failure(VERSION, 1, b'', chain))

    def test_wrong_catalog_hash_or_malformed_catalog_fails_without_retry(self):
        for simple, change in ((False, 'hash'), (True, 'hash'), (False, 'malformed')):
            calls, sleeps = [], []

            def fetch(url):
                calls.append(url)
                return catalog(url.endswith('/simple/dircue/'),
                               mutation=change if simple == url.endswith('/simple/dircue/') else None)

            with tempfile.TemporaryDirectory() as temporary:
                with self.subTest(simple=simple, mutation=change), self.assertRaises(ValueError):
                    ready.smoke(VERSION, EXPECTED, Path(temporary) / 'diagnostics',
                                fetch=fetch, run=lambda *_args, **_kwargs: self.fail('bad catalog reached uvx'),
                                sleep=sleeps.append)
            self.assertEqual(len(calls), 1 if not simple else 2)
            self.assertEqual(sleeps, [])

    def test_wrong_reported_version_unknown_executable_failure_and_timeout_are_fatal(self):
        cases = (
            lambda command: success(command, stdout=b'dircue 1.2.9\n'),
            lambda command: subprocess.CompletedProcess(command, 1, b'', b'No solution found for unrelated conflict'),
        )
        for result in cases:
            calls, sleeps = [], []

            def run(command, **_options):
                calls.append(command)
                return result(command)

            with tempfile.TemporaryDirectory() as temporary, self.subTest(result=result):
                with self.assertRaisesRegex(ValueError, 'unexpected executable version|exit 1'):
                    ready.smoke(VERSION, EXPECTED, Path(temporary) / 'diagnostics',
                                fetch=lambda url: catalog(url.endswith('/simple/dircue/')),
                                run=run, sleep=sleeps.append)
            self.assertEqual(len(calls), 1)
            self.assertEqual(sleeps, [])

        with tempfile.TemporaryDirectory() as temporary:
            with self.assertRaisesRegex(ValueError, 'execution state is unknown'):
                ready.smoke(VERSION, EXPECTED, Path(temporary) / 'diagnostics',
                            fetch=lambda url: catalog(url.endswith('/simple/dircue/')),
                            run=lambda *_args, **_kwargs: (_ for _ in ()).throw(
                                subprocess.TimeoutExpired('uvx', ready.UVX_TIMEOUT)),
                            sleep=lambda _: self.fail('timeouts must not retry'))

    def test_uvx_command_environment_is_pinned_and_diagnostics_are_bounded(self):
        poisoned = {'PATH': '/bin', 'UV_INDEX_URL': 'https://user:secret@private.example/simple',
                    'UV_CONFIG_FILE': '/tmp/evil.toml', 'UV_EXTRA_INDEX_URL': 'https://secret.example',
                    'PIP_INDEX_URL': 'https://private.example/simple', 'PYTHONPATH': '/tmp/shadow',
                    'PYTHONHOME': '/tmp/poisoned-python', 'HOME': '/tmp'}
        self.assertEqual(ready.uv_environment(poisoned), {'PATH': '/bin', 'HOME': '/tmp'})
        for url in (b'https://user:secret@example.test/path', b'https://user:p@secret@example.test',
                    b'https://example.test/path?token=secret', b'https://example.test/#secret'):
            self.assertNotIn(b'secret', ready.redact_diagnostic(url))
        self.assertLessEqual(len(ready.redact_diagnostic(b'x' * 100000)),
                             ready.MAX_DIAGNOSTIC_BYTES + len(b'\n...[diagnostic truncated]\n'))

    def test_output_directory_must_be_fresh(self):
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary) / 'existing'
            output.mkdir()
            with self.assertRaisesRegex(ValueError, 'must be fresh'):
                ready.smoke(VERSION, EXPECTED, output)

    def test_launch_error_keeps_diagnostics_without_exposing_error_details(self):
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary) / 'diagnostics'
            with self.assertRaisesRegex(ValueError, 'could not be started'):
                ready.smoke(VERSION, EXPECTED, output,
                            fetch=lambda url: catalog(url.endswith('/simple/dircue/')),
                            run=lambda *_args, **_kwargs: (_ for _ in ()).throw(
                                FileNotFoundError('secret-token-in-os-message')))
            result = (output / 'attempt-1/result.txt').read_text()
            self.assertIn('FileNotFoundError', result)
            self.assertNotIn('secret-token', result)

    def test_global_monotonic_deadline_stops_retry_loop(self):
        now = [0.0]
        calls = []

        def run(command, **_options):
            calls.append(command)
            now[0] += 52
            return subprocess.CompletedProcess(
                command, 2, b'', b'error: No solution found when resolving dependencies:\n'
                b'Because there is no version of dircue==1.3.0 and you require it.')

        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary) / 'diagnostics'
            with self.assertRaisesRegex(ValueError, 'global retry deadline'):
                ready.smoke(VERSION, EXPECTED, output,
                            fetch=lambda url: catalog(url.endswith('/simple/dircue/')),
                            run=run, sleep=lambda duration: now.__setitem__(0, now[0] + duration),
                            monotonic=lambda: now[0])
            self.assertLessEqual(len(calls), ready.MAX_ATTEMPTS)
            self.assertEqual(len(calls), 5)

    def test_inventory_uses_existing_exact_seven_wheel_validation(self):
        self.assertEqual(pypi_index_ready.expected_inventory(VERSION, json.dumps(EXPECTED)), EXPECTED)
        with self.assertRaises(ValueError):
            pypi_index_ready.expected_inventory(VERSION, '{}')


if __name__ == '__main__':
    unittest.main()
