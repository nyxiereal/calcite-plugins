# Build and test a plugin

Run these commands at the repository root on Linux. Use the plugin ID in the [plugin list](../README.md) for Make targets, folder names and server commands. For example, Timberline still uses `timber`.

```sh
make setup
make timber
make test-timber
```

The bundle lands in `plugins/timber/build/timber-<version>.calcite`. Keep it packed. The [Timberline guide](../plugins/timber/README.md#install) lists the permissions it needs on a server.

## Tools

Install Git, curl, Make and Python 3.11 or newer. For Rust plugins, install [rustup](https://rustup.rs). [Setup](../tools/setup.sh) downloads Calx, the Calcite source and server, and Mojang's server jar into `.toolchain/`. Run it again after [versions.env](../versions.env) changes. You can build without a separate Calcite checkout.

| Plugin | Build | What the tests run |
| --- | --- | --- |
| [Timberline](../plugins/timber/README.md#build-and-test) | Calx to WebAssembly, with lld | A Calcite server with two clients, including one who should never see the other's tree preview |
| [Hitch](../plugins/hitch/README.md#build-and-test) | Calx to WebAssembly, with lld | Three clients check the lead, the pull and when the rope disappears |
| [Touchstone](../plugins/touchstone/README.md#build) | Calx to WebAssembly, with lld | Movement and timing checks against both native and WebAssembly builds |
| [Doublespar](../plugins/vivecraft/README.md#build-and-test) | Native Calx | A server with a VR player, a desktop Vivecraft player and a vanilla player |
| [Causeway](../plugins/discord_bridge/README.md#build-and-test) | Rust to WebAssembly, with Clang for one assembly file | Calcite and a local Discord stand-in. Install Python's `websockets` package |
| [Phonolite](../plugins/voicechat/README.md#build-and-test) | Native Rust | Calcite with simulated voice clients. Install OpenSSL |
| [Isthmus](../plugins/isthmus/README.md#build-and-test) | Native Rust with an embedded Go 1.27 bridge, Linux x64 only | Local Calcite servers and NetherNet clients. Install a C compiler for the Go race detector and `flock` for packaging |
| [Ridgeline](../plugins/ridgeline/README.md#verify) | C with Clang and wasm-ld | Node.js simulates the host. The terrain baker also needs zlib, libzstd and Node.js with Zstandard support |
| [Aragonite](../plugins/aragonite/README.md#build) | Native C with Clang | Storage and codec tests with simulated disk failures. Install zstd |

Hitch, Phonolite and Causeway run their server tests through [testing/mc.py](../testing/mc.py). All Rust plugins use [rust-toolchain.toml](../rust-toolchain.toml). Phonolite and Causeway share [NBT code](../crates/nbt). Phonolite and Isthmus call native function tables. Causeway imports WebAssembly functions.

Isthmus uses its own clients. Run `make isthmus` to build the installable bundle and `make test-isthmus JOBS=2` to run the suites on separate loopback ports. Test bundles under `plugins/isthmus/build/tests/` are for local tests only. After changing Rust or Go dependencies, run `python3 tools/third_party.py isthmus` to update the notices.

## Run a focused check

```sh
make -C plugins/discord_bridge chat.whitelist
make -C plugins/discord_bridge reload.stop
make -C plugins/discord_bridge stress.many_players
make -C plugins/voicechat pack
make -C plugins/voicechat late_channels
make -C plugins/isthmus restart
make -C plugins/isthmus e2e
make -C plugins/ridgeline test-bake
```

Pack Phonolite again after edits before running a single scenario. The full `make test-voicechat` target does this for you. To reduce contention on a busy machine, run one suite at a time with `make test-discord_bridge JOBS=2`. CI keeps failure logs in the corresponding `<id>-logs` artifact for seven days.

## Troubleshooting

### Chat disappears or a move gets rejected

Calcite limits how much time plugins get for each player's input in a tick. A line can appear in the server log without reaching Causeway's queue. A move can fail before Touchstone sees it. The [shutdown test](../plugins/discord_bridge/tests/test_reload.py) and [movement tests](../plugins/touchstone/tests/touchstone.calx) give bursts of simulated input a longer budget. Check delivery under the server's usual budget separately.

Use the [local Discord stand-in](../plugins/discord_bridge/tests/fake_discord.py) for tests. A real bot can post startup messages and test chat to every linked channel.

### Voice fails on join or the server crashes on shutdown

Fabric can request a voice key before it announces the channels it reads. Calcite can drop the reply without reporting an error. [Phonolite retries the welcome](../plugins/voicechat/src/hub.rs) until the client uses the key or retries run out. The `late_channels` scenario exercises that order.

For a native Rust plugin with the `live` capability, keep [the Calx runtime hooks](../plugins/voicechat/src/calx.rs) around host calls. Without `calx_plugin_info` and the call boundaries, the host can retain data in a plugin heap that disappears on unload. Check both reload and shutdown after changing the bindings.

### A VR teleport disconnects players on another Minecraft version

[Doublespar](../plugins/vivecraft/vivecraft.calx) uses `player_teleport` for players. Calling `live_entity_place` sends packets before Refract can translate them. Test with a client that needs translation as well as one on the server's version.

### Distant terrain stalls under load

[Verify the encoded packets](../plugins/ridgeline/README.md#verify) first. Then connect enough clients to match the server's busiest period. Check that each client keeps receiving new sections. In a test of the prepared terrain build, three clients received terrain normally. With fourteen, some stopped receiving sections. A growing total can hide a stalled player.

After a world reset or an offline edit, [clear or rebuild the terrain cache](../plugins/ridgeline/README.md#prepare-and-reuse-local-terrain). Files use coordinates and can serve terrain from the previous world.

See [release instructions](releases.md) for packaging and publishing.
