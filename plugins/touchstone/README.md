<img src="art/banner.png" alt="Touchstone" width="640">

# Touchstone

Touchstone is an anti-cheat for survival servers that run [Calcite](https://github.com/ellipog/calcite).

Calcite already refuses what vanilla refuses: moves of more than ten blocks, walking through walls, digging too fast and floating for four seconds. Touchstone checks what vanilla lets through. It works out how far vanilla's own client could have moved in each tick and refuses a move that goes further.

Start with `refuse = false`. Check the alerts for false positives for a few days before you turn on enforcement.

## Checks

| Check | What it catches | What happens |
| --- | --- | --- |
| `speed` | Moving sideways faster than vanilla can | Move refused |
| `fly` | Rising, hovering, stepping up a whole block, walking on air or water | Move refused |
| `ground` | Falling while claiming to stand, which avoids fall damage | Move refused |
| `timer` | A client whose clock runs more than 300 ms ahead | Move refused |
| `reach` | Hits beyond the weapon's reach along the line of sight | Hit refused |
| `noslow` | Moving at full speed while eating, drawing a bow or blocking | Move refused |
| `knockback` | Repeatedly ignoring a push the client acknowledged | Push reapplied |
| `aim` | Hits on something the player isn't looking at | Hit refused |
| `build` | Placing blocks without looking at them | Block refused |
| `dig` | Breaking blocks without looking at them | Break refused |
| `boat` | A boat or raft rising too high after one wind charge | Log the launch and stop the boat |
| `ore` | Digging from vein to vein of diamond or ancient debris through little rock | Staff are told |

Potions, enchantments, attributes, ice, water, slime, ladders, knockback, explosions, tridents, spears and fishing rods are allowed for. When something can't be read, the move is allowed.

It doesn't catch everything. A cheat that stays inside vanilla's limits, such as aim assistance or a few percent of extra speed in the air after a hit, gets through. Other vehicle movement and elytra flight go unchecked. For x-ray, also turn on Calcite's own anti-xray, which hides the ore from the client.

The combat and block checks try the previous and current look angles. When a turn arrives just after an action, Touchstone checks it against the original target and eye position. Reach accounts for the selected weapon and its attribute modifiers. Touchstone skips spear distance checks when it lacks a matching movement sample, such as when a mount carries the player.

Breaking a block without looking at it adds one point to the `dig` check. Breaking a block you face removes half a point. Touchstone normally refuses a blind break at five points.

For 200 ticks after a harvest, another plugin can break blocks for the player. Calcite identifies the plugin only after the harvest, so Touchstone lets one blind break at the limit finish before deciding what to do.

- If another plugin harvested the block, Touchstone ignores that break and checks the next one the same way.
- If the player harvested it, Touchstone records a violation and refuses further blind breaks at the limit.
- If a plugin cancelled the break, the block stays in place and the check waits for the next break.
- If the block broke without a harvest, as when digging stone by hand, Touchstone skips that break and resumes normal enforcement.

The `noslow` and `knockback` checks need `raw_packets` and a fresh login after installation. Touchstone reads the active hand from the server and checks how much the item slows the player. Knockback checks use the velocity sent to that player. Touchstone waits for a ping reply and three client ticks before judging the movement. It skips uncertain cases, including missing replies, obstacles and water.

The boat check follows a boat or raft for 32 ticks after a wind charge launches it over land or water. One charge can lift a stationary boat about 18 blocks. Touchstone checks every four ticks and stops its motion if it has risen more than 21 blocks. If the boat rises more than half a block in the next four ticks, Touchstone returns it and its riders to the last position it saw within the limit. Another blast can add a real boost, so it ends the check. With `refuse = false`, Touchstone only logs the coordinates and rise.

This check runs on the vehicle even when the driver uses Bedrock. Neither rider gets a violation or punishment. Servers with custom launch mechanics can set `off = ["boat"]`.

## Install

You need Calcite 1.0.0 or later with Minecraft protocol 779.

1. Run `/plugin install touchstone` in the server console to install it from the [store](https://calcitemc.com/plugins/touchstone). Or download the newest `touchstone` bundle from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) and put it in `plugins/`, still packed. Then restart.
2. If `require-trusted-plugins=true` is set in `calcite.properties`, add `touchstone` to `trusted-plugins` and grant this in `plugins/capabilities.toml`:

   ```toml
   [plugins.touchstone]
   grant = ["mine_as_player"]
   ```

Touchstone never mines for a player. Calcite asks for `mine_as_player` to hear which breaks came from another plugin, such as one that fells whole trees. `console` runs the kick command. `dynamic_worlds` lets Touchstone open the Shadow Realm. It uses `world_write` to build the cell, move prisoners and stop boats.

## Settings

The settings are in `plugins/touchstone/config.toml`.

| Setting | Default | Meaning |
| --- | --- | --- |
| `off` | `[]` | Checks to leave out, such as `["timer"]` |
| `refuse` | `true` | With `false`, Touchstone only reports violations |
| `player_alerts_only` | `false` | With `true`, player checks only alert staff. Boat corrections still follow `refuse`. |
| `shadow_realm` | `false` | Send players to the Shadow Realm instead of running `kick_command` |
| `kick_level` | `40` | The level at which Touchstone kicks or imprisons a player. Set it to `0` to disable both. |
| `kick_command` | `kick {player} Unfair advantage` | `{player}` is the name and `{uuid}` the UUID |
| `skip_bedrock` | `true` | Skips player checks for Floodgate players except `ore`. The boat check still runs. |
| `ore_veins` | `6` | Veins dug to before the `ore` check speaks up |
| `ore_rock` | `25` | Blocks of rock for each vein below which it does |

Each violation adds 1 to that check's level, or 2 for `ground`, `reach`, `aim`, `build` and `dig`. A level falls by 1 every five seconds. Staff are told from level 3.

Turn `timer` off while you use `/tick rate`, which changes how often clients move.

### Shadow Realm

Set `shadow_realm = true` to open `touchstone:shadow_realm`. Players who reach `kick_level` share a 16 by 16 block cell. The bedrock shell keeps out daylight. Prisoners have Darkness and hear a cave sound every 10 to 30 seconds. PvP is off in this dimension. Players can mine the blackstone floor and build anywhere inside except on the landing spot.

Prisoners see torches at light level 2 and glowstone at level 3. Light fades by one level per block. Sources at level 12 or below cast no light. A newly placed light can flash at full brightness for a few ticks. Crop growth and other server mechanics still use normal light levels.

Touchstone needs `raw_packets` to send these light updates. If the server denies that capability, Touchstone logs a warning and leaves block light unchanged.

Prisoners return to the cell after death, logout or a server restart. Use `/touchstone reset <name>` while the player is online to return them to their previous location. The `ore` and `boat` checks never send anyone there. Turning off `shadow_realm` or `refuse` ends confinement. Turning on `player_alerts_only` ends automatic sentences.

Staff can use `/touchstone jail <name> <reason>` even with `player_alerts_only = true` or `kick_level = 0`. Touchstone saves the sentence under the player's UUID. If the player is offline, it records their return point when they next join. Use `/touchstone player <name>` to check the sentence and reason. While the player is offline, `/touchstone reset <name>` cancels the sentence and keeps their check history.

## Commands and permissions

| Command | What it does |
| --- | --- |
| `/touchstone` | Lists online players with a level or a Shadow Realm sentence |
| `/touchstone player <name>` | Shows the sentence and, for online players, levels, totals and recent digging |
| `/touchstone jail <name> <reason>` | Sends a known player to the Shadow Realm now or on their next join |
| `/touchstone reset <name>` | Cancels the sentence and clears check history if the player is online |
| `/touchstone alerts` | Turns alerts off or on for you until you rejoin |

| Permission | Who has it | Meaning |
| --- | --- | --- |
| `touchstone.admin` | Operators, level 3 | May use the command |
| `touchstone.alerts` | Operators, level 2 | Sees alerts in chat |
| `touchstone.bypass` | Nobody | Is never checked |

Give `touchstone.bypass` to players in VR. Their hands move apart from their view, so `aim` and `reach` may be wrong about them.

## For other plugins

Touchstone fires the event `touchstone:violation` with `player`, `check` and `detail` before it acts. Cancel it to excuse the player, for example after your plugin launches them.

## Licence

Touchstone uses [GPLv3](LICENSE). See [GRIM.txt](GRIM.txt) for the checks adapted from GrimAC and the original Reach notice.

## Build

Check the [build requirements](../../docs/development.md#tools). At the repository root, run `make setup` once, then `cd plugins/touchstone`.

```sh
make         # build/touchstone-<version>.calcite
make test    # unit tests, then fair players and cheats against a real server
make bench LABFLAGS=--release
```

`make test` runs the plugin both as WebAssembly and natively. `CASE=rough SEED=<n>` plays random jumps over pillars for one seed.
