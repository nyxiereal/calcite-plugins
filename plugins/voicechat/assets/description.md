With Phonolite, players who have the [Simple Voice Chat](https://modrinth.com/plugin/simple-voice-chat) mod can talk to each other on your server. Players without it can join and play as before.

- Players hear each other by distance, and whispers carry less far.
- Players can make groups, with a password if they like, and talk to each other from anywhere.
- Voice is encrypted between each player and the server.
- `/voicechat test` measures a player's connection.

The plugin takes clients with Simple Voice Chat 2.6 and 2.7.

Voice needs a UDP port of its own, 24454 by default. Open it in your firewall. Behind a proxy or a tunnel, set `voice_host` in `plugins/voicechat/config.toml` to an address that reaches the server itself.

This is a native plugin. It isn't made by the author of Simple Voice Chat.
