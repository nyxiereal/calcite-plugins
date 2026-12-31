#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
server=$(realpath "${CALCITE:?Set CALCITE to the local Calcite executable}")
out=$PWD/build/load
mkdir -p "$out"
exec 9>"$out/lock"
flock -n 9 || { echo "A load run already holds the test ports"; exit 1; }
version=$(sed -n 's/^version = "\(.*\)"/\1/p' plugin.toml)
echo '{"Replace":{"internal/session/load_metrics.go":"tests/load/metrics.go.in"}}' > "$out/overlay.json"
module=$(go list -m)
CGO_ENABLED=0 go build -trimpath -overlay "$out/overlay.json" -ldflags="-X $module/internal/control.version=$version -X $module/internal/session.loadMode=${1-}" -o "$out/bridge" ./cmd/bridge
ISTHMUS_BRIDGE="$out/bridge" CARGO_TARGET_DIR="$out/target" cargo build --jobs 4 --manifest-path Cargo.toml --release --locked
pack=$(mktemp -d "$out/pack-XXXXXX")
trap 'rm -rf "$pack" "$pack.calcite"' EXIT
mkdir -p "$pack/native" "$pack/assets"
cp plugin.toml "$pack/"
cp LICENSE "$pack/assets/LICENSE.txt"
cp assets/description.md THIRD_PARTY.md "$pack/assets/"
cp "$out/target/release/libisthmus.so" "$pack/native/linux-x64.so"
"$server" --pack-plugin "$pack"
mv "$pack.calcite" "$out/load.calcite"
if [[ ${1-} == --build ]]; then exit; fi
run_load() {
    ISTHMUS_LOAD="$1" SERVER="$server" BUNDLE="$out/load.calcite" go test -timeout=13m -count=1 -v ./tests/load
}
case ${1-} in
    --smoke) run_load smoke ;;
    --recovery) run_load recovery ;;
    --persona) run_load persona ;;
    --normal) run_load terrain ;;
    --terrain) status=0; run_load 1 || status=$?; run_load terrain; exit "$status" ;;
    "") run_load 1 ;;
    *) echo "Use --build, --smoke, --recovery, --persona, --normal, --terrain or no argument" >&2; exit 2 ;;
esac
