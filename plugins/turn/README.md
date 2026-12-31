<img src="art/banner.png" alt="A bitten apple and a potion on a shelf" width="640">

# Turn

When a zombie kills a villager on Easy, Normal or Hard, the villager becomes a zombie villager. Cure it to get its trades back. Husks, drowned, frostbites, zombie villagers and zombified piglins count too. Other deaths work as usual.

Turn leaves the server difficulty alone. Peaceful still removes hostile mobs and blocks zombie spawns.

## Install

Put the packed `.calcite` file from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) in `plugins/` and start Calcite. If `require-trusted-plugins=true`, add `turn` to `wasm-plugins` first. Players need no mod.

Turn uses Wasmtime and Calcite plugin API 1.20. It needs `events` to see the hit and death, `persistence` to match the last hit to a death on the same tick or the next and `world_write` to spawn the zombie villager.

## How it works

Calcite handles its own successful conversions. If a zombie kills a villager and Calcite reports a death, Turn replaces the dying villager during the death event. The replacement keeps the villager's name, profession, level, experience, gossip and existing offers. Babies stay babies. Calcite can still log the death. If the villager was riding in a boat or minecart, the replacement spawns outside the vehicle. Scoreboard teams do not carry over.

## Build and test

Run `make setup` once at the repository root, then `make test-turn`. The test loads the plugin during a local hot restart, lets a zombie attack a full-health librarian in a boat and checks the trades after curing. It also checks baby villagers, each zombie variant and unrelated deaths.
