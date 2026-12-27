Ridgeline sends terrain far beyond the server's view distance to players who have a mod for it. It works in the Overworld, the Nether and the End, 64 chunks out by default.

| Client | Works with |
| --- | --- |
| Distant Horizons | 3.4.1 and 3.5.0 |
| Voxy | Voxy with LOD Server Support 0.25.0 or later, or Voxy Server Side 0.25.0 |

Players with either mod and players with none can be on the same server. When blocks change, the distant terrain follows. A returning player only gets what changed since their last visit.

## Before players connect

The settings are in `plugins/ridgeline/config.toml`, made at the first start. Restart the server after you change them.

- **Full terrain reveals caves and buried ores by default.** Set `anti_xray = 1` to send only the surface. This can't erase terrain that players have already saved.
- **New terrain generates by default,** so the world grows on disk as players look around. Set `generation = 0` to serve only terrain that exists.

Distant Horizons players should turn on distant generation in the mod's settings. If your server sets `require-trusted-plugins=true`, the [guide](https://github.com/nyxiereal/calcite-plugins/tree/main/plugins/ridgeline) has the capabilities to grant, along with every setting.
