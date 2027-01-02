<img src="art/banner.png" alt="A hand over a dog, with a cat and a parrot waiting their turn" width="640">

# Headpat

Crouch and right-click with an empty main hand to pat another player, a dog, a cat or a parrot. Hold the button to keep going. A hand comes down on their head, hearts rise and pets answer with a sound. A patted player also reads who it was above their hotbar.

![Left: a player without a mod pats a dog. Right: a player with the PatPat mod pats another player](docs/pats.png)

Players need no mod. Those who have [PatPat](https://modrinth.com/mod/patpat) see its animation in place of the hand. The pats they give to players, dogs, cats and parrots reach everyone else. Their pats on other mobs stay on their own screen.

- A pat doesn't make a pet sit or stand up. Right-click without crouching for that.
- Wild wolves and stray cats can be patted too. Parrots on a shoulder can't.
- Invisible players can't be patted, so a hand won't give them away.
- Everyone within 48 blocks can see a pat.

## Install

Put the packed `.calcite` file from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) in `plugins/` and start Calcite. If `require-trusted-plugins=true`, add `headpat` to `wasm-plugins` first. Calcite doesn't grant `modded_clients` by itself in that mode. Without it Headpat still works, but players with PatPat see the hand, and nobody sees the pats they give. Grant it in `plugins/capabilities.toml`.

```toml
[plugins.headpat]
grant = ["modded_clients"]
```

Headpat uses Wasmtime and Calcite plugin API 1.20. It needs `events` to see the click, `virtual` to show the hand, `persistence` to remember for the session who is patting and who has the mod and `modded_clients` to talk to PatPat.

After the first install, players who were already online may need to rejoin before the pats they give with PatPat reach others.

## How it works

The hand is seven block displays that exist only in packets, so nothing is added to the world. They go away six ticks after the last pat. Headpat tells PatPat it is a 1.0.0 server, and the mod then names entities by UUID. The server checks that the entity is within six blocks, visible and of a kind that can be patted. Each player can start a pat every three ticks.

Headpat is an independent Calx implementation inspired by [PatPat](https://github.com/LopyMine/PatPat) and [Online PatPat](https://modrinth.com/mod/online-patpat). It contains none of their code or artwork. It doesn't use Online PatPat's relay.

## Build and test

Run `make setup` once at the repository root, then `make test-headpat`. Six scenarios run side by side, each on its own Calcite server with two vanilla clients and one that speaks PatPat's protocol. They check pets, players, the mod, leaving in the middle of a pat, a reload with a hot restart, and a server that grants no `modded_clients`. To run one, name it: `python3 test_headpat.py mod`, with the environment `make` sets.
