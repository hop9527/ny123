#!/usr/bin/python3
"""Native service updates. Source agents use their root-configured HTTPS distribution."""
import argparse
import fcntl
import hashlib
import json
import os
import pathlib
import platform
import pwd
import re
import shutil
import ssl
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.parse
import urllib.request

REPOSITORY = 'hajidishu/nekopass'
BASE = 'https://github.com/' + REPOSITORY + '/releases/download'
TAG = re.compile(r'^v([0-9]{1,8})\.([0-9]{1,8})\.([0-9]{1,8})$')
COMMIT = re.compile(r'[0-9a-f]{40}')
SERVICE = re.compile(r'^nekopass(?:-agent(?:-[a-z0-9]{1,16})?|-panel-[a-z0-9]{1,16})?$')


class HTTPSRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        if urllib.parse.urlsplit(newurl).scheme != 'https':
            raise ValueError('Download redirect must use HTTPS')
        return super().redirect_request(req, fp, code, msg, headers, newurl)


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise ValueError('The configured site must serve the file directly')


def source_opener(cafile, redirect):
    if cafile is None:
        return urllib.request.build_opener(redirect)
    context = ssl.create_default_context(cafile=cafile)
    return urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect(),
                                       urllib.request.HTTPSHandler(context=context))


def download(url, target, limit=120 * 1024 * 1024, cafile=None):
    assert url.startswith('https://')
    if shutil.which('curl'):
        # Match the installer download path: retry transient GitHub/CDN stalls,
        # bound each attempt, and keep redirects restricted to HTTPS.
        args = ['curl', '--disable', '--fail', '--silent', '--show-error', '--location',
             '--proto', '=https', '--proto-redir', '=https', '--http1.1',
             '--connect-timeout', '15', '--max-time', '120', '--retry', '2',
             '--retry-all-errors', '--max-filesize', str(limit),
             '--output', str(target), '--url', url]
        if cafile is not None:
            # Override curl's default CApath as well as its CAfile.
            with tempfile.TemporaryDirectory() as empty_capath:
                run(args + ['--noproxy', '*', '--cacert', str(cafile), '--capath', empty_capath,
                            '--max-redirs', '0'], stderr=subprocess.DEVNULL)
        else:
            run(args, stderr=subprocess.DEVNULL)
        if not target.is_file() or target.stat().st_size > limit:
            raise ValueError('Download exceeds size limit')
        return
    opener = source_opener(cafile, HTTPSRedirect())
    req = urllib.request.Request(url, headers={'User-Agent': 'Nekopass-Updater'})
    started = time.monotonic()
    with opener.open(req, timeout=30) as response, target.open('wb') as output:
        total = 0
        while True:
            chunk = response.read(65536)
            if not chunk:
                break
            total += len(chunk)
            if total > limit or time.monotonic() - started > 300:
                raise ValueError('Download exceeds size or time limit')
            output.write(chunk)


def latest():
    req = urllib.request.Request('https://api.github.com/repos/' + REPOSITORY + '/releases/latest', headers={'Accept': 'application/vnd.github+json', 'User-Agent': 'Nekopass-Updater'})
    with urllib.request.urlopen(req, timeout=15) as response:
        data = response.read(1024 * 1024 + 1)
    if len(data) > 1024 * 1024:
        raise ValueError('Invalid release response')
    release = json.loads(data)
    version = release.get('tag_name', '')
    if not TAG.fullmatch(version) or release.get('draft') or release.get('prerelease'):
        raise ValueError('No stable release available')
    required = {'nekopass-agent-linux-amd64', 'nekopass-agent-linux-arm64', 'nekopass-panel-linux-amd64.tar.gz', 'nekopass-panel-linux-arm64.tar.gz', 'install-agent.sh', 'install-panel.sh'}
    found = {asset['name'] for asset in release.get('assets', []) if asset.get('browser_download_url') == BASE + '/' + version + '/' + asset.get('name', '')}
    if not required.issubset(found):
        raise ValueError('Release files are incomplete')
    return version


def run(args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def agent_layout(service):
    """Return (base, binary) for an installed agent.

    The fastn3 layout is preferred; the original nekopass-agent layout stays
    supported so nodes that have not been relocated keep updating.
    """
    suffix = '' if service == 'nekopass-agent' else '-' + service[len('nekopass-agent-'):]
    layouts = [(pathlib.Path('/opt') / ('fastn3' + suffix), 'fastn3')]
    # The original installer kept the default service in /opt/nekopass and a
    # named instance in /opt/<service>. Only that service's own directory is
    # accepted, so a missing instance never borrows another installation.
    legacy = ['/opt/nekopass'] if service == 'nekopass-agent' else ['/opt/' + service]
    for path in legacy:
        layouts.append((pathlib.Path(path), 'nekopass-agent'))
    for base, name in layouts:
        binary = base / 'bin' / name
        if base.resolve() != base:
            continue
        if binary.is_file() and not binary.is_symlink() and binary.resolve() == binary:
            return base, binary
    raise ValueError('Invalid agent executable')


def current(binary, agent, account=None):
    args = [str(binary), '-version']
    if account:
        args = ['runuser', '-u', account, '--', *args]
    output = subprocess.check_output(args, text=True, timeout=15).strip().split()
    if len(output) != 3 or output[0] != ('nekopass-agent' if agent else 'nekopass'):
        raise ValueError('Invalid service binary')
    return output[1]


def read_request(path, pattern=TAG):
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, 'rb') as file:
        import stat
        if not stat.S_ISREG(os.fstat(file.fileno()).st_mode):
            raise ValueError('Update request must be a regular file')
        data = file.read(4097)
    if len(data) > 4096:
        raise ValueError('Update request too large')
    request = json.loads(data)
    if (not isinstance(request, dict) or set(request) != {'generation', 'version'} or type(request['generation']) is not int
            or not 1 <= request['generation'] <= 2**63-1 or not isinstance(request['version'], str)
            or not pattern.fullmatch(request['version'])):
        raise ValueError('Invalid update request')
    return request


def write_result(directory, service, request, state, error=''):
    account = service if service.startswith('nekopass-agent') else subprocess.check_output(['systemctl', 'show', service, '-p', 'User', '--value'], text=True).strip()
    owner = pwd.getpwnam(account)
    fd, name = tempfile.mkstemp(prefix='.update-result-', dir=directory)
    try:
        with os.fdopen(fd, 'w') as file:
            json.dump({**request, 'state': state, 'error': error[:500]}, file)
            file.flush()
            os.fchown(file.fileno(), owner.pw_uid, owner.pw_gid)
            os.fchmod(file.fileno(), 0o600)
            os.fsync(file.fileno())
        os.replace(name, directory / 'update-result.json')
    finally:
        pathlib.Path(name).unlink(missing_ok=True)


def extract_panel(package, stage):
    with tarfile.open(package, 'r:gz') as archive:
        total = 0
        for member in archive.getmembers():
            path = pathlib.PurePosixPath(member.name)
            if path.is_absolute() or '..' in path.parts or not member.isfile() or not (member.name in {'LICENSE', 'bin/nekopass', 'bin/nekopassctl', 'bin/nekopass-update'} or member.name.startswith('web/')):
                raise ValueError('Unexpected panel archive member')
            total += member.size
            if total > 200 * 1024 * 1024:
                raise ValueError('Panel archive too large')
            target = stage.joinpath(*path.parts)
            target.parent.mkdir(parents=True, exist_ok=True)
            # The root update unit uses UMask=0077, but migration runs as the
            # panel user and needs to traverse the staged executable directory.
            for directory in [target.parent, *target.parent.parents]:
                if directory == stage.parent:
                    break
                directory.chmod(0o755)
            with archive.extractfile(member) as source, target.open('wb') as dest:
                shutil.copyfileobj(source, dest)
            target.chmod(0o755 if path.parts[0] == 'bin' else 0o644)


def setup_panel_update(service):
    if service.startswith('nekopass-agent'):
        raise ValueError('Panel service required')
    base = pathlib.Path('/opt/nekopass' if service == 'nekopass' else '/opt/' + service)
    directory = pathlib.Path('/var/lib') / service
    if base.resolve() != base or directory.resolve() != directory:
        raise ValueError('Invalid installation directory')
    run(['systemctl', 'daemon-reload'])
    account = subprocess.check_output(['systemctl', 'show', service, '-p', 'User', '--value'], text=True).strip()
    if not re.fullmatch(r'[a-z_][a-z0-9_-]{0,31}', account):
        raise ValueError('Invalid service user')
    owner = pwd.getpwnam(account)
    directory.mkdir(mode=0o700, exist_ok=True)
    os.chown(directory, owner.pw_uid, owner.pw_gid)
    dropin = pathlib.Path('/etc/systemd/system') / (service + '.service.d')
    dropin.mkdir(mode=0o755, exist_ok=True)
    (dropin / 'update.conf').write_text('[Service]\nStateDirectory=' + service + '\nEnvironment=NEKOPASS_PANEL_UPDATE_DIR=' + str(directory) + '\n')
    updater_unit = pathlib.Path('/etc/systemd/system') / (service + '-update.service')
    updater_unit.write_text(f'''[Unit]
Description=Nekopass panel release updater
After=network-online.target
[Service]
Type=oneshot
ExecStart=/usr/local/bin/nekopassctl {'panel' if service == 'nekopass' else service} update
TimeoutStartSec=600
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true
ProtectSystem=strict
ReadWritePaths={base} {directory} /run/lock /etc/systemd/system /usr/local/bin/nekopassctl
''')
    path_unit = pathlib.Path('/etc/systemd/system') / (service + '-update.path')
    path_unit.write_text(f'''[Unit]
Description=Watch Nekopass panel update requests
[Path]
PathExists={directory}/update-request.json
Unit={service}-update.service
[Install]
WantedBy=multi-user.target
''')
    run(['systemctl', 'daemon-reload'])
    run(['systemctl', 'enable', '--now', service + '-update.path'])
    marker = directory / 'panel-update-ready'
    marker.write_text('systemd\n')
    marker.chmod(0o644)


def source_base(value):
    if not isinstance(value, str):
        raise ValueError('HTTPS source URL must be a string')
    url = urllib.parse.urlsplit(value)
    if (url.scheme != 'https' or not url.hostname or url.username is not None or url.password is not None or url.query or url.fragment
            or any(c.isspace() or ord(c) < 32 for c in value) or '\\' in value):
        raise ValueError('A trusted HTTPS source distribution is required')
    return value.rstrip('/')


def config_dir(service):
    return pathlib.Path('/etc/nekopass' if service == 'nekopass-agent' else '/etc/' + service)


def point_terminal_unit(service, binary):
    """Point the web terminal helper at the installed binary.

    The helper is a second unit that starts the same executable as the agent.
    An upgrade or a relocation that leaves it on the old path makes every
    opened terminal exit at once with systemd status=203/EXEC (or keeps an old
    binary alive under the former name). Best effort: the agent runs without it.
    """
    unit = pathlib.Path('/etc/systemd/system') / (service + '-terminal@.service')
    if not unit.is_file() or unit.is_symlink():
        return False
    line = 'ExecStart=' + str(binary) + ' -terminal-helper -service ' + service + ' -terminal-key ' + str(config_dir(service) / 'terminal.pub')
    text = unit.read_text()
    if line in text.splitlines():
        return False
    updated = re.sub(r'(?m)^ExecStart=.*$', lambda _match: line, text)
    if updated == text:
        return False
    temporary = unit.with_name(unit.name + '.next')
    temporary.write_text(updated)
    temporary.chmod(0o644)
    os.replace(temporary, unit)
    run(['systemctl', 'daemon-reload'], stdout=subprocess.DEVNULL)
    return True


def repair_terminal(service, binary):
    try:
        point_terminal_unit(service, binary)
    except Exception as error:
        print('Warning: could not update the web terminal helper unit:', type(error).__name__, file=sys.stderr, flush=True)


def check_config(path, size_limit):
    for directory in path.parents:
        entry = directory.lstat()
        if not stat.S_ISDIR(entry.st_mode) or entry.st_uid != 0 or entry.st_mode & 0o022:
            raise ValueError('Source configuration directory must be controlled by root')
    entry = path.lstat()
    if not stat.S_ISREG(entry.st_mode) or entry.st_uid != 0 or entry.st_mode & 0o022 or entry.st_size > size_limit:
        raise ValueError('Source configuration file must be controlled by root')


def configured_source(service):
    path = config_dir(service) / 'ny123-agent-source'
    check_config(path, 4096)
    return source_base(path.read_text().strip())


def source_transport(service, source):
    source = source_base(source)
    directory = config_dir(service)
    path = directory / 'ny123-agent-mirror.json'
    if not os.path.lexists(path):
        return source, None
    check_config(path, 4096)
    config = json.loads(path.read_bytes())
    if not isinstance(config, dict) or set(config) != {'origin', 'mirror'}:
        raise ValueError('Mirror configuration requires origin and mirror')
    origin, mirror = [urllib.parse.urlsplit(source_base(config[key])) for key in ('origin', 'mirror')]
    if origin.path or mirror.path or origin.port == 0 or mirror.port == 0:
        raise ValueError('Mirror configuration URLs must be HTTPS origins')
    logical = urllib.parse.urlsplit(source)
    if (origin.hostname, origin.port or 443) != (logical.hostname, logical.port or 443):
        return source, None
    cafile = directory / 'ny123-agent-mirror.crt'
    check_config(cafile, 65536)
    return urllib.parse.urlunsplit(mirror._replace(path=logical.path)), cafile


def latest_commit(version_url, cafile=None):
    req = urllib.request.Request(version_url, headers={'User-Agent': 'NY123-Agent-Updater',
                                                        'Accept': 'application/json', 'Cache-Control': 'no-cache'})
    with source_opener(cafile, NoRedirect()).open(req, timeout=15) as response:
        data = response.read(4097)
    if len(data) > 4096:
        raise ValueError('Version file exceeds size limit')
    metadata = json.loads(data)
    commit = metadata.get('version') if isinstance(metadata, dict) else None
    if not isinstance(commit, str) or not COMMIT.fullmatch(commit):
        raise ValueError('The site version file must contain a full commit')
    return commit


def prepare_agent(base, version, arch, destination, check_dir, account, cafile=None):
    if not COMMIT.fullmatch(version) or arch not in ('amd64', 'arm64'):
        raise ValueError('Invalid node source version or architecture')
    url = source_base(base) + '/' + version + '/'
    checksum_file = check_dir / 'SHA256SUMS'
    download(url + 'SHA256SUMS', checksum_file, 4096, cafile=cafile)
    filename = 'nekopass-agent-linux-' + arch
    matches = re.findall(r'^([0-9a-f]{64})  ' + re.escape(filename) + '$', checksum_file.read_text(), re.M)
    if len(matches) != 1:
        raise ValueError('Missing or ambiguous binary checksum')
    candidate = check_dir / filename
    download(url + filename, candidate, cafile=cafile)
    digest = hashlib.sha256()
    with candidate.open('rb') as file:
        header = file.read(20)
        if (len(header) != 20 or header[:6] != b'\x7fELF\x02\x01'
                or int.from_bytes(header[18:20], 'little') != {'amd64': 62, 'arm64': 183}[arch]):
            raise ValueError('Invalid Linux binary architecture')
        digest.update(header)
        for chunk in iter(lambda: file.read(1024 * 1024), b''):
            digest.update(chunk)
    if digest.hexdigest() != matches[0]:
        raise ValueError('Binary checksum mismatch')
    candidate.chmod(0o755)
    if current(candidate, True, account) != version:
        raise ValueError('Agent does not report the requested commit')
    # The installer may place its private workspace on a different filesystem.
    shutil.copy2(candidate, destination)


def update_source_agent(service, version, source, requested, cafile=None):
    base, binary = agent_layout(service)
    # The root terminal helper must start this binary too, even when the agent
    # itself is already current: a stale ExecStart breaks every terminal.
    repair_terminal(service, binary)
    arch = {'x86_64': 'amd64', 'aarch64': 'arm64'}.get(platform.machine())
    backup = binary.with_name(binary.name + '.previous')
    active = subprocess.run(['systemctl', 'is-active', '--quiet', service]).returncode == 0
    installed = current(binary, True, service)
    with tempfile.TemporaryDirectory(prefix='.source-agent-', dir=base) as tmp:
        stage = pathlib.Path(tmp)
        stage.chmod(0o711)
        if installed != version:
            replacement = stage / 'next'
            prepare_agent(source, version, arch, replacement, stage, service, cafile)
            shutil.copy2(binary, stage / 'previous')
            os.replace(stage / 'previous', backup)
            # The serving process keeps the old inode until systemd restarts it.
            os.replace(replacement, binary)
        elif active:
            pid = subprocess.check_output(['systemctl', 'show', service, '-p', 'MainPID', '--value'], text=True).strip()
            if pid.isdigit() and binary.samefile('/proc/' + pid + '/exe'):
                return
        if not (active or requested):
            return
        try:
            run(['systemctl', 'restart', service])
            time.sleep(3)
            run(['systemctl', 'is-active', '--quiet', service])
            pid = subprocess.check_output(['systemctl', 'show', service, '-p', 'MainPID', '--value'], text=True).strip()
            if not pid.isdigit() or not binary.samefile('/proc/' + pid + '/exe'):
                raise ValueError('Agent service did not start the installed binary')
        except Exception:
            if backup.is_file() and not backup.is_symlink():
                shutil.copy2(backup, stage / 'restore')
                os.replace(stage / 'restore', binary)
                run(['systemctl', 'restart', service])
            raise


def update(service, version):
    agent = service.startswith('nekopass-agent')
    if agent:
        base, binary = agent_layout(service)
        # Same binary, second unit: keep the web terminal helper on it even
        # when this run finds nothing else to update.
        repair_terminal(service, binary)
    else:
        base = pathlib.Path('/opt/nekopass' if service == 'nekopass' else '/opt/' + service)
        binary = base / 'bin' / 'nekopass'
        if base.resolve() != base or binary.is_symlink() or not binary.is_file():
            raise ValueError('Installation directory is invalid')
    pending = binary.with_name(binary.name + ".update-pending")
    candidate = binary.with_name(binary.name + ".next")
    resume_active = False
    if not agent and pending.exists():
        recovery = json.loads(pending.read_text())
        required = recovery['version']
        resume_active = recovery['was_active'] is True
        if not TAG.fullmatch(required) or tuple(map(int, TAG.fullmatch(version).groups())) < tuple(map(int, TAG.fullmatch(required).groups())):
            raise ValueError("Incomplete panel migration requires the same or a newer release")
    old = current(binary, agent)
    if not pending.exists() and TAG.fullmatch(old) and tuple(map(int, TAG.fullmatch(old).groups())) >= tuple(map(int, TAG.fullmatch(version).groups())):
        print('Already up to date:', old, flush=True)
        return
    arch = {'x86_64': 'amd64', 'aarch64': 'arm64'}.get(platform.machine())
    if not arch:
        raise ValueError('Only Linux amd64/arm64 is supported')
    active = subprocess.run(['systemctl', 'is-active', '--quiet', service]).returncode == 0 or resume_active
    # Staging stays on the binary filesystem, allowing atomic rename.
    with tempfile.TemporaryDirectory(prefix='.update-', dir=base) as temp:
        stage = pathlib.Path(temp)
        stage.chmod(0o755)
        if agent:
            replacement = stage / 'agent'
            download(BASE + '/' + version + '/nekopass-agent-linux-' + arch, replacement)
        else:
            package = stage / 'panel.tar.gz'
            download(BASE + '/' + version + '/nekopass-panel-linux-' + arch + '.tar.gz', package)
            extract_panel(package, stage)
            replacement = stage / 'bin/nekopass'
        with replacement.open('rb') as file:
            if file.read(4) != b'\x7fELF':
                raise ValueError('Downloaded file is not a Linux executable')
        replacement.chmod(0o755)
        if current(replacement, agent) != version:
            raise ValueError('Downloaded binary version does not match release')
        backup = binary.with_name(binary.name + '.previous')
        if not pending.exists():
            shutil.copy2(binary, backup)
        print('Updating', service, old, '->', version, flush=True)
        if active:
            run(['systemctl', 'stop', service])
        installed = False
        migration_attempted = False
        migration_succeeded = False
        try:
            if not agent:
                config = '/etc/nekopass/control.env' if service == 'nekopass' else '/etc/' + service + '/control.env'
                user = subprocess.check_output(['systemctl', 'show', service, '-p', 'User', '--value'], text=True).strip()
                if not re.fullmatch(r'[a-z_][a-z0-9_-]{0,31}', user):
                    raise ValueError('Invalid service user')
                # Keep the compatible binary and a recovery marker outside temporary
                # staging. A failed migration may also commit some schema steps.
                os.replace(replacement, candidate)
                staged_marker = stage / 'update-pending'
                staged_marker.write_text(json.dumps({'version': version, 'was_active': active}))
                os.replace(staged_marker, pending)
                replacement = candidate
                # Install first: even a power loss immediately after migration
                # must not leave the old executable enabled on the next boot.
                os.replace(replacement, binary)
                installed = True
                migration_attempted = True
                # systemd reads EnvironmentFile directly; no sourcing or credential output.
                run(['systemd-run', '--quiet', '--wait', '--pipe', '--collect', '-p', 'User=' + user, '-p', 'EnvironmentFile=' + config, '--', str(binary), '-mode', 'migrate'])
                migration_succeeded = True
            else:
                os.replace(replacement, binary)
                installed = True
            if not agent:
                # Never perform fallible asset/helper copies before installing
                # the executable compatible with the migrated database.
                shutil.copytree(stage / 'web', base / 'web', dirs_exist_ok=True)
                for name in ['nekopassctl', 'nekopass-update']:
                    source = stage / 'bin' / name
                    if source.is_file():
                        target = pathlib.Path('/usr/local/bin/nekopassctl') if name == 'nekopassctl' else base / 'bin' / name
                        shutil.copy2(source, target)
                        target.chmod(0o755)
                run([str(base / 'bin/nekopass-update'), '--service', service, '--setup-panel'])
            if active:
                run(['systemctl', 'start', service])
                time.sleep(3)
                run(['systemctl', 'is-active', '--quiet', service])
        except Exception:
            if agent:
                run(['systemctl', 'stop', service], stdout=subprocess.DEVNULL)
                shutil.copy2(backup, binary)
                if active:
                    run(['systemctl', 'start', service])
            elif active and (installed and migration_succeeded or not migration_attempted and not pending.exists()):
                run(['systemctl', 'start', service])
            raise
        if not agent:
            pending.unlink(missing_ok=True)
        print('Update complete:', version, flush=True)


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--service', required=True)
    p.add_argument('--version', default='latest')
    p.add_argument('--check', action='store_true')
    p.add_argument('--request', action='store_true')
    p.add_argument('--setup-panel', action='store_true', help=argparse.SUPPRESS)
    p.add_argument('--prepare-agent', type=pathlib.Path, help=argparse.SUPPRESS)
    p.add_argument('--base-url', help=argparse.SUPPRESS)
    args = p.parse_args()
    if not SERVICE.fullmatch(args.service) or os.geteuid() != 0:
        p.error('Run as root with a valid Nekopass service')
    if args.prepare_agent:
        if not args.service.startswith('nekopass-agent') or not args.base_url or not COMMIT.fullmatch(args.version):
            p.error('Preparing a source agent requires a pinned source commit and HTTPS distribution')
        arch = {'x86_64': 'amd64', 'aarch64': 'arm64'}.get(platform.machine())
        with tempfile.TemporaryDirectory(prefix='ny123-agent-check-', dir='/var/tmp') as tmp:
            stage = pathlib.Path(tmp)
            stage.chmod(0o711)
            source, cafile = source_transport(args.service, args.base_url)
            prepare_agent(source, args.version, arch, args.prepare_agent, stage, 'nobody', cafile)
        return 0
    # The dedicated binary name ensures missing/tampered source configuration
    # never sends a source-managed agent to the legacy release downloader.
    source = None
    cafile = None
    version_url = None
    if pathlib.Path(__file__).name == 'ny123-agent-update':
        if not args.service.startswith('nekopass-agent'):
            p.error('Source node updater requires an agent service')
        logical = configured_source(args.service)
        version_url = urllib.parse.urljoin(logical, '/version.json')
        source, cafile = source_transport(args.service, logical)
    if args.setup_panel:
        setup_panel_update(args.service)
        return 0
    # Ordinary CLI updates also prepare/repair the bundled panel integration,
    # including when the installed binary already is the latest version.
    if not args.service.startswith('nekopass-agent') and not args.check and not args.request:
        setup_panel_update(args.service)
    lock = pathlib.Path('/run/lock') / (args.service + '-update.lock')
    lock_fd = os.open(lock, os.O_CREAT | os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW, 0o600)
    with os.fdopen(lock_fd, 'rb') as locked:
        lock_stat = os.fstat(locked.fileno())
        if not stat.S_ISREG(lock_stat.st_mode) or lock_stat.st_uid != 0 or lock_stat.st_nlink != 1:
            raise ValueError('Invalid update lock')
        fcntl.flock(locked, fcntl.LOCK_EX)
        directory = pathlib.Path('/var/lib') / args.service
        request = None
        claimed = None
        try:
            if args.request:
                if directory.resolve() != directory:
                    raise ValueError('Invalid update state directory')
                name = directory / 'update-request.json'
                if source:
                    # A newer generation can arrive while a release is being installed.
                    # Leave its request at the watched path; an interrupted claim is retried.
                    claimed = directory / 'update-request.active'
                    if not os.path.lexists(claimed):
                        try:
                            name.rename(claimed)
                        except FileNotFoundError:
                            return
                    request = read_request(claimed, COMMIT)
                else:
                    if not name.exists():
                        return
                    request = read_request(name)
                    name.unlink()
                write_result(directory, args.service, request, 'running')
                version = request['version']
            else:
                version = args.version
                if version == 'latest':
                    version = latest_commit(urllib.parse.urljoin(source, '/version.json'), cafile) if source else latest()
            if not (COMMIT if source else TAG).fullmatch(version):
                raise ValueError('Invalid release version')
            if args.check:
                agent = args.service.startswith('nekopass-agent')
                if agent:
                    binary = agent_layout(args.service)[1]
                else:
                    base = '/opt/nekopass' if args.service == 'nekopass' else '/opt/' + args.service
                    binary = pathlib.Path(base) / 'bin' / 'nekopass'
                installed = current(binary, agent, args.service if source else None)
                url = version_url if source else 'https://github.com/' + REPOSITORY + '/releases/tag/' + version
                print('Current:', installed, '\nLatest:', version, '\nSource:', url)
                return
            if source:
                update_source_agent(args.service, version, source, args.request, cafile)
            else:
                update(args.service, version)
            if request:
                write_result(directory, args.service, request, 'completed')
        except Exception as error:
            # Never echo response bodies, EnvironmentFile or credentials.
            print('Update failed:', type(error).__name__, '; inspect the service log and network connection.', file=sys.stderr)
            if request:
                write_result(directory, args.service, request, 'failed', '更新失败，请查看更新服务日志和网络连接')
            return 1
        finally:
            if claimed:
                claimed.unlink(missing_ok=True)
    return 0


if __name__ == '__main__':
    sys.exit(main())
