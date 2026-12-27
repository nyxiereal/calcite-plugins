/* The codec's two builds make the same bytes and read each other's. */
#include "../src/codec.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
size_t ag_encode_newer(AgCodec *c, const AgRecord *records, int n, uint8_t *out, size_t cap);
int ag_decode_newer(AgCodec *c, const uint8_t *in, size_t len, AgRecord records[AG_SLOTS]);
static int same(const AgRecord *a, const AgRecord *b, int n) {
    for (int i = 0; i < n; i++) if (a[i].slot != b[i].slot || a[i].len != b[i].len || memcmp(a[i].data, b[i].data, a[i].len)) return 0;
    return 1;
}
int main(int argc, char **argv) {
    __builtin_cpu_init();
    if (!__builtin_cpu_supports("avx2")) return puts("skipped: no AVX2"), 0;
    static uint8_t a[16 << 20], b[16 << 20];
    AgCodec *c = ag_codec_new();
    int packs = 0;
    for (int f = 1; f < argc; f++) {
        FILE *in = fopen(argv[f], "rb");
        uint32_t n;
        while (in && fread(&n, 4, 1, in) == 1) {
            AgRecord r[16], back[16];
            for (uint32_t i = 0; i < n; i++) {
                uint32_t slot;
                if (fread(&slot, 4, 1, in) != 1 || fread(&r[i].len, 4, 1, in) != 1) return 2;
                r[i].slot = (uint8_t)slot;
                r[i].data = malloc(r[i].len);
                if (fread(r[i].data, 1, r[i].len, in) != r[i].len) return 2;
            }
            size_t x = ag_encode(c, r, (int)n, a, sizeof a), y = ag_encode_newer(c, r, (int)n, b, sizeof b);
            if (!x || x != y || memcmp(a, b, x)) return printf("pack %d differs: %zu and %zu bytes\n", packs, x, y), 1;
            if (ag_decode(c, b, y, back) != (int)n || !same(r, back, (int)n)) return printf("the plain build can't read pack %d\n", packs), 1;
            if (ag_decode_newer(c, a, x, back) != (int)n || !same(r, back, (int)n)) return printf("the newer build can't read pack %d\n", packs), 1;
            for (uint32_t i = 0; i < n; i++) free(r[i].data);
            packs++;
        }
        if (in) fclose(in);
    }
    ag_codec_free(c);
    printf("ok: both builds agree on %d packs\n", packs);
    return !packs;
}
