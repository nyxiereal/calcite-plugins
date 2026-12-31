# Player skins

The bridge keeps Bedrock skins local. It reads the signed client data once and gives the session a validated Bedrock skin. The session can forward it to other Bedrock players. The bridge rebuilds the geometry and resource patch from known fields, rejects cyclic bones and caps the serialized skin at 256 KiB. A 256×256 Character Creator skin gets 384 KiB because the pixels alone take 256 KiB. It marks client-supplied skins as untrusted. Players who accept only trusted skins can see a default appearance instead. An invalid appearance falls back to the built-in skin.

Viewers share the same validated pixel data. When a remote player has a large skin or a persona, the bridge sends the player list entry with a placeholder first. It sends at most one deferred appearance per tick and waits while the outgoing queue is backed up.

For a Java player, pass the base64 value of the Java profile's `textures` property to `Cache.Request`. The bridge downloads PNGs over HTTPS from `textures.minecraft.net`. It upgrades legacy HTTP URLs and rejects redirects. Each request yields one skin, including on cancellation. If only a cape fails, the skin still loads. The cache holds up to 128 images in memory and 256 images on disk. Each PNG can occupy up to 128 KiB.

Character Creator skins can place the face anywhere on the texture. The bridge skips helmet overlays for these skins and clears any cached classic face when the player switches to a persona. A head without a usable texture keeps its normal Bedrock appearance.

For player heads without a Java texture, the bridge remembers up to 256 Bedrock players by UUID. Each local `head-*.rgba` file holds a UUID and 4096 bytes for the face and hat layers. A new player replaces an old entry when the cache fills. The bridge skips unverified sessions. The bridge marks only its own skull model as trusted. It copies the face and hat pixels onto a blank texture and supplies a fixed model, so players with "Only allow trusted skins" enabled still see faces on heads. No client geometry, animations, capes or persona pieces enter that model. A player's appearance keeps its own trust level. The bridge skips the skull actor if the model fails validation.

## Showing Bedrock skins on Java clients

Stock Java clients expect a signed Java texture property. A Bedrock image alone cannot supply that signature. The bridge has no uploader.

* For a linked account, `Cache.Properties` requests the linked UUID's signed Java textures from Mojang's session server. The bridge checks both profile IDs and forwards the original value and signature through Velocity. It waits up to two seconds at login. A slower response can still populate the ten-minute cache. If no property is available at login, Java clients use their default appearance.
* A Java client mod could receive a local copy of the validated pixels and render them. Each viewer would need the mod.
* Geyser's global conversion service can provide a signed property for unmodified clients. Using it would send sensitive login data to a third party. An operator considering this option would need to decide how to obtain consent and protect that data.

## How Geyser handles conversion

Geyser's `FloodgateSkinUploader` starts with the legacy WebSocket at `wss://api.geysermc.org/ws?skin_convert=v1` and switches to the newer service when advertised. `SkinUploadData` includes the multiplayer token and original signed client data. `SkinConversionUploader` submits them to `https://api.geysermc.org/skins/bedrock/v1/convert`. The service can return a skin immediately or issue a ticket. `SkinConversionWatcher` follows tickets at `wss://api.geysermc.org/skins/bedrock/v1/convert/watch`. Floodgate receives the resulting Java texture value and signature.

See [Geyser's upload code](https://github.com/GeyserMC/Geyser/tree/master/core/src/main/java/org/geysermc/geyser/skin/uploader) and [ConvertedSkin](https://github.com/GeyserMC/Geyser/blob/master/core/src/main/java/org/geysermc/geyser/skin/ConvertedSkin.java).
