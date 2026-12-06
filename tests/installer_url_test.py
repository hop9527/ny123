"""Check the node installer's panel URL options without installing anything.

Runs scripts/install-agent.sh with --dry-run (uname reports Linux amd64, so
this also runs in Git Bash on Windows) and the endpoint checks the installer
hands to Python. Needs bash only; no root, network or changes to the host.
"""
import pathlib
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
SCRIPT = (ROOT / 'scripts/install-agent.sh').read_text(encoding='utf-8')
COMMIT = 'b' * 40
BASH = shutil.which('bash')
# Pretend to be a Linux amd64 host; the dry run stops before any change. The
# arguments arrive NUL-separated on stdin: Windows command lines would lose
# quotes before Git Bash sees them.
LINUX = 'uname() { case $1 in -m) echo x86_64;; -s) echo Linux;; esac; }; export -f uname; mapfile -d "" -t args; exec bash "$1" "${args[@]}"'


def heredoc(marker):
    """The Python program the installer passes in a <<'marker' here-document."""
    return SCRIPT.split("<<'" + marker + "'\n", 1)[1].split('\n' + marker + '\n', 1)[0]


@unittest.skipUnless(BASH, 'Requires bash')
class InstallerPanelURLTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory(prefix='nekopass-installer-url-')
        root = pathlib.Path(cls.tmp.name)
        # The installer as published under /downloads/ny123/<commit>/.
        cls.source = root / 'install-agent.sh'
        cls.source.write_bytes(SCRIPT.replace("SOURCE_COMMIT=''", "SOURCE_COMMIT='" + COMMIT + "'", 1).encode())
        cls.release = root / 'release-install-agent.sh'
        cls.release.write_bytes(SCRIPT.encode())

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def dry_run(self, *args, script=None, ok=True):
        p = subprocess.run([BASH, '-c', LINUX, '_', str(script or self.source)], input='\0'.join(('--dry-run',) + args).encode(),
                           capture_output=True, timeout=60)
        output = (p.stdout + p.stderr).decode(errors='replace')
        self.assertEqual(p.returncode == 0, ok, output)
        return output

    def test_url_sets_websocket_endpoint_and_downloads(self):
        for url, normal, endpoint in [
            ('https://ny333.fluxapi.pro', 'https://ny333.fluxapi.pro', 'wss://ny333.fluxapi.pro'),
            ('https://ny333.fluxapi.pro/', 'https://ny333.fluxapi.pro', 'wss://ny333.fluxapi.pro'),
            ('https://panel.example.test:8443/nekopass//', 'https://panel.example.test:8443/nekopass', 'wss://panel.example.test:8443/nekopass'),
            ('https://[2001:db8::1]:8443', 'https://[2001:db8::1]:8443', 'wss://[2001:db8::1]:8443'),
            ('https://203.0.113.5', 'https://203.0.113.5', 'wss://203.0.113.5'),
            # Scheme and host are case-insensitive; the path keeps its case.
            ('HTTPS://NY333.FluxAPI.pro/Panel', 'https://ny333.fluxapi.pro/Panel', 'wss://ny333.fluxapi.pro/Panel'),
            ('Https://[2001:DB8::1]', 'https://[2001:db8::1]', 'wss://[2001:db8::1]'),
        ]:
            with self.subTest(url=url):
                output = self.dry_run('-t', 'fixture-node-token', '-u', url)
                self.assertIn('Panel URL: %s (control endpoint %s)' % (normal, endpoint), output)
                self.assertIn('Download base: %s/downloads/ny123' % normal, output)
                self.assertNotIn('fixture-node-token', output)

    def test_plain_http_url_needs_https_downloads(self):
        output = self.dry_run('-t', 'fixture-node-token', '-u', 'http://192.0.2.10:8080', ok=False)
        self.assertIn('needs --download-base', output)
        output = self.dry_run('-t', 'fixture-node-token', '-u', 'http://192.0.2.10:8080', '-d', 'https://mirror.example.test/downloads/ny123')
        self.assertIn('control endpoint ws://192.0.2.10:8080', output)
        self.assertNotIn('Download base:', output)

    def test_release_installer_needs_a_download_base_for_urls(self):
        # The default release build cannot connect through a panel URL.
        output = self.dry_run('-t', 'fixture-node-token', '-u', 'https://panel.example.test', script=self.release, ok=False)
        self.assertIn('--url needs --download-base', output)
        output = self.dry_run('-t', 'fixture-node-token', '-u', 'https://panel.example.test', '-d', 'https://mirror.example.test/releases',
                              script=self.release)
        self.assertIn('control endpoint wss://panel.example.test', output)
        self.assertNotIn('Download base:', output)

    def test_download_base_option_wins(self):
        output = self.dry_run('-t', 'fixture-node-token', '-u', 'https://panel.example.test', '-d', 'https://mirror.example.test/downloads/ny123')
        self.assertIn('control endpoint wss://panel.example.test', output)
        self.assertNotIn('Download base:', output)

    def test_invalid_urls_are_refused(self):
        for url in ['https://user@panel.example.test', 'https://user:pw@panel.example.test', 'https://panel.example.test?x=1',
                    'https://panel.example.test/#top', 'https://panel.example.test:0', 'https://panel.example.test:65536',
                    'https://panel.example.test/a/../b', 'https://panel.example.test/./b', 'https://panel.example.test//b',
                    'ftp://panel.example.test', 'wss://panel.example.test', 'panel.example.test', 'https://', 'https://-bad.example',
                    'https://bad_host.example', 'https://panel.example.test/a b', "https://panel.example.test/x'y", 'https://[panel.example.test]']:
            with self.subTest(url=url):
                self.assertIn('Invalid --url', self.dry_run('-t', 'fixture-node-token', '-u', url, ok=False))

    def test_url_replaces_other_connection_options(self):
        for option in [['-s', 'https://panel.example.test:9443'], ['-p', 'https://panel.example.test'], ['-i', 'a' * 64]]:
            with self.subTest(option=option[0]):
                output = self.dry_run('-t', 'fixture-node-token', '-u', 'https://panel.example.test', *option, ok=False)
                self.assertIn('--url replaces', output)

    def test_connect_host(self):
        for value, shown in [('exit-1.example.com', 'exit-1.example.com'), ('203.0.113.7', '203.0.113.7'), ('[2001:db8::7]', '2001:db8::7'), ('2001:db8::7', '2001:db8::7')]:
            with self.subTest(value=value):
                output = self.dry_run('-t', 'fixture-node-token', '-u', 'https://panel.example.test', '--connect-host', value)
                self.assertIn('Connect host: ' + shown, output)
        for value in ['bad host', 'https://exit.example.com', 'exit.example.com:443', '-exit.example.com', 'a..b', 'exit/1', "x'y"]:
            with self.subTest(value=value):
                output = self.dry_run('-t', 'fixture-node-token', '-u', 'https://panel.example.test', '--connect-host', value, ok=False)
                self.assertIn('Invalid --connect-host', output)

    def test_upgrade_existing_takes_only_downloads_from_url(self):
        output = self.dry_run('--upgrade-existing', '-u', 'https://panel.example.test')
        self.assertIn('Panel URL: https://panel.example.test (the installed connection is kept)', output)
        self.assertIn('Download base: https://panel.example.test/downloads/ny123', output)
        self.assertNotIn('control endpoint', output)
        # A plain-HTTP panel cannot serve downloads; the installed source is used.
        self.assertNotIn('Download base:', self.dry_run('--upgrade-existing', '-u', 'http://192.0.2.10:8080'))
        for extra in [['--connect-host', 'exit.example.com'], ['-t', 'fixture-node-token'], ['-s', 'https://panel.example.test:9443']]:
            with self.subTest(extra=extra[0]):
                output = self.dry_run('--upgrade-existing', '-u', 'https://panel.example.test', *extra, ok=False)
                self.assertIn('uses only the installed configuration', output)
        output = self.dry_run('--upgrade-existing', '-u', 'https://panel.example.test', script=self.release, ok=False)
        self.assertIn('uses only the installed configuration', output)

    def test_legacy_options_still_work(self):
        self.dry_run('-s', 'https://control.example.test:9443', '-t', 'fixture-node-token', '-d', 'https://mirror.example.test/downloads/ny123')
        self.dry_run('-p', 'https://panel.example.test', '-i', 'a' * 64, script=self.release)
        self.dry_run('--upgrade-existing', '-d', 'https://panel.example.test/downloads/ny123')
        self.dry_run('--upgrade-existing')

    def check_server(self, endpoint):
        return subprocess.run([sys.executable, '-c', heredoc('PY_CHECK_SERVER'), endpoint], capture_output=True, text=True, timeout=30).returncode == 0

    def test_installed_endpoint_forms(self):
        for endpoint in ['wss://ny333.fluxapi.pro', 'wss://panel.example.test:8443/nekopass', 'ws://192.0.2.10:8080', 'wss://[2001:db8::1]',
                         'https://control.example.test:9443', 'http://192.0.2.10:9443', '192.0.2.10:9443']:
            with self.subTest(endpoint=endpoint):
                self.assertTrue(self.check_server(endpoint))
        for endpoint in ['wss://ny333.fluxapi.pro/', 'wss://user@panel.example.test', 'wss://panel.example.test?x', 'wss://panel.example.test#x',
                         'wss://panel.example.test:0', 'wss://panel.example.test:', 'wss://', 'https://panel.example.test',
                         'https://panel.example.test:9443/x', 'ftp://panel.example.test:21', 'wss://panel.example.test/a b', 'wss://panel.example.test:70000']:
            with self.subTest(endpoint=endpoint):
                self.assertFalse(self.check_server(endpoint))

    def test_legacy_endpoint_comparison(self):
        def same(old, new):
            return subprocess.run([sys.executable, '-c', heredoc('PY_COMPARE_ENDPOINTS'), old, new], timeout=30).returncode == 0
        for old, new in [('http://h.example:9443', 'https://h.example:9443'), ('h.example:9443', 'https://h.example:9443'),
                         ('wss://p.example', 'wss://p.example:443'), ('wss://p.example', 'https://p.example:443')]:
            self.assertTrue(same(old, new), (old, new))
        for old, new in [('https://h.example:9443', 'https://h.example:9444'), ('https://a.example:9443', 'https://b.example:9443'),
                         ('ws://p.example', 'wss://p.example'), ('https://h.example:9443', 'wss://h.example')]:
            self.assertFalse(same(old, new), (old, new))

    def test_state_reset_rule(self):
        # A different token always archives the state; with --url the token
        # alone identifies the node, and --server keeps comparing endpoints.
        block = SCRIPT.split('if [[ -f "$STATE_DIR/state.db" ]]; then', 1)[1].split("<<'PY_COMPARE_ENDPOINTS'", 1)[0]
        self.assertIn('if [[ -z "$OLD_TOKEN" || "$TOKEN" != "$OLD_TOKEN" ]]; then RESET_STATE=1', block)
        self.assertIn('elif [[ -z $URL && "$SERVER" != "$OLD_SERVER" ]]; then', block)
        # With a new connect command the Agent archives its accounting itself
        # and keeps its instance, so the panel gives the machine its server
        # back; the installer only leaves the marker (removed on failure).
        reset = SCRIPT.split('if ((RESET_STATE)) && [[ -n $URL && -n $SOURCE_COMMIT ]]; then', 1)[1].split('\nfi\n', 1)[0]
        self.assertIn('RESET_MARKER="$STATE_DIR/state.db.reset"', reset)
        # Root creates the marker in the Agent's directory without following
        # a planted link, and keeps an untouched copy for the rollback.
        self.assertIn('rm -f -- "$RESET_MARKER"\n (set -C; : > "$RESET_MARKER")', reset)
        self.assertIn('copy=$(mktemp "$STATE_DIR/state.db.before-install-XXXXXXXX")', reset)
        # Only a complete copy may replace state.db in a rollback.
        self.assertLess(reset.index('then rm -f -- "$copy"; die'), reset.index('STATE_BACKUP=$copy'))
        self.assertNotIn(': > "$RESET_MARKER"\n', reset.replace('(set -C; : > "$RESET_MARKER")', ''))
        self.assertIn('mv -- "$STATE_DIR/state.db" "$STATE_BACKUP"', reset.split('elif ((RESET_STATE)); then', 1)[1])
        self.assertIn('if [[ -n "$RESET_MARKER" ]]; then rm -f -- "$RESET_MARKER"; fi', SCRIPT)
        self.assertIn('if [[ -n $RESET_MARKER && -n $STATE_BACKUP ]]; then rm -f -- "$STATE_BACKUP"; fi', SCRIPT.split('\nCHANGED=0\n', 1)[1])
        agent = (ROOT / 'internal/agent/identity.go').read_text(encoding='utf-8')
        self.assertIn('const resetMarkerSuffix = ".reset"', agent)

    def test_env_file_keeps_connect_host(self):
        self.assertIn("printf 'NEKOPASS_CONNECT_HOST=%s\\n' \"$CONNECT_HOST\"", SCRIPT)
        self.assertIn('OLD_CONNECT_HOST=$(read_env NEKOPASS_CONNECT_HOST)', SCRIPT)

    def test_service_menu_accepts_the_panel_url(self):
        # nekopassctl agent configure: a panel URL becomes its WebSocket endpoint.
        menu = (ROOT / 'scripts/nekopassctl.sh').read_text(encoding='utf-8')
        code = menu.split('server=$(python3 - "$server" <<\'PY\'\n', 1)[1].split('\nPY\n', 1)[0]

        def configure(raw):
            p = subprocess.run([sys.executable, '-c', code, raw], capture_output=True, timeout=30)
            return p.stdout.decode().strip() if p.returncode == 0 else None
        for raw, saved in [('https://ny333.fluxapi.pro/', 'wss://ny333.fluxapi.pro'), ('https://panel.example.test/nekopass', 'wss://panel.example.test/nekopass'),
                           ('HTTPS://Panel.Example.test/Nekopass', 'wss://panel.example.test/Nekopass'), ('http://192.0.2.10', 'ws://192.0.2.10'),
                           ('wss://panel.example.test:8443', 'wss://panel.example.test:8443'), ('192.0.2.10:9443', '192.0.2.10:9443'),
                           ('https://panel.example.test:8443/nekopass', 'wss://panel.example.test:8443/nekopass'),
                           # With a port and no path it may be a panel URL or a direct
                           # control port: the menu asks which.
                           ('http://192.0.2.10:8080', '?ws://192.0.2.10:8080\thttp://192.0.2.10:8080'),
                           ('https://control.example.test:9443/', '?wss://control.example.test:9443\thttps://control.example.test:9443')]:
            self.assertEqual(configure(raw), saved, raw)
        choose = menu.split(" if [[ $server == '?'* ]]; then\n", 1)[1].split('\n fi\n', 1)[0]
        # https://host:port needs an answer; http://IP:port defaults to the
        # documented direct control port.
        for raw, answer, saved in [('https://control.example.test:9443', '', None), ('https://control.example.test:9443', '1', 'wss://control.example.test:9443'),
                                   ('https://control.example.test:9443', '2', 'https://control.example.test:9443'),
                                   ('http://192.0.2.10:9443', '', 'http://192.0.2.10:9443'), ('http://192.0.2.10:9443', '1', 'ws://192.0.2.10:9443')]:
            script = 'fail() { echo "FAIL $1"; }; f() { local server=$1\n' + choose + '\n printf "SAVED %s" "$server"; }; f "$1"'
            p = subprocess.run([BASH, '-c', script, '_', configure(raw)], input=(answer + '\n').encode(), capture_output=True, timeout=30)
            out = p.stdout.decode()
            if saved is None:
                self.assertIn('FAIL', out, (raw, answer))
                self.assertNotIn('SAVED', out, (raw, answer))
            else:
                self.assertTrue(out.endswith('SAVED ' + saved), (raw, answer, out))
        for raw in ['panel.example.test', 'https://user@panel.example.test', 'https://panel.example.test?x',
                    'ftp://panel.example.test', 'https://panel.example.test:0', 'https://panel example.test']:
            self.assertIsNone(configure(raw), raw)


if __name__ == '__main__':
    unittest.main()
