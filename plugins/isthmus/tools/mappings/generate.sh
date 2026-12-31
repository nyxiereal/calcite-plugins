#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/../.."
server=$(realpath "${JAVA_SERVER:-../../.toolchain/calcite/oracle/jars/server-26.4.1.jar}")
geyser=$(realpath "${GEYSER_JAR:?Set GEYSER_JAR to the pinned Geyser-Velocity jar}")
java=${JAVA:-java}
facts=$PWD/tools/mappings/java/Facts.java
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

(
    cd "$tmp"
    printf '%s  %s\n' ca9ff6a1b27e603d4abb3660eb00884019675471f8cfe99a4f4659d2c79ffa96 "$server" \
        eb20b629909274f4fd9020995911d3c1d2622757f81dc7fdc1b009d3e3cb7dd4 "$geyser" | sha256sum -c -
    unzip -p "$server" version.json | grep -F '"protocol_version": 779'
    unzip -p "$geyser" mappings/README.md | grep -F 'Java Edition 26.4.1 and Minecraft: Bedrock Edition 1.26.70'
    for file in mappings/blocks.nbt bedrock/block_palette.26_70.nbt; do
        unzip -p "$geyser" "$file" | gzip -dc > "${file##*/}"
    done
    unzip -p "$geyser" mappings/interactions.json > interactions.json
    unzip -p "$geyser" mappings/biomes.json > biomes.json
    "$java" -Xmx1G -DbundlerMainClass=net.minecraft.data.Main -jar "$server" --reports
    serverjar=versions/26.4.1/server-26.4.1.jar
    unzip -q "$serverjar" 'data/minecraft/block_sound_set/*.json'
    "$java" -Xmx1G -cp "$serverjar:$(find libraries -name '*.jar' -printf '%p:')" "$facts"
    unzip -Z1 versions/26.4.1/server-26.4.1.jar | sed -n 's|^data/minecraft/worldgen/biome/\(.*\)\.json$|minecraft:\1|p' > biomes.txt
)
go run ./tools/mappings "$tmp"
go run ./tools/mappings/compare "$tmp"
