#!/usr/bin/env bash
# Exercises the agent installer's --relocate branch without touching the host.
#
# The installer writes to /opt, /etc and /var/lib and drives systemd directly,
# so this runs a copy whose absolute roots are rewritten into a temporary
# directory and whose systemctl/id/uname are shims. Everything else - option
# parsing, legacy discovery, the unit rewrite, the rollback - is real code.
#
# The legacy layout matches what the previous installer produced: the default
# service in /opt/nekopass and a named instance in /opt/<service>. The node
# that reported "No legacy agent at /opt/nekopass-agent/bin/nekopass-agent"
# is case 1 below.
#
# Run from anywhere: bash tests/agent_relocate_sim.sh
set -u
ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
sandbox=$(mktemp -d)
trap 'rm -rf "$sandbox"' EXIT
shims=$sandbox/shims
mkdir -p "$shims"

cat > "$shims/systemctl" <<'SH'
#!/usr/bin/env bash
sub=${1:-}
case "$sub" in
  show)
    case "$*" in
      *FragmentPath*) echo "$SIM_UNIT" ;;
      *User*) echo "${SIM_USER:-nekopass-agent}" ;;
      *MainPID*) echo 4242 ;;
    esac ;;
  daemon-reload)
    if [[ -f ${SIM_FAIL_DAEMON:-/nonexistent} ]]; then echo 'shim: daemon-reload failed' >&2; exit 1; fi ;;
esac
exit 0
SH
cat > "$shims/id" <<'SH'
#!/usr/bin/env bash
if [[ ${1:-} == -u ]]; then echo 0; exit 0; fi
exec "$(command -v -p id)" "$@"
SH
cat > "$shims/uname" <<'SH'
#!/usr/bin/env bash
if [[ ${1:-} == -m ]]; then echo x86_64; else echo Linux; fi
SH
chmod 755 "$shims"/*

# Point the installer at a sandbox root, the way /opt and /etc sit on a host.
make_installer() {
  local root=$1 out=$2
  mkdir -p "$(dirname "$out")"
  sed -e "s|/etc/systemd/system|$root/etc/systemd/system|g" \
      -e "s|CONFIG_DIR=\"/etc/|CONFIG_DIR=\"$root/etc/|g" \
      -e "s|/etc/nekopass|$root/etc/nekopass|g" \
      -e "s|/var/lib/|$root/var/lib/|g" \
      -e "s|/usr/local/bin|$root/usr/local/bin|g" \
      -e "s|/run/lock|$root/run/lock|g" \
      -e "s|/opt/|$root/opt/|g" \
      -e 's|\[\[ -d /run/systemd/system \]\]|true|' \
      "$ROOT/scripts/install-agent.sh" > "$out"
  cp "$ROOT/scripts/nekopass-update.py" "$(dirname "$out")/nekopass-update.py"
  cp "$ROOT/scripts/nekopassctl.sh" "$(dirname "$out")/nekopassctl.sh"
}

# prepare_root ROOT SERVICE LEGACY_DIR [EXEC_PATH]
# EXEC_PATH overrides what the unit starts, for a custom historical layout.
prepare_root() {
  local r=$1 svc=$2 legacy=$3 exec_path=${4:-}
  local cfg=$r/etc/nekopass
  [[ $svc == nekopass-agent ]] || cfg=$r/etc/$svc
  [[ -n $exec_path ]] || exec_path=$legacy/bin/nekopass-agent
  mkdir -p "$legacy/bin" "$cfg" "$r/etc/systemd/system" "$r/var/lib/$svc" \
           "$r/usr/local/bin" "$r/run/lock"
  printf 'legacy-binary\n' > "$legacy/bin/nekopass-agent"
  if [[ $exec_path != "$legacy/bin/nekopass-agent" ]]; then
    mkdir -p "$(dirname "$exec_path")"
    printf 'legacy-binary\n' > "$exec_path"
  fi
  printf 'NEKOPASS_SERVER=wss://panel.example.com\nNEKOPASS_NODE_TOKEN=abcdefgh1234\n' > "$cfg/agent.env"
  cat > "$r/etc/systemd/system/$svc.service" <<UNIT
[Unit]
Description=Nekopass TCP forwarding agent
[Service]
User=$svc
ExecStart=$exec_path -state $r/var/lib/$svc/state.db
Restart=on-failure
UNIT
  cat > "$r/etc/systemd/system/$svc-terminal@.service" <<UNIT
[Unit]
Description=Nekopass web terminal session ($svc)
CollectMode=inactive-or-failed

[Service]
User=root
ExecStart=$legacy/bin/nekopass-agent -terminal-helper -service $svc -terminal-key $cfg/terminal.pub
StandardInput=socket
StandardOutput=socket
StandardError=journal
KillMode=control-group
RuntimeMaxSec=12h 5min
UNIT
  cat > "$r/etc/systemd/system/$svc-update.service" <<UNIT
[Unit]
Description=Nekopass Agent release updater
[Service]
Type=oneshot
ExecStart=$legacy/bin/nekopass-update --service $svc --request
ReadWritePaths=$legacy $r/var/lib/$svc /run/lock
UNIT
}

fail() { echo "SIM_FAIL: $*"; exit 1; }
expect_line() {
  grep -qxF "$2" "$1" || fail "$3 (got: $(grep -n '^ExecStart=\|^ReadWritePaths=' "$1" | tr '\n' ' '))"
}

run_relocate() {
  local root=$1 svc=$2 name_args=()
  if [[ $svc != nekopass-agent ]]; then name_args=(--service-name "$svc"); fi
  SIM_UNIT="$root/etc/systemd/system/$svc.service" SIM_USER=$svc \
  PATH="$shims:$PATH" bash "$sandbox/inst-$(basename "$root")/install-agent.sh" \
    "${name_args[@]}" --relocate --no-start
}

echo '=== case 1: default service in the legacy /opt/nekopass layout ==='
root=$sandbox/root1
prepare_root "$root" nekopass-agent "$root/opt/nekopass"
make_installer "$root" "$sandbox/inst-root1/install-agent.sh"
run_relocate "$root" nekopass-agent || fail 'relocation failed for the default legacy layout'
[[ -f $root/opt/fastn3/bin/fastn3 ]] || fail 'fastn3 binary missing'
[[ $(cat "$root/opt/fastn3/bin/fastn3") == 'legacy-binary' ]] || fail 'relocated binary is not a copy of the legacy one'
[[ -f $root/opt/nekopass/bin/nekopass-agent ]] || fail 'legacy binary should stay as the rollback copy'
expect_line "$root/etc/systemd/system/nekopass-agent.service" \
  "ExecStart=$root/opt/fastn3/bin/fastn3 -state $root/var/lib/nekopass-agent/state.db" 'unit ExecStart not updated'
expect_line "$root/etc/systemd/system/nekopass-agent-update.service" \
  "ExecStart=$root/opt/fastn3/bin/nekopass-update --service nekopass-agent --request" 'update unit ExecStart not updated'
expect_line "$root/etc/systemd/system/nekopass-agent-update.service" \
  "ReadWritePaths=$root/opt/fastn3 $root/var/lib/nekopass-agent $root/run/lock" 'update unit ReadWritePaths not updated'
expect_line "$root/etc/systemd/system/nekopass-agent-terminal@.service" \
  "ExecStart=$root/opt/fastn3/bin/fastn3 -terminal-helper -service nekopass-agent -terminal-key $root/etc/nekopass/terminal.pub" 'terminal helper ExecStart not updated'
echo 'PASS /opt/nekopass/bin/nekopass-agent is found, copied and both units are rewritten'

echo '=== case 2: a second run is a no-op ==='
out=$(run_relocate "$root" nekopass-agent) || fail 'second relocation failed'
[[ $out == *'Already relocated'* ]] || fail "second run did not detect the new layout: $out"
echo 'PASS relocation is idempotent'

echo '=== case 3: named instance in /opt/nekopass-agent-<suffix> ==='
root2=$sandbox/root2
prepare_root "$root2" nekopass-agent-hk "$root2/opt/nekopass-agent-hk"
make_installer "$root2" "$sandbox/inst-root2/install-agent.sh"
run_relocate "$root2" nekopass-agent-hk || fail 'relocation failed for a named instance'
[[ -f $root2/opt/fastn3-hk/bin/fastn3 ]] || fail 'fastn3-hk binary missing'
expect_line "$root2/etc/systemd/system/nekopass-agent-hk.service" \
  "ExecStart=$root2/opt/fastn3-hk/bin/fastn3 -state $root2/var/lib/nekopass-agent-hk/state.db" 'named unit ExecStart not updated'
expect_line "$root2/etc/systemd/system/nekopass-agent-hk-terminal@.service" \
  "ExecStart=$root2/opt/fastn3-hk/bin/fastn3 -terminal-helper -service nekopass-agent-hk -terminal-key $root2/etc/nekopass-agent-hk/terminal.pub" 'named terminal helper ExecStart not updated'
echo 'PASS a named instance relocates to /opt/fastn3-<suffix>'

echo '=== case 4: the unit points at a custom historical path ==='
root3=$sandbox/root3
prepare_root "$root3" nekopass-agent "$root3/opt/nekopass" "$root3/opt/custom-agent/bin/nekopass-agent"
make_installer "$root3" "$sandbox/inst-root3/install-agent.sh"
run_relocate "$root3" nekopass-agent || fail 'relocation failed for a custom ExecStart path'
[[ -f $root3/opt/fastn3/bin/fastn3 ]] || fail 'fastn3 binary missing for the custom layout'
echo 'PASS the ExecStart path from the unit is used when it is not a known layout'

echo '=== case 5: a failure rolls both units back ==='
root4=$sandbox/root4
prepare_root "$root4" nekopass-agent "$root4/opt/nekopass"
make_installer "$root4" "$sandbox/inst-root4/install-agent.sh"
touch "$sandbox/fail-daemon"
export SIM_FAIL_DAEMON="$sandbox/fail-daemon"
set +e
out=$(run_relocate "$root4" nekopass-agent 2>&1)
status=$?
set -e
unset SIM_FAIL_DAEMON
[[ $status -ne 0 ]] || fail 'relocation should fail when systemd rejects daemon-reload'
[[ $out == *'Relocation failed'* ]] || fail "missing rollback message: $out"
[[ ! -f $root4/opt/fastn3/bin/fastn3 ]] || fail 'failed relocation left the new binary in place'
expect_line "$root4/etc/systemd/system/nekopass-agent.service" \
  "ExecStart=$root4/opt/nekopass/bin/nekopass-agent -state $root4/var/lib/nekopass-agent/state.db" 'unit not rolled back'
expect_line "$root4/etc/systemd/system/nekopass-agent-update.service" \
  "ExecStart=$root4/opt/nekopass/bin/nekopass-update --service nekopass-agent --request" 'update unit not rolled back'
expect_line "$root4/etc/systemd/system/nekopass-agent-terminal@.service" \
  "ExecStart=$root4/opt/nekopass/bin/nekopass-agent -terminal-helper -service nekopass-agent -terminal-key $root4/etc/nekopass/terminal.pub" 'terminal helper unit not rolled back'
echo 'PASS failure restores both units and removes the new binary'
echo 'ALL RELOCATION CHECKS PASSED'
