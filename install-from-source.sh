#!/usr/bin/env bash
# Fresh Nekopass panel installation from hop9527/ny123, on Debian/Ubuntu.
set -Eeuo pipefail
umask 077

base=/opt/ny123-source
repo=$base/ny123
https_url=https://github.com/hop9527/ny123.git
ssh_url=git@github.com:hop9527/ny123.git
clone_url=$https_url
branch=main
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
dry_run=0
skip_deps=0
args=()
die() { printf '源码安装：%s\n' "$*" >&2; exit 1; }
usage() {
 cat <<'HELP'
从 GitHub 仓库 hop9527/ny123 的 main 分支构建并安装 Nekopass 面板。

  sudo bash install-from-source.sh
  sudo bash install-from-source.sh --yes --host panel.example.com --http-port 8083
  sudo bash install-from-source.sh --ssh              使用已配置的 GitHub 部署密钥
  bash install-from-source.sh --dry-run               查看安装计划

支持 Debian / Ubuntu、systemd、amd64 / arm64。默认交互配置端口、数据库和管理员，
成功时输出随机管理员密码。--yes 使用指定值和默认值。已有面板请执行更新脚本。

可传入 --host、--http-port、--grpc-port、--agent-host、--agent-port、--agent-tls、
--tls-cert、--tls-key、--db-port、--postgres-source、--postgres-version、--admin、
--site-name、--firewall、--agent-installer、--agent-releases 和 --skip-dependencies。
首次安装只构建面板及网页。节点安装地址沿用面板配置，可用节点相关参数指定。

源码目录  /opt/ny123-source/ny123
面板更新  sudo bash /opt/ny123-source/update-from-source.sh
HELP
}
while (($#)); do
 case $1 in
  -h|--help) usage; exit 0 ;;
  --ssh) clone_url=$ssh_url; shift ;;
  --dry-run) dry_run=1; shift ;;
  --skip-dependencies) skip_deps=1; args+=("$1"); shift ;;
  --yes) args+=("$1"); shift ;;
  --host|--http-port|--grpc-port|--agent-host|--agent-port|--agent-tls|--tls-cert|--tls-key|--db-port|--postgres-source|--postgres-version|--admin|--site-name|--firewall|--agent-installer|--agent-releases)
   [[ $# -ge 2 && -n $2 && $2 != --* ]] || die "$1 缺少参数值"
   case $1 in
    --http-port|--grpc-port|--agent-port|--db-port)
     [[ $2 =~ ^[0-9]{1,5}$ ]] && ((10#$2 > 0 && 10#$2 <= 65535)) || die "$1 端口无效" ;;
   esac
   args+=("$1" "$2"); shift 2 ;;
  *) die "未知或不适用于源码首次安装的参数：$1。使用 --help 查看选项。" ;;
 esac
done
if ((dry_run)); then
 printf '计划从 %s 的 %s 分支检出到 %s，构建面板及网页，初始化 PostgreSQL 和 nekopass.service。\n' "$clone_url" "$branch" "$repo"
 printf '后续更新入口：%s/update-from-source.sh\n' "$base"
 exit 0
fi
[[ $(uname -s) == Linux && -f /etc/os-release ]] || die '需要 Debian 或 Ubuntu'
. /etc/os-release
[[ $ID == debian || $ID == ubuntu ]] || die '需要 Debian 或 Ubuntu'
case $(uname -m) in x86_64|aarch64|arm64|amd64) ;; *) die '需要 amd64 或 arm64';; esac
((EUID==0)) || die '请使用 sudo bash install-from-source.sh'
[[ -d /run/systemd/system ]] || die '需要正在运行的 systemd'

check_existing() {
 local unit
 unit=$(systemctl show nekopass.service -p LoadState --value) || [[ $unit == not-found ]] || die '无法读取 nekopass.service 状态'
 if [[ -s /etc/nekopass/control.env && $unit == loaded ]] && systemctl is-active --quiet nekopass.service; then
  printf '面板已经安装并运行，跳过首次安装。请使用 update-from-source.sh 更新。\n'
  exit 0
 fi
 [[ $unit == not-found ]] || die '发现已有面板服务，先用 systemctl status nekopass 检查安装状态'
 for path in /etc/nekopass/control.env /opt/nekopass/bin/nekopass /var/lib/nekopass/panel-update-ready /etc/systemd/system/nekopass-update.path; do
  [[ ! -e $path && ! -L $path ]] || die "发现已有安装文件 $path，请使用已有服务的恢复或更新流程"
 done
}
check_existing
lock=/run/lock/nekopass-update.lock
[[ ! -L $lock && ( ! -e $lock || ( -f $lock && -O $lock ) ) ]] || die '部署锁路径异常'
exec 9<>"$lock"
[[ -f /proc/$$/fd/9 && -O /proc/$$/fd/9 && $(stat -Lc '%d:%i' /proc/$$/fd/9) == "$(stat -c '%d:%i' "$lock")" ]] || die '部署锁的所有者或文件类型异常'
flock -n 9 || die '其他面板安装或更新任务正在运行'
check_existing

if ((!skip_deps)); then
 missing=0
 packages=(git ca-certificates curl python3 gzip tar xz-utils)
 if [[ $clone_url == "$ssh_url" ]] && ! command -v ssh >/dev/null; then packages+=(openssh-client); missing=1; fi
 for cmd in git curl python3 gzip tar xz; do command -v "$cmd" >/dev/null || missing=1; done
 [[ -s /etc/ssl/certs/ca-certificates.crt ]] || missing=1
 if ((missing)); then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y --no-install-recommends "${packages[@]}"
 fi
fi
for cmd in git curl python3 gzip tar xz systemd-run; do command -v "$cmd" >/dev/null || die "缺少依赖 $cmd"; done
if [[ ! -e $base && ! -L $base ]]; then install -d -m 0700 "$base"; fi
[[ $(realpath -e "$base") == "$base" && -d $base && -O $base ]] || die "请检查源码父目录 $base 的路径和所有者"
(( (8#$(stat -c '%a' "$base") & 0022) == 0 )) || die "$base 不能允许其他用户写入"
work=$(mktemp -d "$base/.install.XXXXXXXX")
cache=/var/cache/ny123-build
output=''
cleanup() {
 rm -rf -- "$work"
 if [[ -n $output ]]; then rm -rf -- "$output"; fi
}
trap cleanup EXIT

export GIT_TERMINAL_PROMPT=0
if [[ -e $repo || -L $repo ]]; then
 [[ $(realpath -e "$repo") == "$repo" && -d $repo/.git && ! -L $repo/.git && -O $repo ]] || die "无效的已有检出目录 $repo"
 for path in "$repo" "$repo/.git" "$repo/.git/config"; do
  [[ ! -L $path && -O $path ]] && (( (8#$(stat -c '%a' "$path") & 0022) == 0 )) || die "Git 路径的所有者或权限异常：$path"
 done
 origin=$(git -C "$repo" config --get remote.origin.url)
 [[ $origin == "$https_url" || $origin == "$ssh_url" ]] || die '已有检出的 origin 不属于 hop9527/ny123'
 [[ $(git -C "$repo" branch --show-current) == "$branch" ]] || die '已有检出不在 main 分支'
 [[ -z $(git -C "$repo" status --porcelain) ]] || die '已有检出包含未提交文件，请先保存改动'
 git -C "$repo" fetch --no-tags origin "+refs/heads/$branch:refs/remotes/origin/$branch"
 git -C "$repo" merge-base --is-ancestor HEAD "origin/$branch" || die '已有检出包含远端 main 以外的提交'
 git -C "$repo" -c core.hooksPath=/dev/null merge --ff-only "origin/$branch"
else
 git -c core.hooksPath=/dev/null clone --single-branch --branch "$branch" "$clone_url" "$work/clone" || die '无法拉取仓库。私有仓库可使用已配置的 HTTPS 凭据或加 --ssh 使用部署密钥。'
 mv -T "$work/clone" "$repo"
fi
commit=$(git -C "$repo" rev-parse HEAD)
printf '从提交 %s 构建。\n' "$commit"
src=$work/source
mkdir -m 0755 "$src" "$work/tools"
(umask 022; git -C "$repo" archive "$commit" | tar -xf - -C "$src")
helper=$src/scripts/build-source-panel.sh
updater=$src/update-from-source.sh
installer=$src/scripts/install-panel.sh
# A trusted local distribution can bootstrap a checkout from before the source tools landed.
companion() {
 local path=$script_dir/$1 file=$script_dir/$1 uid mode owner
 owner=$(stat -Lc %u -- "${BASH_SOURCE[0]}")
 [[ -f $file ]] || die "缺少同版本部署工具 $file"
 while [[ $path != / ]]; do
  [[ ! -L $path ]] || die "部署工具路径含符号链接：$path"
  read -r uid mode < <(stat -c '%u %a' -- "$path")
  [[ $uid == 0 || $uid == "$owner" ]] || die "部署工具路径所有者异常：$path"
  (( (8#$mode & 0022) == 0 || (uid == 0 && (8#$mode & 01000) != 0) )) || die "部署工具路径可被其他账号改写：$path"
  path=$(dirname -- "$path")
 done
 printf '%s\n' "$file"
}
[[ -f $helper ]] || helper=$(companion scripts/build-source-panel.sh)
[[ -f $updater ]] || updater=$(companion update-from-source.sh)
if ! grep -Fq -- '--source-updates)' "$installer"; then installer=$(companion scripts/install-panel.sh); fi
[[ -f $helper && -f $updater && -f $installer ]] && grep -Fq -- '--source-updates)' "$installer" || die '缺少源码部署工具；请使用包含 install-from-source.sh、update-from-source.sh 和 scripts/ 的同一版本'
install -m 0644 "$helper" "$work/tools/build.sh"

# First installation and subsequent updates share one unprivileged compiler cache.
if ! id ny123-build >/dev/null 2>&1; then
 useradd --system --user-group --home-dir "$cache" --no-create-home --shell /usr/sbin/nologin ny123-build
fi
[[ $(id -u ny123-build) != 0 && ! -L $cache ]] || die '构建账号或缓存目录异常'
install -d -m 0700 -o ny123-build -g "$(id -gn ny123-build)" "$cache"
output=$(mktemp -d "$cache/.install.XXXXXXXX")
chown ny123-build:"$(id -gn ny123-build)" "$output"
# The unit can read its source snapshot and only write to its cache and private temp.
systemd-run --quiet --wait --pipe --collect \
 -p User=ny123-build -p NoNewPrivileges=yes -p ProtectSystem=strict -p "ReadWritePaths=$cache" \
 -p PrivateTmp=yes -p ProtectHome=yes -p "BindReadOnlyPaths=$src:/run/ny123-src $work/tools:/run/ny123-tools" \
 -E "HOME=$cache" -E "XDG_CACHE_HOME=$cache/.cache" -E TMPDIR=/var/tmp -E "NY123_COMMIT=$commit" \
 /bin/bash /run/ny123-tools/build.sh /run/ny123-src "$output"
[[ -f $output/bin/nekopass && -d $output/web/assets &&
   ( -s $output/web/index.html || ( -s $output/web/pages/login.html && -s $output/web/pages/admin.html ) ) ]] || die '构建结果不完整'
[[ ! -L $output && ! -L $output/bin && ! -L $output/bin/nekopass && ! -L $output/web ]] || die '构建结果出现无效路径'
[[ -z $(find "$output/web" ! -type f ! -type d -print -quit) ]] || die '网页构建结果包含非常规文件'
python3 -I "$src/scripts/source-panel-update.py" --verify-assets "$output/web" "$commit"
mkdir -p "$work/layout/dist/bin" "$work/layout/web"
ln -s "$output/bin/nekopass" "$work/layout/dist/bin/nekopass"
ln -s "$output/web" "$work/layout/web/dist"
install -m 0700 "$updater" "$work/update-from-source.sh"
mv -T "$work/update-from-source.sh" "$base/update-from-source.sh"
bash "$installer" --source-dir "$work/layout" --source-updates "${args[@]}"
panel_pid=$(systemctl show nekopass.service -p MainPID --value)
[[ $panel_pid =~ ^[1-9][0-9]*$ && /proc/$panel_pid/exe -ef /opt/nekopass/bin/nekopass ]] &&
 cmp -s "/proc/$panel_pid/exe" "$output/bin/nekopass" || die '运行中的面板与本次源码构建不一致'
state=/var/lib/ny123-source
[[ ! -L $state && ( ! -e $state || -O $state ) ]] || die '源码部署状态目录异常'
install -d -m 0700 "$state"
receipt=$(mktemp "$state/.commit.XXXXXXXX")
printf '%s\n' "$commit" >"$receipt"
mv -T "$receipt" "$state/deployed.commit"
python3 -I /usr/local/lib/ny123/source-panel-update.py --publish-version "$base" /opt/nekopass/web "$commit"
systemd-run --quiet --wait --pipe --collect -p User=nekopass -p EnvironmentFile=/etc/nekopass/control.env \
 -p NoNewPrivileges=yes -p ProtectSystem=strict -p ProtectHome=yes -- /opt/nekopass/bin/nekopass -mode queue-node-updates
printf '已部署源码提交 %s。更新命令：sudo bash %s/update-from-source.sh\n' "$commit" "$base"
