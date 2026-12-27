#include "codec.h"
/* On x86-64 the Makefile builds this file twice, once with AG_NEWER for processors with AVX2, which take a third
 * less time, and AG_TWICE has the plain one choose. Both make and read the same bytes. */
#ifdef AG_NEWER
#define ag_encode ag_encode_newer
#define ag_decode ag_decode_newer
#endif
#include "dictionary.h"
#include <setjmp.h>
#include <stdlib.h>
#include <string.h>

typedef uint8_t u8;
typedef uint16_t u16;
typedef uint32_t u32;
typedef uint64_t u64;
typedef int64_t i64;
#define INLINE static inline __attribute__((always_inline))
#define NOINLINE static __attribute__((noinline))
#define LIKELY(x) __builtin_expect(!!(x), 1)
#define UNLIKELY(x) __builtin_expect(!!(x), 0)

enum {
    TABLE_BITS = 20,   /* adaptive counters, shared by every context */
    MAX_INPUTS = 8,
    MIXERS = 1024,
    STRINGS = 1 << 16, /* distinct strings, keys and palette entries in a pack */
    HASH_BITS = 17,
    MEMO_BITS = 16,
    MAX_DEPTH = 64,
    MAX_SECTIONS = 256,
    NONE = 0xFFFF,
};

/* Several numbers handled at once. The compiler turns these into whatever the processor has. */
typedef u32 V4 __attribute__((vector_size(16)));
typedef int I4 __attribute__((vector_size(16)));
typedef u32 V8 __attribute__((vector_size(32)));
typedef int I8 __attribute__((vector_size(32)));
typedef u32 V8U __attribute__((vector_size(32), aligned(4))); /* the same in either build, wherever it lies */

typedef struct { u32 hash, at, len; } Entry;
typedef struct {
    Entry e[STRINGS];
    u32 n;
    u32 slots[1 << HASH_BITS]; /* id + 1 */
} Dict;

typedef struct {
    int y;
    int nblocks, nbiomes;      /* the palettes' lengths */
    u32 pblocks, pbiomes;      /* where they start in `ids` */
    u8 *blocks, *biomes;       /* packed cells, where they're modelled */
    u8 *block_light, *sky_light;
    i64 lblocks, lbiomes;      /* how many longs they are */
    int bblocks, bbiomes;      /* bits a cell */
    u8 has_y;
} Section;

typedef struct { u8 *at; u8 kind; } Heights;

typedef struct {
    int nsections, nheights;
    Section s[MAX_SECTIONS];
    Heights h[8];
} Chunk;

struct AgCodec {
    /* range coder */
    u64 low, pending;
    u32 range, code;
    u8 cache;
    const u8 *in, *in_end;
    u8 *out, *out_at, *out_end;
    /* model */
    u32 *p;                    /* counters: the chance of a 1 in the high 22 bits, how often seen in the low 10 */
    int weights[MIXERS][MAX_INPUTS];
    V8U late; int late_sel;   /* what the last bit changes about them, not yet added */
    /* NBT memory */
    Dict strings, states;
    u8 *text; u32 text_len, text_cap;
    u64 memo[1 << MEMO_BITS];
    u16 *ids; u32 nids, ids_cap;
    /* records */
    u8 *data; size_t data_cap;
    u8 *rec, *rec_end;
    u32 len;
    int cx, cz;
    int clean;                 /* while encoding, whether the cells of the container being read can be modelled */
    Chunk *chunks;
    /* volumes: 64 x 64 columns in a one-cell border, layers from the bottom */
    u16 *vol[2]; size_t vol_cap;
    u8 *light; size_t light_cap;
    u8 guess[1 << 16];
    int newer;                 /* whether the processor has AVX2 */
    jmp_buf fail;
};

#ifdef AG_DEBUG
#include <stdio.h>
#define FAIL(c) (fprintf(stderr, "codec.c:%d\n", __LINE__), longjmp((c)->fail, 1))
#else
#define FAIL(c) longjmp((c)->fail, 1)
#endif

/* ---- numbers ---- */
INLINE u32 be16(const u8 *p) { return (u32)p[0] << 8 | p[1]; }
INLINE u32 be32(const u8 *p) { return (u32)p[0] << 24 | (u32)p[1] << 16 | (u32)p[2] << 8 | p[3]; }
INLINE u64 be64(const u8 *p) { return (u64)be32(p) << 32 | be32(p + 4); }
INLINE void put64(u8 *p, u64 v) { for (int i = 7; i >= 0; i--, v >>= 8) p[i] = (u8)v; }
INLINE u32 mix2(u32 a, u32 b) { u32 h = (a ^ (b * 0x9E3779B1u)) * 0x85EBCA77u; return h ^ h >> 15; }
INLINE u32 mix3(u32 a, u32 b, u32 d) { return mix2(mix2(a, b), d); }
INLINE u32 mix4(u32 a, u32 b, u32 d, u32 e) { return mix2(mix2(mix2(a, b), d), e); }
INLINE u32 slot_of(u32 h) { return h * 0x9E3779B1u >> (32 - TABLE_BITS); }

/* ---- binary range coder, 16-bit chances ---- */
NOINLINE void shift_low(AgCodec *c) {
    if ((u32)c->low < 0xFF000000u || c->low >> 32) {
        u8 carry = (u8)(c->low >> 32);
        if (c->pending) {
            if ((u64)(c->out_end - c->out_at) < c->pending) FAIL(c);
            *c->out_at++ = c->cache + carry;
            while (--c->pending) *c->out_at++ = 0xFF + carry;
        }
        c->cache = (u8)((u32)c->low >> 24);
    }
    c->pending++;
    c->low = (u32)((u32)c->low << 8);
}

#ifdef AG_DEBUG
static u32 trace[1 << 24], traced;
#endif
INLINE int code_bit(AgCodec *c, int dec, u32 chance, int bit) {
#ifdef AG_DEBUG
    if (!dec) trace[traced++ & 0xFFFFFF] = chance << 1 | (u32)(bit & 1);
    else if (trace[traced++ & 0xFFFFFF] >> 1 != chance) { fprintf(stderr, "diverged at bit %u\n", traced); __builtin_trap(); }
#endif
    u32 bound = (c->range >> 16) * chance;
    if (dec) {
        /* A real branch: guessed right, the next bit doesn't wait for this one. */
        if (c->code < bound) { __asm__ volatile(""); bit = 1; c->range = bound; }
        else { __asm__ volatile(""); bit = 0; c->code -= bound; c->range -= bound; }
        while (UNLIKELY(c->range < 1u << 24)) {
            c->range <<= 8;
            c->code = c->code << 8 | (c->in < c->in_end ? *c->in : 0);
            if (++c->in > c->in_end + 8) FAIL(c);
        }
    } else {
        if (bit) c->range = bound;
        else { c->low += bound; c->range -= bound; }
        while (UNLIKELY(c->range < 1u << 24)) { c->range <<= 8; shift_low(c); }
    }
    return bit;
}

/* How far a counter moves, by how often it was seen. */
static const u8 RATE[32] = {1, 2, 2, 3, 3, 3, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 4, 5};
INLINE void learn(u32 *slot, int bit, u32 most) {
    u32 v = *slot, n = v & 1023, p = v >> 10;
    p = bit ? p + ((0x3FFFFFu - p) >> RATE[n]) : p - (p >> RATE[n]);
    *slot = p << 10 | (n < most ? n + 1 : n);
}

INLINE u32 clamp(u32 p) { return p < 6 ? 6 : p > 65530 ? 65530 : p; }

/* One bit under one context. */
INLINE int bit1(AgCodec *c, int dec, u32 ctx, int bit) {
    u32 *slot = &c->p[slot_of(ctx)];
    bit = code_bit(c, dec, clamp(*slot >> 16), bit);
    learn(slot, bit, 31);
    return bit;
}

/* One bit under `n` contexts, whose chances are weighed by how well each did under `sel`. */
#define WEIGHED(NAME, MANY, V, I) \
INLINE int NAME(AgCodec *c, int dec, V hash, int n, int sel, int bit) { \
    const V at = hash * 0x9E3779B1u >> (32 - TABLE_BITS); \
    u32 *table = c->p, seen[MANY], back[MANY]; \
    int str[MANY]; \
    for (int i = 0; i < MANY; i++) { seen[i] = i < n ? table[at[i]] : 1u << 31; str[i] = i < n ? STRETCH[seen[i] >> 20] : 0; } \
    V v = LANES##MANY(seen), w, sum; \
    V8 w8; \
    const I s = LANES##MANY(str); \
    memcpy(&w, c->weights[sel], sizeof w); \
    sum = (V)((I)w >> 4) * (V)s; \
    int x = (int)SUM##MANY(sum) >> 12; \
    x = x < -2047 ? -2047 : x > 2047 ? 2047 : x; \
    const u32 p = SQUASH[x + 2048]; \
    bit = code_bit(c, dec, p, bit); \
    const u32 err = (u32)((bit << 16) - (int)p), up = bit ? 0x3FFFFFu : 0; \
    /* What was learned from the last bit is only taken in now, so that this one didn't wait for it. */ \
    V8 late = c->late; \
    memcpy(&w8, c->weights[c->late_sel], sizeof w8); \
    w8 += late; \
    memcpy(c->weights[c->late_sel], &w8, sizeof w8); \
    const V now = (V)((I)((V)s * err + (1u << 13)) >> 14); \
    c->late = WIDE##MANY(now); \
    c->late_sel = sel; \
    /* `learn` for all of them. */ \
    V count = v & 1023u, q = v >> 10 ^ up; \
    q -= q >> (1u - (V)(count > 0u) - (V)(count > 2u) - (V)(count > 5u)); \
    v = (q ^ up) << 10 | (count - (V)(count < 30u)); \
    memcpy(back, &v, sizeof v); \
    for (int i = 0; i < n; i++) table[at[i]] = back[i]; \
    return bit; \
}
#define WIDE4(a) ((V8){a[0], a[1], a[2], a[3], 0, 0, 0, 0})
#define WIDE8(a) (a)
#define LANES4(a) {a[0], a[1], a[2], a[3]}
#define LANES8(a) {a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7]}
#define SUM4(a) (a[0] + a[1] + a[2] + a[3])
#define SUM8(a) (a[0] + a[1] + a[2] + a[3] + a[4] + a[5] + a[6] + a[7])
WEIGHED(bit4, 4, V4, I4)
WEIGHED(bit8, 8, V8, I8)
INLINE V4 mix4v(V4 a, V4 b) { V4 h = (a ^ b * 0x9E3779B1u) * 0x85EBCA77u; return h ^ h >> 15; }
INLINE V8 mix8v(V8 a, V8 b) { V8 h = (a ^ b * 0x9E3779B1u) * 0x85EBCA77u; return h ^ h >> 15; }
#define ALL4(x) ((V4){(x), (x), (x), (x)})

INLINE int bitn(AgCodec *c, int dec, const u32 *ctx, int n, int sel, int bit) {
    return bit4(c, dec, (V4){ctx[0], ctx[1], n > 2 ? ctx[2] : 0, n > 3 ? ctx[3] : 0}, n, sel, bit);
}

/* `bits` bits of `v`, high first, each under the ones before it and up to three contexts. */
INLINE u32 tree(AgCodec *c, int dec, u32 a, u32 b, u32 d, int bits, int sel, u32 v) {
    u32 node = 1;
    const V4 hash = {a, b, d, 0};
    for (int i = bits - 1; i >= 0; i--) node = node << 1 | (u32)bit4(c, dec, mix4v(hash, ALL4(node)), 3, sel, (int)(v >> i & 1));
    return node ^ 1u << bits;
}

/* Bits nobody can guess. */
INLINE u64 plain(AgCodec *c, int dec, int bits, u64 v) {
    u64 got = 0;
    for (int i = bits - 1; i >= 0; i--) got = got << 1 | (u64)code_bit(c, dec, 32768, (int)(v >> i & 1));
    return got;
}

/* A number of any size: how many bits it has, its top bits under `a` and `b`, then the rest plain. */
NOINLINE u64 number(AgCodec *c, int dec, u32 a, u32 b, u64 v) {
    int size = v ? 64 - __builtin_clzll(v) : 0;
    size = (int)tree(c, dec, mix2(a, 1), mix2(b, 2), 3, 7, 900, (u32)size);
    if (size > 64) FAIL(c);
    if (size < 2) return (u64)size;
    int top = size - 1 < 12 ? size - 1 : 12, rest = size - 1 - top;
    u64 got = 1;
    for (int i = 0; i < top; i++) {
        u32 ctx[2] = {mix4(a, 4, (u32)size, (u32)got), mix4(b, 5, (u32)size, i < 6 ? (u32)got : (u32)i)};
        got = got << 1 | (u64)bitn(c, dec, ctx, 2, 901, (int)(v >> (size - 2 - i) & 1));
    }
    return rest ? got << rest | plain(c, dec, rest, v) : got;
}

INLINE u64 zig(i64 v) { return (u64)v << 1 ^ (u64)(v >> 63); }
INLINE i64 zag(u64 v) { return (i64)(v >> 1) ^ -(i64)(v & 1); }

/* ---- strings and palette entries, by number ---- */
INLINE u32 hash_of(const u8 *p, u32 n) {
    u32 h = 2166136261u ^ n;
    while (n >= 4) { u32 w; memcpy(&w, p, 4); 
#if __BYTE_ORDER__ == __ORDER_BIG_ENDIAN__
        w = __builtin_bswap32(w);
#endif
        h = (h ^ w) * 0x85EBCA77u; h ^= h >> 13; p += 4; n -= 4; }
    while (n--) h = (h ^ *p++) * 16777619u;
    return h ^ h >> 16;
}

/* The number of these bytes, or -1 and where a new one would go. */
INLINE int dict_find(Dict *d, const u8 *text, const u8 *p, u32 n, u32 h, u32 *at) {
    u32 i = h >> (32 - HASH_BITS);
    for (;; i = (i + 1) & ((1u << HASH_BITS) - 1)) {
        u32 id = d->slots[i];
        if (!id) { *at = i; return -1; }
        Entry *e = &d->e[id - 1];
        if (e->hash == h && e->len == n && !memcmp(text + e->at, p, n)) return (int)id - 1;
    }
}

NOINLINE u32 dict_add(AgCodec *c, Dict *d, const u8 *p, u32 n, u32 h, u32 at) {
    if (d->n >= NONE - 1) FAIL(c);
    if (c->text_len + (u64)n > c->text_cap) {
        u64 cap = (c->text_len + (u64)n) * 2;
        u8 *t = cap > 1u << 30 ? NULL : realloc(c->text, cap);
        if (!t) FAIL(c);
        c->text = t;
        c->text_cap = (u32)cap;
    }
    memcpy(c->text + c->text_len, p, n);
    d->e[d->n] = (Entry){h, c->text_len, n};
    c->text_len += n;
    d->slots[at] = ++d->n;
    return d->n - 1;
}

/* A remembered value, 0 where there's none. */
INLINE u64 *memo(AgCodec *c, u32 key) { return &c->memo[key * 0x9E3779B1u >> (32 - MEMO_BITS)]; }

INLINE void need(AgCodec *c, const u8 *p, u64 n) {
    if (UNLIKELY((u64)(c->rec_end - p) < n)) FAIL(c);
}

/* A string with its two length bytes at `p`, under the path it's at and what came before it there. */
NOINLINE u8 *string(AgCodec *c, int dec, u8 *p, u32 path, u32 before, u32 *id_out) {
    need(c, p, 2);
    u64 *last = memo(c, mix2(path, 0x51)), *next = memo(c, mix3(path, before, 0x52)), *after;
    u32 prev = (u32)*last; /* id + 1 */
    after = memo(c, mix3(path, prev, 0x53));
    u32 guess[3] = {(u32)*next, (u32)*after, prev};
    u32 id = 0, at = 0, n = 0;
    int known = 0;
    if (!dec) {
        n = be16(p);
        need(c, p + 2, n);
        int found = dict_find(&c->strings, c->text, p + 2, n, hash_of(p + 2, n), &at);
        known = found >= 0;
        id = known ? (u32)found + 1 : 0;
    }
    int hit = 0;
    for (int i = 0; i < 3 && !hit; i++) {
        if (!guess[i] || (i && guess[i] == guess[0]) || (i == 2 && guess[2] == guess[1])) continue;
        u32 ctx[3] = {mix3(path, (u32)i, 0x60), mix4(path, (u32)i, guess[i], 0x61), mix4(path, (u32)i, before, 0x62)};
        hit = bitn(c, dec, ctx, 3, 904 + i, id == guess[i]);
        if (hit) id = guess[i];
    }
    /* A memory's place is shared, so broken bytes can choose one that's of something else. */
    if (hit && id > c->strings.n) FAIL(c);
    if (!hit) {
        known = bit1(c, dec, mix2(path, 0x63), known);
        if (known) {
            int bits = 32 - __builtin_clz(c->strings.n | 1);
            u32 got = tree(c, dec, mix2(path, 0x64), mix3(path, prev, 0x65), 0x66, bits, 908, id - 1);
            if (got >= c->strings.n) FAIL(c);
            id = got + 1;
        } else {
            n = (u32)number(c, dec, mix2(path, 0x67), 0x68, n);
            if (n > 65535) FAIL(c);
            need(c, p + 2, n);
            u32 a = 0;
            for (u32 i = 0; i < n; i++) {
                u32 v = tree(c, dec, mix2(a & 0xFF, 0x69), mix2(a & 0xFFFF, 0x6A), mix2(a & 0xFFFFFF, 0x6B), 8, 909, p[2 + i]);
                if (dec) p[2 + i] = (u8)v;
                a = a << 8 | v;
            }
            u32 h = hash_of(p + 2, n);
            if (dict_find(&c->strings, c->text, p + 2, n, h, &at) >= 0) FAIL(c);
            id = dict_add(c, &c->strings, p + 2, n, h, at) + 1;
        }
    }
    Entry *e = &c->strings.e[id - 1];
    if (dec) {
        need(c, p + 2, e->len);
        p[0] = (u8)(e->len >> 8);
        p[1] = (u8)e->len;
        memcpy(p + 2, c->text + e->at, e->len);
    }
    *last = *next = *after = id;
    *id_out = id;
    return p + 2 + e->len;
}

/* A big-endian integer of `size` bytes, guessed from the last ones at its path. */
INLINE i64 load(const u8 *p, int size) {
    u64 v = 0;
    for (int i = 0; i < size; i++) v = v << 8 | p[i];
    int up = 64 - size * 8;
    return (i64)(v << up) >> up;
}
INLINE void store(u8 *p, int size, i64 v) {
    for (int i = size - 1; i >= 0; i--, v = (i64)((u64)v >> 8)) p[i] = (u8)v;
}

NOINLINE i64 integer(AgCodec *c, int dec, u8 *p, int size, u32 path, u32 before) {
    need(c, p, (u64)size);
    u64 *last = memo(c, mix2(path, 0x71)), *step = memo(c, mix2(path, 0x72)), *next = memo(c, mix3(path, before, 0x73));
    i64 v = dec ? 0 : load(p, size);
    int up = 64 - size * 8;
    i64 guess[3] = {(i64)*next, (i64)*last, (i64)((*last + *step) << up) >> up};
    u64 *how = memo(c, mix2(path, 0x74)); /* which guesses came true last */
    int hit = 0;
    for (int i = 0; i < 3 && !hit; i++) {
        if ((i && guess[i] == guess[0]) || (i == 2 && guess[2] == guess[1])) continue;
        u32 ctx[3] = {mix3(path, (u32)i, 0x75), mix4(path, (u32)i, (u32)*how & 0xFFF, 0x76), mix4(path, (u32)i, before, 0x77)};
        hit = bitn(c, dec, ctx, 3, 912 + i, v == guess[i]);
        if (hit) v = guess[i];
        *how = *how << 1 | (u32)hit;
    }
    if (!hit) {
        /* Around the last one, or on its own where that's how this path goes. */
        u64 own = zig(v), by = zig((i64)((u64)v - *last));
        int delta = bit1(c, dec, mix2(path, 0x78), by <= own);
        u64 got = number(c, dec, mix3(path, (u32)delta, 0x79), mix3((u32)size, (u32)delta, 0x7A), delta ? by : own);
        v = delta ? (i64)((u64)zag(got) + *last) : zag(got);
        if (dec && size < 8 && (v < -(1ll << (size * 8 - 1)) || v >= 1ll << (size * 8 - 1))) FAIL(c);
    }
    if (dec) store(p, size, v);
    *step = (u64)v - *last;
    *last = *next = (u64)v;
    return v;
}

/* ---- the arrays that have models of their own ---- */
INLINE int log2_up(int n) { int b = 0; while (1 << b < n) b++; return b; }
INLINE u32 longs_of(int cells, int bits) { int per = 64 / bits; return (u32)((cells + per - 1) / per); }

/* Whether `n` longs are `cells` cells of `bits` bits under `most`, with nothing in the spare bits. */
NOINLINE int packs_cleanly(const u8 *p, int cells, int bits, u32 most) {
    int per = 64 / bits;
    u64 mask = (1ull << bits) - 1;
    for (int k = 0; k < cells; p += 8) {
        u64 v = be64(p);
        for (int j = 0; j < per && k < cells; j++, k++, v >>= bits)
            if ((v & mask) >= most) return 0;
        if (v) return 0;
    }
    return 1;
}

typedef struct {
    u32 path;
    u32 key;      /* the entry's name, a string number + 1 */
    int chunk_at; /* 1 in the root, 2 in `sections`, 3 in a section, 4 in its blocks, 5 in its biomes, 6 in the heightmaps */
    Section *section;
} Place;

/* Past a value, while encoding. */
static const u8 *skip(AgCodec *c, const u8 *p, int type, int depth) {
    static const u8 SIZE[7] = {0, 1, 2, 4, 8, 4, 8};
    if (depth > MAX_DEPTH || type < 1 || type > 12) FAIL(c);
    if (type < 7) { need(c, p, SIZE[type]); return p + SIZE[type]; }
    if (type == 8) { need(c, p, 2); need(c, p + 2, be16(p)); return p + 2 + be16(p); }
    if (type == 10) {
        for (;;) {
            need(c, p, 1);
            if (!*p) return p + 1;
            need(c, p, 3);
            need(c, p + 3, be16(p + 1));
            p = skip(c, p + 3 + be16(p + 1), *p, depth + 1);
        }
    }
    int of = type;
    if (type == 9) { need(c, p, 1); of = *p++; }
    need(c, p, 4);
    u64 n = be32(p);
    p += 4;
    if (n >> 31) FAIL(c);
    if (type != 9) { n *= type == 7 ? 1 : type == 11 ? 4 : 8; need(c, p, n); return p + n; }
    while (n--) p = skip(c, p, of, depth + 1);
    return p;
}

/* Whether a container's cells can be told from their states alone: as many longs as its palette
 * needs, each cell a place in it, no state in it twice, and nothing in the spare bits. */
static int container_clean(AgCodec *c, const u8 *p, int least_bits) {
    const u8 *cells = NULL;
    u32 longs = 0, n = 0;
    static __thread struct { u32 hash, len; const u8 *at; } e[4096];
    need(c, p, 1);
    while (*p) {
        need(c, p, 3);
        int type = *p;
        u32 len = be16(p + 1);
        const u8 *name = p + 3;
        need(c, name, len);
        p = name + len;
        if (type == 12 && len == 4 && !memcmp(name, "data", 4)) { need(c, p, 4); longs = be32(p); cells = p + 4; }
        if (type == 9 && len == 7 && !memcmp(name, "palette", 7)) {
            need(c, p, 5);
            n = be32(p + 1);
            if (n < 2 || n > 4096) return 0;
            const u8 *q = p + 5;
            for (u32 i = 0; i < n; i++) {
                const u8 *end = skip(c, q, *p, 0);
                e[i].at = q; e[i].len = (u32)(end - q); e[i].hash = hash_of(q, e[i].len);
                for (u32 j = 0; j < i; j++) if (e[j].hash == e[i].hash && e[j].len == e[i].len && !memcmp(e[j].at, q, e[i].len)) return 0;
                q = end;
            }
        }
        p = skip(c, p, type, 0);
        need(c, p, 1);
    }
    if (!cells || !n) return 0;
    int bits = log2_up((int)n);
    if (bits < least_bits) bits = least_bits;
    if (longs != longs_of(4096, bits)) return 0;
    need(c, cells, (u64)longs * 8);
    return packs_cleanly(cells, 4096, bits, n);
}

static u8 *payload(AgCodec *c, int dec, u8 *p, int type, Place at, u32 before, int depth);
static u8 *compound(AgCodec *c, int dec, u8 *p, Place at, int depth);

INLINE int is_name(AgCodec *c, u32 id, const char *name) {
    if (!id) return 0;
    Entry *e = &c->strings.e[id - 1];
    u32 n = (u32)strlen(name);
    return e->len == n && !memcmp(c->text + e->at, name, n);
}

static void push_id(AgCodec *c, u32 id) {
    if (c->nids == c->ids_cap) {
        u32 cap = c->ids_cap ? c->ids_cap * 2 : 1 << 14;
        u16 *t = realloc(c->ids, cap * sizeof *t);
        if (!t) FAIL(c);
        c->ids = t;
        c->ids_cap = cap;
    }
    c->ids[c->nids++] = (u16)id;
}

static u8 *list(AgCodec *c, int dec, u8 *p, Place at, int depth) {
    need(c, p, 5);
    int type = (int)integer(c, dec, p, 1, mix2(at.path, 0x81), 0);
    i64 n = integer(c, dec, p + 1, 4, mix2(at.path, 0x82), 0);
    if (type < 0 || type > 12 || (type == 0 && n > 0)) FAIL(c);
    p += 5;
    int palette = (at.chunk_at == 4 || at.chunk_at == 5) && is_name(c, at.key, "palette");
    Place in = {mix2(at.path, 0x83 + (u32)type), 0, 0, NULL};
    int sections = at.chunk_at == 1 && type == 10 && is_name(c, at.key, "sections");
    Chunk *ch = &c->chunks[c->cx + c->cz * 4];
    if (palette) {
        if (n > 4096) palette = 0;
        else if (at.chunk_at == 4) at.section->pblocks = c->nids, at.section->nblocks = (int)n;
        else at.section->pbiomes = c->nids, at.section->nbiomes = (int)n;
    }
    u32 before = 0;
    for (i64 i = 0; i < n; i++) {
        u8 *from = p;
        if (sections && ch->nsections < MAX_SECTIONS) {
            in.chunk_at = 3;
            in.section = &ch->s[ch->nsections++];
            memset(in.section, 0, sizeof *in.section);
        } else in.chunk_at = 0;
        p = payload(c, dec, p, type, in, before, depth);
        if (palette) {
            u32 slot, len = (u32)(p - from), h = hash_of(from, len);
            int id = dict_find(&c->states, c->text, from, len, h, &slot);
            if (id < 0) id = (int)dict_add(c, &c->states, from, len, h, slot);
            push_id(c, (u32)id);
            before = (u32)id + 1;
        }
    }
    return p;
}

/* An array of `size`-byte numbers after its length. */
static u8 *array(AgCodec *c, int dec, u8 *p, int size, Place at) {
    i64 n = integer(c, dec, p, 4, mix2(at.path, 0x91), 0);
    if (n < 0) FAIL(c);
    p += 4;
    need(c, p, (u64)n * (u64)size);
    Section *s = at.section;
    int model = 0;
    if (size == 8 && at.chunk_at == 4 && !s->blocks && is_name(c, at.key, "data")) model = 1;
    else if (size == 8 && at.chunk_at == 5 && !s->biomes && is_name(c, at.key, "data")) model = 2;
    else if (size == 1 && at.chunk_at == 3 && n == 2048 && is_name(c, at.key, "BlockLight") && !s->block_light) model = 3;
    else if (size == 1 && at.chunk_at == 3 && n == 2048 && is_name(c, at.key, "SkyLight") && !s->sky_light) model = 4;
    else if (size == 8 && at.chunk_at == 6 && n == 37 && c->chunks[c->cx + c->cz * 4].nheights < 8) model = 5;
    if (model) {
        int ok = 1;
        if (!dec) {
            if (model < 3) ok = c->clean;
            if (model == 5) ok = packs_cleanly(p, 256, 9, 512);
        }
        if (bit1(c, dec, mix2((u32)model, 0x92), ok)) {
            if (model == 1) s->blocks = p, s->lblocks = n;
            if (model == 2) s->biomes = p, s->lbiomes = n;
            if (model == 3) s->block_light = p;
            if (model == 4) s->sky_light = p;
            if (model == 5) {
                Chunk *ch = &c->chunks[c->cx + c->cz * 4];
                ch->h[ch->nheights++] = (Heights){p, (u8)(at.key & 0xFF)};
            }
            return p + n * size;
        }
    }
    if (size == 1) {
        u32 a = 0;
        for (i64 i = 0; i < n; i++) {
            u32 v = tree(c, dec, mix3(at.path, a & 0xFF, 0x93), mix3(at.path, a & 0xFFFF, 0x94), mix2(at.path, 0x95), 8, 916, p[i]);
            if (dec) p[i] = (u8)v;
            a = a << 8 | v;
        }
        return p + n;
    }
    u32 path = mix2(at.path, 0x96);
    for (i64 i = 0; i < n; i++, p += size) integer(c, dec, p, size, path, (u32)(i < 8 ? i : 8));
    return p;
}

static u8 *payload(AgCodec *c, int dec, u8 *p, int type, Place at, u32 before, int depth) {
    static const u8 SIZE[7] = {0, 1, 2, 4, 8, 4, 8};
    u32 id;
    if (type >= 1 && type <= 6) {
        i64 v = integer(c, dec, p, SIZE[type], at.path, before);
        if (at.chunk_at == 3 && type == 1 && is_name(c, at.key, "Y")) at.section->y = (int)v, at.section->has_y = 1;
        return p + SIZE[type];
    }
    switch (type) {
        case 7: return array(c, dec, p, 1, at);
        case 8: return string(c, dec, p, at.path, before, &id);
        case 9:
            if (depth >= MAX_DEPTH) FAIL(c);
            return list(c, dec, p, at, depth + 1);
        case 10:
            if (depth >= MAX_DEPTH) FAIL(c);
            return compound(c, dec, p, at, depth + 1);
        case 11: return array(c, dec, p, 4, at);
        case 12: return array(c, dec, p, 8, at);
        default: FAIL(c);
    }
    return p;
}

static u8 *compound(AgCodec *c, int dec, u8 *p, Place at, int depth) {
    u32 prev = 0, before = 0;
    for (;;) {
        /* The entry's type and name, guessed together from the entry before. */
        need(c, p, 1);
        u64 *next = memo(c, mix4(at.path, prev, before, 0xA1)), *near = memo(c, mix3(at.path, prev, 0xA2));
        u32 key = 0, id = 0, type = dec ? 0 : p[0];
        if (!dec) {
            if (type > 12) FAIL(c);
            if (type) {
                need(c, p, 3);
                u32 n = be16(p + 1), slot;
                need(c, p + 3, n);
                int found = dict_find(&c->strings, c->text, p + 3, n, hash_of(p + 3, n), &slot);
                key = found < 0 ? ~0u : ((u32)found + 1) << 4 | type;
            }
            key++; /* 0 is a memory with nothing in it */
        }
        u32 a = (u32)*next, b = (u32)*near;
        int hit = 0;
        if (a) {
            u32 ctx[3] = {mix3(at.path, prev, 0xA3), mix4(at.path, prev, before, 0xA4), mix2(at.path, 0xA5)};
            hit = bitn(c, dec, ctx, 3, 920, key == a);
            if (hit) key = a;
        }
        if (!hit && b && b != a) {
            hit = bitn(c, dec, (u32[2]){mix3(at.path, prev, 0xA6), mix2(at.path, 0xA7)}, 2, 921, key == b);
            if (hit) key = b;
        }
        if (hit) {
            type = (key - 1) & 15;
            id = (key - 1) >> 4;
            if (type) {
                /* A memory's place is shared, so broken bytes can choose one that's of something else. */
                if (type > 12 || !id || id > c->strings.n) FAIL(c);
                Entry *e = &c->strings.e[id - 1];
                need(c, p, 3 + (u64)e->len);
                if (dec) p[1] = (u8)(e->len >> 8), p[2] = (u8)e->len, memcpy(p + 3, c->text + e->at, e->len);
                if (dec) p[0] = (u8)type;
                p += 3 + e->len;
            } else { if (dec) p[0] = 0; p++; }
        } else {
            type = tree(c, dec, mix3(at.path, prev, 0xA8), mix2(at.path, 0xA9), 0xAA, 4, 922, type);
            if (type > 12) FAIL(c);
            if (dec) p[0] = (u8)type;
            p++;
            if (type) p = string(c, dec, p, mix2(at.path, 0xAB), prev, &id);
            key = (type ? id << 4 | type : 0) + 1;
        }
        *next = *near = key;
        if (!type) return p;
        Place in = {mix3(at.path, id, type), id, 0, at.section};
        if (at.chunk_at == 1 && type == 9) in.chunk_at = 1;
        if (at.chunk_at == 1 && type == 10 && is_name(c, id, "Heightmaps")) in.chunk_at = 6;
        if (at.chunk_at == 3) {
            in.chunk_at = 3;
            if (type == 10) in.chunk_at = is_name(c, id, "block_states") ? 4 : is_name(c, id, "biomes") ? 5 : 0;
            if (!dec && in.chunk_at >= 4) c->clean = container_clean(c, p, in.chunk_at == 4 ? 4 : 1);
        }
        if (at.chunk_at >= 4) in.chunk_at = type == 9 || type == 12 ? at.chunk_at : 0;
        u8 *from = p;
        p = payload(c, dec, p, (int)type, in, before, depth);
        prev = key;
        /* What tells siblings apart: the short values before them. */
        if (type <= 8 && type != 7 && p - from <= 64) before = mix2(before, hash_of(from, (u32)(p - from)));
    }
}

/* ---- volumes ---- */
enum { SIDE = 66, LAYER = SIDE * SIDE };

typedef struct { int min_y, layers; } Span;

INLINE u16 *cell0(u16 *vol, int cx, int cz, int sy) { return vol + (size_t)(sy * 16 + 2) * LAYER + (cz * 16 + 1) * SIDE + cx * 16 + 1; }

/* Whether all 16 are `v`. */
INLINE int all16(const u16 *p, u32 v) {
    u16 off = 0;
    for (int i = 0; i < 16; i++) off |= (u16)(p[i] ^ v);
    return !off;
}
INLINE u64 four_at(const u16 *p) { u64 v; memcpy(&v, p, 8); return v; }
/* Whether what's below, north and below that of the four cells from `q` on is `v`. */
INLINE int fours(const u16 *q, u32 v) {
    const u64 all = v * 0x0001000100010001u;
    return !((four_at(q - LAYER) ^ all) | (four_at(q - SIDE) ^ all) | (four_at(q - LAYER - SIDE) ^ all) | (four_at(q - LAYER + SIDE) ^ all));
}

/* Codes the cells of each section in turn, from what's below, west and north of each. */
#define VOLUME(NAME, DEC) \
static __attribute__((noinline, flatten)) void NAME(AgCodec *c, u16 *vol, int which, Span span) { volume(c, DEC, vol, which, span); }

INLINE void volume(AgCodec *c, int dec, u16 *vol, int which, Span span) {
    static const u32 SALT[2] = {0xB1000000u, 0xB2000000u};
    const u32 salt = SALT[which];
    u8 local[1 << 16];
    u16 index[4096];
    int nstates = (int)c->states.n;
    (void)nstates;
    for (int sy = 0; sy < span.layers; sy++) for (int k = 0; k < 16; k++) {
        Chunk *ch = &c->chunks[k];
        Section *s = NULL;
        for (int i = 0; i < ch->nsections; i++) if (ch->s[i].y - span.min_y == sy) { s = &ch->s[i]; break; }
        if (!s) continue;
        int n = which ? s->nbiomes : s->nblocks, bits = which ? s->bbiomes : s->bblocks;
        u8 *cells = which ? s->biomes : s->blocks;
        if (!n) continue;
        const u16 *ids = c->ids + (which ? s->pbiomes : s->pblocks);
        u16 *o = cell0(vol, k & 3, k >> 2, sy);
        if (!cells) {
            /* One state throughout, or cells stored as they are, which predict nothing. */
            if (n == 1) for (int y = 0; y < 16; y++) for (int z = 0; z < 16; z++) for (int x = 0; x < 16; x++) o[y * LAYER + z * SIDE + x] = ids[0];
            continue;
        }
        int per = 64 / bits, wide = log2_up(n);
        u64 mask = (1ull << bits) - 1;
        if (!dec) {
            const u8 *p = cells;
            for (int i = 0; i < 4096; p += 8) {
                u64 v = be64(p);
                for (int j = 0; j < per && i < 4096; j++, v >>= bits) index[i++] = (u16)(v & mask);
            }
        } else {
            /* Which states this section can hold, by their place in its palette. */
            for (int i = 0; i < n; i++) local[ids[i]] = 0;
        }
        (void)local;
        u32 hist = 0, rows = 0;
        const int absolute = (sy + span.min_y) * 16;
        int i = 0;
        for (int y = 0; y < 16; y++) {
            u32 depth = mix2(salt, (u32)(absolute + y) >> 2);
            for (int z = 0; z < 16; z++) {
                u16 *q = o + y * LAYER + z * SIDE;
                const u32 all_d = q[-LAYER];
                if (q[-1] == all_d && all_d != NONE && all16(q - LAYER, all_d) && all16(q - SIDE, all_d)) {
                    /* The same everywhere around the row, as in stone or air: one bit for all of it. */
                    const u32 around = (u32)all16(q - LAYER - SIDE, all_d) | (u32)all16(q - LAYER + SIDE, all_d) << 1 | (u32)all16(q - 2 * LAYER, all_d) << 2 | (u32)(q[-LAYER - 1] == all_d) << 3 | (u32)(q[-LAYER + 16] == all_d) << 4;
                    int whole = 1;
                    if (!dec) for (int x = 0; x < 16; x++) whole &= ids[index[i + x]] == all_d;
                    u32 ctx[4] = {mix3(depth, all_d, 0x31), mix4(salt, all_d, around, 0x32), mix4(salt, around, rows & 15, 0x33), mix4(salt, all_d, rows & 255, 0x34)};
                    whole = bitn(c, dec, ctx, 4, 640 + which * 2 + (around == 31), whole);
                    rows = rows << 1 | (u32)!whole;
                    if (LIKELY(whole)) {
                        for (int x = 0; x < 16; x++) q[x] = (u16)all_d;
                        i += 16;
                        hist = 0;
                        continue;
                    }
                }
                for (int x = 0; x < 16; x++, i++, q++) {
                    const u32 d = q[-LAYER], w = q[-1], m = q[-SIDE];
                    if (!(x & 3) && d == w && d == m && d != NONE && fours(q, d)) {
                        /* The same for four. */
                        int four = 1;
                        if (!dec) for (int j = 0; j < 4; j++) four &= ids[index[i + j]] == d;
                        u32 ctx[3] = {mix3(depth, d, 0x41), mix4(salt, d, hist & 15, 0x42), mix4(salt, d, (u32)x | (u32)(q[-SIDE - 1] == d) << 5 | (u32)(q[-SIDE + 4] == d) << 6 | (u32)(q[-LAYER + 4] == d) << 7, 0x43)};
                        four = bitn(c, dec, ctx, 3, 644 + which, four);
                        hist = hist << 1 | (u32)!four;
                        if (LIKELY(four)) {
                            for (int j = 0; j < 4; j++) q[j] = (u16)d;
                            x += 3; i += 3; q += 3;
                            continue;
                        }
                    }
                    u32 v = dec ? 0 : ids[index[i]];
                    if (LIKELY(d == w && w == m && d != NONE)) {
                        /* All three agree, as most do: one context is enough. */
                        const u32 same = (u32)(q[-SIDE - 1] == d) | (u32)(q[-SIDE + 1] == d) << 1 | (u32)(q[-LAYER - 1] == d) << 2 | (u32)(q[-LAYER - SIDE] == d) << 3
                            | (u32)(q[-LAYER + 1] == d) << 4 | (u32)(q[-LAYER + SIDE] == d) << 5 | (u32)(q[-2 * LAYER] == d) << 6;
                        int hit;
                        if (same == 127) hit = bit1(c, dec, mix3(depth, d, 0x01 + (hist & 1)), v == d);
                        else {
                            u32 ctx[4] = {mix3(depth, d, 0x03), mix4(salt, d, same, 0x04), mix4(salt, d, (u32)q[-SIDE + 1] << 16 | q[-LAYER + 1], q[-LAYER + SIDE]), mix4(salt, same, hist & 15, 0x05)};
                            hit = bitn(c, dec, ctx, 4, which * 256 + (int)same, v == d);
                        }
                        hist = hist << 1 | (u32)!hit;
                        if (LIKELY(hit)) { q[0] = (u16)d; continue; }
                    } else {
                        const u32 nw = q[-SIDE - 1], ne = q[-SIDE + 1], dw = q[-LAYER - 1], dn = q[-LAYER - SIDE], de = q[-LAYER + 1], ds = q[-LAYER + SIDE], dd = q[-2 * LAYER];
                        const u32 shape = (u32)(d == w) | (u32)(w == m) << 1 | (u32)(d == m) << 2;
                        const u32 agree = (u32)(nw == w) | (u32)(nw == m) << 1 | (u32)(dw == w) << 2 | (u32)(dw == d) << 3 | (u32)(dn == m) << 4 | (u32)(dn == d) << 5 | (u32)(ne == m) << 6 | (u32)(de == d) << 7 | (u32)(ds == d) << 8 | (u32)(dd == d) << 9 | shape << 10;
                        const u32 trio = mix4(salt, d, w, m), wide_ctx = mix4(trio, nw << 16 | dn, dw, ne), more = mix4(trio, de << 16 | ds, dd, 9), near = mix3(salt, agree, 0x14);
                        const V8 hash = {trio, wide_ctx, more, near, mix2(near, hist & 7), mix3(depth, shape, 0x15), 0, 0};
                        /* Whichever of the three most of the cells around it are like goes first. */
                        u32 cand[3] = {d, w, m};
                        int votes[3] = {(dd == d) + (de == d) + (ds == d) + (dw == d) + (dn == d), (nw == w) + (dw == w) + (w == m) + (dn == w), (nw == m) + (ne == m) + (dn == m) + (dw == m)};
                        if (votes[1] > votes[0]) { u32 t = cand[0]; cand[0] = cand[1]; cand[1] = t; int u = votes[0]; votes[0] = votes[1]; votes[1] = u; }
                        if (votes[2] > votes[0]) { u32 t = cand[0]; cand[0] = cand[2]; cand[2] = t; }
                        u32 miss = 0;
                        int hit = 0;
                        for (u32 j = 0; j < 3; j++) {
                            u32 g = cand[j];
                            if (g == NONE || (j && g == cand[0]) || (j == 2 && g == cand[1])) continue;
                            const u32 turn = j | miss << 2, st = mix2(g, turn);
                            hit = bit8(c, dec, mix8v(hash, (V8){st, st, st, st, turn, st, 0, 0}), 6, 512 + which * 64 + (int)(j * 16 + shape * 2 + (hist & 1)), v == g);
                            if (hit) { v = g; break; }
                            miss = miss << 1 | 1;
                        }
                        hist = hist << 1 | (u32)!hit;
                        if (hit) { q[0] = (u16)v; continue; }
                    }
                    /* None of them: its place in the palette, by what's below it and west of it. */
                    u32 node = 1;
                    const V4 hash = {mix3(salt, d, 0x21), mix2(depth, 0x23), mix3(salt, w, 0x24), mix2(salt, 0x25)};
                    /* States are numbered as the pack first meets them, so a number means the same in every section. */
                    int gb = 32 - __builtin_clz((u32)nstates | 1);
                    u32 target = v;
                    for (int b = gb - 1; b >= 0; b--) node = node << 1 | (u32)bit4(c, dec, mix4v(hash, ALL4(node)), 4, 700 + which * 32 + b, (int)(target >> b & 1));
                    if (dec) { v = node ^ 1u << gb; if (v >= (u32)nstates) FAIL(c); }
                    q[0] = (u16)v;
                }
            }
        }
        (void)wide;
        if (dec) {
            /* Back to places in this section's palette. */
            static __thread u16 place[1 << 16];
            for (int j = 0; j < n; j++) place[ids[j]] = (u16)(j + 1);
            i = 0;
            u64 word = 0;
            int j = 0;
            u8 *p = cells;
            for (int y = 0; y < 16; y++) for (int z = 0; z < 16; z++) {
                u16 *q = o + y * LAYER + z * SIDE;
                for (int x = 0; x < 16; x++) {
                    u32 at = place[q[x]];
                    if (!at) { for (int e = 0; e < n; e++) place[ids[e]] = 0; FAIL(c); }
                    word |= (u64)(at - 1) << (j * bits);
                    if (++j == per) { put64(p, word); p += 8; word = 0; j = 0; }
                }
            }
            if (j) put64(p, word);
            for (int e = 0; e < n; e++) place[ids[e]] = 0;
        }
    }
}
VOLUME(volume_enc, 0)
VOLUME(volume_dec, 1)

/* Heights: going down each column, whether this block is the one, by which block it is. */
INLINE void heights(AgCodec *c, int dec, Span span) {
    const int top = span.layers * 16;
    for (int k = 0; k < 16; k++) for (int h = 0; h < c->chunks[k].nheights; h++) {
        u8 *p = c->chunks[k].h[h].at;
        u32 kind = mix2(0xC1000000u, c->chunks[k].h[h].kind);
        u16 *base = cell0(c->vol[0], k & 3, k >> 2, 0);
        u32 last = 0;
        for (int i = 0; i < 256; i++) {
            int bit = i % 7 * 9;
            u64 word = be64(p + i / 7 * 8);
            u32 v = dec ? 0 : (u32)(word >> bit & 511);
            u16 *col = base + (i >> 4) * SIDE + (i & 15);
            /* A height is one above its block. */
            u32 got = 0;
            int found = 0;
            u32 above = NONE;
            /* The sky says nothing: down to the first block that isn't what the column has on top. */
            int start = top - 1;
            const u32 sky = col[(size_t)start * LAYER];
            while (start > 0 && col[(size_t)start * LAYER] == sky) start--;
            if (bit1(c, dec, mix2(kind, 1), v == 0)) found = 1;
            else {
                int tail = !dec && (int)v > start + 1;
                int y = start;
                if (!bit1(c, dec, mix2(kind, 2), tail)) {
                    for (; y >= 0; y--) {
                        u32 b = col[(size_t)y * LAYER];
                        int off = y + 1 - (int)last;
                        off = off < -3 ? -3 : off > 3 ? 3 : off;
                        u32 ctx[3] = {mix4(kind, b, b == above, 3), mix4(kind, b, (u32)(off + 3), 5), mix4(kind, (u32)(off + 3), b == above, 6)};
                        int hit = bitn(c, dec, ctx, 3, 930, (int)v == y + 1);
                        above = b;
                        if (hit) { got = (u32)y + 1; found = 1; break; }
                    }
                    if (!found) FAIL(c);
                }
            }
            if (!found) got = (u32)number(c, dec, mix2(kind, 4), last, v);
            if (got > 511) FAIL(c);
            last = got;
            if (dec) {
                if (!bit) word = 0;
                put64(p + i / 7 * 8, word | (u64)got << bit);
            }
        }
    }
}

/* Light, from the top down: from the light above, west and north, and the blocks around. */
INLINE void light(AgCodec *c, int dec, int sky, Span span) {
    const u32 salt = sky ? 0xD1000000u : 0xD2000000u;
    u8 *vol = c->light, *guess = c->guess;
    memset(guess, 0, sizeof c->guess);
    memset(vol, 0, (size_t)(span.layers * 16 + 4) * LAYER);
    if (sky) memset(vol + (size_t)(span.layers * 16 + 2) * LAYER, 15, 2 * LAYER);
    const u16 *blocks = c->vol[0];
    for (int sy = span.layers - 1; sy >= 0; sy--) for (int k = 0; k < 16; k++) {
        Chunk *ch = &c->chunks[k];
        Section *s = NULL;
        for (int i = 0; i < ch->nsections; i++) if (ch->s[i].y - span.min_y == sy) { s = &ch->s[i]; break; }
        u8 *cells = s ? (sky ? s->sky_light : s->block_light) : NULL;
        size_t base = (size_t)(sy * 16 + 2) * LAYER + (size_t)((k >> 2) * 16 + 1) * SIDE + (size_t)(k & 3) * 16 + 1;
        if (!cells) {
            /* Nothing stored: what's above goes on down. */
            for (int y = 15; y >= 0; y--) for (int z = 0; z < 16; z++) {
                size_t at = base + (size_t)y * LAYER + (size_t)z * SIDE;
                memcpy(vol + at, vol + at + LAYER, 16);
            }
            continue;
        }
        if (dec) memset(cells, 0, 2048);
        for (int y = 15; y >= 0; y--) for (int z = 0; z < 16; z++) for (int x = 0; x < 16; x++) {
            size_t at = base + (size_t)y * LAYER + (size_t)z * SIDE + (size_t)x;
            int i = y << 8 | z << 4 | x;
            u8 *q = vol + at;
            const u16 *b = blocks + at;
            u32 v = dec ? 0 : cells[i >> 1] >> ((i & 1) * 4) & 15;
            const u32 u = q[LAYER], w = q[-1], m = q[-SIDE], here = b[0];
            if (LIKELY(u == w && w == m)) {
                int hit = bit1(c, dec, mix4(salt, u, here, (u32)(b[-LAYER] == here) | (u32)(b[1] == here) << 1 | (u32)(b[SIDE] == here) << 2), v == u);
                if (LIKELY(hit)) { q[0] = (u8)u; if (dec) cells[i >> 1] |= (u8)(u << ((i & 1) * 4)); continue; }
            }
            u32 most = u > w ? u : w;
            most = m > most ? m : most;
            const u32 near = u | w << 4 | m << 8, far = (u32)q[-SIDE - 1] | (u32)q[LAYER - 1] << 4 | (u32)q[LAYER - SIDE] << 8 | (u32)q[LAYER + 1] << 12 | (u32)q[LAYER + SIDE] << 16 | (u32)q[-SIDE + 1] << 20;
            const u32 a = mix4(salt, near, here, 1), e = mix4(salt, near, far, here), f = mix4(salt, most | u << 4, here, (u32)b[-LAYER] << 16 | b[LAYER]), g = mix4(salt, most | u << 4 | (u32)q[LAYER + 1] << 8 | (u32)q[LAYER + SIDE] << 12, (u32)b[1] << 16 | b[SIDE], here);
            /* What it was the last times everything around was the same, before anything else. */
            u8 *g1 = &guess[e >> 16], *g2 = &guess[a >> 16];
            u32 first = *g1 ? *g1 : *g2;
            if (first) {
                const u32 st = first | (u32)(*g1 != 0) << 5 | (u32)(*g1 == *g2) << 6;
                int hit = bit4(c, dec, mix4v((V4){e, a, f, salt}, ALL4(st << 8 | 5)), 4, 840 + sky * 4 + (*g1 != 0) + (*g1 == *g2) * 2, v == first - 1);
                if (LIKELY(hit)) {
                    v = first - 1;
                    *g1 = *g2 = (u8)first;
                    q[0] = (u8)v;
                    if (dec) cells[i >> 1] |= (u8)(v << ((i & 1) * 4));
                    continue;
                }
            }
            u32 node = 1;
            for (int j = 3; j >= 0; j--) {
                node = node << 1 | (u32)bit4(c, dec, mix4v((V4){a, e, f, g}, ALL4(node)), 4, 800 + sky * 16 + (int)node, (int)(v >> j & 1));
            }
            v = node & 15;
            *g1 = *g2 = (u8)(v + 1);
            q[0] = (u8)v;
            if (dec) cells[i >> 1] |= (u8)(v << ((i & 1) * 4));
        }
    }
}

/* ---- a pack ---- */
#ifdef AG_STATS
double ag_stats[8];
#define STAT(i) if (!dec) (ag_stats[i] += (double)(c->out_at - c->out + (long)c->pending) - mark, mark = (double)(c->out_at - c->out + (long)c->pending))
#else
#define STAT(i) ((void)0)
#endif

static void reset(AgCodec *c) {
#ifdef AG_DEBUG
    traced = 0;
#endif
    for (size_t i = 0; i < (size_t)1 << TABLE_BITS; i++) c->p[i] = 1u << 31;
    for (int i = 0; i < MIXERS; i++) for (int j = 0; j < MAX_INPUTS; j++) c->weights[i][j] = 26000;
    c->late = (V8U){0};
    c->late_sel = 0;
    memset(c->memo, 0, sizeof c->memo);
    memset(c->strings.slots, 0, sizeof c->strings.slots);
    memset(c->states.slots, 0, sizeof c->states.slots);
    c->strings.n = c->states.n = c->text_len = c->nids = 0;
    const u8 *p = (const u8 *)DICTIONARY;
    while (*p) {
        u32 n = (u32)strlen((const char *)p), at, h = hash_of(p, n);
        if (dict_find(&c->strings, c->text, p, n, h, &at) < 0) dict_add(c, &c->strings, p, n, h, at);
        p += n + 1;
    }
}

static void content(AgCodec *c, int dec) {
    int lo = 1 << 20, hi = -(1 << 20), blocks = 0;
    for (int k = 0; k < 16; k++) {
        Chunk *ch = &c->chunks[k];
        u8 used[256] = {0};
        for (int i = 0; i < ch->nsections; i++) {
            Section *s = &ch->s[i];
            if (s->blocks || s->biomes || s->block_light || s->sky_light || s->nblocks) {
                /* Two sections at one height, or one that never said: stored another way. */
                if (used[s->y + 128]++) FAIL(c);
                s->bblocks = log2_up(s->nblocks) < 4 ? 4 : log2_up(s->nblocks);
                s->bbiomes = log2_up(s->nbiomes);
                if (s->blocks && (s->nblocks < 2 || s->lblocks != longs_of(4096, s->bblocks))) FAIL(c);
                if (s->biomes && (s->nbiomes < 2 || s->lbiomes != longs_of(4096, s->bbiomes))) FAIL(c);
                if (s->y < lo) lo = s->y;
                if (s->y > hi) hi = s->y;
                blocks = 1;
            }
        }
        if (ch->nheights) blocks = 1;
    }
    if (!blocks) return;
    if (hi < lo) lo = hi = 0;
    Span span = {lo, hi - lo + 1};
    size_t cells = (size_t)(span.layers * 16 + 4) * LAYER;
    if (cells > c->vol_cap) {
        for (int i = 0; i < 2; i++) { free(c->vol[i]); c->vol[i] = malloc(cells * 2); }
        free(c->light);
        c->light = malloc(cells);
        c->vol_cap = c->vol[0] && c->vol[1] && c->light ? cells : 0;
        if (!c->vol_cap) FAIL(c);
    }
#ifdef AG_STATS
    double mark = 0;
#endif
    STAT(0);
    memset(c->vol[0], 0xFF, cells * 2);
    if (dec) volume_dec(c, c->vol[0], 0, span); else volume_enc(c, c->vol[0], 0, span);
    STAT(1);
    heights(c, dec, span);
    STAT(2);
    memset(c->vol[1], 0xFF, cells * 2);
    if (dec) volume_dec(c, c->vol[1], 1, span); else volume_enc(c, c->vol[1], 1, span);
    STAT(3);
    light(c, dec, 1, span);
    STAT(4);
    light(c, dec, 0, span);
    STAT(5);
}

INLINE void record(AgCodec *c, int dec, int slot, u8 *p, u32 len) {
    /* An empty record may have no address at all, and C allows no sums with a null pointer. */
    if (len < 3) FAIL(c);
    c->cx = slot & 3;
    c->cz = slot >> 2;
    c->rec = p;
    c->rec_end = p + len;
    /* The root's type and its name, which is empty in a save. */
    if (!dec && (p[0] != 10 || p[1] || p[2])) FAIL(c);
    if (dec) p[0] = 10, p[1] = p[2] = 0;
    u8 *end = compound(c, dec, p + 3, (Place){0x1000, 0, 1, NULL}, 0);
    if (end != p + len) FAIL(c);
}

#ifndef AG_NEWER
AgCodec *ag_codec_new(void) {
    AgCodec *c = calloc(1, sizeof *c);
    if (!c) return NULL;
#ifdef AG_TWICE
    __builtin_cpu_init();
    c->newer = __builtin_cpu_supports("avx2") && __builtin_cpu_supports("bmi2") && __builtin_cpu_supports("fma");
#endif
    c->p = malloc(sizeof(u32) << TABLE_BITS);
    c->chunks = calloc(16, sizeof *c->chunks);
    c->text_cap = 1 << 18;
    c->text = malloc(c->text_cap);
    if (!c->p || !c->chunks || !c->text) { ag_codec_free(c); return NULL; }
    return c;
}

void ag_codec_free(AgCodec *c) {
    if (!c) return;
    free(c->p); free(c->chunks); free(c->text); free(c->ids); free(c->data);
    free(c->vol[0]); free(c->vol[1]); free(c->light);
    free(c);
}

#ifdef AG_TWICE
size_t ag_encode_newer(AgCodec *c, const AgRecord *records, int n, u8 *out, size_t cap);
int ag_decode_newer(AgCodec *c, const u8 *in, size_t len, AgRecord records[AG_SLOTS]);
#endif
#else
size_t ag_encode_newer(AgCodec *c, const AgRecord *records, int n, u8 *out, size_t cap);
int ag_decode_newer(AgCodec *c, const u8 *in, size_t len, AgRecord records[AG_SLOTS]);
#endif

size_t ag_encode(AgCodec *c, const AgRecord *records, int n, u8 *out, size_t cap) {
#ifdef AG_TWICE
    if (c->newer) return ag_encode_newer(c, records, n, out, cap);
#endif
    if (n < 1 || n > AG_SLOTS || setjmp(c->fail)) return 0;
    reset(c);
    /* The coder's first byte is always 0. */
    c->low = 0; c->range = ~0u; c->pending = 1; c->cache = 0;
    c->out = c->out_at = out;
    c->out_end = out + cap;
    for (int k = 0; k < 16; k++) c->chunks[k].nsections = c->chunks[k].nheights = 0;
    u32 slots = 0;
    for (int i = 0; i < n; i++) {
        if (records[i].slot > 15 || slots >> records[i].slot || records[i].len > AG_RECORD_MAX) return 0;
        slots |= 1u << records[i].slot;
    }
    plain(c, 0, 16, slots);
    for (int i = 0; i < n; i++) number(c, 0, 0x10, 0x11, records[i].len);
    for (int i = 0; i < n; i++) record(c, 0, records[i].slot, records[i].data, records[i].len);
    content(c, 0);
    for (int i = 0; i < 5; i++) shift_low(c);
    return (size_t)(c->out_at - c->out);
}

int ag_decode(AgCodec *c, const u8 *in, size_t len, AgRecord records[AG_SLOTS]) {
#ifdef AG_TWICE
    if (c->newer) return ag_decode_newer(c, in, len, records);
#endif
    if (setjmp(c->fail)) return -1;
    reset(c);
    if (len < 2 || in[0]) return -1;
    c->range = ~0u;
    c->code = 0;
    c->in = in + 1;
    c->in_end = in + len;
    for (int i = 0; i < 4; i++) c->code = c->code << 8 | (c->in < c->in_end ? *c->in++ : 0);
    for (int k = 0; k < 16; k++) c->chunks[k].nsections = c->chunks[k].nheights = 0;
    u32 slots = (u32)plain(c, 1, 16, 0);
    int n = 0;
    size_t total = 0;
    for (int k = 0; k < 16; k++) if (slots >> k & 1) {
        u64 size = number(c, 1, 0x10, 0x11, 0);
        if (size > AG_RECORD_MAX) return -1;
        records[n++] = (AgRecord){(u8)k, NULL, (u32)size};
        total += size;
    }
    if (total > c->data_cap) {
        free(c->data);
        c->data_cap = 0;
        c->data = malloc(total);
        if (!c->data) return -1;
        c->data_cap = total;
    }
    u8 *p = c->data;
    for (int i = 0; i < n; i++) {
        records[i].data = p;
        record(c, 1, records[i].slot, p, records[i].len);
        p += records[i].len;
    }
    content(c, 1);
    return n;
}
