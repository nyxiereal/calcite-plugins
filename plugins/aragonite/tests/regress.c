/* Regression tests for codec edge cases, store scheduling, cache bounds, and format checks. */
#include "disk.h"
#include "../src/codec.h"

typedef struct { uint8_t *d; size_t n, cap; } Nbt;
static void nb_put(Nbt *b, const void *p, size_t n) {
    if (b->n + n > b->cap) { b->cap = (b->n + n) * 2 + 256; b->d = realloc(b->d, b->cap); assert(b->d); }
    if (n) memcpy(b->d + b->n, p, n);
    b->n += n;
}
static void nb_u8(Nbt *b, uint8_t v) { nb_put(b, &v, 1); }
static void nb_be16(Nbt *b, uint16_t v) { uint8_t t[2] = {(uint8_t)(v >> 8), (uint8_t)v}; nb_put(b, t, 2); }
static void nb_be32(Nbt *b, uint32_t v) { uint8_t t[4] = {(uint8_t)(v >> 24), (uint8_t)(v >> 16), (uint8_t)(v >> 8), (uint8_t)v}; nb_put(b, t, 4); }
static void nb_be64(Nbt *b, uint64_t v) { nb_be32(b, (uint32_t)(v >> 32)); nb_be32(b, (uint32_t)v); }
static void nb_tag(Nbt *b, uint8_t t, const char *name) { nb_u8(b, t); size_t l = strlen(name); nb_be16(b, (uint16_t)l); nb_put(b, name, l); }
static void nb_str(Nbt *b, const char *s) { size_t l = strlen(s); nb_be16(b, (uint16_t)l); nb_put(b, s, l); }

static void emit_palette(Nbt *b, int count) {
    nb_tag(b, 9, "palette");
    nb_u8(b, 10);
    nb_be32(b, (uint32_t)count);
    for (int i = 0; i < count; i++) {
        char name[32];
        snprintf(name, sizeof name, "minecraft:block_%d", i);
        nb_tag(b, 8, "Name");
        nb_str(b, name);
        nb_u8(b, 0);
    }
}

static void emit_block_data(Nbt *b, uint64_t word) {
    nb_tag(b, 12, "data");
    nb_be32(b, 256);
    for (int i = 0; i < 256; i++) nb_be64(b, word);
}

/* 1. Duplicate `data` in one `block_states`, and two `block_states` in one section. */
static void test_malformed_containers(void) {
    AgCodec *c = ag_codec_new();
    assert(c);
    uint8_t *out = malloc(1 << 20);
    assert(out);

    /* Case A: two `data` fields inside one `block_states`; first has index 5 >= n=2, second is valid 0. */
    Nbt a = {0};
    nb_tag(&a, 10, "");
    nb_tag(&a, 9, "sections"); nb_u8(&a, 10); nb_be32(&a, 1);
    nb_tag(&a, 1, "Y"); nb_u8(&a, 0);
    nb_tag(&a, 10, "block_states");
    emit_palette(&a, 2);
    emit_block_data(&a, 0x5555555555555555ull); /* out-of-range palette indices */
    emit_block_data(&a, 0x1010101010101010ull); /* valid indices 0,1 */
    nb_u8(&a, 0); /* end block_states */
    nb_u8(&a, 0); /* end section */
    nb_u8(&a, 0); /* end root */

    AgRecord rec = {0, a.d, (uint32_t)a.n};
    size_t sz = ag_encode(c, &rec, 1, out, 1 << 20);
    if (sz) {
        AgRecord back[AG_SLOTS];
        int n = ag_decode(c, out, sz, back);
        assert(n == 1 && back[0].len == rec.len && !memcmp(back[0].data, rec.data, rec.len));
    }

    /* Case B: two `block_states` compounds in one section, first has 4 states, second has 2 states. */
    Nbt b = {0};
    nb_tag(&b, 10, "");
    nb_tag(&b, 9, "sections"); nb_u8(&b, 10); nb_be32(&b, 1);
    nb_tag(&b, 1, "Y"); nb_u8(&b, 0);
    nb_tag(&b, 10, "block_states");
    emit_palette(&b, 4);
    emit_block_data(&b, 0x3210321032103210ull);
    nb_u8(&b, 0);
    nb_tag(&b, 10, "block_states");
    emit_palette(&b, 2);
    nb_u8(&b, 0);
    nb_u8(&b, 0); /* end section */
    nb_u8(&b, 0); /* end root */

    rec = (AgRecord){0, b.d, (uint32_t)b.n};
    sz = ag_encode(c, &rec, 1, out, 1 << 20);
    if (sz) {
        AgRecord back[AG_SLOTS];
        int n = ag_decode(c, out, sz, back);
        assert(n == 1 && back[0].len == rec.len && !memcmp(back[0].data, rec.data, rec.len));
    }

    free(a.d); free(b.d); free(out); ag_codec_free(c);
}

/* 2. Ten distinct heightmap names across two chunks must never lose bytes. */
static Nbt make_heightmap_chunk(int base_idx, uint64_t fill_word) {
    Nbt b = {0};
    nb_tag(&b, 10, "");
    nb_tag(&b, 10, "Heightmaps");
    for (int i = 0; i < 5; i++) {
        char name[32];
        snprintf(name, sizeof name, "HM_%d", base_idx + i);
        nb_tag(&b, 12, name);
        nb_be32(&b, 37);
        for (int j = 0; j < 37; j++) nb_be64(&b, fill_word);
    }
    nb_u8(&b, 0); /* end Heightmaps */
    nb_u8(&b, 0); /* end root */
    return b;
}

static void test_nine_heightmaps(void) {
    Nbt c0 = make_heightmap_chunk(0, 0);
    Nbt c1 = make_heightmap_chunk(5, 0);

    /* Direct codec must reject a 9th distinct heightmap key so store falls back to Zstd. */
    AgCodec *c = ag_codec_new();
    assert(c);
    uint8_t *out = malloc(1 << 20);
    assert(out);
    AgRecord recs[2] = {{0, c0.d, (uint32_t)c0.n}, {1, c1.d, (uint32_t)c1.n}};
    assert(ag_encode(c, recs, 2, out, 1 << 20) == 0);
    free(out);
    ag_codec_free(c);

    /* Full store round-trip with pack + flush + reopen must return exact bytes. */
    Disk disk = {.quiet = 1};
    AgStore *s = ag_store_open(disk_files(&disk), AG_DEFAULTS);
    assert(s);
    uint8_t r0[16] = {1}, r1[16] = {2}, got_r[16];
    assert(ag_store_save(s, 0, 0, 0, NULL, r0, c0.d, c0.n) == AG_OK);
    assert(ag_store_save(s, 0, 1, 0, NULL, r1, c1.d, c1.n) == AG_OK);
    assert(ag_store_settle_region(s, 0, 0) == AG_OK);
    assert(ag_store_flush(s) == AG_OK);
    ag_store_free(s);

    s = ag_store_open(disk_files(&disk), AG_DEFAULTS);
    assert(s);
    AgBytes got;
    assert(ag_store_load(s, 0, 0, 0, got_r, &got, NULL) == AG_OK);
    assert(got.len == c0.n && !memcmp(got.data, c0.d, c0.n));
    assert(ag_store_load(s, 0, 1, 0, got_r, &got, NULL) == AG_OK);
    assert(got.len == c1.n && !memcmp(got.data, c1.d, c1.n));
    ag_store_free(s);
    for (int i = 0; i < disk.n; i++) { free(disk.f[i].now); free(disk.f[i].safe); }
    free(c0.d); free(c1.d);
}

/* 3. An empty section without Y before a real Y=0 section must round-trip byte-exact. */
static void test_empty_section_without_y(void) {
    Nbt b = {0};
    nb_tag(&b, 10, "");
    nb_tag(&b, 9, "sections"); nb_u8(&b, 10); nb_be32(&b, 2);
    /* Section 0: empty, no Y */
    nb_u8(&b, 0);
    /* Section 1: real Y=0 with block_states + BlockLight */
    nb_tag(&b, 1, "Y"); nb_u8(&b, 0);
    nb_tag(&b, 10, "block_states");
    emit_palette(&b, 2);
    emit_block_data(&b, 0x1010101010101010ull);
    nb_u8(&b, 0);
    nb_tag(&b, 7, "BlockLight"); nb_be32(&b, 2048);
    for (int i = 0; i < 2048; i++) nb_u8(&b, (uint8_t)((i * 7) & 0xFF));
    nb_u8(&b, 0); /* end section 1 */
    nb_u8(&b, 0); /* end root */

    AgCodec *c = ag_codec_new();
    assert(c);
    uint8_t *out = malloc(1 << 20);
    assert(out);
    AgRecord rec = {0, b.d, (uint32_t)b.n};
    size_t sz = ag_encode(c, &rec, 1, out, 1 << 20);
    assert(sz > 0);
    AgRecord back[AG_SLOTS];
    int n = ag_decode(c, out, sz, back);
    assert(n == 1 && back[0].len == rec.len && !memcmp(back[0].data, rec.data, rec.len));
    free(b.d); free(out); ag_codec_free(c);
}

/* 4. Unread read-ahead entries after a disconnect must not stall background packing or future read-ahead. */
static void test_packing_no_stall_after_ahead(void) {
    Disk disk = {.quiet = 1, .clock = 1000};
    AgSettings set = {1000, 5000, 65536, -3};
    AgStore *s = ag_store_open(disk_files(&disk), set);
    assert(s);

    /* ~12 KiB incompressible records fit under cache_bytes/4 (16 KiB) so they stay raw in cache:
     * 3 prefetched areas = ~36 KiB >= cache_bytes/2 (32 KiB), leaving the 4th queued in `ahead`. */
    Nbt payload = {0};
    nb_tag(&payload, 10, "");
    nb_tag(&payload, 7, "blob"); nb_be32(&payload, 12288);
    for (int i = 0; i < 12288; i++) nb_u8(&payload, (uint8_t)rnd());
    nb_u8(&payload, 0);

    for (int a = 0; a < 4; a++) {
        uint8_t rev[16] = {(uint8_t)(a + 1)};
        assert(ag_store_save(s, 0, a * 4, 0, NULL, rev, payload.d, payload.n) == AG_OK);
    }
    assert(ag_store_settle_region(s, 0, 0) == AG_OK);
    assert(ag_store_flush(s) == AG_OK);

    /* Reopen with empty cache and queue read-ahead for all 4 packed areas. */
    ag_store_free(s);
    s = ag_store_open(disk_files(&disk), set);
    assert(s);
    int32_t xz[8] = {0, 0, 4, 0, 8, 0, 12, 0};
    ag_store_ahead(s, 0, xz, 4);

    /* Dispatch decode jobs until plan_ahead stops at half-cache unread, leaving area 3 queued. */
    int dispatched = 0;
    for (int step = 0; step < 8; step++) {
        AgBytes job, made;
        uint64_t id = ag_store_plan(s, 0, &job);
        if (!id) break;
        assert(ag_job_work(job.data, job.len, &made) == 0);
        assert(ag_store_finish(s, id, made.data, made.len) == AG_OK);
        free(job.data); free(made.data);
        dispatched++;
    }
    assert(dispatched == 3);

    /* Save a fresh chunk in area 5, simulate player disconnect (no loads), advance clock past settle_ms. */
    uint8_t rev5[16] = {99};
    assert(ag_store_save(s, 0, 20, 0, NULL, rev5, payload.d, payload.n) == AG_OK);
    disk.clock += 5000;

    int packed_jobs = 0;
    for (int step = 0; step < 32; step++) {
        AgBytes job, made;
        uint64_t id = ag_store_plan(s, 1, &job);
        if (!id) break;
        assert(ag_job_work(job.data, job.len, &made) == 0);
        assert(ag_store_finish(s, id, made.data, made.len) == AG_OK);
        free(job.data); free(made.data);
        packed_jobs++;
    }
    assert(packed_jobs >= 1);
    assert(ag_store_stats(s)->waiting_areas == 0);

    /* After 30 s, abandoned prefetches expire so read-ahead resumes for a new player (area 3). */
    disk.clock += 31000;
    AgBytes job, made;
    uint64_t id = ag_store_plan(s, 0, &job);
    assert(id != 0);
    assert(ag_job_work(job.data, job.len, &made) == 0);
    assert(ag_store_finish(s, id, made.data, made.len) == AG_OK);
    free(job.data); free(made.data);
    uint8_t got_r[16];
    AgBytes got;
    assert(ag_store_load(s, 0, 12, 0, got_r, &got, NULL) == AG_OK);
    assert(ag_store_stats(s)->read_ahead_hits >= 1);

    ag_store_free(s);
    for (int i = 0; i < disk.n; i++) { free(disk.f[i].now); free(disk.f[i].safe); }
    free(payload.d);
}

/* 5. Tiny or zero cache_bytes must still load packed records cleanly without false AG_CORRUPT. */
static void test_tiny_cache_load(void) {
    Disk disk = {.quiet = 1, .clock = 1000};
    Nbt payload = {0};
    nb_tag(&payload, 10, "");
    nb_tag(&payload, 7, "data"); nb_be32(&payload, 16384);
    for (int i = 0; i < 16384; i++) nb_u8(&payload, (uint8_t)(i ^ (i >> 5)));
    nb_u8(&payload, 0);

    AgStore *s = ag_store_open(disk_files(&disk), AG_DEFAULTS);
    uint8_t rev[16] = {7};
    assert(ag_store_save(s, 0, 2, 3, NULL, rev, payload.d, payload.n) == AG_OK);
    assert(ag_store_settle_region(s, 0, 0) == AG_OK);
    assert(ag_store_flush(s) == AG_OK);
    ag_store_free(s);

    size_t caps[3] = {0, 64, 512};
    for (int ci = 0; ci < 3; ci++) {
        AgSettings small = {15000, 600000, caps[ci], -3};
        s = ag_store_open(disk_files(&disk), small);
        assert(s);
        uint8_t got_r[16];
        AgBytes got;
        assert(ag_store_load(s, 0, 2, 3, got_r, &got, NULL) == AG_OK);
        assert(got.len == payload.n && !memcmp(got.data, payload.d, payload.n));
        ag_store_free(s);
    }
    for (int i = 0; i < disk.n; i++) { free(disk.f[i].now); free(disk.f[i].safe); }
    free(payload.d);
}

/* 6. Null-pointer safety on ag_encode/ag_decode, and format-1 pack detection. */
static void test_null_and_v1_error(void) {
    AgCodec *c = ag_codec_new();
    AgRecord rec[AG_SLOTS] = {0};
    uint8_t buf[16] = {0};
    assert(ag_encode(NULL, rec, 1, buf, sizeof buf) == 0);
    assert(ag_encode(c, NULL, 1, buf, sizeof buf) == 0);
    assert(ag_encode(c, rec, 1, NULL, sizeof buf) == 0);
    assert(ag_decode(NULL, buf, sizeof buf, rec) == -1);
    assert(ag_decode(c, NULL, sizeof buf, rec) == -1);
    assert(ag_decode(c, buf, sizeof buf, NULL) == -1);
    /* First byte 0 (Aragonite v1 range coder) is cleanly rejected by v2 decoder. */
    assert(ag_decode(c, buf, sizeof buf, rec) == -1);
    ag_codec_free(c);

    /* Verify store reports older format 1 explicitly when loading a v1 MODEL pack (first byte 0). */
    Nbt payload = {0};
    nb_tag(&payload, 10, ""); nb_tag(&payload, 1, "x"); nb_u8(&payload, 1); nb_u8(&payload, 0);
    uint8_t rev[16] = {3};
    Disk disk2 = {.quiet = 1, .clock = 1000};
    AgStore *s = ag_store_open(disk_files(&disk2), (AgSettings){1, 1, 65536, -3});
    assert(ag_store_save(s, 0, 0, 0, NULL, rev, payload.d, payload.n) == AG_OK);
    disk2.clock += 100;
    AgBytes job;
    uint64_t id = ag_store_plan(s, 1, &job);
    assert(id != 0);
    free(job.data);
    uint8_t fake_v1[16] = {2 /* MODEL */, (uint8_t)payload.n, 0, 0, 0, 0 /* v1 byte 0 */, 1, 2, 3, 4};
    assert(ag_store_finish(s, id, fake_v1, 10) == AG_OK);
    uint8_t got_r[16];
    AgBytes got;
    assert(ag_store_load(s, 0, 0, 0, got_r, &got, NULL) == AG_CORRUPT);
    assert(strstr(ag_store_error(s), "format 1") != NULL);
    ag_store_free(s);
    for (int i = 0; i < disk2.n; i++) { free(disk2.f[i].now); free(disk2.f[i].safe); }
    free(payload.d);
}

/* 7. If drain_list fails before a new region is written, flush must not fail syncing a nonexistent region file. */
static void test_rollback_dirty_state(void) {
    Disk disk = {.quiet = 1, .clock = 1000};
    AgStore *s = ag_store_open(disk_files(&disk), AG_DEFAULTS);
    assert(s);
    /* Make an incompressible > 512 KiB record so append triggers drain_region -> drain_list immediately on a brand-new region. */
    Nbt big = {0};
    nb_tag(&big, 10, "");
    nb_tag(&big, 7, "raw"); nb_be32(&big, 600000);
    for (int i = 0; i < 600000; i++) nb_u8(&big, (uint8_t)rnd());
    nb_u8(&big, 0);

    uint8_t rev[16] = {5};
    /* Fail the very first disk write (which is drain_list writing regions.list). */
    disk.fail_in = 1;
    assert(ag_store_save(s, 0, 0, 0, NULL, rev, big.d, big.n) == AG_FAILED);
    /* Region r.0.0.arag was never written; flush must still succeed (syncing only regions.list if needed). */
    assert(ag_store_flush(s) == AG_OK);
    ag_store_free(s);
    for (int i = 0; i < disk.n; i++) { free(disk.f[i].now); free(disk.f[i].safe); }
    free(big.d);
}

/* 8. Duplicate heightmap keys with different values in one chunk must round-trip exact in codec. */
static void test_duplicate_heightmap_key(void) {
    Nbt b = {0};
    nb_tag(&b, 10, "");
    nb_tag(&b, 10, "Heightmaps");
    nb_tag(&b, 12, "WORLD_SURFACE");
    nb_be32(&b, 37);
    for (int j = 0; j < 37; j++) nb_be64(&b, j == 0 ? 1ull : 0ull);
    nb_tag(&b, 12, "WORLD_SURFACE");
    nb_be32(&b, 37);
    for (int j = 0; j < 37; j++) nb_be64(&b, 0ull);
    nb_u8(&b, 0); /* end Heightmaps */
    nb_u8(&b, 0); /* end root */

    AgCodec *c = ag_codec_new();
    assert(c);
    uint8_t *out = malloc(1 << 20);
    assert(out);
    AgRecord rec = {0, b.d, (uint32_t)b.n};
    size_t sz = ag_encode(c, &rec, 1, out, 1 << 20);
    assert(sz > 0);
    AgRecord back[AG_SLOTS];
    int n = ag_decode(c, out, sz, back);
    assert(n == 1 && back[0].len == rec.len && !memcmp(back[0].data, rec.data, rec.len));
    free(b.d); free(out); ag_codec_free(c);
}

/* 9. Continuous read-ahead streaming must not starve background packing past the 15 s cap. */
static void test_continuous_ahead_does_not_starve_packing(void) {
    Disk disk = {.quiet = 1, .clock = 1000};
    AgSettings set = {1000, 5000, 256 << 10, -3};
    AgStore *s = ag_store_open(disk_files(&disk), set);
    assert(s);

    Nbt payload = {0};
    nb_tag(&payload, 10, "");
    nb_tag(&payload, 7, "blob"); nb_be32(&payload, 8192);
    for (int i = 0; i < 8192; i++) nb_u8(&payload, (uint8_t)rnd());
    nb_u8(&payload, 0);

    for (int a = 0; a < 20; a++) {
        uint8_t rev[16] = {(uint8_t)(a + 1)};
        assert(ag_store_save(s, 0, (a % 8) * 4, (a / 8) * 4, NULL, rev, payload.d, payload.n) == AG_OK);
    }
    assert(ag_store_settle_region(s, 0, 0) == AG_OK);
    assert(ag_store_flush(s) == AG_OK);
    ag_store_free(s);

    s = ag_store_open(disk_files(&disk), set);
    assert(s);
    /* Save one fresh chunk in area 24 (x=0, z=12) that wants to be packed. */
    uint8_t rev_f[16] = {200};
    assert(ag_store_save(s, 0, 0, 12, NULL, rev_f, payload.d, payload.n) == AG_OK);
    assert(ag_store_stats(s)->waiting_areas == 1);

    /* Continuously feed uncached read-ahead and consume prefetched chunks for 18 s (< 20 unique areas)
     * so read-ahead never goes idle on its own; only the 15 s cap lets packing finish. */
    for (int step = 0; step < 18; step++) {
        int a = step;
        int32_t xz[2] = {(a % 8) * 4, (a / 8) * 4};
        ag_store_ahead(s, 0, xz, 1);
        disk.clock += 1000;
        AgBytes job, made;
        uint64_t id = ag_store_plan(s, 1, &job);
        if (id) {
            assert(ag_job_work(job.data, job.len, &made) == 0);
            assert(ag_store_finish(s, id, made.data, made.len) == AG_OK);
            free(job.data); free(made.data);
        }
        uint8_t got_r[16];
        AgBytes got;
        assert(ag_store_load(s, 0, xz[0], xz[1], got_r, &got, NULL) == AG_OK);
    }
    assert(ag_store_stats(s)->waiting_areas == 0);

    ag_store_free(s);
    for (int i = 0; i < disk.n; i++) { free(disk.f[i].now); free(disk.f[i].safe); }
    free(payload.d);
}

/* 10. A wasteful region skipped for rewrite due to an in-flight decode job must still rewrite once idle. */
static void test_deferred_rewrite_after_decode(void) {
    Disk disk = {.quiet = 1, .clock = 1000};
    AgSettings set = {1000, 5000, 1 << 20, -3};
    AgStore *s = ag_store_open(disk_files(&disk), set);
    assert(s);

    Nbt payload = {0};
    nb_tag(&payload, 10, "");
    nb_tag(&payload, 7, "blob"); nb_be32(&payload, 16384);
    for (int i = 0; i < 16384; i++) nb_u8(&payload, (uint8_t)rnd());
    nb_u8(&payload, 0);

    /* Pack area 0 first so we can issue a decode job against region (0, 0). */
    uint8_t r0[16] = {1};
    assert(ag_store_save(s, 0, 0, 0, NULL, r0, payload.d, payload.n) == AG_OK);
    assert(ag_store_settle_region(s, 0, 0) == AG_OK);
    /* Overwrite chunk (4, 0) several times to create > 32 KiB of dead space, then pack area 1 via plan/finish
     * without rewriting yet. */
    uint8_t prev[16] = {0}, next[16] = {10};
    for (int w = 0; w < 6; w++) {
        next[0] = (uint8_t)(10 + w);
        assert(ag_store_save(s, 0, 4, 0, w ? prev : NULL, next, payload.d, payload.n) == AG_OK);
        memcpy(prev, next, 16);
    }
    assert(ag_store_flush(s) == AG_OK);
    ag_store_free(s);

    /* Reopen: first plan call sweeps regions.list and opens region (0, 0); second call plans area 1's pack. */
    s = ag_store_open(disk_files(&disk), set);
    assert(s);
    disk.clock += 5000;
    AgBytes pjob = {0}, pmade = {0};
    uint64_t pid = ag_store_plan(s, 1, &pjob);
    if (!pid) pid = ag_store_plan(s, 1, &pjob);
    assert(pid != 0);
    assert(ag_job_work(pjob.data, pjob.len, &pmade) == 0);
    assert(ag_store_finish(s, pid, pmade.data, pmade.len) == AG_OK);
    free(pjob.data); free(pmade.data);
    assert(ag_store_stats(s)->waiting_areas == 0);
    assert(ag_store_stats(s)->rewrites == 0);

    /* Start an in-flight decode job on area 0 in the same region, then advance past pause cap so plan_pack
     * visits the wasteful region while r->jobs == 1. */
    int32_t xz[2] = {0, 0};
    ag_store_ahead(s, 0, xz, 1);
    AgBytes djob, dmade;
    uint64_t did = ag_store_plan(s, 1, &djob);
    assert(did != 0);
    disk.clock += 20000;
    AgBytes tmp;
    /* Forced plan_pack inspects the wasteful region while r->jobs == 1. */
    assert(ag_store_plan(s, 1, &tmp) == 0);
    assert(ag_store_stats(s)->rewrites == 0);

    /* Now finish the decode job and advance clock 2 s: rewrite must fire! */
    assert(ag_job_work(djob.data, djob.len, &dmade) == 0);
    assert(ag_store_finish(s, did, dmade.data, dmade.len) == AG_OK);
    free(djob.data); free(dmade.data);
    disk.clock += 2000;
    assert(ag_store_plan(s, 1, &tmp) == 0);
    assert(ag_store_stats(s)->rewrites == 1);

    ag_store_free(s);
    for (int i = 0; i < disk.n; i++) { free(disk.f[i].now); free(disk.f[i].safe); }
    free(payload.d);
}

int main(void) {
    test_malformed_containers();
    test_nine_heightmaps();
    test_empty_section_without_y();
    test_packing_no_stall_after_ahead();
    test_tiny_cache_load();
    test_null_and_v1_error();
    test_rollback_dirty_state();
    test_duplicate_heightmap_key();
    test_continuous_ahead_does_not_starve_packing();
    test_deferred_rewrite_after_decode();
    puts("ok: all regression tests passed");
    return 0;
}
