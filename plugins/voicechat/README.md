<img src="art/banner.png" alt="Phonolite Voice Chat" width="640">

# Phonolite Voice Chat

Players with [Simple Voice Chat](https://modrinth.com/plugin/simple-voice-chat) or [Plasmo Voice](https://modrinth.com/mod/plasmo-voice) can talk on the same [Calcite](https://github.com/ellipog/calcite) server. Install one voice mod on each client. Players without either mod can still join.

Phonolite listens on one UDP port. It decrypts each speaker's Opus frames and encrypts them for each listener without re-encoding the audio. The server can hear the audio. Each connection has its own key.

![Two players seen in the game, each with a speaker icon beside their name](docs/speaking.png)

*Two players talking, as a third one with the mod sees them.*

## What it does

- Players hear each other by distance and direction. Whispers carry less far.
- Use the Simple Voice Chat group menu or the shared `/groups` commands. Groups can have passwords and permission requirements.
- `/voicechat invite` sends an invitation that the other player accepts with a click.
- Spectators hear players. Players hear spectators only if you allow it.
- Operators can speak farther away with Priority or broadcast to a radius, world or the whole server.
- Sculk sensors and wardens can react to speech. This is off by default.
- Voice has a thread of its own, so a slow tick doesn't make it stutter.
- Players stay in their groups across a reload or `/restart`. After 20 ticks, Phonolite removes anyone still offline from non-persistent groups.

## Compatibility

Phonolite speaks Simple Voice Chat protocols 20 and 21 and Plasmo Voice v2. Both mods use mono Opus at 48 kHz. Plasmo players can bind Whisper, Groups, Priority and Broadcast in the Activation tab. The server advertises the activations each player can use.

The following features are outside this plugin.

- Java server add-ons, the optional Plasmo Groups client GUI and cross-server proxy channels. Use the built-in settings and commands on each Calcite server.
- Simple Voice Chat volume categories for third-party add-ons.
- Kicking players who don't have the mod (`force_voice_chat`).
- Sharing the game's port (`port = -1`). Voice needs a UDP port of its own.
- Attaching a voice icon to the entity a spectator watches. Phonolite sends the spectator's position as Calcite moves them with the camera.

## Install

You need Calcite with plugin API 1.22 on 64-bit Linux (x86 or ARM) or Windows.

1. Run `/plugin install voicechat` in the server console to install it from the [store](https://calcitemc.com/plugins/voicechat). Or download the newest `voicechat` bundle from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) and put it in `plugins/`, still packed.
2. This is a native plugin, so it can do anything the server can. If `calcite.properties` has `require-trusted-plugins=true`, add `voicechat` to `trusted-plugins`.
3. Open UDP port 24454 in your firewall, and forward it if your server is behind a router.
4. Restart the server. The log says `Voice chat listens on UDP port 24454`.

If the port is taken, the log says so, and the plugin tries again until it's free.

### Behind a proxy or a tunnel

Velocity and most tunnels carry only the game's TCP connection. Set `voice_host` to an address that reaches this server's UDP port, such as `"voice.example.org:24454"`. Several servers behind one proxy need a different `port` each.

## Settings

`plugins/voicechat/config.toml` is made at the first start. Apply changes with `/plugin reload voicechat`.

| Setting | Default | What it does |
|---|---|---|
| `port` | `24454` | The UDP port |
| `bind_address` | `""` | The IP address to listen on. Empty is all of them |
| `voice_host` | `""` | Where clients connect. Set a host, a port or `host:port`. Empty is the address they joined with |
| `enable_plasmo` | `true` | Accept Plasmo Voice clients on the same port |
| `max_voice_distance` | `48.0` | How far away players hear each other, in blocks |
| `enable_whisper` | `true` | Allow whispers on both mods |
| `whisper_distance` | `24.0` | Simple Voice Chat whisper range in blocks, capped at `max_voice_distance` |
| `whisper_percent` | `50` | Percentage of the speaker's current Plasmo proximity range, 1 to 100 |
| `enable_priority` | `true` | Allow priority speech |
| `priority_distance` | `128` | Maximum priority range, 1 to 1024 blocks |
| `priority_default_distance` | `48` | Starting priority range, capped at `priority_distance` |
| `enable_broadcast` | `true` | Allow broadcasts with `/vbroadcast` or `/vbc` |
| `broadcast_range` | `-1.0` | How far away audio is sent to, in blocks. `-1.0` is as far as it can be heard |
| `enable_groups` | `true` | Players can make and join groups |
| `allow_recording` | `true` | Advertise recording support to Simple Voice Chat |
| `spectator_interaction` | `false` | Players near a spectator hear them |
| `spectator_icon` | `true` | Show the speaker icon at a spectator's position on Plasmo Voice |
| `enable_sculk` | `false` | Send a vibration at most twice a second per audible speaker |
| `sculk_sneaking` | `true` | Speech also makes vibrations while sneaking |
| `sculk_threshold_db` | `-30.0` | Minimum level for a vibration, -60 to 0 dB |
| `sculk_event` | `"minecraft:eat"` | Game event to send at the speaker's position |
| `sculk_activations` | `["proximity", "priority", "whisper"]` | Add `"groups"` or `"broadcast"` only if you want those channels to reveal speakers to sensors and wardens |
| `codec` | `"VOIP"` | How clients encode voice. Choose `"VOIP"`, `"AUDIO"` or `"RESTRICTED_LOWDELAY"` |
| `mtu_size` | `1275` | The most bytes of audio in one packet |
| `keep_alive` | `1000` | Milliseconds between checks that a client is still there |
| `allow_pings` | `true` | Answers pings from outside the game, such as those of server lists |

## Groups

Run `/groups create name: Miners password: rock`, then `/groups invite Alex`. The invitation gives Alex a single-use code for this group. Anyone with permission can also use `/groups join Miners rock`. Group names can have spaces. Quote them when joining by name.

- In Simple Voice Chat, the normal microphone goes to the group. In an open group, people nearby hear it too. In an isolated group, members hear only one another.
- In Plasmo Voice, bind Groups to speak to the group. Proximity stays local. Isolated groups block proximity chat. The Groups volume list shows connected group members on either mod. Bind the two activations to different keys to avoid sending speech to both audiences.
- Groups disappear when empty unless you set `persistent:true`. Members of persistent groups rejoin automatically. Setting `persistent` to `false` removes members who are offline. The server saves persistent group passwords as plain text in its plugin data. Use a password you do not use elsewhere.
- Use `permissions: team.miner, team.builder` to require at least one of those permissions. For example, `/groups set permissions team.miner` changes the requirement. Use `/groups unset permissions` to remove it.

## Commands and permissions

| Command | What it does |
|---|---|
| `/voicechat help` | Lists the commands |
| `/voicechat test <player>` | Measures a player's voice connection |
| `/voicechat invite <player>` | Asks a player into your group |
| `/voicechat join <group> [<password>]` | Joins a group by its name or ID |
| `/voicechat leave` | Leaves your group |
| `/groups` or `/groups browse [page]` | Lists groups with clickable join links |
| `/groups create [flags]` | Creates a group with optional `name:`, `password:`, `persistent:` and `permissions:` flags |
| `/groups join`, `/groups invite`, `/groups leave` | Use the same groups as `/voicechat` |
| `/groups info` | Lists members and settings |
| `/groups set <flag> <value>` | Updates the group |
| `/groups unset password` or `/groups unset permissions` | Removes the password or permission check |
| `/groups transfer <player>`, `kick <player>`, `ban <player>`, `unban <player>` | Manages one member at a time |
| `/groups delete` | Disbands the group |
| `/voicechat priority [distance]` | Extends the Simple Voice Chat microphone range |
| `/vbc range <radius>`, `/vbc world minecraft:overworld`, `/vbc server` | Sets the Broadcast audience for Plasmo Voice. On Simple Voice Chat the normal microphone starts broadcasting immediately |
| `/vbc off` or `/voicechat normal` | Stops broadcasting and resets priority mode |

Simple Voice Chat keeps the selected mode until you turn it off, join a group, lose permission, disconnect or reload the plugin. Leave your group before selecting priority or broadcast on Simple Voice Chat. Broadcast audio plays at full volume anywhere in the selected area. The existing `broadcast_range` setting controls packet delivery for proximity chat.

| Permission | Who has it | What it allows |
|---|---|---|
| `voicechat.listen` | Everyone | Hearing others. Without it a player can't speak either |
| `voicechat.speak` | Everyone | Speaking |
| `voicechat.groups` | Everyone | Making and joining groups |
| `voicechat.admin` | Operators of level 2 | `/voicechat test` |
| `pv.activation.whisper`, `pv.activation.groups` | Everyone | Whispering and speaking to a group |
| `pv.activation.priority`, `pv.activation.broadcast` | Operators of level 2 | Priority and Broadcast |
| `pv.addon.broadcast.range`, `pv.addon.broadcast.world`, `pv.addon.broadcast.server` | Operators of level 2 | Select the corresponding broadcast scope |

A permissions plugin can change the defaults. Group nodes start with `pv.addon.groups.`. The `command` node opens `/groups`. Each action also has its own node, such as `create` or `join`. Members can invite and view info. Owners can edit and moderate. Operators get `flag.persistent`, `flag.permissions` and the `.all` overrides. `join.all` bypasses the group's permission list. Passwords and bans still apply.

## Build and test

Check the [build requirements](../../docs/development.md#tools). At the repository root, run `make setup` once, then `cd plugins/voicechat`.

- `make` packs `build/voicechat-<version>.calcite` for the machine you build on.
- `make all` builds it for all three platforms. It needs `aarch64-linux-gnu-gcc`, `x86_64-w64-mingw32-gcc` and Rust's targets for both.
- `make test` runs the unit tests, then real servers with clients made for the tests. It needs Python and OpenSSL.
- `make load` measures how much voice the voice thread carries.

Run `make pack` before individual scenarios. `make mixed` checks both Simple Voice Chat protocols against two Plasmo clients. `make activations vibrations persistent switches` checks permissions, distance, sculk and warden reactions, a cold restart and disabled settings.

What version 0.1.0 was tried with, on Calcite commit `5b0d4e606`:

- Two real clients on Minecraft 26.4.1 with Simple Voice Chat 2.6.28 and Fabric. A tone played into one microphone came out of the other client's speaker, from the right side, quieter with distance and silent past 48 blocks. Joining a group by command and by clicking an invitation worked too.
- Protocol 21, which Simple Voice Chat 2.7 speaks, has only been tried with test clients written from its source, as 2.7 isn't out yet.
- With 100 test clients connected and 10 of them speaking, the server's ticks took 1 ms on average.
- With 100 players in one place and 20 speaking, the voice thread sent 99,000 packets a second and lost none. It was busy 16% of the time on a desktop processor.
- The ARM and Windows libraries ran their unit tests and the load test under QEMU and Wine. Nobody has tried them in a server on such a machine yet.

## License

[GPLv3](LICENSE). [THIRD_PARTY.md](THIRD_PARTY.md) has the licenses of the crates in it.

Phonolite implements both protocols in Rust. It is independent of the Simple Voice Chat and Plasmo Voice projects. The built-in settings follow the Plasmo Voice [sculk](https://modrinth.com/mod/pv-addon-sculk), [spectator](https://modrinth.com/mod/pv-addon-spectator), [broadcast](https://modrinth.com/mod/pv-addon-broadcast), [groups](https://modrinth.com/mod/pv-addon-groups), [priority](https://modrinth.com/mod/pv-addon-priority) and [whisper](https://modrinth.com/mod/pv-addon-whisper) add-ons.
