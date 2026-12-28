Aragonite keeps a world's chunks, entities and points of interest in its own files, taking about a quarter of the space of vanilla zlib region files and less than a fifth of LZ4 region files. Every record comes back byte for byte as the server saved it.

**It's experimental.** It has only kept test worlds so far. Keep a backup of any world you give it, made with the server stopped.

Set `world-storage=aragonite` in `calcite.properties` for a new world. To move a world you have, stop the server and start it once with `--convert-storage aragonite`. `--convert-storage anvil` moves it back.

While Aragonite keeps a world, vanilla and tools that read region files can't see its chunks, and the server doesn't start without the plugin. This is a native plugin.
