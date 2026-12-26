/* Runs the store against a model of what it was told, on a disk that fails writes, dies and rots. */
#include "disk.h"
enum { CHUNKS = 24, PAST = 64 };
typedef struct { uint8_t rev[16]; uint8_t *data; size_t len; int gone; } Version;
typedef struct { Version v[PAST]; int n, sure; /* the oldest that may be there */ } Key;
static Key keys[3][CHUNKS][CHUNKS];
static int X(int i) { return i < CHUNKS / 2 ? i - 6 : i + 24; } /* across four regions, two of them below 0 */

static size_t nbt(uint8_t *b, int kind, int x, int z) {
    uint8_t *p = b; *p++ = 10; *p++ = 0; *p++ = 0;
    *p++ = 3; *p++ = 0; *p++ = 4; memcpy(p, "xPos", 4); p += 4; *p++ = (uint8_t)(x >> 24); *p++ = (uint8_t)(x >> 16); *p++ = (uint8_t)(x >> 8); *p++ = (uint8_t)x;
    *p++ = 3; *p++ = 0; *p++ = 4; memcpy(p, "zPos", 4); p += 4; *p++ = (uint8_t)(z >> 24); *p++ = (uint8_t)(z >> 16); *p++ = (uint8_t)(z >> 8); *p++ = (uint8_t)z;
    int n = (int)(rnd() % (kind ? 40 : 600));
    *p++ = 7; *p++ = 0; *p++ = 1; *p++ = 'b'; *p++ = 0; *p++ = 0; *p++ = (uint8_t)(n >> 8); *p++ = (uint8_t)n;
    for (int i = 0; i < n; i++) *p++ = rnd() % 8 ? 7 : (uint8_t)rnd();
    *p++ = 0;
    if (rnd() % 50 == 0) *p++ = 9; /* not quite NBT: the codec refuses it, and it's kept all the same */
    return (size_t)(p - b);
}
static void work(AgStore *s, int most) {
    AgBytes job, made; uint64_t id;
    while (most-- && (id = ag_store_plan(s, 1, &job))) {
        int bad = ag_job_work(job.data, job.len, &made);
        assert(!bad);
        free(job.data);
        if (rnd() % 20 == 0) ag_store_finish(s, id, NULL, 0); else ag_store_finish(s, id, made.data, made.len);
        free(made.data);
    }
}
static void settle_keys(void) { for (int k = 0; k < 3; k++) for (int i = 0; i < CHUNKS; i++) for (int j = 0; j < CHUNKS; j++) keys[k][i][j].sure = keys[k][i][j].n - 1; }
/* What's there has to be one of the versions since the last flush. It's then the only one. */
static void check_all(AgStore *s, int rotten, long *lost) {
    for (int k = 0; k < 3; k++) for (int i = 0; i < CHUNKS; i++) for (int j = 0; j < CHUNKS; j++) {
        Key *y = &keys[k][i][j];
        uint8_t rev[16]; AgBytes out;
        int code = ag_store_load(s, k, X(i), X(j), rev, &out, NULL), at = -1;
        if (code == AG_OK) { for (int v = 0; v < y->n; v++) if (!memcmp(y->v[v].rev, rev, 16)) at = v; assert(at >= 0); }
        else if (code == AG_CORRUPT && rotten) { ++*lost; continue; }
        else { if (code != AG_ABSENT) { printf("chunk %d %d of kind %d: %d %s\n", X(i), X(j), k, code, ag_store_error(s)); abort(); } }
        if (!rotten && at < y->sure) { printf("chunk %d %d of kind %d went back to %d, flushed %d\n", X(i), X(j), k, at, y->sure); abort(); }
        if (rotten && code == AG_ABSENT) assert(y->n == 0); /* never taken for new */
        if (at >= 0) { assert(y->v[at].gone ? out.data == NULL : out.len == y->v[at].len && !memcmp(out.data, y->v[at].data, out.len)); }
    }
}
static int newest(AgStore *s, int k, int i, int j) {
    Key *y = &keys[k][i][j]; uint8_t rev[16]; AgBytes out;
    int code = ag_store_load(s, k, X(i), X(j), rev, &out, NULL);
    if (code != AG_OK) return -1;
    for (int v = y->n - 1; v >= 0; v--) if (!memcmp(y->v[v].rev, rev, 16)) return v;
    abort();
}
int main(int argc, char **argv) {
    int rounds = argc > 1 ? atoi(argv[1]) : 300;
    if (argc > 2) rng ^= strtoull(argv[2], 0, 10) * 0x9E3779B97F4A7C15ull;
    static uint8_t b[4096];
    Disk d = {.clock = 1000, .quiet = 1};
    AgSettings set = {50, 400, 1 << 16, 1};
    AgStore *s = ag_store_open(disk_files(&d), set);
    long saves = 0, crashes = 0, kills = 0, errors = 0, packs = 0, rewrites = 0, hits = 0, later = 0, lost = 0;
    for (int round = 0; round < rounds; round++) {
        int steps = (int)(rnd() % 400);
        for (int t = 0; t < steps; t++) {
            d.clock += rnd() % 5;
            int k = (int)(rnd() % 3), i = (int)(rnd() % CHUNKS), j = (int)(rnd() % CHUNKS), what = (int)(rnd() % 100);
            Key *y = &keys[k][i][j];
            if (what < 55) {
                if (y->n == PAST) { /* forget the oldest */
                    if (y->sure < 8) continue;
                    for (int v = 0; v < 8; v++) free(y->v[v].data);
                    memmove(y->v, y->v + 8, sizeof *y->v * (PAST - 8)); y->n -= 8; y->sure -= 8;
                }
                Version v = {.gone = k == 1 && rnd() % 4 == 0};
                for (int q = 0; q < 16; q++) v.rev[q] = (uint8_t)rnd();
                if (!v.gone) { v.len = nbt(b, k, X(i), X(j)); v.data = malloc(v.len); memcpy(v.data, b, v.len); }
                if (rnd() % 40 == 0) d.fail_in = 1 + (int)(rnd() % 3);
                int code = ag_store_save(s, k, X(i), X(j), y->n ? y->v[y->n - 1].rev : NULL, v.rev, v.data, v.len);
                d.fail_in = 0;
                if (code == AG_OK) { y->v[y->n++] = v; saves++; if (rnd() % 20 == 0) assert(ag_store_save(s, k, X(i), X(j), NULL, v.rev, v.data, v.len) == AG_OK); }
                else { assert(code == AG_FAILED); errors++; /* a failed one isn't there */ assert(newest(s, k, i, j) == y->n - 1); free(v.data); }
                if (rnd() % 30 == 0 && y->n) { uint8_t wrong[16] = {1}, other[16] = {2}; assert(ag_store_save(s, k, X(i), X(j), wrong, other, b, 40) == AG_CONFLICT); }
            } else if (what < 80) {
                uint8_t rev[16]; AgBytes out; uint64_t job;
                int32_t xz[2] = {X(i), X(j)};
                if (rnd() % 2) ag_store_ahead(s, k, xz, 1);
                int code = ag_store_load(s, k, X(i), X(j), rev, &out, &job);
                assert(y->n ? code == AG_OK && !memcmp(rev, y->v[y->n - 1].rev, 16) : code == AG_ABSENT);
                if (y->n && !y->v[y->n - 1].gone) assert(out.len == y->v[y->n - 1].len && !memcmp(out.data, y->v[y->n - 1].data, out.len));
            } else if (what < 95) {
                AgBytes job, made; uint64_t id = ag_store_plan(s, 1, &job), wait = 0;
                if (id) {
                    /* Saves and reads go on while it's worked on. */
                    int decode = job.data[0] == 1;
                    if (decode) for (int a = 0; a < CHUNKS * CHUNKS && !wait; a++) { uint8_t rev[16]; AgBytes out; if (ag_store_load(s, 0, X(a / CHUNKS), X(a % CHUNKS), rev, &out, &wait) == AG_LATER) { later++; assert(wait == id); } else wait = 0; }
                    if (!decode && y->n && y->n < PAST) {
                        Version v = {0}; for (int q = 0; q < 16; q++) v.rev[q] = (uint8_t)rnd();
                        v.len = nbt(b, k, X(i), X(j)); v.data = malloc(v.len); memcpy(v.data, b, v.len);
                        assert(ag_store_save(s, k, X(i), X(j), y->v[y->n - 1].rev, v.rev, v.data, v.len) == AG_OK); y->v[y->n++] = v;
                    }
                    assert(!ag_job_work(job.data, job.len, &made)); free(job.data);
                    if (rnd() % 30 == 0) d.fail_in = 1 + (int)(rnd() % 4);
                    ag_store_finish(s, id, made.data, made.len); d.fail_in = 0; free(made.data);
                }
            } else if (what < 98) {
                if (rnd() % 4 == 0) d.fail_in = 1 + (int)(rnd() % 4);
                int code = ag_store_flush(s); int failed = d.fail_in == 0 && code; d.fail_in = 0; (void)failed;
                if (code == AG_OK) settle_keys();
            } else { d.clock += 500; work(s, 100); }
        }
        const AgStats *st = ag_store_stats(s); packs += (long)st->packs; rewrites += (long)st->rewrites; hits += (long)st->read_ahead_hits;
        int how = (int)(rnd() % 3);
        if (how == 0) { assert(ag_store_flush(s) == AG_OK); settle_keys(); }
        if (how == 1) { lose_power(&d); crashes++; } else kills += how == 2;
        ag_store_free(s);
        s = ag_store_open(disk_files(&d), set);
        check_all(s, 0, &lost);
        /* The journal gives again what may be gone, from the oldest it has. */
        for (int k = 0; k < 3; k++) for (int i = 0; i < CHUNKS; i++) for (int j = 0; j < CHUNKS; j++) {
            Key *y = &keys[k][i][j]; int at = newest(s, k, i, j);
            for (int v = at < 0 ? 0 : at; v < y->n; v++) assert(ag_store_save(s, k, X(i), X(j), v ? y->v[v - 1].rev : NULL, y->v[v].rev, y->v[v].data, y->v[v].len) == AG_OK);
        }
        if (rnd() % 2) { assert(ag_store_flush(s) == AG_OK); settle_keys(); lose_power(&d); ag_store_free(s); s = ag_store_open(disk_files(&d), set); check_all(s, 0, &lost); }
        for (int k = 0; k < 3; k++) {
            int32_t r[64]; int n = ag_store_regions(s, k, r, 32); assert(n >= 0 && n <= 9);
            for (int i = 0; i < CHUNKS; i++) for (int j = 0; j < CHUNKS; j++) {
                if (!keys[k][i][j].n) continue;
                int there = 0; for (int q = 0; q < n; q++) there |= r[q * 2] == X(i) >> 5 && r[q * 2 + 1] == X(j) >> 5;
                assert(there); uint8_t bits[128]; assert(ag_store_presence(s, k, X(i) >> 5, X(j) >> 5, bits) == AG_OK);
                int c = (X(i) & 31) + (X(j) & 31) * 32; assert(bits[c >> 3] >> (c & 7) & 1);
            }
        }
    }
    /* Rot: with everything flushed and a mark after it, a flipped bit is told of and nothing that's gone passes for new. */
    long rotted = 0;
    for (int k = 0; k < 3; k++) for (int i = 0; i < CHUNKS; i += 5) for (int j = 0; j < CHUNKS; j += 5) { Key *y = &keys[k][i][j]; if (!y->n || y->n == PAST) continue; assert(ag_store_flush(s) == AG_OK); Version v = {0}; for (int q = 0; q < 16; q++) v.rev[q] = (uint8_t)rnd(); v.len = nbt(b, k, X(i), X(j)); v.data = malloc(v.len); memcpy(v.data, b, v.len); assert(!ag_store_save(s, k, X(i), X(j), y->v[y->n - 1].rev, v.rev, v.data, v.len)); y->v[y->n++] = v; }
    ag_store_flush(s); ag_store_free(s);
    for (int t = 0; t < rounds; t++) {
        File *f; do f = &d.f[rnd() % (uint64_t)d.n]; while (!f->there || !strstr(f->name, ".arag") || f->len < 4000);
        size_t at = rnd() % (f->len - 3000); uint8_t was = f->now[at]; f->now[at] ^= (uint8_t)(1 << rnd() % 8);
        s = ag_store_open(disk_files(&d), set); check_all(s, 1, &lost); ag_store_free(s);
        f->now[at] = was; rotted++;
    }
    printf("ok: %d rounds, %ld saves, %ld power cuts, %ld kills, %ld failed calls, %ld packs, %ld rewrites, %ld decoded ahead, %ld waited for; %ld flipped bits hid %ld records and passed off none\n", rounds, saves, crashes, kills, errors, packs, rewrites, hits, later, rotted, lost);
    return 0;
}
