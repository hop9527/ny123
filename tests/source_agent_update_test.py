"""Exercise source agent artifact validation without downloading or starting a service."""
import hashlib
import importlib.util
import io
import json
import os
import pathlib
import sys
import tempfile
import types
import unittest
from unittest import mock


def load_updater():
    path = pathlib.Path(__file__).resolve().parents[1] / 'scripts' / 'nekopass-update.py'
    spec = importlib.util.spec_from_file_location('source_agent_updater', path)
    module = importlib.util.module_from_spec(spec)
    # These POSIX modules are used for production service management only.
    stubs = {name: types.ModuleType(name) for name in ('pwd', 'fcntl')} if sys.platform == 'win32' else {}
    with mock.patch.dict(sys.modules, stubs):
        spec.loader.exec_module(module)
    return module


updater = load_updater()
COMMIT = 'a' * 40
BASE = 'https://panel.example.test/downloads/ny123'


class AgentDistributionTests(unittest.TestCase):
    def test_published_version_file(self):
        url = 'https://panel.example.test:8443/version.json'
        metadata = json.dumps({'version': COMMIT, 'published_at': '2026-01-01T00:00:00Z'}).encode()
        with mock.patch.object(updater.urllib.request, 'build_opener') as opener:
            opener.return_value.open.return_value = io.BytesIO(metadata)
            self.assertEqual(updater.latest_commit(url), COMMIT)
            request = opener.return_value.open.call_args.args[0]
            self.assertEqual(request.full_url, url)
            self.assertEqual(request.get_header('Accept'), 'application/json')
            self.assertEqual(request.get_header('Cache-control'), 'no-cache')
            redirect = opener.call_args.args[0]
            with self.assertRaises(ValueError):
                redirect.redirect_request(request, None, 302, '', {}, 'https://other.example.test/latest')

            for value in (COMMIT.encode(), b'{}', b'[]', b'{"version":42}', b'{"version":"v0.20.4"}',
                          json.dumps({'version': COMMIT.upper()}).encode(), metadata + b' ' * 4096):
                with self.subTest(value=value[:80]), self.assertRaises(ValueError):
                    opener.return_value.open.return_value = io.BytesIO(value)
                    updater.latest_commit(url)

    def verify(self, *, machine=62, corrupt=False, duplicate=False, reported=COMMIT):
        with tempfile.TemporaryDirectory() as temp:
            directory = pathlib.Path(temp)
            filename = 'nekopass-agent-linux-amd64'
            data = b'\x7fELF\x02\x01' + bytes(12) + machine.to_bytes(2, 'little') + b'fixture'
            digest = '0' * 64 if corrupt else hashlib.sha256(data).hexdigest()
            manifest = (digest + '  ' + filename + '\n') * (2 if duplicate else 1)

            def download(url, path, *args):
                blobs = {BASE + '/' + COMMIT + '/SHA256SUMS': manifest.encode(),
                         BASE + '/' + COMMIT + '/' + filename: data}
                path.write_bytes(blobs[url])

            output = directory / 'prepared-agent'
            with mock.patch.object(updater, 'download', download), mock.patch.object(updater, 'current', return_value=reported) as current:
                updater.prepare_agent(BASE, COMMIT, 'amd64', output, directory, 'nobody')
                current.assert_called_once_with(directory / filename, True, 'nobody')
            self.assertEqual(output.read_bytes(), data)

    def test_pinned_checksum_and_unprivileged_version(self):
        self.verify()

    def test_mismatch_is_rejected(self):
        for fixture in ({'machine': 183}, {'corrupt': True}, {'duplicate': True}, {'reported': 'v0.20.4'}):
            with self.subTest(fixture=fixture), self.assertRaises(ValueError):
                self.verify(**fixture)

    def test_source_is_pinned_to_https(self):
        for url in ('http://panel.example.test', 'https://u:p@panel.example.test', BASE + '?v=other'):
            with self.subTest(url=url), self.assertRaises(ValueError):
                updater.source_base(url)
        self.assertEqual(updater.source_base(BASE + '/'), BASE)

    def test_failed_restart_restores_previous_binary(self):
        real_path = pathlib.Path
        with tempfile.TemporaryDirectory() as temp:
            base = real_path(temp).resolve()
            binary = base / 'bin' / 'nekopass-agent'
            binary.parent.mkdir()
            binary.write_bytes(b'previous')

            def fake_path(value):
                return base if os.fspath(value) == '/opt/nekopass' else real_path(value)

            def prepare(_base, _version, _arch, destination, _stage, _account):
                destination.write_bytes(b'new')

            def run(args):
                if 'is-active' in args:
                    raise RuntimeError('fixture: service failed')

            with mock.patch.object(updater, 'pathlib', types.SimpleNamespace(Path=fake_path)), \
                 mock.patch.object(updater, 'prepare_agent', prepare), \
                 mock.patch.object(updater, 'current', return_value='v0.20.4'), \
                 mock.patch.object(updater.subprocess, 'run', return_value=types.SimpleNamespace(returncode=0)), \
                 mock.patch.object(updater.time, 'sleep'), mock.patch.object(updater, 'run', side_effect=run) as systemd:
                with self.assertRaisesRegex(RuntimeError, 'fixture: service failed'):
                    updater.update_source_agent('nekopass-agent', COMMIT, BASE, True)
                self.assertEqual(systemd.call_args_list.count(mock.call(['systemctl', 'restart', 'nekopass-agent'])), 2)
            self.assertEqual(binary.read_bytes(), b'previous')


if __name__ == '__main__':
    unittest.main()
