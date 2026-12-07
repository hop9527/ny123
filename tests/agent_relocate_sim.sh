#!/usr/bin/env bash
# Exercises the agent installer's --relocate branch without touching the host.
#
# The installer writes to /opt, /etc and /var/lib and drives systemd directly,
# so this runs a copy whose absolute roots are rewritten into a temporary
# directory and whose systemctl/id/uname are shims. Everything else - option
# parsing, validation, the unit rewrite, the rollback - is the real code.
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
      *User*) echo nekopass-agent ;;
      *MainPID*) echo 4242 ;;
    esac ;;
  daemon-reload)
    if [[ -f $SIM_FAIL_DAEMON ]]; then echo 'shim: daemon-reload failed' >&2; exit 1; fi ;;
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

prepare_root() {
  local r=$1
  mkdir -p "$r/opt/nekopass-agent/bin" "$r/etc/nekopass" "$r/etc/systemd/system" \
           "$r/var/lib/nekopass-agent" "$r/usr/local/bin" "$r/run/lock"
  printf 'legacy-binary\n' > "$r/opt/nekopass-agent/bin/nekopass-agent"
  printf 'NEKOPASS_SERVER=wss://panel.example.com\nNEKOPASS_NODE_TOKEN=abcdefgh1234\n' > "$r/etc/nekopass/agent.env"
  cat > "$r/etc/systemd/system/nekopass-agent.service" <<UNIT
[Unit]
Description=Nekopass TCP forwarding agent
[Service]
User=nekopass-agent
ExecStart=$r/opt/nekopass-agent/bin/nekopass-agent -state $r/var/lib/nekopass-agent/state.db
Restart=on-failure
UNIT
  cat > "$r/etc/systemd/system/nekopass-agent-update.service" <<UNIT
[Unit]
Description=Nekopass Agent release updater
[Service]
Type=oneshot
ExecStart=$r/opt/nekopass-agent/bin/nekopass-update --service nekopass-agent --request
ReadWritePaths=$r/opt/nekopass-agent $r/var/lib/nekopass-agent /run/lock
UNIT
}

fail() { echo "SIM_FAIL: $*"; exit 1; }
expect_line() {
  grep -qxF "$2" "$1" || fail "$3 (got: $(grep -n '^ExecStart=\|^ReadWritePaths=' "$1" | tr '\n' ' '))"
}

run_relocate() {
  local root=$1
  SIM_UNIT="$root/etc/systemd/system/nekopass-agent.service" \
  PATH="$shims:$PATH" bash "$sandbox/inst-$(basename "$root")/install-agent.sh" --relocate --no-start
}

echo '=== case 1: successful relocation ==='
root=$sandbox/root1
prepare_root "$root"
make_installer "$root" "$sandbox/inst-root1/install-agent.sh"
run_relocate "$root" || fail 'relocation failed unexpectedly'
[[ -f $root/opt/fastn3/bin/fastn3 ]] || fail 'fastn3 binary missing'
[[ $(cat "$root/opt/fastn3/bin/fastn3") == 'legacy-binary' ]] || fail 'relocated binary is not a copy of the legacy one'
[[ -f $root/opt/nekopass-agent/bin/nekopass-agent ]] || fail 'legacy binary should stay as the rollback copy'
expect_line "$root/etc/systemd/system/nekopass-agent.service" \
  "ExecStart=$root/opt/fastn3/bin/fastn3 -state $root/var/lib/nekopass-agent/state.db" 'unit ExecStart not updated'
expect_line "$root/etc/systemd/system/nekopass-agent-update.service" \
  "ExecStart=$root/opt/fastn3/bin/nekopass-update --service nekopass-agent --request" 'update unit ExecStart not updated'
expect_line "$root/etc/systemd/system/nekopass-agent-update.service" \
  "ReadWritePaths=$root/opt/fastn3 $root/var/lib/nekopass-agent $root/run/lock" 'update unit ReadWritePaths not updated'
[[ -f $root/opt/fastn3/bin/nekopass-update ]] || fail 'updater not installed next to fastn3'
echo 'PASS relocation copies the binary, rewrites both units, keeps the legacy tree'

echo '=== case 2: a second run is a no-op ==='
out=$(run_relocate "$root") || fail 'second relocation failed'
[[ $out == *'Already relocated'* ]] || fail "second run did not detect the new layout: $out"
echo 'PASS relocation is idempotent'

echo '=== case 3: a failure rolls both units back ==='
root2=$sandbox/root2
prepare_root "$root2"
make_installer "$root2" "$sandbox/inst-root2/install-agent.sh"
touch "$sandbox/fail-daemon"
export SIM_FAIL_DAEMON="$sandbox/fail-daemon"
set +e
out=$(run_relocate "$root2" 2>&1)
status=$?
set -e
unset SIM_FAIL_DAEMON
[[ $status -ne 0 ]] || fail 'relocation should fail when systemd rejects daemon-reload'
[[ $out == *'Relocation failed'* ]] || fail "missing rollback message: $out"
[[ ! -f $root2/opt/fastn3/bin/fastn3 ]] || fail 'failed relocation left the new binary in place'
expect_line "$root2/etc/systemd/system/nekopass-agent.service" \
  "ExecStart=$root2/opt/nekopass-agent/bin/nekopass-agent -state $root2/var/lib/nekopass-agent/state.db" 'unit not rolled back'
expect_line "$root2/etc/systemd/system/nekopass-agent-update.service" \
  "ExecStart=$root2/opt/nekopass-agent/bin/nekopass-update --service nekopass-agent --request" 'update unit not rolled back'
echo 'PASS failure restores both units and removes the new binary'
echo 'ALL RELOCATION CHECKS PASSED'
