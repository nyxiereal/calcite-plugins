# Third-party code

The Calx runtime hooks and native bindings come from SimpleVoiceChat-Calcite.

MIT License

Copyright (c) 2026 nyxiereal

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

## Geyser and game data

Isthmus adapts code from [Geyser](https://github.com/GeyserMC/Geyser) and uses its Java and Bedrock translators as a reference for these features.

- Block use, double chest pairing and block entity fields
- Trade data, cartography recipe IDs and temporary crafting recipes
- The window close handshake
- Shields, swing suppression and attack charge
- Sounds for the player's own actions and jukebox handles
- Compass tracking and tracked map objects
- Fake boss bar actors and the order of tied sidebar scores
- Dimension switching and collision corrections
- World border movement checks from `WorldBorder`
- Advancement progress and menus from `AdvancementsCache`
- Plugin messages from `JavaCustomPayloadTranslator`
