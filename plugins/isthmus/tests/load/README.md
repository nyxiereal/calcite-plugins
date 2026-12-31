# Local endurance test

Start on an idle Linux host with `CALCITE=/absolute/path/to/calcite tests/load/run.sh`. The script takes an exclusive lock in `build/load`. Use `--build` to prepare the bundle without starting the server. Use `--smoke` for a 30-second check with five players, a restart at ten seconds and a worker crash at twenty seconds. It builds the real bridge with a Go overlay for measurement, packs the native plugin and uses a fresh flat world. The server and all bots bind to 127.0.0.1. Java uses TCP 28100, NetherNet uses TCP and UDP 28101, and each bot gets one UDP port in 28110 through 28159.

Use `--recovery` to repeat the five-player check with the fifth client dropping every hundredth inbound datagram and pausing reads for two seconds at each worker transition. All five clients must stay online. The first client must keep moving.

Use `--persona` for a 45-second run with 50 generated 256×256 Character Creator skins. Every client drops every hundredth inbound datagram. Each client must stay connected and receive all 50 distinct skins with their geometry, pieces, tints and animation frames. The test reports login and player list payload bytes before compression and saves a heap profile at 30 seconds.

The first 20 players join over five seconds. At two minutes the population rises to 50. They walk in eight directions at 3.6 blocks per second with a view distance of 10 chunks. Each sends one chat message every 25 seconds. One in ten regularly disconnects and rejoins. Another one in ten drops every hundredth inbound UDP datagram. The first player stays connected throughout. Its received chat and changes of chunk center check that regular play continues.

At five minutes the test asks Calcite to restart. At seven and a half minutes it checks the replacement worker's process group and working directory before sending it SIGKILL. After ten minutes the bots leave and the test keeps the empty server running for 22 seconds to measure cleanup.

Pass `--terrain` to follow the flat run with a separate three-minute run on a new normal world with seed 2259. It uses the same bundle. Use `--normal` to run only the normal world. The first 20 players fly over hills and water at the same horizontal speed in creative mode. The remaining 30 join at 40 seconds. This phase sets the bridge player limit to exactly 50 to check the automatic memory budget at capacity. This phase skips both worker transitions and writes to `build/load/terrain-*`. Use the same reporting command for both directories.

Each flat run writes a private `build/load/results-*` directory. Run `python3 tests/load/report.py build/load/results-NAME` to compare intervals. The raw files are:

* `players.csv` records client counters every ten seconds. `events.csv` records joins, failures and departures. Join time runs through the Bedrock spawn packet.
* `metrics.csv` records the bridge's cumulative CPU seconds, resident bytes, heap allocation, goroutines, tick delays, peak queue depth in packets and bytes, and packet write errors. Each delay is the excess over the 50 ms interval between session ticks, in whole milliseconds, capped at 1000 ms. The two empty samples at startup and after cleanup force a collection.
* `calcite.log` includes the server's own TPS and MSPT samples, requested every ten seconds.
* `cpu-*.pprof` records 30 seconds during each steady phase. `heap-*.pprof` records live allocations. The suffix counts ten-second intervals since bridge startup. Use `go tool pprof -top -cum FILE` for cumulative costs.
