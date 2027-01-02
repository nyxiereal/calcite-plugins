#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
server=$(realpath "${JAVA_SERVER:-../../.toolchain/calcite/oracle/jars/server-26.4.1.jar}")
geyser=$(realpath "${GEYSER_JAR:?Set GEYSER_JAR to the pinned Geyser-Velocity jar}")
java=${JAVA:-java}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
(
  cd "$tmp"
  printf '%s  %s\n' ca9ff6a1b27e603d4abb3660eb00884019675471f8cfe99a4f4659d2c79ffa96 "$server" \
      eb20b629909274f4fd9020995911d3c1d2622757f81dc7fdc1b009d3e3cb7dd4 "$geyser" | sha256sum -c -
  for input in mappings/{items,item_data_components}.json bedrock/{runtime_item_states,creative_items}.26_70.json; do
    unzip -p "$geyser" "$input" > "${input##*/}"
  done
  unzip -p "$geyser" bedrock/item_components.26_70.nbt > components.nbt
  "$java" -Xmx1G -DbundlerMainClass=net.minecraft.data.Main -jar "$server" --reports
)
go run ./tools/items "$tmp"
cp "$tmp/components.nbt" internal/items/components.nbt
ITEM_DEFAULTS="$tmp/item_data_components.json" go test -count=1 -v ./tools/items
