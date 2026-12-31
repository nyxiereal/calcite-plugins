<img src="art/banner.png" alt="Timberline" width="640">

# Timberline

Crouch and break the bottom log with an axe in survival. Timberline fells the connected logs in groups of up to eight so other plugins can check each break. Calcite handles protection, drops, enchantments and tool wear. Stand up to mine normally. Vanilla clients can join.

Keep the axe selected until the tree falls. If you raise a shield or dig another block, Timberline can resume the chop for up to 200 ticks after the first cut. Calcite reports a skipped protection check as a denial. Timberline asks Calcite to check that log again up to twice in smaller groups. A changed log or a third denial leaves that log in place. Timberline follows any remaining path through the other logs. If Calcite cuts a task short, the next tick retries it. Changing slots, switching tools or dying ends the chop. If you replace an axe in the same slot and dig again, Timberline cannot tell two axes apart when only their wear differs.

It was called Timber before. Its ID is still `timber`.

## Preview

Crouch and aim at a log with your axe. Only you see the golden outline. Look away, switch tools or stand up to clear it. Timberline samples your aim every four ticks and checks an unchanged target once per second. It reuses displays when the selection stays the same. Timberline adds up to 48 displays per sample.

The outline shows the candidate logs, including the first one. Timberline scans again when you break the log. Protection rules, changes to the tree and the axe durability reserve can reduce the actual harvest. The aim check assumes a crouching eye height of 1.27 blocks and reach of 4.5 blocks. It looks past grass, ferns, vines and thin snow layers. It treats other partial blocks as full cubes. Bedrock players joining through Geyser may miss the outline.

## Install

1. Run `/plugin install timber` in the server console to install it from the [store](https://calcitemc.com/plugins/timber). Or download the newest `timber` bundle from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) and put it in `plugins/`, still packed.
2. Merge this section into `plugins/capabilities.toml` to allow player mining beyond normal reach.

```toml
[plugins.timber]
grant = ["virtual", "persistence", "mine_as_player", "mine_from_origin"]
mining-origin-radius = 64
```

3. Start Calcite with plugin API 1.19 and Wasmtime. On servers that require trusted plugins, include `timber` in `wasm-plugins`.

Without `mining-origin-radius`, Calcite limits extra breaks to 16 blocks from the cut. When upgrading, check this grant and your existing `max_logs` setting.

## Configure

Edit `plugins/timber/config.toml` and restart. The defaults are below.

```toml
enabled = true
preview = true
require_axe = true
max_logs = 256
max_distance = 64
min_leaves = 3
max_leaves = 512
reserve_durability = 1
logs_per_food = 10
max_food = 6
fast_decay = true
apple_percent = 1
```

Set `require_axe = false` to fell with any item that has a `minecraft:tool` component, such as a pickaxe. Calcite refuses extra breaks from an empty hand or a plain item, so those show no outline.

Set `preview = false` to disable the outline. The preview uses `virtual` for player-only block displays. Keep `persistence` enabled for large trees. Without it, Timberline sends one batch and cannot preview or resume a chop.

Timberline follows touching logs and bark blocks of the same wood at or above the cut, including diagonal branches. Any block whose name ends in `_log`, `_wood`, `_stem` or `_hyphae` counts, so trees from data packs work. Stripped wood counts as a wood of its own, so a chop does not spread from a tree into stripped beams. Giant mushrooms are left out.

A tree needs a rise of two blocks and at least three natural leaves touching the logs, of any kind. The minimum leaf count has a floor of one. Set `max_distance` between 1 and 64 blocks and `max_logs` between 1 and 1,024 logs, including the first. If the scan exceeds either limit, only the original block breaks. Touching trees and builds made of matching logs can join the same chop. Avoid crouching near log builds.

The durability reserve applies to extra breaks. Set it to zero for ordinary tool breakage. Timberline charges one food point per ten harvested logs, using fractional saturation first and rounding any remaining cost up to whole food points. One chop costs at most `max_food` points. Set `logs_per_food` to zero to disable the charge. A single ordinary break carries no plugin charge.

Ten ticks after the chop settles, Timberline starts checking the canopy in groups of 96 positions. It asks Calcite to decay up to `max_leaves` unsupported leaves, clamped to 1 through 512. It follows face-connected leaves of any kind. Persistent and supported leaves stay in place. Leaf decay keeps natural drops and costs no hunger or durability. Each queued oak or dark oak leaf gets a separate golden apple roll from 0 to 100 percent. Timberline spawns the bonus at that position only if it finds air or water there on the next tick. Disabling fast decay also disables bonus drops. Logging out cancels pending player tasks.

## Build and test

Check the [build requirements](../../docs/development.md#tools). At the repository root, run `make setup` once, then `cd plugins/timber`.

- `make` packs `build/timber-<version>.calcite`.
- `make test` runs the packed plugin on a server with two clients. It checks preview visibility, cleanup, the off switch, crouching, tools, canopy detection, a 51-block spruce, a dense canopy, interrupted chopping and decay tasks, a branched trunk, the 1,024-log limit, mixed leaves, shields, slow digs, a second axe during a chop, death during a chop, tools other than axes, a changed corner and a full changed layer, temporary and permanent denials, death while crouching, saturation, wear, leaf decay, guaranteed apple drops, the log cap and durability reserve.
