<img src="art/banner.png" alt="A wolf and a cat in front of a portal" width="640">

# Followers

When you teleport, your standing wolves, cats and parrots come with you. Allays you gave an item to follow too. Ride a horse through a command teleport and you'll arrive on the same horse. Followers works with commands, portals and plugins that use Calcite's player teleport API.

Followers is an independent Calx implementation of [Serilum's Followers Teleport Too](https://www.curseforge.com/minecraft/mc-mods/followers-teleport-too). It uses Calcite's pet ownership and allay memories. It doesn't read other mods' custom taming or wandering data.

Sitting pets, leashed animals, passengers and animals carrying another rider stay behind. Only living mounts count. Boats and minecarts stay put. The default exclusion covers `minecraft:nautilus`. Zombie nautiluses can follow. Choose a destination with enough room for your animals. They arrive at your feet.

## Install

Put the packed file from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) in `plugins/`. On servers with `require-trusted-plugins=true`, add `followers` to `trusted-plugins` and start Calcite or run `/restart`. Players need no mod.

Followers uses Calcite API 1.22 and runs natively on Linux x64 and arm64. It needs `events`, `live` and `world_write` to check arrivals, move the original entities and protect them. It uses `console` for `tp` across dimensions and `execute` to check the rider is still nearby before `ride`. Queuing these commands lets Refract translate packets for older clients. Both commands use server UUIDs. The server logs each transfer and remount. Operators can also see these messages if console broadcasts and command feedback are on.

## Settings

Edit `plugins/followers/config.toml`, then run `/plugin reload followers`. Reloading clears pending trips and temporary damage protection.

| Setting | Default | Effect |
| --- | --- | --- |
| `radius` | `50` | Search within 1 to 256 blocks of the departure point |
| `cross_dimensions` | `true` | Take followers to other dimensions |
| `allays` | `true` | Bring allays that like you |
| `mounts` | `true` | Bring the animal you ride and put you back on it |
| `stay_behind` | `"minecraft:nautilus"` | Exclude these comma-separated entity IDs, even when ridden |
| `protect` | `true` | Cancel damage to animals after they arrive |
| `protection_seconds` | `20` | Protect them for 0 to 86400 seconds at 20 ticks per second |

Followers waits up to 100 ticks for the destination chunk. After a dimension change, it waits up to 40 more ticks for the mount to become visible within four blocks of you. It requests temporary loading tickets for the animals at the departure point. If the server runs out of tickets and unloads a chunk, its animals can stay behind. A cancelled teleport leaves them where they are.

## Build and test

Run `make setup` once at the repository root, then `make test-followers`. Three clients check ownership, sitting, distance, allays, riding, dimension changes, an End portal, reloads and damage protection.
