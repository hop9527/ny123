#!/usr/bin/env bash
# Build a source snapshot as an unprivileged user. Output uses the panel package layout.
set -Eeuo pipefail
die() { printf 'build-source-panel: %s\n' "$*" >&2; exit 1; }
if [[ ${1:-} == --help ]]; then echo 'Usage: build-source-panel.sh SOURCE EMPTY_OUTPUT'; exit 0; fi
[[ $# == 2 && $(uname -s) == Linux ]] || die 'Usage: build-source-panel.sh SOURCE EMPTY_OUTPUT (Linux)'
(( EUID != 0 )) || die 'Use the unprivileged build user.'
src=$(realpath -e -- "$1")
mkdir -p -- "$2"
out=$(realpath -e -- "$2")
[[ -d $src && -d $out && -z $(ls -A -- "$out") ]] || die 'Expected source tree and empty output directory.'
[[ -f $src/go.mod && -f $src/web/package-lock.json ]] || die 'Missing go.mod or web/package-lock.json.'
case $(uname -m) in
  x86_64) arch=amd64; node_arch=x64; node_sha=cdeb8670a0c81f51b4dc4ac61919f9b1ad917b304bf8221eb939570663d240f8 ;;
  aarch64|arm64) arch=arm64; node_arch=arm64; node_sha=2babb9eb5264860d540849f4b064a6fbdebcdc323657d9d382ce23d313fd5e09 ;;
  *) die 'Supported architectures: linux/amd64 and linux/arm64.' ;;
esac
go_version=$(awk '$1=="go"{print $2; exit}' "$src/go.mod")
[[ $go_version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'Expected a complete Go version in go.mod.'
node_version=22.23.5
version=$(sed -nE "s/^RELEASE_VERSION='(v[0-9]+\.[0-9]+\.[0-9]+)'.*/\1/p" "$src/scripts/install-panel.sh")
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || die 'Could not determine the panel release version.'
if [[ -n ${NY123_COMMIT:-} ]]; then
  [[ $NY123_COMMIT =~ ^[0-9a-f]{40}$ ]] || die 'NY123_COMMIT must be a full lowercase Git commit.'
  version=$NY123_COMMIT
fi

cache=${XDG_CACHE_HOME:-${HOME:?}/.cache}/ny123
install -d -m 700 "$cache" "$cache/tools"
work=$(mktemp -d "${TMPDIR:-/var/tmp}/ny123-build.XXXXXXXX")
stage=''
cleanup() {
  rm -rf -- "$work"
  if [[ -n $stage ]]; then rm -rf -- "$stage"; fi
}
trap cleanup EXIT
export TMPDIR="$work/tmp" GOCACHE="$cache/go-build" GOMODCACHE="$cache/go-mod" npm_config_cache="$cache/npm"
export GOTOOLCHAIN=local CGO_ENABLED=0 GOMAXPROCS=${GOMAXPROCS:-2}
mkdir -p "$TMPDIR" "$work/src" "$work/result/bin"

fetch() {
  curl --proto '=https' --proto-redir '=https' -fsSL --retry 3 --connect-timeout 15 --max-time 600 -o "$2" "$1"
}
install_tool() {
  local name=$1 url=$2 sha=$3
  stage=$(mktemp -d "$cache/tools/.install.XXXXXXXX")
  fetch "$url" "$stage/archive"
  (cd "$stage" && printf '%s  archive\n' "$sha" | sha256sum -c - >&2)
  mkdir "$stage/tool"
  tar -xf "$stage/archive" --strip-components=1 --no-same-owner -C "$stage/tool"
  mv -T "$stage/tool" "$cache/tools/$name"
  rm -rf -- "$stage"
  stage=''
}
exec 9>"$cache/tools.lock"
flock 9
go_tool="go$go_version-linux-$arch"
if [[ $(go env GOVERSION 2>/dev/null || true) != "go$go_version" ]]; then
  if [[ ! -x $cache/tools/$go_tool/bin/go ]]; then
    go_file="go$go_version.linux-$arch.tar.gz"
    # The project's required Go patch version can change independently of this script.
    fetch 'https://go.dev/dl/?mode=json&include=all' "$work/go-releases.json"
    go_sha=$(python3 - "$work/go-releases.json" "$go_file" <<'PY'
import json, re, sys
with open(sys.argv[1]) as f:
    hashes = [item['sha256'] for release in json.load(f) for item in release['files']
              if item['filename'] == sys.argv[2] and item['kind'] == 'archive']
if len(hashes) != 1 or not re.fullmatch(r'[a-f0-9]{64}', hashes[0]):
    sys.exit('No official SHA-256 found for ' + sys.argv[2])
print(hashes[0])
PY
)
    install_tool "$go_tool" "https://dl.google.com/go/$go_file" "$go_sha"
  fi
  export PATH="$cache/tools/$go_tool/bin:$PATH"
fi
node_tool="node-v$node_version-linux-$node_arch"
if [[ $(node --version 2>/dev/null || true) != "v$node_version" ]] || ! command -v npm >/dev/null; then
  if [[ ! -x $cache/tools/$node_tool/bin/node ]]; then
    install_tool "$node_tool" "https://nodejs.org/dist/v$node_version/$node_tool.tar.xz" "$node_sha"
  fi
  export PATH="$cache/tools/$node_tool/bin:$PATH"
fi
flock -u 9
[[ $(go env GOVERSION) == "go$go_version" && $(node --version) == "v$node_version" ]] || die 'Toolchain version mismatch.'
printf 'Building Nekopass %s (Go %s, Node %s, linux/%s)\n' "$version" "$go_version" "$node_version" "$arch"

# Work on tracked inputs exported by the caller. Never install modules in the checkout.
tar -C "$src" --exclude=node_modules --exclude=dist -cf - go.mod go.sum api cmd internal third_party web tests scripts LICENSE |
  tar -C "$work/src" -xf - --no-same-owner --no-same-permissions
chmod -R u+rwX "$work/src"
cd "$work/src"
go mod download
go mod verify
npm --prefix web ci --ignore-scripts --no-audit --no-fund
npm --prefix web test
npm --prefix web run build
go build -mod=readonly -buildvcs=false -trimpath \
  -ldflags "-X github.com/nekopass/nekopass/internal/release.Version=$version" \
  -o "$work/result/bin/nekopass" ./cmd/nekopass
[[ $("$work/result/bin/nekopass" -version) == "nekopass $version linux/$arch" ]] || die 'Built executable failed version check.'
[[ -s web/dist/index.html && -d web/dist/assets ]] || die 'Missing compiled web assets.'
install -m 0755 scripts/nekopassctl.sh "$work/result/bin/nekopassctl"
install -m 0755 scripts/nekopass-update.py "$work/result/bin/nekopass-update"
install -m 0755 scripts/nekopass-backup.sh "$work/result/bin/nekopass-backup"
install -m 0644 LICENSE "$work/result/LICENSE"
cp -R web/dist "$work/result/web"
if [[ -n ${NY123_COMMIT:-} ]]; then
  # The deployed site publishes this marker only after its new process is healthy.
  rm -f -- "$work/result/web/version.json"
  assets="$work/result/web/downloads/ny123/$version"
  mkdir -p "$assets"
  for target_arch in amd64 arm64; do
    GOOS=linux GOARCH="$target_arch" go build -mod=readonly -buildvcs=false -trimpath \
      -ldflags "-X github.com/nekopass/nekopass/internal/release.Version=$version" \
      -o "$assets/nekopass-agent-linux-$target_arch" ./cmd/nekopass-agent
  done
  [[ $("$assets/nekopass-agent-linux-$arch" -version) == "nekopass-agent $version linux/$arch" ]] || die 'Built agent failed version check.'
  python3 - "$assets" "$version" <<'PY'
from pathlib import Path
import sys
target, version = Path(sys.argv[1]), sys.argv[2]
script = Path("scripts/install-agent.sh").read_text().replace("SOURCE_COMMIT=''", f"SOURCE_COMMIT='{version}'", 1)
for key, name in (("MANAGER", "nekopassctl.sh"), ("UPDATER", "nekopass-update.py")):
    content = Path("scripts", name).read_text().rstrip()
    marker = "# PACKAGED_" + key
    assert script.count(marker) == 1
    script = script.replace(marker, f"write_{key.lower()}_payload() {{\ncat <<'NY123_{key}_EOF'\n{content}\nNY123_{key}_EOF\n}}")
(target / "install-agent.sh").write_text(script)
PY
  bash -n "$assets/install-agent.sh"
  (cd "$assets" && sha256sum install-agent.sh nekopass-agent-linux-amd64 nekopass-agent-linux-arm64 > SHA256SUMS)
fi
cp -R "$work/result/." "$out/"
