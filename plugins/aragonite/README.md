<img src="art/banner.png" alt="Aragonite" width="640">

# Aragonite

Aragonite is a storage plugin for [Calcite](https://github.com/ellipog/calcite). It keeps a world's chunks, entities and points of interest in its own files, which take about a sixth of the space of vanilla's region files. Every record comes back byte for byte as the server saved it.

**Aragonite is experimental.** It has only kept test worlds so far, for hours at most. Keep a backup of any world you give it, made with the server stopped. The file format may still change, and a later version may need you to move the world to region files and back.

It needs plugin ABI 1.27, which no Calcite release has yet. Until [ellipog/calcite#1917](https://github.com/ellipog/calcite/pull/1917) is merged and released, you have to build Calcite from that pull request.

## Sizes

These are worlds this plugin has stored, measured on 26 December 2026 with Minecraft 26.4.1.

| World | Vanilla region files | Aragonite |
| --- | --- | --- |
| A server world of 67,152 records, all three dimensions | 433 MB | 73 MB |

| Terrain | Bytes for each chunk |
| --- | --- |
| Overworld | 1,555 to 2,028 |
| Nether | 560 |
| End | 58 to 197 |

A world that was played on for months has more block entities and more edits than these, so expect more bytes for each chunk there.

## Speed

One client that joins with a view distance of 32 has all its chunks in 3.6 s, and in 3.2 s from region files. With eight players flying at 30 blocks a second the median tick took 5.2 ms, and 4.4 ms with region files. New Overworld terrain is generated 9% slower, 2,873 chunks a second against 3,144.

## Install

You need a Calcite with plugin ABI 1.27, on Linux (x86-64 or arm64) or Windows (x86-64).

1. There's no release yet, so build the bundle with `make aragonite` in the repository's root, and put the `.calcite` file from `plugins/aragonite/build/` in `plugins/`.
2. Trust the plugin in `calcite.properties`, as it's native code:

   ```properties
   trusted-plugins=aragonite
   ```

3. Grant what it asks for in `plugins/capabilities.toml`:

   ```toml
   [plugins.aragonite]
   grant = ["providers", "dynamic_worlds"]
   ```

4. For a new world, set `world-storage=aragonite` in `calcite.properties`.

To move a world you have, stop the server, make a backup and start it once with `--convert-storage aragonite`. The server copies every record, reads them all again and compares them before it uses the copy. The old region files stay in each dimension's `storage/anvil/` folder until you delete them. `--convert-storage anvil` moves the world back.

While Aragonite keeps the world, vanilla and tools that read region files can't see its chunks, and the server doesn't start without the plugin.

## How it works

- Each region of 32 by 32 chunks is a file, `r.<x>.<z>.arag`, in the dimension's `storage/aragonite/` folder.
- A save is compressed with zstd at once and added to the end of the file, with a checksum. A crash can only cut off the last saves, which Calcite's rescue journal has.
- Chunks that haven't changed for a while are packed again, 16 at a time, by a codec made for them. It predicts each block from the blocks around it and stores how wrong the prediction was. The server's job threads do that, a few packs at a time.
- A region file with too much unused space is written anew beside the old one, which it then replaces.
- When the server says which chunks it will read soon, their packs are unpacked ahead on the job threads. Unpacked chunks stay in a cache of up to 64 MB for each dimension.

## The tool

`make tool` builds `build/aragonite`, for Linux. Stop the server before you use it. `DIR` is a dimension's `storage/aragonite` folder.

- `aragonite check DIR...` reads every record and names the damaged ones.
- `aragonite pack DIR...` packs everything that hasn't been packed yet, for example before you copy a world elsewhere.

`tools/reader.h` lets another program read chunks from a region file.

## Build

Check the [build requirements](../../docs/development.md#tools). At the repository root, run `make setup` once, then `cd plugins/aragonite`.
You also need clang and zstd, and `aarch64-linux-gnu-gcc` and `x86_64-w64-mingw32-gcc` for `make all`.

```sh
make            # packs it for this machine
make all        # packs it for every platform
make -j8 test
```

The storage tests simulate power cuts, process exits, failed calls and bit flips. The codec tests compare the encoded data against a fixed hash. These tests run without a Calcite server.

## Limits

- The arm64 codec and store pass their tests under qemu, and write the same bytes as on x86-64. The Windows codec has been run under Wine. The plugin hasn't been run inside a server on either.
- Servers that only allow WebAssembly plugins can't use it.

## Licence

[GPLv3](LICENSE). zstd in `vendor/` has its own licence, [vendor/zstd-LICENSE](vendor/zstd-LICENSE), and the package holds both.
