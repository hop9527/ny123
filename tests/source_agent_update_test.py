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
    def test_mirror_applies_only_to_configured_origin(self):
        with tempfile.TemporaryDirectory() as tmp:
            directory = pathlib.Path(tmp)
            config = directory / 'ny123-agent-mirror.json'
            cert = directory / 'ny123-agent-mirror.crt'
            with mock.patch.object(updater, 'config_dir', return_value=directory), mock.patch.object(updater, 'check_config') as checked:
                self.assertEqual(updater.source_transport('nekopass-agent', BASE), (BASE, None))
                settings = {'origin': 'https://PANEL.example.test:443', 'mirror': 'https://127.0.0.1:4443'}
                config.write_text(json.dumps(settings))
                mirror, cafile = updater.source_transport('nekopass-agent', BASE)
                self.assertEqual((mirror, cafile), ('https://127.0.0.1:4443/downloads/ny123', cert))
                checked.assert_has_calls([mock.call(config, 4096), mock.call(cert, 65536)])
                other = BASE.replace('.test', '.test:8443')
                self.assertEqual(updater.source_transport('nekopass-agent', other), (other, None))
                for key, url in [('origin', BASE), ('mirror', 'https://@example.test'), ('mirror', 'http://example.test'),
                                 ('mirror', 'https://example.test/path'), ('mirror', 'https://example.test:70000')]:
                    config.write_text(json.dumps(dict(settings, **{key: url})))
                    with self.subTest(url=url), self.assertRaises(ValueError):
                        updater.source_transport('nekopass-agent', BASE)

    def test_mirror_downloads_use_local_trust_and_refuse_redirects(self):
        with tempfile.TemporaryDirectory() as tmp:
            cert, output = (pathlib.Path(tmp) / name for name in ('mirror.crt', 'download'))
            output.write_bytes(b'data')
            with mock.patch.object(updater.shutil, 'which', return_value='curl'), mock.patch.object(updater, 'run') as run:
                updater.download('https://127.0.0.1/blob', output, cafile=cert)
                args = run.call_args.args[0]
                for flag, value in [('--cacert', str(cert)), ('--noproxy', '*'), ('--max-redirs', '0')]:
                    self.assertEqual(args[args.index(flag) + 1], value)
                self.assertIn('--capath', args)
            with mock.patch.object(updater.ssl, 'create_default_context') as context, \
                 mock.patch.object(updater.urllib.request, 'HTTPSHandler') as https, \
                 mock.patch.object(updater.urllib.request, 'build_opener') as opener:
                opener.return_value.open.return_value = io.BytesIO(json.dumps({'version': COMMIT}).encode())
                self.assertEqual(updater.latest_commit('https://127.0.0.1/version.json', cert), COMMIT)
                context.assert_called_once_with(cafile=cert)
                https.assert_called_once_with(context=context.return_value)
                handlers = opener.call_args.args
                self.assertEqual(handlers[0].proxies, {})
                with self.assertRaises(ValueError):
                    handlers[1].redirect_request(None, None, 302, '', {}, 'https://other.example.test/file')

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

            def download(url, path, *args, cafile=None):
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
            root = real_path(temp).resolve()
            # The original installer kept the default service in /opt/nekopass.
            base = root / 'nekopass'
            binary = base / 'bin' / 'nekopass-agent'
            binary.parent.mkdir(parents=True)
            binary.write_bytes(b'previous')

            def fake_path(value):
                text = os.fspath(value)
                if text == '/opt':
                    return root
                if text.startswith('/opt/'):
                    return root / text[len('/opt/'):]
                return real_path(value)

            def prepare(_base, _version, _arch, destination, _stage, _account, _cafile):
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

    def test_relocated_fastn3_binary_is_updated_in_place(self):
        real_path = pathlib.Path
        with tempfile.TemporaryDirectory() as temp:
            root = real_path(temp).resolve()
            base = root / 'fastn3'
            binary = base / 'bin' / 'fastn3'
            binary.parent.mkdir(parents=True)
            binary.write_bytes(b'previous')

            def fake_path(value):
                text = os.fspath(value)
                if text == '/opt':
                    return root
                if text.startswith('/opt/'):
                    return root / text[len('/opt/'):]
                return real_path(value)

            def prepare(_base, _version, _arch, destination, _stage, _account, _cafile):
                destination.write_bytes(b'new')

            def run(args):
                if 'is-active' in args:
                    raise RuntimeError('fixture: service failed')

            with mock.patch.object(updater, 'pathlib', types.SimpleNamespace(Path=fake_path)), \
                 mock.patch.object(updater, 'prepare_agent', prepare), \
                 mock.patch.object(updater, 'current', return_value='v0.20.4'), \
                 mock.patch.object(updater.subprocess, 'run', return_value=types.SimpleNamespace(returncode=0)), \
                 mock.patch.object(updater.time, 'sleep'), mock.patch.object(updater, 'run', side_effect=run):
                with self.assertRaisesRegex(RuntimeError, 'fixture: service failed'):
                    updater.update_source_agent('nekopass-agent', COMMIT, BASE, True)
            # The rollback restores the fastn3 path, not the legacy name.
            self.assertEqual(binary.read_bytes(), b'previous')
            self.assertFalse((base / 'bin' / 'nekopass-agent').exists())


if __name__ == '__main__':
    unittest.main()
