#include "store.h"
#include "codec.h"
#include "../vendor/zstd.h"
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

typedef uint8_t u8;
typedef uint16_t u16;
typedef uint32_t u32;
typedef uint64_t u64;
typedef int64_t i64;

const AgSettings AG_DEFAULTS = {15000, 600000, (size_t)64 << 20, 1};

enum {
    SIDE = 32, SLOTS = SIDE * SIDE, AREAS = 64,
    HEADER = 32,
    MAGIC = 0x31524741, /* AGR1 */
    SINGLE = 1, PACK = 2, MARK = 3, FIRST = 4,
    ZSTD = 1, MODEL = 2, ZSTD_MANY = 3,
    NOTHING = 0, FRESH = 1, PACKED = 2, DELETED = 3, BAD = 4,
    MAX_REGIONS = 128, MAX_JOBS = 32, MAX_AHEAD = 4096,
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
    struct Unpacked *next;
    int x, z, kind, area;
    u64 at, used;
    size_t size;
    u16 left;        /* slots nobody has read yet */
    u8 early;        /* decoded before anything asked for it */
    u32 from[16], len[16], raw[16];
    u8 *data;        /* each record compressed alone, which takes a seventh of the memory and 30 us to undo */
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
    Unpacked *cache;
    size_t cached;
    Job jobs[MAX_JOBS];
    int njobs;
    u64 next_job;
    Wanted ahead[MAX_AHEAD]; /* a ring: packs to decode before they're read, the soonest first */
    int ahead_from, nahead;
    Listed *list;
    u32 nlist, list_cap;
    u32 *list_index; u32 list_slots;
    u64 list_end;
    u8 list_dirty, list_ready;
    u32 sweep;
    u64 next_sweep;
    AgCodec *codec;
    ZSTD_CCtx *cctx;
    ZSTD_DCtx *dctx;
    u8 *buf; size_t buf_cap;
    u8 *raw; size_t raw_cap;
};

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
    s->list_dirty = s->list_end > 0; /* as `Region.unsure` */
    s->list_ready = 1;
    return AG_OK;
}

/* Says what a region has now, where that changed. */
static int list_say(AgStore *s, Region *r, u8 kinds) {
    if (r->listed == kinds) return AG_OK;
    int code = list_read(s);
    if (code) return code;
    Listed *l = list_find(s, r->x, r->z);
    if (!l && !(l = list_add(s, r->x, r->z))) return fail(s, AG_FAILED, "out of memory");
    if (l->kinds != kinds) {
        u8 e[16];
        u8 was = l->kinds;
        l->kinds = kinds;
        list_entry(e, l);
        if (s->f.write(s->f.of, LIST, s->list_end, e, 16)) { l->kinds = was; return fail(s, AG_FAILED, "can't write %s", LIST); }
        s->list_end += 16;
        s->list_dirty = 1;
    }
    r->listed = kinds;
    return AG_OK;
}

/* Written anew once most of it is out of date. */
static int list_shorten(AgStore *s) {
    if (s->list_end < 1 << 16 || s->list_end / 16 < (u64)s->nlist * 4) return AG_OK;
    size_t n = (size_t)s->nlist * 16;
    u8 *b = room(&s->buf, &s->buf_cap, n);
    if (!b) return AG_OK;
    for (u32 i = 0; i < s->nlist; i++) list_entry(b + i * 16, &s->list[i]);
    if (n > PIECE || s->f.replace(s->f.of, LIST, b, n)) return AG_OK;
    s->list_end = n;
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
    /* Its own buffer, as a large file's shouldn't stay. */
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
    r->chain = chain;
    if (at < n) {
        /* Either a crash cut off what no flush had covered, which the server's journal has, or the disk lost
         * something it had. A mark is only written once all before it is on the disk. */
        for (size_t i = at + 1; i + HEADER <= n; i++) {
            const u8 *h = b + i;
            if (h[0] != (MAGIC & 255) || !header_ok(h) || n - i - HEADER < get32(h + 8)) continue;
            u32 len = get32(h + 8);
            if (h[4] == MARK && get64(h + 20) == hash64(h + HEADER, len, 0)) r->damaged = 1;
        }
        if (r->damaged) {
            /* What's after it can still be read, and what's missing isn't taken for new. */
            for (size_t i = at + 1; i + HEADER <= n;) {
                const u8 *h = b + i;
                u32 len;
                if (h[0] == (MAGIC & 255) && header_ok(h) && n - i - HEADER >= (len = get32(h + 8))) {
                    if (hash64(h + HEADER, len, 0) == get64(h + 20)) take(r, h, h + HEADER, i);
                    else if (lead(h, h + HEADER, len)) {
                        /* Its revisions may be broken too, so none of them is offered. */
                        if (h[4] == SINGLE) r->slot[h[5]][get16(h + HEADER)].state = BAD;
                        else for (int j = 0; j < 16; j++) if (get16(h + HEADER) >> j & 1) r->slot[h[5]][slot_in(h[7], j)].state = BAD;
                    }
                    r->chain = get32(h + 28);
                    i += HEADER + (size_t)len;
                    r->end = i;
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
        /* The one used longest ago, of those with nothing to do. Failing that, one whose fresh records wait: the
         * list says so, and it's come back to. */
        Region **pick = NULL, **second = NULL;
        for (Region **p = &s->regions; *p; p = &(*p)->next) {
            if ((*p)->dirty || (*p)->jobs) continue;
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
    count_waiting(r, now > s->set.settle_ms ? now - s->set.settle_ms : 1);
    Listed *l = list_find(s, x, z);
    r->listed = l ? l->kinds : 0;
    r->used = ++s->clock;
    r->unsure = r->end > 0;
    r->check = r->end ? 1 : 0; /* it may have been left with work to do */
    r->next = s->regions;
    s->regions = r;
    s->open++;
    if (r->end) list_say(s, r, kinds_of(r));
    *out = r;
    return AG_OK;
}

/* Says that all before this is on the disk. */
static int mark(AgStore *s, Region *r) {
    char name[48];
    name_of(name, r->x, r->z);
    u8 m[HEADER];
    header(m, r->end ? MARK : FIRST, 0, 0, 0, 0, 0, r->chain, m);
    r->dirty = 1;
    if (s->f.write(s->f.of, name, r->end, m, HEADER)) return fail(s, AG_FAILED, "can't write %s", name);
    r->end += HEADER;
    r->chain = get32(m + 28);
    r->unmarked = 0;
    return AG_OK;
}

/* Adds a record, whose body follows HEADER bytes left free in `b`. */
static int append(AgStore *s, Region *r, int type, int kind, int codec, int area, u8 *b, u32 len, u32 raw, u64 *at) {
    char name[48];
    name_of(name, r->x, r->z);
    u64 end = r->end;
    u32 chain = r->chain;
    if (r->unmarked || end == 0) {
        if (mark(s, r)) return AG_FAILED;
        end = r->end;
        chain = r->chain;
    }
    header(b, type, kind, codec, area, len, raw, chain, b + HEADER);
    /* Dirty even where it fails, as some of it may have been written. */
    r->dirty = 1;
    if (s->f.write(s->f.of, name, end, b, HEADER + (size_t)len)) return fail(s, AG_FAILED, "can't write %s", name);
    r->unmarked = 0;
    *at = end;
    r->end = end + HEADER + len;
    r->chain = get32(b + 28);
    return AG_OK;
}

/* Reads a record into `buf` and checks it. */
static int fetch(AgStore *s, Region *r, const Slot *o, u8 **out) {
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

/* ---- decoded packs ---- */
static void forget(AgStore *s, Unpacked **from) {
    Unpacked *u = *from;
    *from = u->next;
    s->cached -= u->size;
    free(u->data);
    free(u);
}

static Unpacked *cached(AgStore *s, int x, int z, int kind, int area, u64 at) {
    for (Unpacked *u = s->cache; u; u = u->next) if (u->x == x && u->z == z && u->kind == kind && u->area == area && u->at == at) return u;
    return NULL;
}

static void forget_area(AgStore *s, int x, int z, int kind, int area) {
    for (Unpacked **p = &s->cache; *p;) {
        if ((*p)->x == x && (*p)->z == z && (kind < 0 || ((*p)->kind == kind && (*p)->area == area))) forget(s, p);
        else p = &(*p)->next;
    }
}

/* Room for `size` more: packs that every chunk was read from go first, then those used longest ago. */
static void make_room(AgStore *s, size_t size) {
    while (s->cache && s->cached + size > s->set.cache_bytes) {
        Unpacked **pick = NULL;
        for (Unpacked **p = &s->cache; *p; p = &(*p)->next)
            if (!pick || (!(*p)->left && (*pick)->left) || (!(*p)->left == !(*pick)->left && (*p)->used < (*pick)->used)) pick = p;
        forget(s, pick);
    }
}

/* What a pack's records are, in `shrink`'s form of them. */
static Unpacked *keep(AgStore *s, int x, int z, int kind, int area, u64 at, const u8 *made, size_t len, u16 alive) {
    if (len < 1 || made[0] > 16 || len < 1 + (size_t)made[0] * 9) return NULL;
    Unpacked *u = calloc(1, sizeof *u);
    if (!u) return NULL;
    int n = made[0];
    size_t lead_len = 1 + (size_t)n * 9, total = 0;
    u16 mask = 0;
    for (int i = 0; i < n; i++) {
        const u8 *e = made + 1 + i * 9;
        int slot = e[0];
        u32 raw = get32(e + 1), l = get32(e + 5);
        if (slot > 15 || mask >> slot & 1 || raw > AG_RECORD_MAX || l > len) { free(u); return NULL; }
        mask |= (u16)(1 << slot);
        u->from[slot] = (u32)total;
        u->len[slot] = l;
        u->raw[slot] = raw;
        total += l;
    }
    if (mask != alive || total != len - lead_len || !(u->data = malloc(total + 1))) { free(u); return NULL; }
    memcpy(u->data, made + lead_len, total);
    make_room(s, total);
    u->x = x; u->z = z; u->kind = kind; u->area = area; u->at = at;
    u->size = total;
    u->left = mask;
    u->used = ++s->clock;
    u->next = s->cache;
    s->cache = u;
    s->cached += total;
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

/* A pack's records for the cache: how many, each one's slot, length and compressed length, then each compressed alone. */
static int shrink(ZSTD_CCtx *c, const AgRecord *r, int n, AgBytes *out) {
    size_t at = 1 + (size_t)n * 9, cap = at;
    for (int i = 0; i < n; i++) cap += ZSTD_compressBound(r[i].len);
    u8 *b = malloc(cap);
    if (!b) return -1;
    b[0] = (u8)n;
    for (int i = 0; i < n; i++) {
        size_t l = ZSTD_compressCCtx(c, b + at, cap - at, r[i].data, r[i].len, 1);
        if (ZSTD_isError(l)) { free(b); return -1; }
        u8 *e = b + 1 + i * 9;
        e[0] = r[i].slot;
        set32(e + 1, r[i].len);
        set32(e + 5, (u32)l);
        at += l;
    }
    *out = (AgBytes){b, at};
    return 0;
}

/* A job is self-contained, so it can run on any thread, or in another sandbox.
 * Decode: 1, the codec, the raw size, the compressed bytes. It makes `shrink`'s form.
 * Pack: 2, how many sources, then for each its codec, slot, which slots to take, raw size, length and bytes. It
 * makes the codec, the raw size and the compressed bytes. */
int ag_job_work(const u8 *job, size_t len, AgBytes *out) {
    out->data = NULL;
    out->len = 0;
    if (len < 2) return -1;
    AgCodec *c = ag_codec_new(), *check = NULL;
    ZSTD_DCtx *d = ZSTD_createDCtx();
    int good = -1;
    u8 *own[16] = {0};
    int nown = 0;
    if (!c || !d) goto done;
    if (job[0] == JOB_DECODE && len >= 6) {
        AgRecord r[16];
        int n = expand(c, d, job[1], job + 6, len - 6, get32(job + 2), r, &own[0]);
        nown = 1;
        if (n < 0) goto done;
        ZSTD_CCtx *z = ZSTD_createCCtx();
        good = z ? shrink(z, r, n, out) : -1;
        ZSTD_freeCCtx(z);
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
                    /* The codec's own bytes, which its next use writes over. */
                    size_t total = 0;
                    for (int j = 0; j < got; j++) total += r[j].len;
                    if (!(mine = malloc(total + 1))) goto done;
                    own[nown++] = mine;
                    for (int j = 0; j < got; j++) { memcpy(mine, r[j].data, r[j].len); r[j].data = mine; mine += r[j].len; }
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
            /* Never trusted: what doesn't come back byte for byte is stored the plain way. */
            AgRecord back[16];
            check = ag_codec_new();
            int same = check && ag_decode(check, out->data + head, size, back) == n;
            for (int i = 0; same && i < n; i++) same = back[i].slot == all[i].slot && back[i].len == all[i].len && !memcmp(back[i].data, all[i].data, all[i].len);
            if (!same) size = 0;
        }
        if (!size) {
            codec = ZSTD_MANY;
            u8 *flat = malloc(total + 1), *q = out->data + head;
            if (!flat) goto done;
            size_t at = 0;
            *q++ = (u8)n;
            for (int i = 0; i < n; i++, q += 5) { q[0] = all[i].slot; set32(q + 1, all[i].len); memcpy(flat + at, all[i].data, all[i].len); at += all[i].len; }
            size = ZSTD_compress(q, (size_t)(out->data + head + bound - q), flat, total, 12);
            free(flat);
            if (ZSTD_isError(size)) goto done;
            size += 1 + (size_t)n * 5;
        }
        out->data[0] = (u8)codec;
        set32(out->data + 1, (u32)total);
        out->len = head + size;
        good = 0;
    }
done:
    for (int i = 0; i < nown; i++) free(own[i]);
    ag_codec_free(c);
    ag_codec_free(check);
    ZSTD_freeDCtx(d);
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
    return s;
}

void ag_store_free(AgStore *s) {
    if (!s) return;
    while (s->regions) drop_region(s, &s->regions);
    while (s->cache) forget(s, &s->cache);
    ag_codec_free(s->codec);
    ZSTD_freeCCtx(s->cctx);
    ZSTD_freeDCtx(s->dctx);
    free(s->list); free(s->list_index); free(s->buf); free(s->raw);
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
    /* Chunks asked for together are mostly of the packs named last. */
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
        /* A chunk's entities and points of interest are read right after it, and nobody says so. */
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
        if (u->early) { u->early = 0; s->stats.read_ahead_hits++; }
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
        AgBytes made;
        if (n >= 0 && !shrink(s->cctx, rec, n, &made)) {
            u = keep(s, r->x, r->z, kind, area, o->at, made.data, made.len, alive);
            free(made.data);
        }
        free(own);
        if (!u) { s->stats.corrupt++; return fail(s, AG_CORRUPT, "the pack at byte %llu of r.%d.%d.arag doesn't decode", (unsigned long long)o->at, r->x, r->z); }
    }
    u->left &= (u16)~(1u << in);
    u->used = ++s->clock;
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
        /* Given again after a crash. */
        if ((o->state == DELETED) == (data == NULL)) {
            /* The next flush has to cover it, wherever it came from. */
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
        size = ZSTD_compressCCtx(s->cctx, body + 19, bound, data, len, s->set.level);
        if (ZSTD_isError(size)) return fail(s, AG_FAILED, "zstd: %s", ZSTD_getErrorName(size));
    }
    /* First, as a region that's listed and has nothing does no harm. */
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
    for (Region *r = s->regions; r; r = r->next) if (r->dirty) {
        name_of(name, r->x, r->z);
        if (s->f.sync(s->f.of, name)) return fail(s, AG_FAILED, "can't sync %s", name);
        r->dirty = 0;
        r->unsure = 0;
        r->unmarked = 1;
    }
    if (s->list_dirty) {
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
    /* Not so many that they push each other out before they're read. */
    size_t unread = 0;
    for (Unpacked *u = s->cache; u; u = u->next) if (u->early) unread += u->size;
    for (int i = 0; i < s->njobs; i++) if (s->jobs[i].type == JOB_DECODE) unread += s->jobs[i].raw / 4;
    while (s->nahead && unread < s->set.cache_bytes / 2) {
        Wanted w = s->ahead[s->ahead_from];
        s->ahead_from = (s->ahead_from + 1) % MAX_AHEAD;
        s->nahead--;
        if (pending(s, JOB_DECODE, w.x, w.z, w.kind, w.area)) continue;
        Listed *l = list_find(s, w.x, w.z);
        Region *r;
        if (!l || !(l->kinds >> w.kind & 1) || region(s, w.x, w.z, &r)) continue;
        /* An area's newest pack, if it has one. */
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

/* The job that packs an area: each record it takes from, still compressed. */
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
        /* Saved to meanwhile: it's packed again once it's quiet. */
        if (o->state == NOTHING || memcmp(o->revision, j->revision[i], 16)) return AG_CONFLICT;
    }
    size_t revs = 4 + 16 * (size_t)__builtin_popcount(j->mask), body = revs + len - 5;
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

/* How much of a region's file still counts. */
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

/* Writes a region's file anew with only what counts, in the order it had. */
static int rewrite(AgStore *s, Region *r) {
    if (r->damaged) return AG_OK;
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
        /* Records that follow each other are read at once. */
        int last = i;
        while (last + 1 < m && parts[last + 1].at == parts[last].at + parts[last].len && parts[last + 1].at + parts[last + 1].len - parts[i].at <= PIECE) last++;
        size_t run = (size_t)(parts[last].at + parts[last].len - parts[i].at);
        if (s->f.read(s->f.of, name, parts[i].at, b + at, run)) { code = fail(s, AG_FAILED, "can't read %s", name); goto out; }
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
    /* The records moved: find them again in what was written. */
    memset(r->slot, 0, sizeof r->slot);
    for (size_t i = 0; i < at; i += HEADER + (size_t)get32(b + i + 8)) take(r, b + i, b + i + HEADER, i);
    r->end = at;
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

/* Whether enough of the file is out of date to be worth it. */
static int wasteful(const Region *r) {
    if (r->damaged || r->end < 32768) return 0;
    u64 live = live_bytes(r);
    return r->end - live > live / 4;
}

static int plan_pack(AgStore *s, AgBytes *job) {
    u64 now = s->f.now(s->f.of);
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
            if (!gather(s, r, k, a, job, j)) { r->quiet[k][a] = now; continue; }
            j->id = ++s->next_job;
            s->njobs++;
            r->jobs++;
            return 1;
        }
        r->check = soonest == ~(u64)0 ? 0 : soonest;
        if (resting) { r->check = now + 1000; continue; }
        if (!r->jobs && wasteful(r)) {
            /* Everything that's quiet is packed. One a call, as it takes a disk's time. */
            if (rewrite(s, r)) { s->f.log(s->f.of, 1, s->error); r->check = now + 60000; }
            return 0;
        }
        /* So damage to its last records is known for what it is. */
        if (r->unmarked && !r->waiting) mark(s, r);
    }
    /* What was fresh when the world was last closed. */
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
    if (plan_ahead(s, job)) return s->jobs[s->njobs - 1].id;
    if (may_pack && plan_pack(s, job)) return s->jobs[s->njobs - 1].id;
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
        return AG_OK;
    }
    if (!made) {
        /* It couldn't be done, so it isn't tried again for a while. */
        if (r->quiet[j.kind][j.area]) r->quiet[j.kind][j.area] = now + s->set.resettle_ms;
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
    return r->end - live_bytes(r) > 4096 ? rewrite(s, r) : AG_OK;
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
