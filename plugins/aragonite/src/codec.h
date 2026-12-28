/* The Aragonite v2 pack codec: up to 16 NBT records of one 4 x 4 chunk area, coded together.
 *
 * Non-voxel NBT is schema- and palette-deduplicated into columnar streams compressed with zstd.
 * Block states, 4096-cell biomes, light, and heightmaps use an L1-resident 3D predictor backed by
 * 8-way interleaved rANS. All arithmetic is deterministic integers, so every platform writes and
 * reads the exact same bytes. */
#ifndef ARAGONITE_CODEC_H
#define ARAGONITE_CODEC_H
#include <stddef.h>
#include <stdint.h>

#define AG_SLOTS 16
/* The most bytes one record may hold, the most Calcite gives a storage plugin. */
#define AG_RECORD_MAX (16u << 20)

typedef struct {
    uint8_t slot; /* x + z * 4 within the area */
    uint8_t *data;
    uint32_t len;
} AgRecord;

typedef struct AgCodec AgCodec;

AgCodec *ag_codec_new(void);
void ag_codec_free(AgCodec *c);
/* Approximate heap bytes currently retained by `c`'s growable buffers. */
size_t ag_codec_mem(const AgCodec *c);
/* Codes `n` records, in rising slot order, into `out`. Gives the bytes written, or 0 where they don't
 * fit in `cap`, a record isn't NBT, or memory ran out: the caller then stores them another way. */
size_t ag_encode(AgCodec *c, const AgRecord *records, int n, uint8_t *out, size_t cap);
/* Decodes what `ag_encode` wrote. The records' bytes are the codec's and stay until its next call.
 * Gives how many there are, or -1 where the bytes aren't a pack. Never reads or writes out of bounds,
 * whatever the bytes are. */
int ag_decode(AgCodec *c, const uint8_t *in, size_t len, AgRecord records[AG_SLOTS]);
#endif
