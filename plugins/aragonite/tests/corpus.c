/* Packs a corpus file (lab/dump.py's form), checks that every record comes back, and times it. */
#include "../src/codec.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
static double ms(void) { struct timespec t; clock_gettime(CLOCK_THREAD_CPUTIME_ID, &t); return t.tv_sec * 1e3 + t.tv_nsec / 1e6; }
#ifdef AG_STATS
extern double ag_stats[8];
#endif
int main(int argc, char **argv) {
    FILE *f = fopen(argv[1], "rb");
    int every = argc > 2 ? atoi(argv[2]) : 1, seen = 0;
    uint32_t n;
    AgCodec *c = ag_codec_new();
    static uint8_t out[64 << 20];
    double enc = 0, dec = 0, slow = 0; size_t packs = 0, chunks = 0, raw = 0, size = 0, none = 0;
    while (fread(&n, 4, 1, f) == 1) {
        AgRecord r[16] = {0}, back[16];
        for (uint32_t i = 0; i < n; i++) {
            uint32_t slot;
            if (fread(&slot, 4, 1, f) != 1 || fread(&r[i].len, 4, 1, f) != 1) return 2;
            r[i].slot = (uint8_t)slot; r[i].data = malloc(r[i].len);
            if (fread(r[i].data, 1, r[i].len, f) != r[i].len) return 2;
        }
        if (seen++ % every == 0) {
            double a = ms(); size_t z = ag_encode(c, r, (int)n, out, sizeof out); double b = ms();
            if (!z) none++;
            else {
                int got = ag_decode(c, out, z, back); double e = ms();
                if (got != (int)n) { printf("pack %d gave %d of %u records\n", seen, got, n); return 1; }
                for (int i = 0; i < got; i++) if (back[i].slot != r[i].slot || back[i].len != r[i].len || memcmp(back[i].data, r[i].data, r[i].len)) { printf("pack %d record %d differs\n", seen, i); return 1; }
                enc += b - a; dec += e - b; if (e - b > slow) slow = e - b;
            }
            packs++; chunks += n; size += z;
            for (uint32_t i = 0; i < n; i++) raw += r[i].len;
        }
        for (uint32_t i = 0; i < n; i++) free(r[i].data);
    }
    ag_codec_free(c);
    fclose(f);
    printf("%-24s %5zu packs %6zu records %7.0f raw %6.0f B/record  enc %6.2f ms dec %6.2f ms (max %.1f) a pack, %zu refused\n", argv[1], packs, chunks, (double)raw / chunks, (double)size / chunks, enc / packs, dec / packs, slow, none);
#ifdef AG_STATS
    printf("  nbt %.0f blocks %.0f heights %.0f biomes %.0f sky %.0f block light %.0f\n", ag_stats[0] / chunks, ag_stats[1] / chunks, ag_stats[2] / chunks, ag_stats[3] / chunks, ag_stats[4] / chunks, ag_stats[5] / chunks);
#endif
    return 0;
}
