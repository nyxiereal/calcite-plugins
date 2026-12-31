# Bedrock block actors

This comparison covers Java 26.4.1 and Bedrock 26.70. The reference was Geyser revision `d34130b`, including its block entity translators, chunk translator, `ChunkUtils` and `DimensionUtils`. The bridge builds its own network NBT. The tests in `actor_types_test.go` marshal and decode it to check the tag types. The session tests in `actor_wire_test.go` check packet order and piston arrays.

A LevelChunk ends with a zero border count and a stream of NBT compounds. Each actor has a string ID and three int coordinates. The bridge keeps these fields even on vaults because there is no separate position for a compound in that stream. A standalone update uses the same compound. The encoder caps the stream at 4,096 actors, each at most 64 KiB, within a 768 KiB column. It skips malformed Java tags and ignores stale actor types.

| Actor | Fields and handling |
| --- | --- |
| End gateway | Age is an int. ExitPortal is a list of three ints, all zero until Java chooses a destination. Bedrock requires that list even for a new gateway. |
| Banner | Base and ominous Type are ints. An ominous banner omits Patterns. Ordinary banners use a list of pattern compounds. |
| Beacon | Lowercase primary and secondary are ints. Missing effects use zero. Levels preserves the Java pyramid level. |
| Brushable block | A valid hit sends a byte direction, int dust level, block type and a name and count for the item. Missing or invalid directions hide the item. |
| Campfire and shelf | Campfires use numbered item compounds and preserve cooking times when supplied. Shelves use exactly three indexed compounds, with empty stacks for gaps. |
| Decorated pot | Four string IDs follow back, left, right, front order. Explicit pottery pattern components override vanilla item defaults. Unsupported patterns use brick. |
| Chest and trapped chest | Both use Chest. Only the right half gets the int pairlead. Each half gets the other half's x and z. |
| Copper golem statue and shulker box | Pose is an int and the statue is immovable. Shulker facing is a byte. |
| Command block | The state sets conditionalMode. LastExecution is a long. The bridge keeps LastOutput for the command screen. The session renders components for output, names and sign text. |
| Signs and hanging signs | Each side has text, a glow byte and an optional ARGB int. The bridge clips lines to 90 or 60 pixels with estimated glyph widths. Custom fonts can differ. |
| Jigsaw and structure block | A missing joint uses the front axis. Structure sizes and offsets are ints, mirror and rotation are bytes, seed is a long and integrity is a float. An empty update resets the block to clear its outline. |
| Skull | The block identifies the type. Floor rotation is a float. Powered skulls use a mouth byte. A Java texture takes precedence over a cached Bedrock face. Unknown owners keep the native head. |
| Spawner | Timing and range fields are shorts. Java identifiers select preview dimensions. An empty preview resets the block to air and back. |
| Trial spawner and vault | Trial spawn data uses a Bedrock TypeId and int Weight. The bridge retains long timers to avoid truncating game ticks. Vault fields sit at the top level, with a display stack, a list of long entity IDs and a float range defaulting to 4.5. Only visible players have a usable entity ID. |
| Piston | A base uses PistonArm. An animated arm carries AttachedBlocks as an int array. A moving block includes the moved state and an air extra layer. A pushed piston carries its own arm at the destination. |
| Other actors | Where the reference sends an empty actor, the bridge also preserves available container contents, timer and redstone fields for interactions. Bedrock-only actors such as beds, flower pots and note blocks come from the Java state. Pot updates repeat the block before sending the plant to refresh the client. |

## Editors and player heads

Creative operators can edit nearby command blocks, command minecarts, jigsaws and structure blocks. The editor uses the server's block state and the position in the packet header. The bridge sends typed Java fields and discards unrelated NBT. Structure previews use dimensions already confirmed by Java. Only an explicit save or load can change a structure.

The bridge sends a fixed skull model over the native skull or on an armour stand. It uses 64-row UV coordinates even for legacy skins and clears the unused opaque hat rectangle on old textures. Classic player skins can wear a replacement face. Persona models keep their own geometry and use the native helmet. The client can therefore show a plain face on a persona even when the placed head has a texture.

## Chunks and dimension changes

The client uses hashed block IDs. Version 9 subchunks carry absolute section Y. The native ranges are Y -64 through 319 in the Overworld, 0 through 127 in the Nether and 0 through 255 in the End. Before StartGame the bridge can extend the Overworld to match the Java dimension types, up to Y -512 through 511. The range stays fixed for that Bedrock connection. A column above 768 KiB loses whole upper subchunks first. The encoder keeps every biome section and sends air for missing terrain. Only equal consecutive biome sections inherit storage.

With `nether_roof_workaround` enabled, Bedrock receives the Nether as the End with Nether fog. That enables Y 128 through 255 at the cost of native Nether lighting. The default keeps the native Nether dimension.

Custom biome definitions carry temperature, downfall, precipitation and map water colour. The bridge assigns up to 512 IDs per connection. It keeps IDs stable when the Java registry changes order. Missing or changed climates use the dimension default. A resource pack would be needed for custom fog and foliage textures.

A reload that needs a fresh world with the same Bedrock ID goes through an interim dimension. A same-world death can reuse the loaded terrain. For each change, the bridge stops sounds, sends a seven by seven square of valid air columns and acknowledges the change. The reference acknowledges first and uses empty payloads plus a block update. Full columns avoid a temporary solid block. The bridge waits for real center terrain before sending the spawn status. A real Bedrock 1.26.71 client completed both a Nether round trip and server crash recovery in this order.

Item frames are replayed after a column replacement. The radius limit also bounds the amount of terrain requested by console clients. Door halves depend on neighboring state, so the session handles them outside the column encoder.
