package control

import (
	"net/http"
	"regexp"
)

// uninstallServicePattern matches the service names the installer accepts, so
// a named instance can be removed without touching the default installation.
var uninstallServicePattern = regexp.MustCompile(`^nekopass-agent(-[a-z0-9]{1,16})?$`)

// uninstallCommand is the one-line command an administrator runs as root on a
// node server to remove the Agent this panel installed there.
func uninstallCommand(panel, service string) string {
	command := "bash <(curl -fsSL " + shellQuote(panel+"/uninstall.sh") + ")"
	if service != "" && service != defaultAgentService {
		command += " --service-name " + shellQuote(service)
	}
	return command
}

// defaultAgentService is the unit and user name the installer uses unless a
// named instance is requested.
const defaultAgentService = "nekopass-agent"

// uninstallScript serves the Agent uninstaller. It is embedded in the panel
// rather than published with each commit: removing an installation must work
// on every panel build, including ones that cannot serve /install.sh.
func uninstallScript(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(uninstallScriptBody))
}

// uninstallScriptBody removes everything the installer created for one service
// instance: units, runtime files, configuration, state, programs and the
// service user. It only touches paths derived from the service name.
const uninstallScriptBody = `#!/usr/bin/env bash
# Nekopass Agent uninstaller (Linux + systemd, run as root).
# Removes the service, its units, configuration, state, programs and user.
set -Eeuo pipefail
umask 077

SERVICE=nekopass-agent
DRY_RUN=0
FOUND=0
FAILED=0

usage() {
 cat <<'HELP'
Remove a Nekopass Agent installed by this panel (Linux + systemd, run as root).

  bash <(curl -fsSL 'https://panel.example.com/uninstall.sh')

  --service-name NAME   Service instance to remove. Default nekopass-agent;
                        a named instance is nekopass-agent-<suffix>.
  --dry-run             Print what would be removed; change nothing.
  -h, --help            Show this help.

Removes the systemd units (agent, updater, web terminal), /etc/<service>,
/var/lib/<service>, the program directory under /opt, /usr/local/bin/nekopassctl
for the default instance, and the service user. Later the panel shows the
server offline; delete its leftover record in the node's server list.
HELP
}

die() { printf '[nekopass] ERROR: %s\n' "$*" >&2; exit 1; }
log() { printf '[nekopass] %s\n' "$*"; }

while (($#)); do
 case "$1" in
  -h|--help) usage; exit 0;;
  --service-name) [[ $# -ge 2 && -n $2 ]] || die 'Missing value for --service-name'; SERVICE=$2; shift 2;;
  --service-name=*) SERVICE=${1#*=}; shift;;
  --dry-run) DRY_RUN=1; shift;;
  *) die "Unknown option: $1 (use --help)";;
 esac
done
[[ "$SERVICE" =~ ^nekopass-agent(-[a-z0-9]{1,16})?$ ]] || die 'Invalid service name'

# Paths follow the installer: the default instance keeps its programs in
# /opt/fastn3 (legacy installs used /opt/nekopass), a named instance keeps
# them in /opt/fastn3-<suffix> (legacy /opt/<service>).
if [[ "$SERVICE" == nekopass-agent ]]; then
 INSTANCE=fastn3
 LEGACY_INSTANCE=nekopass
 CONFIG_DIR=/etc/nekopass
else
 INSTANCE="fastn3-${SERVICE#nekopass-agent-}"
 LEGACY_INSTANCE=$SERVICE
 CONFIG_DIR="/etc/$SERVICE"
fi
STATE_DIR="/var/lib/$SERVICE"
UNITS=(
 "/etc/systemd/system/$SERVICE.service"
 "/etc/systemd/system/$SERVICE-update.service"
 "/etc/systemd/system/$SERVICE-update.path"
 "/etc/systemd/system/$SERVICE-terminal.socket"
 "/etc/systemd/system/$SERVICE-terminal@.service"
)
DROPDIRS=(
 "/etc/systemd/system/$SERVICE.service.d"
 "/etc/systemd/system/$SERVICE-update.service.d"
 "/etc/systemd/system/$SERVICE-update.path.d"
 "/etc/systemd/system/$SERVICE-terminal.socket.d"
)
# Stop order matters: the update .path/.service can start the agent again, so
# the agent goes last.
STOP_ORDER=("$SERVICE-update.path" "$SERVICE-update.service" "$SERVICE-terminal.socket" "$SERVICE")
RUNTIME_FILES=(
 "/run/$SERVICE-terminal.sock"
 "/run/lock/$SERVICE-update.lock"
)

safe_path() {
 local path=$1
 [[ $path == /?* ]] || die "Refusing unsafe path: $path"
 [[ $path != *..* ]] || die "Refusing unsafe path: $path"
}

remove_file() {
 local path=$1
 safe_path "$path"
 [[ -e $path || -L $path ]] || return 0
 if [[ -L $path ]]; then log "Skipping symlink $path"; return 0; fi
 FOUND=1
 if ((DRY_RUN)); then log "would remove $path"; return 0; fi
 rm -f -- "$path" || log "Warning: could not remove $path"
 log "Removed $path"
}

remove_tree() {
 local path=$1
 safe_path "$path"
 [[ -e $path || -L $path ]] || return 0
 if [[ -L $path ]]; then log "Skipping symlink $path"; return 0; fi
 FOUND=1
 if ((DRY_RUN)); then log "would remove $path"; return 0; fi
 rm -rf -- "$path" || log "Warning: could not remove $path"
 log "Removed $path"
}

# unit_names lists every unit that can belong to this instance: the known names
# plus whatever actually references the service, so a renamed or legacy unit is
# still stopped instead of being silently skipped.
unit_names() {
 printf '%s\n' "${STOP_ORDER[@]}"
 local file name
 for file in /etc/systemd/system/"$SERVICE"*.service /etc/systemd/system/"$SERVICE"*.path /etc/systemd/system/"$SERVICE"*.socket; do
  [[ -e $file || -L $file ]] || continue
  name=${file##*/}
  [[ $name == *@.* ]] && continue
  printf '%s\n' "$name"
 done
 systemctl list-units --all --plain --no-legend --type=service,path,socket "$SERVICE*" 2>/dev/null | awk '{print $1}' || true
}

# stop_unit never skips quietly: a unit that is loaded is stopped even when it
# is already dead or its file was removed by someone else.
stop_unit() {
 local unit=$1
 systemctl cat "$unit" >/dev/null 2>&1 || { log "Unit $unit is not loaded"; return 0; }
 FOUND=1
 if ((DRY_RUN)); then log "would stop and disable $unit"; return 0; fi
 systemctl disable --now "$unit" >/dev/null 2>&1 || true
 if systemctl is-active --quiet "$unit"; then
  # A unit with KillMode=process leaves children behind; kill the cgroup too.
  systemctl kill --signal=SIGKILL "$unit" >/dev/null 2>&1 || true
  systemctl stop "$unit" >/dev/null 2>&1 || true
 fi
 if systemctl is-active --quiet "$unit"; then
  log "Warning: $unit is still active after stop"
 else
  log "Stopped and disabled $unit"
 fi
}

# pids_of_instance lists processes of the service user and processes running a
# program from this instance's install directory, which covers an agent that
# was started by hand instead of by systemd.
pids_of_instance() {
 {
  pgrep -u "$SERVICE" 2>/dev/null || true
  local dir exe
  for dir in /proc/[0-9]*; do
   exe=$(readlink -f "$dir/exe" 2>/dev/null) || continue
   case $exe in
    "/opt/$INSTANCE/"*|"/opt/$LEGACY_INSTANCE/"*) printf '%s\n' "${dir#/proc/}" ;;
   esac
  done
 } | sort -u
}

# pids_alive keeps only the PIDs that still have a process entry.
pids_alive() {
 local pid alive=()
 for pid in $1; do [[ -d /proc/$pid ]] && alive+=("$pid"); done
 ((${#alive[@]})) || return 0
 printf '%s\n' "${alive[@]}"
}

# terminate_pids is the backstop: a stopped unit is not proof that the process
# is gone, and an uninstalled agent must never keep forwarding traffic.
terminate_pids() {
 local pids=$1 pid i survivors
 [[ -n $pids ]] || { log 'No Agent process is running'; return 0; }
 FOUND=1
 if ((DRY_RUN)); then log "would terminate process(es): $(printf '%s ' $pids)"; return 0; fi
 for pid in $pids; do log "Sending SIGTERM to process $pid"; kill -TERM "$pid" 2>/dev/null || true; done
 for i in $(seq 1 10); do
  sleep 0.5
  pids=$(pids_alive "$pids")
  [[ -n $pids ]] || { log 'All Agent processes exited'; return 0; }
 done
 for pid in $pids; do log "Process $pid ignored SIGTERM; sending SIGKILL"; kill -KILL "$pid" 2>/dev/null || true; done
 sleep 1
 survivors=$(pids_alive "$pids")
 [[ -z $survivors ]] || {
  printf '[nekopass] ERROR: processes still running after SIGKILL: %s\n' "$(printf '%s ' $survivors)" >&2
  FAILED=1
 }
 return 0
}

if ((DRY_RUN)); then
 log "Dry run: service=$SERVICE; nothing will be changed"
else
 [[ $(id -u) -eq 0 ]] || die 'Run this script as root'
 command -v systemctl >/dev/null && [[ -d /run/systemd/system ]] || die 'A running systemd host is required'
fi

log "Removing the Nekopass Agent service $SERVICE"

# Sessions of the web terminal helper run as root; stop the socket first so no
# new session starts while the units are removed.
if ((!DRY_RUN)); then
 for unit in $(systemctl list-units --all --plain --no-legend "$SERVICE-terminal@*" 2>/dev/null | awk '{print $1}'); do
  [[ -n $unit ]] || continue
  systemctl stop "$unit" >/dev/null 2>&1 || true
 done
fi
STOP_UNITS=()
mapfile -t STOP_UNITS < <(unit_names | sort -u)
if ((${#STOP_UNITS[@]})); then
 log "Stopping units: ${STOP_UNITS[*]}"
 for unit in "${STOP_UNITS[@]}"; do stop_unit "$unit"; done
else
 log 'No systemd unit matched this service name'
fi

for unit in "${UNITS[@]}"; do remove_file "$unit"; done
for dir in "${DROPDIRS[@]}"; do remove_tree "$dir"; done
# Wants links from targets that enabled the units would otherwise dangle.
for unit in "${STOP_ORDER[@]}"; do
 for link in /etc/systemd/system/*.wants/"${unit%.path}".path /etc/systemd/system/*.wants/"${unit%.socket}".socket /etc/systemd/system/*.wants/"$unit".service; do
  [[ -e $link || -L $link ]] || continue
  remove_file "$link"
 done
done

if ((!DRY_RUN)); then
 systemctl daemon-reload >/dev/null 2>&1 || true
 systemctl reset-failed >/dev/null 2>&1 || true
fi

# A stopped unit is not proof the process is gone: the agent may have been
# started by hand, or a unit with KillMode=process left children running.
terminate_pids "$(pids_of_instance)"

for file in "${RUNTIME_FILES[@]}"; do remove_file "$file"; done

# Configuration, accounting state and the program directories of this
# instance only: a named instance never touches the default installation.
remove_tree "$CONFIG_DIR"
remove_tree "$STATE_DIR"
remove_tree "/opt/$INSTANCE"
remove_tree "/opt/$LEGACY_INSTANCE"

if [[ "$SERVICE" == nekopass-agent ]]; then
 remove_file /usr/local/bin/nekopassctl
fi

# The installer may have asked the boot loader for the TSC clock source. Only
# the exact tokens it appends are removed; anything else in the file stays.
revert_clock_source() {
 local file=/etc/default/grub
 [[ -f $file ]] || return 0
 grep -q '^GRUB_CMDLINE_LINUX=.*clocksource=tsc' "$file" 2>/dev/null || return 0
 FOUND=1
 if ((DRY_RUN)); then log "would remove the clocksource parameters from $file"; return 0; fi
 sed -i -e 's| clocksource=tsc tsc=reliable||g' -e 's| tsc=reliable clocksource=tsc||g' "$file" || return 0
 # The installer kept a copy next to the file; it belongs to this installation.
 rm -f -- "$file.nekopass.bak"
 log "Removed the clock-source parameters from $file; they apply after the next reboot."
 if command -v update-grub >/dev/null 2>&1; then
  update-grub >/dev/null 2>&1 || log 'Warning: update-grub failed; run it by hand.'
 fi
}
revert_clock_source

if id -u "$SERVICE" >/dev/null 2>&1; then
 FOUND=1
 if ((DRY_RUN)); then
  log "would remove the user $SERVICE"
 else
  userdel "$SERVICE" >/dev/null 2>&1 || log "Warning: could not remove the user $SERVICE"
  getent group "$SERVICE" >/dev/null 2>&1 && groupdel "$SERVICE" >/dev/null 2>&1 || true
  log "Removed the user $SERVICE"
 fi
fi

if ((FOUND)); then
 if ((DRY_RUN)); then log "Dry run finished; run again without --dry-run to remove $SERVICE"; else log "Uninstalled the Nekopass Agent service $SERVICE"; fi
else
 log "No Nekopass Agent installation was found for $SERVICE"
fi
if ((!DRY_RUN)); then
 log 'The panel still lists this server until its last report goes stale; delete the record in the node server list.'
fi
exit "$((FAILED ? 1 : 0))"
`
