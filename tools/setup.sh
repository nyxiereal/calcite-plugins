#!/usr/bin/env bash
# Puts the Calcite and Calx releases that versions.env names in .toolchain/, for Linux and macOS.
#
#   tools/setup.sh            Calx, Calcite's source and its server
#   tools/setup.sh calx       Calx only
#   tools/setup.sh vanilla    also Mojang's server jar, which the Calx plugins' server tests read
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=versions.env
source versions.env
what=${1:-all}
root=$PWD/.toolchain
mkdir -p "$root"

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64) target=linux-x64 ;;
  Linux-aarch64) target=linux-arm64 ;;
  Darwin-arm64) target=macos-arm64 ;;
  *) echo "There's no Calcite release for $(uname -sm)" >&2; exit 1 ;;
esac

check() { if command -v sha256sum >/dev/null; then sha256sum -c "$1"; else shasum -a 256 -c "$1"; fi; }

# stale NAME VERSION: whether .toolchain/NAME has to be made again for VERSION.
stale() { [ "$(cat "$root/$1.version" 2>/dev/null)" != "$2" ]; }
fresh() { echo "$2" > "$root/$1.version"; }
get() { curl -fsSL --retry 3 --retry-all-errors -o "$2" "$1"; }

if stale calx "$CALX_VERSION"; then
  tmp=$(mktemp -d "$root/calx.XXXXXX")
  name=calx-$CALX_VERSION-$target.tar.gz
  base=https://github.com/ellipog/calx/releases/download/v$CALX_VERSION
  get "$base/$name" "$tmp/$name"
  get "$base/$name.sha256" "$tmp/sum"
  (cd "$tmp" && check sum && tar -xzf "$name")
  rm -rf "$root/calx"
  mv "$tmp/calx" "$root/calx"
  rm -rf "$tmp"
  fresh calx "$CALX_VERSION"
fi
[ "$what" = calx ] && exit 0

if stale calcite "$CALCITE_SHA"; then
  rm -rf "$root/calcite"
  git init -q "$root/calcite"
  git -C "$root/calcite" fetch -q --depth 1 https://github.com/ellipog/calcite "$CALCITE_SHA"
  git -C "$root/calcite" -c advice.detachedHead=false checkout -q FETCH_HEAD
  fresh calcite "$CALCITE_SHA"
fi

if stale server "$CALCITE_VERSION"; then
  tmp=$(mktemp -d "$root/server.XXXXXX")
  name=calcite-$target.tar.gz
  base=https://github.com/ellipog/calcite/releases/download/$CALCITE_VERSION
  get "$base/$name" "$tmp/$name"
  get "$base/SHA256SUMS" "$tmp/all"
  (cd "$tmp" && grep -E "^[0-9a-f]{64}  $name\$" all > sum && check sum && tar -xzf "$name")
  rm -rf "$root/server"
  mv "$tmp/calcite" "$root/server"
  rm -rf "$tmp"
  fresh server "$CALCITE_VERSION"
fi

if [ "$what" = vanilla ]; then
  (cd "$root/calcite" && PATH="$root/calx/bin:$PATH" calx oracle/fetch.calx --version "$MINECRAFT_VERSION")
fi
