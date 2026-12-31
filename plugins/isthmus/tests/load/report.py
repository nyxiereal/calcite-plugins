"""Compare stable intervals in one local endurance run."""

import csv
import math
from pathlib import Path
import re
from statistics import mean
import sys


def rows(name):
    with (directory / name).open() as source:
        return list(csv.DictReader(source))


def percentile(numbers, fraction):
    if not numbers:
        return "-"
    return sorted(numbers)[math.ceil(len(numbers) * fraction) - 1]


def report(label, start, end):
    # The bridge starts before the first bot. Include the same bridge samples on every run.
    samples = [v for v in bridge if start <= int(v["unix"]) - int(bridge[0]["unix"]) <= end]
    rates = [rate for stamp, rate in tps if start <= stamp - epoch <= end]
    joins = [int(v["join_ms"]) for v in events if v["event"] == "join"
             and start <= int(v["elapsed"]) <= end]
    if len(samples) < 2:
        print(label, "insufficient samples")
        return
    first, last = samples[0], samples[-1]
    wall = int(last["unix"]) - int(first["unix"])
    cpu = float(last["cpu_seconds"]) - float(first["cpu_seconds"])
    rss = mean(int(v["rss_bytes"]) for v in samples) / 2**20
    heap = mean(int(v["heap_bytes"]) for v in samples) / 2**20
    goroutines = mean(int(v["goroutines"]) for v in samples)
    late = max(int(v["p99_late_ms"]) for v in samples)
    rate = f"{mean(rates):.2f}" if rates else "-"
    print(f"{label}  CPU {100*cpu/wall:.1f}%  RSS {rss:.0f} MiB  heap {heap:.0f} MiB"
          f"  goroutines {goroutines:.0f}  worst 10s p99 late {late} ms"
          f"  TPS {rate}")
    print(f"  {len(joins)} joins, p50 {percentile(joins, .5)} ms, p95 {percentile(joins, .95)} ms")


if __name__ == "__main__":
    directory = Path(sys.argv[1])
    bridge = rows("metrics.csv")
    events = rows("events.csv")
    players = rows("players.csv")
    if len({v["pid"] for v in bridge}) > 1:
        raise SystemExit("Bridge PID changed during the test")
    if "peak_packets" in bridge[0]:
        packets = max(int(v["peak_packets"]) for v in bridge)
        size = max(int(v["peak_bytes"]) for v in bridge)
        failures = sum(int(v["write_errors"]) for v in bridge)
        print(f"Queue peaks {packets} packets, {size} bytes, {failures} write errors")
    if not players:
        raise SystemExit()
    epoch = int(players[0]["unix"]) - int(players[0]["elapsed"])
    tps = []
    for line in (directory / "calcite.log").read_text(errors="replace").splitlines():
        match = re.search(r"^(\d+) .*TPS \(5s, 10s, 1m, 5m, 15m\): [\d.-]+, ([\d.]+)", line)
        if match:
            tps.append((int(match[1]), float(match[2])))
    if directory.name.startswith("terrain-"):
        report("Normal terrain, 20 players", 0, 39)
        report("Normal terrain, 50 players", 60, 179)
    else:
        report("20 players", 0, 110)
        report("50 players, early", 150, 280)
        report("50 players, late", 480, 599)
    for label, sample in (("start", bridge[0]), ("end", bridge[-1])):
        print(label, sample["goroutines"], "goroutines,", sample["heap_bytes"], "heap bytes")
    print("Final client counters", players[-1])
