#!/usr/bin/env bash
# Pull and deploy the NY123 panel from source on the original systemd installation.
set -Eeuo pipefail
umask 077
die() { printf '错误：%s\n' "$*" >&2; exit 1; }
help_text() {
  cat <<'HELP'
用法：sudo bash update-from-source.sh [--check | --build-only] [--repo-dir DIR] [--rebuild] [--verbose]
默认检出为脚本同级的 ny123/，跟踪 hop9527/ny123 的 main 分支。
--check       读取站点的 /version.json，对比已安装版本和已发布版本。
--build-only  构建并校验二进制及前端，保存在 /var/lib/ny123-source/builds/，不切换服务。
--rebuild     丢弃该提交已有的构建缓存，强制重新编译。
--verbose     逐步打印执行的每条命令，用于排查卡住或静默退出的情况。
默认操作会快进检出并更新 nekopass 服务。数据库备份保存在 /var/backups/ny123-source/。
每一步都会打印阶段提示，包括“已有构建复用”“线上已是最新”这类无需动作的情况。
HELP
}
dir=$(cd -P -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
entry=$dir/$(basename -- "${BASH_SOURCE[0]}")
entry_sha=$(sha256sum -- "$entry" | cut -d' ' -f1)
original_args=("$@")
repo=$dir/ny123
if [[ ! -d "$repo/.git" && -d "$dir/.git" ]]; then repo=$dir; fi
mode=deploy
rebuild=0
verbose=0
while (($#)); do
  case "$1" in
    --check|--build-only) [[ $mode == deploy ]] || die '只能选择一种模式'; mode=${1#--}; shift ;;
    --repo-dir) [[ $# -ge 2 && -n $2 ]] || die '--repo-dir 缺少目录'; repo=$2; shift 2 ;;
    --rebuild) rebuild=1; shift ;;
    --verbose|-v) verbose=1; shift ;;
    -h|--help) help_text; exit 0 ;;
    *) die '未知参数，使用 --help 查看用法' ;;
  esac
done
(( EUID == 0 )) || die '请使用 sudo 或 root 运行'
site_update_info() {
  runuser -u nekopass -- /opt/nekopass/bin/nekopass -mode check-update
}
if [[ $mode == check ]]; then
  site_update_info | python3 -c '
import json, sys
info = json.load(sys.stdin)
print("当前版本", info["current_version"])
print("网站已发布版本", info["latest"]["version"])
print("有可用更新" if info["update_available"] else "已是最新版本")'
  exit 0
fi
[[ -d "$repo/.git" ]] || die '没有找到 ny123 Git 检出，请使用 --repo-dir 指定'
repo=$(cd -P -- "$repo" && pwd)
state=/var/lib/ny123-source
# Git can run checkout filters and credential helpers configured by the checkout owner.
# Run it as that owner, and reject directories replaceable by a less trusted account.
owner=$(stat -c %u "$repo/.git")
python3 - "$repo" "$owner" <<'PY'
import pathlib, sys
p = pathlib.Path(sys.argv[1]) / '.git' / 'config'
allowed = {0, int(sys.argv[2])}
for f in (p, *p.parents):
    s = f.lstat()
    if f.is_symlink() or s.st_uid not in allowed or s.st_mode & 0o022:
        sys.exit('Git 路径可被其他账户改写：' + str(f))
PY
git_user=()
if [[ "$owner" != 0 ]]; then git_user=(runuser -u "$(id -nu "$owner")" --); fi
git_cmd() { "${git_user[@]}" env GIT_TERMINAL_PROMPT=0 git -C "$repo" -c core.hooksPath=/dev/null "$@"; }
# The upstream Python updater flocks the same inode. Pass an O_NOFOLLOW descriptor
# into bash so neither the shell nor a privileged open follows a shared-directory link.
if [[ ${NY123_SOURCE_LOCK_FD:-} != 8 ]]; then
  exec python3 - "${BASH_SOURCE[0]}" "${original_args[@]}" <<'PY'
import os, stat, sys
path = '/run/lock/nekopass-update.lock'
fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_CREAT | os.O_NONBLOCK, 0o600)
s = os.fstat(fd)
if not stat.S_ISREG(s.st_mode) or s.st_uid != 0 or s.st_nlink != 1:
    sys.exit('更新锁必须是 root 所有的普通文件')
os.dup2(fd, 8)
os.set_inheritable(8, True)
os.environ['NY123_SOURCE_LOCK_FD'] = '8'
os.execv('/bin/bash', ['/bin/bash', *sys.argv[1:]])
PY
fi
python3 - <<'PY'
import os, stat, sys
s = os.fstat(8)
entry = os.lstat('/run/lock/nekopass-update.lock')
if (not stat.S_ISREG(entry.st_mode) or s.st_uid != 0 or s.st_nlink != 1
        or (s.st_dev, s.st_ino) != (entry.st_dev, entry.st_ino)):
    sys.exit('更新锁文件与已打开的描述符不匹配')
PY
flock -n 8 || die '另一次面板更新正在运行'
if ((verbose)); then
  # Trace every command so a silent stop is still explainable afterwards.
  PS4='+ [${SECONDS}s] '
  set -x
  printf '调试模式已开启，逐行打印命令\n'
fi
origin=$(git_cmd remote get-url origin)
case "$origin" in
  https://github.com/hop9527/ny123|https://github.com/hop9527/ny123.git|git@github.com:hop9527/ny123.git|ssh://git@github.com/hop9527/ny123.git) ;;
  *) die 'origin 不是 hop9527/ny123 的标准 HTTPS 或 SSH 地址' ;;
esac
[[ $(git_cmd symbolic-ref --short HEAD) == main ]] || die '当前分支不是 main'
[[ -z $(git_cmd status --porcelain --untracked-files=no) ]] || die '检出中有未提交的跟踪文件修改，请先处理'
git_cmd fetch --quiet --no-tags --no-recurse-submodules origin refs/heads/main:refs/remotes/origin/main
commit=$(git_cmd rev-parse --verify 'refs/remotes/origin/main^{commit}')
[[ $commit =~ ^[0-9a-f]{40}$ ]] || die '无法确定远端提交'
if [[ -n ${NY123_PUBLISHED_COMMIT:-} ]]; then
  # A published revision can still be the latest release after new work lands on main.
  published=$(site_update_info | python3 -c 'import json,sys; print(json.load(sys.stdin)["latest"]["version"])')
  [[ $published =~ ^[0-9a-f]{40}$ && $published == "$NY123_PUBLISHED_COMMIT" ]] || die '网站发布的版本已变化，请重新检查更新'
  git_cmd merge-base --is-ancestor "$published" "$commit" || die '网站发布的提交不在仓库 main 历史中'
  commit=$published
fi
[[ -z ${NY123_EXPECT_COMMIT:-} || $NY123_EXPECT_COMMIT == "$commit" ]] || die 'main 已变化，请在面板重新检查最新提交'
git_cmd merge-base --is-ancestor HEAD "$commit" || die '本地有额外提交或远端历史已改写，无法快进'
printf '本地提交 %s\n远端提交 %s\n' "$(git_cmd rev-parse HEAD)" "$commit"
deployed=''
if [[ -f $state/deployed.commit ]]; then read -r deployed < "$state/deployed.commit"; fi
printf '已部署提交 %s\n' "${deployed:-尚无源码更新记录}"
install -d -m 0700 "$state" "$state/builds"
if [[ $mode == deploy ]]; then
  # systemd will execute this entry as root. Never import deployment tools from a user-owned checkout.
  [[ $owner == 0 && ! -L $entry && -f $entry && -O $entry ]] || die '网页部署入口和源码检出必须由 root 管理'
  python3 - "$entry" "$repo" <<'PY'
import pathlib, sys
for arg in sys.argv[1:]:
    p = pathlib.Path(arg)
    if any(q.is_symlink() or q.lstat().st_uid != 0 or q.stat().st_mode & 0o022 for q in (p, *p.parents)):
        sys.exit('部署入口和检出的目录不能由其他账号写入')
PY
  git_cmd merge --ff-only --quiet "$commit"
  published_sha=$(git_cmd show "$commit:update-from-source.sh" | sha256sum | cut -d' ' -f1)
  if [[ $entry_sha != "$published_sha" ]]; then
    # Refresh the stable Baota/fresh-install entry along with the repository on upgrades.
    replacement=$(mktemp "$dir/.ny123-update.XXXXXXXX")
    trap 'rm -f -- "$replacement"' EXIT
    git_cmd show "$commit:update-from-source.sh" > "$replacement"
    bash -n "$replacement"
    chmod 0700 "$replacement"
    mv -T -- "$replacement" "$entry"
    trap - EXIT
    printf '更新脚本已随仓库刷新，用新脚本重新执行\n'
    exec /bin/bash "$entry" "${original_args[@]}"
  fi
fi
release=$state/builds/$commit
if ((rebuild)) && [[ $commit =~ ^[0-9a-f]{40}$ && -d $release ]]; then
  printf '按 --rebuild 要求丢弃 %s 的旧构建\n' "$commit"
  rm -rf -- "${state:?}/builds/${commit:?}"
fi
if [[ -f "$release/SHA256SUMS" ]]; then
  printf '复用已构建的产物 %s\n' "$release"
else
  printf '开始构建 %s\n' "$commit"
  if ! id ny123-build >/dev/null 2>&1; then
    useradd --system --user-group --home-dir /var/cache/ny123-build --no-create-home --shell /usr/sbin/nologin ny123-build
  fi
  [[ $(id -u ny123-build) != 0 ]] || die '构建用户配置无效'
  cache=/var/cache/ny123-build
  install -d -m 0700 -o ny123-build -g "$(id -gn ny123-build)" "$cache"
  work=$(mktemp -d /var/tmp/ny123-build.XXXXXXXX)
  staged=$(mktemp -d "$state/builds/.new.XXXXXXXX")
  cleanup() { rm -rf -- "$work" "$staged"; }
  trap cleanup EXIT
  chmod 0711 "$work"
  install -d -m 0750 -o ny123-build -g "$(id -gn ny123-build)" "$work/src" "$work/out" "$work/tmp"
  # Not every commit carries every optional directory (tests/ and third_party/
  # come and go), and one missing pathspec fails the whole `git archive`, which
  # then feeds tar an empty stream. Keep only the paths this commit has.
  archive_paths=(go.mod go.sum api cmd internal third_party web scripts deploy docs tests LICENSE README.md)
  present=()
  for path in "${archive_paths[@]}"; do
    if git_cmd cat-file -e "$commit:$path" 2>/dev/null; then present+=("$path"); fi
  done
  for required in go.mod api cmd internal web scripts; do
    [[ " ${present[*]} " == *" $required "* ]] || die "提交 $commit 缺少必需路径 $required"
  done
  git_cmd archive "$commit" -- "${present[@]}" |
    runuser -u ny123-build -- tar -x -C "$work/src" --no-same-owner --no-same-permissions
  for required in go.mod web/index.html cmd/nekopass; do
    [[ -e "$work/src/$required" ]] || die "源码解包不完整：缺少 $required"
  done
  helper=$work/src/scripts/build-source-panel.sh
  if [[ ! -f $helper ]]; then
    helper=/usr/local/lib/ny123/build-source-panel.sh
    [[ -f $helper ]] || helper=$dir/scripts/build-source-panel.sh
  fi
  [[ -f $helper ]] || die '缺少 scripts/build-source-panel.sh 构建工具'
  systemd-run --quiet --wait --pipe --collect -p User=ny123-build \
    -p NoNewPrivileges=yes -p PrivateTmp=no -p ProtectHome=yes -p ProtectSystem=strict \
    -p "ReadWritePaths=$work $cache" -p KillMode=control-group \
    --setenv="HOME=$cache" --setenv="XDG_CACHE_HOME=$cache/.cache" --setenv="TMPDIR=$work/tmp" \
    --setenv="NY123_COMMIT=$commit" -- /bin/bash "$helper" "$work/src" "$work/out"
  # Execute the ELF's version mode with the same unprivileged identity as the build.
  built_version=$(systemd-run --quiet --wait --pipe --collect -p User=ny123-build -p NoNewPrivileges=yes \
    -p ProtectSystem=strict -p ProtectHome=yes -- "$work/out/bin/nekopass" -version)
  [[ $built_version == "nekopass $commit linux/"* ]] || die '候选面板版本与源码提交不匹配'
  runuser -u ny123-build -- python3 -I "$work/src/scripts/source-panel-update.py" --verify-assets "$work/out/web" "$commit"
  # Only admit regular build products; no symlink may be followed with root privileges.
  python3 - "$work/out" "$staged" <<'PY'
import os, pathlib, shutil, stat, sys
src, dst = map(pathlib.Path, sys.argv[1:])
for p in (src, src/'bin', src/'web'):
    if not stat.S_ISDIR(p.lstat().st_mode): sys.exit('构建产物目录无效')
paths = [src/'bin/nekopass', *(src/'web').rglob('*')]
for p in paths:
    s = p.lstat()
    target = dst / p.relative_to(src)
    if stat.S_ISDIR(s.st_mode):
        target.mkdir(mode=0o755, parents=True, exist_ok=True)
    elif stat.S_ISREG(s.st_mode) and s.st_nlink == 1:
        target.parent.mkdir(mode=0o755, parents=True, exist_ok=True)
        shutil.copyfile(p, target)
        target.chmod(0o755 if p == paths[0] else 0o644)
    else: sys.exit('构建产物含特殊文件')
with (dst/'bin/nekopass').open('rb') as f: header = f.read(4)
web = dst/'web'
has_entry = (web/'index.html').is_file() or all((web/'pages'/name).is_file() for name in ('login.html', 'admin.html'))
if header != b'\x7fELF' or not has_entry: sys.exit('二进制或前端页面缺失')
PY
  (cd "$staged" && find bin web -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum > SHA256SUMS)
  mv -T -- "$staged" "$release"
  cleanup
  trap - EXIT
  printf '构建完成 %s\n' "$release"
fi
printf '校验构建产物清单\n'
(cd "$release" && sha256sum -c --quiet SHA256SUMS)
printf '已验证源码构建产物 %s\n' "$release"
[[ $mode != build-only ]] || exit 0

# Publish root-managed tools from these exact Git objects, never from the builder's output.
install -d -m 0755 /usr/local/lib/ny123
install_git_file() {
  local target=$1 object=$2 perm=$3 temporary
  temporary=$(mktemp "$(dirname -- "$target")/.ny123-install.XXXXXXXX")
  if git_cmd show "$commit:$object" > "$temporary" && chmod "$perm" "$temporary" && mv -T "$temporary" "$target"; then return; fi
  rm -f -- "$temporary"
  die "无法安装 $object"
}
bridge=/usr/local/lib/ny123/source-panel-update.py
install_git_file "$bridge" scripts/source-panel-update.py 0755
python3 -I "$bridge" --verify-assets "$release/web" "$commit"
python3 -I "$bridge" --prepare

# Installation layout and addresses come from the live unit. Keep DSNs out of argv.
printf '备份数据库与前端，随后切换到 %s\n' "$commit"
python3 - "$release" "$state" "$commit" <<'PY'
import ctypes
import hashlib
import json
import os
import pathlib
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import time
import urllib.parse

release, state = map(pathlib.Path, sys.argv[1:3])
commit = sys.argv[3]
base = pathlib.Path('/opt/nekopass')
binary, web = base/'bin/nekopass', base/'web'
backups = pathlib.Path('/var/backups/ny123-source')
pending = state/'pending.json'

def run(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)

def output(*args):
    return subprocess.check_output(args, text=True).strip()

def save(path, value):
    with tempfile.NamedTemporaryFile('w', dir=path.parent, delete=False) as f:
        f.write(value)
        f.flush()
        os.fsync(f.fileno())
    os.replace(f.name, path)
    fd = os.open(path.parent, os.O_DIRECTORY)
    try: os.fsync(fd)
    finally: os.close(fd)

def exchange(a, b):
    # Both directories stay accessible across the switch, including on power loss.
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.renameat2(-100, os.fsencode(a), -100, os.fsencode(b), 2):
        raise OSError(ctypes.get_errno(), '无法原子交换前端目录')

def digest(path):
    h = hashlib.sha256()
    with path.open('rb') as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b''): h.update(chunk)
    return h.hexdigest()

def active():
    return subprocess.call(['systemctl','is-active','--quiet','nekopass']) == 0

def healthy(port, expected):
    if not active(): return False
    pid = output('systemctl','show','nekopass','-p','MainPID','--value')
    exe = pathlib.Path('/proc')/pid/'exe'
    try:
        if exe.stat().st_ino != binary.stat().st_ino or digest(binary) != expected: return False
    except FileNotFoundError: return False
    for endpoint in ('/healthz', '/login', '/api/v1/registration'):
        r = subprocess.run(['curl','--noproxy','*','--silent','--fail','--max-time','4',
                            'http://127.0.0.1:'+str(port)+endpoint], stdout=subprocess.DEVNULL)
        if r.returncode: return False
    return True

def await_health(port, expected):
    for _ in range(20):
        if healthy(port, expected): return True
        time.sleep(1)
    return False

def restore_files(backup):
    with tempfile.TemporaryDirectory(dir=base) as tmp:
        stage = pathlib.Path(tmp)
        shutil.copy2(backup/'nekopass', stage/'nekopass')
        shutil.copytree(backup/'web', stage/'web', symlinks=True)
        os.replace(stage/'nekopass', binary)
        exchange(stage/'web', web)

def pg_command(settings, name, *args, **kwargs):
    # The source installer uses a local peer-authenticated PostgreSQL cluster.
    return run('runuser','-u','nekopass','--',name,'-h',settings['socket'],
               '-p',str(settings['pgport']),'-U','nekopass','-d','nekopass',*args,**kwargs)

def schema(settings):
    r = pg_command(settings,'psql','-XAt','-v','ON_ERROR_STOP=1','-c',
                   'SELECT max(version) FROM schema_version',stdout=subprocess.PIPE,text=True)
    return int(r.stdout.strip())

def resolve_pending():
    m = json.loads(pending.read_text())
    backup = pathlib.Path(m['backup'])
    if backup.parent != backups or not backup.is_dir():
        raise RuntimeError('无法定位中断更新的备份')
    # A migration can already have committed. Never overwrite business records automatically.
    if schema(m) != m['schema']:
        started = subprocess.call(['systemctl','start','nekopass'])
        if started or not await_health(m['http'], m['new_hash']):
            raise RuntimeError(f'数据库版本已变化，保留迁移后的程序和数据。恢复资料在 {backup}')
        save(state/'deployed.commit', m['commit']+'\n')
    else:
        run('systemctl','stop','nekopass')
        restore_files(backup)
        run('systemctl','start','nekopass')
        if not await_health(m['http'],m['old_hash']):
            raise RuntimeError(f'原服务健康检查失败，请检查 {backup}')
    pending.unlink()

if pending.exists():
    print('正在恢复上次中断的切换。', flush=True)
    resolve_pending()
if (binary.with_name(binary.name+'.update-pending').exists()
        or os.path.lexists('/var/lib/nekopass/update-request.json')):
    sys.exit('已有面板发布更新请求或未完成的迁移，请先核对其状态')
if not active() or output('systemctl','show','nekopass','-p','User','--value') != 'nekopass':
    sys.exit('请先确认现有 nekopass 面板服务正在以 nekopass 用户运行')
pid = int(output('systemctl','show','nekopass','-p','MainPID','--value'))
proc = pathlib.Path('/proc')/str(pid)
if binary.resolve() != binary or web.resolve() != web or not os.path.samefile(proc/'exe',binary):
    sys.exit('面板进程或安装路径与预期不一致')
argv = (proc/'cmdline').read_bytes().decode().strip('\0').split('\0')
def option(name, default):
    for i, arg in enumerate(argv):
        if arg == name: return argv[i+1]
        if arg.startswith(name+'='): return arg[len(name)+1:]
    return default
if option('-web',str(web)) != str(web): sys.exit('服务使用了其他前端目录')
http = int(option('-http',':8080').rsplit(':',1)[1])
env = dict(x.split(b'=',1) for x in (proc/'environ').read_bytes().split(b'\0') if b'=' in x)
dsn = urllib.parse.urlsplit(env[b'NEKOPASS_DATABASE_URL'].decode())
params = urllib.parse.parse_qs(dsn.query)
socket = params.get('host',['/var/run/postgresql'])[0]
pgport = int(params.get('port',['5432'])[0])
if (dsn.scheme not in ('postgres','postgresql') or dsn.username != 'nekopass' or
    dsn.password is not None or dsn.hostname or dsn.path != '/nekopass' or
    socket not in ('/run/postgresql','/var/run/postgresql') or not 0 < pgport < 65536):
    sys.exit('数据库与本机安装器的 peer 连接配置不匹配，已在切换前停止')
settings = {'http':http, 'socket':socket, 'pgport':pgport}
new_hash = digest(release/'bin/nekopass')
node_files = {'install-agent.sh','nekopass-agent-linux-amd64','nekopass-agent-linux-arm64','SHA256SUMS'}

def node_asset(rel):
    return (len(rel.parts) == 4 and rel.parts[:2] == ('downloads','ny123') and
            re.fullmatch(r'[a-f0-9]{40}',rel.parts[2]) and rel.parts[2] != commit and rel.name in node_files)
def hashed_asset(rel):
    return len(rel.parts) == 2 and rel.parts[0] == 'assets' and bool(
        re.fullmatch(r'.+-[A-Za-z0-9_-]{8}(?:\.[A-Za-z0-9]+)+',rel.name))

def files_match():
    if new_hash != digest(binary): return False
    wanted = {p.relative_to(release/'web') for p in (release/'web').rglob('*') if p.is_file()}
    for p in web.rglob('*'):
        if p.is_symlink(): return False
        if p.is_dir(): continue
        rel = p.relative_to(web)
        if rel == pathlib.Path('version.json') and p.is_file(): continue
        if not p.is_file() or (rel not in wanted and not hashed_asset(rel) and not node_asset(rel)): return False
    return all((web/p).is_file() and digest(web/p)==digest(release/'web'/p) for p in wanted)
if files_match() and healthy(http, new_hash):
    save(state/'deployed.commit', commit+'\n')
    print(f'线上已是 {commit}，程序、前端与健康检查均一致，无需切换。')
    sys.exit(0)
if not healthy(http,digest(binary)): sys.exit('切换前的线上健康检查未通过')
backups.mkdir(mode=0o700, parents=True, exist_ok=True)
db_bytes = int(pg_command(settings,'psql','-XAt','-v','ON_ERROR_STOP=1','-c',
    'SELECT pg_database_size(current_database())',stdout=subprocess.PIPE,text=True).stdout)
web_bytes = sum(p.lstat().st_size for p in web.rglob('*') if not p.is_symlink() and p.is_file())
if shutil.disk_usage(backups).free < db_bytes + web_bytes + binary.stat().st_size + 64 * 1024**2:
    sys.exit('备份卷空间不足，已在停服前终止')
backup = pathlib.Path(tempfile.mkdtemp(prefix=time.strftime('%Y%m%d-%H%M%S-'), dir=backups))
shutil.copy2(binary, backup/'nekopass')
shutil.copytree(web,backup/'web',symlinks=True)
shutil.copyfile('/etc/nekopass/control.env',backup/'control.env')
save(backup/'service.txt',output('systemctl','cat','nekopass')+'\n')
previous_schema = schema(settings)
record = dict(settings, backup=str(backup), schema=previous_schema, commit=commit,
              old_hash=digest(backup/'nekopass'), new_hash=new_hash)
with tempfile.TemporaryDirectory(dir=base, prefix='.ny123-') as tmp:
    stage = pathlib.Path(tmp)
    shutil.copy2(release/'bin/nekopass', stage/'nekopass')
    # Previously loaded HTML may still request old content-hashed chunks.
    (stage/'web').mkdir(mode=0o755)
    old_marker = state/'deployed.commit'
    old_id = old_marker.read_text().strip() if old_marker.is_file() else ''
    previous = state/'builds'/old_id/'web/assets' if re.fullmatch(r'[0-9a-f]{40}', old_id) else None
    assets = web/'assets'
    if not assets.is_symlink() and assets.is_dir():
        for asset in assets.iterdir():
            if (stat.S_ISREG(asset.lstat().st_mode) and hashed_asset(asset.relative_to(web))
                    and (previous is None or not previous.is_dir() or (previous/asset.name).is_file())):
                (stage/'web/assets').mkdir(exist_ok=True)
                shutil.copy2(asset,stage/'web/assets'/asset.name)
    shutil.copytree(release/'web',stage/'web',dirs_exist_ok=True)
    # Keep serving the previous version until the new process has passed health checks.
    if (web/'version.json').is_file() and not (web/'version.json').is_symlink():
        shutil.copy2(web/'version.json', stage/'web/version.json')
    if re.fullmatch(r'[0-9a-f]{40}',old_id) and old_id != commit:
        old_bundle = web/'downloads/ny123'/old_id
        if old_bundle.resolve() == old_bundle and old_bundle.is_dir():
            retained = stage/'web/downloads/ny123'/old_id
            retained.mkdir(exist_ok=True)
            for name in node_files:
                asset = old_bundle/name
                if not asset.is_symlink() and asset.is_file():
                    shutil.copy2(asset,retained/name)
    for d, dirs, files in os.walk(stage/'web'):
        os.chmod(d,0o755)
        for f in files: os.chmod(os.path.join(d,f),0o644)
    if shutil.disk_usage(backup).free < db_bytes + 64 * 1024**2:
        sys.exit('构建和暂存后备份卷空间不足，已在停服前终止')
    save(backup/'deployment.json',json.dumps(record)+'\n')
    save(pending,json.dumps(record)+'\n')
    partial = backup/'database.dump.partial'
    switching = False
    try:
        run('systemctl','stop','nekopass')
        # Take the final snapshot after the sole panel writer has stopped.
        with partial.open('xb') as dump:
            pg_command(settings,'pg_dump','--format=custom',stdout=dump)
            dump.flush()
            os.fsync(dump.fileno())
        run('pg_restore','--file=/dev/null',partial)
        os.replace(partial,backup/'database.dump')
        switching = True
        exchange(stage/'web',web)
        os.replace(stage/'nekopass',binary)
        run('systemd-run','--quiet','--wait','--pipe','--collect',
            '-p','User=nekopass','-p','EnvironmentFile=/etc/nekopass/control.env',
            '-p','NoNewPrivileges=yes','-p','ProtectSystem=strict','-p','ProtectHome=yes',
            '--',binary,'-mode','migrate')
        run('systemctl','start','nekopass')
        if not await_health(http,new_hash): raise RuntimeError('新服务健康检查未通过')
    except BaseException:
        if switching:
            resolve_pending()
        else:
            partial.unlink(missing_ok=True)
            run('systemctl','start','nekopass')
            if not await_health(http,record['old_hash']):
                raise RuntimeError(f'原服务健康检查失败，请检查 {backup}')
            pending.unlink()
        raise
    save(state/'deployed.commit', commit+'\n')
    pending.unlink()
print(f'更新完成，提交 {commit}，运行程序 SHA-256 {new_hash}，回滚备份 {backup}')
PY
# Switch channels and queue compatible nodes after the deployment is durable.
# Rerun the script to finish a previous activation or enqueue failure.
printf '同步站点版本信息并安装命令行工具\n'
python3 -I "$bridge" --publish-version "$dir" /opt/nekopass/web "$commit"
python3 -I "$bridge" --install "$entry" "$repo"
install_git_file /usr/local/bin/nekopassctl scripts/nekopassctl.sh 0755
systemd-run --quiet --wait --pipe --collect -p User=nekopass -p EnvironmentFile=/etc/nekopass/control.env \
  -p NoNewPrivileges=yes -p ProtectSystem=strict -p ProtectHome=yes -- /opt/nekopass/bin/nekopass -mode queue-node-updates

# Each build keeps about 100 MB and each backup about 150 MB. Unpruned, frequent
# deployments fill the disk, and PostgreSQL stops when it cannot write. Keep the
# running commit, the newest builds and the newest backups. The update lock is
# still held, so no other build can own a staging directory.
python3 - "$state" /var/backups/ny123-source "$commit" <<'PY' || printf '警告：清理旧构建或备份失败，请手动检查磁盘空间\n' >&2
import pathlib, re, shutil, sys
state, backups, commit = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2]), sys.argv[3]
keep_builds, keep_backups = 3, 5
if (state/'pending.json').exists():
    sys.exit(0)  # An unresolved switch still refers to its backup.
def plain_dirs(root, pattern):
    if not root.is_dir() or root.is_symlink():
        return []
    return [p for p in root.iterdir() if re.fullmatch(pattern, p.name) and p.is_dir() and not p.is_symlink()]
def remove(paths):
    for p in paths:
        shutil.rmtree(p)
        print('已清理', p)
builds = plain_dirs(state/'builds', r'[0-9a-f]{40}')
builds.sort(key=lambda p: (p.name == commit, p.stat().st_mtime), reverse=True)
remove(builds[keep_builds:])
remove(plain_dirs(state/'builds', r'\.new\..+'))
dated = sorted(plain_dirs(backups, r'\d{8}-\d{6}-[A-Za-z0-9_]+'), key=lambda p: p.name, reverse=True)
remove(dated[keep_backups:])
PY
