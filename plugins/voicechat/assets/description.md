Players with [Simple Voice Chat](https://modrinth.com/plugin/simple-voice-chat) or [Plasmo Voice](https://modrinth.com/mod/plasmo-voice) can talk to each other on one Calcite server. Each player needs just one of the mods. Players without a voice mod can still join.

- Hear nearby players by distance and direction, or whisper to someone close.
- Use `/groups` to talk across worlds. Invite players, add a password or restrict a group to a permission.
- Operators can extend their speaking range or broadcast to a radius, a world or the whole server.
- Enable spectator speech and sculk reactions in `plugins/voicechat/config.toml`.

Both mods use UDP port 24454 by default. Open it in your firewall. Behind a proxy or tunnel, set `voice_host` to an address that reaches the server's UDP port. Phonolite encrypts voice between each player and the server.

This native plugin is independent of the Simple Voice Chat and Plasmo Voice projects.
