<img src="art/banner.png" alt="Aragonite" width="640">

# Aragonite

Aragonite is a storage plugin for [Calcite](https://github.com/ellipog/calcite). It keeps a world's chunks, entities and points of interest in its own files, taking about a quarter of the space of vanilla zlib region files and less than a fifth of LZ4 region files. Every record comes back byte for byte as the server saved it.

**Aragonite is experimental.** It has only kept test worlds so far, for hours at most. Keep a backup of any world you give it, made with the server stopped. This version uses storage format 2, which cannot read packs from older format 1 test builds; move an older test world to Anvil with the earlier build first.

It needs plugin ABI 1.27, which no Calcite release has yet. Until [ellipog/calcite#1917](https://github.com/ellipog/calcite/pull/1917) is merged and released, you have to build Calcite from that pull request.

## Sizes

Measured on a freshly generated three-dimension world (radius 1,000 blocks, 67,232 records) on Calcite with Minecraft 26.4.1.

| Storage | Disk size | Ratio vs vanilla zlib |
| --- | --- | --- |
| Vanilla Anvil (LZ4) | 572.2 MB | 1.38x |
| Vanilla Anvil (zlib-6) | 413.4 MB | 1.00x |
| Aragonite (unpacked fresh saves) | 371.9 MB | 0.90x |
| Aragonite (packed) | 101.1 MB | 0.24x (4.09x smaller) |

| Dimension / corpus | Bytes per record | Pack decode time (16 records, AVX2) |
| --- | --- | --- |
| Overworld | 2,082 | 2.61 ms |
| Nether | 726 | 0.92 ms |
| End | 92 | 0.25 ms |
| Entities | 251 | 0.01 ms |
| POI | 47 | <0.01 ms |

A world played on for months has more block entities and edits than a freshly generated world, so expect larger chunks there.

## Speed

Measured on the same three-dimension world with Calcite:

- **Join (view distance 32):** 3.21 s with Aragonite vs 3.17 s with Anvil (zlib-6 or LZ4).
- **Spectator flight (~9,900 chunks streamed):** 855 ms total chunk load with Aragonite vs 872 ms with Anvil zlib-6 and 869 ms with Anvil LZ4; tick P99 is 15.4 to 16.4 ms vs 15.9 ms (zlib-6) and 17.2 ms (LZ4).
- **Offline `aragonite pack`:** 1.94 s across all 108 regions (67,232 records).
- **Offline `aragonite check`:** 0.56 s (~117,000 records per second).
- **World generation:** 4.4 to 4.5 s vs 4.1 s for Anvil zlib-6 and 4.0 s for Anvil LZ4.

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
- Chunks that haven't changed for a while are packed again, 16 at a time, by a codec made for them. Non-voxel NBT is schema- and palette-deduplicated into columnar streams compressed with zstd, while block states, 4,096-cell biomes, light, and heightmaps use an L1-resident 3D predictor and 8-way interleaved rANS (AVX2-accelerated on x86-64). The server's job threads do that, a few packs at a time.
- A region file with too much unused space is written anew beside the old one, which it then replaces.
- When the server says which chunks it will read soon, their packs are unpacked ahead on the job threads. Unpacked chunks stay in a cache of up to 128 MB for each dimension (stored uncompressed for fast zero-copy reads when they fit).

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
