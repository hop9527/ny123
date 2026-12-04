#!/usr/bin/python3
"""systemd bridge between the unprivileged control panel and the source deployment CLI."""
import argparse
import hashlib
import json
import os
import pathlib
import re
import stat
import subprocess
import tempfile

CONFIG = pathlib.Path('/etc/nekopass/source-updates')
STATE = pathlib.Path('/var/lib/nekopass')
RECEIPT = pathlib.Path('/var/lib/ny123-source/deployed.commit')
UNITS = pathlib.Path('/etc/systemd/system')
NAME = 'nekopass-source-update'
REQUEST = STATE / 'source-update-request.json'
RESULT = STATE / 'source-update-result.json'
SHA = re.compile(r'[a-f0-9]{40}')
PROTOCOL_OUTPUT = re.compile(r'[0-9]{1,9}')
ASSETS = {'install-agent.sh', 'nekopass-agent-linux-amd64', 'nekopass-agent-linux-arm64'}


def verify_assets(web, commit):
    if not SHA.fullmatch(commit):
        raise ValueError('Invalid source commit')
    folder = pathlib.Path(web) / 'downloads' / 'ny123' / commit
    if folder.resolve() != folder.absolute() or {p.name for p in folder.iterdir()} != ASSETS | {'SHA256SUMS'}:
        raise ValueError('Incomplete node distribution')
    if any(not stat.S_ISREG(p.lstat().st_mode) or p.stat().st_nlink != 1 for p in folder.iterdir()):
        raise ValueError('Invalid node distribution file')
    manifest = folder / 'SHA256SUMS'
    if manifest.stat().st_size > 1024:
        raise ValueError('Invalid node manifest size')
    lines = manifest.read_text(encoding='ascii').splitlines()
    expected = {}
    for line in lines:
        digest, name = line.split('  ', 1)
        if name not in ASSETS or name in expected or not re.fullmatch(r'[a-f0-9]{64}', digest):
            raise ValueError('Invalid node manifest')
        expected[name] = digest
    if set(expected) != ASSETS:
        raise ValueError('Incomplete node manifest')
    for name, digest in expected.items():
        h = hashlib.sha256()
        with (folder / name).open('rb') as inp:
            for block in iter(lambda: inp.read(1 << 20), b''):
                h.update(block)
        if h.hexdigest() != digest:
            raise ValueError('Node asset checksum mismatch: ' + name)


def trusted(path, directory=False):
    path = pathlib.Path(path)
    if not path.is_absolute() or '..' in path.parts or '\n' in str(path) or '\r' in str(path):
        raise ValueError('Invalid source deployment path')
    for item in (path, *path.parents):
        entry = item.lstat()
        kind = stat.S_ISREG if item == path and not directory else stat.S_ISDIR
        if not kind(entry.st_mode) or entry.st_uid != 0 or entry.st_mode & 0o022:
            raise ValueError('Deployment path must be root-controlled: ' + str(item))
    return path


def atomic(path, text, mode):
    fd, name = tempfile.mkstemp(dir=path.parent, prefix='.ny123-')
    try:
        with os.fdopen(fd, 'w', encoding='utf-8') as out:
            out.write(text)
            out.flush()
            os.fchmod(out.fileno(), mode)
            os.fsync(out.fileno())
        os.replace(name, path)
    finally:
        pathlib.Path(name).unlink(missing_ok=True)


def deployed_protocol(web):
    """The capability version the installed panel advertises, if it reports one.

    Older binaries print no protocol field and newer manifests may omit it, so
    the value is optional everywhere: when it cannot be read the manifest keeps
    exactly the shape it had before the field existed.
    """
    try:
        binary = trusted(pathlib.Path(web).parent / 'bin' / 'nekopass')
        out = subprocess.run([str(binary), '-protocol'], capture_output=True, text=True, timeout=30)
    except (OSError, ValueError, subprocess.SubprocessError):
        return None
    value = out.stdout.strip()
    if out.returncode != 0 or not PROTOCOL_OUTPUT.fullmatch(value):
        return None
    return int(value)


def publish_version(site, web, commit):
    if not SHA.fullmatch(commit) or trusted(RECEIPT).read_text().strip() != commit:
        raise ValueError('Only the deployed commit can be published')
    fields = {'version': commit}
    protocol = deployed_protocol(web)
    if protocol is not None:
        fields['protocol_version'] = protocol
    text = json.dumps(fields) + '\n'
    targets = []
    for folder in dict.fromkeys((web, site)):
        path = trusted(folder, directory=True) / 'version.json'
        if os.path.lexists(path):
            current = trusted(path).stat()
            if (stat.S_IMODE(current.st_mode) == 0o644 and current.st_size == len(text)
                    and path.read_bytes() == text.encode('ascii')):
                continue
        targets.append(path)
    for path in targets:
        atomic(path, text, 0o644)


def account():
    import pwd
    return pwd.getpwnam('nekopass')


def prepare():
    trusted(STATE.parent, directory=True)
    user = account()
    if not STATE.exists():
        STATE.mkdir(mode=0o700)
        os.chown(STATE, user.pw_uid, user.pw_gid)
    if STATE.is_symlink() or not STATE.is_dir() or STATE.stat().st_uid != user.pw_uid:
        raise ValueError('Unexpected panel state directory')
    # When switching from the release installer, never consume or discard its in-flight work.
    if (os.path.lexists(STATE / 'update-request.json') or
            subprocess.run(['systemctl', 'is-active', '--quiet', 'nekopass-update.service']).returncode == 0):
        raise RuntimeError('已有旧版面板更新任务，请等待该任务结束')
    dropin = UNITS / 'nekopass.service.d'
    dropin.mkdir(mode=0o755, exist_ok=True)
    trusted(dropin, directory=True)
    atomic(dropin / 'source-update.conf', '[Service]\nStateDirectory=nekopass\n'
           'Environment=NEKOPASS_PANEL_UPDATE_DIR=/var/lib/nekopass\n', 0o644)
    subprocess.run(['systemctl', 'daemon-reload'], check=True)


def configure(entry, repo):
    entry, repo = trusted(entry), trusted(repo, directory=True)
    if entry.name != 'update-from-source.sh':
        raise ValueError('Expected update-from-source.sh')
    trusted(repo / '.git/config')
    trusted(CONFIG.parent, directory=True)
    prepare()
    if (subprocess.run(['systemctl', 'is-enabled', '--quiet', 'nekopass-update.path']).returncode == 0 or
            subprocess.run(['systemctl', 'is-active', '--quiet', 'nekopass-update.path']).returncode == 0):
        subprocess.run(['systemctl', 'disable', '--now', 'nekopass-update.path'], check=True)
    atomic(UNITS / (NAME + '.service'), '''[Unit]
Description=Deploy the NY123 panel and publish node updates from source
After=network-online.target
[Service]
Type=oneshot
ExecStart=/usr/bin/python3 -I /usr/local/lib/ny123/source-panel-update.py --run
TimeoutStartSec=1h
UMask=0077
NoNewPrivileges=yes
''', 0o644)
    atomic(UNITS / (NAME + '.path'), '''[Unit]
Description=Watch authenticated NY123 source update requests
[Path]
PathExists=/var/lib/nekopass/source-update-request.json
Unit=nekopass-source-update.service
[Install]
WantedBy=multi-user.target
''', 0o644)
    atomic(CONFIG, f'{entry}\n{repo}\n', 0o600)
    subprocess.run(['systemctl', 'daemon-reload'], check=True)
    subprocess.run(['systemctl', 'enable', '--now', NAME + '.path'], check=True)
    # Use a new file + rename. The service owns this directory; never open a marker for writing.
    atomic(STATE / 'source-update-ready', 'hop9527/ny123\n', 0o644)


def read_request():
    if STATE.is_symlink() or not STATE.is_dir():
        raise ValueError('Invalid panel state directory')
    fd = os.open(REQUEST, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, 'rb') as inp:
        st = os.fstat(inp.fileno())
        if not stat.S_ISREG(st.st_mode) or st.st_uid != account().pw_uid or st.st_nlink != 1:
            raise ValueError('Invalid request file')
        data = inp.read(4097)
    if len(data) > 4096:
        raise ValueError('Oversized update request')
    obj = json.loads(data)
    if (not isinstance(obj, dict) or set(obj) != {'generation', 'version'} or
            type(obj['generation']) is not int or not 1 <= obj['generation'] <= 2**63 - 1 or
            not isinstance(obj['version'], str) or not SHA.fullmatch(obj['version'])):
        raise ValueError('Invalid update request')
    return obj


def process():
    # Keep the request in place while running. On reboot systemd retries the pinned revision.
    # Unlink only this instance so a different request can be handled on the next activation.
    original = REQUEST.lstat()
    request = None
    try:
        request = read_request()
        entry, repo = trusted(CONFIG).read_text().splitlines()
        entry, repo = trusted(entry), trusted(repo, directory=True)
        atomic(RESULT, json.dumps(dict(request, state='running')), 0o644)
        subprocess.run(['/bin/bash', str(entry), '--repo-dir', str(repo)],
                       env=dict(os.environ, NY123_PUBLISHED_COMMIT=request['version']), check=True)
        if trusted(RECEIPT).read_text().strip() != request['version']:
            raise RuntimeError('Running source revision does not match the request')
        atomic(RESULT, json.dumps(dict(request, state='completed')), 0o644)
    except Exception:
        if request:
            partial = RECEIPT.is_file() and trusted(RECEIPT).read_text().strip() == request['version']
            message = '面板已更新，请检查节点任务或重试脚本。' if partial else '源码更新失败，请重新检查最新提交。'
            atomic(RESULT, json.dumps(dict(request, state='failed',
                   error=message + '详见 journalctl -u ' + NAME)), 0o644)
        raise
    finally:
        try:
            if os.path.samestat(original, REQUEST.lstat()):
                if stat.S_ISDIR(original.st_mode):
                    # Do not recurse into malformed input; disarm the path trigger.
                    os.rename(REQUEST, STATE / ('.invalid-source-request-' + os.urandom(8).hex()))
                else:
                    REQUEST.unlink()
        except FileNotFoundError:
            pass


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument('--prepare', action='store_true')
    action.add_argument('--install', nargs=2, metavar=('ENTRY', 'REPO'))
    action.add_argument('--run', action='store_true')
    action.add_argument('--verify-assets', nargs=2, metavar=('WEB', 'COMMIT'))
    action.add_argument('--publish-version', nargs=3, metavar=('SITE', 'WEB', 'COMMIT'))
    args = parser.parse_args()
    if args.verify_assets:
        verify_assets(*args.verify_assets)
    elif os.geteuid() != 0:
        parser.error('root required')
    elif args.install:
        configure(*args.install)
    elif args.publish_version:
        publish_version(*args.publish_version)
    elif args.prepare:
        prepare()
    elif os.path.lexists(REQUEST):
        process()
