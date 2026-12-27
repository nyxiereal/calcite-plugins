# Calcite plugins

Plugins for [Calcite](https://calcitemc.com), a Minecraft server written from scratch.

| | Plugin | What it does | ID |
| --- | --- | --- | --- |
| <img src="plugins/timber/art/icon.png" alt="" width="48"> | [Timberline](plugins/timber) | Crouch and chop one log to fell the whole tree | `timber` |
| <img src="plugins/ridgeline/art/icon.png" alt="" width="48"> | [Ridgeline](plugins/ridgeline) | Distant terrain for Distant Horizons and Voxy | `ridgeline` |
| <img src="plugins/voicechat/art/icon.png" alt="" width="48"> | [Phonolite Voice Chat](plugins/voicechat) | Proximity voice for players with Simple Voice Chat | `voicechat` |
| <img src="plugins/discord_bridge/art/icon.png" alt="" width="48"> | [Causeway Discord Bridge](plugins/discord_bridge) | Chat between Minecraft and Discord | `discord_bridge` |
| <img src="plugins/touchstone/art/icon.png" alt="" width="48"> | [Touchstone](plugins/touchstone) | Anti-cheat for survival servers | `touchstone` |
| <img src="plugins/vivecraft/art/icon.png" alt="" width="48"> | [Doublespar for Vivecraft](plugins/vivecraft) | VR players with real hands, bows and crawling | `vivecraft` |
| <img src="plugins/aragonite/art/icon.png" alt="" width="48"> | [Aragonite](plugins/aragonite) | Worlds in about a sixth of the space. Experimental, and no Calcite release can run it yet | `aragonite` |

Install one with `/plugin install <ID>` in the server's console once the [store](https://calcitemc.com/plugins) lists it, or take its `.calcite` file from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) and put it in `plugins/`.

## Build and test

On Linux you need Make, Clang with lld, Python 3 and Rust. Each plugin's README names what else it needs.

```sh
make setup          # downloads the Calcite and Calx in versions.env to .toolchain/
make timber         # packs a plugin for this machine
make test-timber    # its tests, on a real server
make                # lists the rest
```

`make setup` also downloads Mojang's server from Mojang, which the tests read.

## Release

Raising a plugin's version publishes it.

```sh
python3 tools/plugins.py bump timber 0.3.0 "What's new, for the store and the release page."
```

Commit that and push it to `main`. CI tests the plugin on a real server, builds it for every platform, submits it to the store and makes a GitHub release with the tag `timber-v0.3.0`. The store shows a version once its team has approved it. An approved version can't be replaced, so a fix needs a new number.

`plugins.toml` says which plugins are held back and describes their pictures. Aragonite is, until a Calcite release can run it. A daily job sends the icons, banners and screenshots that the store doesn't have yet.

## Folders

| Folder | What's in it |
| --- | --- |
| `plugins/<id>` | One plugin, with its manifest, sources, tests and art |
| `crates/nbt` | NBT for the plugins in Rust |
| `testing` | The test server and client that the Python tests share |
| `tools` | Setup, versions, publishing and the program that draws the art |

## Licence

[MIT](LICENSE), except Doublespar, which is [LGPL-3.0](plugins/vivecraft/LICENSE) like Vivecraft. The banners' lettering is Bricolage Grotesque, under the SIL Open Font License.

These plugins aren't made or endorsed by Mojang, Discord or the authors of the mods they work with.
