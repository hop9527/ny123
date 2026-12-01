"""The source updater only accepts a pinned revision, and reports the actual deployed receipt."""
import hashlib
import importlib.util
import json
import pathlib
import subprocess
import tempfile
import unittest
from unittest import mock

loc = pathlib.Path(__file__).resolve().parents[1] / 'scripts/source-panel-update.py'
spec = importlib.util.spec_from_file_location('panel_bridge', loc)
bridge = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bridge)


class SourceUpdateTests(unittest.TestCase):
    def test_node_manifest_covers_both_architectures_and_installer(self):
        commit = 'a' * 40
        with tempfile.TemporaryDirectory() as d:
            web = pathlib.Path(d).resolve()
            assets = web / 'downloads' / 'ny123' / commit
            assets.mkdir(parents=True)
            lines = []
            for name in sorted(bridge.ASSETS):
                data = name.encode()
                (assets / name).write_bytes(data)
                lines.append(hashlib.sha256(data).hexdigest() + '  ' + name)
            manifest = assets / 'SHA256SUMS'
            manifest.write_text('\n'.join(lines))
            bridge.verify_assets(web, commit)
            manifest.write_text('\n'.join(lines[:-1]))
            with self.assertRaisesRegex(ValueError, 'Incomplete'):
                bridge.verify_assets(web, commit)
            manifest.write_text('\n'.join(lines))
            (assets / 'nekopass-agent-linux-arm64').write_bytes(b'changed')
            with self.assertRaisesRegex(ValueError, 'checksum mismatch'):
                bridge.verify_assets(web, commit)

    def test_completion_requires_matching_receipt(self):
        for success in (True, False):
            with self.subTest(success=success), tempfile.TemporaryDirectory() as d:
                d = pathlib.Path(d)
                pending, result = d / 'request', d / 'result'
                config, receipt = d / 'config', d / 'receipt'
                commit = 'b' * 40
                data = {'generation': 7, 'version': commit}
                pending.write_text(json.dumps(data))
                config.write_text('/opt/site/update-from-source.sh\n/opt/site/ny123\n')
                receipt.write_text(commit if success else 'c' * 40)
                with mock.patch.multiple(bridge, REQUEST=pending, RESULT=result, CONFIG=config, RECEIPT=receipt), \
                        mock.patch.object(bridge, 'read_request', return_value=data), \
                        mock.patch.object(bridge, 'trusted', side_effect=lambda p, **kw: pathlib.Path(p)), \
                        mock.patch.object(bridge, 'atomic', side_effect=lambda p, s, mode: p.write_text(s)), \
                        mock.patch.object(subprocess, 'run') as launch:
                    if success:
                        bridge.process()
                    else:
                        with self.assertRaisesRegex(RuntimeError, 'revision'):
                            bridge.process()
                args, options = launch.call_args
                self.assertEqual(args[0][0], '/bin/bash')
                self.assertEqual(options['env']['NY123_EXPECT_COMMIT'], commit)
                self.assertNotIn(commit, args[0])
                self.assertEqual(json.loads(result.read_text())['state'], 'completed' if success else 'failed')
                self.assertFalse(pending.exists())


if __name__ == '__main__':
    unittest.main()
