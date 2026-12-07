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
# -u: the panel URL nodes connect through (URL_SERVER) and download from.
URL=''; URL_SERVER=''; CONNECT_HOST=''; BASE_GIVEN=0
DOWNLOAD_BASE='https://github.com/hajidishu/nekopass/releases/download'
VERSION='v0.20.4'; ARCH='auto'; BINARY_URL=''
SOURCE_COMMIT=''
if [[ -n $SOURCE_COMMIT ]]; then VERSION=$SOURCE_COMMIT; DOWNLOAD_BASE=''; fi
SERVICE='nekopass-agent'
UPGRADE_EXISTING=0
NO_TERMINAL=0
NO_START=0; DRY_RUN=0; RELOCATE=0; WORK=''; CHANGED=0; WAS_ACTIVE=0; WAS_ENABLED=0; STATE_BACKUP=''; RESET_STATE=0; RESET_MARKER=''
# auto: switch the kernel clock source to the TSC only when this host can
# safely use it; off: never touch the boot loader; force: write it anyway.
TUNE_CLOCK=auto
usage() {
 if [[ -n $SOURCE_COMMIT ]]; then
  cat <<HELP
Install a Nekopass agent built from hop9527/ny123 commit $SOURCE_COMMIT.
Run as root; copy the commands from the panel's node management page.

New node, connecting through the panel URL:
  bash <(curl -fsSL https://panel.example.com/install.sh) -t NODE_TOKEN -u https://panel.example.com
Existing node, preserving its configuration and state:
  bash <(curl -fsSL https://panel.example.com/install.sh) --upgrade-existing -u https://panel.example.com
Existing node, moving the executable to the fastn3 path (service name unchanged):
  bash <(curl -fsSL https://panel.example.com/install.sh) --relocate

  -u, --url URL            Panel URL https://host[:port][/path]. The node connects
                           through it (WebSocket) and downloads from URL/downloads/ny123.
  -t, --token TOKEN        Node token from the panel
      --connect-host HOST  Hostname or IP that ingress nodes use to reach this server
                           (exit servers); kept on later installs unless replaced

A direct control port also works (the panel can advertise one later):
  bash install-agent.sh --server https://control.example.com:9443 --token-file /root/node.token --download-base https://panel.example.com/downloads/ny123
With --upgrade-existing, -u or --download-base only selects the download source.
--relocate moves /opt/nekopass/bin/nekopass-agent to /opt/fastn3/bin/fastn3 so the
process shows as fastn3; the unit name, user, configuration and state stay.
For a named instance add --service-name nekopass-agent-NAME.
Add --no-terminal to skip (or remove) the root web terminal helper.
HELP
  return
 fi
 cat <<'HELP'
Nekopass Agent installer (Linux + systemd, run as root)

Through the panel URL (with a build that supports it; the panel's own
command installs one):
  bash install-agent.sh -t NODE_TOKEN -u https://panel.example.com -d https://mirror.example.com/releases -v VERSION

Direct mode:
  bash install-agent.sh -s https://panel.example.com:9443 -t NODE_TOKEN \
    -d https://github.com/hajidishu/nekopass/releases/download -v v0.20.4

Legacy installation credential (compatibility only):
  bash install-agent.sh -p https://panel.example.com -i INSTALL_TOKEN

  -u, --url URL                Panel URL https://host[:port][/path]: connect through it
                               (wss://; http:// gives ws:// for test panels). Needs -d
                               with a build that connects through a panel URL
  -s, --server URL             https://host:port for public TLS; http://host:port for test h2c;
                               wss://host[:port][/path] through a panel URL
  -t, --token TOKEN            Node token, never a global management API key
      --token-file PATH       Read node token from a file
      --connect-host HOST     Hostname or IP that ingress nodes use to reach this server
  -p, --panel-url URL          Legacy install-token API root; unused with --server/--token
  -i, --install-token TOKEN    One-time node-specific installation credential
  -d, --download-base URL      HTTPS release directory
  -v, --version VERSION        Release directory name; default v0.20.4
  -a, --arch ARCH              auto, amd64 or arm64
      --binary-url URL        Override architecture binary download URL
      --service-name NAME     Default nekopass-agent; isolated suffix allowed
  --upgrade-existing      Migrate an installed node to this source distribution;
                          preserve its credentials, identity, state and service unit
  --relocate              Move an installed agent to /opt/fastn3/bin/fastn3 (or
                          /opt/fastn3-NAME) so ps/top show fastn3; the unit name,
                          user, configuration and state are preserved; rollback on failure
      --no-start              Install files only; do not enable/start the service
      --no-terminal           Do not install the root web terminal helper; remove it if present
      --tune-clock MODE       Kernel clock source: auto (default) switches to the TSC
                              only on hosts that can trust it, force writes it anyway,
                              off never touches the boot loader. Applies after a reboot;
                              the installer itself never reboots.
      --dry-run               Print non-secret plan; no downloads or changes
  -h, --help                  Show this help

New hosts install normally; existing services overwrite the binary and agent.env.
Supplied --url/--server/--token/--connect-host values replace old connection settings.
Local accounting state is retained when using the same credentials (with --url, the same
token). No bandwidth/port/resource flags are needed:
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
  -u|--url) need_value "$@"; URL=$2; shift 2;;
  -s|--server) need_value "$@"; SERVER=$2; shift 2;;
  -t|--token) need_value "$@"; TOKEN=$2; shift 2;;
  --token-file) need_value "$@"; TOKEN_FILE=$2; shift 2;;
  --connect-host) need_value "$@"; CONNECT_HOST=$2; shift 2;;
  -p|--panel-url) need_value "$@"; PANEL_URL=${2%/}; shift 2;;
  -i|--install-token) need_value "$@"; INSTALL_TOKEN=$2; shift 2;;
  -d|--download-base) need_value "$@"; DOWNLOAD_BASE=${2%/}; BASE_GIVEN=1; shift 2;;
  -v|--version) need_value "$@"; VERSION=$2; shift 2;;
  -a|--arch) need_value "$@"; ARCH=$2; shift 2;;
  --binary-url) need_value "$@"; BINARY_URL=$2; shift 2;;
  --service-name) need_value "$@"; SERVICE=$2; shift 2;;
  --upgrade-existing) UPGRADE_EXISTING=1; shift;;
  --relocate) RELOCATE=1; shift;;
  --upgrade) shift;; # Compatibility with old copied commands; installation is automatic.
  --no-start) NO_START=1; shift;;
  --no-terminal) NO_TERMINAL=1; shift;;
  --tune-clock) need_value "$@"; TUNE_CLOCK=$2; shift 2;;
  --tune-clock=*) TUNE_CLOCK=${1#*=}; shift;;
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
 [[ -n $SOURCE_COMMIT && -z $SERVER$TOKEN$TOKEN_FILE$PANEL_URL$INSTALL_TOKEN$CONNECT_HOST && $NO_START == 0 ]] || die '--upgrade-existing uses only the installed configuration'
fi
# valid_host HOST: a DNS name or an IP address (IPv6 without brackets).
valid_host() {
 local host=$1 label labels
 if [[ $host == *:* ]]; then
  [[ $host =~ ^[0-9A-Fa-f:.]{2,45}$ && $host == *:*:* ]]
  return
 fi
 [[ ${#host} -le 253 && $host =~ ^[A-Za-z0-9.-]+$ ]] || return 1
 IFS=. read -r -a labels <<< "${host%.}"
 ((${#labels[@]})) || return 1
 for label in "${labels[@]}"; do
  [[ $label =~ ^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$ ]] || return 1
 done
}
# panel_url URL: accept a panel URL http(s)://host[:port][/path] and set URL
# to it without trailing slashes and URL_SERVER to its WebSocket control
# endpoint ws(s)://host[:port][/path]. No user, query or fragment.
panel_url() {
 local pattern='^(https?)://(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+)(:([0-9]{1,5}))?((/[A-Za-z0-9._~-]*)*)$'
 # Scheme and host are case-insensitive: use them in lower case, as the panel
 # does. The path is kept as given.
 local raw=$1 scheme_part=${1%%://*}
 [[ $raw == *://* ]] && raw="${scheme_part,,}://${raw#*://}"
 [[ $raw =~ $pattern ]] || return 1
 local scheme=${BASH_REMATCH[1]} host=${BASH_REMATCH[2],,} port=${BASH_REMATCH[4]} path=${BASH_REMATCH[5]} bare
 bare=${host#[}; bare=${bare%]}
 valid_host "$bare" || return 1
 if [[ $host == \[* ]]; then [[ $bare == *:* ]] || return 1; fi
 if [[ -n $port ]]; then ((10#$port >= 1 && 10#$port <= 65535)) || return 1; fi
 while [[ $path == */ ]]; do path=${path%/}; done
 if [[ -n $path && ( $path/ == *//* || $path/ == */./* || $path/ == */../* ) ]]; then return 1; fi
 URL="$scheme://$host${port:+:$port}$path"
 URL_SERVER="ws${scheme#http}://$host${port:+:$port}$path"
}
if [[ -n $URL ]]; then
 [[ -z $SERVER$PANEL_URL$INSTALL_TOKEN ]] || die '--url replaces --server, --panel-url and --install-token'
 panel_url "$URL" || die 'Invalid --url: use https://panel.example.com[:port][/path] (http:// only for test panels)'
 # --upgrade-existing keeps the installed connection; -u then only selects
 # where to download from.
 if ((!UPGRADE_EXISTING)); then SERVER=$URL_SERVER; fi
 # Downloads need HTTPS: a plain-HTTP test panel needs --download-base.
 # Only a source-built installer matches the panel's own downloads; the
 # default release cannot connect through a panel URL.
 if ((!BASE_GIVEN)) && [[ $URL == https://* && -n $SOURCE_COMMIT ]]; then DOWNLOAD_BASE="$URL/downloads/ny123"; fi
 [[ -n $SOURCE_COMMIT$BINARY_URL ]] || ((BASE_GIVEN)) || die '--url needs --download-base with a build that connects through a panel URL; copy the command from the panel instead'
 [[ -n $DOWNLOAD_BASE$BINARY_URL ]] || ((UPGRADE_EXISTING)) || die 'A plain-HTTP --url needs --download-base https://... for the downloads'
fi
if [[ -n $CONNECT_HOST ]]; then
 CONNECT_HOST=${CONNECT_HOST#[}; CONNECT_HOST=${CONNECT_HOST%]}
 valid_host "$CONNECT_HOST" || die 'Invalid --connect-host: use a hostname or IP address, without scheme or port'
fi
# The web terminal runs through the Agent: stopping the Agent ends the session
# and kills this script midway, possibly leaving the Agent stopped.
if [[ ${NEKOPASS_WEB_TERMINAL:-} == 1 ]] && ((!DRY_RUN)); then
 die 'Do not run the installer in the panel web terminal: it restarts the Agent, which ends this session. Use SSH, or the panel upgrade button for upgrades.'
fi
case "$(uname -m)" in x86_64|amd64) MACHINE=amd64;; aarch64|arm64) MACHINE=arm64;; *) die 'Only Linux amd64/arm64 are supported';; esac
[[ "$(uname -s)" == Linux ]] || die 'Linux is required'
[[ "$ARCH" != auto ]] || ARCH=$MACHINE
# The service unit, user, configuration and state keep the nekopass-agent
# name: only the executable moved, so a relocated node keeps its identity,
# accounting and credentials. The binary basename is what ps/top display.
if [[ "$SERVICE" == nekopass-agent ]]; then
 INSTANCE=fastn3; CONFIG_DIR=/etc/nekopass
else
 INSTANCE="fastn3-${SERVICE#nekopass-agent-}"; CONFIG_DIR="/etc/$SERVICE"
fi
BIN="/opt/$INSTANCE/bin/fastn3"
# Where the previous installer kept the agent: the default service used
# /opt/nekopass, a named instance used /opt/<service>. The installed unit is
# the authority; these are the fallbacks when it cannot be read.
if [[ "$SERVICE" == nekopass-agent ]]; then
 LEGACY_BIN=/opt/nekopass/bin/nekopass-agent
else
 LEGACY_BIN="/opt/$SERVICE/bin/nekopass-agent"
fi
# Only this service's own directory is a candidate: a named instance must
# never be pointed at another installation's binary.
LEGACY_CANDIDATES=("$LEGACY_BIN")
ENV_FILE="$CONFIG_DIR/agent.env"; STATE_DIR="/var/lib/$SERVICE"; UNIT="/etc/systemd/system/$SERVICE.service"
# The web terminal helper is a second unit that starts the same binary with
# -terminal-helper. Every path that moves the executable must rewrite it too,
# or terminals on an upgraded or relocated node die with 203/EXEC.
TERMINAL_SOCKET_UNIT="/etc/systemd/system/$SERVICE-terminal.socket"
TERMINAL_SERVICE_UNIT="/etc/systemd/system/$SERVICE-terminal@.service"
TERMINAL_KEY="$CONFIG_DIR/terminal.pub"
# terminal_unit_exec is the ExecStart line the helper template must carry for
# the given binary; it is what a relocation or an upgrade writes back.
terminal_unit_exec() { printf 'ExecStart=%s -terminal-helper -service %s -terminal-key %s' "$1" "$SERVICE" "$TERMINAL_KEY"; }
# point_terminal_unit BIN rewrites the helper template to BIN when it exists.
# Returns 0 when there was nothing to change.
point_terminal_unit() {
 local bin=$1 line
 [[ -f $TERMINAL_SERVICE_UNIT ]] || return 0
 line=$(terminal_unit_exec "$bin")
 if grep -qxF "$line" "$TERMINAL_SERVICE_UNIT"; then return 0; fi
 sed -i "s|^ExecStart=.*|$line|" "$TERMINAL_SERVICE_UNIT"
}
UPDATER="$(dirname "$BIN")/nekopass-update"
SOURCE_FILE="$CONFIG_DIR/ny123-agent-source"
if [[ -n $SOURCE_COMMIT ]]; then UPDATER="$(dirname "$BIN")/ny123-agent-update"; fi
# legacy_binary: the executable the installed unit actually starts, else the
# first legacy path that exists. Prints nothing when neither is available.
legacy_binary() {
 local line exec_start path candidate
 if [[ -f $UNIT ]]; then
  while IFS= read -r line; do
   case $line in ExecStart=*) exec_start=${line#ExecStart=}; break;; esac
  done < "$UNIT"
  path=${exec_start%%[[:space:]]*}
  if [[ -n $path && $path == /* && -f $path && ! -L $path ]]; then printf '%s' "$path"; return 0; fi
 fi
 for candidate in "${LEGACY_CANDIDATES[@]}"; do
  if [[ -f $candidate && ! -L $candidate ]]; then printf '%s' "$candidate"; return 0; fi
 done
 return 1
}
if ((DRY_RUN)); then
 log "Dry run: architecture=$ARCH service=$SERVICE version=$VERSION"
 if [[ -n "$INSTALL_TOKEN" ]]; then log 'Configuration would be redeemed from the panel; no credential consumed.'; else log 'Direct installation; secrets are not displayed.'; fi
 if [[ -n $URL ]]; then
  if ((UPGRADE_EXISTING)); then log "Panel URL: $URL (the installed connection is kept)"; else log "Panel URL: $URL (control endpoint $URL_SERVER)"; fi
  if [[ $DOWNLOAD_BASE == "$URL/downloads/ny123" ]]; then log "Download base: $DOWNLOAD_BASE"; fi
 fi
 if [[ -n $CONNECT_HOST ]]; then log "Connect host: $CONNECT_HOST"; fi
 if ((RELOCATE)); then log "Relocation: the installed agent -> $BIN (service $SERVICE unchanged)"; fi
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
for target in "$(dirname "$BIN")" "$CONFIG_DIR" "$STATE_DIR" /etc/systemd/system; do
 [[ "$(realpath -m "$target")" == "$target" ]] || die "Refusing symlinked installation directory: $target"
done
for target in "$BIN" "$ENV_FILE" "$UNIT" "$UPDATER" "$SOURCE_FILE" "/etc/systemd/system/$SERVICE-update.service" "/etc/systemd/system/$SERVICE-update.path"; do [[ ! -L "$target" ]] || die "Refusing symlink: $target"; done
# A node installed before the fastn3 move still runs the legacy binary; the
# upgrade turns that installation into a relocated one.
EXISTING_BIN=$BIN
if [[ ! -f $EXISTING_BIN ]]; then EXISTING_BIN=$(legacy_binary) || EXISTING_BIN=''; fi
if ((UPGRADE_EXISTING)); then
 [[ -f $EXISTING_BIN && -f $ENV_FILE && -f $UNIT ]] || die 'Existing agent binary, unit and configuration are required'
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
  if [[ -n "$RESET_MARKER" ]]; then rm -f -- "$RESET_MARKER"; fi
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
# ---- BEGIN fastn3 relocation ----
# Move an installed agent to the fastn3 path without touching its unit name,
# user, configuration or state. The process name follows the binary basename,
# so this is what changes ps/top output. The legacy tree stays behind as a
# rollback copy and the service is restored if anything fails.
if ((RELOCATE)); then
 [[ -z $URL$SERVER$TOKEN$TOKEN_FILE$PANEL_URL$INSTALL_TOKEN$CONNECT_HOST$BINARY_URL ]] || die '--relocate uses only the installed configuration'
 if [[ -f $BIN ]]; then log "Already relocated: $BIN"; exit 0; fi
 LEGACY_BIN=$(legacy_binary) || die "No agent to relocate: $UNIT has no usable ExecStart and none of ${LEGACY_CANDIDATES[*]} exists"
 [[ -f $ENV_FILE && -f $UNIT ]] || die 'Existing agent configuration and unit are required'
 [[ $(systemctl show "$SERVICE.service" -p FragmentPath --value) == "$UNIT" ]] || die 'Service does not use the standard unit'
 [[ $(systemctl show "$SERVICE.service" -p User --value) == "$SERVICE" ]] || die 'Service user does not match the standard installation'
 LEGACY_DIR=$(dirname "$LEGACY_BIN")
 if [[ -f "$LEGACY_DIR/ny123-agent-update" ]]; then UPDATER="$(dirname "$BIN")/ny123-agent-update"; fi
 UPDATE_UNIT="/etc/systemd/system/$SERVICE-update.service"
 INSTALL_ROOT=$(dirname "$(dirname "$BIN")")
 WAS_ACTIVE=0
 if systemctl is-active --quiet "$SERVICE"; then WAS_ACTIVE=1; fi
 cp -p "$UNIT" "$WORK/relocate-unit"
 if [[ -f $UPDATE_UNIT ]]; then cp -p "$UPDATE_UNIT" "$WORK/relocate-update-unit"; fi
 # The terminal helper starts the same binary; moving the executable without
 # rewriting its template leaves every later terminal dying with 203/EXEC.
 if [[ -f $TERMINAL_SERVICE_UNIT ]]; then cp -p "$TERMINAL_SERVICE_UNIT" "$WORK/relocate-terminal-unit"; fi
 relocate_rollback() {
  systemctl stop "$SERVICE" >/dev/null 2>&1 || true
  rm -f -- "$BIN"
  cp -p "$WORK/relocate-unit" "$UNIT"
  if [[ -f "$WORK/relocate-update-unit" ]]; then cp -p "$WORK/relocate-update-unit" "$UPDATE_UNIT"; fi
  if [[ -f "$WORK/relocate-terminal-unit" ]]; then cp -p "$WORK/relocate-terminal-unit" "$TERMINAL_SERVICE_UNIT"; fi
  systemctl daemon-reload >/dev/null 2>&1 || true
  if ((WAS_ACTIVE)); then systemctl start "$SERVICE" >/dev/null 2>&1 || true; fi
  CHANGED=0
 }
 CHANGED=1
 log "Relocating $LEGACY_BIN -> $BIN"
 systemctl stop "$SERVICE" 2>/dev/null || true
 ok=0
 if install -d -m 755 "$(dirname "$BIN")" \
    && install -m 755 "$LEGACY_BIN" "$BIN" \
    && install -m 755 "$WORK/nekopass-update" "$UPDATER" \
    && sed -i "s|^ExecStart=.*|ExecStart=$BIN -state $STATE_DIR/state.db|" "$UNIT"; then ok=1; fi
 if ((ok)) && [[ -f $UPDATE_UNIT ]]; then
  sed -i -e "s|^ExecStart=.*|ExecStart=$UPDATER --service $SERVICE --request|" -e "s|^ReadWritePaths=.*|ReadWritePaths=$INSTALL_ROOT $STATE_DIR /run/lock|" "$UPDATE_UNIT" || ok=0
 fi
 if ((ok)) && ! point_terminal_unit "$BIN"; then ok=0; fi
 if ((ok)) && systemctl daemon-reload; then :; else ok=0; fi
 if ((ok)) && ((!NO_START)); then
  if systemctl start "$SERVICE"; then
   sleep 2
   if ! systemctl is-active --quiet "$SERVICE"; then ok=0
   else
    pid=$(systemctl show "$SERVICE" -p MainPID --value 2>/dev/null || true)
    if [[ ! $pid =~ ^[1-9][0-9]*$ || ! /proc/$pid/exe -ef $BIN ]]; then ok=0; fi
   fi
  else ok=0; fi
 fi
 if ((ok)); then
  CHANGED=0
  log "Relocated to $BIN. ps/top now show fastn3; the service is still $SERVICE."
  log "Rollback copy kept at $LEGACY_BIN; remove $LEGACY_DIR once confirmed."
  if ((NO_START)); then log "Service is stopped. Start with: systemctl start $SERVICE"; else log 'Service running. Confirm the node is online in the panel.'; fi
  exit 0
 fi
 relocate_rollback
 die 'Relocation failed; the previous installation was restored'
fi
# ---- END fastn3 relocation ----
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
# The connect host describes this machine: keep it unless replaced.
if [[ -z $CONNECT_HOST ]]; then
 OLD_CONNECT_HOST=$(read_env NEKOPASS_CONNECT_HOST)
 if valid_host "$OLD_CONNECT_HOST"; then CONNECT_HOST=$OLD_CONNECT_HOST; fi
fi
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
[[ -n $SERVER ]] || die 'Pass --url with the panel URL (or --server with a direct control endpoint)'
# Control endpoints: ws(s)://host[:port][/path] through a panel URL, or a
# direct gRPC port https://host:port (verified TLS) / http://host:port (h2c).
python3 - "$SERVER" <<'PY_CHECK_SERVER'
import sys,urllib.parse
raw=sys.argv[1]
if any(c in raw for c in '\r\n\0'):sys.exit('Invalid server endpoint')
v=urllib.parse.urlsplit(raw if '://' in raw else '//'+raw)
try:port=v.port
except ValueError:sys.exit('Invalid server port')
if v.scheme in ('ws','wss'):
 if not v.hostname or port==0 or v.netloc.endswith(':') or v.path.endswith('/') or any(c in raw for c in ' \\?#@'):sys.exit('Use wss://panel-host[:port][/path]')
elif v.scheme not in ('','http','https') or not v.hostname or not port or not 1<=port<=65535 or v.path not in ('','/') or v.query or v.fragment or v.username or v.password:sys.exit('Use https://host:port or http://host:port')
PY_CHECK_SERVER
[[ "$VERSION" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ && "$VERSION" != *..* ]] || die 'Invalid release version'
if [[ -z "$BINARY_URL" ]]; then
 [[ -n "$DOWNLOAD_BASE" ]] || die 'Configure --download-base or the panel download settings'
 check_url "$DOWNLOAD_BASE"
 [[ "$DOWNLOAD_BASE" != *YOUR-OSS.example.com* ]] || die 'Configure a real download URL via --download-base or panel settings'
fi
# A different key/controller must not use cached policies or accounting from
# the previous connection. Archive its state and let the controller restore it.
# With --url the token identifies the node, so re-installing with the same
# token keeps the state; a --server endpoint must keep its host and port.
if [[ -f "$STATE_DIR/state.db" ]]; then
 if [[ -z "$OLD_TOKEN" || "$TOKEN" != "$OLD_TOKEN" ]]; then RESET_STATE=1
 elif [[ -z $URL && "$SERVER" != "$OLD_SERVER" ]]; then
  if ! python3 - "$OLD_SERVER" "$SERVER" <<'PY_COMPARE_ENDPOINTS'
import sys,urllib.parse
def authority(raw):
 u=urllib.parse.urlsplit(raw if '://' in raw else '//'+raw)
 try:port=u.port
 except ValueError:port=None
 return (u.hostname,port or {'ws':80,'wss':443}.get(u.scheme))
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
 [[ $pid =~ ^[1-9][0-9]*$ && /proc/$pid/exe -ef $EXISTING_BIN ]] || die 'Running agent executable does not match this installation'
fi
CHANGED=1
systemctl stop "$SERVICE" 2>/dev/null || true
if ((RESET_STATE)) && [[ -n $URL && -n $SOURCE_COMMIT ]]; then
 # A new connect command: the Agent archives and empties its accounting at
 # its next start and keeps its instance, so that the panel gives this
 # machine back the server it joined before. The Agent owns this directory:
 # nothing in it is followed, and an untouched copy of the state is kept
 # until the installation succeeds, for the rollback.
 [[ -f $STATE_DIR/state.db && ! -L $STATE_DIR/state.db ]] || die "Refusing non-regular state file: $STATE_DIR/state.db"
 copy=$(mktemp "$STATE_DIR/state.db.before-install-XXXXXXXX")
 if ! cp -p -- "$STATE_DIR/state.db" "$copy"; then rm -f -- "$copy"; die 'Could not copy the state for the rollback; nothing was changed'; fi
 # Only a complete copy may replace state.db in a rollback.
 STATE_BACKUP=$copy
 RESET_MARKER="$STATE_DIR/state.db.reset"
 rm -f -- "$RESET_MARKER"
 (set -C; : > "$RESET_MARKER")
 log 'New token: the Agent archives its accounting state at start and restores it from the panel.'
elif ((RESET_STATE)); then
 STATE_BACKUP="$STATE_DIR/state.db.before-reconfigure-$(date +%Y%m%d%H%M%S)-$$"
 mv -- "$STATE_DIR/state.db" "$STATE_BACKUP"
 log 'Connection settings changed; previous accounting state archived for recovery.'
fi
install -m 755 "$WORK/agent" "$BIN"
# The unit still points at the legacy path after a relocation; only the
# ExecStart line changes, every sandbox directive is kept as it was. A fresh
# installation has no unit yet: the block below writes one.
if [[ -f $UNIT ]] && ! grep -q "^ExecStart=$BIN " "$UNIT"; then
 sed -i "s|^ExecStart=.*|ExecStart=$BIN -state $STATE_DIR/state.db|" "$UNIT"
fi
# Same binary, second unit: an upgrade that changes the path must carry the
# terminal helper along or every terminal dies with 203/EXEC.
point_terminal_unit "$BIN" || log 'Warning: could not update the web terminal helper unit.'
if ((!UPGRADE_EXISTING)); then
{
 printf 'NEKOPASS_SERVER=%s\nNEKOPASS_NODE_TOKEN=%s\n' "$SERVER" "$TOKEN"
 if [[ -n $CONNECT_HOST ]]; then printf 'NEKOPASS_CONNECT_HOST=%s\n' "$CONNECT_HOST"; fi
} > "$WORK/agent.env"
install -m 600 "$WORK/agent.env" "$ENV_FILE"
# gomaxprocs_value: how many Ps this host should run with, or nothing.
# The Go runtime defaults to one per logical CPU. The relay is I/O bound, so
# that leaves the kernel's network softirq path, the page cache and every
# other process competing with a P for each core. Measured on a 16-vCPU exit
# node carrying ~1.2万 connections, three 60 s samples on the same host:
# GOMAXPROCS=12 used 18.5% CPU, the default 16 used 38.9%, and 4 used 34.6%,
# with zero socket drops in all three. Leaving a quarter of the CPUs to the
# kernel and everything else wins; going further starves the relay.
# Small hosts keep the default: below 8 CPUs the difference is noise.
gomaxprocs_value() {
 local logical want
 logical=$(nproc 2>/dev/null) || return 1
 [[ $logical =~ ^[0-9]+$ ]] || return 1
 ((logical >= 8)) || return 1
 want=$((logical * 3 / 4))
 ((want >= 4 && want < logical)) || return 1
 printf '%d' "$want"
}
GOMAXPROCS_LINE=''
if GOMAXPROCS_VALUE=$(gomaxprocs_value); then
 GOMAXPROCS_LINE="Environment=GOMAXPROCS=$GOMAXPROCS_VALUE"
fi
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
$GOMAXPROCS_LINE
StateDirectory=$SERVICE
StateDirectoryMode=0700
UMask=0077
NoNewPrivileges=true
AmbientCapabilities=CAP_NET_BIND_SERVICE CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_BIND_SERVICE CAP_NET_RAW
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
UNIT
install -m 644 "$WORK/agent.service" "$UNIT"
fi
install -m 755 "$WORK/nekopass-update" "$UPDATER"
UPDATE_UNIT="/etc/systemd/system/$SERVICE-update.service"
if [[ -f $UPDATE_UNIT ]] && ! grep -q "^ExecStart=$UPDATER " "$UPDATE_UNIT"; then
 sed -i -e "s|^ExecStart=.*|ExecStart=$UPDATER --service $SERVICE --request|" \
        -e "s|^ReadWritePaths=.*|ReadWritePaths=$(dirname "$(dirname "$BIN")") $STATE_DIR /run/lock|" "$UPDATE_UNIT"
fi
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
# The unit paths and TERMINAL_KEY are defined with the other paths above, so
# a relocation or upgrade can rewrite them before this block runs.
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
# ---- BEGIN clocksource tuning ----
# A host whose TSC the kernel demotes to acpi_pm makes every clock read cost
# microseconds, and the relay pays that per datagram: CPU burns and the UDP
# receive buffer overflows. Going back needs a boot-loader change, so this only
# prepares it. Nothing here reboots the machine or touches the running kernel,
# and every failure is a warning: the Agent works either way.
tune_clocksource() {
 local mode=$1 current available flags demoted=0 args='clocksource=tsc tsc=reliable'
 if [[ $mode == off ]]; then log 'Clock source tuning disabled (--tune-clock=off).'; return 0; fi
 if [[ ! -r /sys/devices/system/clocksource/clocksource0/current_clocksource ]]; then return 0; fi
 current=$(cat /sys/devices/system/clocksource/clocksource0/current_clocksource 2>/dev/null) || return 0
 if [[ -z $current ]]; then return 0; fi
 if [[ $current == tsc ]]; then log 'Kernel clock source is already tsc.'; return 0; fi
 available=$(cat /sys/devices/system/clocksource/clocksource0/available_clocksource 2>/dev/null) || available=''
 flags=$(grep -m1 '^flags' /proc/cpuinfo 2>/dev/null) || flags=''
 # A TSC the kernel demoted at runtime disappears from the available list, so
 # "no tsc listed" plus a tsc-capable CPU is the case that actually needs the
 # boot parameter - and the case where overriding it is a real tradeoff.
 if [[ $available != *tsc* && $flags == *tsc* && $flags == *constant_tsc* ]]; then demoted=1; fi
 if [[ $mode != force ]]; then
  if ((demoted)); then
   log "Clock source is $current; the kernel dropped tsc from the usable list on this host."
   log '  Going back means trusting a TSC the watchdog distrusted: clocks may drift'
   log '  instead of being slow. To accept that: --tune-clock=force, then reboot.'
   return 0
  fi
  if [[ $available != *tsc* ]]; then
   log "Clock source is $current; this kernel offers no tsc, so it is left alone."
   return 0
  fi
  if [[ $flags != *constant_tsc* ]]; then
   log "Clock source is $current; the CPU has no constant_tsc, so its TSC is not trusted."
   return 0
  fi
  if { dmesg 2>/dev/null || journalctl -k --no-pager 2>/dev/null || true; } | grep -q 'Marking TSC unstable'; then
   log "Clock source is $current and this kernel already marked the TSC unstable."
   log '  Not overriding it. To override anyway: --tune-clock=force, then reboot.'
   return 0
  fi
 fi
 if [[ -f /etc/default/grub ]]; then
  if grep -q 'clocksource=tsc' /etc/default/grub 2>/dev/null; then
   log 'The boot loader already asks for clocksource=tsc; it applies at the next reboot.'
   return 0
  fi
  if ! grep -q '^GRUB_CMDLINE_LINUX=' /etc/default/grub 2>/dev/null; then
   log 'Warning: /etc/default/grub has no GRUB_CMDLINE_LINUX; add clocksource=tsc tsc=reliable by hand.'
   return 0
  fi
  cp -a /etc/default/grub /etc/default/grub.nekopass.bak 2>/dev/null || true
  sed -i 's|^GRUB_CMDLINE_LINUX="\(.*\)"$|GRUB_CMDLINE_LINUX="\1 clocksource=tsc tsc=reliable"|' /etc/default/grub 2>/dev/null || true
  if command -v update-grub >/dev/null 2>&1 && update-grub >/dev/null 2>&1; then
   log 'Kernel clock source set to tsc; it applies at the next reboot.'
  else
   log 'Warning: wrote /etc/default/grub but could not run update-grub; run it by hand.'
  fi
  return 0
 fi
 if command -v grubby >/dev/null 2>&1; then
  if grubby --update-kernel=ALL --args="$args" >/dev/null 2>&1; then
   log 'Kernel clock source set to tsc; it applies at the next reboot.'
  else
   log "Warning: grubby could not add '$args'; set it by hand."
  fi
  return 0
 fi
 log "Clock source is $current and this boot loader is not handled automatically."
 log "  Add '$args' to the kernel command line and reboot."
}
case "$TUNE_CLOCK" in
 auto|force|off) ;;
 *) log "Warning: unknown --tune-clock value '$TUNE_CLOCK'; using auto."; TUNE_CLOCK=auto;;
esac
tune_clocksource "$TUNE_CLOCK"
# ---- END clocksource tuning ----
CHANGED=0
# The Agent archives the previous state itself; the copy kept for a
# rollback is no longer needed.
if [[ -n $RESET_MARKER && -n $STATE_BACKUP ]]; then rm -f -- "$STATE_BACKUP"; fi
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
