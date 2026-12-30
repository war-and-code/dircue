"""Focused safety and provenance checks for the public corpus materializer."""
from io import BytesIO
import hashlib
import json
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch
from urllib.error import HTTPError

import public


class PublicCorpusTests(unittest.TestCase):
    @patch("public.time.sleep")
    @patch("public.urllib.request.urlopen")
    def test_blob_retry_is_bounded_and_preserves_oversize_detection(self, fetch, sleep):
        def throttle():
            return HTTPError("test", 429, "busy", {"Retry-After": "2"}, None)

        fetch.side_effect = [throttle(), BytesIO(b"abcde")]
        self.assertEqual(public.download_blob("test", 3), b"abcd")
        sleep.assert_called_once_with(2)
        fetch.reset_mock()
        fetch.side_effect = [throttle() for _ in range(3)]
        with self.assertRaises(HTTPError):
            public.download_blob("test", 3)
        self.assertEqual(fetch.call_count, 3)

    @patch("public.time.sleep")
    @patch("public.urllib.request.urlopen")
    def test_throttled_raw_download_uses_pinned_blob_and_verifies_content(self, fetch, sleep):
        manifest = json.loads((Path(__file__).parent / 'public_corpus.json').read_text())
        spec = next(c for c in manifest['corpora'] if c['id'] == 'linux-kernel-slice')
        first = spec['files'][0]
        fetch.side_effect = [HTTPError("test", 429, "busy", {}, None), BytesIO(b"x" * first['bytes'])]
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaisesRegex(RuntimeError, 'SHA-256'):
                public.materialize_blobs(spec, Path(tmp), None)
            self.assertFalse((Path(tmp) / first['path']).exists())
        sleep.assert_called_once_with(5)
        self.assertEqual(fetch.call_count, 2)
        request = fetch.call_args.args[0]
        self.assertEqual(request.full_url, 'https://api.github.com/repos/torvalds/linux/git/blobs/' + first['git_oid'])
        self.assertEqual(request.get_header('Accept'), 'application/vnd.github.raw+json')

    @patch("public.urllib.request.urlopen")
    def test_blob_permanent_error_or_long_backoff_stops(self, fetch):
        for code in (404, 429):
            fetch.reset_mock()
            fetch.side_effect = HTTPError("test", code, "stop", {"Retry-After": "120"}, None)
            with self.assertRaises(HTTPError):
                public.download_blob("test", 3)
            fetch.assert_called_once()

    def make_archive(self, archive, prefix, members):
        with tarfile.open(archive, 'w:gz') as bundle:
            root = tarfile.TarInfo(prefix.rstrip('/'))
            root.type = tarfile.DIRTYPE
            bundle.addfile(root)
            for name, data in members:
                info = tarfile.TarInfo(name)
                info.size = len(data)
                bundle.addfile(info, BytesIO(data))

    def test_archive_root_and_verified_license(self):
        with tempfile.TemporaryDirectory() as temporary:
            work = Path(temporary)
            archive = work / 'fixture.tar.gz'
            license_data = b'fixture license\n'
            self.make_archive(archive, 'project-deadbeef/', [
                ('project-deadbeef/COPYING', license_data),
                ('project-deadbeef/lib/example.pm', b'package Example;\n'),
            ])
            spec = {
                'id': 'fixture',
                'archive_url': 'unused',
                'archive_sha256': hashlib.sha256(archive.read_bytes()).hexdigest(),
                'archive_prefix': 'project-deadbeef/',
                'repository_license': {
                    'path': 'COPYING',
                    'sha256': hashlib.sha256(license_data).hexdigest(),
                },
            }
            target = work / 'target'
            target.mkdir()
            downloads = work / 'downloads'
            downloads.mkdir()
            receipt = public.materialize_archive(spec, target, archive, downloads)
            self.assertEqual(receipt['regular_files'], 2)
            self.assertEqual(receipt['skipped_nonregular'], 0)
            self.assertTrue(receipt['used_supplied_archive'])
            self.assertEqual((target / 'lib/example.pm').read_bytes(), b'package Example;\n')

    def test_manifest_records_each_kernel_file_license(self):
        manifest = json.loads((Path(__file__).parent / 'public_corpus.json').read_text())
        kernel = next(corpus for corpus in manifest['corpora'] if corpus['id'] == 'linux-kernel-slice')
        self.assertEqual(len(kernel['files']), 5)
        for file_spec in kernel['files']:
            self.assertTrue(file_spec['spdx'])
            self.assertEqual(len(file_spec['sha256']), 64)

    def test_fixture_commit_preserves_upstream_ignored_files(self):
        with tempfile.TemporaryDirectory() as temporary:
            fixture = Path(temporary)
            (fixture / '.gitignore').write_text('generated.pm\n')
            (fixture / 'generated.pm').write_text('package Generated;\n')
            public.initialize_fixture(fixture)
            tracked = public.synthetic.git(fixture, 'ls-files').splitlines()
            self.assertEqual(tracked, ['.gitignore', 'generated.pm'])


if __name__ == '__main__':
    unittest.main()
