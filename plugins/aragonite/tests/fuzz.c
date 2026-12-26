/* Damages packs and jobs in every way it can think of: nothing may read or write out of bounds, hang or leak. */
#include "../src/codec.h"
#include "../src/store.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
static uint64_t rng = 88172645463325252ull;
static uint64_t rnd(void) { rng ^= rng << 13; rng ^= rng >> 7; rng ^= rng << 17; return rng; }
int main(int argc, char **argv) {
    FILE *f = fopen(argv[1], "rb"); int skip = atoi(argv[2]), times = atoi(argv[3]); (void)argc;
    rng ^= (uint64_t)skip * 0x9E3779B97F4A7C15ull;
    uint32_t n; AgCodec *c = ag_codec_new(); static uint8_t out[16 << 20]; long good = 0, bad = 0, odd = 0;
    for (int p = 0; fread(&n, 4, 1, f) == 1; p++) {
        AgRecord r[16] = {0}, back[16];
        for (uint32_t i = 0; i < n; i++) { uint32_t slot; if (fread(&slot, 4, 1, f) != 1 || fread(&r[i].len, 4, 1, f) != 1) return 2; r[i].slot = (uint8_t)slot; r[i].data = malloc(r[i].len + 1); if (fread(r[i].data, 1, r[i].len, f) != r[i].len) return 2; }
        if (p >= skip && p < skip + 3) for (int t = 0; t < times; t++) {
            size_t z;
            if (t % 3 == 0) { /* Records that are nearly chunks: they come back as they were or are refused. */
                AgRecord m[16]; int k = 1 + (int)(rnd() % n); if (k > 4) k = 4;
                for (int i = 0; i < k; i++) {
                    m[i] = r[i]; m[i].data = malloc(r[i].len + 1); memcpy(m[i].data, r[i].data, r[i].len);
                    for (int e = (int)(rnd() % 4); e--;) { uint32_t at = (uint32_t)(rnd() % m[i].len); switch (rnd() % 4) { case 0: m[i].data[at] = (uint8_t)rnd(); break; case 1: m[i].data[at] ^= (uint8_t)(1 << rnd() % 8); break; case 2: m[i].len = at + 1; break; default: { uint32_t to = (uint32_t)(rnd() % m[i].len), l = (uint32_t)(rnd() % 64); if (at + l <= m[i].len && to + l <= m[i].len) memmove(m[i].data + to, m[i].data + at, l); } } }
                }
                z = ag_encode(c, m, k, out, sizeof out);
                if (!z) odd++;
                else { if (ag_decode(c, out, z, back) != k) return printf("a changed record didn't come back\n"), 1; for (int i = 0; i < k; i++) if (back[i].len != m[i].len || memcmp(back[i].data, m[i].data, m[i].len)) return printf("a changed record came back different\n"), 1; good++; }
                for (int i = 0; i < k; i++) free(m[i].data);
                continue;
            }
            int k = n > 2 ? 2 : (int)n;
            z = ag_encode(c, r, k, out + 6, sizeof out - 6);
            for (int e = 1 + (int)(rnd() % 3); e--;) out[6 + rnd() % (rnd() % 2 ? (z < 40 ? z : 40) : z)] = (uint8_t)rnd();
            if (rnd() % 3 == 0) z = rnd() % z;
            uint8_t *exact = malloc(z + 6); memcpy(exact, out, z + 6); /* so the sanitizer sees a read past the end */
            if (t % 3 == 1) { if (ag_decode(c, exact + 6, z, back) < 0) bad++; else good++; }
            else { AgBytes made; exact[0] = (uint8_t)(rnd() % 8 ? 1 + rnd() % 2 : rnd()); exact[1] = (uint8_t)(rnd() % 8 ? 2 : rnd()); if (ag_job_work(exact, z + 6, &made)) bad++; else good++; free(made.data); }
            free(exact);
        }
        for (uint32_t i = 0; i < n; i++) free(r[i].data);
        if (p >= skip + 3) break;
    }
    ag_codec_free(c); fclose(f);
    printf("ok: %ld read, %ld refused, %ld changed records stored another way\n", good, bad, odd);
    return 0;
}
