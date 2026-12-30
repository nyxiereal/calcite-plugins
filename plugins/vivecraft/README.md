<img src="art/banner.png" alt="Doublespar for Vivecraft" width="640">

# Doublespar for Vivecraft

Lets [Vivecraft](https://www.vivecraft.org/) players play in VR on a [Calcite](https://github.com/ellipog/calcite) server, together with everybody else. Its name is an old one for Iceland spar, a clear calcite that shows everything twice, as a headset does. It was called Vivecraft for Calcite before, and its ID is still `vivecraft`.

It does on Calcite what [Vivecraft's Spigot plugin](https://github.com/Vivecraft/Vivecraft-Spigot-Extension) does on Paper.

![A VR player as somebody else with Vivecraft sees them, with the hands down and then raised](docs/hands.png)

*A VR player seen by another player who has Vivecraft: hands down, then raised.*

## What it does

- Players with Vivecraft see the real head and hands of VR players. That includes players who have the mod and play on a screen.
- Arrows, tridents, snowballs and other thrown items start at the hand and fly where it points. A bow drawn by hand shoots as hard as it's drawn.
- VR players can teleport by pointing at a place. The server checks the distance and that they fit there.
- Ducking down in the room makes the player crawl, also into gaps one block high.
- VR players can hit things while they hold up a shield.
- The client is told where damage came from, for haptic vests.
- Players can take the headset off and go on playing on their screen.

Players without Vivecraft can join as before. They see a VR player as an ordinary player.

`/vivecraft` lists who has the mod and whether they are in VR.

## What it doesn't do

- Using both hands as weapons, the climbing claws and jump boots, and Vivecraft's own limits on fights between VR and screen players.
- Vivecraft's settings for creeper range, mob reach and headshot damage.
- Raising a shield by holding it up in the room. Press the use button instead.
- Dropping items from the hand.
- Old Vivecraft versions that don't send a network version. Those players are told in chat to update.

## Install

You need Calcite with plugin API 1.22 on 64-bit Linux, x86 or ARM. For other systems, [build it](#build-and-test).

1. Run `/plugin install vivecraft` in the server console to install it from the [store](https://calcitemc.com/plugins/vivecraft). Or download the newest `vivecraft` bundle from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) and put it in `plugins/`, still packed.
2. This is a native plugin, so it can do anything the server can. If `calcite.properties` has `require-trusted-plugins=true`, add `vivecraft` to `trusted-plugins`.
3. Restart the server.

It's native because Calcite doesn't let WebAssembly plugins change a player's height, which crawling needs.

### Players on Minecraft 26.3

Calcite takes Minecraft 26.4.1. The newest Vivecraft, 1.3.19, is for 26.3. Until there is a newer one, install [Refract](https://github.com/TrygveDev/refract) on the server too, so players on 26.3 can join. This plugin works through Refract, and behind a Velocity proxy.

## Settings

`plugins/vivecraft/config.toml` is made at the first start. Run `/plugin reload vivecraft` in the server console to apply a change. A player's own client learns of it when they respawn, change worlds or join again.

| Setting | Default | What it does |
|---|---|---|
| `teleport` | `true` | VR players can teleport by pointing at a place |
| `teleport_distance` | `64` | The farthest one teleport goes, in blocks, 1 to 512 |
| `teleport_limited` | `false` | Holds survival players to the three limits below |
| `teleport_up` | `4` | Blocks up, 1 to 16 |
| `teleport_down` | `4` | Blocks down, 1 to 16 |
| `teleport_across` | `16` | Blocks across, 1 to 32 |
| `crawling` | `true` | Ducking down in the room makes the player crawl |
| `shoot_from_hand` | `true` | Shots and throws start at the hand |
| `switching` | `true` | Players can change between VR and their screen without joining again |
| `attack_while_blocking` | `true` | VR players can hit while they hold up a shield |
| `damage_direction` | `true` | Tells VR clients where damage came from |

With the defaults, a VR player in survival can cross 64 blocks in one hop. Set `teleport_limited = true` if that's unfair on your server.

## Build and test

Check the [build requirements](../../docs/development.md#tools). At the repository root, run `make setup` once, then `cd plugins/vivecraft`.

- `make` packs `build/vivecraft-<version>.calcite` for the machine you build on.
- `make test` runs the unit tests, then a server with three clients: one in VR, one with the mod on a screen and one without it.

Version 0.1.0 was also tried with the real Vivecraft 1.3.19 client on Minecraft 26.3, through Velocity and Refract. That was with Vivecraft's mode for running without a headset. Nobody has tried it with a headset yet.

## License

[GPLv3](LICENSE). Doublespar follows Vivecraft's message format and behavior. This project isn't made by the Vivecraft team.
