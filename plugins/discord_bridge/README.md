<img src="art/banner.png" alt="Causeway Discord Bridge" width="640">

# Causeway Discord Bridge

A Calcite plugin that links chat on a Minecraft server with channels on Discord, through a bot of your own.

- Players' messages appear in Discord under their own names, with the faces of their skins.
- Messages from Discord appear in the game with display names, role colours, clickable links, replies, attachments and stickers.
- Joins, leaves, deaths, advancements, and the server's start and stop are sent to Discord. You can reword each one or turn it off.
- `/players` in Discord lists who is online. The bot's status line shows how many are.

It's written in Rust and runs as one sandboxed WebAssembly file. It needs plugin API 1.20 or newer and was tested on Calcite 1.0.0 for Minecraft 26.4.1.

This is an early version. Most of its tests run real servers against a stand-in for Discord. With the real Discord, only the login, messages from Discord to the game, and the server's start message have been tried.

## Install

Run `/plugin install discord_bridge` in the server console to install it from the [store](https://calcitemc.com/plugins/discord_bridge). Or download the newest `discord_bridge` bundle from the [releases](https://github.com/nyxiereal/calcite-plugins/releases) and put it in `plugins/`, still packed. Then follow these steps. The plugin was called Discord Bridge before, and its ID is still `discord_bridge`.

### 1. Make the bot

Use a dedicated Discord application. Causeway replies to every slash command it receives, including commands it does not recognize. Sharing an application with another bot can cause both bots to answer the same command.

1. Open Discord's [developer portal](https://discord.com/developers/applications) and create an application.
2. On its **Bot** page, turn on **Message Content Intent**. Without it Discord sends messages with no text in them.
3. On the same page, press **Reset Token** and copy the token. Whoever has it controls the bot.
4. On the **OAuth2** page, under URL Generator, tick the scopes `bot` and `applications.commands` and the permissions below. Open the address it makes, and add the bot to your Discord server.

| Permission | What it's for |
| --- | --- |
| View Channels | Reading the linked channels. Always needed. |
| Manage Webhooks | Sending chat with players' names and faces. The bot makes one webhook in each linked channel. |
| Send Messages | Sending chat under the bot's own name when it may not manage webhooks. |
| Manage Channels | Only for `topic`, which is off by default. |

The bot asks for two gateway intents: Guild Messages and Message Content.

### 2. Grant permissions

After installation, start the server. The plugin writes `plugins/discord_bridge/config.toml`.

With `require-trusted-plugins=true` in `calcite.properties`, grant the plugin its capabilities in `plugins/capabilities.toml` too:

```toml
[plugins.discord_bridge]
grant = ["net_http", "sockets", "data_folder"]
```

Add `"console"` only if you turn on `[whitelist]` or `[console]`.

### 3. Link a channel

Put the token in `config.toml`, or by itself in a file named `token.txt` in the same folder. A sandboxed plugin can't read environment variables, so to use a secret from one, have your start script write it to `token.txt`.

To get a channel's ID, turn on Developer Mode in Discord's advanced settings, then right-click the channel. Add it to the file:

```toml
[[channels]]
id = "123456789012345678"
```

Run `/discord reload`, then `/discord status`:

```
Connected to Discord
#game-chat: as players, through a webhook
12 messages sent, 4 received
```

If your server records its inputs for replays, turn that off or delete the recordings before you share them. They can hold what the plugin receives, and that includes the token.

## Commands

| Command | Where | Who | Does |
| --- | --- | --- | --- |
| `/discord status` | Game, console | `discord_bridge.status`, operators of level 2 | Shows the connection, each channel, what waits and what was dropped. It never shows the token or a webhook's address. |
| `/discord reload` | Game, console | `discord_bridge.reload`, operators of level 3 | Reads `config.toml` again. If it has a mistake, the old settings stay and the reply says which line is wrong. |
| `/players` | Discord | Everyone | Lists who is online. |
| `/whitelist <player> [edition]` | Discord | Moderators with kick, ban or timeout permissions, and administrators | Adds a Java player by default. Bedrock needs the local helper. Off by default. |
| `/console <command>` | Discord | The roles you list | Runs a command on the server. Off by default. |

## Settings

`config.toml` has a comment on each of these. When an update adds a setting, the file gets it with its default.

| Setting | Default | What it does |
| --- | --- | --- |
| `token` | empty | The bot's token. When empty, `token.txt` is read. |

`[[channels]]`, once for each linked channel:

| Setting | Default | What it does |
| --- | --- | --- |
| `id` | none | The channel's ID, or a thread's. |
| `from_discord` | `true` | Shows the channel's messages in the game. |
| `chat` | `true` | Sends players' chat to the channel. |
| `events` | `true` | Sends what `[events]` describes to the channel. |
| `webhook_url` | empty | A webhook to send through. When empty, the bot uses its own. With a webhook and no token, the bridge only sends. For a thread, use a webhook of the channel it's in. |

`[to_discord]`:

| Setting | Default | What it does |
| --- | --- | --- |
| `username` | `{name}` | The name on a player's messages. |
| `avatar_url` | `https://mc-heads.net/avatar/{skin}/128` | The face. `{texture}` is the skin's texture hash, `{uuid}` the player's UUID and `{name}` their name. `{skin}` is the first of these that is known: the texture, a Mojang or Bedrock UUID, or the name. Offline-mode players usually have only a name. |
| `server_name`, `server_avatar_url` | `Minecraft`, empty | The name and picture on the server's own messages. |
| `markdown` | `false` | Lets players use Discord's Markdown. |
| `partial_chat` | `false` | Sends chat that another plugin hid from some players, such as a staff chat. |
| `ping_everyone`, `ping_roles`, `ping_users` | `false` | Which mentions from the game notify people. |

`[to_minecraft]`:

| Setting | Default | What it does |
| --- | --- | --- |
| `format`, `edit_format` | see the file | The line for a message, and for one that was edited. They take `{name}`, `{username}`, `{role}`, `{channel}`, `{message}` and Calcite's text markup. |
| `role_colors` | `true` | Colours names by the sender's highest role that has a colour. |
| `edits` | `true` | Shows a message again when its text changes. Deleted messages stay in the game's chat. |
| `bots` | `false` | Shows messages from other bots and webhooks. The bridge never shows its own. |
| `max_length`, `max_lines` | `500`, `6` | Where a message is cut. A cut message ends in a link to the whole one. |
| `max_per_second` | `10` | How many messages reach the game each second. |

`[events]`:

| Setting | Default | What it does |
| --- | --- | --- |
| `join`, `leave`, `death`, `advancement`, `start`, `stop` | see the file | The text of each event. An empty text turns it off. |
| `cards` | `true` | Sends events as coloured cards with the player's face. |

`[bot]`:

| Setting | Default | What it does |
| --- | --- | --- |
| `presence` | `{online}/{max} players` | The bot's status line. |
| `topic`, `topic_offline` | empty | The topic of each channel that has `events`, while the server runs and after it stops. |
| `players_command` | `players` | The name of the slash command. Empty for none. |
| `players_public` | `false` | Shows its answer to everyone in the channel. |

`[whitelist]`:

| Setting | Default | What it does |
| --- | --- | --- |
| `enabled` | `false` | Registers `/whitelist` in Discord. |
| `bedrock` | `false` | Adds the edition selector. Install the helper first. |

Grant the plugin the `console` capability. You can leave the separate `/console` command off. Discord initially shows `/whitelist` to members with Kick Members. To change visibility, use Integrations in the server settings. The bridge always checks for Kick Members, Ban Members, Moderate Members or Administrator.

For Java, the bridge checks the name with Mojang and sends `whitelist add` to Calcite. Only the moderator sees the reply. The server logs who asked.

For Bedrock, use `/whitelist player:.Oak Tree`, with a dot and the Xbox gamertag. The name from the game or the log, such as `.Oak_Tree`, works too. You can also leave the dot out and choose `edition:Bedrock`. The helper looks up the XUID through GeyserMC and falls back to Crafty. It checks global account links before saving the linked Java account or the Floodgate UUID. The bridge then requests `whitelist reload`. Use `whitelist list` to check the result.

The [helper and systemd units](tools/) assume Linux, a server user named `calcite`, a server in `/srv/metrosmp` and Isthmus with global linking and no local overrides. Adjust those paths for your server. Install the script as `/usr/local/bin/smp-whitelist` and the two units in `/etc/systemd/system`. Run `systemctl daemon-reload` and `systemctl enable --now smp-whitelist.path`. Set `bedrock = true` under `[whitelist]` and run `/discord reload`. The bridge needs `data_folder` and `console`. The path unit starts the helper as the server user only when a request arrives. The helper processes one gamertag at a time.

`[console]`:

| Setting | Default | What it does |
| --- | --- | --- |
| `enabled` | `false` | Registers `/console` in Discord. |
| `roles` | empty | The IDs of the roles that may use it. |
| `commands` | `["list", "say"]` | The commands they may run, by first words. |

`/console` also starts hidden from everyone but the Discord server's administrators, until you allow a role under Integrations in the server's settings. The server's log names who ran each command. The reply in Discord doesn't include the command's output.

`[advanced]` has `api_url` and `profiles_url`, for a proxy or a test. The token is sent to `api_url`, and `profiles_url` is where `/whitelist` looks Java names up. Both have to be `https://` addresses or this machine.

## What leaves your server

- Discord gets the chat and events of the channels you link, players' names, and the address of each player's face. That address holds the player's texture hash, UUID or name.
- The server never contacts the face service. Discord does, when it loads a picture. The default service, [mc-heads.net](https://mc-heads.net), sees the texture hash, UUID or name. To use another, change `avatar_url`. To use none, empty it.
- With `[whitelist]` on, Mojang gets Java names. The Bedrock helper sends gamertags and XUIDs to GeyserMC and sends gamertags to Crafty if the first lookup fails.
- The plugin contacts nothing else, and it collects no statistics.
- From Discord, the bot gets every message in the channels it can see. It drops those from channels you didn't link. The rest go to the game's chat, which the server's log records.

Tell your players that their chat goes to Discord.

## Limits

- Discord takes about 5 messages from a webhook every 2 seconds. When a player says several things quickly, they share a message. When more than 20 lines wait, all players share messages from the server, with a name before each line.
- When Discord is down, up to 500 lines wait for each channel. After that the oldest are dropped, and Discord is told how many. Lines that wait survive `/plugin reload`, but not a restart. One that is being sent at that moment isn't sent again if it fails.
- When a linked thread is gone, or the bot may no longer write in a channel, its lines wait. The bridge tries again every 5 minutes. It doesn't send a thread's lines to the channel the thread is in.
- When Discord takes a message but its answer gets lost, the bridge sends the message again. A webhook's message can then appear twice.
- As the server stops, the bridge sends the lines that still wait, as far as Discord's limit allows. The log says how many were left out. These go out at once, so the last few messages can arrive in another order.
- The first time a message mentions a channel you didn't link, the game shows it as `#a channel`, as the bridge only then asks for its name.
- Up to 100 messages from Discord wait for the game. After that the oldest are skipped, and players are told how many.
- Discord refuses names with `discord` or `clyde` in them, so a letter becomes `*`, as in `d*scord`.
- Calcite tells plugins the cause of a death but not its message. The bridge rebuilds the message, without weapons' names and the special messages for falls. Death and advancement messages are in English.
- Calcite has no event for advancements, so the bridge looks for new ones every 3 seconds, or less often with more than 180 players. It knows the game's own, and not those of data packs.
- Calcite stops plugins' calls in a tick that runs late, and doesn't repeat them. While a server lags, some lines of chat never reach the bridge. In a test where most ticks were late, 4 to 6 lines of 100 were lost. The bridge undoes what a stopped call had changed in its memory, so it keeps its Discord session and the lines that wait, and goes on with the next call.
- Calcite restarts a plugin that takes too long in a tick, and turns it off after five times in a minute. The bridge spreads its work over ticks to stay clear of that. It was tested with 300 players and with 600 messages from Discord at once. A restart loses the lines that wait.
- After a short disconnect, Discord sends the messages the bridge missed. When Discord ends the session, it doesn't, so messages written before the new session starts never reach the game.
- Discord allows a bot 1,000 new sessions a day. When sessions keep ending soon after they start, the bridge waits longer before each new one, up to 10 minutes.
- `/players` also lists players that a vanish plugin hides.

## Why these libraries

The bridge uses [twilight](https://twilight.rs) 0.18, a maintained Discord library for Rust. `twilight-model` has the types, `twilight-validate` the limits and `twilight-mention` the mention parser. The parts of twilight that open connections aren't used, and neither is serenity. Both need the tokio runtime, which can't run in Calcite's sandbox.

A native plugin could use them. It would need a build for each system, would crash the whole server when it crashes, and would have to stop its own threads at every reload.

So Calcite's own HTTP and WebSocket calls carry the traffic, on the server's network threads. They give the plugin its answers at the start of a tick. The gateway session and the rate limits are in `src/gateway.rs` and `src/rest.rs`. Calcite sends only binary WebSocket messages, so the gateway speaks Erlang's term format, one of the two that Discord supports. `src/etf.rs` reads and writes it.

## Build and test

Check the [build requirements](../../docs/development.md#tools). At the repository root, run `make setup` once, then `cd plugins/discord_bridge`.

```sh
make         # packs build/discord_bridge-<version>.calcite
make test    # unit tests, then real servers with real clients
make ticks   # tick times under a flood of chat
make soak    # 11 minutes with 80 players and a Discord that keeps failing
```

The tests run against `tests/fake_discord.py`, a stand-in for Discord's gateway and API on localhost. They use a made-up token, ports 25800 to 25999, and never contact Discord.

The same `.calcite` file is for every system Calcite runs on. It was tested on Linux x86-64 only.

After you change dependencies, run `python3 tools/third_party.py` in the root folder to write `THIRD_PARTY.md` again.

## Licence

[GPLv3](LICENSE). The licences of the crates inside the plugin are in [THIRD_PARTY.md](THIRD_PARTY.md). This project isn't made or endorsed by Discord or Mojang.
