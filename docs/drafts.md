# Unreleased plugin changes

These notes describe separate development builds found during the move to this repository. The settings below are absent from the corresponding versions listed here. Use the linked plugin guides for installation. When porting a change, move its instructions into the plugin guide with the code and remove the draft.

## Timberline, larger trees

The separate Timber 0.3.0 build differs from [Timberline 0.2.1](../plugins/timber/README.md). Its defaults change as follows.

| Setting | 0.2.1 | Development build |
| --- | --- | --- |
| `max_logs` | 64 | 256, configurable up to 1,024 |
| `max_distance` | Fixed at 16 blocks | 64, configurable from 1 to 64 |
| `max_leaves` | 256 | 512 |
| `max_food` | No cap per chop | 6 food points per chop |

The larger search radius also needs `mining-origin-radius = 64` under `[plugins.timber]` in the server's `plugins/capabilities.toml`. Without it, Calcite limits the extra breaks to 16 blocks from the cut.

The draft follows matching logs and bark, including data pack blocks ending in `_log`, `_wood`, `_stem` or `_hyphae`. It counts natural leaves of any species and treats stripped wood separately. Breaking another block during a chop queues the remaining logs again.

Check the outline in a client. The draft writes the display's block state with `id` and `properties`. The [existing test](../plugins/timber/integration.calx) counts displays, which cannot tell whether the client drew a log.

## Ridgeline, prepared terrain

The separate `feat/faster-prepared-terrain` branch adds options absent from [Ridgeline 0.4.0](../plugins/ridgeline/README.md). It also differs from the imported `perf/ridgeline-section-pipeline` branch.

- `default_bandwidth` overrides the Distant Horizons default of 500 KB/s for clients that still request that rate. Zero keeps their limit.
- The draft baker omits hidden Overworld caves by default. Set `caves = 0` for matching live sections, or export `BAKE_CAVES=1` when baking and keep `caves = 1`.
- For a snapshot of a running server, the baker accepts `BAKE_SINCE` for the server's last start and `BAKE_COPIED` for the snapshot time, both in Unix seconds. Ridgeline uses them to detect edits since the copy.

Check live and prepared sections at the same coordinates, then [test several clients at once](development.md#distant-terrain-stalls-under-load).

## Causeway, Discord whitelist

The separate whitelist draft adds `/whitelist <player>` to [Causeway 0.1.1](../plugins/discord_bridge/README.md). It defaults to off. Enabling it requires `enabled = true` under `[whitelist]` and the plugin's `console` capability.

Discord initially shows the command to members with Kick Members. The bridge checks for Kick Members, Ban Members, Moderate Members or Administrator. It looks up the Java player through Mojang, then runs `whitelist add` with the returned name. The draft's `advanced.profiles_url` selects the lookup service.

The caller gets a private reply and the server logs who made the request. The bridge can tell that Calcite accepted a command, but it cannot read the result. Verify the whitelist on the server. This lookup does not cover Bedrock players joining through Geyser.
