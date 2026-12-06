#!/usr/bin/env bash
# Periodic PostgreSQL dump for the panel. Run from the systemd timer, or by
# hand as root. Every dump is taken in the custom format so pg_restore can
# rebuild a single table, and is verified before it replaces the previous one.
set -Eeuo pipefail
umask 077

SERVICE=${NEKOPASS_BACKUP_SERVICE:-nekopass}
CONFIG=${NEKOPASS_BACKUP_ENV:-/etc/$SERVICE/control.env}
DEST=${NEKOPASS_BACKUP_DIR:-/var/backups/nekopass}
KEEP=${NEKOPASS_BACKUP_KEEP:-14}

die() { printf '[nekopass-backup] 错误：%s\n' "$*" >&2; exit 1; }
log() { printf '[nekopass-backup] %s\n' "$*"; }

usage() {
  cat <<'HELP'
用法：nekopass-backup.sh [--verify 备份文件] [--keep N] [--dir 目录]

  默认          立即备份一次到 /var/backups/nekopass/
  --verify FILE 把备份恢复到一个临时库、统计用户数再删除，验证备份可用
  --keep N      保留最近 N 份，默认 14
  --dir DIR     备份目录，默认 /var/backups/nekopass

环境变量：NEKOPASS_BACKUP_SERVICE / ENV / DIR / KEEP，
         NEKOPASS_BACKUP_AGE_RECIPIENT（设置后用 age 加密，需安装 age），
         NEKOPASS_BACKUP_UPLOAD_CMD（成功后以备份路径为参数执行，可用于异地同步）。
HELP
}

MODE=backup
VERIFY_FILE=''
while (($#)); do
  case "$1" in
    --verify) [[ -n ${2:-} ]] || die '--verify 缺少文件'; MODE=verify; VERIFY_FILE=$2; shift 2 ;;
    --keep) [[ -n ${2:-} ]] || die '--keep 缺少值'; KEEP=$2; shift 2 ;;
    --dir) [[ -n ${2:-} ]] || die '--dir 缺少值'; DEST=$2; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) die "未知参数：$1" ;;
  esac
done
[[ "$KEEP" =~ ^[0-9]+$ ]] && ((KEEP >= 1)) || die '--keep 须为正整数'
[[ "$SERVICE" =~ ^nekopass(-panel-[a-z0-9]{1,16})?$ ]] || die '服务名不正确'
[[ "$(id -u)" -eq 0 ]] || die '请以 root 执行'
for cmd in pg_dump pg_restore psql python3; do command -v "$cmd" >/dev/null || die "缺少依赖：$cmd"; done
[[ -r "$CONFIG" ]] || die "找不到面板配置 $CONFIG"

# The DSN stays out of argv. Peer authentication means the dump runs as the
# service user, which is also why this script needs root.
IFS=$'\t' read -r DB_USER DB_NAME DB_HOST DB_PORT <<<"$(python3 - "$CONFIG" <<'PY'
import pathlib, sys, urllib.parse
text = pathlib.Path(sys.argv[1]).read_text(encoding='utf-8', errors='replace')
dsn = ''
for line in text.splitlines():
    line = line.strip()
    if line.startswith('NEKOPASS_DATABASE_URL='):
        dsn = line.split('=', 1)[1].strip()
        if len(dsn) >= 2 and dsn[0] in ('"', "'") and dsn[-1] == dsn[0]:
            dsn = dsn[1:-1]
        break
if not dsn:
    sys.exit('配置中没有 NEKOPASS_DATABASE_URL')
parts = urllib.parse.urlsplit(dsn)
if parts.scheme not in ('postgres', 'postgresql'):
    sys.exit('数据库地址协议不正确')
query = urllib.parse.parse_qs(parts.query)
host = query.get('host', ['/var/run/postgresql'])[0]
user = urllib.parse.unquote(parts.username or '')
name = urllib.parse.unquote(parts.path.lstrip('/'))
port = query.get('port', ['5432'])[0]
if not user or not name:
    sys.exit('数据库地址缺少用户名或库名')
print('\t'.join([user, name, host, port]))
PY
)" || die '无法解析数据库连接配置'

psql_db() {
  local database=$1
  shift
  runuser -u postgres -- psql -X -q -v ON_ERROR_STOP=1 -d "$database" -h "$DB_HOST" -p "$DB_PORT" "$@"
}

verify_dump() {
  local file=$1 scratch counts
  scratch="nekopass_restore_check_$$_$RANDOM"
  log "恢复到临时库 $scratch 验证"
  psql_db postgres -c "CREATE DATABASE \"$scratch\"" >/dev/null || die '无法创建临时库'
  runuser -u postgres -- pg_restore --exit-on-error --no-owner --no-privileges \
    -h "$DB_HOST" -p "$DB_PORT" -d "$scratch" "$file" >/dev/null || {
      psql_db postgres -c "DROP DATABASE IF EXISTS \"$scratch\" WITH (FORCE)" >/dev/null 2>&1 || true
      die '备份无法恢复'
    }
  counts=$(psql_db "$scratch" -XAt -c 'SELECT count(*) FROM users') || {
    psql_db postgres -c "DROP DATABASE IF EXISTS \"$scratch\" WITH (FORCE)" >/dev/null 2>&1 || true
    die '恢复后缺少 users 表'
  }
  psql_db postgres -c "DROP DATABASE IF EXISTS \"$scratch\" WITH (FORCE)" >/dev/null
  [[ "$counts" =~ ^[0-9]+$ ]] || die '恢复后无法统计用户'
  log "恢复验证通过：$counts 个用户"
}

if [[ "$MODE" == verify ]]; then
  [[ -f "$VERIFY_FILE" ]] || die "备份文件不存在：$VERIFY_FILE"
  [[ ${NEKOPASS_BACKUP_AGE_RECIPIENT:-} == '' ]] || die '加密备份需先用 age -d 解密再验证'
  verify_dump "$VERIFY_FILE"
  exit 0
fi

install -d -m 0700 "$DEST"
stamp=$(date +%Y%m%d-%H%M%S)
partial="$DEST/$DB_NAME-$stamp.dump.partial"
target="$DEST/$DB_NAME-$stamp.dump"
encrypted=0
if [[ -n ${NEKOPASS_BACKUP_AGE_RECIPIENT:-} ]]; then
  command -v age >/dev/null || die 'NEKOPASS_BACKUP_AGE_RECIPIENT 已设置，但未安装 age'
  target="$target.age"
  encrypted=1
fi
cleanup() { [[ ! -f "$partial" ]] || rm -f -- "$partial"; }
trap cleanup EXIT

log "备份 $DB_NAME 到 $target"
dump() {
  runuser -u "$DB_USER" -- pg_dump -h "$DB_HOST" -p "$DB_PORT" -U "$DB_USER" -d "$DB_NAME" \
    --format=custom --compress=6 --no-owner --no-privileges
}
if ((encrypted)); then
  dump | age -r "$NEKOPASS_BACKUP_AGE_RECIPIENT" -o "$partial" || die 'pg_dump 或加密失败'
else
  dump >"$partial" || die 'pg_dump 失败'
  # A truncated or empty archive is worse than no backup: it looks valid.
  [[ -s "$partial" ]] || die '备份为空'
  pg_restore --list "$partial" >/dev/null || die '备份文件损坏'
fi
mv -f -- "$partial" "$target"
chmod 0600 "$target"
size=$(wc -c <"$target")
log "完成 $(basename "$target")，$((size / 1024)) KB"

if [[ -n ${NEKOPASS_BACKUP_UPLOAD_CMD:-} ]]; then
  log '执行异地同步命令'
  # The command comes from a root-owned environment file, never from the dump.
  ${NEKOPASS_BACKUP_UPLOAD_CMD} "$target" || die '异地同步失败；本地备份已保留'
fi

# Keep the newest KEEP dumps. Names sort by timestamp, so -t is enough.
while IFS= read -r file; do
  [[ -n "$file" ]] || continue
  log "清理旧备份 $(basename "$file")"
  rm -f -- "$file"
done < <(find "$DEST" -maxdepth 1 -type f -name "$DB_NAME-*.dump*" -printf '%T@ %p\n' \
  | sort -rn | awk -v keep="$KEEP" 'NR>keep {$1=""; sub(/^ /,""); print}')
