<img src="art/banner.png" alt="Two hikers hold a lead across a ravine" width="640">

# Hitch

Right-click another player with a lead in either hand. They have ten seconds to right-click you back. Once they accept, nearby players can see the rope too. Each player can join one pair at a time.

The lead pulls past six blocks and snaps past twelve. Either player can crouch to let go. Putting the lead away, leaving the world, dying or switching to spectator mode also ends the pull. You keep the lead. Watch your footing near cliffs. The rope can pull you over an edge.

## Install

Run `/plugin install hitch` in the server console to install it from the [store](https://calcitemc.com/plugins/hitch). Or put the packed `.calcite` file from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) in `plugins/` and start Calcite. Players need no mod.

Hitch runs on Wasmtime with Calcite plugin API 1.20. On servers with `require-trusted-plugins=true`, include `hitch` in `wasm-plugins`. Calcite grants `events`, `persistence`, `virtual` and `world_write` by default.

Hitch uses session data for offers and pairs. Reloading the plugin or restarting with `/restart` clears both. Two block displays draw the rope without adding mobs to the world.

## Build and test

Run `make setup` once at the repository root, then `make test-hitch`. The test loads the packed plugin on a local Calcite server. Three clients check the offer, both hands, rope length, pull direction, release, reload, `/restart` and disconnects.
