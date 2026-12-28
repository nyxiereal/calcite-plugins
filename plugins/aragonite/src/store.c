#include "store.h"
#include "codec.h"
#include "../vendor/zstd.h"
#include <stdarg.h>
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef uint8_t u8;
typedef uint16_t u16;
typedef uint32_t u32;
typedef uint64_t u64;
typedef int64_t i64;

const AgSettings AG_DEFAULTS = {15000, 600000, (size_t)128 << 20, -3};

#ifndef AG_WBUF_FLUSH
#define AG_WBUF_FLUSH (512 << 10)
#endif
#ifndef AG_LIST_WBUF_FLUSH
#define AG_LIST_WBUF_FLUSH 4096
#endif

enum {
    SIDE = 32, SLOTS = SIDE * SIDE, AREAS = 64,
    HEADER = 32,
    MAGIC = 0x31524741, /* AGR1 */
    SINGLE = 1, PACK = 2, MARK = 3, FIRST = 4,
    ZSTD = 1, MODEL = 2, ZSTD_MANY = 3,
    NOTHING = 0, FRESH = 1, PACKED = 2, DELETED = 3, BAD = 4,
    MAX_REGIONS = 128, MAX_JOBS = 32, MAX_AHEAD = 4096,
    CACHE_HT = 512,
    WBUF_FLUSH = AG_WBUF_FLUSH,
    LIST_WBUF_FLUSH = AG_LIST_WBUF_FLUSH,
    MAX_POOLED_WORKERS = 32,
    PIECE = 8 << 20,
    BIGGEST = 64 << 20,
};

/* Where a chunk's newest record is. */
typedef struct {
    u64 at;
    u32 len;
    u8 state;
    u8 revision[16];
} Slot;

typedef struct Region {
    struct Region *next;
    int x, z;
    u64 end, used;
    u64 wbase;       /* disk offset where wbuf begins; logical file end is r->end = wbase + wlen */
    u8 *wbuf;
    size_t wlen, wcap;
    u32 chain;       /* the last record's hash, which the next one names */
    u8 dirty;        /* written to since the last flush */
    u8 unmarked;     /* flushed since the last write */
    u8 unsure;       /* a killed server may have left what's in it off the disk */
    u8 damaged;      /* a record that had been on the disk is gone */
    u8 listed;       /* what the list says of it: the kinds it has, and WAITING */
    u16 jobs;
    u32 waiting;     /* areas with fresh records */
    u64 check;       /* when an area may be due */
    u64 quiet[AG_KINDS][AREAS]; /* when an area was last saved to, 0 where it has nothing fresh */
    u8 busy[AG_KINDS][AREAS];
    Slot slot[AG_KINDS][SLOTS];
} Region;

enum { WAITING = 128 };
enum { JOB_DECODE = 1, JOB_PACK = 2 };

typedef struct Unpacked {
    struct Unpacked *prev, *next;
    struct Unpacked *hnext;
    int x, z, kind, area;
    u64 at, used, cached_at;
    size_t size;
    u16 left;        /* slots nobody has read yet */
    u8 early;        /* decoded before anything asked for it */
    u8 compressed;   /* 0 = raw records (zero-copy load), 1 = zstd-compressed per record */
    u32 from[16], len[16], raw[16];
    u8 *data;
} Unpacked;

typedef struct {
    u64 id;
    int type, x, z, kind, area;
    u64 at;
    u32 raw;
    u16 mask, dead;
    u8 revision[16][16];
} Job;

typedef struct { int x, z, kind, area; } Wanted;
typedef struct { int x, z; u8 kinds; } Listed;

struct AgStore {
    AgFiles f;
    AgSettings set;
    AgStats stats;
    char error[200];
    Region *regions;
    int open;
    u64 clock;
    Unpacked *cache_head, *cache_tail;
    Unpacked *cache_ht[CACHE_HT];
    size_t cached;
    Job jobs[MAX_JOBS];
    int njobs;
    u64 next_job;
    Wanted ahead[MAX_AHEAD]; /* a ring: packs to decode before they're read, the soonest first */
    int ahead_from, nahead;
    Listed *list;
    u32 nlist, list_cap;
    u32 *list_index; u32 list_slots;
    u64 list_end, list_wbase;
    u8 *list_wbuf; size_t list_wlen, list_wcap;
    u8 list_dirty, list_ready;
    u32 sweep;
    u64 next_sweep;
    u64 pack_paused_since;
    AgCodec *codec;
    ZSTD_CCtx *cctx;
    ZSTD_DCtx *dctx;
    u8 *buf; size_t buf_cap;
    u8 *raw; size_t raw_cap;
};

/* ---- reusable worker context pool for ag_job_work ---- */
typedef struct Worker {
    struct Worker *next;
    AgCodec *codec;
    ZSTD_DCtx *dctx;
    ZSTD_CCtx *cctx;
} Worker;

static atomic_flag pool_lock = ATOMIC_FLAG_INIT;
static Worker *pool_head;
static int pool_count;

static void pool_acquire_lock(void) {
    while (atomic_flag_test_and_set_explicit(&pool_lock, memory_order_acquire)) {}
}
static void pool_release_lock(void) {
    atomic_flag_clear_explicit(&pool_lock, memory_order_release);
}

static void worker_free(Worker *w) {
    if (!w) return;
    ag_codec_free(w->codec);
    ZSTD_freeDCtx(w->dctx);
    ZSTD_freeCCtx(w->cctx);
    free(w);
}

static Worker *worker_acquire(void) {
    Worker *w = NULL;
    pool_acquire_lock();
    if (pool_head) {
        w = pool_head;
        pool_head = w->next;
        w->next = NULL;
        pool_count--;
    }
    pool_release_lock();
    if (w) return w;
    w = calloc(1, sizeof *w);
    if (!w) return NULL;
    w->codec = ag_codec_new();
    w->dctx = ZSTD_createDCtx();
    w->cctx = ZSTD_createCCtx();
    if (!w->codec || !w->dctx || !w->cctx) { worker_free(w); return NULL; }
    return w;
}

static void worker_release(Worker *w) {
    if (!w) return;
    int kept = 0;
    if (ag_codec_mem(w->codec) <= (16u << 20)) {
        pool_acquire_lock();
        if (pool_count < MAX_POOLED_WORKERS) {
            w->next = pool_head;
            pool_head = w;
            pool_count++;
            kept = 1;
        }
        pool_release_lock();
    }
    if (!kept) worker_free(w);
}

__attribute__((destructor))
static void worker_pool_cleanup(void) {
    pool_acquire_lock();
    Worker *w = pool_head;
    pool_head = NULL;
    pool_count = 0;
    pool_release_lock();
    while (w) {
        Worker *next = w->next;
        worker_free(w);
        w = next;
    }
}

/* ---- bytes ---- */
static u16 get16(const u8 *p) { return (u16)(p[0] | p[1] << 8); }
static u32 get32(const u8 *p) { return (u32)p[0] | (u32)p[1] << 8 | (u32)p[2] << 16 | (u32)p[3] << 24; }
static u64 get64(const u8 *p) { return get32(p) | (u64)get32(p + 4) << 32; }
static void set16(u8 *p, u16 v) { p[0] = (u8)v; p[1] = (u8)(v >> 8); }
static void set32(u8 *p, u32 v) { for (int i = 0; i < 4; i++) p[i] = (u8)(v >> i * 8); }
static void set64(u8 *p, u64 v) { set32(p, (u32)v); set32(p + 4, (u32)(v >> 32)); }

/* XXH64. */
#define P1 0x9E3779B185EBCA87ull
#define P2 0xC2B2AE3D27D4EB4Full
#define P3 0x165667B19E3779F9ull
#define P4 0x85EBCA77C2B2AE63ull
#define P5 0x27D4EB2F165667C5ull
static u64 rol(u64 v, int n) { return v << n | v >> (64 - n); }
static u64 xround(u64 a, u64 v) { return rol(a + v * P2, 31) * P1; }
static u64 hash64(const u8 *p, size_t n, u64 seed) {
    const u8 *end = p + n;
    u64 h;
    if (n >= 32) {
        u64 v[4] = {seed + P1 + P2, seed + P2, seed, seed - P1};
        for (; end - p >= 32; p += 32) for (int i = 0; i < 4; i++) v[i] = xround(v[i], get64(p + i * 8));
        h = rol(v[0], 1) + rol(v[1], 7) + rol(v[2], 12) + rol(v[3], 18);
        for (int i = 0; i < 4; i++) h = (h ^ xround(0, v[i])) * P1 + P4;
    } else h = seed + P5;
    h += n;
    for (; end - p >= 8; p += 8) h = rol(h ^ xround(0, get64(p)), 27) * P1 + P4;
    if (end - p >= 4) { h = rol(h ^ get32(p) * P1, 23) * P2 + P3; p += 4; }
    for (; p < end; p++) h = rol(h ^ *p * P5, 11) * P1;
    h = (h ^ h >> 33) * P2;
    h = (h ^ h >> 29) * P3;
    return h ^ h >> 32;
}

static int fail(AgStore *s, int code, const char *form, ...) {
    va_list a;
    va_start(a, form);
    vsnprintf(s->error, sizeof s->error, form, a);
    va_end(a);
    return code;
}

static u8 *room(u8 **buf, size_t *cap, size_t n) {
    if (n > *cap) {
        size_t c = n + n / 4 + 4096;
        u8 *b = realloc(*buf, c);
        if (!b) return NULL;
        *buf = b;
        *cap = c;
    }
    return *buf;
}

static void name_of(char out[48], int x, int z) { snprintf(out, 48, "r.%d.%d.arag", x, z); }

int ag_region_name(const char *name, int *rx, int *rz) {
    int n = 0;
    if (sscanf(name, "r.%d.%d.arag%n", rx, rz, &n) != 2 || n == 0 || name[n]) return 0;
    char again[48];
    name_of(again, *rx, *rz);
    return !strcmp(again, name);
}

/* ---- which regions there are ----
 * `regions.list`: 16 bytes for each time what's known of a region changed, x, z, its kinds and whether it has
 * fresh records, and a hash. The last for a region counts. */
static const char LIST[] = "regions.list";

static u32 list_hash(int x, int z) { u32 h = (u32)x * 0x9E3779B1u ^ (u32)z * 0x85EBCA77u; return h ^ h >> 15; }

static Listed *list_find(AgStore *s, int x, int z) {
    if (!s->list_slots) return NULL;
    for (u32 i = list_hash(x, z);; i++) {
        u32 at = s->list_index[i & (s->list_slots - 1)];
        if (!at) return NULL;
        if (s->list[at - 1].x == x && s->list[at - 1].z == z) return &s->list[at - 1];
    }
}

static Listed *list_add(AgStore *s, int x, int z) {
    if (s->nlist == s->list_cap) {
        u32 cap = s->list_cap ? s->list_cap * 2 : 256;
        Listed *l = realloc(s->list, cap * sizeof *l);
        if (!l) return NULL;
        s->list = l;
        u32 *index = calloc(cap * 2, sizeof *index);
        if (!index) return NULL;
        free(s->list_index);
        s->list_index = index;
        s->list_cap = cap;
        s->list_slots = cap * 2;
        for (u32 j = 0; j < s->nlist; j++) {
            u32 i = list_hash(l[j].x, l[j].z);
            while (index[i & (s->list_slots - 1)]) i++;
            index[i & (s->list_slots - 1)] = j + 1;
        }
    }
    u32 i = list_hash(x, z);
    while (s->list_index[i & (s->list_slots - 1)]) i++;
    s->list[s->nlist] = (Listed){x, z, 0};
    s->list_index[i & (s->list_slots - 1)] = ++s->nlist;
    return &s->list[s->nlist - 1];
}

static void list_entry(u8 e[16], const Listed *l) {
    set32(e, (u32)l->x);
    set32(e + 4, (u32)l->z);
    set32(e + 8, l->kinds);
    set32(e + 12, (u32)hash64(e, 12, 7));
}

static int drain_list(AgStore *s) {
    if (!s->list_wlen) return AG_OK;
    if (s->f.write(s->f.of, LIST, s->list_wbase, s->list_wbuf, s->list_wlen))
        return fail(s, AG_FAILED, "can't write %s", LIST);
    s->list_wbase += s->list_wlen;
    s->list_wlen = 0;
    s->list_dirty = 1;
    return AG_OK;
}

static int list_read(AgStore *s) {
    if (s->list_ready) return AG_OK;
    i64 size = s->f.size(s->f.of, LIST);
    if (size < -1) return fail(s, AG_FAILED, "can't read %s", LIST);
    for (u64 at = 0; size > 0 && at < (u64)size;) {
        size_t n = (u64)size - at < PIECE ? (size_t)((u64)size - at) : PIECE;
        u8 *b = room(&s->buf, &s->buf_cap, n);
        if (!b) return fail(s, AG_FAILED, "out of memory");
        if (s->f.read(s->f.of, LIST, at, b, n)) return fail(s, AG_FAILED, "can't read %s", LIST);
        for (size_t i = 0; i + 16 <= n; i += 16) {
            if (get32(b + i + 12) != (u32)hash64(b + i, 12, 7)) continue; /* cut off by a crash: its region says it again */
            int x = (int)get32(b + i), z = (int)get32(b + i + 4);
            Listed *l = list_find(s, x, z);
            if (!l) l = list_add(s, x, z);
            if (!l) return fail(s, AG_FAILED, "out of memory");
            l->kinds = b[i + 8];
        }
        at += n;
    }
    s->list_end = size > 0 ? (u64)size / 16 * 16 : 0;
    s->list_wbase = s->list_end;
    s->list_wlen = 0;
    s->list_dirty = s->list_end > 0; /* as `Region.unsure` */
    s->list_ready = 1;
    return AG_OK;
}

/* Says what a region has now, where that changed. Buffered until region drain or flush. */
static int list_say(AgStore *s, Region *r, u8 kinds) {
    if (r->listed == kinds) return AG_OK;
    int code = list_read(s);
    if (code) return code;
    Listed *l = list_find(s, r->x, r->z);
    if (!l && !(l = list_add(s, r->x, r->z))) return fail(s, AG_FAILED, "out of memory");
    if (l->kinds != kinds) {
        if (!room(&s->list_wbuf, &s->list_wcap, s->list_wlen + 16))
            return fail(s, AG_FAILED, "out of memory");
        u8 was = l->kinds;
        size_t prev_wlen = s->list_wlen;
        u64 prev_end = s->list_end;
        l->kinds = kinds;
        list_entry(s->list_wbuf + s->list_wlen, l);
        s->list_wlen += 16;
        s->list_end += 16;
        s->list_dirty = 1;
        if (s->list_wlen >= LIST_WBUF_FLUSH) {
            if (drain_list(s)) {
                l->kinds = was;
                s->list_wlen = prev_wlen;
                s->list_end = prev_end;
                return AG_FAILED;
            }
        }
    }
    r->listed = kinds;
    return AG_OK;
}

/* Written anew once most of it is out of date. */
static int list_shorten(AgStore *s) {
    if (s->list_wlen || s->list_end < 1 << 16 || s->list_end / 16 < (u64)s->nlist * 4) return AG_OK;
    size_t n = (size_t)s->nlist * 16;
    u8 *b = room(&s->buf, &s->buf_cap, n);
    if (!b) return AG_OK;
    for (u32 i = 0; i < s->nlist; i++) list_entry(b + i * 16, &s->list[i]);
    if (n > PIECE || s->f.replace(s->f.of, LIST, b, n)) return AG_OK;
    s->list_end = n;
    s->list_wbase = n;
    s->list_dirty = 0;
    return AG_OK;
}

/* ---- region files ---- */
static void header(u8 h[HEADER], int type, int kind, int codec, int area, u32 len, u32 raw, u32 chain, const u8 *body) {
    set32(h, MAGIC);
    h[4] = (u8)type; h[5] = (u8)kind; h[6] = (u8)codec; h[7] = (u8)area;
    set32(h + 8, len);
    set32(h + 12, raw);
    set32(h + 16, chain);
    set64(h + 20, hash64(body, len, 0));
    set32(h + 28, (u32)hash64(h, 28, 1));
}

static int header_ok(const u8 *h) {
    return get32(h) == MAGIC && get32(h + 28) == (u32)hash64(h, 28, 1) && h[4] >= SINGLE && h[4] <= FIRST && h[5] < AG_KINDS && h[7] < AREAS && get32(h + 8) <= BIGGEST;
}

static int slot_in(int area, int i) { return (area >> 3) * 4 * SIDE + (i >> 2) * SIDE + (area & 7) * 4 + (i & 3); }
static int area_of(int slot) { return slot / SIDE / 4 * 8 + slot % SIDE / 4; }

/* The parts of a record's body before what's compressed, or 0 where it's too short. */
static size_t lead(const u8 *h, const u8 *body, u32 len) {
    if (h[4] == SINGLE) return len >= 19 && get16(body) < SLOTS ? 19 : 0;
    if (h[4] == PACK && len >= 4) {
        size_t n = 4 + 16 * (size_t)__builtin_popcount(get16(body));
        return get16(body) && !(get16(body + 2) & ~get16(body)) && len >= n ? n : 0;
    }
    return 0;
}

/* Takes a record into the region's memory. */
static int take(Region *r, const u8 *h, const u8 *body, u64 at) {
    u32 len = get32(h + 8);
    int kind = h[5];
    if (h[4] == MARK || h[4] == FIRST) return 1;
    if (!lead(h, body, len)) return 0;
    if (h[4] == SINGLE) {
        int i = get16(body);
        Slot *o = &r->slot[kind][i];
        o->at = at;
        o->len = HEADER + len;
        o->state = body[2] ? DELETED : FRESH;
        memcpy(o->revision, body + 3, 16);
        return 1;
    }
    u16 mask = get16(body), dead = get16(body + 2);
    const u8 *rev = body + 4;
    for (int i = 0; i < 16; i++) if (mask >> i & 1) {
        Slot *o = &r->slot[kind][slot_in(h[7], i)];
        o->at = at;
        o->len = HEADER + len;
        o->state = dead >> i & 1 ? DELETED : PACKED;
        memcpy(o->revision, rev, 16);
        rev += 16;
    }
    return 1;
}

static u8 kinds_of(const Region *r) {
    u8 k = r->waiting ? WAITING : 0;
    for (int i = 0; i < AG_KINDS; i++) for (int j = 0; j < SLOTS; j++) if (r->slot[i][j].state) { k |= (u8)(1 << i); break; }
    return k;
}

/* Which areas have something fresh, as if last saved to at `then`. */
static void count_waiting(Region *r, u64 then) {
    r->waiting = 0;
    memset(r->quiet, 0, sizeof r->quiet);
    for (int k = 0; k < AG_KINDS; k++) for (int i = 0; i < SLOTS; i++) if (r->slot[k][i].state == FRESH && !r->quiet[k][area_of(i)]) {
        r->quiet[k][area_of(i)] = then ? then : 1;
        r->waiting++;
    }
}

static int read_region(AgStore *s, Region *r) {
    char name[48];
    name_of(name, r->x, r->z);
    i64 size = s->f.size(s->f.of, name);
    if (size == -1) return AG_OK;
    if (size < 0 || (u64)size > (u64)1 << 40) return fail(s, AG_FAILED, "can't read %s", name);
    if ((u64)size > SIZE_MAX / 2) return fail(s, AG_FAILED, "%s is too large", name);
    size_t n = (size_t)size;
    u8 *b = malloc(n + 1);
    if (!b) return fail(s, AG_FAILED, "out of memory");
    for (size_t at = 0; at < n; at += PIECE)
        if (s->f.read(s->f.of, name, at, b + at, n - at < PIECE ? n - at : PIECE)) { free(b); return fail(s, AG_FAILED, "can't read %s", name); }
    size_t at = 0;
    u32 chain = 0;
    while (n - at >= HEADER) {
        const u8 *h = b + at;
        u32 len = get32(h + 8);
        if (!header_ok(h) || get32(h + 16) != chain || n - at - HEADER < len) break;
        if (hash64(h + HEADER, len, 0) != get64(h + 20) || !take(r, h, h + HEADER, at)) break;
        chain = get32(h + 28);
        at += HEADER + (size_t)len;
    }
    r->end = at;
    r->wbase = at;
    r->chain = chain;
    if (at < n) {
        for (size_t i = at + 1; i + HEADER <= n; i++) {
            const u8 *h = b + i;
            if (h[0] != (MAGIC & 255) || !header_ok(h) || n - i - HEADER < get32(h + 8)) continue;
            u32 len = get32(h + 8);
            if (h[4] == MARK && get64(h + 20) == hash64(h + HEADER, len, 0)) r->damaged = 1;
        }
        if (r->damaged) {
            for (size_t i = at + 1; i + HEADER <= n;) {
                const u8 *h = b + i;
                u32 len;
                if (h[0] == (MAGIC & 255) && header_ok(h) && n - i - HEADER >= (len = get32(h + 8))) {
                    if (hash64(h + HEADER, len, 0) == get64(h + 20)) take(r, h, h + HEADER, i);
                    else if (lead(h, h + HEADER, len)) {
                        if (h[4] == SINGLE) r->slot[h[5]][get16(h + HEADER)].state = BAD;
                        else for (int j = 0; j < 16; j++) if (get16(h + HEADER) >> j & 1) r->slot[h[5]][slot_in(h[7], j)].state = BAD;
                    }
                    r->chain = get32(h + 28);
                    i += HEADER + (size_t)len;
                    r->end = i;
                    r->wbase = i;
                } else i++;
            }
            s->stats.corrupt++;
            char line[160];
            snprintf(line, sizeof line, "%s is damaged at byte %llu. What can be read is kept, and chunks that are missing aren't generated again.", name, (unsigned long long)at);
            s->f.log(s->f.of, 2, line);
        }
    }
    free(b);
    return AG_OK;
}

static void drop_region(AgStore *s, Region **from) {
    Region *r = *from;
    *from = r->next;
    free(r->wbuf);
    free(r);
    s->open--;
}

static int region(AgStore *s, int x, int z, Region **out) {
    for (Region **p = &s->regions; *p; p = &(*p)->next) if ((*p)->x == x && (*p)->z == z) {
        Region *r = *p;
        *p = r->next;
        r->next = s->regions;
        s->regions = r;
        r->used = ++s->clock;
        *out = r;
        return AG_OK;
    }
    int code = list_read(s);
    if (code) return code;
    while (s->open >= MAX_REGIONS) {
        Region **pick = NULL, **second = NULL;
        for (Region **p = &s->regions; *p; p = &(*p)->next) {
            if ((*p)->dirty || (*p)->jobs || (*p)->wlen) continue;
            second = p;
            if (!(*p)->waiting) pick = p;
        }
        if (!pick) pick = second;
        if (!pick) break;
        drop_region(s, pick);
    }
    Region *r = calloc(1, sizeof *r);
    if (!r) return fail(s, AG_FAILED, "out of memory");
    r->x = x;
    r->z = z;
    code = read_region(s, r);
    if (code) { free(r); return code; }
    u64 now = s->f.now(s->f.of);
    count_waiting(r, 1);
    Listed *l = list_find(s, x, z);
    r->listed = l ? l->kinds : 0;
    r->used = ++s->clock;
    r->unsure = r->end > 0;
    /* Let reopened regions settle before background packing so login chunk streaming stays quiet. */
    r->check = (r->waiting || r->end) ? now + s->set.settle_ms : 0;
    r->next = s->regions;
    s->regions = r;
    s->open++;
    if (r->end) list_say(s, r, kinds_of(r));
    *out = r;
    return AG_OK;
}

static int drain_region(AgStore *s, Region *r) {
    if (!r->wlen) return AG_OK;
    /* Keep regions.list ahead of any region data written to disk. */
    if (drain_list(s)) return AG_FAILED;
    char name[48];
    name_of(name, r->x, r->z);
    r->dirty = 1;
    if (s->f.write(s->f.of, name, r->wbase, r->wbuf, r->wlen))
        return fail(s, AG_FAILED, "can't write %s", name);
    r->wbase += r->wlen;
    r->wlen = 0;
    return AG_OK;
}

/* Says that all before this is on the disk. Buffered into wbuf. */
static int mark(AgStore *s, Region *r) {
    if (!r->wlen) r->wbase = r->end;
    if (!room(&r->wbuf, &r->wcap, r->wlen + HEADER))
        return fail(s, AG_FAILED, "out of memory");
    u8 *m = r->wbuf + r->wlen;
    header(m, r->end ? MARK : FIRST, 0, 0, 0, 0, 0, r->chain, m);
    r->wlen += HEADER;
    r->end += HEADER;
    r->chain = get32(m + 28);
    r->dirty = 1;
    r->unmarked = 0;
    return AG_OK;
}

/* Adds a record, whose body follows HEADER bytes left free in `b`. Buffered into wbuf up to WBUF_FLUSH. */
static int append(AgStore *s, Region *r, int type, int kind, int codec, int area, u8 *b, u32 len, u32 raw, u64 *at) {
    size_t prev_wlen = r->wlen;
    u64 prev_wbase = r->wbase;
    u64 prev_end = r->end;
    u32 prev_chain = r->chain;
    u8 prev_dirty = r->dirty;
    u8 prev_unmarked = r->unmarked;

    if (!r->wlen) r->wbase = r->end;
    size_t extra = ((r->unmarked || r->end == 0) ? HEADER : 0) + HEADER + (size_t)len;
    if (!room(&r->wbuf, &r->wcap, r->wlen + extra))
        return fail(s, AG_FAILED, "out of memory");

    if (r->unmarked || r->end == 0) {
        u8 *m = r->wbuf + r->wlen;
        header(m, r->end ? MARK : FIRST, 0, 0, 0, 0, 0, r->chain, m);
        r->wlen += HEADER;
        r->end += HEADER;
        r->chain = get32(m + 28);
    }
    u64 rec_at = r->end;
    header(b, type, kind, codec, area, len, raw, r->chain, b + HEADER);
    memcpy(r->wbuf + r->wlen, b, HEADER + (size_t)len);
    r->wlen += HEADER + (size_t)len;
    r->end = rec_at + HEADER + len;
    r->chain = get32(b + 28);
    r->unmarked = 0;
    *at = rec_at;

    if (r->wlen >= WBUF_FLUSH) {
        r->dirty = prev_dirty;
        if (drain_region(s, r)) {
            r->wlen = prev_wlen;
            r->wbase = prev_wbase;
            r->end = prev_end;
            r->chain = prev_chain;
            r->unmarked = prev_unmarked;
            return AG_FAILED;
        }
    } else {
        r->dirty = 1;
    }
    return AG_OK;
}

/* Reads a record (from wbuf if buffered, otherwise from disk into `buf`) and checks it. */
static int fetch(AgStore *s, Region *r, const Slot *o, u8 **out) {
    if (r->wlen && o->at >= r->wbase && o->at <= r->wbase + r->wlen && o->len <= r->wbase + r->wlen - o->at) {
        u8 *b = r->wbuf + (o->at - r->wbase);
        if (!header_ok(b) || get32(b + 8) != o->len - HEADER || !lead(b, b + HEADER, o->len - HEADER)) {
            s->stats.corrupt++;
            return fail(s, AG_CORRUPT, "buffered record in r.%d.%d.arag is damaged", r->x, r->z);
        }
        *out = b;
        return AG_OK;
    }
    char name[48];
    name_of(name, r->x, r->z);
    u8 *b = room(&s->buf, &s->buf_cap, o->len);
    if (!b) return fail(s, AG_FAILED, "out of memory");
    if (s->f.read(s->f.of, name, o->at, b, o->len)) return fail(s, AG_FAILED, "can't read %s", name);
    if (!header_ok(b) || get32(b + 8) != o->len - HEADER || hash64(b + HEADER, o->len - HEADER, 0) != get64(b + 20) || !lead(b, b + HEADER, o->len - HEADER)) {
        s->stats.corrupt++;
        return fail(s, AG_CORRUPT, "the record at byte %llu of %s doesn't match its checksum", (unsigned long long)o->at, name);
    }
    *out = b;
    return AG_OK;
}

/* ---- decoded packs (O(1) hash lookup + doubly-linked list) ---- */
static u32 cache_bucket(int x, int z, int kind, int area, u64 at) {
    u64 h = (u64)(u32)x * 0x9E3779B185EBCA87ull ^ (u64)(u32)z * 0xC2B2AE3D27D4EB4Full ^ ((u64)kind << 8 | (u64)area) * P3 ^ at * P4;
    return (u32)((h ^ (h >> 32)) & (CACHE_HT - 1));
}

static void forget_node(AgStore *s, Unpacked *u) {
    if (u->prev) u->prev->next = u->next;
    else s->cache_head = u->next;
    if (u->next) u->next->prev = u->prev;
    else s->cache_tail = u->prev;
    u32 b = cache_bucket(u->x, u->z, u->kind, u->area, u->at);
    for (Unpacked **p = &s->cache_ht[b]; *p; p = &(*p)->hnext) {
        if (*p == u) { *p = u->hnext; break; }
    }
    s->cached -= u->size;
    free(u->data);
    free(u);
}

static Unpacked *cached(AgStore *s, int x, int z, int kind, int area, u64 at) {
    u32 b = cache_bucket(x, z, kind, area, at);
    for (Unpacked *u = s->cache_ht[b]; u; u = u->hnext)
        if (u->x == x && u->z == z && u->kind == kind && u->area == area && u->at == at) return u;
    return NULL;
}

static void forget_area(AgStore *s, int x, int z, int kind, int area) {
    for (Unpacked *u = s->cache_head; u;) {
        Unpacked *next = u->next;
        if (u->x == x && u->z == z && (kind < 0 || (u->kind == kind && u->area == area))) forget_node(s, u);
        u = next;
    }
}

/* Room for `size` more: fully read packs and stale unread prefetches go first, then oldest used. */
static void make_room(AgStore *s, size_t size) {
    u64 now = s->f.now(s->f.of);
    while (s->cache_head && s->cached + size > s->set.cache_bytes) {
        Unpacked *pick = NULL;
        int pick_cold = 0;
        for (Unpacked *u = s->cache_head; u; u = u->next) {
            int cold = !u->left || u->early == 2 || (u->early == 1 && now >= u->cached_at && now - u->cached_at >= 30000);
            if (!pick || (cold && !pick_cold) || (cold == pick_cold && u->used < pick->used)) {
                pick = u;
                pick_cold = cold;
            }
        }
        forget_node(s, pick);
    }
}

static void insert_cache(AgStore *s, Unpacked *u) {
    make_room(s, u->size);
    u->used = ++s->clock;
    u->cached_at = s->f.now(s->f.of);
    u->prev = NULL;
    u->next = s->cache_head;
    if (s->cache_head) s->cache_head->prev = u;
    else s->cache_tail = u;
    s->cache_head = u;
    u32 b = cache_bucket(u->x, u->z, u->kind, u->area, u->at);
    u->hnext = s->cache_ht[b];
    s->cache_ht[b] = u;
    s->cached += u->size;
}

static int records_valid(const AgRecord *rec, int n, u16 alive) {
    u16 mask = 0;
    for (int i = 0; i < n; i++) {
        int slot = rec[i].slot;
        if (slot > 15 || (mask >> slot & 1) || rec[i].len > AG_RECORD_MAX) return 0;
        mask |= (u16)(1u << slot);
    }
    return mask == alive;
}

/* Direct insert from validated decoded records: zero-copy uncompressed when it fits comfortably in
 * cache, falling back to Zstd -3 (shrunk to fit) for tiny caches or oversized packs. Returns NULL
 * without error if the entry cannot fit in `cache_bytes` or allocation fails. */
static Unpacked *keep_records(AgStore *s, int x, int z, int kind, int area, u64 at, const AgRecord *rec, int n, u16 alive) {
    if (!s->set.cache_bytes) return NULL;
    size_t raw_total = 0, cap = 0;
    for (int i = 0; i < n; i++) raw_total += rec[i].len;
    Unpacked *u = calloc(1, sizeof *u);
    if (!u) return NULL;
    int use_raw = raw_total <= (4u << 20) && raw_total <= s->set.cache_bytes / 4;
    if (use_raw) {
        if (!(u->data = malloc(raw_total + 1))) { free(u); return NULL; }
        size_t total = 0;
        for (int i = 0; i < n; i++) {
            int slot = rec[i].slot;
            if (rec[i].len) memcpy(u->data + total, rec[i].data, rec[i].len);
            u->from[slot] = (u32)total;
            u->len[slot] = rec[i].len;
            u->raw[slot] = rec[i].len;
            total += rec[i].len;
        }
        u->x = x; u->z = z; u->kind = kind; u->area = area; u->at = at;
        u->size = total;
        u->left = alive;
        u->compressed = 0;
        insert_cache(s, u);
        return u;
    }
    for (int i = 0; i < n; i++) cap += ZSTD_compressBound(rec[i].len);
    if (!(u->data = malloc(cap + 1))) { free(u); return NULL; }
    size_t total = 0;
    for (int i = 0; i < n; i++) {
        int slot = rec[i].slot;
        size_t l = ZSTD_compress2(s->cctx, u->data + total, cap - total, rec[i].data, rec[i].len);
        if (ZSTD_isError(l)) { free(u->data); free(u); return NULL; }
        u->from[slot] = (u32)total;
        u->len[slot] = (u32)l;
        u->raw[slot] = rec[i].len;
        total += l;
    }
    if (total > s->set.cache_bytes) { free(u->data); free(u); return NULL; }
    if (total < cap) {
        u8 *shrunk = realloc(u->data, total + 1);
        if (!shrunk) { free(u->data); free(u); return NULL; }
        u->data = shrunk;
    }
    u->x = x; u->z = z; u->kind = kind; u->area = area; u->at = at;
    u->size = total;
    u->left = alive;
    u->compressed = 1;
    insert_cache(s, u);
    return u;
}

/* Decoded pack from a worker job: byte 0 is 0 (raw) or 1 (zstd-compressed per record).
 * Enforces `cache_bytes` strictly, recompressing raw worker output when the budget is small. */
static Unpacked *keep(AgStore *s, int x, int z, int kind, int area, u64 at, const u8 *made, size_t len, u16 alive) {
    if (!s->set.cache_bytes || len < 2) return NULL;
    int comp = made[0];
    int n = made[1];
    if ((comp != 0 && comp != 1) || n > 16) return NULL;
    size_t entry_sz = comp ? 9 : 5;
    size_t lead_len = 2 + (size_t)n * entry_sz;
    if (len < lead_len) return NULL;
    size_t total = 0;
    u16 mask = 0;
    AgRecord rec[16];
    for (int i = 0; i < n; i++) {
        const u8 *e = made + 2 + (size_t)i * entry_sz;
        int slot = e[0];
        u32 raw = get32(e + 1);
        u32 l = comp ? get32(e + 5) : raw;
        if (slot > 15 || (mask >> slot & 1) || raw > AG_RECORD_MAX || l > len - lead_len - total) return NULL;
        mask |= (u16)(1u << slot);
        rec[i] = (AgRecord){(u8)slot, (u8 *)(made + lead_len + total), raw};
        total += l;
    }
    if (mask != alive || total != len - lead_len) return NULL;
    if (!comp && total > s->set.cache_bytes / 4)
        return keep_records(s, x, z, kind, area, at, rec, n, alive);
    if (total > s->set.cache_bytes) return NULL;
    Unpacked *u = calloc(1, sizeof *u);
    if (!u || !(u->data = malloc(total + 1))) { free(u); return NULL; }
    size_t off = 0;
    for (int i = 0; i < n; i++) {
        const u8 *e = made + 2 + (size_t)i * entry_sz;
        int slot = e[0];
        u32 raw = get32(e + 1);
        u32 l = comp ? get32(e + 5) : raw;
        u->from[slot] = (u32)off;
        u->len[slot] = l;
        u->raw[slot] = raw;
        off += l;
    }
    if (total) memcpy(u->data, made + lead_len, total);
    u->x = x; u->z = z; u->kind = kind; u->area = area; u->at = at;
    u->size = total;
    u->left = mask;
    u->compressed = (u8)comp;
    insert_cache(s, u);
    return u;
}

/* ---- jobs ---- */
static void put(AgBytes *b, size_t *cap, const void *from, size_t n, int *ok) {
    if (!*ok) return;
    if (b->len + n > *cap) {
        size_t c = (b->len + n) * 2 + 256;
        u8 *d = realloc(b->data, c);
        if (!d) { *ok = 0; return; }
        b->data = d;
        *cap = c;
    }
    if (n) memcpy(b->data + b->len, from, n);
    b->len += n;
}

static int zstd_one(ZSTD_DCtx *d, const u8 *from, size_t len, u32 raw, u8 *to) {
    size_t n = ZSTD_decompressDCtx(d, to, raw, from, len);
    return !ZSTD_isError(n) && n == raw;
}

/* Takes a record's compressed part apart into `out` and `r`, whose data are in `out` or in the codec. */
static int expand(AgCodec *c, ZSTD_DCtx *d, int codec, const u8 *from, size_t len, u32 raw, AgRecord r[16], u8 **own) {
    *own = NULL;
    if (codec == MODEL) return ag_decode(c, from, len, r);
    if (codec != ZSTD_MANY || len < 1 || from[0] > 16 || len < 1 + (size_t)from[0] * 5) return -1;
    int n = from[0];
    u64 total = 0;
    for (int i = 0; i < n; i++) total += get32(from + 2 + i * 5);
    if (total != raw || raw > BIGGEST * 4u || !(*own = malloc((size_t)raw + 1))) return -1;
    size_t head = 1 + (size_t)n * 5;
    if (!zstd_one(d, from + head, len - head, raw, *own)) { free(*own); *own = NULL; return -1; }
    u8 *p = *own;
    for (int i = 0; i < n; i++) {
        r[i] = (AgRecord){from[1 + i * 5], p, get32(from + 2 + i * 5)};
        if (r[i].slot > 15) { free(*own); *own = NULL; return -1; }
        p += r[i].len;
    }
    return n;
}

/* Serializes decoded pack records for the cache: zero-copy raw for normal packs (<= 4 MiB) to
 * avoid double-Zstd CPU on workers and the store thread; Zstd -3 fallback for giant packs. */
static int pack_decoded(ZSTD_CCtx *c, const AgRecord *r, int n, AgBytes *out) {
    size_t raw_total = 0;
    for (int i = 0; i < n; i++) raw_total += r[i].len;
    if (raw_total <= (4u << 20)) {
        size_t at = 2 + (size_t)n * 5;
        u8 *b = malloc(at + raw_total);
        if (!b) return -1;
        b[0] = 0;
        b[1] = (u8)n;
        for (int i = 0; i < n; i++) {
            u8 *e = b + 2 + (size_t)i * 5;
            e[0] = r[i].slot;
            set32(e + 1, r[i].len);
            if (r[i].len) memcpy(b + at, r[i].data, r[i].len);
            at += r[i].len;
        }
        *out = (AgBytes){b, at};
        return 0;
    }
    ZSTD_CCtx_reset(c, ZSTD_reset_session_only);
    ZSTD_CCtx_setParameter(c, ZSTD_c_compressionLevel, -3);
    ZSTD_CCtx_setParameter(c, ZSTD_c_checksumFlag, 0);
    ZSTD_CCtx_setParameter(c, ZSTD_c_contentSizeFlag, 0);
    size_t at = 2 + (size_t)n * 9, cap = at;
    for (int i = 0; i < n; i++) cap += ZSTD_compressBound(r[i].len);
    u8 *b = malloc(cap);
    if (!b) return -1;
    b[0] = 1;
    b[1] = (u8)n;
    for (int i = 0; i < n; i++) {
        size_t l = ZSTD_compress2(c, b + at, cap - at, r[i].data, r[i].len);
        if (ZSTD_isError(l)) { free(b); return -1; }
        u8 *e = b + 2 + (size_t)i * 9;
        e[0] = r[i].slot;
        set32(e + 1, r[i].len);
        set32(e + 5, (u32)l);
        at += l;
    }
    *out = (AgBytes){b, at};
    return 0;
}

/* A job is self-contained, so it can run on any thread, or in another sandbox. */
int ag_job_work(const u8 *job, size_t len, AgBytes *out) {
    out->data = NULL;
    out->len = 0;
    if (len < 2) return -1;
    Worker *w = worker_acquire();
    if (!w) return -1;
    AgCodec *c = w->codec;
    ZSTD_DCtx *d = w->dctx;
    int good = -1;
    u8 *own[16] = {0};
    int nown = 0;
    if (job[0] == JOB_DECODE && len >= 6) {
        AgRecord r[16];
        int n = expand(c, d, job[1], job + 6, len - 6, get32(job + 2), r, &own[0]);
        nown = 1;
        if (n < 0) goto done;
        good = pack_decoded(w->cctx, r, n, out);
    } else if (job[0] == JOB_PACK && job[1] >= 1 && job[1] <= 16) {
        AgRecord all[16] = {0};
        u32 have = 0;
        const u8 *p = job + 2, *end = job + len;
        for (int i = 0; i < job[1]; i++) {
            if (end - p < 12) goto done;
            int codec = p[0], slot = p[1];
            u16 mask = get16(p + 2);
            u32 raw = get32(p + 4), n = get32(p + 8);
            p += 12;
            if ((size_t)(end - p) < n) goto done;
            AgRecord r[16];
            int got = 1;
            u8 *mine = NULL;
            if (codec == ZSTD) {
                if (raw > AG_RECORD_MAX || slot > 15 || !(mine = malloc((size_t)raw + 1))) goto done;
                own[nown++] = mine;
                if (!zstd_one(d, p, n, raw, mine)) goto done;
                r[0] = (AgRecord){(u8)slot, mine, raw};
            } else {
                got = expand(c, d, codec, p, n, raw, r, &mine);
                if (got < 0) goto done;
                if (mine) own[nown++] = mine;
                else {
                    size_t total = 0;
                    for (int j = 0; j < got; j++) total += r[j].len;
                    if (!(mine = malloc(total + 1))) goto done;
                    own[nown++] = mine;
                    u8 *dst = mine;
                    for (int j = 0; j < got; j++) { memcpy(dst, r[j].data, r[j].len); r[j].data = dst; dst += r[j].len; }
                }
            }
            for (int j = 0; j < got; j++) if (mask >> r[j].slot & 1) {
                if (have >> r[j].slot & 1) goto done;
                have |= 1u << r[j].slot;
                all[r[j].slot] = r[j];
                mask &= (u16)~(1u << r[j].slot);
            }
            if (mask) goto done;
            p += n;
        }
        int n = 0;
        size_t total = 0;
        for (int i = 0; i < 16; i++) if (have >> i & 1) { all[n] = all[i]; total += all[n++].len; }
        if (!n) goto done;
        size_t head = 5, bound = ZSTD_compressBound(total) + 1 + 16 * 5;
        if (!(out->data = malloc(head + bound))) goto done;
        size_t size = ag_encode(c, all, n, out->data + head, bound);
        int codec = MODEL;
        if (size) {
            /* Defensive round-trip check reusing `c` (`all[]` lives in `own[]`, never aliasing `c`). */
            AgRecord back[16];
            int same = ag_decode(c, out->data + head, size, back) == n;
            for (int i = 0; same && i < n; i++)
                same = back[i].slot == all[i].slot && back[i].len == all[i].len && !memcmp(back[i].data, all[i].data, all[i].len);
            if (!same) size = 0;
        }
        if (!size) {
            codec = ZSTD_MANY;
            u8 *flat = malloc(total + 1), *q = out->data + head;
            if (!flat) goto done;
            size_t at = 0;
            *q++ = (u8)n;
            for (int i = 0; i < n; i++, q += 5) { q[0] = all[i].slot; set32(q + 1, all[i].len); memcpy(flat + at, all[i].data, all[i].len); at += all[i].len; }
            size = ZSTD_compressCCtx(w->cctx, q, (size_t)(out->data + head + bound - q), flat, total, 12);
            free(flat);
            if (ZSTD_isError(size)) goto done;
            size += 1 + (size_t)n * 5;
        }
        if (size > BIGGEST - (4u + 16u * 16u)) goto done;
        out->data[0] = (u8)codec;
        set32(out->data + 1, (u32)total);
        out->len = head + size;
        good = 0;
    }
done:
    for (int i = 0; i < nown; i++) free(own[i]);
    worker_release(w);
    if (good) { free(out->data); out->data = NULL; out->len = 0; }
    return good;
}

/* ---- the store ---- */
AgStore *ag_store_open(AgFiles files, AgSettings settings) {
    AgStore *s = calloc(1, sizeof *s);
    if (!s) return NULL;
    s->f = files;
    s->set = settings;
    s->codec = ag_codec_new();
    s->cctx = ZSTD_createCCtx();
    s->dctx = ZSTD_createDCtx();
    if (!s->codec || !s->cctx || !s->dctx) { ag_store_free(s); return NULL; }
    ZSTD_CCtx_setParameter(s->cctx, ZSTD_c_compressionLevel, s->set.level);
    ZSTD_CCtx_setParameter(s->cctx, ZSTD_c_checksumFlag, 0);
    ZSTD_CCtx_setParameter(s->cctx, ZSTD_c_contentSizeFlag, 0);
    return s;
}

void ag_store_free(AgStore *s) {
    if (!s) return;
    while (s->regions) drop_region(s, &s->regions);
    while (s->cache_head) forget_node(s, s->cache_head);
    ag_codec_free(s->codec);
    ZSTD_freeCCtx(s->cctx);
    ZSTD_freeDCtx(s->dctx);
    free(s->list); free(s->list_index); free(s->list_wbuf); free(s->buf); free(s->raw);
    free(s);
}

const char *ag_store_error(AgStore *s) { return s->error; }

const AgStats *ag_store_stats(AgStore *s) {
    s->stats.regions_open = (u64)s->open;
    s->stats.waiting_areas = 0;
    for (Region *r = s->regions; r; r = r->next) s->stats.waiting_areas += r->waiting;
    return &s->stats;
}

static void want(AgStore *s, Wanted w) {
    Listed *l = list_find(s, w.x, w.z);
    if (!l || !(l->kinds >> w.kind & 1) || s->nahead == MAX_AHEAD) return;
    for (int j = s->nahead - 1; j >= 0 && j >= s->nahead - 192; j--) if (!memcmp(&s->ahead[(s->ahead_from + j) % MAX_AHEAD], &w, sizeof w)) return;
    s->ahead[(s->ahead_from + s->nahead++) % MAX_AHEAD] = w;
}

/* Chunks that will be read soon, in that order. */
void ag_store_ahead(AgStore *s, int kind, const int32_t *xz, int n) {
    if (list_read(s)) return;
    for (int i = 0; i < n; i++) {
        int x = xz[i * 2], z = xz[i * 2 + 1];
        Wanted w = {x >> 5, z >> 5, kind, (z & 31) / 4 * 8 + (x & 31) / 4};
        want(s, w);
        if (kind == 0) for (w.kind = 1; w.kind < AG_KINDS; w.kind++) want(s, w);
    }
}

/* The compressed part of a record that `fetch` read. */
static const u8 *part(const u8 *b, size_t *len, u32 *raw) {
    u32 n = get32(b + 8);
    size_t l = lead(b, b + HEADER, n);
    *len = n - l;
    *raw = get32(b + 12);
    return b + HEADER + l;
}

int ag_store_load(AgStore *s, int kind, int x, int z, u8 revision[16], AgBytes *out, u64 *job) {
    Region *r;
    out->data = NULL;
    out->len = 0;
    int code = region(s, x >> 5, z >> 5, &r);
    if (code) return code;
    s->stats.reads++;
    int i = (x & 31) + (z & 31) * SIDE;
    Slot *o = &r->slot[kind][i];
    if (o->state == NOTHING) return r->damaged ? fail(s, AG_CORRUPT, "r.%d.%d.arag is damaged and may have had this chunk", r->x, r->z) : AG_ABSENT;
    if (o->state == BAD) return fail(s, AG_CORRUPT, "its record in r.%d.%d.arag is damaged", r->x, r->z);
    memcpy(revision, o->revision, 16);
    if (o->state == DELETED) return AG_OK;
    int area = area_of(i), in = (x & 3) + (z & 3) * 4;
    Unpacked *u = o->state == PACKED ? cached(s, r->x, r->z, kind, area, o->at) : NULL;
    if (u) {
        s->stats.cache_hits++;
        if (u->early) {
            if (u->early == 1) s->stats.read_ahead_hits++;
            u->early = 0;
        }
    } else {
        for (int j = 0; job && o->state == PACKED && j < s->njobs; j++) {
            Job *t = &s->jobs[j];
            if (t->type == JOB_DECODE && t->x == r->x && t->z == r->z && t->kind == kind && t->area == area && t->at == o->at) { *job = t->id; return AG_LATER; }
        }
        u8 *b;
        code = fetch(s, r, o, &b);
        if (code) return code;
        size_t len;
        u32 raw;
        const u8 *from = part(b, &len, &raw);
        if (o->state == FRESH) {
            if (raw > AG_RECORD_MAX || !room(&s->raw, &s->raw_cap, (size_t)raw + 1)) return fail(s, AG_FAILED, "out of memory");
            if (b[6] != ZSTD || !zstd_one(s->dctx, from, len, raw, s->raw)) { s->stats.corrupt++; return fail(s, AG_CORRUPT, "its record in r.%d.%d.arag doesn't decompress", r->x, r->z); }
            *out = (AgBytes){s->raw, raw};
            return AG_OK;
        }
        AgRecord rec[16];
        u8 *own;
        u16 alive = (u16)(get16(b + HEADER) & ~get16(b + HEADER + 2));
        int n = expand(s->codec, s->dctx, b[6], from, len, raw, rec, &own);
        s->stats.decodes++;
        if (n < 0 || !records_valid(rec, n, alive)) {
            free(own);
            s->stats.corrupt++;
            if (b[6] == MODEL && len >= 1 && from[0] == 0)
                return fail(s, AG_CORRUPT, "the pack at byte %llu of r.%d.%d.arag uses older Aragonite format 1", (unsigned long long)o->at, r->x, r->z);
            return fail(s, AG_CORRUPT, "the pack at byte %llu of r.%d.%d.arag doesn't decode", (unsigned long long)o->at, r->x, r->z);
        }
        u = keep_records(s, r->x, r->z, kind, area, o->at, rec, n, alive);
        if (!u) {
            /* Pack exceeded cache_bytes (or cache allocation failed): serve the requested slot directly. */
            const AgRecord *want_rec = NULL;
            for (int k = 0; k < n; k++) if (rec[k].slot == in) { want_rec = &rec[k]; break; }
            if (!want_rec) {
                free(own);
                s->stats.corrupt++;
                return fail(s, AG_CORRUPT, "the pack at byte %llu of r.%d.%d.arag is missing chunk slot %d", (unsigned long long)o->at, r->x, r->z, in);
            }
            if (!room(&s->raw, &s->raw_cap, (size_t)want_rec->len + 1)) { free(own); return fail(s, AG_FAILED, "out of memory"); }
            if (want_rec->len) memcpy(s->raw, want_rec->data, want_rec->len);
            u32 wlen = want_rec->len;
            free(own);
            *out = (AgBytes){s->raw, wlen};
            return AG_OK;
        }
        free(own);
    }
    u->left &= (u16)~(1u << in);
    u->used = ++s->clock;
    if (!u->compressed) {
        *out = (AgBytes){u->data + u->from[in], u->raw[in]};
        return AG_OK;
    }
    if (!room(&s->raw, &s->raw_cap, (size_t)u->raw[in] + 1)) return fail(s, AG_FAILED, "out of memory");
    if (!zstd_one(s->dctx, u->data + u->from[in], u->len[in], u->raw[in], s->raw)) return fail(s, AG_FAILED, "a decoded pack of r.%d.%d.arag went bad in memory", r->x, r->z);
    *out = (AgBytes){s->raw, u->raw[in]};
    return AG_OK;
}

int ag_store_save(AgStore *s, int kind, int x, int z, const u8 *base, const u8 next[16], const u8 *data, size_t len) {
    Region *r;
    int code = region(s, x >> 5, z >> 5, &r);
    if (code) return code;
    int i = (x & 31) + (z & 31) * SIDE, area = area_of(i);
    Slot *o = &r->slot[kind][i];
    if (o->state != NOTHING && o->state != BAD && !memcmp(o->revision, next, 16)) {
        if ((o->state == DELETED) == (data == NULL)) {
            r->dirty |= r->unsure;
            return AG_OK;
        }
        s->stats.conflicts++;
        return AG_CONFLICT;
    }
    if (o->state == BAD || (o->state == NOTHING && r->damaged)) return fail(s, AG_CORRUPT, "what this save builds on in r.%d.%d.arag is damaged", r->x, r->z);
    if ((o->state != NOTHING) != (base != NULL) || (base && memcmp(o->revision, base, 16))) { s->stats.conflicts++; return AG_CONFLICT; }
    if (data && (len < 4 || len > AG_RECORD_MAX || data[0] != 10)) return fail(s, AG_FAILED, "the record isn't NBT");
    size_t bound = data ? ZSTD_compressBound(len) : 0;
    u8 *b = room(&s->buf, &s->buf_cap, HEADER + 19 + bound);
    if (!b) return fail(s, AG_FAILED, "out of memory");
    u8 *body = b + HEADER;
    set16(body, (u16)i);
    body[2] = data == NULL;
    memcpy(body + 3, next, 16);
    size_t size = 0;
    if (data) {
        size = ZSTD_compress2(s->cctx, body + 19, bound, data, len);
        if (ZSTD_isError(size)) return fail(s, AG_FAILED, "zstd: %s", ZSTD_getErrorName(size));
    }
    code = list_say(s, r, (u8)(r->listed | 1 << kind | (data ? WAITING : 0)));
    if (code) return code;
    u64 at;
    code = append(s, r, SINGLE, kind, ZSTD, area, b, (u32)(19 + size), (u32)len, &at);
    if (code) return code;
    s->stats.saves++;
    o->at = at;
    o->len = (u32)(HEADER + 19 + size);
    o->state = data ? FRESH : DELETED;
    memcpy(o->revision, next, 16);
    u64 now = s->f.now(s->f.of);
    if (data) {
        if (!r->quiet[kind][area]) r->waiting++;
        r->quiet[kind][area] = now ? now : 1;
        if (r->waiting == 1 || r->check > now + s->set.settle_ms) r->check = now + s->set.settle_ms;
    }
    return AG_OK;
}

int ag_store_flush(AgStore *s) {
    char name[48];
    for (Region *r = s->regions; r; r = r->next) if (r->dirty || r->wlen) {
        if (drain_region(s, r)) return AG_FAILED;
        name_of(name, r->x, r->z);
        if (s->f.sync(s->f.of, name)) return fail(s, AG_FAILED, "can't sync %s", name);
        r->dirty = 0;
        r->unsure = 0;
        r->unmarked = 1;
        if (!r->wlen && r->wcap > (64u << 10)) { free(r->wbuf); r->wbuf = NULL; r->wcap = 0; }
    }
    if (s->list_dirty || s->list_wlen) {
        if (drain_list(s)) return AG_FAILED;
        if (s->f.sync(s->f.of, LIST)) return fail(s, AG_FAILED, "can't sync %s", LIST);
        s->list_dirty = 0;
        list_shorten(s);
    }
    return AG_OK;
}

int ag_store_presence(AgStore *s, int kind, int rx, int rz, u8 bits[128]) {
    Region *r;
    memset(bits, 0, 128);
    int code = region(s, rx, rz, &r);
    if (code) return code;
    for (int i = 0; i < SLOTS; i++) if (r->slot[kind][i].state != NOTHING || r->damaged) bits[i >> 3] |= (u8)(1 << (i & 7));
    return AG_OK;
}

int ag_store_regions(AgStore *s, int kind, int32_t *out, int most) {
    int code = list_read(s), n = 0;
    if (code) return -1;
    for (u32 i = 0; i < s->nlist; i++) if (s->list[i].kinds >> kind & 1) {
        if (n < most) { out[n * 2] = s->list[i].x; out[n * 2 + 1] = s->list[i].z; }
        n++;
    }
    return n;
}

/* ---- packing ---- */
static int pending(AgStore *s, int type, int x, int z, int kind, int area) {
    for (int i = 0; i < s->njobs; i++) { Job *j = &s->jobs[i]; if (j->type == type && j->x == x && j->z == z && j->kind == kind && j->area == area) return 1; }
    return 0;
}

static int plan_ahead(AgStore *s, AgBytes *job) {
    if (!s->set.cache_bytes) { s->nahead = 0; return 0; }
    u64 now = s->f.now(s->f.of);
    size_t unread = 0;
    for (Unpacked *u = s->cache_head; u; u = u->next) {
        if (u->early == 1) {
            /* Abandoned prefetches expire after 30 s so disconnected players never stall read-ahead. */
            if (now >= u->cached_at && now - u->cached_at >= 30000) u->early = 2;
            else unread += u->size;
        }
    }
    for (int i = 0; i < s->njobs; i++) if (s->jobs[i].type == JOB_DECODE) unread += s->jobs[i].raw;
    while (s->nahead && (unread < s->set.cache_bytes / 2 || unread == 0)) {
        Wanted w = s->ahead[s->ahead_from];
        s->ahead_from = (s->ahead_from + 1) % MAX_AHEAD;
        s->nahead--;
        if (pending(s, JOB_DECODE, w.x, w.z, w.kind, w.area)) continue;
        Listed *l = list_find(s, w.x, w.z);
        Region *r;
        if (!l || !(l->kinds >> w.kind & 1) || region(s, w.x, w.z, &r)) continue;
        const Slot *o = NULL;
        for (int i = 0; i < 16; i++) { const Slot *t = &r->slot[w.kind][slot_in(w.area, i)]; if (t->state == PACKED && (!o || t->at > o->at)) o = t; }
        u8 *b;
        if (!o || cached(s, w.x, w.z, w.kind, w.area, o->at) || fetch(s, r, o, &b)) continue;
        size_t len;
        u32 raw;
        const u8 *from = part(b, &len, &raw);
        u8 *d = malloc(len + 6);
        if (!d) return 0;
        d[0] = JOB_DECODE;
        d[1] = b[6];
        set32(d + 2, raw);
        memcpy(d + 6, from, len);
        *job = (AgBytes){d, len + 6};
        Job *j = &s->jobs[s->njobs++];
        *j = (Job){.id = ++s->next_job, .type = JOB_DECODE, .x = w.x, .z = w.z, .kind = w.kind, .area = w.area, .at = o->at, .raw = raw, .mask = (u16)(get16(b + HEADER) & ~get16(b + HEADER + 2))};
        r->jobs++;
        return 1;
    }
    return 0;
}

static int gather(AgStore *s, Region *r, int kind, int area, AgBytes *job, Job *j) {
    AgBytes b = {0};
    size_t cap = 0;
    int ok = 1;
    u8 head[2] = {JOB_PACK, 0};
    put(&b, &cap, head, 2, &ok);
    *j = (Job){.type = JOB_PACK, .x = r->x, .z = r->z, .kind = kind, .area = area};
    u16 done = 0;
    for (int i = 0; i < 16 && ok; i++) {
        const Slot *o = &r->slot[kind][slot_in(area, i)];
        if (o->state == NOTHING || o->state == BAD) continue;
        memcpy(j->revision[i], o->revision, 16);
        j->mask |= (u16)(1 << i);
        if (o->state == DELETED) { j->dead |= (u16)(1 << i); continue; }
        if (done >> i & 1) continue;
        u16 from_here = 0;
        for (int k = i; k < 16; k++) { const Slot *t = &r->slot[kind][slot_in(area, k)]; if (t->at == o->at && t->state == o->state) from_here |= (u16)(1 << k); }
        done |= from_here;
        u8 *rec;
        if (fetch(s, r, o, &rec)) { ok = 0; break; }
        size_t len;
        u32 raw;
        const u8 *from = part(rec, &len, &raw);
        u8 e[12] = {rec[6], (u8)i};
        set16(e + 2, from_here);
        set32(e + 4, raw);
        set32(e + 8, (u32)len);
        put(&b, &cap, e, 12, &ok);
        put(&b, &cap, from, len, &ok);
        if (ok) b.data[1]++;
    }
    if (!ok || !b.data[1]) { free(b.data); return 0; }
    *job = b;
    return 1;
}

static void settled(AgStore *s, Region *r, int kind, int area) {
    if (r->quiet[kind][area]) { r->quiet[kind][area] = 0; r->waiting--; }
    if (!r->waiting) list_say(s, r, (u8)(r->listed & ~WAITING));
}

static int put_pack(AgStore *s, Region *r, const Job *j, const u8 *made, size_t len) {
    if (len < 6) return fail(s, AG_FAILED, "a pack came back empty");
    for (int i = 0; i < 16; i++) if (j->mask >> i & 1) {
        const Slot *o = &r->slot[j->kind][slot_in(j->area, i)];
        if (o->state == NOTHING || memcmp(o->revision, j->revision[i], 16)) return AG_CONFLICT;
    }
    size_t revs = 4 + 16 * (size_t)__builtin_popcount(j->mask), body = revs + len - 5;
    if (body > BIGGEST) return fail(s, AG_FAILED, "a packed area exceeds the record size limit");
    u8 *b = room(&s->buf, &s->buf_cap, HEADER + body);
    if (!b) return fail(s, AG_FAILED, "out of memory");
    u8 *p = b + HEADER;
    set16(p, j->mask);
    set16(p + 2, j->dead);
    p += 4;
    for (int i = 0; i < 16; i++) if (j->mask >> i & 1) { memcpy(p, j->revision[i], 16); p += 16; }
    memcpy(p, made + 5, len - 5);
    u64 at;
    int code = append(s, r, PACK, j->kind, made[0], j->area, b, (u32)body, get32(made + 1), &at);
    if (code) return code;
    take(r, b, b + HEADER, at);
    forget_area(s, r->x, r->z, j->kind, j->area);
    s->stats.packs++;
    s->stats.raw_bytes_packed += get32(made + 1);
    s->stats.packed_bytes += HEADER + body;
    int fresh = 0;
    for (int i = 0; i < 16; i++) fresh |= r->slot[j->kind][slot_in(j->area, i)].state == FRESH;
    if (!fresh) settled(s, r, j->kind, j->area);
    return AG_OK;
}

static u64 live_bytes(const Region *r) {
    u64 n = HEADER;
    for (int k = 0; k < AG_KINDS; k++) for (int a = 0; a < AREAS; a++) {
        u64 seen[16];
        int m = 0;
        for (int i = 0; i < 16; i++) {
            const Slot *o = &r->slot[k][slot_in(a, i)];
            if (o->state == NOTHING || o->state == BAD) continue;
            int there = 0;
            for (int j = 0; j < m; j++) there |= seen[j] == o->at;
            if (!there) { seen[m++] = o->at; n += o->len; }
        }
    }
    return n;
}

static int by_place(const void *a, const void *b) {
    u64 x = *(const u64 *)a, y = *(const u64 *)b;
    return x < y ? -1 : x > y;
}

/* Writes a region's file anew with only what counts, reading disk parts and wbuf parts seamlessly. */
static int rewrite(AgStore *s, Region *r) {
    if (r->damaged) return AG_OK;
    if (drain_list(s)) return AG_FAILED;
    char name[48], fresh[56];
    name_of(name, r->x, r->z);
    snprintf(fresh, sizeof fresh, "%s.new", name);
    u64 live = live_bytes(r);
    if (live > SIZE_MAX / 2) return AG_OK;
    typedef struct { u64 at; u32 len; } Part;
    Part *parts = malloc(sizeof *parts * AG_KINDS * SLOTS);
    u8 *b = malloc((size_t)live);
    int n = 0, code = AG_OK;
    if (!parts || !b) { code = fail(s, AG_FAILED, "out of memory"); goto out; }
    for (int k = 0; k < AG_KINDS; k++) for (int i = 0; i < SLOTS; i++) if (r->slot[k][i].state != NOTHING && r->slot[k][i].state != BAD) parts[n++] = (Part){r->slot[k][i].at, r->slot[k][i].len};
    if (!n) goto out;
    qsort(parts, (size_t)n, sizeof *parts, by_place);
    int m = 1;
    for (int i = 1; i < n; i++) if (parts[i].at != parts[m - 1].at) parts[m++] = parts[i];
    header(b, FIRST, 0, 0, 0, 0, 0, 0, b);
    size_t at = HEADER;
    u32 chain = get32(b + 28);
    for (int i = 0; i < m; i++) {
        int in_wbuf = r->wlen && parts[i].at >= r->wbase;
        int last = i;
        while (last + 1 < m && parts[last + 1].at == parts[last].at + parts[last].len
               && (r->wlen && parts[last + 1].at >= r->wbase) == in_wbuf
               && parts[last + 1].at + parts[last + 1].len - parts[i].at <= PIECE) last++;
        size_t run = (size_t)(parts[last].at + parts[last].len - parts[i].at);
        if (in_wbuf) {
            if (parts[i].at - r->wbase + run > r->wlen) { code = fail(s, AG_CORRUPT, "%s buffered write out of range", name); goto out; }
            memcpy(b + at, r->wbuf + (parts[i].at - r->wbase), run);
        } else {
            if (s->f.read(s->f.of, name, parts[i].at, b + at, run)) { code = fail(s, AG_FAILED, "can't read %s", name); goto out; }
        }
        for (; i <= last; i++) {
            u8 *h = b + at;
            if (!header_ok(h) || get32(h + 8) != parts[i].len - HEADER || hash64(h + HEADER, parts[i].len - HEADER, 0) != get64(h + 20)) { s->stats.corrupt++; code = fail(s, AG_CORRUPT, "%s has a damaged record at byte %llu", name, (unsigned long long)parts[i].at); goto out; }
            set32(h + 16, chain);
            set32(h + 28, chain = (u32)hash64(h, 28, 1));
            at += parts[i].len;
        }
        i--;
    }
    if (at <= PIECE) { if (s->f.replace(s->f.of, name, b, at)) { code = fail(s, AG_FAILED, "can't replace %s", name); goto out; } }
    else {
        s->f.remove(s->f.of, fresh);
        for (size_t i = 0; i < at; i += PIECE) if (s->f.write(s->f.of, fresh, i, b + i, at - i < PIECE ? at - i : PIECE)) { code = fail(s, AG_FAILED, "can't write %s", fresh); goto out; }
        if (s->f.sync(s->f.of, fresh) || s->f.rename(s->f.of, fresh, name)) { code = fail(s, AG_FAILED, "can't replace %s", name); goto out; }
    }
    memset(r->slot, 0, sizeof r->slot);
    for (size_t i = 0; i < at; i += HEADER + (size_t)get32(b + i + 8)) take(r, b + i, b + i + HEADER, i);
    r->end = at;
    r->wbase = at;
    r->wlen = 0;
    r->chain = chain;
    r->dirty = 0;
    r->unsure = 0;
    r->unmarked = 1;
    forget_area(s, r->x, r->z, -1, 0);
    s->stats.rewrites++;
out:
    free(parts);
    free(b);
    return code;
}

static int wasteful(const Region *r) {
    if (r->damaged || r->end < 32768) return 0;
    u64 live = live_bytes(r);
    return r->end - live > live / 4;
}

static int decode_active(const AgStore *s) {
    for (int i = 0; i < s->njobs; i++) if (s->jobs[i].type == JOB_DECODE) return 1;
    return 0;
}

static int plan_pack(AgStore *s, AgBytes *job, int force) {
    u64 now = s->f.now(s->f.of);
    /* Pause background packing briefly while decode jobs are in flight unless forced past the 15 s cap. */
    if (!force && decode_active(s)) {
        if (!s->pack_paused_since) s->pack_paused_since = now ? now : 1;
        if (now >= s->pack_paused_since && now - s->pack_paused_since < 15000) return 0;
    }
    for (Region *r = s->regions; r; r = r->next) {
        if (!r->check || now < r->check) continue;
        u64 soonest = ~(u64)0;
        int resting = 0;
        for (int k = 0; k < AG_KINDS; k++) for (int a = 0; a < AREAS; a++) {
            u64 since = r->quiet[k][a];
            if (!since) continue;
            if (pending(s, JOB_PACK, r->x, r->z, k, a)) { resting = 1; continue; }
            int packed = 0;
            for (int i = 0; i < 16; i++) packed |= r->slot[k][slot_in(a, i)].state == PACKED;
            u64 due = since + (packed ? s->set.resettle_ms : s->set.settle_ms);
            if (due > now) { if (due < soonest) soonest = due; continue; }
            Job *j = &s->jobs[s->njobs];
            if (!gather(s, r, k, a, job, j)) {
                int any_fresh = 0;
                for (int i = 0; i < 16; i++) any_fresh |= r->slot[k][slot_in(a, i)].state == FRESH;
                if (!any_fresh) { settled(s, r, k, a); continue; }
                r->quiet[k][a] = now ? now : 1;
                u64 retry = now + s->set.settle_ms;
                if (retry < soonest) soonest = retry;
                continue;
            }
            j->id = ++s->next_job;
            s->njobs++;
            r->jobs++;
            return 1;
        }
        r->check = soonest == ~(u64)0 ? 0 : soonest;
        if (resting) { r->check = now + 1000; continue; }
        if (wasteful(r)) {
            if (r->jobs) {
                if (!r->check || r->check > now + 1000) r->check = now + 1000;
                continue;
            }
            if (rewrite(s, r)) { s->f.log(s->f.of, 1, s->error); r->check = now + 60000; }
            return 0;
        }
        if (r->unmarked && !r->waiting) mark(s, r);
    }
    if (now >= s->next_sweep && !list_read(s)) {
        for (u32 n = 0; n < s->nlist && n < 4096; n++) {
            Listed *l = &s->list[s->sweep++ % s->nlist];
            if (!(l->kinds & WAITING)) continue;
            int open = 0;
            for (Region *r = s->regions; r && !open; r = r->next) open = r->x == l->x && r->z == l->z;
            if (open) continue;
            Region *r;
            int x = l->x, z = l->z;
            if (!region(s, x, z, &r)) {
                r->check = 1;
                if (!r->waiting) list_say(s, r, (u8)(r->listed & ~WAITING));
            }
            s->next_sweep = now + 100;
            return 0;
        }
        s->next_sweep = now + 2000;
    }
    return 0;
}

uint64_t ag_store_plan(AgStore *s, int may_pack, AgBytes *job) {
    *job = (AgBytes){0};
    if (s->njobs == MAX_JOBS) return 0;
    u64 now = s->f.now(s->f.of);
    /* Give due upkeep a turn once read-ahead has deferred packing for 15 s continuously. */
    if (may_pack && s->pack_paused_since && now >= s->pack_paused_since && now - s->pack_paused_since >= 15000) {
        s->pack_paused_since = 0;
        if (plan_pack(s, job, 1)) return s->jobs[s->njobs - 1].id;
    }
    if (plan_ahead(s, job)) {
        if (may_pack && !s->pack_paused_since) s->pack_paused_since = now ? now : 1;
        return s->jobs[s->njobs - 1].id;
    }
    if (may_pack) {
        if (!decode_active(s)) s->pack_paused_since = 0;
        if (plan_pack(s, job, 0)) {
            s->pack_paused_since = 0;
            return s->jobs[s->njobs - 1].id;
        }
    }
    return 0;
}

int ag_store_finish(AgStore *s, u64 id, const u8 *made, size_t len) {
    int at = 0;
    while (at < s->njobs && s->jobs[at].id != id) at++;
    if (at == s->njobs) return AG_OK;
    Job j = s->jobs[at];
    s->jobs[at] = s->jobs[--s->njobs];
    Region *r;
    int code = region(s, j.x, j.z, &r);
    if (code) return code;
    if (r->jobs) r->jobs--;
    u64 now = s->f.now(s->f.of);
    if (j.type == JOB_DECODE) {
        if (made && !cached(s, j.x, j.z, j.kind, j.area, j.at)) {
            int still = 0;
            for (int i = 0; i < 16; i++) still |= r->slot[j.kind][slot_in(j.area, i)].at == j.at && r->slot[j.kind][slot_in(j.area, i)].state == PACKED;
            Unpacked *u = still ? keep(s, j.x, j.z, j.kind, j.area, j.at, made, len, j.mask) : NULL;
            if (u) u->early = 1;
        }
        if (!r->jobs && !r->check && wasteful(r)) r->check = now + 1000;
        return AG_OK;
    }
    if (!made) {
        u64 retry = now + s->set.resettle_ms;
        if (r->quiet[j.kind][j.area]) r->quiet[j.kind][j.area] = retry;
        if (!r->check || r->check > retry) r->check = retry;
        return AG_OK;
    }
    code = put_pack(s, r, &j, made, len);
    if (!r->check || r->check > now + 1000) r->check = now + 1000;
    return code == AG_CONFLICT ? AG_OK : code;
}

int ag_store_settle_region(AgStore *s, int rx, int rz) {
    Region *r;
    int code = region(s, rx, rz, &r);
    if (code) return code;
    for (int k = 0; k < AG_KINDS; k++) for (int a = 0; a < AREAS; a++) {
        if (!r->quiet[k][a]) continue;
        Job j;
        AgBytes job, made;
        if (!gather(s, r, k, a, &job, &j)) return AG_FAILED;
        int bad = ag_job_work(job.data, job.len, &made);
        free(job.data);
        if (bad) return fail(s, AG_FAILED, "r.%d.%d.arag: an area couldn't be packed", rx, rz);
        code = put_pack(s, r, &j, made.data, made.len);
        free(made.data);
        if (code) return code;
    }
    if (r->end - live_bytes(r) > 4096) return rewrite(s, r);
    return drain_region(s, r);
}

int ag_store_check_region(AgStore *s, int rx, int rz, u64 *records) {
    Region *r;
    if (region(s, rx, rz, &r)) return -1;
    int bad = r->damaged ? 1 : 0;
    for (int k = 0; k < AG_KINDS; k++) for (int a = 0; a < AREAS; a++) for (int i = 0; i < 16; i++) {
        int slot = slot_in(a, i);
        if (r->slot[k][slot].state == NOTHING) continue;
        u8 rev[16];
        AgBytes out;
        ++*records;
        if (ag_store_load(s, k, rx * 32 + slot % 32, rz * 32 + slot / 32, rev, &out, NULL)) bad++;
    }
    return bad;
}
