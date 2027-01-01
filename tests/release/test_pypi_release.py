"""Publication must preserve the verified GitHub wheel payloads."""

import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import textwrap
import unittest
from unittest import mock
import zipfile

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'scripts'))
import draft_release  # noqa: E402
import pypi_release  # noqa: E402
import wheels  # noqa: E402
from test_wheels import fixture_release  # noqa: E402


def sha(data):
    return hashlib.sha256(data).hexdigest()


def fixture(directory, readme=b'# dircue\n', version='0.1.0'):
    release = directory / 'release'
    provenance = fixture_release(release, readme=readme, version=version)
    publication = directory / 'publication'
    wheel_receipt = wheels.package(release, publication)
    platforms = []
    for (os_name, arch), tags in wheels.PLATFORMS.items():
        archive = next(row for row in provenance['archives']
                       if (row['os'], row['arch']) == (os_name, arch))
        platforms.append({'platform': os_name + '-' + arch,
                          'core_sha256': archive['binary_sha256'], 'wheels': len(tags)})
    candidate = {'version': version, 'commit': '0' * 40, 'platforms': platforms}
    (publication / 'release-candidate.json').write_text(json.dumps(candidate))
    (publication / 'SHA256SUMS.sigstore.json').write_text('{}')
    manifest = {row['name']: row['sha256'] for row in provenance['archives']}
    manifest.update({row['name']: row['sha256'] for row in wheel_receipt['wheels']})
    manifest['release-candidate.json'] = sha((publication / 'release-candidate.json').read_bytes())
    (publication / 'SHA256SUMS').write_text(''.join(f'{digest}  {name}\n'
                                                     for name, digest in sorted(manifest.items())))
    (publication / 'wheel-provenance.json').unlink()
    (publication / 'release-provenance.json').unlink()
    return publication


class PyPIPublicationTests(unittest.TestCase):
    def test_release_identity_and_seven_wheels(self):
        for version, package in [('2.0.0', '2.0.0'), ('2.0.0-alpha.0', '2.0.0a0'),
                                 ('2.0.0-beta.12', '2.0.0b12'), ('2.0.0-rc.1', '2.0.0rc1')]:
            with self.subTest(version=version), tempfile.TemporaryDirectory() as temporary:
                prerelease = version != package
                state = {'tagName': 'v' + version, 'isDraft': False, 'isPrerelease': prerelease}
                draft_release.check_release(version, state, draft=False)
                for change in ({'isDraft': True}, {'isPrerelease': not prerelease},
                               {'isPrerelease': int(prerelease)}, {'tagName': 'v2.0.1'}):
                    with self.assertRaises(ValueError):
                        draft_release.check_release(version, state | change, draft=False)

                directory = fixture(Path(temporary), version=version)
                result = pypi_release.verify(directory, version, '0' * 40)
                self.assertEqual(len(result), 7)
                for name in result:
                    self.assertTrue(name.startswith(f'dircue-{package}-py3-none-'), name)

    def test_protected_upload_accepts_only_the_seven_verified_wheels(self):
        workflow = (ROOT / '.github/workflows/publish-pypi.yml').read_text()
        publish = workflow.split('  publish:\n', 1)[1].split('  lock-smoke:\n', 1)[0]
        self.assertIn('environment: pypi', publish)
        self.assertIn('--trusted-publishing always', publish)
        self.assertIn('EXPECTED_WHEELS_JSON: ${{ needs.verify.outputs.wheel_hashes }}', publish)
        check = textwrap.dedent(publish.split("python - <<'PY'\n", 1)[1].split("          PY\n", 1)[0])

        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            dist = root / 'dist'
            dist.mkdir()
            directory = fixture(dist, version='2.0.0-rc.1').rename(dist / 'pypi')
            hashes = pypi_release.verify(directory, '2.0.0-rc.1', '0' * 40)
            manifest = sha((directory / 'SHA256SUMS').read_bytes())

            def recheck():
                return subprocess.run([sys.executable, '-I', '-O', '-c', check], cwd=root,
                                      env=dict(os.environ, EXPECTED_MANIFEST_SHA256=manifest,
                                               EXPECTED_WHEELS_JSON=json.dumps(hashes)),
                                      capture_output=True, text=True)

            result = recheck()
            self.assertEqual(result.returncode, 0, result.stderr)
            wheel = next(directory.glob('*.whl'))
            wheel.write_bytes(b'changed')
            self.assertNotEqual(recheck().returncode, 0)
            wheel.rename(directory / wheel.name.replace('2.0.0rc1', '2.0.0'))
            self.assertIn('wheel inventory changed', recheck().stderr)

    def test_valid_record_cannot_substitute_for_release_source(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = fixture(Path(temporary))
            sources = wheels.python_files()
            sources['dircue/_api.py'] += b'# different\n'
            with mock.patch.object(wheels, 'python_files', return_value=sources):
                with self.assertRaisesRegex(ValueError, 'Python package differs'):
                    pypi_release.verify(directory, '0.1.0', '0' * 40)

    def test_wrong_commit_or_version_is_rejected(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = fixture(Path(temporary))
            with self.assertRaisesRegex(ValueError, 'version or commit'):
                pypi_release.verify(directory, '0.1.0', '1' * 40)
            with self.assertRaises(ValueError):
                pypi_release.verify(directory, '0.2.0', '0' * 40)

    def test_stale_pypi_description_is_rejected(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = fixture(Path(temporary),
                                readme=b'# dircue\n\nThere is no PyPI package.\n')
            with self.assertRaisesRegex(ValueError, 'stale PyPI availability claim'):
                pypi_release.verify(directory, '0.1.0', '0' * 40)

    def test_published_wheel_metadata_uses_release_links(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = fixture(Path(temporary),
                                readme=b'# dircue\n\n[guide](docs/DISTRIBUTION.md)\n')
            pypi_release.verify(directory, '0.1.0', '0' * 40)
            with zipfile.ZipFile(sorted(directory.glob('*.whl'))[0]) as archive:
                metadata = archive.read('dircue-0.1.0.dist-info/METADATA').decode()
            self.assertIn('](https://github.com/war-and-code/dircue/blob/v0.1.0/'
                          'docs/DISTRIBUTION.md)', metadata)

    def test_missing_extra_or_corrupt_wheel_is_rejected(self):
        for corruption in ('missing', 'extra', 'payload'):
            with self.subTest(corruption=corruption), tempfile.TemporaryDirectory() as temporary:
                directory = fixture(Path(temporary))
                wheel = sorted(directory.glob('*.whl'))[0]
                if corruption == 'missing':
                    wheel.unlink()
                elif corruption == 'extra':
                    shutil.copyfile(wheel, directory / 'unlisted.whl')
                else:
                    wheel.write_bytes(wheel.read_bytes() + b'changed')
                with self.assertRaises(ValueError):
                    pypi_release.verify(directory, '0.1.0', '0' * 40)

    def test_wheel_record_mutation_is_rejected_even_if_manifest_is_updated(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = fixture(Path(temporary))
            wheel = sorted(directory.glob('*.whl'))[0]
            with zipfile.ZipFile(wheel) as archive:
                entries = {row.filename: archive.read(row) for row in archive.infolist()}
            entries['dircue/__main__.py'] = b'changed after packaging\n'
            wheels.write_wheel(wheel, entries)
            lines = (directory / 'SHA256SUMS').read_text().splitlines()
            (directory / 'SHA256SUMS').write_text(''.join(
                f'{sha(wheel.read_bytes()) if line.endswith(wheel.name) else line.split("  ", 1)[0]}  '
                f'{line.split("  ", 1)[1]}\n' for line in lines))
            with self.assertRaisesRegex(ValueError, 'RECORD mismatch'):
                pypi_release.verify(directory, '0.1.0', '0' * 40)

    def test_executable_mode_is_checked_even_when_record_is_intact(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = fixture(Path(temporary))
            wheel = next(directory.glob('*musllinux*whl'))
            with zipfile.ZipFile(wheel) as archive:
                entries = [(row, archive.read(row)) for row in archive.infolist()]
            with zipfile.ZipFile(wheel, 'w') as archive:
                for row, content in entries:
                    if row.filename == 'dircue/bin/dircue':
                        row.external_attr = 0o100644 << 16
                    archive.writestr(row, content)
            with self.assertRaisesRegex(ValueError, 'executable file mode'):
                draft_release.read_archive(wheel)

    def test_multiple_platform_tags_rejected_with_valid_record(self):
        metadata = wheels.wheel_metadata

        def ambiguous(tag):
            return b'Tag: py3-none-any\n' + metadata(tag)

        with tempfile.TemporaryDirectory() as temporary:
            with mock.patch.object(wheels, 'wheel_metadata', side_effect=ambiguous):
                directory = fixture(Path(temporary))
            with self.assertRaisesRegex(ValueError, 'platform tag differs'):
                pypi_release.verify(directory, '0.1.0', '0' * 40)

    def test_candidate_platform_count_is_rejected(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = fixture(Path(temporary))
            path = directory / 'release-candidate.json'
            candidate = json.loads(path.read_text())
            candidate['platforms'][0]['wheels'] = 7
            path.write_text(json.dumps(candidate))
            manifest = (directory / 'SHA256SUMS').read_text()
            old = next(line for line in manifest.splitlines() if line.endswith('  release-candidate.json'))
            (directory / 'SHA256SUMS').write_text(manifest.replace(old, sha(path.read_bytes()) + '  release-candidate.json'))
            with self.assertRaisesRegex(ValueError, 'wheel count'):
                pypi_release.verify(directory, '0.1.0', '0' * 40)


if __name__ == '__main__':
    unittest.main()
