Lets [Vivecraft](https://www.vivecraft.org/) players play in VR on your server, together with everybody else.

- Players with the mod see the real head and hands of VR players, also from an ordinary screen.
- Arrows, tridents and thrown items start at the hand and fly where it points. A bow drawn by hand shoots as hard as it's drawn.
- VR players can teleport by pointing at a place. The server checks the distance and that they fit there.
- Ducking down in the room makes the player crawl, also into gaps one block high.
- `/vivecraft` lists who has the mod and whether they are in VR.

Players without Vivecraft join as before and see VR players as ordinary players.

**With the default settings a VR player in survival can cross 64 blocks in one hop.** Set `teleport_limited = true` in `plugins/vivecraft/config.toml` if that's unfair on your server.

The newest Vivecraft is for Minecraft 26.3, so those players also need [Refract](https://calcitemc.com/plugins/refract) on the server. The plugin was tested with Vivecraft's mode for running without a headset. Nobody has tried it with a real one yet.

This is a native plugin for Linux. It isn't made by the Vivecraft team.
