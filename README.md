# Calcite plugins

Plugins for [Calcite](https://calcitemc.com), a Minecraft server written from scratch.

| | Plugin | What it does | ID |
| --- | --- | --- | --- |
| <img src="plugins/timber/art/icon.png" alt="" width="48"> | [Timberline](plugins/timber) | Crouch and chop one log to fell the whole tree | `timber` |
| <img src="plugins/hitch/art/icon.png" alt="" width="48"> | [Hitch](plugins/hitch) | Offer another player a lead and pull them along | `hitch` |
| <img src="plugins/followers/art/icon.png" alt="" width="48"> | [Followers](plugins/followers) | Bring pets, allays and your mount along when you teleport | `followers` |
| <img src="plugins/headpat/art/icon.png" alt="" width="48"> | [Headpat](plugins/headpat) | Crouch and right-click to pat players, dogs, cats and parrots | `headpat` |
| <img src="plugins/turn/art/icon.png" alt="" width="48"> | [Turn](plugins/turn) | Villagers killed by zombies always become zombie villagers | `turn` |
| <img src="plugins/ridgeline/art/icon.png" alt="" width="48"> | [Ridgeline](plugins/ridgeline) | Distant terrain for Distant Horizons and Voxy | `ridgeline` |
| <img src="plugins/voicechat/art/icon.png" alt="" width="48"> | [Phonolite Voice Chat](plugins/voicechat) | Shared proximity chat and groups for Simple Voice Chat and Plasmo Voice | `voicechat` |
| <img src="plugins/discord_bridge/art/icon.png" alt="" width="48"> | [Causeway Discord Bridge](plugins/discord_bridge) | Chat between Minecraft and Discord | `discord_bridge` |
| <img src="plugins/touchstone/art/icon.png" alt="" width="48"> | [Touchstone](plugins/touchstone) | Anti-cheat for survival servers | `touchstone` |
| <img src="plugins/vivecraft/art/icon.png" alt="" width="48"> | [Doublespar for Vivecraft](plugins/vivecraft) | VR players with real hands, bows and crawling | `vivecraft` |
| <img src="plugins/aragonite/art/icon.png" alt="" width="48"> | [Aragonite](plugins/aragonite) | Worlds in about a quarter of the space. Experimental, and no Calcite release can run it yet | `aragonite` |

Install one with `/plugin install <ID>` in the server's console once the [store](https://calcitemc.com/plugins) lists it, or take its `.calcite` file from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) and put it in `plugins/`.

## Documentation

Each plugin name above opens its installation guide, settings and tests. The guides on `main` describe the code here. For an older release, select its Git tag, such as [timber-v0.2.1](https://github.com/nyxiereal/calcite-plugins/blob/timber-v0.2.1/plugins/timber/README.md).

- [Build and test](docs/development.md) lists dependencies, individual test commands and fixes for common problems.
- [Release a plugin](docs/releases.md) covers version bumps, store listings, images and failed submissions.

## Build one plugin

Run these commands at the repository root. Replace `timber` with another ID from the table.

```sh
make setup
make timber
make test-timber
```

The bundle is in `plugins/timber/build/`. Run `make` without a target to list the available commands.

## Licence

All plugins use the [GNU GPL version 3 only](plugins/LICENSE). The shared library and build tools use the [MIT licence](LICENSE). Third-party code retains its own licences. The banners use Bricolage Grotesque under the SIL Open Font License.

These plugins aren't made or endorsed by Mojang, Discord or the authors of the mods they work with.
