#!/bin/bash
# Run with a JDK 25 on PATH. Pass server-26.4.1.jar and Geyser-Velocity.jar.
set -eu
server=$(realpath "$1")
geyser=$(realpath "$2")
cd "$(dirname "$0")"
mkdir -p .work
cd .work
java -Xmx1G -DbundlerMainClass=net.minecraft.data.Main -jar "$server" --reports
java -Xmx1G -cp "$(find versions libraries -name '*.jar' | paste -sd:)" ../Facts.java
cd ..
python3 generate.py "$geyser"
gofmt -w ../../internal/{entity,effects}/registry_gen.go
