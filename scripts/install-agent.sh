#!/usr/bin/env bash
# Nekopass native systemd installer. No containers and no remote shell evaluation.
set -Eeuo pipefail
umask 077

# Release packaging embeds the manager here; repository runs use the sibling file.
write_manager_payload() { return 1; }
# PACKAGED_MANAGER
write_updater_payload() { return 1; }
# PACKAGED_UPDATER

SERVER=''; TOKEN=''; TOKEN_FILE=''; PANEL_URL=''; INSTALL_TOKEN=''
DOWNLOAD_BASE='https://github.com/hajidishu/nekopass/releases/download'
VERSION='v0.20.4'; ARCH='auto'; BINARY_URL=''
SOURCE_COMMIT=''
if [[ -n $SOURCE_COMMIT ]]; then VERSION=$SOURCE_COMMIT; DOWNLOAD_BASE=''; fi
SERVICE='nekopass-agent'
UPGRADE_EXISTING=0
NO_TERMINAL=0
NO_START=0; DRY_RUN=0; WORK=''; CHANGED=0; WAS_ACTIVE=0; WAS_ENABLED=0; STATE_BACKUP=''; RESET_STATE=0
usage() {
 if [[ -n $SOURCE_COMMIT ]]; then
  cat <<HELP
Install a Nekopass agent built from hop9527/ny123 commit $SOURCE_COMMIT.

New node:
  sudo bash install-agent.sh --server https://control.example.com:9443 --token-file /root/node.token --download-base https://panel.example.com/downloads/ny123
Existing node, preserving its configuration and state:
  sudo bash install-agent.sh --upgrade-existing --download-base https://panel.example.com/downloads/ny123

Use the HTTPS download base from this panel's node management page.
For a named instance add --service-name nekopass-agent-NAME.
Add --no-terminal to skip (or remove) the root web terminal helper.
HELP
  return
 fi
 cat <<'HELP'
Nekopass Agent installer (Linux + systemd, run as root)

Direct mode:
  bash install-agent.sh -s https://panel.example.com:9443 -t NODE_TOKEN \
    -d https://github.com/hajidishu/nekopass/releases/download -v v0.20.4

Legacy installation credential (compatibility only):
  bash install-agent.sh -p https://panel.example.com -i INSTALL_TOKEN

  -s, --server URL             https://host:port for public TLS; http://host:port for test h2c
  -t, --token TOKEN            Node token, never a global management API key
      --token-file PATH       Read node token from a file
  -p, --panel-url URL          Legacy install-token API root; unused with --server/--token
  -i, --install-token TOKEN    One-time node-specific installation credential
  -d, --download-base URL      HTTPS release directory
  -v, --version VERSION        Release directory name; default v0.20.4
  -a, --arch ARCH              auto, amd64 or arm64
      --binary-url URL        Override architecture binary download URL
      --service-name NAME     Default nekopass-agent; isolated suffix allowed
  --upgrade-existing      Migrate an installed node to this source distribution;
                          preserve its credentials, identity, state and service unit
      --no-start              Install files only; do not enable/start the service
      --no-terminal           Do not install the root web terminal helper; remove it if present
      --dry-run               Print non-secret plan; no downloads or changes
  -h, --help                  Show this help

New hosts install normally; existing services overwrite the binary and agent.env.
Supplied --server/--token values replace old connection settings. Local accounting
state is retained when using the same credentials. No bandwidth/port/resource flags are needed:
those settings are delivered by the control panel.
The release installer also installs the service menu: nekopassctl
HELP
}
die() { printf '[nekopass] ERROR: %s\n' "$*" >&2; exit 1; }
log() { printf '[nekopass] %s\n' "$*"; }
need_value() { [[ $# -ge 2 && -n "$2" ]] || die "Missing value for $1"; }
while (($#)); do
 case "$1" in
  -h|--help) usage; exit 0;;
  -s|--server) need_value "$@"; SERVER=$2; shift 2;;
  -t|--token) need_value "$@"; TOKEN=$2; shift 2;;
  --token-file) need_value "$@"; TOKEN_FILE=$2; shift 2;;
  -p|--panel-url) need_value "$@"; PANEL_URL=${2%/}; shift 2;;
  -i|--install-token) need_value "$@"; INSTALL_TOKEN=$2; shift 2;;
  -d|--download-base) need_value "$@"; DOWNLOAD_BASE=${2%/}; shift 2;;
  -v|--version) need_value "$@"; VERSION=$2; shift 2;;
  -a|--arch) need_value "$@"; ARCH=$2; shift 2;;
  --binary-url) need_value "$@"; BINARY_URL=$2; shift 2;;
  --service-name) need_value "$@"; SERVICE=$2; shift 2;;
  --upgrade-existing) UPGRADE_EXISTING=1; shift;;
  --upgrade) shift;; # Compatibility with old copied commands; installation is automatic.
  --no-start) NO_START=1; shift;;
  --no-terminal) NO_TERMINAL=1; shift;;
  --dry-run) DRY_RUN=1; shift;;
  *) die "Unknown option: $1 (use --help)";;
 esac
done
[[ "$SERVICE" =~ ^nekopass-agent(-[a-z0-9]{1,16})?$ ]] || die 'Invalid service name'
[[ "$VERSION" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ && "$VERSION" != *..* ]] || die 'Invalid version'
if [[ -n $SOURCE_COMMIT ]]; then
 [[ $SOURCE_COMMIT =~ ^[a-f0-9]{40}$ && $VERSION == "$SOURCE_COMMIT" && -z $BINARY_URL ]] || die 'Use the installer for the requested source commit and architecture'
fi
if ((UPGRADE_EXISTING)); then
 [[ -n $SOURCE_COMMIT && -z $SERVER$TOKEN$TOKEN_FILE$PANEL_URL$INSTALL_TOKEN && $NO_START == 0 ]] || die '--upgrade-existing uses only the installed configuration'
fi
# The web terminal runs through the Agent: stopping the Agent ends the session
# and kills this script midway, possibly leaving the Agent stopped.
if [[ ${NEKOPASS_WEB_TERMINAL:-} == 1 ]] && ((!DRY_RUN)); then
 die 'Do not run the installer in the panel web terminal: it restarts the Agent, which ends this session. Use SSH, or the panel upgrade button for upgrades.'
fi
case "$(uname -m)" in x86_64|amd64) MACHINE=amd64;; aarch64|arm64) MACHINE=arm64;; *) die 'Only Linux amd64/arm64 are supported';; esac
[[ "$(uname -s)" == Linux ]] || die 'Linux is required'
[[ "$ARCH" != auto ]] || ARCH=$MACHINE
[[ "$ARCH" == "$MACHINE" ]] || die 'Selected architecture does not match this machine'
if ((DRY_RUN)); then
 log "Dry run: architecture=$ARCH service=$SERVICE version=$VERSION"
 if [[ -n "$INSTALL_TOKEN" ]]; then log 'Configuration would be redeemed from the panel; no credential consumed.'; else log 'Direct installation; secrets are not displayed.'; fi
 exit 0
fi
[[ $(id -u) -eq 0 ]] || die 'Run this script as root'
command -v systemctl >/dev/null && [[ -d /run/systemd/system ]] || die 'A running systemd host is required'
if ! command -v curl >/dev/null || ! command -v python3 >/dev/null; then
 log 'Installing curl, CA certificates, Python 3 and core utilities'
 if command -v apt-get >/dev/null; then export DEBIAN_FRONTEND=noninteractive; apt-get update; apt-get install -y curl ca-certificates python3 coreutils
 elif command -v dnf >/dev/null; then dnf install -y curl ca-certificates python3 coreutils
 elif command -v yum >/dev/null; then yum install -y curl ca-certificates python3 coreutils
 else die 'Install curl, ca-certificates, python3 and coreutils first'; fi
fi
if [[ "$SERVICE" == nekopass-agent ]]; then
 BIN=/opt/nekopass/bin/nekopass-agent; CONFIG_DIR=/etc/nekopass
else
 BIN="/opt/$SERVICE/bin/nekopass-agent"; CONFIG_DIR="/etc/$SERVICE"
fi
ENV_FILE="$CONFIG_DIR/agent.env"; STATE_DIR="/var/lib/$SERVICE"; UNIT="/etc/systemd/system/$SERVICE.service"
UPDATER="$(dirname "$BIN")/nekopass-update"
SOURCE_FILE="$CONFIG_DIR/ny123-agent-source"
if [[ -n $SOURCE_COMMIT ]]; then UPDATER="$(dirname "$BIN")/ny123-agent-update"; fi
for target in "$(dirname "$BIN")" "$CONFIG_DIR" "$STATE_DIR" /etc/systemd/system; do
 [[ "$(realpath -m "$target")" == "$target" ]] || die "Refusing symlinked installation directory: $target"
done
for target in "$BIN" "$ENV_FILE" "$UNIT" "$UPDATER" "$SOURCE_FILE" "/etc/systemd/system/$SERVICE-update.service" "/etc/systemd/system/$SERVICE-update.path"; do [[ ! -L "$target" ]] || die "Refusing symlink: $target"; done
if ((UPGRADE_EXISTING)); then
 [[ -f $BIN && -f $ENV_FILE && -f $UNIT ]] || die 'Existing agent binary, unit and configuration are required'
 [[ $(systemctl show "$SERVICE.service" -p FragmentPath --value) == "$UNIT" && $(systemctl show "$SERVICE.service" -p User --value) == "$SERVICE" ]] || die 'Service does not match the standard agent installation'
 if [[ -z $DOWNLOAD_BASE && -f $SOURCE_FILE ]]; then DOWNLOAD_BASE=$(<"$SOURCE_FILE"); fi
fi
if [[ -n $SOURCE_COMMIT ]]; then
 # Serialize migration with the existing node updater. Opening without truncation
 # preserves its inode; only root may own or replace the lock in the sticky directory.
 lock="/run/lock/$SERVICE-update.lock"
 [[ ! -L $lock && ( ! -e $lock || ( -f $lock && -O $lock ) ) ]] || die 'Invalid update lock'
 exec 8<>"$lock"
 [[ -f /dev/fd/8 && -O /dev/fd/8 && ! -L $lock && $lock -ef /dev/fd/8 ]] || die 'Invalid update lock'
 flock -n 8 || die 'Another agent update is running; retry after it finishes'
fi
WORK=$(mktemp -d /tmp/nekopass-install.XXXXXXXX)
[[ "$WORK" == /tmp/nekopass-install.* ]] || die 'Invalid temporary directory'
MANAGER_SOURCE="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/nekopassctl.sh"
UPDATER_SOURCE="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)/nekopass-update.py"
if ! write_updater_payload > "$WORK/nekopass-update"; then
 [[ -f "$UPDATER_SOURCE" ]] || die 'Use the GitHub release installer (updater payload missing)'
 cp "$UPDATER_SOURCE" "$WORK/nekopass-update"
fi
if ! write_manager_payload > "$WORK/nekopassctl"; then
 if [[ -f "$MANAGER_SOURCE" ]]; then
  tr -d '\r' < "$MANAGER_SOURCE" > "$WORK/nekopassctl"
 else
  rm -f "$WORK/nekopassctl"
  log 'CLI companion missing. Use the packaged installer to install nekopassctl automatically.'
 fi
fi
cleanup() {
 local status=$?
 trap - EXIT
 if ((status != 0 && CHANGED)); then
  log 'Installation failed; stopping the service'
  systemctl stop "$SERVICE" >/dev/null 2>&1 || true
  if [[ ! -f "$WORK/backup-env" ]]; then
   # The Agent may already have registered its durable identity. Keep its
   # credentials alongside that state so a fresh command can safely retry.
   systemctl disable "$SERVICE" >/dev/null 2>&1 || true
   log "New installation files retained at $CONFIG_DIR; retry without deleting state."
   rm -rf -- "$WORK"
   exit "$status"
  fi
  if [[ -n "$STATE_BACKUP" && -f "$STATE_BACKUP" ]]; then
   if [[ -f "$STATE_DIR/state.db" ]]; then
    mv -- "$STATE_DIR/state.db" "$STATE_DIR/state.db.failed-install-$(date +%Y%m%d%H%M%S)-$$"
   fi
   mv -- "$STATE_BACKUP" "$STATE_DIR/state.db"
  fi
  log 'Restoring previous installation files'
  for key in "${!destinations[@]}"; do
   dest=${destinations[$key]}
   if [[ -f "$WORK/backup-$key" ]]; then cp -p "$WORK/backup-$key" "$dest"; else rm -f -- "$dest"; fi
  done
  systemctl daemon-reload >/dev/null 2>&1 || true
  if ((WAS_ENABLED)); then systemctl enable "$SERVICE" >/dev/null 2>&1 || true; else systemctl disable "$SERVICE" >/dev/null 2>&1 || true; fi
  if ((WAS_ACTIVE)); then systemctl start "$SERVICE" >/dev/null 2>&1 || true; fi
 fi
 rm -rf -- "$WORK"
 exit "$status"
}
trap cleanup EXIT
read_env() {
 python3 - "$ENV_FILE" "$1" <<'PY'
import pathlib,sys
p=pathlib.Path(sys.argv[1])
if p.exists():
 for line in p.read_text().splitlines():
  if line.startswith(sys.argv[2]+'='):
   value=line.split('=',1)[1].strip()
   if len(value)>1 and value[0]==value[-1] and value[0] in "\"'":value=value[1:-1]
   print(value,end='');break
PY
}
OLD_TOKEN=$(read_env NEKOPASS_NODE_TOKEN); OLD_SERVER=$(read_env NEKOPASS_SERVER)
if [[ -n "$TOKEN_FILE" ]]; then [[ -f "$TOKEN_FILE" ]] || die 'Token file missing'; TOKEN=$(cat "$TOKEN_FILE"); fi
[[ -n "$TOKEN" ]] || TOKEN=$OLD_TOKEN
[[ -n "$SERVER" ]] || SERVER=$OLD_SERVER
check_url() { python3 - "$1" <<'PY'
import sys,urllib.parse
u=urllib.parse.urlsplit(sys.argv[1])
if u.scheme!='https' or not u.hostname or u.username or u.password or u.fragment or any(c in sys.argv[1] for c in '\r\n\0'):sys.exit('HTTPS URL required')
PY
}
fetch() { check_url "$1"; curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 15 --max-time 300 --retry 3 "$1" -o "$2"; }
if [[ -n "$PANEL_URL" ]]; then check_url "${PANEL_URL/#http:\/\//https:\/\/}"; fi
if [[ -n "$INSTALL_TOKEN" ]]; then
 [[ -n "$PANEL_URL" ]] || die '--panel-url is required with --install-token'
 check_url "${PANEL_URL/#http:\/\//https:\/\/}"; [[ "$INSTALL_TOKEN" =~ ^[a-fA-F0-9]{64}$ ]] || die 'Invalid install token'
 if [[ -n "$TOKEN" ]]; then [[ "$TOKEN" =~ ^[A-Za-z0-9_-]{8,128}$ ]] || die 'Invalid existing node token'; fi
 printf 'header = "Authorization: Bearer %s"\n' "$INSTALL_TOKEN" > "$WORK/auth.conf"
 printf '%s' "$TOKEN" > "$WORK/token"
 python3 - "$WORK/token" "$WORK/request.json" <<'PY'
import json,pathlib,sys
pathlib.Path(sys.argv[2]).write_text(json.dumps({'current_token':pathlib.Path(sys.argv[1]).read_text()}))
PY
 log 'Redeeming node-specific installation credential'
 code=$(curl --silent --show-error --proto '=http,https' --tlsv1.2 --connect-timeout 15 --max-time 30 --config "$WORK/auth.conf" -H 'Content-Type: application/json' --data-binary "@$WORK/request.json" "$PANEL_URL/api/v1/node-install/redeem" -o "$WORK/bootstrap.json" -w '%{http_code}')
 if [[ "$code" != 200 ]]; then python3 - "$WORK/bootstrap.json" <<'PY'
import json,sys
try:print('[nekopass] '+str(json.load(open(sys.argv[1])).get('error','Installation credential rejected')),file=sys.stderr)
except Exception:print('[nekopass] Panel rejected installation',file=sys.stderr)
PY
  exit 1
 fi
 python3 - "$WORK/bootstrap.json" "$WORK" "$ARCH" <<'PY'
import json,pathlib,sys
v=json.load(open(sys.argv[1]));root=pathlib.Path(sys.argv[2]);arch=sys.argv[3]
for key in ['server','token','version','download_base']:
 value=v.get(key,'')
 if not isinstance(value,str) or any(c in value for c in '\r\n\0'):raise ValueError('Invalid bootstrap field')
 (root/key).write_text(value)

PY
 SERVER=$(cat "$WORK/server"); TOKEN=$(cat "$WORK/token"); VERSION=$(cat "$WORK/version"); DOWNLOAD_BASE=$(cat "$WORK/download_base")

fi
if [[ -n $SOURCE_COMMIT && $VERSION != "$SOURCE_COMMIT" ]]; then die 'Bootstrap commit differs from the installer; obtain a fresh installation command'; fi
[[ "$TOKEN" =~ ^[A-Za-z0-9_-]{8,128}$ ]] || die 'A valid node token is required'
python3 - "$SERVER" <<'PY'
import re,sys,urllib.parse
raw=sys.argv[1]
if any(c in raw for c in '\r\n\0'):sys.exit('Invalid server endpoint')
v=urllib.parse.urlsplit(raw if '://' in raw else '//'+raw)
try:port=v.port
except ValueError:sys.exit('Invalid server port')
if v.scheme not in ('','http','https') or not v.hostname or not port or not 1<=port<=65535 or v.path not in ('','/') or v.query or v.fragment or v.username or v.password:sys.exit('Use https://host:port or http://host:port')
PY
[[ "$VERSION" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ && "$VERSION" != *..* ]] || die 'Invalid release version'
if [[ -z "$BINARY_URL" ]]; then
 [[ -n "$DOWNLOAD_BASE" ]] || die 'Configure --download-base or the panel download settings'
 check_url "$DOWNLOAD_BASE"
 [[ "$DOWNLOAD_BASE" != *YOUR-OSS.example.com* ]] || die 'Configure a real download URL via --download-base or panel settings'
fi
# A different key/controller must not use cached policies or accounting from
# the previous connection. Archive its state and let the controller restore it.
if [[ -f "$STATE_DIR/state.db" ]]; then
 if [[ -z "$OLD_TOKEN" || "$TOKEN" != "$OLD_TOKEN" ]]; then RESET_STATE=1
 elif [[ "$SERVER" != "$OLD_SERVER" ]]; then
  if ! python3 - "$OLD_SERVER" "$SERVER" <<'PY_COMPARE_ENDPOINTS'
import sys,urllib.parse
def authority(raw):
 u=urllib.parse.urlsplit(raw if '://' in raw else '//'+raw)
 return (u.hostname,u.port)
sys.exit(0 if authority(sys.argv[1])==authority(sys.argv[2]) else 1)
PY_COMPARE_ENDPOINTS
  then RESET_STATE=1; fi
 fi
fi
FILE="nekopass-agent-linux-$ARCH"
if [[ -z "$BINARY_URL" ]]; then
 if [[ "$VERSION" == latest && "$DOWNLOAD_BASE" == https://github.com/hajidishu/nekopass/releases/download ]]; then
  BINARY_URL="https://github.com/hajidishu/nekopass/releases/latest/download/$FILE"
 else BINARY_URL="$DOWNLOAD_BASE/$VERSION/$FILE"; fi
fi

log "Downloading Agent $VERSION for linux/$ARCH"
if [[ -n $SOURCE_COMMIT ]]; then
 python3 "$WORK/nekopass-update" --service "$SERVICE" --prepare-agent "$WORK/agent" --base-url "$DOWNLOAD_BASE" --version "$SOURCE_COMMIT"
else
 fetch "$BINARY_URL" "$WORK/agent"; chmod 700 "$WORK/agent"
 "$WORK/agent" -version > "$WORK/version-check" || die 'Downloaded binary cannot run on this machine'
 grep -q '^nekopass-agent ' "$WORK/version-check" || die 'Unexpected agent binary'
 REPORTED_VERSION=$(awk '{print $2}' "$WORK/version-check")
 [[ "$REPORTED_VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'Unexpected release version'
 [[ "$VERSION" == latest || "$VERSION" == "$REPORTED_VERSION" ]] || die 'Downloaded binary version mismatch'
 VERSION=$REPORTED_VERSION
fi
id -u "$SERVICE" >/dev/null 2>&1 || useradd --system --user-group --home-dir /nonexistent --shell /usr/sbin/nologin "$SERVICE"
install -d -m 755 "$(dirname "$BIN")" "$CONFIG_DIR"
declare -A destinations=([binary]="$BIN" [env]="$ENV_FILE" [unit]="$UNIT" [updater]="$UPDATER" [update_unit]="/etc/systemd/system/$SERVICE-update.service" [update_path]="/etc/systemd/system/$SERVICE-update.path")
if [[ -n $SOURCE_COMMIT ]]; then destinations[source]=$SOURCE_FILE; fi
for key in "${!destinations[@]}"; do
 src=${destinations[$key]}
 [[ ! -f "$src" ]] || cp -p "$src" "$WORK/backup-$key"
done
if systemctl is-active --quiet "$SERVICE"; then WAS_ACTIVE=1; fi
if systemctl is-enabled --quiet "$SERVICE" 2>/dev/null; then WAS_ENABLED=1; fi
if ((UPGRADE_EXISTING && WAS_ACTIVE)); then
 pid=$(systemctl show "$SERVICE" -p MainPID --value)
 [[ $pid =~ ^[1-9][0-9]*$ && /proc/$pid/exe -ef $BIN ]] || die 'Running agent executable does not match this installation'
fi
CHANGED=1
systemctl stop "$SERVICE" 2>/dev/null || true
if ((RESET_STATE)); then
 STATE_BACKUP="$STATE_DIR/state.db.before-reconfigure-$(date +%Y%m%d%H%M%S)-$$"
 mv -- "$STATE_DIR/state.db" "$STATE_BACKUP"
 log 'Connection settings changed; previous accounting state archived for recovery.'
fi
install -m 755 "$WORK/agent" "$BIN"
if ((!UPGRADE_EXISTING)); then
printf 'NEKOPASS_SERVER=%s\nNEKOPASS_NODE_TOKEN=%s\n' "$SERVER" "$TOKEN" > "$WORK/agent.env"
install -m 600 "$WORK/agent.env" "$ENV_FILE"
cat > "$WORK/agent.service" <<UNIT
[Unit]
Description=Nekopass TCP forwarding agent
After=network-online.target
Wants=network-online.target
ConditionPathExists=$ENV_FILE

[Service]
Type=simple
User=$SERVICE
Group=$SERVICE
EnvironmentFile=$ENV_FILE
ExecStart=$BIN -state $STATE_DIR/state.db
Restart=on-failure
RestartSec=3
TimeoutStopSec=30
StateDirectory=$SERVICE
StateDirectoryMode=0700
UMask=0077
NoNewPrivileges=true
AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_BIND_SERVICE CAP_NET_RAW
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
UNIT
install -m 644 "$WORK/agent.service" "$UNIT"
fi
install -m 755 "$WORK/nekopass-update" "$UPDATER"
if [[ -n $SOURCE_COMMIT ]]; then
 printf '%s\n' "$DOWNLOAD_BASE" > "$WORK/source-base"
 install -m 644 "$WORK/source-base" "$SOURCE_FILE"
fi
cat > "$WORK/update.service" <<UNIT
[Unit]
Description=Nekopass Agent release updater
[Service]
Type=oneshot
ExecStart=$UPDATER --service $SERVICE --request
TimeoutStartSec=600
UMask=0077
NoNewPrivileges=true
PrivateTmp=true
ProtectHome=true
ProtectSystem=strict
ReadWritePaths=$(dirname "$(dirname "$BIN")") $STATE_DIR /run/lock
UNIT
cat > "$WORK/update.path" <<UNIT
[Unit]
Description=Watch Nekopass Agent update requests
[Path]
PathExists=$STATE_DIR/update-request.json
$(if [[ -n $SOURCE_COMMIT ]]; then printf 'PathExists=%s/update-request.active\n' "$STATE_DIR"; fi)
Unit=$SERVICE-update.service
[Install]
WantedBy=multi-user.target
UNIT
install -m 644 "$WORK/update.service" "/etc/systemd/system/$SERVICE-update.service"
install -m 644 "$WORK/update.path" "/etc/systemd/system/$SERVICE-update.path"
systemctl daemon-reload
systemctl enable --now "$SERVICE-update.path" >/dev/null
if ((!NO_START && (!UPGRADE_EXISTING || WAS_ACTIVE))); then
 if ((!UPGRADE_EXISTING)); then systemctl enable "$SERVICE" >/dev/null; fi
 STARTED_AT=$(date '+%Y-%m-%d %H:%M:%S')
 systemctl restart "$SERVICE"
 sleep 2
 systemctl is-active --quiet "$SERVICE" || die 'Agent failed to start; previous installation will be restored'
 if [[ -n $SOURCE_COMMIT ]]; then
  pid=$(systemctl show "$SERVICE" -p MainPID --value)
  [[ $pid =~ ^[1-9][0-9]*$ && /proc/$pid/exe -ef $BIN ]] || die 'Running agent does not match the installed source binary'
 fi
fi
# ---- BEGIN web terminal helper ----
# Administrators open root terminals from the panel through a separate root
# helper that systemd starts for each connection to its socket. It accepts
# only tickets signed by the panel key pinned here, so the Agent stays
# unprivileged. The Agent's sandbox (ProtectSystem=strict) mounts /run
# read-only, which does not prevent connecting to a socket; the socket's
# group gives the Agent access. Everything here only warns on failure.
TERMINAL_SOCKET_UNIT="/etc/systemd/system/$SERVICE-terminal.socket"
TERMINAL_SERVICE_UNIT="/etc/systemd/system/$SERVICE-terminal@.service"
TERMINAL_KEY="$CONFIG_DIR/terminal.pub"
terminal_panel_url() {
 # The panel that issues tickets: a WebSocket control endpoint (installed
 # with the panel URL), else the panel's own download base, else --panel-url.
 python3 - "$SERVER" "$DOWNLOAD_BASE" "$PANEL_URL" <<'PY'
import sys,urllib.parse
server,base,legacy=sys.argv[1:4]
candidates=[]
if server.startswith('wss://'):candidates.append('https://'+server[len('wss://'):])
if base.rstrip('/').endswith('/downloads/ny123'):candidates.append(base.rstrip('/')[:-len('/downloads/ny123')])
if legacy:candidates.append(legacy)
for raw in candidates:
 raw=raw.rstrip('/')
 try:u=urllib.parse.urlsplit(raw);u.port
 except ValueError:continue
 if u.scheme=='https' and u.hostname and not u.username and not u.password and not u.query and not u.fragment and not any(c in raw for c in '\r\n\0 '+chr(92)):
  print(raw);break
PY
}
install_terminal() {
 local panel usage target
 usage=$("$BIN" -h 2>&1 || true)
 if [[ $usage != *-terminal-helper* ]]; then log 'This Agent build has no web terminal helper; terminal not enabled.'; return 0; fi
 for target in "$TERMINAL_SOCKET_UNIT" "$TERMINAL_SERVICE_UNIT" "$TERMINAL_KEY"; do
  [[ ! -L $target ]] || { log "Warning: refusing symlink $target; web terminal not enabled."; return 0; }
 done
 panel=$(terminal_panel_url) || panel=''
 if [[ -z $panel ]]; then
  log 'Warning: no HTTPS panel URL to fetch the terminal key from (install with the panel URL); web terminal not enabled.'
  return 0
 fi
 if ! curl --fail --silent --show-error --location --proto '=https' --proto-redir '=https' --tlsv1.2 --connect-timeout 15 --max-time 60 --retry 2 \
   "$panel/api/v1/agent/terminal-key" -o "$WORK/terminal.pub"; then
  log "Warning: could not fetch the terminal key from $panel; web terminal not enabled."
  return 0
 fi
 if ! python3 - "$WORK/terminal.pub" <<'PY'
import base64,binascii,sys
raw=open(sys.argv[1],'rb').read()
try:key=base64.b64decode(raw.strip(),validate=True) if len(raw)<200 else b''
except (binascii.Error,ValueError):key=b''
if len(key)!=32:sys.exit(1)
open(sys.argv[1],'w').write(base64.b64encode(key).decode()+'\n')
PY
 then
  log 'Warning: the panel returned an invalid terminal key; web terminal not enabled.'
  return 0
 fi
 cat > "$WORK/terminal.socket" <<UNIT || return 1
[Unit]
Description=Nekopass web terminal helper socket ($SERVICE)

[Socket]
ListenStream=/run/$SERVICE-terminal.sock
SocketUser=root
SocketGroup=$SERVICE
SocketMode=0660
Accept=yes
MaxConnections=4
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
UNIT
 cat > "$WORK/terminal@.service" <<UNIT || return 1
[Unit]
Description=Nekopass web terminal session ($SERVICE)
CollectMode=inactive-or-failed

[Service]
User=root
ExecStart=$BIN -terminal-helper -service $SERVICE -terminal-key $TERMINAL_KEY
StandardInput=socket
StandardOutput=socket
StandardError=journal
KillMode=control-group
RuntimeMaxSec=12h 5min
UNIT
 local socket_changed=1
 if [[ -f $TERMINAL_SOCKET_UNIT ]] && cmp -s "$WORK/terminal.socket" "$TERMINAL_SOCKET_UNIT"; then socket_changed=0; fi
 install -m 644 "$WORK/terminal.pub" "$TERMINAL_KEY" || return 1
 install -m 644 "$WORK/terminal.socket" "$TERMINAL_SOCKET_UNIT" || return 1
 install -m 644 "$WORK/terminal@.service" "$TERMINAL_SERVICE_UNIT" || return 1
 systemctl daemon-reload || return 1
 systemctl enable "$SERVICE-terminal.socket" >/dev/null 2>&1 || return 1
 if ((socket_changed)) && systemctl is-active --quiet "$SERVICE-terminal.socket"; then
  systemctl restart "$SERVICE-terminal.socket" || return 1
 else
  systemctl start "$SERVICE-terminal.socket" || return 1
 fi
 log "Web terminal enabled; tickets are verified with the key of $panel."
}
remove_terminal() {
 if [[ -e $TERMINAL_SOCKET_UNIT || -e $TERMINAL_SERVICE_UNIT || -e $TERMINAL_KEY ]]; then
  systemctl disable --now "$SERVICE-terminal.socket" >/dev/null 2>&1 || true
  systemctl stop "$SERVICE-terminal@*.service" >/dev/null 2>&1 || true
  # The Agent reports a terminal while this socket exists.
  rm -f -- "$TERMINAL_SOCKET_UNIT" "$TERMINAL_SERVICE_UNIT" "$TERMINAL_KEY" "/run/$SERVICE-terminal.sock"
  systemctl daemon-reload || true
  log 'Web terminal helper removed (--no-terminal).'
 fi
}
if ((NO_TERMINAL)); then remove_terminal
elif ! install_terminal; then log 'Warning: web terminal not enabled; the Agent works without it.'
fi
# ---- END web terminal helper ----
if [[ -f "$WORK/nekopassctl" ]]; then
 bash -n "$WORK/nekopassctl"
 install -d -m 755 /usr/local/bin
 install -m 755 "$WORK/nekopassctl" /usr/local/bin/nekopassctl
 log 'Service menu installed. Run: nekopassctl'
fi
CHANGED=0
# A running service can still be refused by the panel (wrong token, endpoint
# or firewall). Wait briefly for the Agent to report a session; never fail here.
# Source builds log the session; older release binaries do not.
if [[ -n ${STARTED_AT:-} && -n $SOURCE_COMMIT ]] && command -v journalctl >/dev/null 2>&1; then
 CONNECTED=0
 for _ in $(seq 1 15); do
  AGENT_LOG=$(journalctl -u "$SERVICE" --since "$STARTED_AT" -o cat --no-pager 2>/dev/null || true)
  if [[ $AGENT_LOG == *'control session established'* ]]; then CONNECTED=1; break; fi
  sleep 1
 done
 if ((CONNECTED)); then log 'Agent connected to the panel.'
 else
  log 'Warning: the Agent has not confirmed a panel connection yet. Recent log:'
  journalctl -u "$SERVICE" --since "$STARTED_AT" -n 10 -o cat --no-pager 2>/dev/null || true
 fi
fi
log "Installed $VERSION. Configuration: $ENV_FILE"
log "State preserved at $STATE_DIR. Check: journalctl -u $SERVICE -n 50 --no-pager"
if ((NO_START || (UPGRADE_EXISTING && !WAS_ACTIVE))); then log "Service is stopped. Start with: systemctl start $SERVICE"; else log 'Service running. Confirm the node is online and synchronized in the panel.'; fi
