<img src="art/banner.png" alt="Phonolite Voice Chat" width="640">

# Phonolite Voice Chat

Lets players who have the [Simple Voice Chat](https://modrinth.com/plugin/simple-voice-chat) mod talk to each other on a [Calcite](https://github.com/ellipog/calcite) server. Phonolite is a rock that rings when it's struck. The plugin was called Simple Voice Chat for Calcite before, and its ID is still `voicechat`.

It does on Calcite what the mod's own Bukkit plugin does on Paper. Players without the mod join and play as before.

![Two players seen in the game, each with a speaker icon beside their name](docs/speaking.png)

*Two players talking, as a third one with the mod sees them.*

## What it does

- Players hear each other by distance and direction. Whispers carry less far.
- Players can make groups in the mod's menu, with a password if they like. All three kinds work: normal, open and isolated.
- `/voicechat invite` sends an invitation that the other player accepts with a click.
- Spectators hear players. Players hear spectators only if you allow it.
- Voice is encrypted between each player and the server, with a new key for each connection.
- Voice has a thread of its own, so a slow tick doesn't make it stutter.
- Players stay in their groups when you reload the plugin or restart the server with `/restart`.

## What it doesn't do

- Clients older than Simple Voice Chat 2.6. Those players are told in chat which version they need.
- Addons made for the mod's server API, such as recorders, radios and bots. That API is Java.
- Volume categories, which only those addons use.
- Kicking players who don't have the mod (`force_voice_chat`).
- Sharing the game's port (`port = -1`). Voice needs a UDP port of its own.
- Hearing from the place of the mob or player that a spectator looks through (`spectator_player_possession`).

## Install

You need Calcite with plugin API 1.22 on 64-bit Linux (x86 or ARM) or Windows.

1. Run `/plugin install voicechat` in the console, once the [store](https://calcitemc.com/plugins/voicechat) lists it. Or download the newest `voicechat` bundle from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) and put it in `plugins/`, still packed.
2. This is a native plugin, so it can do anything the server can. If `calcite.properties` has `require-trusted-plugins=true`, add `voicechat` to `trusted-plugins`.
3. Open UDP port 24454 in your firewall, and forward it if your server is behind a router.
4. Restart the server. The log says `Voice chat listens on UDP port 24454`.

If the port is taken, the log says so, and the plugin tries again until it's free.

### Behind a proxy or a tunnel

Velocity and most tunnels carry only the game's TCP connection. Set `voice_host` to an address that reaches this server's UDP port, such as `"voice.example.org:24454"`. Several servers behind one proxy need a different `port` each.

## Settings

`plugins/voicechat/config.toml` is made at the first start. The names are the same as in the mod's own server settings. Apply changes with `/plugin reload voicechat`.

| Setting | Default | What it does |
|---|---|---|
| `port` | `24454` | The UDP port |
| `bind_address` | `""` | The IP address to listen on. Empty is all of them |
| `voice_host` | `""` | Where clients connect: a host, a port or `host:port`. Empty is the address they joined with |
| `max_voice_distance` | `48.0` | How far away players hear each other, in blocks |
| `whisper_distance` | `24.0` | How far away a whisper is heard, in blocks |
| `broadcast_range` | `-1.0` | How far away audio is sent to, in blocks. `-1.0` is as far as it can be heard |
| `enable_groups` | `true` | Players can make and join groups |
| `allow_recording` | `true` | Players can record with their client |
| `spectator_interaction` | `false` | Players near a spectator hear them |
| `codec` | `"VOIP"` | How clients encode voice: `"VOIP"`, `"AUDIO"` or `"RESTRICTED_LOWDELAY"` |
| `mtu_size` | `1275` | The most bytes of audio in one packet |
| `keep_alive` | `1000` | Milliseconds between checks that a client is still there |
| `allow_pings` | `true` | Answers pings from outside the game, such as those of server lists |

## Commands and permissions

| Command | What it does |
|---|---|
| `/voicechat help` | Lists the commands |
| `/voicechat test <player>` | Measures a player's voice connection |
| `/voicechat invite <player>` | Asks a player into your group |
| `/voicechat join <group> [<password>]` | Joins a group by its name or ID |
| `/voicechat leave` | Leaves your group |

| Permission | Who has it | What it allows |
|---|---|---|
| `voicechat.listen` | Everyone | Hearing others. Without it a player can't speak either |
| `voicechat.speak` | Everyone | Speaking |
| `voicechat.groups` | Everyone | Making and joining groups |
| `voicechat.admin` | Operators of level 2 | `/voicechat test` |

A permissions plugin can change who has them.

## Build and test

You need [Rust](https://rustup.rs). Run `make setup` in the repository's root folder once. It downloads the Calcite and Calx that [versions.env](../../versions.env) names.

- `make` packs `build/voicechat-<version>.calcite` for the machine you build on.
- `make all` builds it for all three platforms. It needs `aarch64-linux-gnu-gcc`, `x86_64-w64-mingw32-gcc` and Rust's targets for both.
- `make test` runs the unit tests, then real servers with clients made for the tests. It needs Python and OpenSSL.
- `make load` measures how much voice the voice thread carries.

What version 0.1.0 was tried with, on Calcite commit `5b0d4e606`:

- Two real clients on Minecraft 26.4.1 with Simple Voice Chat 2.6.28 and Fabric. A tone played into one microphone came out of the other client's speaker, from the right side, quieter with distance and silent past 48 blocks. Joining a group by command and by clicking an invitation worked too.
- Protocol 21, which Simple Voice Chat 2.7 speaks, has only been tried with test clients written from its source, as 2.7 isn't out yet.
- With 100 test clients connected and 10 of them speaking, the server's ticks took 1 ms on average.
- With 100 players in one place and 20 speaking, the voice thread sent 99,000 packets a second and lost none. It was busy 16% of the time on a desktop processor.
- The ARM and Windows libraries ran their unit tests and the load test under QEMU and Wine. Nobody has tried them in a server on such a machine yet.

## License

[MIT](LICENSE). [THIRD_PARTY.md](THIRD_PARTY.md) has the licenses of the crates in it.

This project isn't made by the author of Simple Voice Chat and has none of the mod's code. It speaks the mod's network protocol, written anew.
