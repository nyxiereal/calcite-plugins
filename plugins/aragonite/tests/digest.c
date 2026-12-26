/* Prints a hash of each pack the codec makes of a corpus, after reading it back: the same on every
 * platform and for every build, so that a world can move between them. */
#include "../src/codec.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
int main(int argc, char **argv) {
    static uint8_t out[16 << 20];
    AgCodec *c = ag_codec_new();
    int packs = 0;
    unsigned long long hash = 14695981039346656037ull;
    for (int f = 1; f < argc; f++) {
        FILE *in = fopen(argv[f], "rb");
        uint32_t n;
        while (in && fread(&n, 4, 1, in) == 1) {
            AgRecord r[AG_SLOTS], back[AG_SLOTS];
            if (n > AG_SLOTS) return 2;
            for (uint32_t i = 0; i < n; i++) {
                uint32_t slot;
                if (fread(&slot, 4, 1, in) != 1 || fread(&r[i].len, 4, 1, in) != 1) return 2;
                r[i].slot = (uint8_t)slot;
                r[i].data = malloc(r[i].len);
                if (fread(r[i].data, 1, r[i].len, in) != r[i].len) return 2;
            }
            size_t len = ag_encode(c, r, (int)n, out, sizeof out);
            if (!len || ag_decode(c, out, len, back) != (int)n) return printf("pack %d can't be read back\n", packs), 1;
            for (uint32_t i = 0; i < n; i++) {
                if (r[i].slot != back[i].slot || r[i].len != back[i].len || memcmp(r[i].data, back[i].data, r[i].len)) return printf("pack %d isn't the same\n", packs), 1;
                free(r[i].data);
            }
            for (size_t i = 0; i < len; i++) hash = (hash ^ out[i]) * 1099511628211ull;
            packs++;
        }
        if (in) fclose(in);
    }
    ag_codec_free(c);
    printf("%d packs %08lx%08lx\n", packs, (unsigned long)(hash >> 32), (unsigned long)(hash & 0xffffffff));
    return !packs;
}
