Causeway links chat on your server with channels on Discord, through a bot of your own.

- Players' messages appear in Discord under their own names, with the faces of their skins.
- Messages from Discord appear in the game with display names, role colours, clickable links, replies, attachments and stickers.
- Joins, leaves, deaths, advancements, and the server's start and stop are sent as cards or as text. You can reword each one or turn it off.
- `/players` in Discord lists who is online, and the bot's status line shows how many are.
- Moderators can use `/whitelist` to add Java players through Mojang. The optional Bedrock helper checks gamertags with GeyserMC and falls back to Crafty. Both options are off by default.
- Nobody in the game can ping `@everyone`, a role or a user unless you allow it.
- Chat that Discord can't take yet waits until it can.

Set it up by creating a bot in Discord's developer portal, then adding its token and a channel's ID to `plugins/discord_bridge/config.toml`. `/discord reload` applies changes, and `/discord status` shows whether the link works.

Chat and player names go to Discord. Discord loads the faces from mc-heads.net, or from another service that you choose.
