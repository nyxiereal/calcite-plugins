<img src="art/banner.png" alt="Isthmus" width="640">

# Isthmus

Bedrock players can join a [Calcite](https://calcitemc.com) server alongside Java players. Isthmus speaks NetherNet to Bedrock and connects each player to Calcite as a Java client. It packs the bridge into the native plugin and runs it in a separate process.

**Prototype for Linux x64.** Isthmus targets Calcite for Java 26.4.1 and Bedrock 26.70 and 26.71. It stays out of the store and releases while we test it. [Build the bundle](#build-and-test) and try it on a copy of your world.

## What we tested

We joined a local Calcite server with the Bedrock 1.26.71 client on Linux. We stayed connected through a hot restart. We also stayed on our horse through a game process crash. A crash in the bridge itself still disconnects Bedrock players.

- We mined and placed blocks, opened chests, crafted items, traded and used signs. We saw one message when we got into bed and slept through the night. We respawned instantly without a loading screen.
- The death screen and Respawn button worked when we died during a server crash and when we joined while dead. Boss bars and our view direction survived a crash and a trip to the Nether.
- We swam, used a boat and flew with an elytra and rockets. Terrain and mobs loaded. We saw fog at the world border and could not cross it.
- A wall of 96 different maps filled in five seconds. We also saw banners, scoreboards and team colours on named mobs.
- Titles stayed on screen when we switched items. We typed an answer in a dialog and confirmed the command.
- We joined a copy of a world with 91 custom biomes, walked around and went to the Nether and back.
- We saw our own Character Creator skin and tested player heads on the floor, on walls and on armour stands.

### Known limits

- Players using a Character Creator skin see a plain default head when they wear a player head.
- A wall with more than 512 different maps can have blank maps.
- Bedrock dialogs take an extra step to choose a button.
- A server crash can [lose items on the inventory cursor](docs/known-issues.md).

We haven't tested phones, consoles, touch controls, sound, play over the internet or how two real Bedrock clients see each other.

## Install

**Velocity forwarding affects every login.** Java players must join through a proxy that supports Velocity modern forwarding. Keep that proxy for Java players. Isthmus handles the forwarding handshake itself for Bedrock.

1. Stop Calcite and back up your world, player data and settings. The server account needs an executable server directory and access to its own process under `/proc`.
2. Run `chmod 600 calcite.properties` before editing the file. Set `velocity-forwarding=true` and use the same private `velocity-secret` as your Java proxy. Keep `crash-guard=true` and `crash-keep-players=true`.
3. Check `server-ip` and `server-port` in `server.properties`. Use a numeric address, localhost or an empty address. Isthmus connects to loopback for a wildcard bind. Leave the address and port off the command line.
4. Copy the packed `isthmus-0.1.0.calcite` bundle to `plugins/`. If you require trusted plugins, trust the ID `isthmus` and allow `events` and `live`. A native plugin can run code with the server account's privileges.
5. Start Calcite to create `plugins/isthmus/config.toml`. By default the bridge listens on loopback. Stop Calcite, configure the listener and start it again. For remote clients, forward the same port over **both TCP and UDP**.

## Move from Geyser and Floodgate on Velocity

Suppose a VPS forwards TCP and UDP 19132 over a private tunnel with masquerading. Calcite listens on `10.0.0.2` and already uses Velocity forwarding. The dedicated Bedrock Velocity instance runs Geyser and Floodgate. You can keep the public hostname, TLS certificate and forwarding rules if they already send both transports to `10.0.0.2:19132`.

### Keep player identities

Before switching, record the names and UUIDs of one linked and one unlinked player. Back up Floodgate's configuration and link database. Keep them available for rollback.

- An unlinked player keeps the UUID made from their Xbox ID. Isthmus prefixes the gamertag with `.`, replaces spaces with `_` and limits the result to 16 UTF-16 units. Check for custom Floodgate prefixes or name rules before switching.
- Keep `global_linking = true` if you use Floodgate global links. Isthmus sends the verified Xbox ID to the GeyserMC link service. A linked player keeps their Java name and UUID. If the lookup fails and no usable cached result exists, the player must retry.
- For local links, export the records from Floodgate into a JSON array and set `link_file = "plugins/isthmus/links.json"`. Local entries take priority. Isthmus does not read Floodgate's database directly. If you only used local links, set `global_linking = false` to keep that policy.

Each JSON record needs the player's numeric Xbox ID, Java UUID and Java account name. Replace this example with your records.

```json
[
  {"bedrock_id": 2535400000000001, "java_id": "c427aace-f481-4536-8ca6-de3b67d50924", "java_name": "RiverExample"}
]
```

### Switch the listener

1. Ask players to log out. Stop the dedicated Bedrock Velocity instance and disable its automatic restart for the test. Leave any separate Java proxy running. Stop Calcite and install the bundle. Keep the existing forwarding secret.
2. Put the Let's Encrypt certificate chain and matching private key in a directory the server account can read. Restrict key access to that account. Arrange for renewals to update both files at the same paths. Isthmus checks for changes on each TLS handshake.
3. Set these values in `plugins/isthmus/config.toml`. Replace `203.0.113.10` with the VPS's public IP and `10.0.0.1/32` with the source address the server sees after masquerading. Use the certificate for the hostname players enter.

```toml
bind = "10.0.0.2"
port = 19132
advertised = ["203.0.113.10"]
tls_cert = "plugins/isthmus/tls/fullchain.pem"
tls_key = "plugins/isthmus/tls/privkey.pem"
relays = ["10.0.0.1/32"]
proxy_protocol = false
unverified = false
global_linking = true
```

4. Start Calcite. Look for `Isthmus is accepting Bedrock players`. Join through the public hostname with both test accounts. Compare their names, UUIDs, inventories and permissions with the originals. Check chat with a Java player, then try a console `restart`. If an identity differs, stop before anyone plays under the wrong account.

### Go back

Stop Calcite rather than restarting it. After a hot restart the bridge keeps its port for up to a minute. Then move the Isthmus bundle out of `plugins/` and restore any forwarding rules you changed. Start Calcite and the old Bedrock Velocity instance with its original Geyser and Floodgate files. Restore its automatic restart setting. Verify the same accounts again. Keep the current world unless you need to recover data from the backup.


## Settings

| Name | Default | Meaning |
| --- | --- | --- |
| `bind` | `"127.0.0.1"` | Local IP for TCP signalling and UDP media |
| `port` | `19132` | Port for both transports |
| `advertised` | `[]` | Literal IPs of the bind family, required for wildcard binds |
| `tls_cert`, `tls_key` | `""` | Certificate and private key paths relative to the server directory. Set both to enable TLS |
| `view_distance` | `8` | View distance in chunks, 2 to 32 |
| `nether_roof_workaround` | `false` | Allow Nether travel through Y 255. Bedrock uses the End sky with red Nether fog |
| `motd` | `"A Calcite server"` | Server list description |
| `player_limit` | `20` | Concurrent Bedrock sessions, 1 to 10000 |
| `grace_seconds` | `60` | Time to wait for Calcite to reconnect, 5 to 3600 seconds |
| `unverified` | `false` | Local tests only. Disables identity verification and requires a loopback bind |
| `global_linking` | `true` | Look up verified Xbox IDs through the GeyserMC global linking service |
| `link_file` | `""` | Optional local links file, relative to the server directory. Local entries take priority |
| `relays` | `[]` | Trusted forwarders that share a source IP. Supply CIDR prefixes such as `["10.0.0.1/32"]` |
| `proxy_protocol` | `false` | Require a PROXY v2 header on TCP connections from trusted relays. Requires at least one relay |
| `memory_limit_mib` | Automatic, initially 512 | Go runtime memory target in MiB, at least 16 |
| `memory_cap_mib` | Automatic, initially 768 | Exit when resident memory reaches this many MiB. Must exceed the Go target |
| `force_upgrade` | `false` | Replace a different bridge version even with active players. This disconnects them |

Use `plugin reload isthmus` in the console to reread the settings. New sessions use the updated Java target, secret, view distance and player limit. The MOTD, grace period and memory limits also update. Restart the bridge to change the listener, relays, account linking or `nether_roof_workaround`. If a reload fails validation, the plugin keeps the running bridge's settings and retries automatically. Never expose an unverified listener through a tunnel or port forward.

For a plain nftables forward with masquerading on a VPS, set only `relays` to the source address Calcite sees. Enable `proxy_protocol` only if the forwarder sends PROXY v2. Trust only the specific addresses you control. Relays share the global connection limit.

The bridge keeps its server key and cached global links in `plugins/isthmus/`. The plugin sets that directory to mode 0700.

## Internet access

The bridge needs outbound HTTPS for Xbox login verification. At startup it discovers the Minecraft authentication service and downloads its signing keys. It retries if that fails. Until it has a matching key, it refuses the login. A running bridge can still verify tokens with keys it already has.

| Request | What happens during an outage |
| --- | --- |
| With global linking enabled, Isthmus sends the verified Xbox ID to `api.geysermc.org` unless a local link matches. | It uses a confirmed answer less than seven days old. Without one it asks the player to retry, so they cannot join under the wrong identity. |
| Isthmus reads English from Calcite's vanilla cache or downloads it from `piston-data.mojang.com`. It gets the language index from `piston-meta.mojang.com` and translations from `resources.download.minecraft.net`. | It uses cached translations, then English or built-in fallback text. It checks the index and English files against pinned SHA-256 hashes and other translations against the SHA-1 hashes in the index, including on cache reads. |
| Isthmus requests linked Java profiles by UUID from `sessionserver.mojang.com` and downloads skins and capes from `textures.minecraft.net`. | If a profile or texture is unavailable, the player can still join. Isthmus uses cached textures or a default skin. A missing cape does not hide an available skin. |

The bridge keeps the language files in `plugins/isthmus/lang/`, textures in `plugins/isthmus/skins/` and global link answers in `plugins/isthmus/links-cache.json`.

## Restarts and updates

Use Calcite's console `restart` for a hot handoff. The plugin reconnects after a handoff, child recovery or plugin reload, including while Calcite has paused an empty world. Calcite can close connections that have yet to finish login. A bridge crash disconnects its Bedrock players. Isthmus retries after half a second and doubles the delay up to 30 seconds.

To upgrade, replace the bundle and run `plugin reload isthmus`. The old bridge keeps accepting players until the last player leaves. The plugin reports the wait every minute. A busy server can stay on the old version indefinitely. For an immediate switch, set `force_upgrade = true`, reload and reset it to false. Players receive a disconnect message asking them to reconnect.

Give each bridge release a new version. Keep control protocol 1 compatible across releases. Add optional fields and preserve existing message types and meanings. A different protocol needs a planned stop and start. Original protocol 1 builds need valid settings on reload because they predate heartbeats that reuse settings.

A console `stop` ends the bridge. If both Calcite processes disappear, the bridge exits after the grace period. Set it above your longest expected recovery time. With `deep-sleep=true`, Calcite stops the bridge when the server sleeps. Bedrock clients cannot wake it. Use `pause-when-empty-seconds` with deep sleep off to keep accepting Bedrock connections.

### Memory and systemd

Leave both memory settings commented out to size the bridge for `player_limit` and `view_distance`. The bridge starts with a 512 MiB Go target and a 768 MiB resident memory cap. At the default 20 players and view distance 8, those limits stay in effect.

In a load test with 50 active players on normal terrain at view distance 10, the bridge used about 1 GiB of memory. Budget separately for Calcite and leave room for peaks.

The estimated target in MiB is `128 + player_limit × (4 + ceil(view_distance² / 5))`. Isthmus keeps the automatic target between 512 and 2048 MiB. The cap is 1.5 times the target, rounded up. At 50 players and view distance 10, that gives a 1328 MiB target and a 1992 MiB cap. Isthmus warns if the estimate exceeds the automatic ceiling.

- Setting only `memory_limit_mib` keeps the same 1.5 multiplier for the cap.
- Setting only `memory_cap_mib` limits the automatic target to two thirds of the cap, rounded down. Use at least 24 MiB for a cap on its own.
- Setting both overrides the calculation. Existing config files with both numbers keep them. Comment out both lines to switch to automatic sizing.

When a reload lowers the cap, Isthmus applies the new Go target first and asks Go to release unused memory. The old cap stays in force until resident memory falls to 90% of the new cap or less. Isthmus logs a warning if it has to wait. This also applies when lowering `player_limit` or `view_distance` reduces the automatic cap.

If garbage collection uses over 30% of bridge CPU for three consecutive ten-second intervals, Isthmus logs a warning with both limits. Check the service's free memory before raising either one. Reducing the view distance also reduces memory use.

The bridge shares Calcite's service memory budget. Leave room for both processes under `MemoryMax`. The bridge checks resident memory every 250 ms and logs the reason before exiting at the cap. A sudden allocation can exceed the cap between checks. The bridge sets its own `oom_score_adj` to 1000 so the kernel prefers it under memory pressure. This does not guarantee which process the kernel kills.

With `KillMode=mixed`, systemd signals the supervisor first and can kill remaining processes when it exits. A service restart disconnects players. Set `OOMPolicy=continue` so systemd keeps Calcite running if the kernel kills the bridge.

```ini
[Service]
KillMode=mixed
OOMPolicy=continue
```

Isthmus keeps the executable, lock, control socket and `bridge.log` under `.isthmus/` with directory mode 0700. The log captures stderr with mode 0600. The bridge limits file writes to 8 MiB per file, and the plugin clears the log at the next launch once it reaches 1 MiB. The plugin reports the last four lines after a failure. The bridge disables core dumps. Keep one server per working directory and restrict write access to its account. Leave the lock and socket in place while it runs.

## Build and test

Use Linux x64, Go 1.27, a C compiler for the Go race detector, Rust 1.100, Make and Python 3.11 or newer. From the repository root run

```sh
make setup
make isthmus
make test-isthmus JOBS=2
```

Install only `plugins/isthmus/build/isthmus-0.1.0.calcite`. The bundles under `build/tests/` contain a test listener or test-only process statistics. The tests accept the Minecraft EULA in temporary worlds, use loopback ports in the range 27100 through 27949 and remove their worlds afterwards.

From `plugins/isthmus/`, run one target to focus on a suite.

| Target | What it checks |
| --- | --- |
| `make unit` | Rust tests and Go tests with the race detector |
| `make restart` | Bridge lifetime, paused reloads, failed handoffs, shutdown and memory limits |
| `make e2e` | NetherNet bots against the packed plugin, including hot restarts and crashes |
| `make java`, `make collision` | Java protocol and movement against Calcite |
| `make blocks`, `make entities`, `make inventory`, `make ui` | Block actions, mobs and vehicles, item handling and menus |

The [plugin compatibility suite](tests/e2e_plugins/README.md) needs additional bundles. The [endurance test](tests/load/README.md) needs an idle machine. Run those separately.

Run `make notices` after changing dependencies or data notices. `make check-notices` compares the bundled licences with the current build.

Isthmus uses GPL-3.0-only. Third-party components retain their own licences.
